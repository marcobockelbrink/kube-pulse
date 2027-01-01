import Foundation

/// Links auf die Kube-Puls-Webseite in der Sprache der App-Texte: Deutsch für
/// deutsche Texte, sonst Englisch.
enum SiteLinks {
  static let base = URL(string: "https://kube-pulse.app")!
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

/// Adresse des Relay-Servers (Feedback). Die App spricht ihn nur an, wenn
/// jemand Feedback absendet.
enum RelayLinks {
  static let base = URL(string: "https://api.kube-puls.bockelbrink.net")!
}

/// Versionszeile ganz unten im Einstellungsblatt.
enum AppInfo {
  static func versionLine(info: [String: Any]?) -> String {
    let v = info?["CFBundleShortVersionString"] as? String ?? "?"
    let b = info?["CFBundleVersion"] as? String ?? "?"
    return "Kube Pulse \(v) (Build \(b))"
  }

  /// Kurzform für Feedback, z. B. "1.2 (7)".
  static func shortVersion(info: [String: Any]?) -> String {
    let v = info?["CFBundleShortVersionString"] as? String ?? "?"
    let b = info?["CFBundleVersion"] as? String ?? "?"
    return "\(v) (\(b))"
  }
}

/// Agent-Version eines Clusters; ältere Agents liefern keine.
enum AgentVersionText {
  static func display(_ raw: String?) -> String {
    guard let raw, !raw.isEmpty else { return String(localized: "cluster.agentVersionUnknown") }
    return raw
  }
}

/// Update-Hinweis (Idee 2): Haupt- und Nebennummer des Agenten kleiner als die
/// der App → Badge in der Übersicht. Patch-Nummer zählt nicht; leere/unlesbare
/// Agent-Version → kein Hinweis.
enum AgentUpdate {
  /// Abschnitt „Agent aktualisieren“ der Homepage in der App-Sprache: Deutsch auf
  /// der deutschen Startseite, alles andere auf der englischen Seite.
  static func link(language: String) -> URL {
    let isGerman = Locale.Language(identifier: language).languageCode == .german
    return URL(string: isGerman ? "https://kube-pulse.app/de/#update" : "https://kube-pulse.app/en/#update")!
  }

  /// Link in der Sprache der App-Texte (wie Datenschutz und Impressum).
  static var currentLink: URL { link(language: SiteLinks.appLanguage) }

  /// Hinweis zeigen? In der Demo nie (ihre Cluster laufen mit einem erfundenen, alten Agenten).
  static func showHint(agent: String?, app: String, isDemo: Bool) -> Bool {
    !isDemo && needsUpdate(agent: agent, app: app)
  }

  /// Eigene App-Version, z. B. "1.2".
  static var appVersion: String {
    (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String) ?? "0"
  }

  static func needsUpdate(agent: String?, app: String) -> Bool {
    guard let a = parse(agent ?? ""), let b = parse(app) else { return false }
    return a.0 < b.0 || (a.0 == b.0 && a.1 < b.1)
  }

  /// „1.2.3“, „1.2“, „1.2.3-dev“, „1.2+build“ → (1, 2); sonst nil.
  private static func parse(_ v: String) -> (Int, Int)? {
    let core = v.split(separator: "+", maxSplits: 1).first?.split(separator: "-", maxSplits: 1).first ?? ""
    // Ein unlesbarer Teil („v1“, „x“) heißt „unbekannt“, nicht „ältere Version“.
    let parts = core.split(separator: ".", omittingEmptySubsequences: false)
    let numbers = parts.compactMap { Int($0) }
    guard numbers.count == parts.count, numbers.count >= 2 else { return nil }
    return (numbers[0], numbers[1])
  }
}
