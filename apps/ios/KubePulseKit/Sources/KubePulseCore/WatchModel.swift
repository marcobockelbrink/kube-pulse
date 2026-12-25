import CryptoKit
import Foundation

// Was das Handy der Uhr gibt. Nie dabei: `subscribe_key`, `detail_key`, Zertifikate und Anmelde-Tokens.

/// Ein Fehler in Kurzform, z. B. „api“ und „startet ständig neu“.
public struct WatchFault: Codable, Equatable, Sendable {
  public var subject: String
  public var text: String
  public init(subject: String, text: String) {
    self.subject = subject
    self.text = text
  }
}

/// Lesezugang der Uhr zum Stand eines Clusters beim Relay (`RelayStateClient`).
public struct WatchRelayAccess: Codable, Equatable, Sendable {
  public var url: URL
  public var clusterID, deviceID: String
  /// Nur der abgeleitete Leseschlüssel (`stateReadKey`), nie der `subscribe_key`.
  public var readKey: Data
  public init(url: URL, clusterID: String, deviceID: String, readKey: Data) {
    self.url = url
    self.clusterID = clusterID
    self.deviceID = deviceID
    self.readKey = readKey
  }
}

/// Ein gewählter Cluster auf der Uhr.
public struct WatchCluster: Codable, Equatable, Sendable, Identifiable {
  public var id: UUID
  public var name: String
  /// Letzte Ablesung des Handys; ihre Farbe ist auch die, zu der `faults` gehören.
  public var reading: WidgetReading?
  /// Höchstens 5, der Rest in `moreFaults`.
  public var faults: [WatchFault]
  /// Weitere Fehler, die nicht in `faults` stehen („+N weitere“).
  public var moreFaults: Int
  public var faultsAt: Date?
  /// Fortschritt eines Plattform-Updates, z. B. „3 von 14 Nodes“.
  public var updateText: String?
  /// `nil` ohne Push: Dann zählt nur die Ablesung des Handys.
  public var relay: WatchRelayAccess?

  public init(
    id: UUID, name: String, reading: WidgetReading?, faults: [WatchFault], moreFaults: Int, faultsAt: Date?, updateText: String?,
    relay: WatchRelayAccess?
  ) {
    self.id = id
    self.name = name
    self.reading = reading
    self.faults = faults
    self.moreFaults = moreFaults
    self.faultsAt = faultsAt
    self.updateText = updateText
    self.relay = relay
  }

  /// Fehler zur gezeigten Farbe, höchstens fünf: nur bei Rot oder Gelb, nur wenn das Handy sie mit genau dieser Farbe
  /// schickte, und nur eine Stunde lang.
  public func visibleFaults(status: WidgetStatus, now: Date) -> [WatchFault] {
    guard status.light == .red || status.light == .yellow, reading?.light == status.light, let faultsAt,
      WidgetCluster.isFresh(faultsAt, now)
    else { return [] }
    return Array(faults.prefix(5))
  }

  /// Fortschritt zum gezeigten Blau; auch er gilt nur, wenn das Handy das Update selbst sah, und eine Stunde lang.
  public func visibleUpdate(status: WidgetStatus, now: Date) -> String? {
    guard status.light == .updating, let reading, reading.light == .updating, WidgetCluster.isFresh(reading.at, now) else { return nil }
    return updateText
  }
}

/// Alles, was die Uhr vom Handy weiß; jedes Paket ersetzt das vorige ganz.
public struct WatchPayload: Codable, Equatable, Sendable {
  public var version = 1
  public var epoch: UUID
  public var seq: Int
  public var demo: Bool
  public var clusters: [WatchCluster]
  public init(epoch: UUID, seq: Int, demo: Bool, clusters: [WatchCluster]) {
    self.epoch = epoch
    self.seq = seq
    self.demo = demo
    self.clusters = clusters
  }
}

/// Leseschlüssel für den Stand eines Clusters, wie in Go und Android: HMAC-SHA256(subscribe_key,
/// "kube-pulse/state-read/v1|" + device_id). Er gilt beim Relay nur für diese Abfrage und dieses Gerät.
public func stateReadKey(subscribeKey: Data, deviceID: String) -> Data {
  let msg = Data("kube-pulse/state-read/v1|\(deviceID)".utf8)
  return Data(HMAC<SHA256>.authenticationCode(for: msg, using: SymmetricKey(data: subscribeKey)))
}

/// Handoff von der Cluster-Seite der Uhr zum iPhone. Die Aktivität trägt nur die Kennung des Clusters, keinen Namen.
public enum WatchHandoff {
  /// Steht auch in `NSUserActivityTypes` der iPhone-App.
  public static let activityType = "io.github.marcobockelbrink.kubepulse.cluster"
  private static let key = "cluster"

  public static func fill(_ activity: NSUserActivity, clusterID: UUID) {
    activity.userInfo = [key: clusterID.uuidString]
    activity.requiredUserInfoKeys = [key]
    activity.isEligibleForHandoff = true
    activity.isEligibleForSearch = false
    activity.isEligibleForPublicIndexing = false
  }

  /// Mehr wird aus einer Aktivität nie gelesen; ob es den Cluster gibt, prüft die App.
  public static func clusterID(_ activity: NSUserActivity) -> UUID? {
    guard activity.activityType == activityType else { return nil }
    return (activity.userInfo?[key] as? String).flatMap(UUID.init(uuidString:))
  }
}

// MARK: - Ausgaben ohne Namen, Fehlertexte und Schlüssel (Logs, Debug-Ausgaben)

extension WatchFault: CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
  public var description: String { "WatchFault(<redacted>)" }
  public var debugDescription: String { description }
  public var customMirror: Mirror { Mirror(self, children: []) }
}

extension WatchRelayAccess: CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
  public var description: String { "WatchRelayAccess(<redacted>)" }
  public var debugDescription: String { description }
  public var customMirror: Mirror { Mirror(self, children: []) }
}

extension WatchCluster: CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
  public var description: String { "WatchCluster(id: \(id))" }
  public var debugDescription: String { description }
  public var customMirror: Mirror { Mirror(self, children: ["id": id]) }
}
