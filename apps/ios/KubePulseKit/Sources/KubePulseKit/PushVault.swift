import Foundation

/// Ob und wie ein Agent Push anbietet (`GetPushConfig`).
public enum PushAvailability: Equatable, Sendable {
  case available(PushClusterConfig)
  /// Push im Helm-Chart aus (`FAILED_PRECONDITION`).
  case disabled
  /// Agent kennt `GetPushConfig` nicht (`UNIMPLEMENTED`).
  case agentTooOld
}

/// Quelle der Push-Konfiguration (in der App `AgentConnection`, in Tests ersetzbar).
public protocol PushConfigSource: Sendable {
  func pushConfig(accessToken: String) async throws -> PushAvailability
}

/// Was die Notification Service Extension zu einer `cluster_id` braucht.
public struct PushEntry: Codable, Equatable, Sendable {
  public var name: String
  public var config: PushClusterConfig
  public var switches: PushSwitches

  public init(name: String, config: PushClusterConfig, switches: PushSwitches) {
    self.name = name
    self.config = config
    self.switches = switches
  }
}

/// Push-Daten in der geteilten Keychain (App und Extension): Konten `push.entry.<cluster_id>`,
/// `push.device`, `push.apns`. Gleicher Dienst wie `SecureStore`, also von `KeychainWipe` erfasst.
public actor PushVault {
  private let store: any TokenStorage

  public init(store: any TokenStorage) { self.store = store }

  public func entry(clusterID: String) async throws -> PushEntry? {
    guard PushNotice.isClusterID(clusterID), let data = try await store.load(account: Self.entryAccount(clusterID)) else {
      return nil
    }
    return try JSONDecoder().decode(PushEntry.self, from: data)
  }

  public func put(_ e: PushEntry) async throws {
    guard PushNotice.isClusterID(e.config.clusterID) else { throw PushError.invalidConfig }
    try await store.save(try JSONEncoder().encode(e), account: Self.entryAccount(e.config.clusterID))
  }

  public func remove(clusterID: String) async throws {
    guard PushNotice.isClusterID(clusterID) else { return }
    try await store.delete(account: Self.entryAccount(clusterID))
  }

  /// Zufällige Geräte-ID (32 Klein-Hex), einmal erzeugt.
  public func deviceID() async throws -> String {
    if let d = try await store.load(account: "push.device"), let s = String(data: d, encoding: .utf8), PushNotice.isClusterID(s) {
      return s
    }
    var bytes = [UInt8](repeating: 0, count: 16)
    guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else { throw PushError.invalidConfig }
    let id = bytes.map { String(format: "%02x", $0) }.joined()
    try await store.save(Data(id.utf8), account: "push.device")
    return id
  }

  public func apnsToken() async throws -> String? {
    try await store.load(account: "push.apns").flatMap { String(data: $0, encoding: .utf8) }
  }

  public func setAPNsToken(_ t: String) async throws {
    try await store.save(Data(t.utf8), account: "push.apns")
  }

  static func entryAccount(_ clusterID: String) -> String { "push.entry." + clusterID }
}
