import Foundation

/// Ampelfarbe eines Clusters oder der Gesamtansicht. Die Reihenfolge ist die Schwere:
/// rot > gelb > grau > grün. Grün gibt es nur mit frischen Daten.
public enum Light: Int, Comparable, Sendable {
  case green, grey, yellow, red

  public static func < (a: Light, b: Light) -> Bool { a.rawValue < b.rawValue }
}

public enum ClusterState: Sendable {
  /// Letzter Puls des Agenten; `receivedAt` ist die lokale Empfangszeit.
  case live(Kubepulse_V1_Pulse, receivedAt: Date)
  case noConnection
  case loginRequired
  case deviceExpired
}

/// Veraltet, wenn seit dem lokalen Empfang mehr als 2 × Intervall + 10 s vergangen sind
/// (Intervall <= 0 zählt wie 30 s, also 70 s). Der Zeitstempel im Puls fließt nie ein.
public func isStale(receivedAt: Date, intervalSeconds: Int32, now: Date) -> Bool {
  let interval: Double = intervalSeconds > 0 ? Double(intervalSeconds) : 30
  return now.timeIntervalSince(receivedAt) > 2 * interval + 10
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
  case .noConnection, .loginRequired, .deviceExpired:
    return .grey
  }
}

/// Der schlimmste Zustand gewinnt; ohne Cluster grau.
public func overall(_ states: [ClusterState], now: Date) -> Light {
  states.map { light(of: $0, now: now) }.max() ?? .grey
}
