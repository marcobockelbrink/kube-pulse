import Foundation
import UIKit
import UserNotifications

/// Verbindung zu iOS für Push: APNs-Token, Mitteilungen im Vordergrund und Antippen.
/// Das echte Modell kommt über `attach`, sobald die Sitzung steht; ein Antippen,
/// das die App gestartet hat, wartet bis dahin.
@MainActor
final class PushAppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
  /// Im Vordergrund trotzdem als Banner, mit Ton und in der Mitteilungsliste (wie Android).
  nonisolated static let foregroundOptions: UNNotificationPresentationOptions = [.banner, .sound, .list]

  /// APNs-Token als Klein-Hex (so erwartet es der Relay).
  nonisolated static func hex(_ token: Data) -> String {
    token.map { String(format: "%02x", $0) }.joined()
  }

  /// Die eine Sitzung der App. Sie entsteht beim Start und nicht erst mit der Szene: Startet die Uhr die App im
  /// Hintergrund, gibt es keine Szene, die Nachricht braucht aber schon einen Empfänger (`WatchLink`). `lazy`, weil
  /// offen ist, ob iOS zuerst die Szene oder `didFinishLaunching` fragt.
  private(set) lazy var boot = makeBoot()
  var makeBoot: @MainActor () -> Boot = Boot.make
  private weak var session: AppSession?
  private var pendingTap: [AnyHashable: Any]?
  private var pendingWatchTap: UUID?
  /// Token, das vor `attach` kam (Start durch iOS).
  private var pendingToken: String?

  func application(
    _ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
  ) -> Bool {
    UNUserNotificationCenter.current().delegate = self
    if case .ready(let session) = boot { attach(session) }
    return true
  }

  func attach(_ session: AppSession) {
    self.session = session
    if let hex = pendingToken {
      pendingToken = nil
      let model = session.real
      Task { await model.didReceiveAPNsToken(hex) }
    }
    if let tap = pendingTap {
      pendingTap = nil
      session.openFromPush(userInfo: tap)
    }
    if let id = pendingWatchTap {
      pendingWatchTap = nil
      session.openFromWatch(id)
    }
  }

  func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
    let hex = Self.hex(deviceToken)
    guard let model = session?.real else {
      pendingToken = hex
      return
    }
    Task { await model.didReceiveAPNsToken(hex) }
  }

  func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
    // Ohne Token bleibt die Wahl gespeichert; der nächste Vordergrund fragt erneut (höchstens 3 Versuche).
  }

  // Beide Rückrufe bewusst in der Variante mit `completionHandler`, nicht `async`:
  // Bei `nonisolated … async` quittiert Swift auf einem Hintergrundthread, und UIKit
  // bricht dann beim Antippen mit einer Assertion ab (Absturz in Build 13).

  nonisolated func userNotificationCenter(
    _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
    withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
  ) {
    nonisolated(unsafe) let done = completionHandler
    Self.onMain { done(Self.foregroundOptions) }
  }

  nonisolated func userNotificationCenter(
    _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
    withCompletionHandler completionHandler: @escaping () -> Void
  ) {
    let tapped = response.actionIdentifier == UNNotificationDefaultActionIdentifier
    // Nur die Kennung weitergeben (Sendable), nicht das ganze userInfo.
    let cid = tapped ? response.notification.request.content.userInfo["cid"] as? String : nil
    // „prod-1 ansehen“ stammt von der App selbst, nicht vom Relay.
    let own = tapped && response.notification.request.identifier == OpenNotice.identifier
    let watchID = own ? OpenNotice.clusterID(response.notification.request.content.userInfo) : nil
    nonisolated(unsafe) let done = completionHandler
    Self.onMain { [self] in
      if own { opened(fromWatch: watchID) } else if tapped { opened(cid: cid) }
      done()
    }
  }

  /// Angetippt: Cluster öffnen; steht die Sitzung noch nicht (Start durch das Antippen), bis `attach` merken.
  func opened(cid: String?) {
    let info: [AnyHashable: Any] = cid.map { ["cid": $0] } ?? [:]
    if let session { session.openFromPush(userInfo: info) } else { pendingTap = info }
  }

  /// Angetippte Mitteilung „prod-1 ansehen“ (`OpenNotice`), kein Push.
  func opened(fromWatch id: UUID?) {
    guard let id else { return }
    if let session { session.openFromWatch(id) } else { pendingWatchTap = id }
  }

  /// Auf dem Hauptthread ausführen: sofort, wenn wir dort schon sind, sonst eingereiht.
  nonisolated private static func onMain(_ body: @escaping @MainActor () -> Void) {
    if Thread.isMainThread {
      MainActor.assumeIsolated(body)
    } else {
      DispatchQueue.main.async { MainActor.assumeIsolated(body) }
    }
  }
}
