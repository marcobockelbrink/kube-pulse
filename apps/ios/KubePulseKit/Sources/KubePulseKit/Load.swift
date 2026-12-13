import Foundation

/// Kapazität, Reservierung und Verbrauch (`kubepulse.v1.Resources`): CPU in
/// Tausendstel Kernen, Speicher in Bytes. Kapazität ist, was Pods nutzen dürfen;
/// reserviert ist, was der Scheduler vergeben hat. Der Verbrauch ist `nil`, wenn
/// der Cluster keinen meldet (kein Metrics-Server oder abgeschaltet). 0 als
/// Kapazität heißt unbekannt.
public struct ResourceUse: Equatable, Sendable {
  public var cpuCapacityMilli: Int64
  public var cpuRequestedMilli: Int64
  public var cpuUsedMilli: Int64?
  public var memoryCapacityBytes: Int64
  public var memoryRequestedBytes: Int64
  public var memoryUsedBytes: Int64?
  /// Pods, die ihre Reservierung halten, und wie viele Pods Platz haben.
  public var pods: Int
  public var podsCapacity: Int

  public init(
    cpuCapacityMilli: Int64 = 0, cpuRequestedMilli: Int64 = 0, cpuUsedMilli: Int64? = nil,
    memoryCapacityBytes: Int64 = 0, memoryRequestedBytes: Int64 = 0, memoryUsedBytes: Int64? = nil,
    pods: Int = 0, podsCapacity: Int = 0
  ) {
    self.cpuCapacityMilli = cpuCapacityMilli
    self.cpuRequestedMilli = cpuRequestedMilli
    self.cpuUsedMilli = cpuUsedMilli
    self.memoryCapacityBytes = memoryCapacityBytes
    self.memoryRequestedBytes = memoryRequestedBytes
    self.memoryUsedBytes = memoryUsedBytes
    self.pods = pods
    self.podsCapacity = podsCapacity
  }

  /// Vom Agenten, nie ungeprüft: negative Kapazität und Reservierung zählen als
  /// 0 (= unbekannt), negativer Verbrauch als unbekannt.
  public init(_ r: Kubepulse_V1_Resources) {
    self.init(
      cpuCapacityMilli: max(0, r.cpuCapacityMilli), cpuRequestedMilli: max(0, r.cpuRequestedMilli),
      cpuUsedMilli: r.hasCpuUsedMilli && r.cpuUsedMilli >= 0 ? r.cpuUsedMilli : nil,
      memoryCapacityBytes: max(0, r.memoryCapacityBytes), memoryRequestedBytes: max(0, r.memoryRequestedBytes),
      memoryUsedBytes: r.hasMemoryUsedBytes && r.memoryUsedBytes >= 0 ? r.memoryUsedBytes : nil,
      pods: Int(max(0, r.pods)), podsCapacity: Int(max(0, r.podsCapacity)))
  }

  /// CPU: Verbrauch, sonst Reservierung.
  public var cpuShare: LoadShare {
    LoadShare(used: cpuUsedMilli, requested: cpuRequestedMilli, capacity: cpuCapacityMilli)
  }

  /// Speicher: Verbrauch, sonst Reservierung.
  public var memoryShare: LoadShare {
    LoadShare(used: memoryUsedBytes, requested: memoryRequestedBytes, capacity: memoryCapacityBytes)
  }

  /// Belegte Pod-Plätze.
  public var podShare: LoadShare {
    LoadShare(percent: Load.percent(Int64(pods), of: Int64(podsCapacity)), measured: true, requestedPercent: nil)
  }
}

/// Auslastung eines Nodes; der Name ist gesäubert (`EventLog.cleanName`, nie leer).
public struct NodeResourceUse: Equatable, Sendable {
  public var name: String
  public var resources: ResourceUse

  public init(name: String, resources: ResourceUse) {
    self.name = name
    self.resources = resources
  }
}

/// Die gezeigte Zahl eines Tachos oder Balkens: `percent` ist der Verbrauch
/// (`measured`) oder, ohne Messwerte, die Reservierung; `nil` ohne Kapazität.
public struct LoadShare: Equatable, Sendable {
  public var percent: Int?
  public var measured: Bool
  public var requestedPercent: Int?

  public init(percent: Int?, measured: Bool, requestedPercent: Int?) {
    self.percent = percent
    self.measured = measured
    self.requestedPercent = requestedPercent
  }

  init(used: Int64?, requested: Int64, capacity: Int64) {
    let requestedPercent = Load.percent(requested, of: capacity)
    if let used {
      self.init(percent: Load.percent(used, of: capacity), measured: true, requestedPercent: requestedPercent)
    } else {
      self.init(percent: requestedPercent, measured: false, requestedPercent: requestedPercent)
    }
  }

  /// Farbe nach der gezeigten Zahl.
  public var light: Light { Load.light(percent) }

  /// Länge des Bogens bzw. Balkens, 0 bis 1.
  public var fraction: Double { Double(min(max(percent ?? 0, 0), 100)) / 100 }
}

/// Auslastung in Prozent und ihre Farbe. Die Zahlen ändern die Ampel des Clusters nie.
public enum Load {
  /// Ab hier gelb.
  public static let highPercent = 80
  /// Ab hier rot.
  public static let criticalPercent = 90
  /// Größte gezeigte Zahl (mehr als 100 % gibt es nur mit schiefen Daten).
  public static let maxPercent = 999
  /// Höchstens so viele Nodes (der Agent kappt schon bei 20; doppelt hält besser).
  public static let maxNodes = 20

  /// `part` in Prozent von `capacity`, gerundet; `nil` ohne Kapazität. Negatives zählt als 0.
  public static func percent(_ part: Int64, of capacity: Int64) -> Int? {
    guard capacity > 0 else { return nil }
    // Als Kommazahl gerechnet, damit riesige Werte nicht überlaufen.
    let exact = Double(max(part, 0)) * 100 / Double(capacity)
    return Int(min(exact.rounded(), Double(maxPercent)))
  }

  /// Unter 80 % grün, ab 80 % gelb, ab 90 % rot; ohne Zahl grau.
  public static func light(_ percent: Int?) -> Light {
    guard let percent else { return .grey }
    if percent >= criticalPercent { return .red }
    return percent >= highPercent ? .yellow : .green
  }

  /// Nodes in der Reihenfolge des Agenten (die am stärksten ausgelasteten zuerst), höchstens 20.
  public static func nodes(_ sent: [Kubepulse_V1_NodeResources]) -> [NodeResourceUse] {
    sent.prefix(maxNodes).map { NodeResourceUse(name: EventLog.cleanName($0.name), resources: ResourceUse($0.resources)) }
  }
}
