import CoreFoundation
import Foundation
import KubePulseKit
import WatchConnectivity

// Verbindung zur Apple Watch über WatchConnectivity.
//
// iPhone → Uhr, immer als Application Context (jeder ersetzt den vorigen ganz):
//   {"p": Data}      `WatchPayload` als JSON; keine Cluster darin heißt: alle entfernt oder abgewählt.
//   {"ackd": true}   bestätigt, Daten aus der Übertragung gelöscht; die Uhr behält, was sie hat.
// Uhr → iPhone (`sendMessage` oder `transferUserInfo`): siehe `WatchMessage`.

/// Nachricht der Uhr. Alles, was nicht genau passt, wird ignoriert.
enum WatchMessage: Equatable, Sendable {
  /// `{"ack": seq, "epoch": "<UUID>"}`: Paket gespeichert.
  case ack(seq: Int, epoch: UUID)
  /// `{"need": true}`: Die Uhr hat nichts und will das ganze Paket.
  case need
  /// `{"open": "<UUID>"}`: „Auf dem iPhone zeigen“, nur mit Rückfrage; Antwort siehe `WatchOpenAnswer`.
  case open(UUID)

  init?(_ m: [String: Any]) {
    func uuid(_ key: String) -> UUID? { (m[key] as? String).flatMap(UUID.init(uuidString:)) }
    func isBool(_ v: Any?) -> Bool { v.map { CFGetTypeID($0 as CFTypeRef) == CFBooleanGetTypeID() } ?? false }
    if m.count == 2, let seq = m["ack"] as? Int, !isBool(m["ack"]), seq > 0, let epoch = uuid("epoch") {
      self = .ack(seq: seq, epoch: epoch)
    } else if m.count == 1, isBool(m["need"]), m["need"] as? Bool == true {
      self = .need
    } else if m.count == 1, let id = uuid("open") {
      self = .open(id)
    } else {
      return nil
    }
  }
}

struct SessionChannel: WatchChannel {
  func push(_ payload: Data) throws { try WCSession.default.updateApplicationContext(["p": payload]) }
  func clear() throws { try WCSession.default.updateApplicationContext(["ackd": true]) }
}

/// Empfänger von WatchConnectivity; gibt alles an `WatchFeed` weiter. Die Rückrufe kommen auf einem Hintergrundthread.
final class WatchLink: NSObject, WCSessionDelegate {
  @MainActor static weak var feed: WatchFeed?
  /// Nach einem Wechsel der Uhr, bis die neue verbunden ist.
  @MainActor private static var switched = false

  /// Schon beim Start der App: Eine Nachricht der Uhr kann sie im Hintergrund starten. Auf dem iPad passiert nichts.
  /// Ohne Uhr-App gebaut (`make project WATCH=NO`) auch nicht: Dann bleibt `session.watch` `nil`, es gibt keine Seite
  /// „Uhr“, und nichts wird gesendet.
  @MainActor static func connect(
    _ session: AppSession, app: URL = Bundle.main.bundleURL, activate: @MainActor (WatchLink) -> Void = WatchLink.start
  ) {
    guard hasWatchApp(app), WCSession.isSupported() else { return }
    session.connectWatch(WatchPublisher(channel: SessionChannel(), store: session.real.env.secrets))
    let link = WatchLink()
    session.watch?.link = link
    feed = session.watch
    activate(link)
  }

  @MainActor static func start(_ link: WatchLink) {
    WCSession.default.delegate = link
    WCSession.default.activate()
  }

  /// Gibt es zu dieser iPhone-App eine Uhr-App? Das legt der Build fest. Im Paket nachzusehen reicht nicht: TestFlight und
  /// App Store liefern die Uhr-App getrennt aus, der Ordner `Watch` fehlt dann auf dem iPhone.
  static func hasWatchApp(_ app: URL) -> Bool {
    Bundle(url: app)?.object(forInfoDictionaryKey: "KPWatchApp") as? String == "YES"
  }

  func session(_ session: WCSession, activationDidCompleteWith state: WCSessionActivationState, error: (any Error)?) {
    Self.changed(session)
  }

  func sessionWatchStateDidChange(_ session: WCSession) { Self.changed(session) }

  func sessionDidBecomeInactive(_ session: WCSession) {}

  func sessionDidDeactivate(_ session: WCSession) {
    Self.onMain { Self.switched = true }
    session.activate()
  }

  func session(_ session: WCSession, didReceiveMessage message: [String: Any]) { Self.received(message) }

  func session(_ session: WCSession, didReceiveMessage message: [String: Any], replyHandler: @escaping ([String: Any]) -> Void) {
    guard case .open(let id)? = WatchMessage(message) else {
      Self.received(message)
      return replyHandler([:])
    }
    // Erst antworten, wenn feststeht, ob die Mitteilung zu sehen ist.
    nonisolated(unsafe) let reply = replyHandler
    Self.onMain {
      Task { reply((await Self.feed?.open(id) ?? .failed).dictionary) }
    }
  }

  func session(_ session: WCSession, didReceiveUserInfo userInfo: [String: Any] = [:]) { Self.received(userInfo) }

  private static func received(_ m: [String: Any]) {
    guard let m = WatchMessage(m) else { return }
    onMain { feed?.received(m) }
  }

  private static func changed(_ session: WCSession) {
    guard session.activationState == .activated else { return }
    let (paired, installed) = (session.isPaired, session.isPaired && session.isWatchAppInstalled)
    onMain {
      feed?.linkChanged(paired: paired, installed: installed)
      if switched {
        switched = false
        if installed { feed?.watchSwitched() }
      }
    }
  }

  /// Der Reihe nach auf dem Hauptthread.
  private static func onMain(_ body: @escaping @MainActor () -> Void) {
    DispatchQueue.main.async { MainActor.assumeIsolated(body) }
  }
}
