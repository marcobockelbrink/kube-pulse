import Foundation
import Security

/// Fehler rund um die Geräte-Identität. Die App zeigt bei `.reEnrollNeeded`
/// und `.expired` „Gerät neu anmelden“ (Zustand `.deviceExpired`).
public enum DeviceIdentityError: Error, Equatable, Sendable {
  /// Für den Cluster ist keine Zertifikatskette gespeichert.
  case notEnrolled
  /// Kein Schlüssel passt zur gespeicherten Kette (z. B. Schlüssel gelöscht).
  case reEnrollNeeded
  /// Das Gerätezertifikat ist abgelaufen.
  case expired
  /// Kette leer, nicht lesbar oder für einen anderen Schlüssel ausgestellt.
  case invalidChain
}

/// Identität für mTLS: `SecIdentity` aus Secure-Enclave-Schlüssel und
/// Blattzertifikat (ohne Keychain-Eintrag, `SecIdentityCreate`), dazu die
/// Zwischenzertifikate (Enrollment-CA), die der Agent im Handshake verlangt.
public struct DeviceIdentity: @unchecked Sendable {
  // @unchecked: SecIdentity/SecCertificate sind unveränderliche CF-Objekte
  // und dürfen zwischen Threads geteilt werden.
  public let identity: SecIdentity
  public let intermediates: [SecCertificate]

  /// - Parameter chainDER: [Blatt, Zwischen-CAs …] wie vom EnrollService.
  ///   Das Blatt muss zum öffentlichen Schlüssel von `key` gehören.
  public init(key: SecKey, chainDER: [Data]) throws {
    guard let leafDER = chainDER.first, let leaf = SecCertificateCreateWithData(nil, leafDER as CFData) else {
      throw DeviceIdentityError.invalidChain
    }
    guard let leafKey = DeviceIdentity.publicKeyBytes(of: leaf), leafKey == DeviceIdentity.publicKeyBytes(of: key) else {
      throw DeviceIdentityError.invalidChain
    }
    var intermediates: [SecCertificate] = []
    for der in chainDER.dropFirst() {
      guard let c = SecCertificateCreateWithData(nil, der as CFData) else { throw DeviceIdentityError.invalidChain }
      intermediates.append(c)
    }
    guard let identity = SecIdentityCreate(nil, leaf, key) else { throw DeviceIdentityError.invalidChain }
    self.identity = identity
    self.intermediates = intermediates
  }

  static func publicKeyBytes(of cert: SecCertificate) -> Data? {
    SecCertificateCopyKey(cert).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }

  static func publicKeyBytes(of key: SecKey) -> Data? {
    SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }
}

/// Gespeicherte Kette eines Clusters (Konto `chain.<clusterID>`); nicht geheim,
/// liegt aber mit in der Keychain.
struct StoredChain: Codable, Equatable {
  var chainDER: [Data]
  var notAfter: Date

  func encoded() throws -> Data {
    let e = JSONEncoder()
    e.dateEncodingStrategy = .secondsSince1970
    return try e.encode(self)
  }

  static func decode(_ data: Data) throws -> StoredChain {
    let d = JSONDecoder()
    d.dateDecodingStrategy = .secondsSince1970
    guard let c = try? d.decode(StoredChain.self, from: data), !c.chainDER.isEmpty else {
      throw DeviceIdentityError.invalidChain
    }
    return c
  }
}

/// Gegenstelle für die Geräteanmeldung (in der App `AgentConnection`).
public protocol DeviceEnroller: Sendable {
  func enroll(csr: Data, accessToken: String) async throws -> (chainDER: [Data], notAfter: Date)
}

/// Anmelden des Geräts und Laden der Identität je Cluster.
///
/// Schlüssel `key.<clusterID>` (neu: `key.<clusterID>.pending`), Kette im
/// Konto `chain.<clusterID>`.
///
/// `enrollDevice` und `identity(for:)` laufen je Cluster strikt nacheinander
/// (auch über `await` hinweg), weil beide Schlüssel umbenennen bzw. löschen.
/// Die App muss dafür **eine** Instanz für alle Aufrufer teilen (Watcher und
/// Anmelde-Ablauf).
public actor DeviceEnrollment {
  private let keys: any DeviceKeyProvider
  private let store: any TokenStorage
  private let now: @Sendable () -> Date
  private let enroller: @Sendable (ClusterConfig) -> any DeviceEnroller

  public init(
    keys: any DeviceKeyProvider, store: any TokenStorage,
    now: @escaping @Sendable () -> Date = { Date() },
    enroller: @escaping @Sendable (ClusterConfig) -> any DeviceEnroller = { AgentConnection(config: $0, identity: nil) }
  ) {
    self.keys = keys
    self.store = store
    self.now = now
    self.enroller = enroller
  }

  /// Letzter eingereihter Vorgang je Cluster.
  private var tails: [UUID: Task<Void, Never>] = [:]

  /// Führt `op` aus, nachdem alle vorher für denselben Cluster eingereihten
  /// Vorgänge fertig sind. Abbruch des Aufrufers bricht `op` ab.
  private func serialized<T: Sendable>(
    _ clusterID: UUID, _ op: @escaping @Sendable () async throws -> T
  ) async throws -> T {
    let previous = tails[clusterID]
    let task = Task {
      await previous?.value
      return try await op()
    }
    tails[clusterID] = Task { _ = try? await task.value }
    return try await withTaskCancellationHandler {
      try await task.value
    } onCancel: {
      task.cancel()
    }
  }

  public static func keyTag(_ clusterID: UUID) -> String { "key.\(clusterID.uuidString)" }
  public static func chainAccount(_ clusterID: UUID) -> String { "chain.\(clusterID.uuidString)" }

  /// Meldet das Gerät an: übrig gebliebenen `.pending`-Schlüssel löschen, neuen
  /// anlegen, CSR, Enroll, Kette speichern, `.pending` zum Schlüssel machen.
  /// Scheitert ein Schritt vor dem Speichern der Kette, wird der neue Schlüssel
  /// gelöscht und die bisherige Identität bleibt unberührt. Scheitert erst
  /// `promoteKey`, schließt `identity(for:)` das beim nächsten Mal ab.
  /// - Returns: Ablaufdatum des Gerätezertifikats.
  @discardableResult
  public func enrollDevice(config: ClusterConfig, accessToken: String) async throws -> Date {
    let keys = keys, store = store, enroller = enroller
    return try await serialized(config.id) {
      try await Self.enroll(config: config, accessToken: accessToken, keys: keys, store: store, enroller: enroller)
    }
  }

  private static func enroll(
    config: ClusterConfig, accessToken: String, keys: any DeviceKeyProvider, store: any TokenStorage,
    enroller: @Sendable (ClusterConfig) -> any DeviceEnroller
  ) async throws -> Date {
    let tag = Self.keyTag(config.id)
    let pending = tag + ".pending"
    try keys.deleteKey(tag: pending)
    let key = try keys.createKey(tag: pending)
    let result: (chainDER: [Data], notAfter: Date)
    do {
      let csr = try CSR.make(key: key)
      result = try await enroller(config).enroll(csr: csr, accessToken: accessToken)
      _ = try DeviceIdentity(key: key, chainDER: result.chainDER)  // Kette passt zum neuen Schlüssel
      let stored = StoredChain(chainDER: result.chainDER, notAfter: result.notAfter)
      try await store.save(try stored.encoded(), account: Self.chainAccount(config.id))
    } catch {
      try? keys.deleteKey(tag: pending)
      throw error
    }
    do {
      try keys.promoteKey(from: pending, to: tag)
    } catch SecureStorageError.keyNotFound {
      // Schon befördert (z. B. von einer früheren Reparatur): gelungen, wenn
      // der Schlüssel unter dem endgültigen Tag zum neuen Blatt passt.
      let leafKey = DeviceIdentity.publicKeyBytes(of: key)
      guard try keys.keys(tag: tag).contains(where: { DeviceIdentity.publicKeyBytes(of: $0) == leafKey }) else {
        throw SecureStorageError.keyNotFound
      }
    }
    return result.notAfter
  }

  /// Entfernt die Geräte-Identität des Clusters: Schlüssel (`key.<id>` und
  /// `.pending`), dann die Kette. Läuft nach allen vorher eingereihten
  /// Vorgängen dieses Clusters (kein Wettlauf mit `enrollDevice`/`identity`).
  /// Fehlende Einträge sind kein Fehler.
  public func removeIdentity(for clusterID: UUID) async throws {
    let keys = keys, store = store
    try await serialized(clusterID) {
      let tag = Self.keyTag(clusterID)
      try keys.deleteKey(tag: tag)
      try keys.deleteKey(tag: tag + ".pending")
      try await store.delete(account: Self.chainAccount(clusterID))
    }
  }

  /// Identität für den Cluster: Kette laden, dann den Schlüssel nehmen, dessen
  /// öffentlicher Schlüssel zum Blattzertifikat passt. Liegen nach einem
  /// abgebrochenen `promoteKey` zwei Schlüssel unter dem Tag, werden die nicht
  /// passenden gelöscht; passt nur der `.pending`-Schlüssel, wird er befördert.
  public func identity(for clusterID: UUID) async throws -> DeviceIdentity {
    let keys = keys, store = store, now = now
    return try await serialized(clusterID) {
      try await Self.loadIdentity(clusterID, keys: keys, store: store, now: now)
    }
  }

  private static func loadIdentity(
    _ clusterID: UUID, keys: any DeviceKeyProvider, store: any TokenStorage, now: @Sendable () -> Date
  ) async throws -> DeviceIdentity {
    guard let data = try await store.load(account: Self.chainAccount(clusterID)) else {
      throw DeviceIdentityError.notEnrolled
    }
    let chain = try StoredChain.decode(data)
    guard chain.notAfter > now() else { throw DeviceIdentityError.expired }
    guard let leaf = SecCertificateCreateWithData(nil, chain.chainDER[0] as CFData),
      let leafKey = DeviceIdentity.publicKeyBytes(of: leaf)
    else { throw DeviceIdentityError.invalidChain }

    let tag = Self.keyTag(clusterID)
    let candidates = try keys.keys(tag: tag)
    if let match = candidates.first(where: { DeviceIdentity.publicKeyBytes(of: $0) == leafKey }) {
      if candidates.count > 1 {
        // Reparatur; scheitert sie, klappt die Verbindung trotzdem (nächster Versuch räumt auf).
        try? keys.deleteKeys(tag: tag, keeping: match)
      }
      return try DeviceIdentity(key: match, chainDER: chain.chainDER)
    }
    let pending = tag + ".pending"
    if let p = try keys.keys(tag: pending).first(where: { DeviceIdentity.publicKeyBytes(of: $0) == leafKey }) {
      try keys.promoteKey(from: pending, to: tag)
      return try DeviceIdentity(key: p, chainDER: chain.chainDER)
    }
    throw DeviceIdentityError.reEnrollNeeded
  }
}
