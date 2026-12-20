import Foundation
import KubePulseKit

/// Texte zu Nodes im Detail: „tritt bei“, „in Wartung“, Zähler für die Kopfzeile.
enum NodeText {
  /// „nicht bereit · 3 min“, „tritt bei · 3 min“, „in Wartung · 3 min“; ohne Zeit nur der Zustand.
  static func state(_ kind: NodeKind, since: Date?, now: Date, language: String? = nil) -> String {
    let key: String, withTime: String
    switch kind {
    case .notReady: (key, withTime) = ("detail.notReady", "detail.notReadyFor %@")
    case .joining: (key, withTime) = ("node.joining", "node.joiningFor %@")
    case .maintenance: (key, withTime) = ("node.maintenance", "node.maintenanceFor %@")
    }
    guard let since else { return L10n.string(key, language: language) }
    return L10n.format(withTime, L10n.duration(since: since, now: now, language: language), language: language)
  }

  /// „1 tritt bei“ und „1 in Wartung“ für die Kopfzeile (nur, was es gibt).
  static func groups(_ c: NodeCounts, language: String? = nil) -> [String] {
    var parts: [String] = []
    if c.joining > 0 { parts.append(L10n.format("node.countJoining %lld", c.joining, language: language)) }
    if c.maintenance > 0 { parts.append(L10n.format("node.countMaintenance %lld", c.maintenance, language: language)) }
    return parts
  }
}
