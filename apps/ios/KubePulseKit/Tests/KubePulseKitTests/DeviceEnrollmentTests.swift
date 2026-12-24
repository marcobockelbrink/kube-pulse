import Foundation
import Security
import Testing
import X509
@testable import KubePulseKit

/// Schlüssel-Anbieter im Speicher mit Protokoll der Aufrufe. Mehrere Schlüssel
/// je Tag sind möglich (Absturz mitten in `promoteKey`).
final class FakeKeys: DeviceKeyProvider, @unchecked Sendable {
  private let lock = NSLock()
  private var store: [String: [SecKey]] = [:]
  private(set) var log: [String] = []
  var failCreate = false
  /// Läuft vor jedem promoteKey (z. B. um einen fremden Aufrufer zu simulieren).
  var onPromote: (@Sendable () throws -> Void)?

  private func locked<R>(_ f: () throws -> R) rethrows -> R { lock.lock(); defer { lock.unlock() }; return try f() }
  func record(_ s: String) { locked { log.append(s) } }
  func put(_ key: SecKey, tag: String) { locked { store[tag, default: []].append(key) } }
  func all(_ tag: String) -> [SecKey] { locked { store[tag] ?? [] } }

  func createKey(tag: String) throws -> SecKey {
    record("createKey(\(tag))")
    if failCreate { throw SecureStorageError.secureEnclaveUnavailable }
    guard all(tag).isEmpty else { throw SecureStorageError.keyExists }
    let k = try ephemeralSoftwareKey()
    put(k, tag: tag)
    return k
  }
  func key(tag: String) throws -> SecKey? { all(tag).first }
  func keys(tag: String) throws -> [SecKey] { all(tag) }
  func deleteKey(tag: String) throws { record("deleteKey(\(tag))"); locked { store[tag] = nil } }
  func deleteKeys(tag: String, keeping keep: SecKey) throws {
    record("deleteKeys(\(tag), keeping)")
    let pub = publicBytes(keep)
    locked { store[tag] = store[tag]?.filter { publicBytes($0) == pub } }
  }
  /// `true`: das nächste `promoteKey` bricht nach dem Umbenennen ab (App beendet), bevor der
  /// alte Schlüssel gelöscht ist – danach liegen zwei Schlüssel unter dem Ziel-Tag.
  var cutAfterRename = false

  /// Wie `KeyAttributes.promoteKey`: genau ein neuer Schlüssel (keiner → `.keyNotFound`,
  /// mehrere → `.keyExists`), erst umbenennen, dann die alten löschen.
  func promoteKey(from pendingTag: String, to tag: String) throws {
    record("promoteKey(\(pendingTag) -> \(tag))")
    if let hook = locked({ onPromote }) { locked { onPromote = nil }; try hook() }
    try locked {
      guard let p = store[pendingTag], !p.isEmpty else { throw SecureStorageError.keyNotFound }
      guard p.count == 1 else { throw SecureStorageError.keyExists }
      let old = store[tag] ?? []
      store[tag] = old + p  // umbenennen
      store[pendingTag] = nil
      if cutAfterRename {
        cutAfterRename = false
        throw SimulatedCrash()
      }
      store[tag] = p  // alte löschen
    }
  }
}

/// Abbruch mitten in einem Vorgang (App beendet).
struct SimulatedCrash: Error {}

func publicBytes(_ key: SecKey) -> Data? {
  SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
}

/// Speicher mit Protokoll der Schreibzugriffe.
actor LoggingStorage: TokenStorage {
  private(set) var items: [String: Data] = [:]
  let keys: FakeKeys
  var failSave = false
  init(keys: FakeKeys) { self.keys = keys }
  func setFailSave(_ v: Bool) { failSave = v }
  func save(_ data: Data, account: String) throws {
    keys.record("save(\(account))")
    if failSave { throw SecureStorageError.locked }
    items[account] = data
  }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

/// Enrollment-Gegenstelle: signiert die CSR mit der Test-CA.
struct FakeEnroller: DeviceEnroller {
  let ca: TestCA
  let keys: FakeKeys
  var fail: (any Error)? = nil
  var mismatchedLeaf = false
  /// Um so viel weicht das gemeldete Ablaufdatum vom Zertifikat ab.
  var reportedOffset: TimeInterval = 0

  func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date) {
    keys.record("enroll")
    if let fail { throw fail }
    let req = try CertificateSigningRequest(derEncoded: Array(csr))
    let pub = mismatchedLeaf ? try Certificate.PrivateKey(try ephemeralSoftwareKey()).publicKey : req.publicKey
    let notAfter = Date().addingTimeInterval(30 * 86400)
    return ([try ca.issueClient(publicKey: pub, notAfter: notAfter), ca.der], notAfter.addingTimeInterval(reportedOffset))
  }
}

@Suite(.timeLimit(.minutes(1))) struct DeviceEnrollmentTests {
  let ca: TestCA
  let config: ClusterConfig
  /// Zweiter Cluster am selben Anmeldedienst.
  let sibling: ClusterConfig
  let keys = FakeKeys()
  let storage: LoggingStorage

  init() throws {
    ca = try TestCA(name: "test enrollment CA")
    config = testConfig(addr: "agent.example:443", serverCA: ca)
    sibling = testConfig(addr: "other.example:443", serverCA: ca)
    storage = LoggingStorage(keys: keys)
  }

  var tag: String { DeviceEnrollment.keyTag(issuer: config.oidc!.issuer) }
  var account: String { DeviceEnrollment.chainAccount(config.id) }

  func enrollment(_ enroller: FakeEnroller) -> DeviceEnrollment {
    DeviceEnrollment(keys: keys, store: storage, enroller: { _ in enroller })
  }

  func key(of id: DeviceIdentity) throws -> SecKey {
    var key: SecKey?
    #expect(SecIdentityCopyPrivateKey(id.identity, &key) == errSecSuccess)
    return try #require(key)
  }

  // MARK: Schlüssel je Issuer

  @Test func issuerIDIsTruncatedSHA256OfIssuerURL() {
    let id = DeviceEnrollment.issuerID(URL(string: "https://idp.example.test/realms/kube-pulse")!)
    // printf %s https://idp.example.test/realms/kube-pulse | shasum -a 256 | cut -c1-32
    #expect(id == "ad450672a587e02d645f71e92f155d54")
    #expect(DeviceEnrollment.keyTag(issuer: URL(string: "https://idp.example.test/realms/kube-pulse")!) == "key." + id)
    #expect(DeviceEnrollment.issuerID(URL(string: "https://idp.example.test/realms/kube-pulse/")!) != id,
            "genau die URL aus der Einrichtung")
  }

  @Test func twoClustersOfOneIssuerShareTheKey() async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    try await e.enrollDevice(config: sibling, accessToken: "t", idToken: nil)
    #expect(keys.log.filter { $0.hasPrefix("createKey") } == ["createKey(\(tag))"], "nur einmal angelegt")
    #expect(!keys.log.contains { $0.hasPrefix("deleteKey") || $0.hasPrefix("promoteKey") })
    #expect(keys.all(tag).count == 1)

    let a = try await e.identity(for: config), b = try await e.identity(for: sibling)
    #expect(publicBytes(try key(of: a)) == publicBytes(try key(of: b)))
    #expect(publicBytes(try key(of: a)) == publicBytes(keys.all(tag)[0]))
    #expect(await storage.items[DeviceEnrollment.chainAccount(sibling.id)] != nil)
  }

  @Test func otherIssuerGetsItsOwnKey() async throws {
    var other = sibling
    other.access = .oidc(issuer: URL(string: "https://idp.example.test/realms/other")!, clientID: "kube-pulse-app")
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    try await e.enrollDevice(config: other, accessToken: "t", idToken: nil)
    let otherTag = DeviceEnrollment.keyTag(issuer: other.oidc!.issuer)
    #expect(otherTag != tag)
    #expect(publicBytes(keys.all(tag)[0]) != publicBytes(keys.all(otherTag)[0]))
  }

  @Test func signerCreatesKeyBeforeLoginAndEnrollmentReusesIt() async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    let s1 = try await e.signer(for: config.oidc!.issuer)
    let s2 = try await e.signer(for: config.oidc!.issuer)
    #expect(s1.jkt == s2.jkt)
    try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    #expect(keys.log.filter { $0.hasPrefix("createKey") }.count == 1)
    let leafKey = try key(of: try await e.identity(for: config))
    #expect(try DPoPSigner(key: leafKey).jkt == s1.jkt, "Zertifikat und DPoP: derselbe Schlüssel")
    #expect(try DeviceEnrollment.existingSigner(for: config.oidc!.issuer, keys: keys).jkt == s1.jkt)
  }

  @Test func existingSignerNeverCreates() throws {
    #expect(throws: DeviceIdentityError.reEnrollNeeded) {
      try DeviceEnrollment.existingSigner(for: config.oidc!.issuer, keys: keys)
    }
    #expect(keys.all(tag).isEmpty)
  }

  @Test func concurrentEnrollmentsOfOneIssuerCreateOneKey() async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    async let a = e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    async let b = e.enrollDevice(config: sibling, accessToken: "t", idToken: nil)
    _ = try await (a, b)
    #expect(keys.log.filter { $0.hasPrefix("createKey") }.count == 1)
    _ = try await e.identity(for: config)
    _ = try await e.identity(for: sibling)
  }

  // MARK: enrollDevice

  @Test func enrollRunsStepsInOrder() async throws {
    let notAfter = try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t", idToken: nil)
    #expect(keys.log == ["createKey(\(tag))", "enroll", "save(\(account))"])
    #expect(notAfter > Date())
    let id = try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config)
    #expect(id.intermediates.count == 1)
  }

  /// Ohne lesbares Blatt gibt es kein Datum, dem die App glauben könnte.
  @Test(arguments: [[], [Data()], [Data([0x30, 0x01, 0x02])]] as [[Data]])
  func expiryNeedsAReadableCertificate(chain: [Data]) {
    #expect(throws: DeviceIdentityError.invalidChain) { try DeviceIdentity.expiry(chainDER: chain, reported: Date()) }
  }

  /// Es gilt das frühere Datum aus Zertifikat und Meldung (wie Android), auch in der Ablage.
  @Test(arguments: [(365.0, 30.0), (-10, 20)])
  func enrollKeepsTheEarlierExpiry(offsetDays: Double, expectedDays: Double) async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys, reportedOffset: offsetDays * 86400))
    let notAfter = try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    #expect(abs(notAfter.timeIntervalSinceNow - expectedDays * 86400) < 60)
    let stored = try StoredChain.decode(try #require(await storage.items[account]))
    #expect(abs(stored.notAfter.timeIntervalSince(notAfter)) < 0.001)
  }

  @Test func enrollFailureKeepsKeyAndOldChain() async throws {
    try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t", idToken: nil)
    let oldKey = try #require(keys.all(tag).first)
    let oldChain = await storage.items[account]
    keys.record("--")

    let failing = FakeEnroller(ca: ca, keys: keys, fail: OIDCError.loginRequired)
    await #expect(throws: OIDCError.loginRequired) {
      try await enrollment(failing).enrollDevice(config: config, accessToken: "t", idToken: nil)
    }
    let after = Array(keys.log.drop(while: { $0 != "--" }).dropFirst())
    #expect(after == ["enroll"], "geteilter Schlüssel wird nie gelöscht")
    #expect(publicBytes(try #require(keys.all(tag).first)) == publicBytes(oldKey))
    #expect(await storage.items[account] == oldChain)
  }

  @Test func renewalKeepsTheKey() async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    let before = publicBytes(keys.all(tag)[0])
    let chain1 = await storage.items[account]
    try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    #expect(publicBytes(keys.all(tag)[0]) == before)
    #expect(await storage.items[account] != chain1, "neue Kette")
    _ = try await e.identity(for: config)
  }

  @Test func enrollRejectsChainForOtherKey() async throws {
    let bad = FakeEnroller(ca: ca, keys: keys, mismatchedLeaf: true)
    await #expect(throws: DeviceIdentityError.invalidChain) {
      try await enrollment(bad).enrollDevice(config: config, accessToken: "t", idToken: nil)
    }
    #expect(!keys.log.contains("save(\(account))"))
  }

  @Test func saveFailureKeepsKey() async throws {
    await storage.setFailSave(true)
    await #expect(throws: SecureStorageError.locked) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t", idToken: nil)
    }
    #expect(!keys.log.contains { $0.hasPrefix("deleteKey") })
  }

  // MARK: identity(for:)

  private func storeChain(for key: SecKey, notAfter: Date = Date().addingTimeInterval(86400)) async throws {
    let leaf = try ca.issueClient(publicKey: try Certificate.PrivateKey(key).publicKey, notAfter: notAfter)
    try await storage.save(try StoredChain(chainDER: [leaf, ca.der], notAfter: notAfter).encoded(), account: account)
  }

  @Test func identityUsesIssuerKeyMatchingLeaf() async throws {
    let k = try ephemeralSoftwareKey()
    keys.put(k, tag: tag)
    try await storeChain(for: k)
    let id = try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config)
    #expect(publicBytes(try key(of: id)) == publicBytes(k))
  }

  @Test func staleChainNeedsReEnrollAndNeverDeletesSharedKey() async throws {
    keys.put(try ephemeralSoftwareKey(), tag: tag)
    try await storeChain(for: try ephemeralSoftwareKey())
    await #expect(throws: DeviceIdentityError.reEnrollNeeded) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config)
    }
    #expect(keys.all(tag).count == 1)
    #expect(!keys.log.contains { $0.hasPrefix("delete") || $0.hasPrefix("promote") })
  }

  @Test func identityWithoutKeyNeedsReEnroll() async throws {
    try await storeChain(for: try ephemeralSoftwareKey())
    await #expect(throws: DeviceIdentityError.reEnrollNeeded) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config)
    }
  }

  @Test func identityWithoutChainIsNotEnrolled() async throws {
    await #expect(throws: DeviceIdentityError.notEnrolled) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config)
    }
  }

  @Test func identityWithExpiredChainIsExpired() async throws {
    let k = try ephemeralSoftwareKey()
    keys.put(k, tag: tag)
    try await storeChain(for: k, notAfter: Date().addingTimeInterval(-60))
    await #expect(throws: DeviceIdentityError.expired) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config)
    }
  }

  // MARK: removeIdentity

  @Test func removingFirstClusterKeepsKeyRemovingLastDeletesIt() async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    try await e.enrollDevice(config: config, accessToken: "t", idToken: nil)
    try await e.enrollDevice(config: sibling, accessToken: "t", idToken: nil)
    keys.record("--")

    try await e.removeIdentity(for: config, lastOfIssuer: false)
    #expect(!keys.log.contains("deleteKey(\(tag))"))
    #expect(keys.all(tag).count == 1)
    #expect(await storage.items[account] == nil)
    await #expect(throws: DeviceIdentityError.notEnrolled) { try await e.identity(for: config) }
    _ = try await e.identity(for: sibling)

    try await e.removeIdentity(for: sibling, lastOfIssuer: true)
    #expect(keys.log.contains("deleteKey(\(tag))"))
    #expect(keys.all(tag).isEmpty)
    #expect(await storage.items[DeviceEnrollment.chainAccount(sibling.id)] == nil)
  }

  @Test func removeWithoutAnythingStoredIsNoError() async throws {
    try await enrollment(FakeEnroller(ca: ca, keys: keys)).removeIdentity(for: config, lastOfIssuer: true)
  }
}
