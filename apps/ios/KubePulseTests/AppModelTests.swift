import CryptoKit
import Foundation
import KubePulseKit
import Security
import SwiftASN1
import X509
import XCTest

@testable import KubePulse

// AppModel mit Ersatz-Abhängigkeiten: kein Netz, keine Keychain, kein Browser.

// MARK: Fakes

/// Schlüssel im Speicher (Software, nicht permanent) mit Protokoll der Löschungen.
final class MemoryKeys: DeviceKeyProvider, @unchecked Sendable {
  private let lock = NSLock()
  private var store: [String: [SecKey]] = [:]
  private var deletedTags: [String] = []

  private func locked<R>(_ f: () throws -> R) rethrows -> R { lock.lock(); defer { lock.unlock() }; return try f() }
  var deleted: [String] { locked { deletedTags } }
  func has(_ tag: String) -> Bool { locked { !(store[tag] ?? []).isEmpty } }

  func createKey(tag: String) throws -> SecKey {
    let attrs: [String: Any] = [kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom, kSecAttrKeySizeInBits as String: 256]
    var err: Unmanaged<CFError>?
    guard let k = SecKeyCreateRandomKey(attrs as CFDictionary, &err) else { throw SecureStorageError.csrFailed }
    try locked {
      guard (store[tag] ?? []).isEmpty else { throw SecureStorageError.keyExists }
      store[tag] = [k]
    }
    return k
  }
  func key(tag: String) throws -> SecKey? { locked { store[tag]?.first } }
  func keys(tag: String) throws -> [SecKey] { locked { store[tag] ?? [] } }
  func deleteKey(tag: String) throws { locked { deletedTags.append(tag); store[tag] = nil } }
  func deleteKeys(tag: String, keeping keep: SecKey) throws {}
  func promoteKey(from pendingTag: String, to tag: String) throws {
    try locked {
      guard let p = store[pendingTag], p.count == 1 else { throw SecureStorageError.keyNotFound }
      store[tag] = p
      store[pendingTag] = nil
    }
  }
}

actor MemorySecrets: TokenStorage {
  private(set) var items: [String: Data] = [:]
  func save(_ data: Data, account: String) { items[account] = data }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

final class MemoryClusterStore: ClusterStore, @unchecked Sendable {
  private let lock = NSLock()
  private var records: [ClusterRecord]
  private(set) var saves = 0
  init(_ records: [ClusterRecord] = []) { self.records = records }
  var saved: [ClusterRecord] { lock.lock(); defer { lock.unlock() }; return records }
  func load() throws -> [ClusterRecord] { saved }
  func save(_ records: [ClusterRecord]) throws {
    lock.lock(); defer { lock.unlock() }
    self.records = records
    saves += 1
  }
}

@MainActor final class FakeLogin: LoginProvider {
  private(set) var calls: [(issuer: URL, clientID: String)] = []
  var idToken: String?
  func login(issuer: URL, clientID: String) async throws -> Tokens {
    calls.append((issuer, clientID))
    return Tokens(
      accessToken: "access-\(calls.count)", refreshToken: "refresh-\(calls.count)", idToken: idToken,
      expiresAt: Date().addingTimeInterval(600))
  }
}

struct AlwaysOwner: OwnerAuthenticator {
  func authenticate(reason: String) async -> Bool { true }
}

/// Signiert die CSR mit einer Test-CA (Kette passt zum neuen Schlüssel).
struct LocalEnroller: DeviceEnroller {
  let notAfter: Date
  func enroll(csr: Data, accessToken: String) async throws -> (chainDER: [Data], notAfter: Date) {
    let req = try CertificateSigningRequest(derEncoded: Array(csr))
    let caKey = P256.Signing.PrivateKey()
    let name = try DistinguishedName { CommonName("test enrollment CA") }
    let ca = try Certificate(
      version: .v3, serialNumber: .init(), publicKey: .init(caKey.publicKey),
      notValidBefore: Date().addingTimeInterval(-60), notValidAfter: notAfter,
      issuer: name, subject: name, signatureAlgorithm: .ecdsaWithSHA256,
      extensions: try Certificate.Extensions { Critical(BasicConstraints.isCertificateAuthority(maxPathLength: nil)) },
      issuerPrivateKey: .init(caKey))
    let leaf = try Certificate(
      version: .v3, serialNumber: .init(), publicKey: req.publicKey,
      notValidBefore: Date().addingTimeInterval(-60), notValidAfter: notAfter,
      issuer: name, subject: try DistinguishedName { CommonName("kube-pulse device") },
      signatureAlgorithm: .ecdsaWithSHA256,
      extensions: try Certificate.Extensions { Critical(BasicConstraints.notCertificateAuthority) },
      issuerPrivateKey: .init(caKey))
    return ([try derBytes(leaf), try derBytes(ca)], notAfter)
  }
}

func derBytes(_ c: Certificate) throws -> Data {
  var s = DER.Serializer()
  try s.serialize(c)
  return Data(s.serializedBytes)
}

/// Selbst signierte Server-CA (CA:true) als DER.
func serverCADER() throws -> Data {
  let key = P256.Signing.PrivateKey()
  let name = try DistinguishedName { CommonName("test server CA") }
  let cert = try Certificate(
    version: .v3, serialNumber: .init(), publicKey: .init(key.publicKey),
    notValidBefore: Date().addingTimeInterval(-60), notValidAfter: Date().addingTimeInterval(86400),
    issuer: name, subject: name, signatureAlgorithm: .ecdsaWithSHA256,
    extensions: try Certificate.Extensions { Critical(BasicConstraints.isCertificateAuthority(maxPathLength: nil)) },
    issuerPrivateKey: .init(key))
  return try derBytes(cert)
}

/// Kanonischer Einrichtungs-Link (wie `kubepulse setup-link`).
func setupLink(name: String, issuer: String, ca: Data, host: String = "pulse.example.org") -> String {
  func esc(_ s: String) -> String {
    var out = ""
    for b in s.utf8 {
      let c = Character(Unicode.Scalar(b))
      if c.isASCII && (c.isLetter || c.isNumber || "-_.~".contains(c)) { out.append(c) } else { out += String(format: "%%%02X", b) }
    }
    return out
  }
  let b64 = ca.base64EncodedString().replacingOccurrences(of: "+", with: "-")
    .replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
  return "kubepulse://add?v=1&name=\(esc(name))&addr=\(esc(host + ":9090"))"
    + "&enroll=\(esc(host + ":9443"))&issuer=\(esc(issuer))&client=kube-pulse&ca=\(b64)"
}

func pulse(status: Kubepulse_V1_Status, nodesReady: Int32 = 3, nodesTotal: Int32 = 3, interval: Int32 = 15) -> Kubepulse_V1_Pulse {
  var p = Kubepulse_V1_Pulse()
  p.status = status
  p.nodesReady = nodesReady
  p.nodesTotal = nodesTotal
  p.intervalSeconds = interval
  return p
}

// MARK: Tests

@MainActor
final class AppModelTests: XCTestCase {
  let issuerA = "https://login.example.org/realms/a"
  let issuerB = "https://login.example.org/realms/b"
  var keys: MemoryKeys!
  var secrets: MemorySecrets!
  var clusterStore: MemoryClusterStore!
  var login: FakeLogin!
  var defaults: UserDefaults!
  var suiteName: String!

  override func setUp() async throws {
    keys = MemoryKeys()
    secrets = MemorySecrets()
    clusterStore = MemoryClusterStore()
    login = FakeLogin()
    suiteName = "AppModelTests-\(UUID().uuidString)"
    defaults = UserDefaults(suiteName: suiteName)
  }

  override func tearDown() async throws {
    defaults.removePersistentDomain(forName: suiteName)
  }

  func makeModel(now: @escaping @Sendable () -> Date = { Date() }) -> AppModel {
    AppModel(environment: AppEnvironment(
      clusterStore: clusterStore, secrets: secrets, keys: keys, login: login,
      enroller: { _ in LocalEnroller(notAfter: Date().addingTimeInterval(30 * 86400)) },
      pulseSource: nil, oidcClient: { _, _ in throw URLError(.notConnectedToInternet) },
      ownerAuth: AlwaysOwner(), defaults: defaults, now: now))
  }

  func addCluster(_ model: AppModel, name: String, issuer: String) async throws -> UUID {
    let host = name.lowercased() + ".example.org"
    model.add(from: URL(string: setupLink(name: name, issuer: issuer, ca: try serverCADER(), host: host))!)
    XCTAssertNotNil(model.pendingAdd, model.errorMessage ?? "")
    await model.confirmAdd()
    XCTAssertNil(model.errorMessage)
    return try XCTUnwrap(model.clusters.first(where: { $0.config.name == name })?.id)
  }

  func testSetupLinkShowsConfirmationAndSavesOnlyAfterConfirm() async throws {
    let model = makeModel()
    let ca = try serverCADER()
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: ca))!)

    // Bestätigung mit allen Werten und SHA-256-Fingerprint der Server-CA.
    let pending = try XCTUnwrap(model.pendingAdd)
    XCTAssertEqual(pending.config.name, "Produktion")
    XCTAssertEqual(pending.config.addr, "pulse.example.org:9090")
    XCTAssertEqual(pending.config.enrollAddr, "pulse.example.org:9443")
    XCTAssertEqual(pending.config.issuer.absoluteString, issuerA)
    XCTAssertEqual(pending.config.clientID, "kube-pulse")
    let hex = SHA256.hash(data: ca).map { String(format: "%02X", $0) }.joined()
    XCTAssertEqual(pending.fingerprint.filter { $0.isHexDigit }, hex)

    // Vor der Bestätigung: nichts gespeichert, nichts angemeldet, nichts kontaktiert.
    XCTAssertTrue(model.clusters.isEmpty)
    XCTAssertEqual(clusterStore.saves, 0)
    XCTAssertTrue(login.calls.isEmpty)
    let before = await secrets.items
    XCTAssertTrue(before.isEmpty)

    await model.confirmAdd()

    XCTAssertNil(model.pendingAdd)
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(login.calls.count, 1)
    XCTAssertEqual(model.clusters.map(\.config.name), ["Produktion"])
    XCTAssertEqual(clusterStore.saved.map(\.config.name), ["Produktion"])
    let id = model.clusters[0].id
    XCTAssertTrue(keys.has(DeviceEnrollment.keyTag(id)))
    let after = await secrets.items
    XCTAssertNotNil(after[DeviceEnrollment.chainAccount(id)])
    XCTAssertNotNil(after["token." + issuerA])
  }

  func testCancelledConfirmationStoresNothing() async throws {
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Staging", issuer: issuerA, ca: try serverCADER()))!)
    model.cancelAdd()
    XCTAssertNil(model.pendingAdd)
    XCTAssertTrue(model.clusters.isEmpty)
    XCTAssertEqual(clusterStore.saves, 0)
    XCTAssertTrue(login.calls.isEmpty)
  }

  func testInvalidLinkShowsErrorWithoutConfirmation() {
    let model = makeModel()
    model.add(from: URL(string: "kubepulse://add?v=1&name=x")!)
    XCTAssertNil(model.pendingAdd)
    XCTAssertNotNil(model.errorMessage)
  }

  func testRemoveDeletesKeyChainAndTokensOnlyWithLastClusterOfIssuer() async throws {
    let model = makeModel()
    let a1 = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let a2 = try await addCluster(model, name: "Staging", issuer: issuerA)
    let b1 = try await addCluster(model, name: "Lab", issuer: issuerB)

    await model.remove(a1)
    XCTAssertEqual(Set(model.clusters.map(\.id)), [a2, b1])
    XCTAssertEqual(Set(clusterStore.saved.map(\.id)), [a2, b1])
    XCTAssertTrue(keys.deleted.contains(DeviceEnrollment.keyTag(a1)))
    XCTAssertTrue(keys.deleted.contains(DeviceEnrollment.keyTag(a1) + ".pending"))
    XCTAssertFalse(keys.has(DeviceEnrollment.keyTag(a1)))
    var items = await secrets.items
    XCTAssertNil(items[DeviceEnrollment.chainAccount(a1)])
    XCTAssertNotNil(items["token." + issuerA], "Issuer A hat noch einen Cluster")
    XCTAssertNotNil(items[DeviceEnrollment.chainAccount(a2)])

    await model.remove(a2)
    items = await secrets.items
    XCTAssertNil(items[DeviceEnrollment.chainAccount(a2)])
    XCTAssertNil(items["token." + issuerA], "letzter Cluster von Issuer A: Tokens weg")
    XCTAssertNotNil(items["token." + issuerB])
    XCTAssertNotNil(items[DeviceEnrollment.chainAccount(b1)])
    XCTAssertTrue(keys.has(DeviceEnrollment.keyTag(b1)))
    XCTAssertEqual(model.clusters.map(\.id), [b1])
  }

  func testCrashingPodsBeyondListShowMoreCount() {
    var p = pulse(status: .yellow)
    p.podsCrashing = 25
    p.crashingPods = (0..<20).map { i in
      var c = Kubepulse_V1_CrashingPod()
      c.namespace = "ns"
      c.name = "pod-\(i)"
      c.restarts = 3
      return c
    }
    let summary = ClusterSummary(state: .live(p, receivedAt: Date()), now: Date())
    XCTAssertEqual(summary.crashingPods.count, 20)
    XCTAssertEqual(summary.hiddenCrashingPods, 5)
    XCTAssertEqual(L10n.format("detail.moreCrashing %lld", 5, language: "de"), "+5 weitere")
    XCTAssertEqual(L10n.format("detail.moreCrashing %lld", 5, language: "en"), "+5 more")

    var full = p
    full.podsCrashing = 20
    XCTAssertEqual(ClusterSummary(state: .live(full, receivedAt: Date()), now: Date()).hiddenCrashingPods, 0)
  }

  func testRenewalHintFromDay20OfChainValidity() {
    let enrolled = Date(timeIntervalSince1970: 1_800_000_000)
    let record = ClusterRecord(
      config: ClusterConfig(
        name: "p", addr: "a:1", enrollAddr: "a:2", issuer: URL(string: issuerA)!, clientID: "c",
        serverCADER: Data()),
      enrolledAt: enrolled, deviceNotAfter: enrolled.addingTimeInterval(30 * 86400), signedInAs: nil)
    XCTAssertFalse(record.needsRenewal(now: enrolled.addingTimeInterval(20 * 86400 - 60)))
    XCTAssertTrue(record.needsRenewal(now: enrolled.addingTimeInterval(20 * 86400)))
    XCTAssertTrue(record.needsRenewal(now: enrolled.addingTimeInterval(29 * 86400)))
  }

  func testLockEnabledByDefaultAndPersisted() {
    let model = makeModel()
    XCTAssertTrue(model.lockEnabled)
    XCTAssertTrue(model.isLocked, "beim Start gesperrt")
    model.lockEnabled = false
    XCTAssertFalse(makeModel().lockEnabled)
  }

  func testOverallIsGreyWhenAClusterIsStale() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let b = try await addCluster(model, name: "Staging", issuer: issuerA)

    model.setState(.live(pulse(status: .green), receivedAt: now.addingTimeInterval(-2)), for: a)
    model.setState(.live(pulse(status: .green), receivedAt: now.addingTimeInterval(-3)), for: b)
    XCTAssertEqual(model.overall, .green)

    // 15-s-Intervall: veraltet nach 2 × 15 + 10 = 40 s.
    model.setState(.live(pulse(status: .green), receivedAt: now.addingTimeInterval(-41)), for: b)
    XCTAssertEqual(model.overall, .grey)
    XCTAssertEqual(model.rows(now: now).first?.id, b, "schlimmster zuerst")

    model.setState(.notAuthorized, for: b)
    XCTAssertEqual(model.overall, .grey)
    model.setState(.live(pulse(status: .red, nodesReady: 2), receivedAt: now), for: a)
    XCTAssertEqual(model.overall, .red)
  }

  func testKeychainAccessGroupFailsClosed() {
    let suffix = "io.github.marcobockelbrink.kubepulse.shared"
    XCTAssertEqual(try KeychainGroup.resolve(["KPKeychainAccessGroup": "755278A9P4." + suffix], requireTeamPrefix: true),
                   "755278A9P4." + suffix)
    XCTAssertThrowsError(try KeychainGroup.resolve(nil, requireTeamPrefix: true))
    XCTAssertThrowsError(try KeychainGroup.resolve(["KPKeychainAccessGroup": suffix], requireTeamPrefix: true))
    XCTAssertThrowsError(try KeychainGroup.resolve(["KPKeychainAccessGroup": "$(AppIdentifierPrefix)" + suffix], requireTeamPrefix: false))
    XCTAssertThrowsError(try KeychainGroup.resolve(["KPKeychainAccessGroup": "OTHERTEAM1.other.group"], requireTeamPrefix: true))
    XCTAssertEqual(try KeychainGroup.resolve(["KPKeychainAccessGroup": suffix], requireTeamPrefix: false), suffix)
  }

  func testReasonTextsArePluralizedInGerman() {
    let red = ClusterSummary(state: .live(pulse(status: .red, nodesReady: 5, nodesTotal: 6), receivedAt: Date()), now: Date())
    XCTAssertEqual(red.reason(language: "de"), "1 Node nicht bereit")
    let red2 = ClusterSummary(state: .live(pulse(status: .red, nodesReady: 4, nodesTotal: 6), receivedAt: Date()), now: Date())
    XCTAssertEqual(red2.reason(language: "de"), "2 Nodes nicht bereit")
    XCTAssertEqual(ClusterSummary(state: .notAuthorized, now: Date()).reason(language: "de"), "Keine Berechtigung")
  }

  func testIDTokenNameIsShownAsSignedInAs() async throws {
    // Nur zur Anzeige, ungeprüft: Payload {"preferred_username":"alice"}.
    let payload = Data(#"{"preferred_username":"alice","sub":"1"}"#.utf8).base64EncodedString()
      .replacingOccurrences(of: "=", with: "")
    login.idToken = "e30.\(payload).sig"
    let model = makeModel()
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertEqual(model.clusters.first(where: { $0.id == id })?.signedInAs, "alice")
  }
}
