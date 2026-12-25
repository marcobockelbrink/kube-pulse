import Foundation
import KubePulseCore

/// Eigene Texte der Uhr (`Watch.xcstrings`); Farben, „Stand“ und „+N weitere“ kommen aus `WidgetText`.
enum WatchText {
  private final class Token {}

  static func string(_ key: String, language: String? = nil) -> String {
    bundle(language).localizedString(forKey: key, value: nil, table: "Watch")
  }

  static func faults(_ n: Int, language: String? = nil) -> String { format("watch.faults %lld", n, language: language) }

  static func format(_ key: String, _ n: Int, language: String? = nil) -> String {
    String(format: string(key, language: language), locale: language.map(Locale.init(identifier:)) ?? .current, n)
  }

  private static func bundle(_ language: String?) -> Bundle {
    let own = Bundle(for: Token.self)
    guard let language, let p = own.path(forResource: language, ofType: "lproj"), let b = Bundle(path: p) else { return own }
    return b
  }
}

/// Was zu einem Cluster jetzt gezeigt wird; gerechnet wird nur im Kern.
struct ClusterFacts {
  let status: WidgetStatus
  let faults: [WatchFault]
  /// Weitere Fehler, für die es keine Zeile gibt.
  let more: Int
  let update: String?

  init(_ cluster: WatchCluster, _ widget: WidgetCluster, now: Date) {
    status = widget.status(at: now)
    faults = cluster.visibleFaults(status: status, now: now)
    more = faults.isEmpty ? 0 : max(0, cluster.moreFaults) + cluster.faults.count - faults.count
    update = cluster.visibleUpdate(status: status, now: now)
  }

  /// 0: rot oder gelb, aber ohne bekannte Einzelheiten, oder kein Problem.
  var count: Int { faults.count + more }

  /// „Rot. Details am iPhone“, wenn es keine Einzelheiten gibt.
  func details(language: String? = nil) -> String? {
    guard faults.isEmpty else { return nil }
    switch status.light {
    case .red: return WatchText.string("watch.details.red", language: language)
    case .yellow: return WatchText.string("watch.details.yellow", language: language)
    default: return nil
    }
  }

  /// Für VoiceOver: Name, Zustand als Wort, Fehlerzahl oder Fortschritt.
  func spoken(name: String, language: String? = nil) -> String {
    [name, WidgetText.light(status.light, language: language), count > 0 ? WatchText.faults(count, language: language) : nil, update]
      .compactMap { $0 }.joined(separator: ", ")
  }
}
