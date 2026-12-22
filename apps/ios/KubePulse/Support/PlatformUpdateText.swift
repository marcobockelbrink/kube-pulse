import Foundation
import KubePulseKit

/// Texte zum Plattform-Update (Entwurf `2026-12-22-platform-update-design.md`, Abschnitt „Apps“).
/// Ohne brauchbare Gesamtzahl (`total` 0) fällt der Teil mit den Zahlen weg.
enum PlatformUpdateText {
  /// Kopf, großer Satz: „Plattform-Update läuft · 3 von 14 Knoten fertig“.
  static func headline(_ u: PlatformUpdate, language: String? = nil) -> String {
    u.total > 0
      ? L10n.format("platformUpdate.headlineTotal %lld %lld", u.done, u.total, language: language)
      : L10n.string("platformUpdate.headline", language: language)
  }

  /// Vorlesen: „Plattform-Update läuft, 3 von 14 Knoten fertig“.
  static func spoken(_ u: PlatformUpdate, language: String? = nil) -> String {
    u.total > 0
      ? L10n.format("platformUpdate.spokenTotal %lld %lld", u.done, u.total, language: language)
      : L10n.string("platformUpdate.headline", language: language)
  }

  /// Zeile in der Übersicht: „Update läuft · 3 von 14“.
  static func row(_ u: PlatformUpdate, language: String? = nil) -> String {
    u.total > 0
      ? L10n.format("platformUpdate.rowTotal %lld %lld", u.done, u.total, language: language)
      : L10n.string("platformUpdate.row", language: language)
  }

  /// Für die Anzeige: „3 von 14“ / „3 of 14“ bricht nie mitten in der Zahlengruppe um (geschützte Leerzeichen).
  /// Die Texte oben bleiben mit gewöhnlichen Leerzeichen; nur die Ansichten rufen das auf.
  static func unbreakable(_ text: String) -> String {
    text.replacingOccurrences(
      of: #"(\d+) (von|of) (\d+)"#, with: "$1\u{00A0}$2\u{00A0}$3", options: .regularExpression)
  }

  /// Titel der Karte: „Plattform-Update“.
  static func cardTitle(language: String? = nil) -> String { L10n.string("platformUpdate.cardTitle", language: language) }

  /// Stand der Karte: „3 von 14 fertig“; ohne Gesamtzahl leer.
  static func cardProgress(_ u: PlatformUpdate, language: String? = nil) -> String {
    u.total > 0 ? L10n.format("platformUpdate.cardProgress %lld %lld", u.done, u.total, language: language) : ""
  }

  /// Beginn der Karte: „seit 17:21“ (wie an den Pods); ohne Beginn leer.
  static func cardSince(_ u: PlatformUpdate, now: Date, language: String? = nil, calendar: Calendar = .current) -> String {
    guard let since = u.since else { return "" }
    // Englisch setzt das System vor „PM“ ein schmales geschütztes Leerzeichen (U+202F); die Karte zeigt ein
    // gewöhnliches, wie im Entwurf („since 5:21 PM“).
    return ProblemText.since(since, now: now, language: language, calendar: calendar)
      .replacingOccurrences(of: "\u{202F}", with: " ").replacingOccurrences(of: "\u{00A0}", with: " ")
  }
}
