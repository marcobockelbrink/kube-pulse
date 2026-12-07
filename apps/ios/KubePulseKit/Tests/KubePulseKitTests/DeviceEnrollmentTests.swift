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
  func promoteKey(from pendingTag: String, to tag: String) throws {
    record("promoteKey(\(pendingTag) -> \(tag))")
    if let hook = locked({ onPromote }) { locked { onPromote = nil }; try hook() }
    try locked {
      guard let p = store[pendingTag], p.count == 1 else { throw SecureStorageError.keyNotFound }
      store[tag] = p
      store[pendingTag] = nil
    }
  }
}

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

/// Schranke: `pass()` wartet, bis `release()` gerufen wurde.
actor Gate {
  private var open = false
  private(set) var entered = false
  private var waiter: CheckedContinuation<Void, Never>?
  func pass() async {
    entered = true
    if open { return }
    await withCheckedContinuation { waiter = $0 }
  }
  func release() {
    open = true
    waiter?.resume()
    waiter = nil
  }
  func waitUntilEntered() async {
    while !entered { try? await Task.sleep(for: .milliseconds(5)) }
  }
}

/// Speicher mit Schranken: `load` liest den Wert **vor** dem Warten (veralteter
/// Stand wie bei einer echten Unterbrechung), `save` schreibt und wartet danach.
actor GatedStorage: TokenStorage {
  private(set) var items: [String: Data] = [:]
  var loadGate: Gate?
  var saveGate: Gate?
  func setGates(load: Gate?, save: Gate?) { loadGate = load; saveGate = save }
  func save(_ data: Data, account: String) async {
    items[account] = data
    if let g = saveGate { saveGate = nil; await g.pass() }
  }
  func load(account: String) async -> Data? {
    let v = items[account]
    if let g = loadGate { loadGate = nil; await g.pass() }
    return v
  }
  func delete(account: String) { items[account] = nil }
}

/// Enrollment-Gegenstelle: signiert die CSR mit der Test-CA.
struct FakeEnroller: DeviceEnroller {
  let ca: TestCA
  let keys: FakeKeys
  var fail: (any Error)? = nil
  var mismatchedLeaf = false

  func enroll(csr: Data, accessToken: String) async throws -> (chainDER: [Data], notAfter: Date) {
    keys.record("enroll")
    if let fail { throw fail }
    let req = try CertificateSigningRequest(derEncoded: Array(csr))
    let pub = mismatchedLeaf ? try Certificate.PrivateKey(try ephemeralSoftwareKey()).publicKey : req.publicKey
    let notAfter = Date().addingTimeInterval(30 * 86400)
    return ([try ca.issueClient(publicKey: pub, notAfter: notAfter), ca.der], notAfter)
  }
}

@Suite(.timeLimit(.minutes(1))) struct DeviceEnrollmentTests {
  let ca: TestCA
  let config: ClusterConfig
  let keys = FakeKeys()
  let storage: LoggingStorage

  init() throws {
    ca = try TestCA(name: "test enrollment CA")
    config = testConfig(addr: "agent.example:443", serverCA: ca)
    storage = LoggingStorage(keys: keys)
  }

  var tag: String { DeviceEnrollment.keyTag(config.id) }
  var pending: String { tag + ".pending" }
  var account: String { DeviceEnrollment.chainAccount(config.id) }

  func enrollment(_ enroller: FakeEnroller) -> DeviceEnrollment {
    DeviceEnrollment(keys: keys, store: storage, enroller: { _ in enroller })
  }

  // MARK: enrollDevice

  @Test func enrollRunsStepsInOrder() async throws {
    let notAfter = try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t")
    #expect(keys.log == [
      "deleteKey(\(pending))", "createKey(\(pending))", "enroll", "save(\(account))", "promoteKey(\(pending) -> \(tag))",
    ])
    #expect(keys.all(pending).isEmpty)
    #expect(keys.all(tag).count == 1)
    #expect(notAfter > Date())
    // Danach lässt sich die Identität bilden.
    let id = try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
    #expect(id.intermediates.count == 1)
  }

  @Test func enrollFailureDeletesPendingAndKeepsOldIdentity() async throws {
    // Bestehende Identität: alter Schlüssel + passende Kette.
    try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t")
    let oldKey = try #require(keys.all(tag).first)
    let oldChain = await storage.items[account]
    keys.record("--")

    let failing = FakeEnroller(ca: ca, keys: keys, fail: OIDCError.loginRequired)
    await #expect(throws: OIDCError.loginRequired) {
      try await enrollment(failing).enrollDevice(config: config, accessToken: "t")
    }
    let after = Array(keys.log.drop(while: { $0 != "--" }).dropFirst())
    #expect(after == ["deleteKey(\(pending))", "createKey(\(pending))", "enroll", "deleteKey(\(pending))"])
    #expect(keys.all(pending).isEmpty)
    #expect(publicBytes(try #require(keys.all(tag).first)) == publicBytes(oldKey))
    #expect(await storage.items[account] == oldChain)
  }

  @Test func enrollRejectsChainForOtherKey() async throws {
    let bad = FakeEnroller(ca: ca, keys: keys, mismatchedLeaf: true)
    await #expect(throws: DeviceIdentityError.invalidChain) {
      try await enrollment(bad).enrollDevice(config: config, accessToken: "t")
    }
    #expect(!keys.log.contains("save(\(account))"))
    #expect(keys.all(pending).isEmpty)
  }

  @Test func saveFailureDeletesPending() async throws {
    await storage.setFailSave(true)
    await #expect(throws: SecureStorageError.locked) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t")
    }
    #expect(keys.log.last == "deleteKey(\(pending))")
    #expect(!keys.log.contains { $0.hasPrefix("promoteKey") })
  }

  // MARK: Nebenläufigkeit identity(for:) / enrollDevice

  /// Der eine Schlüssel unter dem Tag gehört zum Blatt der gespeicherten Kette.
  private func assertSingleMatchingKey(_ store: GatedStorage) async throws {
    let all = keys.all(tag)
    #expect(all.count == 1)
    #expect(keys.all(pending).isEmpty)
    let data = try #require(await store.items[account])
    let chain = try StoredChain.decode(data)
    let leaf = try #require(SecCertificateCreateWithData(nil, chain.chainDER[0] as CFData))
    #expect(DeviceIdentity.publicKeyBytes(of: leaf) == all.first.flatMap(publicBytes))
  }

  @Test func identityDuringEnrollmentKeepsNewKey() async throws {
    // identity(for:) hat die alte Kette gelesen und hängt; währenddessen läuft enrollDevice.
    let store = GatedStorage()
    let e = DeviceEnrollment(keys: keys, store: store, enroller: { [ca, keys] _ in FakeEnroller(ca: ca, keys: keys) })
    try await e.enrollDevice(config: config, accessToken: "t")
    let gate = Gate()
    await store.setGates(load: gate, save: nil)

    let identity = Task { try await e.identity(for: config.id) }
    await gate.waitUntilEntered()
    let enroll = Task { try await e.enrollDevice(config: config, accessToken: "t") }
    try await Task.sleep(for: .milliseconds(100))
    await gate.release()

    _ = try await identity.value
    _ = try await enroll.value
    try await assertSingleMatchingKey(store)
    _ = try await e.identity(for: config.id)
  }

  @Test func enrollmentDuringIdentityDoesNotFailOrLoseKey() async throws {
    // enrollDevice hat die neue Kette gespeichert und hängt vor promoteKey;
    // währenddessen läuft identity(for:).
    let store = GatedStorage()
    let e = DeviceEnrollment(keys: keys, store: store, enroller: { [ca, keys] _ in FakeEnroller(ca: ca, keys: keys) })
    try await e.enrollDevice(config: config, accessToken: "t")
    let gate = Gate()
    await store.setGates(load: nil, save: gate)

    let enroll = Task { try await e.enrollDevice(config: config, accessToken: "t") }
    await gate.waitUntilEntered()
    let identity = Task { try await e.identity(for: config.id) }
    try await Task.sleep(for: .milliseconds(100))
    await gate.release()

    _ = try await enroll.value
    _ = try await identity.value
    try await assertSingleMatchingKey(store)
  }

  @Test func promoteDoneByOtherCallerCountsAsSuccess() async throws {
    // Hat schon jemand anderes befördert, meldet promoteKey keyNotFound; passt der
    // Schlüssel unter dem endgültigen Tag zur Kette, ist die Anmeldung gelungen.
    let keys = self.keys, pending = self.pending, tag = self.tag
    keys.onPromote = { try keys.promoteKey(from: pending, to: tag) }
    try await enrollment(FakeEnroller(ca: ca, keys: keys)).enrollDevice(config: config, accessToken: "t")
    #expect(keys.all(tag).count == 1)
    _ = try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
  }

  // MARK: identity(for:)

  private func storeChain(for key: SecKey, notAfter: Date = Date().addingTimeInterval(86400)) async throws {
    let leaf = try ca.issueClient(publicKey: try Certificate.PrivateKey(key).publicKey, notAfter: notAfter)
    try await storage.save(try StoredChain(chainDER: [leaf, ca.der], notAfter: notAfter).encoded(), account: account)
  }

  @Test func identityPicksKeyMatchingLeafAndRemovesOthers() async throws {
    let stale = try ephemeralSoftwareKey(), current = try ephemeralSoftwareKey()
    keys.put(stale, tag: tag)
    keys.put(current, tag: tag)
    try await storeChain(for: current)

    let id = try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
    var key: SecKey?
    #expect(SecIdentityCopyPrivateKey(id.identity, &key) == errSecSuccess)
    #expect(publicBytes(try #require(key)) == publicBytes(current))
    #expect(keys.all(tag).count == 1, "nicht passende Schlüssel werden entfernt")
    #expect(publicBytes(keys.all(tag)[0]) == publicBytes(current))
  }

  @Test func identityWithoutMatchingKeyNeedsReEnroll() async throws {
    keys.put(try ephemeralSoftwareKey(), tag: tag)
    try await storeChain(for: try ephemeralSoftwareKey())
    await #expect(throws: DeviceIdentityError.reEnrollNeeded) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
    }
  }

  @Test func identityFinishesInterruptedPromote() async throws {
    // Absturz nach dem Speichern der Kette, vor promoteKey: Kette passt zum pending-Schlüssel.
    let old = try ephemeralSoftwareKey(), new = try ephemeralSoftwareKey()
    keys.put(old, tag: tag)
    keys.put(new, tag: pending)
    try await storeChain(for: new)

    let id = try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
    var key: SecKey?
    #expect(SecIdentityCopyPrivateKey(id.identity, &key) == errSecSuccess)
    #expect(publicBytes(try #require(key)) == publicBytes(new))
    #expect(keys.log.contains("promoteKey(\(pending) -> \(tag))"))
  }

  // MARK: removeIdentity

  @Test func removeIdentityDeletesKeysAndChain() async throws {
    let e = enrollment(FakeEnroller(ca: ca, keys: keys))
    try await e.enrollDevice(config: config, accessToken: "t")
    keys.put(try ephemeralSoftwareKey(), tag: pending)  // Rest eines abgebrochenen Enrolls
    keys.record("--")

    try await e.removeIdentity(for: config.id)

    let after = Array(keys.log.drop(while: { $0 != "--" }).dropFirst())
    #expect(after == ["deleteKey(\(tag))", "deleteKey(\(pending))"])
    #expect(keys.all(tag).isEmpty)
    #expect(keys.all(pending).isEmpty)
    #expect(await storage.items[account] == nil)
    await #expect(throws: DeviceIdentityError.notEnrolled) { try await e.identity(for: config.id) }
  }

  @Test func identityWithoutChainIsNotEnrolled() async throws {
    await #expect(throws: DeviceIdentityError.notEnrolled) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
    }
  }

  @Test func identityWithExpiredChainIsExpired() async throws {
    let k = try ephemeralSoftwareKey()
    keys.put(k, tag: tag)
    try await storeChain(for: k, notAfter: Date().addingTimeInterval(-60))
    await #expect(throws: DeviceIdentityError.expired) {
      try await enrollment(FakeEnroller(ca: ca, keys: keys)).identity(for: config.id)
    }
  }
}
