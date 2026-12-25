import Foundation
import Synchronization
import WatchConnectivity

// Verbindung zum iPhone über WatchConnectivity; das Gegenstück ist `WatchLink` in der iPhone-App.
//
// iPhone → Uhr als Application Context: {"p": Data} (Paket) oder {"ackd": true} (bestätigt; die Uhr behält alles).
// Uhr → iPhone: siehe `PhoneMessage` und, mit Antwort, `OpenResult`. Das iPhone nimmt nur genau diese Schlüssel an.

enum PhoneMessage: Equatable, Sendable {
  /// Paket gespeichert.
  case ack(seq: Int, epoch: UUID)
  /// Nichts da: bitte das ganze Paket schicken.
  case need

  var dictionary: [String: Any] {
    switch self {
    case .ack(let seq, let epoch): ["ack": seq, "epoch": epoch.uuidString]
    case .need: ["need": true]
    }
  }

  var key: String {
    switch self {
    case .ack: "ack"
    case .need: "need"
    }
  }
}

@MainActor protocol PhoneChannel: AnyObject {
  func send(_ m: PhoneMessage)
  /// „Auf dem iPhone zeigen“: fragt das iPhone direkt und reicht nie nach, sonst öffnete sich die Seite irgendwann später.
  func open(_ id: UUID) async -> OpenResult
  /// Zuletzt übertragenes Paket, solange das System es noch hat (bis das iPhone die Bestätigung bekam).
  var latestPayload: Data? { get }
}

#if DEBUG
  final class SilentPhone: PhoneChannel {
    func send(_ m: PhoneMessage) {}
    func open(_ id: UUID) async -> OpenResult { .shown }
    var latestPayload: Data? { nil }
  }
#endif

/// Was aus „Auf dem iPhone zeigen“ wurde. „Gezeigt“ nur, wenn das iPhone es sagt.
enum OpenResult: Equatable, Sendable, CaseIterable {
  case shown
  /// Mitteilungen sind am iPhone nicht erlaubt.
  case off
  /// Cluster dort unbekannt, ältere iPhone-App oder keine Antwort.
  case failed
  case unreachable

  static func request(_ id: UUID) -> [String: Any] { ["open": id.uuidString] }

  /// Das iPhone antwortet `{"open": "shown" | "off" | "failed"}`, eine ältere App `[:]`.
  init(reply: [String: Any]) {
    switch reply["open"] as? String {
    case "shown": self = .shown
    case "off": self = .off
    default: self = .failed
    }
  }

  /// Blieb nur die Antwort aus, kam die Nachricht vielleicht doch an: Dann heißt es nicht „nicht erreichbar“.
  init(error: any Error) {
    switch (error as? WCError)?.code {
    case .messageReplyTimedOut?, .messageReplyFailed?: self = .failed
    default: self = .unreachable
    }
  }

  func text(language: String? = nil) -> String {
    let key =
      switch self {
      case .shown: "watch.open.shown"
      case .off: "watch.open.off"
      case .failed: "watch.open.failed"
      case .unreachable: "watch.open.unreachable"
      }
    return WatchText.string(key, language: language)
  }
}

enum WatchContext {
  /// Das Paket aus einem Application Context; `nil` bei allem anderen, auch bei `{"ackd": true}`.
  static func payload(_ context: [String: Any]) -> Data? { context["p"] as? Data }
}

/// Reicht nach, was das iPhone nicht direkt bekam: von jeder Art höchstens eine Nachricht. Die Fehler kommen in
/// beliebiger Reihenfolge und auf beliebigen Threads; eine überholte Bestätigung verfällt.
final class PhoneOutbox: Sendable {
  private let cancel: @Sendable (String) -> Void
  private let transfer: @Sendable (PhoneMessage) -> Void
  /// Zuletzt geschickte Bestätigung. Sie ist die neueste nach `epoch` und `seq`, denn `WatchStore.accept` nennt nie
  /// etwas Älteres als das Gespeicherte; mit jeder anderen fängt das iPhone nichts mehr an.
  private let newestAck = Mutex<PhoneMessage?>(nil)

  /// `cancel` nimmt Wartendes mit diesem Schlüssel zurück, `transfer` reiht ein.
  init(cancel: @escaping @Sendable (String) -> Void, transfer: @escaping @Sendable (PhoneMessage) -> Void) {
    self.cancel = cancel
    self.transfer = transfer
  }

  /// Vor jedem Versuch, `m` zu schicken.
  func sending(_ m: PhoneMessage) {
    if case .ack = m { newestAck.withLock { $0 = m } }
  }

  func queue(_ m: PhoneMessage) {
    newestAck.withLock { newest in
      if case .ack = m, let newest, newest != m { return }
      cancel(m.key)
      transfer(m)
    }
  }
}

@MainActor final class WatchSession: NSObject, PhoneChannel {
  /// Verarbeitet ein Paket; die Pakete kommen der Reihe nach.
  var onPayload: ((Data) async -> Void)?
  /// Wartet auf die Aktivierung.
  private var pending: [PhoneMessage] = []
  private var last: Task<Void, Never>?

  func start() {
    WCSession.default.delegate = self
    WCSession.default.activate()
  }

  func send(_ m: PhoneMessage) {
    Self.outbox.sending(m)
    let session = WCSession.default
    guard session.activationState == .activated else {
      pending.removeAll { $0.key == m.key }
      pending.append(m)
      session.activate()
      return
    }
    // Direkt weckt es das iPhone sofort; sonst stellt das System es später zu.
    guard session.isReachable else { return Self.outbox.queue(m) }
    Self.post(m, over: session)
  }

  /// Das System ruft den Fehler-Rückruf auf einem Hintergrundthread auf: Ohne `@Sendable` und `nonisolated` gälte er als
  /// Teil des Hauptthreads, und Swift bräche dort ab.
  nonisolated static func post(_ m: PhoneMessage, over session: WCSession, queue: @escaping @Sendable (PhoneMessage) -> Void = { WatchSession.outbox.queue($0) }) {
    session.sendMessage(m.dictionary, replyHandler: nil) { @Sendable _ in queue(m) }
  }

  func open(_ id: UUID) async -> OpenResult {
    let session = WCSession.default
    guard session.activationState == .activated, session.isReachable else { return .unreachable }
    return await Self.ask(id, over: session)
  }

  /// Rückrufe `@Sendable`, siehe `post`. Es zählt, was zuerst kommt: Antwort, Fehler oder das Ende der Wartezeit.
  nonisolated static func ask(_ id: UUID, over session: WCSession, limit: Duration = .seconds(15)) async -> OpenResult {
    let (results, next) = AsyncStream.makeStream(of: OpenResult.self, bufferingPolicy: .bufferingOldest(1))
    session.sendMessage(
      OpenResult.request(id), replyHandler: { @Sendable in next.yield(OpenResult(reply: $0)) },
      errorHandler: { @Sendable in next.yield(OpenResult(error: $0)) })
    let timer = Task {
      try await Task.sleep(for: limit)
      next.yield(.failed)
    }
    defer { timer.cancel() }
    for await r in results { return r }
    return .failed
  }

  var latestPayload: Data? {
    let session = WCSession.default
    return session.activationState == .activated ? WatchContext.payload(session.receivedApplicationContext) : nil
  }

  /// Hält einen Start im Hintergrund wach, bis alles angenommen ist (höchstens 10 s).
  func drain() async {
    for _ in 0..<100 {
      let session = WCSession.default
      if session.activationState == .activated, !session.hasContentPending { break }
      try? await Task.sleep(for: .milliseconds(100))
    }
    // Der Rückruf stellt sich hinten an: ihn erst laufen lassen.
    await withCheckedContinuation { c in DispatchQueue.main.async { c.resume() } }
    await last?.value
  }

  nonisolated static let outbox = PhoneOutbox(
    cancel: { key in for t in WCSession.default.outstandingUserInfoTransfers where t.userInfo[key] != nil { t.cancel() } },
    transfer: { WCSession.default.transferUserInfo($0.dictionary) })

  private func activated(_ payload: Data?) {
    if let payload {
      pending.removeAll { $0 == .need }
      receive(payload)
    }
    let waiting = pending
    pending = []
    waiting.forEach(send)
  }

  private func receive(_ payload: Data) {
    let before = last
    last = Task {
      await before?.value
      await onPayload?(payload)
    }
  }
}

/// Die Rückrufe kommen auf einem Hintergrundthread; weiter geht es der Reihe nach auf dem Hauptthread.
extension WatchSession: WCSessionDelegate {
  nonisolated func session(_ session: WCSession, activationDidCompleteWith state: WCSessionActivationState, error: (any Error)?) {
    guard state == .activated else { return }
    let payload = WatchContext.payload(session.receivedApplicationContext)
    DispatchQueue.main.async { MainActor.assumeIsolated { self.activated(payload) } }
  }

  nonisolated func session(_ session: WCSession, didReceiveApplicationContext context: [String: Any]) {
    guard let payload = WatchContext.payload(context) else { return }
    DispatchQueue.main.async { MainActor.assumeIsolated { self.receive(payload) } }
  }
}
