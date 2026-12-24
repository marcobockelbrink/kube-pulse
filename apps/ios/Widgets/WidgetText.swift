import Foundation
import KubePulseCore

/// Texte der Widgets, auch für die Uhr (eigener Katalog: Eine Erweiterung sieht die Texte der App nicht).
enum WidgetText {
  private final class Token {}

  static func string(_ key: String, language: String? = nil) -> String {
    bundle(language).localizedString(forKey: key, value: nil, table: nil)
  }

  static func format(_ key: String, _ args: any CVarArg..., language: String? = nil) -> String {
    String(format: string(key, language: language), locale: language.map(Locale.init(identifier:)) ?? .current, arguments: args)
  }

  private static func bundle(_ language: String?) -> Bundle {
    let own = Bundle(for: Token.self)
    guard let language, let p = own.path(forResource: language, ofType: "lproj"), let b = Bundle(path: p) else { return own }
    return b
  }

  static func light(_ l: WidgetLight, language: String? = nil) -> String { string("widget.light.\(l.rawValue)", language: language) }

  /// „Stand 14:32“, an einem anderen Tag „Stand 22.12., 14:32“; ohne Stand „Noch kein Stand“.
  static func stand(_ at: Date?, now: Date, language: String? = nil, timeZone: TimeZone = .current) -> String {
    guard let at else { return string("widget.noStand", language: language) }
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = timeZone
    var style = Date.FormatStyle(locale: language.map(Locale.init(identifier:)) ?? .current, timeZone: timeZone)
      .hour().minute()
    if !cal.isDate(at, inSameDayAs: now) { style = style.day().month(.twoDigits) }
    return format("widget.stand %@", at.formatted(style), language: language)
  }

  /// Ohne Clusternamen, für den Sperrbildschirm: „1 rot · 1 gelb · 3 grün“, schlimmste zuerst.
  /// `limit`: höchstens so viele Zustände, die schlimmsten zuerst (der Rest wäre abgeschnitten).
  static func counts(_ rows: [WidgetBoard.Row], limit: Int = .max, language: String? = nil) -> String {
    let order: [WidgetLight] = [.red, .yellow, .unreachable, .stale, .updating, .green, .sleeping]
    return order.compactMap { l in
      let n = rows.filter { $0.status.light == l }.count
      return n == 0 ? nil : "\(n) \(string("widget.count.\(l.rawValue)", language: language))"
    }.prefix(limit).joined(separator: " · ")
  }

  /// Großer Satz: „Alles grün“, sonst der Zustand des schlimmsten Clusters.
  static func headline(_ worst: WidgetLight?, language: String? = nil) -> String {
    switch worst {
    case nil: string("widget.empty", language: language)
    case .green?: string("widget.allGreen", language: language)
    case let l?: light(l, language: language)
    }
  }
}
