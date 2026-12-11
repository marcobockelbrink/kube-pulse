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

  private weak var session: AppSession?
  private var pendingTap: [AnyHashable: Any]?
  /// Token, das vor `attach` kam (Start durch iOS).
  private var pendingToken: String?

  func application(
    _ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
  ) -> Bool {
    UNUserNotificationCenter.current().delegate = self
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

  nonisolated func userNotificationCenter(
    _ center: UNUserNotificationCenter, willPresent notification: UNNotification
  ) async -> UNNotificationPresentationOptions {
    Self.foregroundOptions
  }

  nonisolated func userNotificationCenter(
    _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse
  ) async {
    guard response.actionIdentifier == UNNotificationDefaultActionIdentifier else { return }
    // Nur die Kennung weitergeben (Sendable), nicht das ganze userInfo.
    let cid = response.notification.request.content.userInfo["cid"] as? String
    await MainActor.run {
      let info: [AnyHashable: Any] = cid.map { ["cid": $0] } ?? [:]
      if let session { session.openFromPush(userInfo: info) } else { pendingTap = info }
    }
  }
}
