import Foundation

/// Ampelfarbe eines Clusters oder der Gesamtansicht. Die Reihenfolge ist die Schwere:
/// rot > gelb > grau > grün. Grün gibt es nur mit frischen Daten.
public enum Light: Int, Comparable, Codable, Sendable {
  case green, grey, yellow, red

  public static func < (a: Light, b: Light) -> Bool { a.rawValue < b.rawValue }
}

/// So weit darf die Empfangszeit „in der Zukunft“ liegen (Uhrenabweichung), bevor
/// wir von einer zurückgestellten Uhr ausgehen und die Daten als veraltet werten.
package let clockSkewToleranceSeconds: Double = 5
