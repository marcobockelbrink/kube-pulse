import SwiftProtobuf
import Foundation

/// Wie die App einen Eintrag der Liste „nicht bereite Nodes“ zeigt. Ältere Agenten und unbekannte Werte
/// (`NODE_STATE_UNSPECIFIED`) gelten als nicht bereit.
public enum NodeKind: Equatable, Sendable {
  case notReady, joining, maintenance

  public init(_ state: Kubepulse_V1_NodeState) {
    switch state {
    case .joining: self = .joining
    case .maintenance: self = .maintenance
    case .unspecified, .notReady, .UNRECOGNIZED: self = .notReady
    }
  }
}

/// Zähler der Nodes für die Kopfzeile („4/5 bereit · 1 tritt bei“). Die Zahlen „tritt bei“ und „in Wartung“ kommen
/// vom Agenten, dem die App nicht blind traut: Sie sind nie negativ und zusammen nie größer als die Zahl der
/// nicht bereiten Nodes.
public struct NodeCounts: Equatable, Sendable {
  public let ready: Int
  public let total: Int
  public let joining: Int
  public let maintenance: Int

  public static let maxCount = 1_000_000

  public init(ready: Int, total: Int, joining: Int, maintenance: Int) {
    self.ready = ready
    self.total = total
    self.joining = joining
    self.maintenance = maintenance
  }

  public init(_ p: Kubepulse_V1_Pulse) {
    let total = min(max(0, Int(p.nodesTotal)), Self.maxCount)
    let ready = min(max(0, Int(p.nodesReady)), total)
    let notReady = total - ready
    let joining = min(max(0, Int(p.nodesJoining)), notReady)
    let maintenance = min(max(0, Int(p.nodesMaintenance)), notReady - joining)
    self.init(ready: ready, total: total, joining: joining, maintenance: maintenance)
  }

  /// Nicht bereite Nodes, die weder beitreten noch in Wartung sind: die einzigen, die die Ampel rot färben.
  public var notReady: Int { total - ready - joining - maintenance }
}

/// Anlaufzeit neuer Nodes und Wartungsfrist gesperrter Nodes eines Clusters (`GetClusterSettings`).
public struct ClusterGrace: Equatable, Sendable {
  public static let joinRange = 2...60
  public static let maintenanceRange = 5...240

  public var joinMinutes: Int
  public var maintenanceMinutes: Int
  /// 0: Standardwerte, nie gespeichert.
  public var version: Int64
  /// Dieses Gerät darf die Werte ändern (nur Anmeldung per OIDC).
  public var editable: Bool
  /// Beim Relay abgelegt; `false`: gilt nur bis zum Neustart des Agenten.
  public var persisted: Bool

  public init(joinMinutes: Int, maintenanceMinutes: Int, version: Int64, editable: Bool, persisted: Bool) {
    self.joinMinutes = joinMinutes
    self.maintenanceMinutes = maintenanceMinutes
    self.version = version
    self.editable = editable
    self.persisted = persisted
  }

  /// Standard des Agenten (10 und 30 Minuten), gesperrt.
  public static let defaults = ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 0, editable: false, persisted: false)

  /// Ganze Minuten, in den Bereich gezogen (der Agent prüft selbst; die App traut ihm nicht blind).
  public init(_ s: Kubepulse_V1_ClusterSettings) {
    func minutes(_ d: SwiftProtobuf.Google_Protobuf_Duration, _ range: ClosedRange<Int>) -> Int {
      let m = d.seconds / 60
      return Int(min(max(m, Int64(range.lowerBound)), Int64(range.upperBound)))
    }
    self.init(
      joinMinutes: minutes(s.joinGrace, Self.joinRange), maintenanceMinutes: minutes(s.maintenanceGrace, Self.maintenanceRange),
      version: max(0, s.version), editable: s.editable, persisted: s.persisted)
  }

  public var isValid: Bool { Self.joinRange.contains(joinMinutes) && Self.maintenanceRange.contains(maintenanceMinutes) }
}

/// Fehler beim Lesen und Speichern der Einstellungen.
public enum ClusterSettingsError: Error, Equatable, Sendable {
  /// Älterer Agent ohne die Aufrufe: Der Abschnitt entfällt.
  case unsupported
  /// Eingeladene Geräte dürfen nichts ändern.
  case notAllowed
  /// Zwischenzeitlich geändert (anderes Gerät, andere Replika): neu laden.
  case changed
  /// Werte außerhalb der Bereiche.
  case invalid
  /// Zu viele Änderungen in kurzer Zeit (RESOURCE_EXHAUSTED): gleich noch einmal versuchen.
  case rateLimited
}

/// Quelle für die Einstellungen (in der App `AgentConnection`, in Tests ersetzbar).
public protocol ClusterSettingsSource: Sendable {
  func clusterSettings(accessToken: String) async throws -> ClusterGrace
  func setClusterSettings(joinMinutes: Int, maintenanceMinutes: Int, baseVersion: Int64, accessToken: String) async throws -> ClusterGrace
}
