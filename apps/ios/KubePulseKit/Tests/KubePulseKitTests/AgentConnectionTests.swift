import Foundation
import GRPCCore
import Network
import NIOCore
import NIOPosix
import NIOSSL
import NIOTLS
import SwiftProtobuf
import Testing
import X509
@testable import KubePulseKit

/// Verbindung zum Agenten: vertraut nur der Server-CA des Clusters, prüft den
/// Hostnamen aus `addr`, verlangt TLS 1.3, sendet das Token als Bearer-Header.
/// Testserver laufen nur auf 127.0.0.1 mit freiem Port, Zertifikate entstehen im Test.
@Suite(.serialized, .timeLimit(.minutes(1)))
struct AgentConnectionTests {
  let serverCA: TestCA
  let enrollCA: TestCA

  init() throws {
    serverCA = try TestCA(name: "test server CA")
    enrollCA = try TestCA(name: "test enrollment CA")
  }

  /// Erste Nachricht oder der Fehler, mit dem der Stream endet.
  private func firstPulse(_ conn: AgentConnection, token: String = "tok-1") async -> Result<Kubepulse_V1_Pulse, any Error> {
    do {
      for try await p in conn.watch(accessToken: { token }) { return .success(p) }
      return .failure(AgentConnectionError.streamEnded)
    } catch {
      return .failure(error)
    }
  }

  @Test func trustedServerDeliversPulseAndReceivesBearerToken() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let got = try await firstPulse(conn, token: "tok-1").get()
    #expect(got.status == .green)
    #expect(agent.authorizations.with { $0 } == ["Bearer tok-1"])
  }

  @Test func hostnameFromAddrIsUsedForVerification() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(dns: ["localhost"]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.yellow)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "localhost:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    #expect(try await firstPulse(conn).get().status == .yellow)
  }

  @Test func serverFromForeignCAIsRejected() async throws {
    let foreign = try TestCA(name: "foreign CA")
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try foreign.issueServer(ips: [loopbackV4]), serverCA: foreign, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let result = await firstPulse(conn)
    #expect(throws: (any Error).self) { try result.get() }
    #expect(tlsStatus(of: result) == errSSLBadCert, "Zertifikatsfehler im TLS-Handshake erwartet")
    #expect(agent.authorizations.with { $0 }.isEmpty, "Token darf an einen fremden Server nicht gehen")
  }

  @Test func wrongHostnameIsRejected() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(dns: ["other.example"]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let result = await firstPulse(conn)
    #expect(throws: (any Error).self) { try result.get() }
    #expect(tlsStatus(of: result) == errSSLBadCert, "Hostnamen-Fehler im TLS-Handshake erwartet")
    #expect(agent.authorizations.with { $0 }.isEmpty)
  }

  @Test func tls12OnlyServerIsRejected() async throws {
    // Roher NIOSSL-Server mit höchstens TLS 1.2 und gültigem Zertifikat der Server-CA:
    // nur die TLS-1.3-Pflicht des Clients lässt die Verbindung scheitern.
    let cert = try serverCA.issueServer(ips: [loopbackV4])
    var tls = TLSConfiguration.makeServerConfiguration(
      certificateChain: [.certificate(try NIOSSLCertificate(bytes: Array(cert.certDER), format: .der))],
      privateKey: .privateKey(try NIOSSLPrivateKey(bytes: Array(cert.keyPEM.utf8), format: .pem)))
    tls.minimumTLSVersion = .tlsv12
    tls.maximumTLSVersion = .tlsv12
    tls.applicationProtocols = ["h2"]
    let ctx = try NIOSSLContext(configuration: tls)
    let probe = TLSProbe()
    let channel = try await ServerBootstrap(group: MultiThreadedEventLoopGroup.singleton)
      .childChannelInitializer { ch in
        ch.eventLoop.makeCompletedFuture {
          try ch.pipeline.syncOperations.addHandler(NIOSSLServerHandler(context: ctx))
          try ch.pipeline.syncOperations.addHandler(probe)
        }
      }
      .bind(host: "127.0.0.1", port: 0).get()
    defer { channel.close(promise: nil) }
    let port = try #require(channel.localAddress?.port)

    let device = try testDevice(enrollCA: enrollCA)
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    let result = await firstPulse(conn)
    #expect(throws: (any Error).self) { try result.get() }
    // Handshake (TLS 1.2) kam zustande, aber der Client hat danach kein Byte
    // gesendet: kein HTTP/2-Vorspann, also auch kein Token.
    // Das Serverereignis kann kurz nach dem Fehler beim Client eintreffen.
    for _ in 0..<100 where probe.handshakes.with({ $0 }) == 0 { try await Task.sleep(for: .milliseconds(20)) }
    try await Task.sleep(for: .milliseconds(100))
    #expect(probe.handshakes.with { $0 } == 1)
    #expect(probe.bytes.with { $0 } == 0)
  }

  @Test func ipv6AddressIsVerifiedAgainstIPSAN() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV6]), serverCA: serverCA, enrollCA: enrollCA,
      host: .ipv6, watch: .sendThenHold([pulse(.green)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "[::1]:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    #expect(try await firstPulse(conn).get().status == .green)

    // Gegenprobe: dasselbe Zertifikat ohne ::1 im SAN scheitert.
    let other = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      host: .ipv6, watch: .sendThenHold([pulse(.green)]))
    defer { Task { await other.stop() } }
    let conn2 = AgentConnection(
      config: testConfig(addr: "[::1]:\(other.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    let result = await firstPulse(conn2)
    #expect(tlsStatus(of: result) == errSSLBadCert)
    #expect(other.authorizations.with { $0 }.isEmpty)
  }

  @Test func enrollSendsCSRAndBearerAndReturnsChain() async throws {
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false)
    defer { Task { await agent.stop() } }
    let key = try ephemeralSoftwareKey()
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)

    let res = try await conn.enroll(csr: try CSR.make(key: key), accessToken: "fresh-1", idToken: nil)
    #expect(res.chainDER.count == 2)
    #expect(res.notAfter == Date(timeIntervalSince1970: 1_900_000_000))
    let leaf = try Certificate(derEncoded: Array(res.chainDER[0]))
    #expect(leaf.publicKey == (try Certificate.PrivateKey(key).publicKey))
    #expect(agent.authorizations.with { $0 } == ["Bearer fresh-1"])
  }

  /// Zitadel-Access-Tokens (RFC 9068) tragen kein `auth_time`; die Frische der
  /// Anmeldung belegt das ID-Token derselben Anmeldung, das mitgeht.
  @Test func enrollSendsIDTokenOfTheLogin() async throws {
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)

    _ = try await conn.enroll(
      csr: try CSR.make(key: try ephemeralSoftwareKey()), accessToken: "fresh-1", idToken: "id-of-login-1")
    #expect(agent.enrollIDTokens.with { $0 } == ["id-of-login-1"])
  }

  @Test func enrollRejectsForeignCA() async throws {
    let foreign = try TestCA(name: "foreign CA")
    let agent = try await TestAgent(
      serverCert: try foreign.issueServer(ips: [loopbackV4]), serverCA: foreign, enrollCA: enrollCA,
      requireClientCert: false)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)

    await #expect(throws: (any Error).self) {
      _ = try await conn.enroll(csr: try CSR.make(key: try ephemeralSoftwareKey()), accessToken: "fresh-1", idToken: nil)
    }
    #expect(agent.authorizations.with { $0 }.isEmpty)
  }

  @Test func listEventsSendsSinceAndBearerOverMTLS() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    var resp = Kubepulse_V1_ListEventsResponse()
    var e = Kubepulse_V1_PulseEvent()
    e.id = "abcd"
    e.to = .yellow
    resp.events = [e]
    let since = Date(timeIntervalSince1970: 1_800_000_000)
    resp.recordingSince = .init(date: since.addingTimeInterval(-60))
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA, events: resp)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let got = try await conn.listEvents(since: since, accessToken: "tok-ev")
    #expect(got.events.map(\.id) == ["abcd"])
    #expect(got.recordingSince == since.addingTimeInterval(-60))
    #expect(agent.authorizations.with { $0 } == ["Bearer tok-ev"])
    #expect(agent.eventRequests.with { $0 }.map { $0.since.date } == [since])
  }

  @Test func listEventsWithoutSinceAndRecordingSinceIsUnset() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let got = try await conn.listEvents(since: nil, accessToken: "tok")
    #expect(got.events.isEmpty)
    #expect(got.recordingSince == nil)
    #expect(got.coveredSince == nil)
    #expect(got.truncatedBefore == nil)
    #expect(agent.eventRequests.with { $0 }.map(\.hasSince) == [false])
    #expect(agent.eventRequests.with { $0 }.map(\.includeNodeEvents) == [true], "Node-Einträge nur auf Wunsch des Clients")
  }

  @Test func listEventsMapsCoverageFields() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    var resp = Kubepulse_V1_ListEventsResponse()
    let covered = Date(timeIntervalSince1970: 1_800_000_000)
    let truncated = covered.addingTimeInterval(3600)
    resp.coveredSince = .init(date: covered)
    resp.truncatedBefore = .init(date: truncated)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA, events: resp)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let got = try await conn.listEvents(since: nil, accessToken: "tok")
    #expect(got.coveredSince == covered)
    #expect(got.truncatedBefore == truncated)
  }

  @Test func listEventsCapsResponseAt200() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    var resp = Kubepulse_V1_ListEventsResponse()
    resp.events = (0..<250).map { i in
      var e = Kubepulse_V1_PulseEvent()
      e.id = String(format: "%04x", i)
      return e
    }
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA, events: resp)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    let got = try await conn.listEvents(since: nil, accessToken: "tok")
    #expect(got.events.count == 200)
    #expect(got.events.first?.id == "0000")
  }

  @Test func listEventsRejectsForeignCAWithoutSendingToken() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let foreign = try TestCA(name: "foreign CA")
    let agent = try await TestAgent(
      serverCert: try foreign.issueServer(ips: [loopbackV4]), serverCA: foreign, enrollCA: enrollCA)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))

    await #expect(throws: (any Error).self) { _ = try await conn.listEvents(since: nil, accessToken: "tok") }
    #expect(agent.authorizations.with { $0 }.isEmpty)
  }

  // MARK: Einladung

  /// Einlösen am Anmelde-Port: TLS ohne Client-Zertifikat, kein `authorization`-Metadatum,
  /// Einladungs-ID und Code gehen mit; Person und Geräte-Kennung kommen vom Agenten.
  @Test func redeemSendsNoToken() async throws {
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false)
    defer { Task { await agent.stop() } }
    let key = try ephemeralSoftwareKey()
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)
    let code = Data(repeating: 0x11, count: 32)

    let res = try await conn.redeem(csr: try CSR.make(key: key), invitationID: "inv-7k2m9x", code: code)

    #expect(res.person == "anna")
    #expect(res.deviceID == testInviteDeviceID)
    #expect(res.chainDER.count == 2)
    #expect(res.notAfter == Date(timeIntervalSince1970: 1_900_000_000))
    let leaf = try Certificate(derEncoded: Array(res.chainDER[0]))
    #expect(leaf.publicKey == (try Certificate.PrivateKey(key).publicKey))
    #expect(agent.methods.with { $0 } == ["RedeemInvitation"])
    #expect(agent.authorizationCounts.with { $0 } == [0], "kein authorization-Schlüssel, auch kein leerer")
    #expect(agent.protocolHeaders.with { $0 } == ["\(ProtocolLevel.app)"])
    let req = try #require(agent.redeemRequests.with { $0 }.first)
    #expect(req.invitationID == "inv-7k2m9x")
    #expect(req.code == code)
  }

  /// Jede Ablehnung des Einlösens wird zu einem getypten Fehler des Kits.
  @Test(arguments: [
    (RPCError.Code.permissionDenied, "invite_invalid", InviteError.invalid),
    (.permissionDenied, "access_denied", .accessDenied),
    (.permissionDenied, "authorization header", .rejected),
    (.unavailable, "invitation store not ready", .unavailable),
    (.resourceExhausted, "too many attempts", .rateLimited),
    (.unimplemented, "unknown method", .notSupported),
  ])
  func redeemMapsErrors(code: RPCError.Code, message: String, expected: InviteError) async throws {
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false, redeemReject: RPCError(code: code, message: message))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)
    await #expect(throws: expected) {
      _ = try await conn.redeem(
        csr: try CSR.make(key: try ephemeralSoftwareKey()), invitationID: "inv-1", code: Data(count: 32))
    }
  }

  @Test func redeemMapsAppTooOld() async throws {
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false,
      redeemReject: RPCError(code: .failedPrecondition, message: "app_too_old", metadata: ["kp-min-app-level": "3"]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)
    await #expect(throws: AgentConnectionError.appTooOld(minAppLevel: 3)) {
      _ = try await conn.redeem(
        csr: try CSR.make(key: try ephemeralSoftwareKey()), invitationID: "inv-1", code: Data(count: 32))
    }
  }

  /// Ein eingeladenes Gerät ruft jede Puls-Methode ohne `authorization` auf und fragt
  /// nie nach einem Token (mTLS mit dem Gerätezertifikat genügt).
  @Test func inviteCallsCarryNoAuthorization() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    let asked = Locked(0)

    for try await p in conn.watch(accessToken: { asked.with { $0 += 1 }; return "must-not-be-sent" }) {
      #expect(p.status == .green)
      break
    }
    _ = try await conn.listEvents(since: nil, accessToken: "must-not-be-sent")
    _ = try await conn.pushConfig(accessToken: "must-not-be-sent")
    _ = try await conn.renew(csr: try CSR.make(key: try ephemeralSoftwareKey()))
    try await conn.probe()

    #expect(Set(agent.methods.with { $0 }) == ["WatchPulse", "ListEvents", "GetPushConfig", "RenewDevice"])
    #expect(agent.authorizationCounts.with { $0 }.count == agent.methods.with { $0 }.count)
    #expect(agent.authorizationCounts.with { $0 }.allSatisfy { $0 == 0 }, "\(agent.authorizationCounts.with { $0 })")
    #expect(agent.protocolHeaders.with { $0 }.allSatisfy { $0 == "\(ProtocolLevel.app)" })
    #expect(asked.with { $0 } == 0, "kein Token angefragt")
  }

  /// Verlängern läuft über mTLS mit dem aktuellen Gerätezertifikat (ohne Token) und
  /// liefert die neue Kette für den Schlüssel der CSR.
  @Test func renewUsesCurrentCertificate() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      recordClientCerts: true)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    let newKey = try ephemeralSoftwareKey()

    let res = try await conn.renew(csr: try CSR.make(key: newKey))

    #expect(agent.clientCerts.with { $0 } == [device.chain[0]], "vorgelegt: das aktuelle Zertifikat")
    #expect(agent.methods.with { $0 } == ["RenewDevice"])
    #expect(agent.authorizationCounts.with { $0 } == [0])
    #expect(res.notAfter == Date(timeIntervalSince1970: 1_950_000_000))
    let leaf = try Certificate(derEncoded: Array(res.chainDER[0]))
    #expect(leaf.publicKey == (try Certificate.PrivateKey(newKey).publicKey))
  }

  /// Unsinniges Ablaufdatum vom Agenten: Anmelden, Einlösen und Verlängern lehnen ab, der Verlauf kennt die Zeit
  /// nicht. Nichts davon lässt die App abstürzen.
  @Test func senselessTimesInAnswersAreRejected() async throws {
    var broken = Google_Protobuf_Timestamp()
    broken.seconds = .min
    var events = Kubepulse_V1_ListEventsResponse()
    events.recordingSince = broken
    events.coveredSince = broken
    events.truncatedBefore = broken
    let enrollAgent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false, reportedNotAfter: broken)
    defer { Task { await enrollAgent.stop() } }
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      events: events, reportedNotAfter: broken)
    defer { Task { await agent.stop() } }
    let device = try testDevice(enrollCA: enrollCA)
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:\(agent.port)", enrollAddr: "127.0.0.1:\(enrollAgent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    let csr = try CSR.make(key: try ephemeralSoftwareKey())

    await #expect(throws: AgentConnectionError.invalidResponse) { _ = try await conn.enroll(csr: csr, accessToken: "tok", idToken: nil) }
    await #expect(throws: AgentConnectionError.invalidResponse) {
      _ = try await conn.redeem(csr: csr, invitationID: "inv-7k2m9x", code: Data(repeating: 0x11, count: 32))
    }
    await #expect(throws: AgentConnectionError.invalidResponse) { _ = try await conn.renew(csr: csr) }
    let history = try await conn.listEvents(since: nil, accessToken: "tok")
    #expect(history.recordingSince == nil)
    #expect(history.coveredSince == nil)
    #expect(history.truncatedBefore == nil)
  }

  /// Ablehnungen des Verlängerns und der Aufrufe eines eingeladenen Geräts, getypt.
  @Test(arguments: [
    (RPCError.Code.failedPrecondition, "too early", InviteError.tooEarly),
    (.resourceExhausted, "renewed recently", .rateLimited),
    (.aborted, "conflict", .unavailable),
    (.unavailable, "store not ready", .unavailable),
    (.permissionDenied, "revoked", .revoked),
    (.permissionDenied, "access_denied", .accessDenied),
    (.unimplemented, "unknown", .notSupported),
  ])
  func renewMapsErrors(code: RPCError.Code, message: String, expected: InviteError) async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      renewReject: RPCError(code: code, message: message))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testInviteConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      device: try makeDeviceIdentity(key: device.key, chain: device.chain))
    await #expect(throws: expected) { _ = try await conn.renew(csr: try CSR.make(key: try ephemeralSoftwareKey())) }
  }

  @Test(arguments: [
    ("agent.example.com:443", "agent.example.com", 443),
    ("127.0.0.1:9090", "127.0.0.1", 9090),
    ("[::1]:9443", "::1", 9443),
    ("[2001:db8::2]:1", "2001:db8::2", 1),
  ])
  func endpointSplitsHostAndPort(addr: String, host: String, port: Int) throws {
    let ep = try AgentEndpoint(addr)
    #expect(ep.host == host)
    #expect(ep.port == port)
  }

  @Test(arguments: ["", "host", "host:", ":443", "::1:443", "[::1]", "host:99999", "[::1]x:1"])
  func endpointRejectsInvalid(addr: String) {
    #expect(throws: AgentConnectionError.invalidAddress) { try AgentEndpoint(addr) }
  }
}

/// OSStatus des TLS-Fehlers (Network.framework) in der Ursachenkette, sonst nil.
func tlsStatus<T>(of result: Result<T, any Error>) -> OSStatus? {
  guard case .failure(let error) = result else { return nil }
  var next: (any Error)? = error
  while let e = next {
    if case .tls(let status)? = e as? NWError { return status }
    next = (e as? RPCError)?.cause ?? (e as? RuntimeError)?.cause
  }
  return nil
}

/// Zählt abgeschlossene TLS-Handshakes und danach empfangene Klartext-Bytes.
private final class TLSProbe: ChannelInboundHandler, Sendable {
  typealias InboundIn = ByteBuffer
  let handshakes = Locked(0)
  let bytes = Locked(0)

  func userInboundEventTriggered(context: ChannelHandlerContext, event: Any) {
    if case TLSUserEvent.handshakeCompleted = event { handshakes.with { $0 += 1 } }
    context.fireUserInboundEventTriggered(event)
  }

  func channelRead(context: ChannelHandlerContext, data: NIOAny) {
    let n = unwrapInboundIn(data).readableBytes
    bytes.with { $0 += n }
  }
}
