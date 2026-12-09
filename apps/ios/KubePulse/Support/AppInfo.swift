import Foundation

/// Links auf die Kube-Puls-Webseite in der Sprache der App-Texte: Deutsch für
/// deutsche Texte, sonst Englisch.
enum SiteLinks {
  static let base = URL(string: "https://kube-puls.bockelbrink.net")!
  static let github = URL(string: "https://github.com/marcobockelbrink/kube-pulse")!

  /// Sprache, in der die App ihre Texte gerade zeigt (z. B. "de", "en").
  static var appLanguage: String { Bundle.main.preferredLocalizations.first ?? "en" }

  static func privacy(language: String = appLanguage) -> URL {
    page(german: "datenschutz/", english: "en/privacy/", language: language)
  }

  static func imprint(language: String = appLanguage) -> URL {
    page(german: "impressum/", english: "en/imprint/", language: language)
  }

  private static func page(german: String, english: String, language: String) -> URL {
    let isGerman = Locale.Language(identifier: language).languageCode == .german
    return URL(string: isGerman ? german : english, relativeTo: base)!.absoluteURL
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
