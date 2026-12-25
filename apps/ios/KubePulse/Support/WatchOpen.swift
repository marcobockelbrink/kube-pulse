import Foundation
import KubePulseKit
import UserNotifications

// „Auf dem iPhone zeigen“ auf der Uhr: Das iPhone kann sich nicht selbst öffnen, also zeigt es eine Mitteilung
// „prod-1 ansehen“; ein Tipp darauf öffnet die Cluster-Seite hinter der App-Sperre.

/// Antwort an die Uhr: `{"open": "<Wert>"}`.
enum WatchOpenAnswer: String, Sendable {
  case shown
  /// Mitteilungen sind nicht erlaubt; gefragt wird hier nie.
  case off
  /// Cluster unbekannt oder vom System abgelehnt.
  case failed

  var dictionary: [String: Any] { ["open": rawValue] }
}

struct OpenNotice: Equatable, Sendable {
  /// Immer dieselbe Kennung: Mehrmals tippen ersetzt die Mitteilung.
  static let identifier = "kp.watch.open"
  private static let key = "watchOpen"
  let clusterID: UUID
  let name: String

  var request: UNNotificationRequest {
    let c = UNMutableNotificationContent()
    c.title = L10n.format("watch.open.title %@", name)
    c.body = L10n.string("watch.open.body")
    c.sound = .default
    c.userInfo = [Self.key: clusterID.uuidString]
    return UNNotificationRequest(identifier: Self.identifier, content: c, trigger: nil)
  }

  static func clusterID(_ userInfo: [AnyHashable: Any]) -> UUID? {
    (userInfo[key] as? String).flatMap(UUID.init(uuidString:))
  }
}

/// Mitteilungen des Systems, in Tests eine Attrappe.
protocol OpenNoticeCenter: Sendable {
  /// Dürfen Mitteilungen jetzt erscheinen? Fragt den Nutzer nie.
  func canShow() async -> Bool
  func post(_ notice: OpenNotice) async throws
  /// Entfernter Cluster: Seine Mitteilung nennt ihn sonst weiter und öffnet nichts mehr.
  func removeOpenNotice(for id: UUID) async
}

extension SystemNotifications: OpenNoticeCenter {
  func canShow() async -> Bool {
    guard await status() == .allowed else { return false }
    // Erlaubt, aber in den Einstellungen alle Arten abgewählt: Dann erschiene nichts.
    let s = await UNUserNotificationCenter.current().notificationSettings()
    return [s.alertSetting, s.lockScreenSetting, s.notificationCenterSetting].contains(.enabled)
  }

  func removeOpenNotice(for id: UUID) async {
    let center = UNUserNotificationCenter.current()
    let shown = await center.deliveredNotifications().map(\.request)
    guard shown.contains(where: { $0.identifier == OpenNotice.identifier && OpenNotice.clusterID($0.content.userInfo) == id }) else { return }
    center.removeDeliveredNotifications(withIdentifiers: [OpenNotice.identifier])
  }

  func post(_ notice: OpenNotice) async throws { try await UNUserNotificationCenter.current().add(notice.request) }
}
