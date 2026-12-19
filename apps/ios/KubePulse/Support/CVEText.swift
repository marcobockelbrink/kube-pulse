import Foundation
import KubePulseKit

/// Texte zu Sicherheitslücken im Detail und in den Einstellungen.
enum CVEText {
  /// „niedrig“, „mittel“, „hoch“, „kritisch“.
  static func level(_ l: CVELevel, language: String? = nil) -> String {
    L10n.string("cve.level.\(l.rawValue)", language: language)
  }

  /// „1.31.2 (3 Nodes), 1.31.4 → behoben in 1.31.6“; ohne Node-Zahl beim API-Server.
  static func versions(_ v: Vulnerability, language: String? = nil) -> String {
    let current = v.current.map { c -> String in
      switch c.nodes {
      case 0: return c.version
      case 1: return "\(c.version) (\(L10n.string("cve.oneNode", language: language)))"
      default: return "\(c.version) (\(L10n.format("cve.nodes %lld", c.nodes, language: language)))"
      }
    }.joined(separator: ", ")
    let fix = v.fixed.isEmpty
      ? L10n.string("cve.noFix", language: language)
      : L10n.format("cve.fixedIn %@", v.fixed.joined(separator: ", "), language: language)
    return current.isEmpty ? fix : "\(current) → \(fix)"
  }

  /// Schlüssel der Auswahl „aus / ab mittel / ab hoch / ab kritisch“.
  static func thresholdKey(_ t: CVEThreshold) -> String {
    t == .off ? "push.cve.off" : "push.cve.\(t.rawValue)"
  }
}
