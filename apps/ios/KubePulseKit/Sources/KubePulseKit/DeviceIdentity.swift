import CryptoKit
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
/// `idToken` stammt aus derselben Anmeldung wie `accessToken` (oder nil).
public protocol DeviceEnroller: Sendable {
  func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date)
}

/// Anmelden des Geräts und Laden der Identität je Cluster.
///
/// **Ein Schlüssel je Anmeldedienst** (Issuer) unter `key.<issuerID>`: Alle
/// Cluster desselben Issuers nutzen denselben Secure-Enclave-Schlüssel – für
/// die DPoP-Bindung der Tokens und für ihr jeweils eigenes Gerätezertifikat.
/// Die Kette liegt je Cluster im Konto `chain.<clusterID>`.
///
/// - Der Schlüssel entsteht vor der ersten Anmeldung beim Issuer
///   (`signer(for:)`, nötig für `dpop_jkt`) oder spätestens beim Registrieren;
///   er wird nie still ersetzt (kein Schlüsselwechsel bei Erneuerung).
/// - Passt der Schlüssel nicht zur Kette eines Clusters, ist die Kette veraltet:
///   `.reEnrollNeeded`. Der geteilte Schlüssel wird dabei nie gelöscht.
/// - Gelöscht wird er nur mit dem letzten Cluster des Issuers
///   (`removeIdentity(for:lastOfIssuer: true)`).
///
/// Alle Vorgänge laufen je Issuer strikt nacheinander (auch über `await`
/// hinweg). Die App muss dafür **eine** Instanz für alle Aufrufer teilen
/// (Watcher und Anmelde-Ablauf). Die Funktionen `pending`/`promoteKey` des
/// Schlüssel-Anbieters nutzt dieser Ablauf nicht mehr.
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

  /// Letzter eingereihter Vorgang je Issuer.
  private var tails: [String: Task<Void, Never>] = [:]

  /// Führt `op` aus, nachdem alle vorher für denselben Issuer eingereihten
  /// Vorgänge fertig sind. Abbruch des Aufrufers bricht `op` ab.
  private func serialized<T: Sendable>(
    _ issuer: URL, _ op: @escaping @Sendable () async throws -> T
  ) async throws -> T {
    let id = Self.issuerID(issuer)
    let previous = tails[id]
    let task = Task {
      await previous?.value
      return try await op()
    }
    tails[id] = Task { _ = try? await task.value }
    return try await withTaskCancellationHandler {
      try await task.value
    } onCancel: {
      task.cancel()
    }
  }

  /// Stabile Kurzform des Issuers: erste 16 Byte von SHA-256 über die
  /// Issuer-URL genau wie in der Einrichtung, hex (32 Zeichen).
  public static func issuerID(_ issuer: URL) -> String {
    SHA256.hash(data: Data(issuer.absoluteString.utf8)).prefix(16).map { String(format: "%02x", $0) }.joined()
  }

  public static func keyTag(issuer: URL) -> String { "key.\(issuerID(issuer))" }
  public static func chainAccount(_ clusterID: UUID) -> String { "chain.\(clusterID.uuidString)" }

  /// DPoP-Signierer mit dem Schlüssel des Issuers; legt den Schlüssel an,
  /// falls es noch keinen gibt (vor der ersten Anmeldung: `dpop_jkt`).
  public func signer(for issuer: URL) async throws -> DPoPSigner {
    let keys = keys
    return try await serialized(issuer) { try DPoPSigner(key: try Self.issuerKey(issuer, keys: keys)) }
  }

  /// Signierer mit dem vorhandenen Schlüssel des Issuers, ohne anzulegen
  /// (für Erneuerung und Widerruf der Tokens).
  /// - Throws: `DeviceIdentityError.reEnrollNeeded`, wenn es keinen Schlüssel gibt.
  public static func existingSigner(for issuer: URL, keys: any DeviceKeyProvider) throws -> DPoPSigner {
    guard let key = try keys.key(tag: keyTag(issuer: issuer)) else { throw DeviceIdentityError.reEnrollNeeded }
    return try DPoPSigner(key: key)
  }

  /// Vorhandener Schlüssel des Issuers oder ein neuer (nur wenn keiner existiert).
  private static func issuerKey(_ issuer: URL, keys: any DeviceKeyProvider) throws -> SecKey {
    let tag = keyTag(issuer: issuer)
    if let key = try keys.key(tag: tag) { return key }
    do {
      return try keys.createKey(tag: tag)
    } catch SecureStorageError.keyExists {
      // Inzwischen angelegt (z. B. andere App-Instanz): diesen nehmen, nie ersetzen.
      guard let key = try keys.key(tag: tag) else { throw SecureStorageError.keyNotFound }
      return key
    }
  }

  /// Meldet das Gerät beim Cluster an: Schlüssel des Issuers (vorhanden oder
  /// neu), CSR, Enroll, Kette prüfen und speichern. Scheitert ein Schritt,
  /// bleiben Schlüssel und bisherige Kette unberührt.
  /// - Returns: Ablaufdatum des Gerätezertifikats.
  @discardableResult
  public func enrollDevice(config: ClusterConfig, accessToken: String, idToken: String?) async throws -> Date {
    let keys = keys, store = store, enroller = enroller
    return try await serialized(config.issuer) {
      let (key, csr) = try await DebugTiming.measure("enroll.keyCSR") {
        let key = try Self.issuerKey(config.issuer, keys: keys)
        return (key, try CSR.make(key: key))
      }
      let result = try await DebugTiming.measure("enroll.rpc") {
        try await enroller(config).enroll(csr: csr, accessToken: accessToken, idToken: idToken)
      }
      try await DebugTiming.measure("enroll.saveChain") {
        _ = try DeviceIdentity(key: key, chainDER: result.chainDER)  // Kette passt zum Schlüssel
        let stored = StoredChain(chainDER: result.chainDER, notAfter: result.notAfter)
        try await store.save(try stored.encoded(), account: Self.chainAccount(config.id))
      }
      return result.notAfter
    }
  }

  /// Entfernt die Geräte-Identität des Clusters: die Kette, und ist es der
  /// letzte Cluster seines Issuers, auch den Schlüssel des Issuers. Fehlende
  /// Einträge sind kein Fehler.
  public func removeIdentity(for config: ClusterConfig, lastOfIssuer: Bool) async throws {
    let keys = keys, store = store
    try await serialized(config.issuer) {
      try await store.delete(account: Self.chainAccount(config.id))
      if lastOfIssuer { try keys.deleteKey(tag: Self.keyTag(issuer: config.issuer)) }
    }
  }

  /// Identität für den Cluster: Kette laden und den Schlüssel des Issuers
  /// nehmen, wenn sein öffentlicher Schlüssel zum Blattzertifikat passt.
  /// Sonst `.reEnrollNeeded` (veraltete Kette); gelöscht wird nichts.
  public func identity(for config: ClusterConfig) async throws -> DeviceIdentity {
    let keys = keys, store = store, now = now
    return try await serialized(config.issuer) {
      try await Self.loadIdentity(config, keys: keys, store: store, now: now)
    }
  }

  private static func loadIdentity(
    _ config: ClusterConfig, keys: any DeviceKeyProvider, store: any TokenStorage, now: @Sendable () -> Date
  ) async throws -> DeviceIdentity {
    guard let data = try await store.load(account: Self.chainAccount(config.id)) else {
      throw DeviceIdentityError.notEnrolled
    }
    let chain = try StoredChain.decode(data)
    guard chain.notAfter > now() else { throw DeviceIdentityError.expired }
    guard let leaf = SecCertificateCreateWithData(nil, chain.chainDER[0] as CFData),
      let leafKey = DeviceIdentity.publicKeyBytes(of: leaf)
    else { throw DeviceIdentityError.invalidChain }
    let candidates = try keys.keys(tag: Self.keyTag(issuer: config.issuer))
    guard let match = candidates.first(where: { DeviceIdentity.publicKeyBytes(of: $0) == leafKey }) else {
      throw DeviceIdentityError.reEnrollNeeded
    }
    return try DeviceIdentity(key: match, chainDER: chain.chainDER)
  }
}
