import Foundation

/// Links auf die Kube-Puls-Webseite; Deutsch für deutsche Geräte, sonst Englisch.
enum SiteLinks {
  static let base = URL(string: "https://kube-puls.bockelbrink.net")!
  static let github = URL(string: "https://github.com/marcobockelbrink/kube-pulse")!

  static func privacy(for locale: Locale = .current) -> URL {
    page(german: "datenschutz/", english: "en/privacy/", locale: locale)
  }

  static func imprint(for locale: Locale = .current) -> URL {
    page(german: "impressum/", english: "en/imprint/", locale: locale)
  }

  private static func page(german: String, english: String, locale: Locale) -> URL {
    URL(string: locale.language.languageCode == .german ? german : english, relativeTo: base)!.absoluteURL
  }
}

/// Versionszeile ganz unten im Einstellungsblatt.
enum AppInfo {
  static func versionLine(info: [String: Any]?) -> String {
    let v = info?["CFBundleShortVersionString"] as? String ?? "?"
    let b = info?["CFBundleVersion"] as? String ?? "?"
    return "Kube Puls \(v) (Build \(b))"
  }
}

/// Agent-Version eines Clusters; ältere Agents liefern keine.
enum AgentVersionText {
  static func display(_ raw: String?) -> String {
    guard let raw, !raw.isEmpty else { return String(localized: "cluster.agentVersionUnknown") }
    return raw
  }
}
