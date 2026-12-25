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

  /// Hinweis statt der Liste; `nil`, wenn es Cluster zu zeigen gibt.
  static func hint(_ content: WatchContent, language: String? = nil) -> String? {
    guard content.clusters.isEmpty else { return nil }
    return switch content.source {
    case .unreadable: WidgetText.string("widget.locked", language: language)
    case .nothing: string("watch.empty", language: language)
    // Das iPhone hat geantwortet, aber ohne Cluster.
    case .phone, .demo: string("watch.noneSelected", language: language)
    }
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
  /// Zeit der Fehler, wenn sie über 60 s älter sind als die Farbe: Dann dürfen sie nicht unter deren „Stand“ stehen.
  let seenAt: Date?

  init(_ cluster: WatchCluster, _ widget: WidgetCluster, now: Date) {
    status = widget.status(at: now)
    faults = cluster.visibleFaults(status: status, now: now)
    more = faults.isEmpty ? 0 : max(0, cluster.moreFaults) + cluster.faults.count - faults.count
    update = cluster.visibleUpdate(status: status, now: now)
    if !faults.isEmpty, let seen = cluster.faultsAt, let at = status.at, at.timeIntervalSince(seen) > 60 { seenAt = seen } else { seenAt = nil }
  }

  /// 0: rot oder gelb, aber ohne bekannte Einzelheiten, oder kein Problem.
  var count: Int { faults.count + more }

  /// Zahl, die neben der Farbe stehen darf; 0, wenn sie älter ist.
  var listed: Int { seenAt == nil ? count : 0 }

  /// „3 Fehler · Stand 22:41“.
  func summary(now: Date, language: String? = nil, timeZone: TimeZone = .current) -> String {
    [listed > 0 ? WatchText.faults(listed, language: language) : nil, WidgetText.stand(status.at, now: now, language: language, timeZone: timeZone)]
      .compactMap { $0 }.joined(separator: " · ")
  }

  /// „8 Fehler, gesehen um 00:31“ über der Fehlerliste.
  func seen(language: String? = nil, timeZone: TimeZone = .current) -> String? {
    guard let seenAt else { return nil }
    let locale = language.map(Locale.init(identifier:)) ?? .current
    let time = seenAt.formatted(Date.FormatStyle(locale: locale, timeZone: timeZone).hour().minute())
    return String(format: WatchText.string("watch.faultsSeen %@ %@", language: language), WatchText.faults(count, language: language), time)
  }

  /// „Rot. Details am iPhone“, wenn es keine Einzelheiten gibt.
  func details(language: String? = nil) -> String? {
    guard faults.isEmpty else { return nil }
    switch status.light {
    case .red: return WatchText.string("watch.details.red", language: language)
    case .yellow: return WatchText.string("watch.details.yellow", language: language)
    default: return nil
    }
  }

  /// Für VoiceOver: Name, Zustand als Wort, Fehlerzahl (nur, wenn sie so alt ist wie die Farbe) oder Fortschritt.
  func spoken(name: String, language: String? = nil) -> String {
    [name, WidgetText.light(status.light, language: language), listed > 0 ? WatchText.faults(listed, language: language) : nil, update]
      .compactMap { $0 }.joined(separator: ", ")
  }
}
