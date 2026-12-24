import Foundation
import KubePulseKit

/// Texte zum Abschnitt „Cluster“ (Entwurf `2026-12-23-cluster-versions-design.md`).
enum ClusterInfoText {
  /// „Neuer Patch: v1.35.12“ oder „Aktueller Patch“; `nil`, wenn nichts dazu bekannt ist.
  static func patch(_ info: ClusterInfo, now: Date, language: String? = nil) -> String? {
    switch info.patch(now: now) {
    case .newer(let v)?: L10n.format("clusterInfo.newerPatch %@", v.hasPrefix("v") ? v : "v" + v, language: language)
    case .current?: L10n.string("clusterInfo.currentPatch", language: language)
    case nil: nil
    }
  }

  /// „Support bis 28. Feb. 2027“, danach „Support endete am …“; bei Anbieter-Versionen als Angabe des Projekts.
  static func support(_ info: ClusterInfo, now: Date, language: String? = nil) -> String? {
    guard let ends = info.supportEnds else { return nil }
    // Der Tag ist als Mitternacht UTC gemeint, sonst stünde westlich davon der Vortag da.
    var style = Date.FormatStyle(date: .abbreviated, time: .omitted, timeZone: .gmt)
    if let language { style = style.locale(Locale(identifier: language)) }
    let key = switch (info.managed, info.supportEnded(now: now)) {
    case (false, false): "clusterInfo.supportUntil %@"
    case (false, true): "clusterInfo.supportEnded %@"
    case (true, false): "clusterInfo.projectSupportUntil %@"
    case (true, true): "clusterInfo.projectSupportEnded %@"
    }
    return L10n.format(key, ends.formatted(style), language: language)
  }

  /// Je Version eine Zeile „12 × v1.35.6“, am Ende „+2 weitere“.
  static func lines(_ counts: [ClusterInfo.Count], hidden: Int, language: String? = nil) -> [String] {
    var out = counts.map { "\($0.nodes) × \($0.version)" }
    if hidden > 0 { out.append(L10n.format("clusterInfo.more %lld", hidden, language: language)) }
    return out
  }

  /// Dasselbe zum Vorlesen: „12 Nodes: v1.35.6“.
  static func spoken(_ counts: [ClusterInfo.Count], hidden: Int, language: String? = nil) -> String {
    var out = counts.map { L10n.format("clusterInfo.spokenCount %lld %@", $0.nodes, $0.version, language: language) }
    if hidden > 0 { out.append(L10n.format("clusterInfo.more %lld", hidden, language: language)) }
    return out.joined(separator: ", ")
  }
}
