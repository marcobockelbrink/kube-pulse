import Foundation

/// Ampelfarbe eines Clusters oder der Gesamtansicht. Die Reihenfolge ist die Schwere:
/// rot > gelb > grau > grün. Grün gibt es nur mit frischen Daten.
public enum Light: Int, Comparable, Codable, Sendable {
  case green, grey, yellow, red

  public static func < (a: Light, b: Light) -> Bool { a.rawValue < b.rawValue }
}

public enum ClusterState: Sendable {
  /// Letzter Puls des Agenten; `receivedAt` ist die lokale Empfangszeit.
  case live(Kubepulse_V1_Pulse, receivedAt: Date)
  case noConnection
  case loginRequired
  case deviceExpired
  /// Der Agent lehnt den Zugriff ab (RBAC: keine Berechtigung).
  case notAuthorized
  /// Der Agent verlangt eine neuere App (mindestens diese Protokollstufe).
  case updateRequired(minAppLevel: Int32)
  /// Der Agent ist älter als die App mindestens braucht.
  case agentTooOld
  /// Nur eingeladene Geräte: Zugang entzogen (Eintrag gelöscht oder Zertifikat gesperrt);
  /// endgültig bis zu einer neuen Einladung.
  case accessRevoked
}

/// Obergrenze für das vom Agenten gemeldete Intervall; schützt davor, dass ein
/// riesiger Wert die Veraltung abschaltet.
public let maxPulseIntervalSeconds: Int32 = 300
/// So weit darf die Empfangszeit „in der Zukunft“ liegen (Uhrenabweichung), bevor
/// wir von einer zurückgestellten Uhr ausgehen und die Daten als veraltet werten.
public let clockSkewToleranceSeconds: Double = 5

/// Veraltet, wenn seit dem lokalen Empfang mehr als 2 × Intervall + 10 s vergangen sind
/// (Intervall <= 0 zählt wie 30 s, also 70 s; höchstens 300 s Intervall). Liegt der
/// Empfang mehr als 5 s in der Zukunft der Geräteuhr, gilt er als veraltet (Uhr
/// zurückgestellt). Der Zeitstempel im Puls fließt nie ein.
public func isStale(receivedAt: Date, intervalSeconds: Int32, now: Date) -> Bool {
  let interval = Double(intervalSeconds > 0 ? min(intervalSeconds, maxPulseIntervalSeconds) : 30)
  let age = now.timeIntervalSince(receivedAt)
  return age < -clockSkewToleranceSeconds || age > 2 * interval + 10
}

public func light(of state: ClusterState, now: Date) -> Light {
  switch state {
  case .live(let pulse, let receivedAt):
    if isStale(receivedAt: receivedAt, intervalSeconds: pulse.intervalSeconds, now: now) { return .grey }
    switch pulse.status {
    case .green: return .green
    case .yellow: return .yellow
    case .red: return .red
    default: return .grey
    }
  case .noConnection, .loginRequired, .deviceExpired, .notAuthorized, .updateRequired, .agentTooOld, .accessRevoked:
    return .grey
  }
}

/// Der schlimmste Zustand gewinnt; ohne Cluster grau.
public func overall(_ states: [ClusterState], now: Date) -> Light {
  states.map { light(of: $0, now: now) }.max() ?? .grey
}
