import Foundation
import KubePulseKit
import UserNotifications
import WidgetKit

/// Setzt Name, Status und (falls an) Details in die Mitteilung, bei Hinweisen (Sicherheitslücken) Anzahl,
/// Stufe und Kurztext. Liest nur die Keychain
/// (geteilte Gruppe der App), kein Netz, keine Logs mit Inhalten. Alles, was nicht passt,
/// bleibt beim allgemeinen Text des Relays.
final class NotificationService: UNNotificationServiceExtension, @unchecked Sendable {
  private var deliver: ((UNNotificationContent) -> Void)?
  private var original: UNNotificationContent?
  private let lock = NSLock()

  override func didReceive(
    _ request: UNNotificationRequest, withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void
  ) {
    lock.withLock {
      deliver = contentHandler
      original = request.content
    }
    // Nur die Felder des Relays über die Grenze (Sendable), nicht das ganze userInfo; `n` (Zahl) als Text.
    let info = request.content.userInfo
    let fields = ["cid", "st", "d", "k", "lvl", "n"].reduce(into: [String: String]()) { r, k in
      if k == "n" {
        if let n = info[k] as? NSNumber, CFGetTypeID(n) != CFBooleanGetTypeID() { r[k] = n.stringValue }
      } else {
        r[k] = info[k] as? String
      }
    }
    nonisolated(unsafe) let out = request.content.mutableCopy() as? UNMutableNotificationContent
    // Sprache des Geräts (die Extension hat keine .lproj-Ordner).
    let language = Locale.preferredLanguages.first ?? "en"
    Task {
      var entry: PushEntry?
      if let cid = fields["cid"], PushNotice.isClusterID(cid), let group = Self.accessGroup() {
        let store = SecureStore(accessGroup: group)
        entry = try? await PushVault(store: store).entry(clusterID: cid)
        // Statusmitteilung: Die Widgets fragen gleich selbst beim Relay nach (diese Erweiterung bleibt ohne Netz).
        if let notice = PushNotice(userInfo: fields), notice.status?.isNotice != true,
          (try? await WidgetVault(store: store).mark(pushFor: cid, at: Date())) == true
        {
          WidgetCenter.shared.reloadAllTimelines()
        }
      }
      let r = PushRewrite.content(userInfo: fields, entry: entry, language: language)
      guard let out else { return serviceExtensionTimeWillExpire() }
      out.title = r.title
      out.body = r.body
      if let thread = r.thread { out.threadIdentifier = thread }
      finish(out)
    }
  }

  override func serviceExtensionTimeWillExpire() {
    if let c = lock.withLock({ original }) { finish(c) }
  }

  /// Liefert genau einmal aus.
  private func finish(_ c: UNNotificationContent) {
    let handler: ((UNNotificationContent) -> Void)? = lock.withLock {
      defer { deliver = nil }
      return deliver
    }
    handler?(c)
  }

  /// Gleiche Gruppe wie die App (`KPKeychainAccessGroup` in Info.plist).
  private static func accessGroup() -> String? {
    guard let g = Bundle.main.object(forInfoDictionaryKey: "KPKeychainAccessGroup") as? String,
      !g.contains("$("), g.hasSuffix("io.github.marcobockelbrink.kubepulse.shared")
    else { return nil }
    return g
  }
}
