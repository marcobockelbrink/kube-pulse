import Combine
import CryptoKit
import Foundation
import GRPCCore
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
  private var createdTags: [String] = []

  private func locked<R>(_ f: () throws -> R) rethrows -> R { lock.lock(); defer { lock.unlock() }; return try f() }
  var deleted: [String] { locked { deletedTags } }
  var created: [String] { locked { createdTags } }
  func has(_ tag: String) -> Bool { locked { !(store[tag] ?? []).isEmpty } }

  func createKey(tag: String) throws -> SecKey {
    let attrs: [String: Any] = [kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom, kSecAttrKeySizeInBits as String: 256]
    var err: Unmanaged<CFError>?
    guard let k = SecKeyCreateRandomKey(attrs as CFDictionary, &err) else { throw SecureStorageError.csrFailed }
    try locked {
      guard (store[tag] ?? []).isEmpty else { throw SecureStorageError.keyExists }
      store[tag] = [k]
      createdTags.append(tag)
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
  private var present: Bool
  private(set) var saves = 0
  private var loadFails = false
  private var saveFails = false
  /// - Parameter missing: wie nach einer Neuinstallation (keine Datei).
  init(_ records: [ClusterRecord] = [], missing: Bool = false) { self.records = records; present = !missing }
  func exists() -> Bool { lock.lock(); defer { lock.unlock() }; return present }
  var saved: [ClusterRecord] { lock.lock(); defer { lock.unlock() }; return records }
  /// `true`: Lesen scheitert (z. B. Start vor dem ersten Entsperren).
  var failLoad: Bool {
    get { lock.lock(); defer { lock.unlock() }; return loadFails }
    set { lock.lock(); loadFails = newValue; lock.unlock() }
  }
  func load() throws -> [ClusterRecord] {
    if failLoad { throw CocoaError(.fileReadNoPermission) }
    return saved
  }
  /// `true`: Speichern scheitert (z. B. Speicher voll).
  var failSave: Bool {
    get { lock.lock(); defer { lock.unlock() }; return saveFails }
    set { lock.lock(); saveFails = newValue; lock.unlock() }
  }
  func save(_ records: [ClusterRecord]) throws {
    if failSave { throw CocoaError(.fileWriteOutOfSpace) }
    lock.lock(); defer { lock.unlock() }
    self.records = records
    present = true
    saves += 1
  }
}

@MainActor final class FakeLogin: LoginProvider {
  private(set) var calls: [(issuer: URL, clientID: String, jkt: String)] = []
  var idToken: String?
  /// `false`: Anmeldedienst ohne DPoP (token_type Bearer).
  var bound = true
  var cancel = false
  /// Sitzung beim Anmeldedienst (`sid` im ID-Token) je Anmeldung (1, 2, …).
  var sid: ((Int) -> String)?
  /// Dauer der Anmeldung im Browser (bis der Rücksprung kommt).
  var delay: Duration?
  func login(issuer: URL, clientID: String, signer: DPoPSigner) async throws -> Tokens {
    calls.append((issuer, clientID, signer.jkt))
    if let delay { try? await Task.sleep(for: delay) }
    if cancel { throw LoginCancelled() }
    let id = sid.map { idTokenWith(["sid": $0(calls.count)]) } ?? idToken
    return Tokens(
      accessToken: "access-\(calls.count)", refreshToken: "refresh-\(calls.count)", idToken: id,
      isBound: bound, expiresAt: Date().addingTimeInterval(600))
  }
}

/// Anmeldedienst ohne Netz: Discovery und Widerruf, protokolliert die Anfragen.
final class StubIdP: URLProtocol, @unchecked Sendable {
  struct Request: Sendable { let path: String; let form: String; let dpop: String? }
  private static let lock = NSLock()
  nonisolated(unsafe) private static var log: [Request] = []
  static var requests: [Request] { lock.lock(); defer { lock.unlock() }; return log }
  nonisolated(unsafe) private static var revokeDelayValue: TimeInterval = 0
  /// Verzögerung der Antwort auf `/revoke` (langsamer Anmeldedienst).
  static var revokeDelay: TimeInterval {
    get { lock.lock(); defer { lock.unlock() }; return revokeDelayValue }
    set { lock.lock(); revokeDelayValue = newValue; lock.unlock() }
  }
  static func reset() { lock.lock(); log = []; revokeDelayValue = 0; lock.unlock() }

  static var session: URLSession {
    let cfg = URLSessionConfiguration.ephemeral
    cfg.protocolClasses = [StubIdP.self]
    return URLSession(configuration: cfg)
  }

  override class func canInit(with request: URLRequest) -> Bool { true }
  override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
  override func stopLoading() {}

  override func startLoading() {
    guard let url = request.url else { return }
    var body = request.httpBody ?? Data()
    if body.isEmpty, let s = request.httpBodyStream {
      s.open()
      var buf = [UInt8](repeating: 0, count: 4096)
      while s.hasBytesAvailable { let n = s.read(&buf, maxLength: buf.count); if n <= 0 { break }; body.append(buf, count: n) }
      s.close()
    }
    Self.lock.lock()
    Self.log.append(Request(path: url.path, form: String(decoding: body, as: UTF8.self), dpop: request.value(forHTTPHeaderField: "DPoP")))
    Self.lock.unlock()
    let issuer = url.scheme! + "://" + url.host! + url.path.replacingOccurrences(of: "/.well-known/openid-configuration", with: "")
    let json = url.path.hasSuffix("/.well-known/openid-configuration")
      ? #"{"issuer":"\#(issuer)","authorization_endpoint":"\#(issuer)/auth","token_endpoint":"\#(issuer)/token","revocation_endpoint":"\#(issuer)/revoke"}"#
      : "{}"
    let resp = HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: ["Content-Type": "application/json"])!
    let respond = { [self] in
      client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
      client?.urlProtocol(self, didLoad: Data(json.utf8))
      client?.urlProtocolDidFinishLoading(self)
    }
    let delay = url.path.hasSuffix("/revoke") ? Self.revokeDelay : 0
    if delay > 0 {
      DispatchQueue.global().asyncAfter(deadline: .now() + delay, execute: respond)
    } else {
      respond()
    }
  }
}

struct AlwaysOwner: OwnerAuthenticator {
  func authenticate(reason: String) async -> Bool { true }
}

/// Zählt Face-ID-Abfragen und lehnt ab (bleibt gesperrt).
actor CountingOwner: OwnerAuthenticator {
  private(set) var calls = 0
  func authenticate(reason: String) async -> Bool {
    calls += 1
    return false
  }
}

/// Agent, der nie etwas sendet (Verbindung bleibt offen).
struct SilentSource: PulseSource {
  func watch(accessToken: @escaping @Sendable () async throws -> String) -> AsyncThrowingStream<Kubepulse_V1_Pulse, any Error> {
    AsyncThrowingStream { _ in }
  }
}

/// Agent, der sofort einen grünen Puls sendet und dann offen bleibt.
struct OnePulseSource: PulseSource {
  func watch(accessToken: @escaping @Sendable () async throws -> String) -> AsyncThrowingStream<Kubepulse_V1_Pulse, any Error> {
    AsyncThrowingStream { c in c.yield(pulse(status: .green)) }
  }
}

/// Zählt das Leeren der Keychain; kann scheitern (Gerät noch gesperrt).
final class Wiper: @unchecked Sendable {
  private let lock = NSLock()
  private var n = 0
  var fail = false
  var calls: Int { lock.lock(); defer { lock.unlock() }; return n }
  func wipe() throws {
    lock.lock(); defer { lock.unlock() }
    n += 1
    if fail { throw SecureStorageError.locked }
  }
}

final class Clock: @unchecked Sendable {
  private let lock = NSLock()
  private var t: Date
  init(_ t: Date) { self.t = t }
  var now: Date { lock.lock(); defer { lock.unlock() }; return t }
  func advance(_ s: TimeInterval) { lock.lock(); t = t.addingTimeInterval(s); lock.unlock() }
}

/// Unsigniertes ID-Token mit den angegebenen Claims (nur Anzeige/Sitzungs-ID).
func idTokenWith(_ claims: [String: String]) -> String {
  let json = try! JSONSerialization.data(withJSONObject: claims)
  let b64 = json.base64EncodedString().replacingOccurrences(of: "+", with: "-")
    .replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
  return "eyJhbGciOiJub25lIn0.\(b64).sig"
}

/// Schalter, der aus `@Sendable`-Closures gelesen wird.
final class Flag: @unchecked Sendable {
  private let lock = NSLock()
  private var value = false
  var on: Bool {
    get { lock.lock(); defer { lock.unlock() }; return value }
    set { lock.lock(); value = newValue; lock.unlock() }
  }
}

/// Registrierung, die der Agent ablehnt.
struct FailingEnroller: DeviceEnroller {
  func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date) {
    throw URLError(.cannotConnectToHost)
  }
}

/// Merkt sich, was bei der Registrierung ankam (aus `@Sendable`-Closures).
final class EnrollLog: @unchecked Sendable {
  private let lock = NSLock()
  private var seen: [String?] = []
  var idTokens: [String?] { lock.lock(); defer { lock.unlock() }; return seen }
  func record(_ idToken: String?) { lock.lock(); seen.append(idToken); lock.unlock() }
}

/// Signiert die CSR mit einer Test-CA (Kette passt zum neuen Schlüssel).
struct LocalEnroller: DeviceEnroller {
  let notAfter: Date
  var log: EnrollLog?
  func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date) {
    log?.record(idToken)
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

/// Ersatz für den CA-Abruf: liefert der Reihe nach die vorgegebenen Ergebnisse.
final class FakeCAFetcher: ServerCAFetcher, @unchecked Sendable {
  private let lock = NSLock()
  private var results: [Result<Data, ServerCAFetchError>]
  private var log: [(addr: String, sha: Data)] = []
  init(_ results: [Result<Data, ServerCAFetchError>] = []) { self.results = results }
  var calls: [(addr: String, sha: Data)] { lock.lock(); defer { lock.unlock() }; return log }
  func fetchCA(enrollAddr: String, expectedSHA256: Data) async throws(ServerCAFetchError) -> Data {
    let r: Result<Data, ServerCAFetchError> = lock.withLock {
      log.append((enrollAddr, expectedSHA256))
      return results.isEmpty ? .failure(.unreachable) : results.removeFirst()
    }
    return try r.get()
  }
}

/// Einrichtungs-Link v2 (nur Fingerabdruck der CA, wie `kubepulse setup-link` ohne `--embed-ca`).
func setupLinkV2(name: String, issuer: String, ca: Data, host: String = "pulse.example.org") -> String {
  let v1 = setupLink(name: name, issuer: issuer, ca: ca, host: host)
  let caf = Data(SHA256.hash(data: ca)).base64EncodedString().replacingOccurrences(of: "+", with: "-")
    .replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
  let head = v1[..<v1.range(of: "&ca=")!.lowerBound].replacingOccurrences(of: "?v=1&", with: "?v=2&")
  return head + "&caf=" + caf
}

/// Kanonischer Einrichtungs-Link (wie `kubepulse setup-link`).
func setupLink(
  name: String, issuer: String, ca: Data, host: String = "pulse.example.org", enrollHost: String? = nil,
  client: String = "kube-pulse"
) -> String {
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
    + "&enroll=\(esc((enrollHost ?? host) + ":9443"))&issuer=\(esc(issuer))&client=\(client)&ca=\(b64)"
}

func pulse(status: Kubepulse_V1_Status, nodesReady: Int32 = 3, nodesTotal: Int32 = 3, interval: Int32 = 15) -> Kubepulse_V1_Pulse {
  var p = Kubepulse_V1_Pulse()
  p.status = status
  p.nodesReady = nodesReady
  p.nodesTotal = nodesTotal
  p.intervalSeconds = interval
  return p
}


// MARK: Verlauf (Ereignis-Log)

/// Ablage des Verlaufs im Speicher; Lesen kann scheitern (vor dem ersten Entsperren).
final class MemoryEventLogStore: EventLogStore, @unchecked Sendable {
  private let lock = NSLock()
  private var entries: [LogEntry]
  private var loadFails = false
  private var n = 0
  init(_ entries: [LogEntry] = []) { self.entries = entries }
  var saved: [LogEntry] { lock.lock(); defer { lock.unlock() }; return entries }
  var saves: Int { lock.lock(); defer { lock.unlock() }; return n }
  var failLoad: Bool {
    get { lock.lock(); defer { lock.unlock() }; return loadFails }
    set { lock.lock(); loadFails = newValue; lock.unlock() }
  }
  func load() throws -> [LogEntry] {
    if failLoad { throw CocoaError(.fileReadNoPermission) }
    return saved
  }
  func save(_ entries: [LogEntry]) throws {
    lock.lock(); defer { lock.unlock() }
    self.entries = entries
    n += 1
  }
}

/// Agent-Verlauf: zählt Abrufe, liefert einen Farbwechsel grün → gelb.
final class FakeHistory: EventHistorySource, @unchecked Sendable {
  private let lock = NSLock()
  private var n = 0
  private var since: [Date?] = []
  private var running = 0
  private var maxRunning = 0
  private var pause: Duration?
  /// Dauer je Abruf.
  var delay: Duration? {
    get { lock.lock(); defer { lock.unlock() }; return pause }
    set { lock.lock(); pause = newValue; lock.unlock() }
  }
  var calls: Int { lock.lock(); defer { lock.unlock() }; return n }
  /// Höchstzahl gleichzeitig laufender Abrufe.
  var maxConcurrent: Int { lock.lock(); defer { lock.unlock() }; return maxRunning }
  /// `since` je Abruf, in Reihenfolge.
  var sinces: [Date?] { lock.lock(); defer { lock.unlock() }; return since }
  private func bump(_ s: Date?) { lock.lock(); n += 1; since.append(s); lock.unlock() }
  private func begin() -> Duration? {
    lock.lock(); defer { lock.unlock() }
    running += 1
    maxRunning = max(maxRunning, running)
    return pause
  }
  private func end() { lock.lock(); running -= 1; lock.unlock() }
  func listEvents(since: Date?, accessToken: String) async throws -> AgentHistory {
    bump(since)
    let delay = begin()
    if let delay { try? await Task.sleep(for: delay) }
    end()
    var e = Kubepulse_V1_PulseEvent()
    e.id = "abc123"
    e.time = .init(date: Date().addingTimeInterval(-120))
    e.from = .green
    e.to = .yellow
    return AgentHistory(events: [e], recordingSince: Date().addingTimeInterval(-3600))
  }
}

/// Agent je Cluster (nach Name): jeder Verbindungsaufbau nimmt den nächsten
/// Schritt aus dem Skript (danach: Puls und offen bleiben). `.pulse` hält die
/// Verbindung offen; `push()` sendet weitere Pulse, `drop()` trennt.
final class ScriptedAgent: @unchecked Sendable {
  enum Step { case pulse, fail(any Error) }
  private let lock = NSLock()
  private var scripts: [String: [Step]]
  private var open: [String: AsyncThrowingStream<Kubepulse_V1_Pulse, any Error>.Continuation] = [:]
  private var connectCount: [String: Int] = [:]
  init(_ scripts: [String: [Step]]) { self.scripts = scripts }

  /// Verbindungsaufbauten je Cluster.
  func connects(_ name: String) -> Int { lock.lock(); defer { lock.unlock() }; return connectCount[name, default: 0] }

  func source(for name: String) -> any PulseSource {
    lock.lock(); defer { lock.unlock() }
    connectCount[name, default: 0] += 1
    let step = scripts[name]?.isEmpty == false ? scripts[name]!.removeFirst() : .pulse
    return Scripted(step: step) { [weak self] c in self?.keep(c, name) }
  }

  private func keep(_ c: AsyncThrowingStream<Kubepulse_V1_Pulse, any Error>.Continuation, _ name: String) {
    lock.lock(); open[name] = c; lock.unlock()
  }

  func push(_ name: String) { lock.lock(); let c = open[name]; lock.unlock(); c?.yield(pulse(status: .green)) }
  func drop(_ name: String) {
    lock.lock(); let c = open[name]; open[name] = nil; lock.unlock()
    c?.finish(throwing: URLError(.networkConnectionLost))
  }

  private struct Scripted: PulseSource {
    let step: Step
    let keep: @Sendable (AsyncThrowingStream<Kubepulse_V1_Pulse, any Error>.Continuation) -> Void
    func watch(accessToken: @escaping @Sendable () async throws -> String) -> AsyncThrowingStream<Kubepulse_V1_Pulse, any Error> {
      let (stream, c) = AsyncThrowingStream.makeStream(of: Kubepulse_V1_Pulse.self)
      switch step {
      case .pulse:
        keep(c)
        c.yield(pulse(status: .green))
      case .fail(let e):
        c.finish(throwing: e)
      }
      return stream
    }
  }
}

extension ScriptedAgent.Step: @unchecked Sendable {}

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
  var wiper: Wiper!
  var enrollFails: Flag!
  var enrollLog: EnrollLog!
  var eventStore: MemoryEventLogStore!
  var caFetcher: FakeCAFetcher!

  override func setUp() async throws {
    keys = MemoryKeys()
    secrets = MemorySecrets()
    clusterStore = MemoryClusterStore()
    login = FakeLogin()
    suiteName = "AppModelTests-\(UUID().uuidString)"
    defaults = UserDefaults(suiteName: suiteName)
    StubIdP.reset()
    wiper = Wiper()
    enrollFails = Flag()
    enrollLog = EnrollLog()
    eventStore = MemoryEventLogStore()
    caFetcher = FakeCAFetcher()
  }

  override func tearDown() async throws {
    defaults.removePersistentDomain(forName: suiteName)
  }

  func makeModel(
    now: @escaping @Sendable () -> Date = { Date() }, owner: any OwnerAuthenticator = AlwaysOwner(),
    source: (@Sendable (ClusterConfig, DeviceIdentity) -> any PulseSource)? = nil,
    history: FakeHistory? = nil, push: PushEnvironment? = nil
  ) -> AppModel {
    var eventSource: (@Sendable (ClusterConfig, DeviceIdentity) -> any EventHistorySource)?
    if let history { eventSource = { _, _ in history } }
    return AppModel(environment: AppEnvironment(
      clusterStore: clusterStore, secrets: secrets, keys: keys, login: login,
      enroller: { [enrollFails, enrollLog] _ in
        enrollFails!.on
          ? FailingEnroller() as any DeviceEnroller
          : LocalEnroller(notAfter: Date().addingTimeInterval(30 * 86400), log: enrollLog)
      },
      pulseSource: source,
      oidcClient: { issuer, clientID in OIDCClient(issuer: issuer, clientID: clientID, session: StubIdP.session) },
      ownerAuth: owner, defaults: defaults, now: now, wipeSecrets: { [wiper] in try wiper!.wipe() },
      eventLog: EventLog(store: eventStore, now: now),
      eventSource: eventSource, push: push, serverCAFetcher: caFetcher))
  }

  func addCluster(_ model: AppModel, name: String, issuer: String) async throws -> UUID {
    let host = name.lowercased() + ".example.org"
    model.add(from: URL(string: setupLink(name: name, issuer: issuer, ca: try serverCADER(), host: host))!)
    let pending = try XCTUnwrap(model.pendingAdd, model.errorMessage ?? "")
    await model.confirmAdd(pending.id)
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(model.addProgress, .done)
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

    await model.confirmAdd(pending.id)

    XCTAssertNil(model.pendingAdd)
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(login.calls.count, 1)
    XCTAssertEqual(model.clusters.map(\.config.name), ["Produktion"])
    XCTAssertEqual(clusterStore.saved.map(\.config.name), ["Produktion"])
    let id = model.clusters[0].id
    XCTAssertTrue(keys.has(DeviceEnrollment.keyTag(issuer: URL(string: issuerA)!)))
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

  /// Ein v3-Link (Einladung) gehört noch nicht in den Anmeldeweg: abgelehnt wie ein ungültiger
  /// Link, ohne Bestätigung, Speichern oder Anmeldung.
  func testInvitationLinkIsRejectedAsInvalidWithoutLogin() throws {
    let model = makeModel()
    let link = "kubepulse://add?v=3&name=Prod%20Cluster&as=anna&addr=kp.example.com%3A9090&enroll=kp.example.com%3A9443"
      + "&caf=oCgK9FLAL8Ic5OSFoEClVEUfHWnW2AhQ2Rc3sgNAR7U&inv=inv-7k2m9x.ERERERERERERERERERERERERERERERERERERERERERE"
    XCTAssertNotNil(try? SetupLink.parse(link).invite, "Testlink muss ein gültiger v3-Link sein")
    model.add(from: URL(string: link)!)
    XCTAssertNil(model.pendingAdd)
    XCTAssertEqual(model.errorMessage, L10n.string("error.invalidLink"))
    XCTAssertTrue(model.clusters.isEmpty)
    XCTAssertEqual(clusterStore.saves, 0)
    XCTAssertTrue(login.calls.isEmpty)
  }

  func testRemoveDeletesKeyChainAndTokensOnlyWithLastClusterOfIssuer() async throws {
    let model = makeModel()
    let a1 = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let a2 = try await addCluster(model, name: "Staging", issuer: issuerA)
    let b1 = try await addCluster(model, name: "Lab", issuer: issuerB)

    let tagA = DeviceEnrollment.keyTag(issuer: URL(string: issuerA)!)
    let tagB = DeviceEnrollment.keyTag(issuer: URL(string: issuerB)!)

    await model.remove(a1)
    XCTAssertEqual(Set(model.clusters.map(\.id)), [a2, b1])
    XCTAssertEqual(Set(clusterStore.saved.map(\.id)), [a2, b1])
    XCTAssertTrue(keys.has(tagA), "Issuer A hat noch einen Cluster: Schlüssel bleibt")
    XCTAssertFalse(keys.deleted.contains(tagA))
    var items = await secrets.items
    XCTAssertNil(items[DeviceEnrollment.chainAccount(a1)])
    XCTAssertNotNil(items["token." + issuerA], "Issuer A hat noch einen Cluster")
    XCTAssertNotNil(items[DeviceEnrollment.chainAccount(a2)])

    await model.remove(a2)
    items = await secrets.items
    XCTAssertNil(items[DeviceEnrollment.chainAccount(a2)])
    XCTAssertNil(items["token." + issuerA], "letzter Cluster von Issuer A: Tokens weg")
    XCTAssertFalse(keys.has(tagA), "letzter Cluster von Issuer A: Schlüssel weg")
    XCTAssertNotNil(items["token." + issuerB])
    XCTAssertNotNil(items[DeviceEnrollment.chainAccount(b1)])
    XCTAssertTrue(keys.has(tagB))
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

  // MARK: Fix-Runde 1

  func testOtherClientIDForKnownIssuerIsBlockedAndKeepsSession() async throws {
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let tokenBefore = await secrets.items["token." + issuerA]

    model.add(from: URL(string: setupLink(
      name: "Fremd", issuer: issuerA, ca: try serverCADER(), host: "evil.example.net", client: "other-client"))!)
    let pending = try XCTUnwrap(model.pendingAdd)
    XCTAssertEqual(pending.conflict, .clientIDMismatch(issuerHost: "login.example.org"))
    await model.confirmAdd(pending.id)

    XCTAssertEqual(login.calls.count, 1, "keine Anmeldung für den blockierten Link")
    XCTAssertEqual(model.clusters.map(\.id), [a])
    let tokenAfter = await secrets.items["token." + issuerA]
    XCTAssertEqual(tokenAfter, tokenBefore)
    XCTAssertEqual(model.clientID(for: URL(string: issuerA)!), "kube-pulse", "Erneuerung von A nutzt weiter A's Client")
  }

  func testNewLinkWhileConfirmationOpenIsRefused() async throws {
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Erster", issuer: issuerA, ca: try serverCADER(), host: "one.example.org"))!)
    let first = try XCTUnwrap(model.pendingAdd)
    model.add(from: URL(string: setupLink(name: "Zweiter", issuer: issuerB, ca: try serverCADER(), host: "two.example.org"))!)
    XCTAssertEqual(model.pendingAdd?.id, first.id, "bestehende Bestätigung bleibt")
    XCTAssertEqual(model.pendingAdd?.config.name, "Erster")
    XCTAssertNotNil(model.errorMessage)

    await model.confirmAdd(UUID())  // nicht die angezeigte Bestätigung
    XCTAssertTrue(login.calls.isEmpty)
    XCTAssertTrue(model.clusters.isEmpty)
  }

  func testLinkReusingLoginForNewServerWarns() async throws {
    let model = makeModel()
    _ = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.add(from: URL(string: setupLink(
      name: "Neu", issuer: issuerA, ca: try serverCADER(), host: "new.example.net", enrollHost: "enroll.example.com"))!)
    let p = try XCTUnwrap(model.pendingAdd)
    XCTAssertNil(p.conflict)
    XCTAssertEqual(p.agentHost, "new.example.net")
    XCTAssertEqual(p.enrollHost, "enroll.example.com")
    XCTAssertTrue(p.warnings.contains(.sharedLogin(issuerHost: "login.example.org", agentHost: "new.example.net")))
    XCTAssertTrue(p.warnings.contains(.enrollHostDiffers(agentHost: "new.example.net", enrollHost: "enroll.example.com")))
    XCTAssertTrue(L10n.format("add.warnSharedLogin %@ %@", "login.example.org", "new.example.net", language: "de")
      .hasPrefix("Dieser Link nutzt deine bestehende Anmeldung bei login.example.org"))

    model.cancelAdd()
    model.add(from: URL(string: setupLink(name: "Erstes", issuer: issuerB, ca: try serverCADER(), host: "b.example.org"))!)
    XCTAssertEqual(model.pendingAdd?.warnings, [], "neuer Issuer, gleicher Host: keine Warnung")
  }

  func testRenewOnlyTheChosenCluster() async throws {
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now })
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let b = try await addCluster(model, name: "Staging", issuer: issuerA)
    let bEnrolled = try XCTUnwrap(model.record(b)?.enrolledAt)
    clock.advance(21 * 86400)
    model.setState(.loginRequired, for: b)

    await model.renew(a)

    XCTAssertEqual(model.record(a)?.enrolledAt, clock.now)
    XCTAssertEqual(model.record(b)?.enrolledAt, bEnrolled, "B wird nicht ungefragt neu registriert")
  }

  /// Hinzufügen und Erneuern schicken das ID-Token der gerade erfolgten
  /// Anmeldung mit (Frischebeleg für Anmeldedienste ohne `auth_time` im
  /// Access-Token, z. B. Zitadel).
  func testEnrollSendsIDTokenOfTheFreshLogin() async throws {
    login.sid = { "s\($0)" }
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)

    await model.renew(a)

    XCTAssertEqual(enrollLog.idTokens, [idTokenWith(["sid": "s1"]), idTokenWith(["sid": "s2"])])
  }

  func testWatchersStartOnlyOnColdStartOrAfterBackground() async throws {
    let model = makeModel(source: { _, _ in SilentSource() })
    _ = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertEqual(model.watcherStarts, 0)

    model.sceneBecameActive()  // Kaltstart
    XCTAssertEqual(model.watcherStarts, 1)
    model.sceneBecameActive()  // inactive → active (Kontrollzentrum, Face ID)
    XCTAssertEqual(model.watcherStarts, 1)
    model.sceneEnteredBackground()
    model.sceneBecameActive()
    XCTAssertEqual(model.watcherStarts, 2)
  }

  func testFaceIDAutoPromptOnlyOnColdStartOrAfterBackground() async throws {
    let owner = CountingOwner()
    let model = makeModel(owner: owner)
    XCTAssertTrue(model.isLocked)

    await model.sceneBecameActive()?.value  // Kaltstart: einmal fragen
    var calls = await owner.calls
    XCTAssertEqual(calls, 1)
    // Abgelehnt → inactive → active: keine neue automatische Abfrage (keine Schleife).
    await model.sceneBecameActive()?.value
    calls = await owner.calls
    XCTAssertEqual(calls, 1)
    // Knopf fragt erneut.
    await model.unlock()
    calls = await owner.calls
    XCTAssertEqual(calls, 2)
    // Nach dem Hintergrund wieder automatisch.
    model.sceneEnteredBackground()
    await model.sceneBecameActive()?.value
    calls = await owner.calls
    XCTAssertEqual(calls, 3)
  }

  /// Marco 2026-12-08: Face ID erst wieder nach 5 Minuten im Hintergrund.
  /// iPhone kurz sperren/entsperren oder App-Wechsel fragen nicht erneut.
  func testLockOnlyAfterFiveMinutesInBackground() async throws {
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, owner: AlwaysOwner())
    await model.sceneBecameActive()?.value  // Kaltstart: fragt, entsperrt
    XCTAssertFalse(model.isLocked)

    model.sceneEnteredBackground()
    clock.advance(4 * 60 + 59)
    model.sceneBecameActive()
    XCTAssertFalse(model.isLocked, "unter 5 Minuten: keine neue Sperre")

    model.sceneEnteredBackground()
    clock.advance(5 * 60)
    model.sceneBecameActive()
    XCTAssertTrue(model.isLocked, "ab 5 Minuten: wieder gesperrt")
  }

  /// Uhr zurückgestellt während des Hintergrunds → im Zweifel sperren.
  func testLockWhenClockMovedBackInBackground() async throws {
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, owner: AlwaysOwner())
    await model.sceneBecameActive()?.value
    model.sceneEnteredBackground()
    clock.advance(-3600)
    model.sceneBecameActive()
    XCTAssertTrue(model.isLocked)
  }

  // MARK: Task 16

  /// Wartet (höchstens `timeout`), bis der Cluster live ist.
  private func waitLive(_ model: AppModel, _ id: UUID, timeout: Duration = .seconds(2)) async -> Bool {
    let clock = ContinuousClock()
    let end = clock.now + timeout
    while clock.now < end {
      if case .live = model.state(of: id) { return true }
      try? await Task.sleep(for: .milliseconds(5))
    }
    return false
  }

  /// Hintergrund und gleich wieder Vordergrund: Der Stopp aus dem Hintergrund
  /// darf den Start danach nie überholen (sonst bliebe der Watcher aus).
  func testBackgroundStopNeverOvertakesForegroundStart() async throws {
    let model = makeModel(source: { _, _ in OnePulseSource() })
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let firstLive = await waitLive(model, id)
    XCTAssertTrue(firstLive)

    for round in 0..<30 {
      // Stopp mit niedriger, Start mit hoher Priorität: ohne Reihenfolge je
      // Watcher kann der Start zuerst laufen und der Stopp ihn danach beenden.
      await Task(priority: .background) { @MainActor in model.sceneEnteredBackground() }.value
      await Task(priority: .userInitiated) { @MainActor in _ = model.sceneBecameActive() }.value
      try await Task.sleep(for: .milliseconds(30))
      let live = await waitLive(model, id)
      XCTAssertTrue(live, "Runde \(round): Watcher läuft nach Rückkehr in den Vordergrund nicht")
      if !live { return }
    }
  }

  func testClustersOfOneIssuerShareOneKeyUsedForDPoP() async throws {
    let model = makeModel()
    let a1 = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let a2 = try await addCluster(model, name: "Staging", issuer: issuerA)
    let tagA = DeviceEnrollment.keyTag(issuer: URL(string: issuerA)!)
    XCTAssertEqual(keys.created, [tagA], "ein Schlüssel für beide Cluster")
    let key = try XCTUnwrap(try keys.key(tag: tagA))
    let jkt = try DPoPSigner(key: key).jkt
    XCTAssertEqual(login.calls.map(\.jkt), [jkt, jkt], "Anmeldung bindet an den Issuer-Schlüssel")

    let i1 = try await model.enrollment.identity(for: try XCTUnwrap(model.record(a1)).config)
    let i2 = try await model.enrollment.identity(for: try XCTUnwrap(model.record(a2)).config)
    var k1: SecKey?, k2: SecKey?
    SecIdentityCopyPrivateKey(i1.identity, &k1)
    SecIdentityCopyPrivateKey(i2.identity, &k2)
    XCTAssertEqual(try DPoPSigner(key: XCTUnwrap(k1)).jkt, jkt)
    XCTAssertEqual(try DPoPSigner(key: XCTUnwrap(k2)).jkt, jkt)
  }

  func testUnboundIssuerWarnsAndConfirmStoresOptIn() async throws {
    login.bound = false
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Zitadel", issuer: issuerA, ca: try serverCADER()))!)
    let pending = try XCTUnwrap(model.pendingAdd)
    await model.confirmAdd(pending.id)

    let prompt = try XCTUnwrap(model.unboundPrompt, "Warnung vor dem Speichern")
    XCTAssertEqual(prompt.issuerHost, "login.example.org")
    XCTAssertTrue(model.clusters.isEmpty)
    var items = await secrets.items
    XCTAssertNil(items["token." + issuerA])
    XCTAssertEqual(L10n.string("add.unboundMessage", language: "de"),
                   "Dieser Anmeldedienst bindet Tokens nicht an dein Gerät. Ein abgegriffenes Token könnte missbraucht werden.")
    XCTAssertFalse(L10n.string("add.unboundMessage", language: "en").isEmpty)

    await model.confirmUnbound(prompt.id)
    XCTAssertNil(model.unboundPrompt)
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(model.clusters.map(\.config.name), ["Zitadel"])
    let optedIn = try await model.tokens.allowsUnbound(issuer: URL(string: issuerA)!)
    XCTAssertTrue(optedIn)
    items = await secrets.items
    XCTAssertNotNil(items["token." + issuerA])

    // Zweiter Cluster desselben Issuers: einmal je Issuer gefragt, nicht erneut.
    model.add(from: URL(string: setupLink(name: "Zweiter", issuer: issuerA, ca: try serverCADER(), host: "two.example.org"))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertNil(model.unboundPrompt)
    XCTAssertEqual(model.clusters.count, 2)
  }

  func testUnboundCancelRevokesTokenAndAddsNothing() async throws {
    login.bound = false
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Zitadel", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    let prompt = try XCTUnwrap(model.unboundPrompt)

    await model.cancelUnbound(prompt.id)
    XCTAssertNil(model.unboundPrompt)
    XCTAssertNil(model.pendingAdd, "Hinzufügen abgebrochen")
    XCTAssertTrue(model.clusters.isEmpty)
    let items = await secrets.items
    XCTAssertTrue(items.isEmpty, "keine Tokens, keine Zustimmung, keine Kette")
    XCTAssertFalse(keys.has(DeviceEnrollment.keyTag(issuer: URL(string: issuerA)!)), "kein verwaister Schlüssel")
    let revokes = StubIdP.requests.filter { $0.path.hasSuffix("/revoke") }
    XCTAssertEqual(revokes.count, 1)
    XCTAssertTrue(revokes.first?.form.contains("token=refresh-1") == true)
    XCTAssertNotNil(revokes.first?.dpop, "Widerruf mit DPoP-Nachweis")
  }

  func testBoundIssuerNeverAcceptsUnboundToken() async throws {
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    login.bound = false
    model.add(from: URL(string: setupLink(name: "Zweiter", issuer: issuerA, ca: try serverCADER(), host: "two.example.org"))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertNil(model.unboundPrompt, "kein Herabstufen per Rückfrage")
    XCTAssertEqual(model.addProgress, .failed(L10n.string("error.notBound")))
    XCTAssertEqual(model.clusters.map(\.id), [a])
    XCTAssertTrue(keys.has(DeviceEnrollment.keyTag(issuer: URL(string: issuerA)!)), "Schlüssel von A bleibt")
    XCTAssertEqual(StubIdP.requests.filter { $0.path.hasSuffix("/revoke") }.count, 1, "neues Token widerrufen")

    await model.renew(a)
    XCTAssertEqual(model.renewProgress, RenewProgress(id: a, step: .failed(L10n.string("error.notBound"))))
  }

  func testCancelledLoginForNewIssuerLeavesNoKey() async throws {
    login.cancel = true
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertNotNil(model.pendingAdd, "Bestätigung bleibt offen")
    XCTAssertNil(model.errorMessage)
    XCTAssertFalse(keys.has(DeviceEnrollment.keyTag(issuer: URL(string: issuerA)!)))
  }

  // MARK: Neuinstallation

  func testFreshInstallWipesKeychainOnceAndWritesMarker() async throws {
    clusterStore = MemoryClusterStore(missing: true)
    _ = makeModel()
    XCTAssertEqual(wiper.calls, 1, "Keychain überlebt die Deinstallation: alte Einträge verwerfen")
    XCTAssertTrue(clusterStore.exists(), "Marker geschrieben")
    _ = makeModel()
    XCTAssertEqual(wiper.calls, 1, "nur einmal je Installation")
  }

  func testExistingStoreDoesNotWipe() async throws {
    let model = makeModel()
    _ = try await addCluster(model, name: "Produktion", issuer: issuerA)
    _ = makeModel()
    XCTAssertEqual(wiper.calls, 0)
  }

  func testFailedWipeBlocksAddAndRetries() async throws {
    clusterStore = MemoryClusterStore(missing: true)
    wiper.fail = true
    let model = makeModel()
    XCTAssertFalse(clusterStore.exists(), "kein Marker ohne gelungenes Leeren")
    model.errorMessage = nil
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertTrue(login.calls.isEmpty, "keine Anmeldung mit evtl. alten Einträgen")
    XCTAssertEqual(model.addProgress, .failed(L10n.string("error.deviceLocked")))

    wiper.fail = false
    model.errorMessage = nil
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertEqual(wiper.calls, 3, "Start, erster und zweiter Versuch")
    XCTAssertTrue(clusterStore.exists())
    XCTAssertEqual(model.clusters.count, 1)
  }

  // MARK: Abschluss-Review

  /// Unlesbare Cluster-Liste (z. B. Start vor dem ersten Entsperren): nichts
  /// darf sie überschreiben, bis sie wieder gelesen wurde.
  func testUnreadableClusterListBlocksChangesUntilReloaded() async throws {
    let first = makeModel()
    let a = try await addCluster(first, name: "Produktion", issuer: issuerA)
    clusterStore.failLoad = true
    let savesBefore = clusterStore.saves

    let model = makeModel()
    XCTAssertTrue(model.clusters.isEmpty)
    XCTAssertEqual(model.errorMessage, L10n.string("error.loadClusters"))
    model.errorMessage = nil
    model.add(from: URL(string: setupLink(name: "Staging", issuer: issuerB, ca: try serverCADER(), host: "staging.example.org"))!)
    if let pending = model.pendingAdd { await model.confirmAdd(pending.id) }
    XCTAssertEqual(clusterStore.saves, savesBefore, "Liste nicht überschrieben")
    XCTAssertEqual(clusterStore.saved.map(\.id), [a])
    XCTAssertEqual(login.calls.count, 1, "keine Anmeldung, solange die Liste fehlt")
    XCTAssertEqual(model.errorMessage, L10n.string("error.loadClusters"))

    // Nächste Rückkehr in den Vordergrund liest erneut; danach geht Hinzufügen.
    clusterStore.failLoad = false
    model.errorMessage = nil
    model.sceneBecameActive()
    XCTAssertEqual(model.clusters.map(\.id), [a])
    _ = try await addCluster(model, name: "Staging", issuer: issuerB)
    XCTAssertEqual(Set(clusterStore.saved.map(\.config.name)), ["Produktion", "Staging"])
  }

  /// Gescheitertes Hinzufügen bei einem schon eingerichteten Issuer: die
  /// frische Anmeldung (eigene Sitzung beim Anmeldedienst) wird widerrufen, die
  /// gespeicherte Sitzung bleibt.
  func testFailedAddOnKnownIssuerRevokesFreshLogin() async throws {
    login.sid = { "session-\($0)" }
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let sessionBefore = await secrets.items["token." + issuerA]

    enrollFails.on = true
    model.add(from: URL(string: setupLink(name: "Zweiter", issuer: issuerA, ca: try serverCADER(), host: "two.example.org"))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)

    XCTAssertEqual(model.addProgress, .failed(L10n.string("error.network")))
    XCTAssertEqual(model.clusters.map(\.id), [a])
    let sessionAfter = await secrets.items["token." + issuerA]
    XCTAssertEqual(sessionAfter, sessionBefore, "gespeicherte Sitzung bleibt")
    XCTAssertEqual(revokedTokens(), ["refresh-2"])
  }

  /// Gleiche Sitzung (SSO im Browser, Keycloak widerruft je Sitzung): nie
  /// widerrufen, sonst endete auch die gespeicherte Sitzung.
  func testFailedAddInSameIdPSessionRevokesNothing() async throws {
    login.sid = { _ in "session-1" }
    let model = makeModel()
    _ = try await addCluster(model, name: "Produktion", issuer: issuerA)
    enrollFails.on = true
    model.add(from: URL(string: setupLink(name: "Zweiter", issuer: issuerA, ca: try serverCADER(), host: "two.example.org"))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertEqual(model.addProgress, .failed(L10n.string("error.network")))
    XCTAssertEqual(revokedTokens(), [])
  }

  /// Neue Anmeldung ersetzt die Sitzung des Issuers (zweiter Cluster, Erneuern):
  /// das alte Refresh-Token wird widerrufen, das neue nie.
  func testReplacedSessionIsRevokedAfterNewOneIsStored() async throws {
    login.sid = { "session-\($0)" }
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertEqual(revokedTokens(), [])
    _ = try await addCluster(model, name: "Staging", issuer: issuerA)
    XCTAssertEqual(revokedTokens(), ["refresh-1"])
    await model.renew(a)
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(revokedTokens(), ["refresh-1", "refresh-2"])
    let items = await secrets.items
    let stored = try XCTUnwrap(items["token." + issuerA])
    XCTAssertTrue(String(decoding: stored, as: UTF8.self).contains("refresh-3"), "neue Sitzung gespeichert")
  }

  func testReplacedSessionInSameIdPSessionIsNotRevoked() async throws {
    login.sid = { _ in "session-1" }
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    _ = try await addCluster(model, name: "Staging", issuer: issuerA)
    await model.renew(a)
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(revokedTokens(), [], "gleiche Sitzung: Widerruf beendete auch die neue")
  }

  /// Link kommt, während die Einstellungen offen sind: Einstellungen schließen,
  /// damit die Bestätigung erscheint.
  func testAcceptedLinkClosesSettings() async throws {
    let model = makeModel()
    model.showSettings = true
    model.add(from: URL(string: "kubepulse://add?v=1&name=x")!)
    XCTAssertTrue(model.showSettings, "ungültiger Link: Fehler in den Einstellungen")
    model.errorMessage = nil
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    XCTAssertNotNil(model.pendingAdd)
    XCTAssertFalse(model.showSettings)
  }

  // MARK: Verlauf

  /// Wartet (höchstens `timeout`), bis `condition` gilt.
  private func waitUntil(timeout: Duration = .seconds(5), _ condition: () -> Bool) async -> Bool {
    let clock = ContinuousClock()
    let end = clock.now + timeout
    while clock.now < end {
      if condition() { return true }
      try? await Task.sleep(for: .milliseconds(10))
    }
    return condition()
  }

  private func kinds(_ model: AppModel, _ id: UUID) -> [LogEntry.Kind] {
    model.events.filter { $0.clusterID == id }.map(\.kind)
  }

  private func connectionKinds(_ model: AppModel, _ id: UUID) -> [LogEntry.Kind] {
    let app: Set<LogEntry.Kind> = [.connectionLost, .connectionRestored, .loginRequired, .notAuthorized]
    return kinds(model, id).filter { app.contains($0) }
  }

  func testAddAndRenewAreRecorded() async throws {
    let model = makeModel()
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.flushEventLog()
    XCTAssertEqual(Set(kinds(model, id)), [.clusterAdded, .deviceEnrolled])
    XCTAssertEqual(Set(eventStore.saved.map(\.kind)), [.clusterAdded, .deviceEnrolled], "gespeichert")

    await model.renew(id)
    await model.flushEventLog()
    XCTAssertEqual(kinds(model, id).first, .deviceRenewed)
  }

  /// Entfernen löscht alle Einträge des Clusters; übrig bleibt nur der Hinweis
  /// „Cluster entfernt“ (ohne Namen). Andere Cluster bleiben unberührt.
  func testRemoveDeletesEntriesOfThatClusterOnly() async throws {
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let b = try await addCluster(model, name: "Staging", issuer: issuerA)
    await model.remove(a)
    await model.flushEventLog()
    XCTAssertEqual(eventStore.saved.filter { $0.clusterID == a }.map(\.kind), [.clusterRemoved])
    XCTAssertEqual(Set(kinds(model, b)), [.clusterAdded, .deviceEnrolled])
  }

  /// Scheitert das Speichern der Liste, steht der Cluster beim nächsten Start
  /// wieder da: sein Verlauf bleibt erhalten (auch beim Aktivwerden).
  func testRemoveKeepsHistoryWhenListSaveFails() async throws {
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    _ = try await addCluster(model, name: "Staging", issuer: issuerA)
    await model.flushEventLog()
    clusterStore.failSave = true
    await model.remove(a)
    XCTAssertEqual(model.errorMessage, L10n.string("error.saveClusters"))
    await model.sceneBecameActive()?.value
    await model.flushEventLog()
    XCTAssertEqual(Set(eventStore.saved.filter { $0.clusterID == a }.map(\.kind)), [.clusterAdded, .deviceEnrolled])
  }

  /// Verlauf beim Entfernen nicht lesbar (vor dem ersten Entsperren): nichts
  /// überschreiben, Löschen beim nächsten Aktivwerden nachholen.
  func testRemoveRetriesDeletionWhenLogUnreadable() async throws {
    let first = makeModel()
    let a = try await addCluster(first, name: "Produktion", issuer: issuerA)
    let b = try await addCluster(first, name: "Staging", issuer: issuerA)
    await first.flushEventLog()

    eventStore.failLoad = true
    let model = makeModel()
    await model.remove(a)
    await model.flushEventLog()
    XCTAssertNil(model.record(a))
    XCTAssertEqual(Set(eventStore.saved.filter { $0.clusterID == a }.map(\.kind)), [.clusterAdded, .deviceEnrolled],
                   "ungelesener Verlauf nicht überschrieben")

    eventStore.failLoad = false
    await model.sceneBecameActive()?.value
    await model.flushEventLog()
    XCTAssertEqual(eventStore.saved.filter { $0.clusterID == a }.map(\.kind), [.clusterRemoved], "Löschen nachgeholt")
    XCTAssertEqual(Set(eventStore.saved.filter { $0.clusterID == b }.map(\.kind)), [.clusterAdded, .deviceEnrolled])
  }

  func testFreshInstallWipesEventLog() async throws {
    eventStore = MemoryEventLogStore([
      LogEntry(id: "old", clusterID: UUID(), time: Date(), kind: .connectionLost)
    ])
    clusterStore = MemoryClusterStore(missing: true)
    let model = makeModel()
    await model.flushEventLog()
    XCTAssertTrue(eventStore.saved.isEmpty)
    XCTAssertTrue(model.events.isEmpty)
  }

  /// Verbindung verloren und wiederhergestellt: je Wechsel ein Eintrag. Erster
  /// Aufbau, Hintergrund und Rückkehr erzeugen keine Einträge.
  func testConnectionLostAndRestoredRecordedOnTransitionsOnly() async throws {
    let agent = ScriptedAgent([:])
    let model = makeModel(source: { c, _ in agent.source(for: c.name) })
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let live = await waitLive(model, id)
    XCTAssertTrue(live)
    await model.flushEventLog()
    XCTAssertEqual(connectionKinds(model, id), [], "erster Aufbau ist kein Wechsel")

    agent.drop("Produktion")
    var ok = await waitUntil { if case .noConnection = model.state(of: id) { return true }; return false }
    XCTAssertTrue(ok)
    ok = await waitLive(model, id, timeout: .seconds(5))
    XCTAssertTrue(ok, "Neuaufbau nach Backoff")
    await model.flushEventLog()
    XCTAssertEqual(connectionKinds(model, id), [.connectionRestored, .connectionLost])

    model.sceneEnteredBackground()
    try await Task.sleep(for: .milliseconds(100))
    model.sceneBecameActive()
    ok = await waitLive(model, id)
    XCTAssertTrue(ok)
    agent.push("Produktion")
    try await Task.sleep(for: .milliseconds(100))
    await model.flushEventLog()
    XCTAssertEqual(connectionKinds(model, id), [.connectionRestored, .connectionLost], "Hintergrund ist kein Verbindungsverlust")
  }

  func testUpdateRequiredShowsReasonAndBanner() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let b = try await addCluster(model, name: "Staging", issuer: issuerA)
    model.setState(.live(pulse(status: .green), receivedAt: now), for: b)
    model.setState(.updateRequired(minAppLevel: 2), for: a)
    XCTAssertEqual(ClusterSummary(state: .updateRequired(minAppLevel: 2), now: now).reason(language: "de"), "App-Update nötig")
    XCTAssertTrue(model.needsAppUpdate, "Sammelhinweis in der Übersicht")
    XCTAssertEqual(model.overall, .grey)

    model.setState(.live(pulse(status: .green), receivedAt: now), for: a)
    model.setState(.agentTooOld, for: b)
    XCTAssertEqual(ClusterSummary(state: .agentTooOld, now: now).reason(language: "de"), "Agent zu alt")
    XCTAssertFalse(model.needsAppUpdate, "Agent zu alt ist kein App-Update")
  }

  func testUpdateRequiredStopsUntilForegroundAndWritesNoLogEntry() async throws {
    let agent = ScriptedAgent(["Produktion": [.fail(RPCError(code: .failedPrecondition, message: "app_too_old"))]])
    let model = makeModel(source: { c, _ in agent.source(for: c.name) })
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let ok = await waitUntil { if case .updateRequired = model.state(of: id) { return true }; return false }
    XCTAssertTrue(ok)
    try await Task.sleep(for: .milliseconds(300))
    XCTAssertEqual(agent.connects("Produktion"), 1, "kein Wiederholen in Schleife")
    await model.flushEventLog()
    XCTAssertEqual(connectionKinds(model, id), [], "kein Verlaufseintrag")

    model.sceneEnteredBackground()
    try await Task.sleep(for: .milliseconds(100))
    model.sceneBecameActive()
    let live = await waitLive(model, id)
    XCTAssertTrue(live, "nach dem Vordergrund ein neuer Versuch")
    XCTAssertEqual(agent.connects("Produktion"), 2)
  }

  func testEnrollmentTooOldShowsAppTooOldMessage() {
    let text = UserMessage.text(for: AgentConnectionError.appTooOld(minAppLevel: 2))
    XCTAssertEqual(text, L10n.string("error.appTooOld"))
    XCTAssertTrue(text.contains("App Store"), text)
  }

  func testStoreLinkPointsToTestFlightOrAppStore() {
    XCTAssertEqual(StoreLink.url(isTestFlight: true).absoluteString, "itms-beta://beta.itunes.apple.com/v1/app/6844105474")
    XCTAssertEqual(StoreLink.url(isTestFlight: false).absoluteString, "https://apps.apple.com/app/id6844105474")
  }

  func testLoginRequiredAndNotAuthorizedRecordedOnce() async throws {
    let agent = ScriptedAgent([
      "Produktion": [.fail(OIDCError.loginRequired), .fail(OIDCError.loginRequired)],
      "Staging": [.fail(RPCError(code: .permissionDenied, message: "rbac")), .fail(RPCError(code: .permissionDenied, message: "rbac"))],
    ])
    let model = makeModel(source: { c, _ in agent.source(for: c.name) })
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    let b = try await addCluster(model, name: "Staging", issuer: issuerB)
    model.sceneBecameActive()
    var ok = await waitUntil {
      if case .loginRequired = model.state(of: a), case .notAuthorized = model.state(of: b) { return true }
      return false
    }
    XCTAssertTrue(ok)
    await model.flushEventLog()
    XCTAssertEqual(connectionKinds(model, a), [.loginRequired])
    XCTAssertEqual(connectionKinds(model, b), [.notAuthorized])

    // Erneuter Start mit demselben Ergebnis: kein neuer Eintrag.
    model.sceneEnteredBackground()
    model.sceneBecameActive()
    try await Task.sleep(for: .milliseconds(200))
    ok = await waitUntil {
      if case .loginRequired = model.state(of: a), case .notAuthorized = model.state(of: b) { return true }
      return false
    }
    XCTAssertTrue(ok)
    await model.flushEventLog()
    XCTAssertEqual(connectionKinds(model, a), [.loginRequired])
    XCTAssertEqual(connectionKinds(model, b), [.notAuthorized])
  }

  /// Agent-Verlauf: beim Verbinden holen, danach höchstens einmal je Minute.
  func testAgentHistoryFetchedOnConnectThenAtMostOncePerMinute() async throws {
    let clock = Clock(Date())
    let agent = ScriptedAgent([:])
    let history = FakeHistory()
    let model = makeModel(now: { clock.now }, source: { c, _ in agent.source(for: c.name) }, history: history)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertEqual(history.calls, 0, "kein Abruf vor dem Vordergrund")
    model.sceneBecameActive()
    var ok = await waitUntil { history.calls == 1 }
    XCTAssertTrue(ok, "Abruf beim Verbinden")
    await model.flushEventLog()
    ok = await waitUntil { self.kinds(model, id).contains(.colorChange) }
    XCTAssertTrue(ok, "Agent-Wechsel übernommen")
    XCTAssertTrue(kinds(model, id).contains(.agentHistoryStart))

    clock.advance(30)
    agent.push("Produktion")
    try await Task.sleep(for: .milliseconds(150))
    XCTAssertEqual(history.calls, 1, "nicht öfter als einmal je Minute")

    clock.advance(31)
    agent.push("Produktion")
    ok = await waitUntil { history.calls == 2 }
    XCTAssertTrue(ok, "nach einer Minute erneut")

    model.sceneEnteredBackground()
    clock.advance(120)
    try await Task.sleep(for: .milliseconds(150))
    XCTAssertEqual(history.calls, 2, "im Hintergrund kein Abruf")
  }

  func testEventTextsInGermanAndEnglish() {
    XCTAssertEqual(EventText.reason("worker-4", language: "de"), "worker-4 nicht bereit")
    XCTAssertEqual(EventText.reason("worker-4", language: "en"), "worker-4 not ready")
    XCTAssertEqual(EventText.reason("payments/api-7f9c (14×)", language: "de"), "payments/api-7f9c (14×)")
    XCTAssertEqual(EventText.reason("+3", language: "de"), "+3 weitere")
    XCTAssertEqual(EventText.reason("+3", language: "en"), "+3 more")
    let change = LogEntry(id: "a1", clusterID: UUID(), time: Date(), kind: .colorChange, from: .green, to: .yellow)
    XCTAssertEqual(EventText.title(change, language: "de"), "Grün → Gelb")
    XCTAssertEqual(EventText.title(change, language: "en"), "Green → Yellow")
    let lost = LogEntry(id: "u1", clusterID: UUID(), time: Date(), kind: .connectionLost)
    XCTAssertEqual(EventText.title(lost, language: "de"), "Verbindung verloren")
    XCTAssertEqual(EventText.title(lost, language: "en"), "Connection lost")
  }

  /// Lücke im Agent-Verlauf: eigener Text (de/en), graues Symbol, VoiceOver liest den Text.
  func testHistoryGapTextsAndSymbol() {
    let gap = LogEntry(id: "g1", clusterID: UUID(), time: Date(), kind: .historyGap)
    XCTAssertEqual(EventText.title(gap, language: "de"), "Lücke im Agent-Verlauf (Agent neu gestartet)")
    XCTAssertEqual(EventText.title(gap, language: "en"), "Gap in agent history (agent restarted)")
    XCTAssertEqual(EventText.spokenTitle(gap, language: "en"), "Gap in agent history (agent restarted)")
    XCTAssertEqual(EventText.symbol(.historyGap), "clock.badge.exclamationmark")
  }

  /// Gekürzter Agent-Verlauf: eigener Text (de/en), Symbol wie bei der Lücke.
  func testTruncatedTitleDeEn() {
    let cut = LogEntry(id: "t1", clusterID: UUID(), time: Date(), kind: .historyTruncated)
    XCTAssertEqual(EventText.title(cut, language: "de"), "Ältere Einträge nicht mehr verfügbar")
    XCTAssertEqual(EventText.title(cut, language: "en"), "Older entries no longer available")
    XCTAssertEqual(EventText.spokenTitle(cut, language: "en"), "Older entries no longer available")
    XCTAssertEqual(EventText.symbol(.historyTruncated), "clock.badge.exclamationmark")
  }

  /// Zweiter Abruf nur ab dem jüngsten gespeicherten Wechsel (minus 120 s Überlappung).
  func testSecondAgentHistoryFetchAsksOnlyForNewerEvents() async throws {
    let clock = Clock(Date())
    let agent = ScriptedAgent([:])
    let history = FakeHistory()
    let model = makeModel(now: { clock.now }, source: { c, _ in agent.source(for: c.name) }, history: history)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    var ok = await waitUntil { history.calls == 1 }
    XCTAssertTrue(ok, "Abruf beim Verbinden")
    await model.flushEventLog()
    ok = await waitUntil { self.kinds(model, id).contains(.colorChange) }
    XCTAssertTrue(ok, "Agent-Wechsel übernommen")
    let newest = try XCTUnwrap(model.events(for: id).first { $0.kind == .colorChange }?.time)

    clock.advance(61)
    agent.push("Produktion")
    ok = await waitUntil { history.calls == 2 }
    XCTAssertTrue(ok, "nach einer Minute erneut")
    XCTAssertEqual(history.sinces.first ?? Date(), nil, "erster Abruf: ganzer Verlauf")
    XCTAssertEqual(history.sinces.last ?? nil, newest.addingTimeInterval(-120))
  }

  /// Je Vordergrund-Sitzung genau ein ganzer Abruf (`since` = nil), danach
  /// inkrementell; nach Hintergrund und Zurück wieder ein ganzer Abruf.
  func testFirstFetchPerForegroundSessionIsFull() async throws {
    let clock = Clock(Date())
    let agent = ScriptedAgent([:])
    let history = FakeHistory()
    let model = makeModel(now: { clock.now }, source: { c, _ in agent.source(for: c.name) }, history: history)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    var ok = await waitUntil { history.calls == 1 }
    XCTAssertTrue(ok, "Abruf beim Verbinden")
    await model.flushEventLog()
    ok = await waitUntil { self.kinds(model, id).contains(.colorChange) }
    XCTAssertTrue(ok, "Agent-Wechsel übernommen")

    clock.advance(61)
    agent.push("Produktion")
    ok = await waitUntil { history.calls == 2 }
    XCTAssertTrue(ok, "zweiter Abruf")
    XCTAssertNil(history.sinces[0] ?? nil, "erster Abruf der Sitzung: ganz")
    XCTAssertNotNil(history.sinces[1], "zweiter Abruf: inkrementell")

    await model.flushEventLog()
    model.sceneEnteredBackground()
    clock.advance(61)
    model.sceneBecameActive()
    agent.push("Produktion")
    ok = await waitUntil { history.calls == 3 }
    XCTAssertTrue(ok, "Abruf in der neuen Sitzung")
    XCTAssertNil(history.sinces[2] ?? nil, "neue Vordergrund-Sitzung: wieder ganz")
  }

  /// Erklärtexte nur für Lücke und Kürzung, sonst nil.
  func testHelpTextForGapAndTruncated() {
    let gap = LogEntry(id: "g1", clusterID: UUID(), time: Date(), kind: .historyGap)
    let cut = LogEntry(id: "t1", clusterID: UUID(), time: Date(), kind: .historyTruncated)
    let change = LogEntry(id: "a1", clusterID: UUID(), time: Date(), kind: .colorChange, from: .green, to: .yellow)
    XCTAssertEqual(
      EventText.help(gap, language: "de"),
      "Für diese Zeit konnte kein kube-pulse-Agent im Cluster eine durchgehende Aufzeichnung nachweisen – meist, weil alle Replikas neu gestartet wurden. Farbwechsel davor, die die App noch nicht abgeholt hatte, sind nicht erfasst. Der Verlauf kann hier unvollständig sein.")
    XCTAssertEqual(
      EventText.help(gap, language: "en"),
      "For this time no kube-pulse agent in the cluster could show a continuous recording – usually because all replicas restarted. Color changes before it that the app had not fetched yet were not recorded. The history may be incomplete here.")
    XCTAssertEqual(
      EventText.help(cut, language: "de"),
      "Der Agent behält höchstens 200 Einträge und 7 Tage. Ältere Einträge sind herausgefallen, bevor die App sie abholen konnte. Der Verlauf davor kann unvollständig sein.")
    XCTAssertEqual(
      EventText.help(cut, language: "en"),
      "The agent keeps at most 200 entries and 7 days. Older entries dropped out before the app could fetch them. The history before this may be incomplete.")
    XCTAssertNil(EventText.help(change, language: "de"))
  }

  // MARK: Fortschritt nach der Anmeldung

  /// Nach „Weiter zur Anmeldung“ sofort sichtbarer Fortschritt: Anmelden …,
  /// Angemeldet, Gerät wird registriert …, Fertig – in dieser Reihenfolge.
  func testAddShowsProgressStepsInOrder() async throws {
    login.delay = .milliseconds(300)
    let model = makeModel()
    var steps: [AddProgress?] = []
    let sub = model.$addProgress.sink { steps.append($0) }
    defer { sub.cancel() }
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    let pending = try XCTUnwrap(model.pendingAdd)
    let run = Task { await model.confirmAdd(pending.id) }
    let presented = await waitUntil { self.login.calls.count == 1 }
    XCTAssertTrue(presented)
    XCTAssertEqual(model.addProgress, .signingIn, "schon während der Browser-Anmeldung sichtbar")
    await run.value
    XCTAssertEqual(steps, [nil, .signingIn, .signedIn, .registering, .done])
    XCTAssertNil(model.errorMessage)
  }

  /// Scheitert die Registrierung: Fortschritt endet in `.failed` mit der
  /// allgemeinen Meldung (kein zusätzlicher Fehler-Alert); „Erneut versuchen“
  /// läuft mit derselben Bestätigung durch.
  func testAddFailureEndsInFailedWithGenericMessageAndRetryWorks() async throws {
    enrollFails.on = true
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertEqual(model.addProgress, .failed(L10n.string("error.network")))
    XCTAssertNil(model.errorMessage, "Meldung steht in der Karte, kein zweiter Alert")
    XCTAssertNotNil(model.pendingAdd, "Bestätigung bleibt für den neuen Versuch")
    XCTAssertTrue(model.clusters.isEmpty)

    enrollFails.on = false
    await model.retryAdd()
    XCTAssertEqual(model.addProgress, .done)
    XCTAssertEqual(model.clusters.count, 1)
  }

  // MARK: Einrichtungs-Link v2 (CA-Fingerabdruck)

  /// v2: Bestätigung zeigt den Fingerabdruck aus dem Link; „Weiter“ holt zuerst die CA
  /// über die Enroll-Adresse, gespeichert wird genau diese CA.
  func testV2LinkFetchesCABeforeLoginAndStoresIt() async throws {
    let ca = try serverCADER()
    caFetcher = FakeCAFetcher([.success(ca)])
    let model = makeModel()
    model.add(from: URL(string: setupLinkV2(name: "Produktion", issuer: issuerA, ca: ca))!)
    let pending = try XCTUnwrap(model.pendingAdd, model.errorMessage ?? "")
    let hex = SHA256.hash(data: ca).map { String(format: "%02X", $0) }.joined()
    XCTAssertEqual(pending.fingerprint.filter { $0.isHexDigit }, hex)

    await model.confirmAdd(pending.id)

    XCTAssertEqual(model.addProgress, .done)
    XCTAssertEqual(caFetcher.calls.map(\.addr), ["pulse.example.org:9443"])
    XCTAssertEqual(caFetcher.calls.first?.sha, Data(SHA256.hash(data: ca)))
    XCTAssertEqual(model.clusters.first?.config.serverCADER, ca)
  }

  /// CA passt nicht zum Link: Bestätigung verworfen, keine Anmeldung, nichts gespeichert,
  /// kein „Erneut versuchen“ (möglicher Angriff).
  func testV2MismatchDiscardsPendingWithoutLoginOrSaving() async throws {
    caFetcher = FakeCAFetcher([.failure(.mismatch)])
    let model = makeModel()
    model.add(from: URL(string: setupLinkV2(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)

    XCTAssertNil(model.pendingAdd)
    XCTAssertNil(model.addProgress)
    XCTAssertEqual(model.errorMessage, L10n.string("error.caMismatch"))
    XCTAssertTrue(login.calls.isEmpty)
    XCTAssertTrue(model.clusters.isEmpty)
  }

  /// Agent schickt keine CA: eigene Erklärung, Bestätigung verworfen.
  func testV2NotSentExplainsAndDiscardsPending() async throws {
    caFetcher = FakeCAFetcher([.failure(.notSent)])
    let model = makeModel()
    model.add(from: URL(string: setupLinkV2(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)

    XCTAssertNil(model.pendingAdd)
    XCTAssertEqual(model.errorMessage, L10n.string("error.caNotSent"))
    XCTAssertTrue(login.calls.isEmpty)
  }

  /// Netzfehler beim Abruf: Karte mit „Erneut versuchen“; der neue Versuch holt erneut.
  func testV2RetryAfterUnreachableFetchesAgain() async throws {
    let ca = try serverCADER()
    caFetcher = FakeCAFetcher([.failure(.unreachable), .success(ca)])
    let model = makeModel()
    model.add(from: URL(string: setupLinkV2(name: "Produktion", issuer: issuerA, ca: ca))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertEqual(model.addProgress, .failed(L10n.string("error.network")))
    XCTAssertNotNil(model.pendingAdd)
    XCTAssertTrue(login.calls.isEmpty)

    await model.retryAdd()

    XCTAssertEqual(model.addProgress, .done)
    XCTAssertEqual(caFetcher.calls.count, 2)
    XCTAssertEqual(model.clusters.first?.config.serverCADER, ca)
  }

  /// v1-Links bringen die CA mit: kein Abruf.
  func testV1LinkNeverFetches() async throws {
    let model = makeModel()
    _ = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertTrue(caFetcher.calls.isEmpty)
  }

  /// Abbruch im Browser: kein Fortschritt, keine Fehlermeldung.
  func testCancelledLoginClearsProgress() async throws {
    login.cancel = true
    let model = makeModel()
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    XCTAssertNil(model.addProgress)
  }

  /// Erneuern zeigt dieselben Schritte (für den gewählten Cluster).
  func testRenewShowsSameProgressSteps() async throws {
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    var steps: [RenewProgress?] = []
    let sub = model.$renewProgress.sink { steps.append($0) }
    defer { sub.cancel() }
    await model.renew(a)
    XCTAssertEqual(steps.map { $0?.step }, [nil, .signingIn, .signedIn, .registering, .done])
    XCTAssertTrue(steps.dropFirst().allSatisfy { $0?.id == a })
  }

  // MARK: Crashende Pods

  /// Neutraler Text statt fest „CrashLoopBackOff“ (der Agent zählt auch mit
  /// Fehler beendete Container).
  func testCrashingPodLineIsNeutral() {
    var pod = Kubepulse_V1_CrashingPod()
    pod.namespace = "payments"
    pod.name = "api-7f9c4d8b6-x2kqp"
    pod.restarts = 14
    let now = Date()
    pod.since = .init(date: now.addingTimeInterval(-22 * 60))
    // Die Zahl der Neustarts steht schon im Abzeichen daneben, nicht doppelt.
    XCTAssertEqual(ClusterSummary.podLine(pod, now: now, language: "de"), "payments · crasht · seit 22 min")
    XCTAssertEqual(ClusterSummary.podLine(pod, now: now, language: "en"), "payments · crashing · for 22 min")
    var noSince = pod
    noSince.clearSince()
    XCTAssertEqual(ClusterSummary.podLine(noSince, now: now, language: "en"), "payments · crashing")
  }

  // MARK: Ziehen zum Aktualisieren

  /// Grauer Cluster (Agent nicht erreichbar, Watcher wartet im Backoff):
  /// Aktualisieren verbindet sofort neu, ohne den Backoff abzuwarten.
  func testRefreshReconnectsGreyClusterImmediately() async throws {
    let agent = ScriptedAgent(["Produktion": [.fail(URLError(.cannotConnectToHost)), .fail(URLError(.cannotConnectToHost))]])
    let model = makeModel(source: { c, _ in agent.source(for: c.name) })
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let failedTwice = await waitUntil { agent.connects("Produktion") == 2 }
    XCTAssertTrue(failedTwice)
    if case .live = model.state(of: id) { XCTFail("muss grau sein") }
    // Nächster Versuch käme erst nach etwa 2 s Backoff.
    let start = ContinuousClock.now
    await model.refresh([id])
    XCTAssertLessThan(ContinuousClock.now - start, .milliseconds(1500))
    XCTAssertEqual(agent.connects("Produktion"), 3)
    guard case .live = model.state(of: id) else { return XCTFail("nach dem Aktualisieren live") }
  }

  /// Aktualisieren holt den ganzen Agent-Verlauf (`since` = nil), auch
  /// innerhalb der Minute nach dem letzten automatischen Abruf.
  func testRefreshFetchesFullHistoryBypassingThrottle() async throws {
    let agent = ScriptedAgent([:])
    let history = FakeHistory()
    let model = makeModel(source: { c, _ in agent.source(for: c.name) }, history: history)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let fetched = await waitUntil { history.calls == 1 }
    XCTAssertTrue(fetched)
    await model.flushEventLog()
    await model.refresh(nil)
    XCTAssertEqual(history.calls, 2, "Nutzer-Aktualisierung umgeht die Minutengrenze")
    XCTAssertEqual(history.sinces.last ?? Date(), nil, "ganzer Verlauf")
    _ = id
  }

  /// Ein laufender Live-Stream wird beim Aktualisieren nicht abgebaut.
  func testRefreshKeepsLiveStream() async throws {
    let agent = ScriptedAgent([:])
    let model = makeModel(source: { c, _ in agent.source(for: c.name) }, history: FakeHistory())
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let live = await waitUntil { if case .live = model.state(of: id) { true } else { false } }
    XCTAssertTrue(live)
    let starts = model.watcherStarts
    await model.refresh([id])
    XCTAssertEqual(model.watcherStarts, starts, "Watcher nicht neu gestartet")
    XCTAssertEqual(agent.connects("Produktion"), 1, "keine neue Verbindung")
  }

  /// Zwei Aktualisierungen gleichzeitig (Übersicht und Detail, doppeltes
  /// Ziehen): ein Abruf, nie zwei parallel – auch nicht neben einem laufenden.
  func testConcurrentRefreshesCoalesce() async throws {
    let agent = ScriptedAgent([:])
    let history = FakeHistory()
    let model = makeModel(source: { c, _ in agent.source(for: c.name) }, history: history)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let fetched = await waitUntil { history.calls == 1 }
    XCTAssertTrue(fetched)
    await model.flushEventLog()
    history.delay = .milliseconds(300)
    async let first: Void = model.refresh(nil)
    async let second: Void = model.refresh([id])
    _ = await (first, second)
    XCTAssertEqual(history.calls, 2, "ein gemeinsamer Abruf")
    XCTAssertEqual(history.maxConcurrent, 1, "nie zwei Abrufe gleichzeitig")
  }

  // MARK: Review: Fortschritt endet sauber, Aktualisieren respektiert Änderungen

  /// Langsamer Widerruf der ersetzten Sitzung: „Fertig“ erscheint erst, wenn
  /// nichts mehr läuft – das Schließen der Karte (wie die Ansicht nach 1,2 s)
  /// greift dann sicher, die Karte bleibt nie hängen.
  func testDoneCardClearsEvenWithSlowRevokeOfReplacedSession() async throws {
    login.sid = { "session-\($0)" }
    let model = makeModel()
    let a = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.clearAddProgress()
    StubIdP.revokeDelay = 0.3
    var closers: [Task<Void, Never>] = []
    let sub = model.$addProgress.sink { p in
      if p == .done { closers.append(Task { @MainActor in model.clearAddProgress() }) }
    }
    defer { sub.cancel() }
    model.add(from: URL(string: setupLink(name: "Staging", issuer: issuerA, ca: try serverCADER(), host: "staging.example.org"))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    for c in closers { await c.value }
    XCTAssertEqual(revokedTokens(), ["refresh-1"], "ersetzte Sitzung widerrufen")
    XCTAssertNil(model.addProgress, "Karte „Fertig“ schließt sich")

    var renewClosers: [Task<Void, Never>] = []
    let sub2 = model.$renewProgress.sink { p in
      if p?.step == .done { renewClosers.append(Task { @MainActor in model.clearRenewProgress() }) }
    }
    defer { sub2.cancel() }
    await model.renew(a)
    for c in renewClosers { await c.value }
    XCTAssertEqual(revokedTokens(), ["refresh-1", "refresh-2"])
    XCTAssertNil(model.renewProgress, "Karte „Fertig“ beim Erneuern schließt sich")
  }

  /// Fehler mit Aufräumen (Widerruf beim Anmeldedienst): „Abbrechen“ in der
  /// Fehlerkarte wirkt sofort, nicht erst nach dem Aufräumen.
  func testFailedCardButtonsWorkAsSoonAsShown() async throws {
    enrollFails.on = true
    StubIdP.revokeDelay = 0.3
    let model = makeModel()
    var cancels: [Task<Void, Never>] = []
    let sub = model.$addProgress.sink { p in
      if case .failed = p { cancels.append(Task { @MainActor in model.cancelAdd() }) }
    }
    defer { sub.cancel() }
    model.add(from: URL(string: setupLink(name: "Produktion", issuer: issuerA, ca: try serverCADER()))!)
    await model.confirmAdd(try XCTUnwrap(model.pendingAdd).id)
    for c in cancels { await c.value }
    XCTAssertEqual(cancels.count, 1)
    XCTAssertNil(model.pendingAdd, "Abbrechen hat gewirkt")
    XCTAssertNil(model.addProgress)
  }

  /// Während ein Cluster erneuert wird, startet Aktualisieren seinen Watcher
  /// nicht neu (das Erneuern stoppt und startet ihn selbst).
  func testRefreshSkipsClusterBeingRenewed() async throws {
    let agent = ScriptedAgent(["Produktion": [.fail(URLError(.cannotConnectToHost)), .fail(URLError(.cannotConnectToHost))]])
    let model = makeModel(source: { c, _ in agent.source(for: c.name) })
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    model.sceneBecameActive()
    let failed = await waitUntil { agent.connects("Produktion") >= 1 }
    XCTAssertTrue(failed)
    login.delay = .milliseconds(300)
    let renewing = Task { await model.renew(id) }
    let started = await waitUntil { self.login.calls.count == 2 }
    XCTAssertTrue(started)
    let starts = model.watcherStarts
    await model.refresh([id])
    XCTAssertEqual(model.watcherStarts, starts, "kein Neustart mitten im Erneuern")
    await renewing.value
  }

  /// Widerrufene Refresh-Tokens in Reihenfolge.
  private func revokedTokens() -> [String] {
    StubIdP.requests.filter { $0.path.hasSuffix("/revoke") }.compactMap { r in
      r.form.split(separator: "&").first { $0.hasPrefix("token=") }.map { String($0.dropFirst(6)) }
    }
  }
}
