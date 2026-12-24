import CryptoKit
import Foundation
import GRPCCore
import GRPCNIOTransportHTTP2
import GRPCProtobuf
import NIOSSL
import Security
import SwiftASN1
import SwiftProtobuf
import X509
@testable import KubePulseKit

// Test-PKI und Test-Agent: alles wird im Test erzeugt (keine Schlüssel im Repo).
// Wie beim echten Agenten gibt es zwei CAs: die Server-CA (Vertrauensanker der
// App) und die Enrollment-CA (stellt Gerätezertifikate aus).

/// Kleine CA aus swift-certificates mit Software-P-256-Schlüssel.
struct TestCA: Sendable {
  let signer: P256.Signing.PrivateKey
  let cert: Certificate
  var der: Data { Data(try! derBytes(cert)) }

  init(name: String) throws {
    let key = P256.Signing.PrivateKey()
    self.signer = key
    let subject = try DistinguishedName { CommonName(name) }
    let now = Date()
    cert = try Certificate(
      version: .v3, serialNumber: .init(),
      publicKey: .init(key.publicKey),
      notValidBefore: now.addingTimeInterval(-3600), notValidAfter: now.addingTimeInterval(86400),
      issuer: subject, subject: subject, signatureAlgorithm: .ecdsaWithSHA256,
      extensions: try Certificate.Extensions {
        Critical(BasicConstraints.isCertificateAuthority(maxPathLength: nil))
        Critical(KeyUsage(keyCertSign: true, cRLSign: true))
        SubjectKeyIdentifier(hash: .init(key.publicKey))
      },
      issuerPrivateKey: .init(signer))
  }

  /// Serverzertifikat mit den angegebenen SANs (DNS-Namen bzw. IP-Adressen).
  func issueServer(dns: [String] = [], ips: [[UInt8]] = []) throws -> (certDER: Data, keyPEM: String) {
    let leafKey = P256.Signing.PrivateKey()
    var names: [GeneralName] = dns.map { .dnsName($0) }
    names += ips.map { .ipAddress(ASN1OctetString(contentBytes: ArraySlice($0))) }
    let aki = AuthorityKeyIdentifier(keyIdentifier: try cert.extensions.subjectKeyIdentifier?.keyIdentifier)
    let cert = try issue(publicKey: .init(leafKey.publicKey), cn: "test agent", extensions: try Certificate.Extensions {
      Critical(BasicConstraints.notCertificateAuthority)
      Critical(KeyUsage(digitalSignature: true))
      aki
      SubjectAlternativeNames(names)
      try ExtendedKeyUsage([.serverAuth])
    })
    return (Data(try derBytes(cert)), leafKey.pemRepresentation)
  }

  /// Gerätezertifikat für einen beliebigen öffentlichen Schlüssel (wie der
  /// EnrollService: CN `kube-pulse device`, EKU clientAuth).
  func issueClient(publicKey: Certificate.PublicKey, notAfter: Date = Date().addingTimeInterval(86400)) throws -> Data {
    let aki = AuthorityKeyIdentifier(keyIdentifier: try cert.extensions.subjectKeyIdentifier?.keyIdentifier)
    let cert = try issue(publicKey: publicKey, cn: "kube-pulse device", notAfter: notAfter, extensions: try Certificate.Extensions {
      Critical(BasicConstraints.notCertificateAuthority)
      Critical(KeyUsage(digitalSignature: true))
      aki
      try ExtendedKeyUsage([.clientAuth])
    })
    return Data(try derBytes(cert))
  }

  private func issue(
    publicKey: Certificate.PublicKey, cn: String, notAfter: Date = Date().addingTimeInterval(86400),
    extensions exts: Certificate.Extensions
  ) throws -> Certificate {
    return try Certificate(
      version: .v3, serialNumber: .init(),
      publicKey: publicKey,
      notValidBefore: Date().addingTimeInterval(-3600), notValidAfter: notAfter,
      issuer: cert.subject, subject: try DistinguishedName { CommonName(cn) },
      signatureAlgorithm: .ecdsaWithSHA256, extensions: exts,
      issuerPrivateKey: .init(signer))
  }
}

func derBytes(_ cert: Certificate) throws -> [UInt8] {
  var s = DER.Serializer()
  try s.serialize(cert)
  return s.serializedBytes
}

/// Flüchtiger Software-P-256-Schlüssel als SecKey (nur Tests; nicht permanent).
func ephemeralSoftwareKey() throws -> SecKey {
  let attrs: [String: Any] = [
    kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom,
    kSecAttrKeySizeInBits as String: 256,
    kSecPrivateKeyAttrs as String: [kSecAttrIsPermanent as String: false],
  ]
  var err: Unmanaged<CFError>?
  guard let key = SecKeyCreateRandomKey(attrs as CFDictionary, &err) else { throw err!.takeRetainedValue() as Error }
  return key
}

/// Gerät mit Software-Schlüssel und Kette [Blatt, Enrollment-CA].
func testDevice(enrollCA: TestCA, notAfter: Date = Date().addingTimeInterval(86400)) throws -> (key: SecKey, chain: [Data]) {
  let key = try ephemeralSoftwareKey()
  let leaf = try enrollCA.issueClient(publicKey: try Certificate.PrivateKey(key).publicKey, notAfter: notAfter)
  return (key, [leaf, enrollCA.der])
}

func makeDeviceIdentity(key: SecKey, chain: [Data]) throws -> DeviceIdentity {
  try DeviceIdentity(key: key, chainDER: chain)
}

/// Was der Test-Agent je Watch-Aufruf tut.
enum WatchScript: Sendable {
  /// Sendet die Pulse und hält den Stream dann offen (bis der Server stoppt).
  case sendThenHold([Kubepulse_V1_Pulse])
  /// Sendet die Pulse und beendet den Stream normal.
  case sendThenEnd([Kubepulse_V1_Pulse])
  /// Lehnt jeden Aufruf mit dem Statuscode ab.
  case reject(RPCError.Code)
  /// Sendet die Pulse und lehnt dann mit dem Statuscode ab (bei jedem Aufruf).
  case sendThenReject([Kubepulse_V1_Pulse], RPCError.Code)
  /// Nur mit `authorization: Bearer <token>` Pulse (und offen halten), sonst `unauthenticated`.
  case requireToken(String, [Kubepulse_V1_Pulse])
  /// Lehnt jeden Aufruf mit Code, Nachricht und Trailern ab (z. B. `app_too_old`).
  case rejectWith(RPCError.Code, message: String, trailers: Metadata)
}

enum TestHost: Sendable { case ipv4, ipv6 }

/// In-Prozess-Agent: gRPC über NIO-POSIX mit TLS (Server-CA) und Pflicht-
/// Client-Zertifikat (Enrollment-CA), nur auf 127.0.0.1.
final class TestAgent: Sendable {
  let port: Int
  /// Empfangene `authorization`-Header, ein Eintrag je angekommenem Aufruf
  /// (WatchPulse und EnrollDevice); leer = kein Aufruf hat den Server erreicht.
  let authorizations = Locked<[String]>([])
  /// Empfangene ListEvents-Anfragen.
  let eventRequests = Locked<[Kubepulse_V1_ListEventsRequest]>([])
  /// Empfangene SetClusterSettings-Anfragen.
  let settingsRequests = Locked<[Kubepulse_V1_SetClusterSettingsRequest]>([])
  /// Empfangene `kp-protocol`-Werte, ein Eintrag je Aufruf ("" = fehlte).
  let protocolHeaders = Locked<[String]>([])
  /// Empfangene `id_token`-Felder der EnrollDevice-Anfragen ("" = leer).
  let enrollIDTokens = Locked<[String]>([])
  /// Anzahl der `authorization`-Werte je Aufruf (0 = Schlüssel fehlt ganz), alle Methoden.
  let authorizationCounts = Locked<[Int]>([])
  /// Aufgerufene Methoden in Reihenfolge (z. B. "WatchPulse", "RenewDevice").
  let methods = Locked<[String]>([])
  /// Empfangene RedeemInvitation-Anfragen.
  let redeemRequests = Locked<[Kubepulse_V1_RedeemInvitationRequest]>([])
  /// Öffentliche Schlüssel der CSRs aus RenewDevice (DER des SubjectPublicKeyInfo).
  let renewCSRKeys = Locked<[Certificate.PublicKey]>([])
  /// Blattzertifikate (DER), die Clients im mTLS-Handshake vorgelegt haben
  /// (nur mit `recordClientCerts`).
  let clientCerts = Locked<[Data]>([])
  private let serveTask: Task<Void, Never>
  private let server: GRPCServer<HTTP2ServerTransport.Posix>
  /// Beendet offen gehaltene Streams beim Stopp (statt `serve()` hart abzubrechen).
  private let shutdown = ShutdownSignal()

  /// - Parameters:
  ///   - requireClientCert: mTLS (PulseService) oder nur TLS (EnrollService).
  ///   - sendCA: Server-CA im Handshake mitsenden.
  ///   - reportedNotAfter: ersetzt das gemeldete Ablaufdatum in den Antworten mit Zertifikat.
  ///   - port: 0 = freier Port; sonst derselbe Port wie vorher (Neustart).
  init(
    serverCert: (certDER: Data, keyPEM: String), serverCA: TestCA, enrollCA: TestCA,
    requireClientCert: Bool = true, sendCA: Bool = false, host: TestHost = .ipv4, port: Int = 0,
    watch: WatchScript = .sendThenHold([]),
    events: Kubepulse_V1_ListEventsResponse = .init(),
    enrollReject: RPCError? = nil,
    pushConfig: Result<Kubepulse_V1_PushConfig, RPCError> = .failure(RPCError(code: .unimplemented, message: "unimplemented")),
    redeemReject: RPCError? = nil,
    renewReject: RPCError? = nil,
    settings: Result<Kubepulse_V1_ClusterSettings, RPCError> = .failure(RPCError(code: .unimplemented, message: "unimplemented")),
    recordClientCerts: Bool = false,
    reportedNotAfter: Google_Protobuf_Timestamp? = nil
  ) async throws {
    let auths = authorizations
    // sendCA: Server-CA hinter dem Leaf (wie `tls.crt` für v2-Einrichtungs-Links).
    var chain: [TLSConfig.CertificateSource] = [.bytes(Array(serverCert.certDER), format: .der)]
    if sendCA { chain.append(.bytes(Array(serverCA.der), format: .der)) }
    let key: TLSConfig.PrivateKeySource = .bytes(Array(serverCert.keyPEM.utf8), format: .pem)
    let security: HTTP2ServerTransport.Posix.TransportSecurity
    if requireClientCert {
      let seen = clientCerts
      security = .mTLS(certificateChain: chain, privateKey: key) {
        $0.trustRoots = .certificates([.bytes(Array(enrollCA.der), format: .der)])
        $0.clientCertificateVerification = .noHostnameVerification
        if recordClientCerts {
          // Nur Tests: vorgelegtes Blatt merken und annehmen (ohne Kettenprüfung).
          $0.customVerificationCallback = { certs, promise in
            if let leaf = certs.first, let der = try? leaf.toDERBytes() { seen.with { $0.append(Data(der)) } }
            promise.succeed(.certificateVerified(VerificationMetadata(nil)))
          }
        }
      }
    } else {
      security = .tls(certificateChain: chain, privateKey: key)
    }
    let address: GRPCNIOTransportCore.SocketAddress =
      host == .ipv4 ? .ipv4(host: "127.0.0.1", port: port) : .ipv6(host: "::1", port: port)
    let transport = HTTP2ServerTransport.Posix(address: address, transportSecurity: security)
    server = GRPCServer(transport: transport, services: [AgentService(
      script: watch, events: events, enrollCA: enrollCA, authorizations: auths, eventRequests: eventRequests,
      protocolHeaders: protocolHeaders, enrollIDTokens: enrollIDTokens, enrollReject: enrollReject,
      pushConfig: pushConfig, shutdown: shutdown, authorizationCounts: authorizationCounts, methods: methods,
      redeemRequests: redeemRequests, redeemReject: redeemReject, renewCSRKeys: renewCSRKeys, renewReject: renewReject,
      settings: settings, settingsRequests: settingsRequests, reportedNotAfter: reportedNotAfter)])
    let server = server
    serveTask = Task { try? await server.serve() }
    let listening = try await server.listeningAddress
    guard let p = listening?.ipv4?.port ?? listening?.ipv6?.port else { throw RPCError(code: .internalError, message: "no address") }
    self.port = p
  }

  /// Stopp: nimmt nichts Neues mehr an, beendet offene Streams und schließt
  /// alle Verbindungen; für den Client wie ein Neustart des Agenten.
  ///
  /// Geordnet statt `serve()` abzubrechen: ein Abbruch verwirft Verbindungen,
  /// die NIO gerade angenommen, gRPC aber noch nicht übernommen hat, und deren
  /// `NIOAsyncWriter` bricht beim Freigeben den Prozess ab („Deinited
  /// NIOAsyncWriter without calling finish()“, Test `TestAgentTeardownTests`).
  /// Das geordnete Herunterfahren schließt zuerst den Listener; gRPC übernimmt
  /// dann alle schon angenommenen Verbindungen. Erst danach (`grace`) wird
  /// `serve()` abgebrochen, für Verbindungen, die nie fertig werden (z. B. ein
  /// TLS-Handshake, der nicht weiterkommt); übernommene schließt gRPC sauber.
  /// Die Frist ist reichlich: Auf einem stark belasteten Rechner reichten 0,3 s
  /// vermutlich nicht, der Abbruch traf wieder nicht übernommene Verbindungen
  /// (CI-Lauf 51559672118, 1. Versuch). Sonst endet `serve()` lange vorher.
  func stop(grace: Duration = .seconds(3)) async {
    server.beginGracefulShutdown()
    shutdown.fire()
    let serveTask = serveTask
    let deadline = Task {
      try? await Task.sleep(for: grace)
      serveTask.cancel()
    }
    _ = await serveTask.value
    deadline.cancel()
  }
}

/// Einmaliges Signal „Agent stoppt“: offen gehaltene Handler warten darauf.
final class ShutdownSignal: Sendable {
  private let state = Locked<(fired: Bool, waiters: [CheckedContinuation<Void, Never>])>((false, []))

  func fire() {
    let waiters = state.with { s -> [CheckedContinuation<Void, Never>] in
      s.fired = true
      defer { s.waiters = [] }
      return s.waiters
    }
    waiters.forEach { $0.resume() }
  }

  /// Kehrt zurück, sobald `fire()` lief (sofort, wenn schon geschehen).
  func wait() async {
    await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
      let resumeNow = state.with { s -> Bool in
        if s.fired { return true }
        s.waiters.append(c)
        return false
      }
      if resumeNow { c.resume() }
    }
  }
}

private struct AgentService: RegistrableRPCService {
  let script: WatchScript
  let events: Kubepulse_V1_ListEventsResponse
  let enrollCA: TestCA
  let authorizations: Locked<[String]>
  let eventRequests: Locked<[Kubepulse_V1_ListEventsRequest]>
  let protocolHeaders: Locked<[String]>
  let enrollIDTokens: Locked<[String]>
  let enrollReject: RPCError?
  let pushConfig: Result<Kubepulse_V1_PushConfig, RPCError>
  let shutdown: ShutdownSignal
  let authorizationCounts: Locked<[Int]>
  let methods: Locked<[String]>
  let redeemRequests: Locked<[Kubepulse_V1_RedeemInvitationRequest]>
  let redeemReject: RPCError?
  let renewCSRKeys: Locked<[Certificate.PublicKey]>
  let renewReject: RPCError?
  let settings: Result<Kubepulse_V1_ClusterSettings, RPCError>
  let settingsRequests: Locked<[Kubepulse_V1_SetClusterSettingsRequest]>
  let reportedNotAfter: Google_Protobuf_Timestamp?

  /// Zählt die `authorization`-Werte und merkt sich die Methode (für alle Aufrufe).
  private static func note(_ metadata: Metadata, _ method: String, _ counts: Locked<[Int]>, _ methods: Locked<[String]>) {
    counts.with { $0.append(Array(metadata[stringValues: "authorization"]).count) }
    methods.with { $0.append(method) }
  }

  func registerMethods<Transport: ServerTransport>(with router: inout RPCRouter<Transport>) {
    let script = script, auths = authorizations, enrollCA = enrollCA, events = events, eventRequests = eventRequests
    let shutdown = shutdown, protocolHeaders = protocolHeaders, enrollReject = enrollReject, pushConfig = pushConfig
    let enrollIDTokens = enrollIDTokens, counts = authorizationCounts, methods = methods
    let redeemRequests = redeemRequests, redeemReject = redeemReject, renewCSRKeys = renewCSRKeys, renewReject = renewReject
    let reportedNotAfter = reportedNotAfter
    router.registerHandler(
      forMethod: Kubepulse_V1_EnrollService.Method.RedeemInvitation.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_RedeemInvitationRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_RedeemInvitationResponse>()
    ) { request, _ in
      Self.note(request.metadata, "RedeemInvitation", counts, methods)
      protocolHeaders.with { $0.append(request.metadata[stringValues: "kp-protocol"].first(where: { _ in true }) ?? "") }
      return StreamingServerResponse { writer in
        var req = Kubepulse_V1_RedeemInvitationRequest()
        for try await m in request.messages { req = m }
        redeemRequests.with { $0.append(req) }
        if let redeemReject { throw redeemReject }
        let csr = try CertificateSigningRequest(derEncoded: Array(req.csrDer))
        guard csr.publicKey.isValidSignature(csr.signature, for: csr) else {
          throw RPCError(code: .invalidArgument, message: "bad csr")
        }
        let notAfter = Date(timeIntervalSince1970: 1_900_000_000)
        var resp = Kubepulse_V1_RedeemInvitationResponse()
        resp.certificateChainDer = [try enrollCA.issueClient(publicKey: csr.publicKey, notAfter: notAfter), enrollCA.der]
        resp.notAfter = reportedNotAfter ?? Google_Protobuf_Timestamp(date: notAfter)
        resp.person = "anna"
        resp.deviceID = testInviteDeviceID
        try await writer.write(resp)
        return [:]
      }
    }
    router.registerHandler(
      forMethod: Kubepulse_V1_PulseService.Method.RenewDevice.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_RenewDeviceRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_RenewDeviceResponse>()
    ) { request, _ in
      Self.note(request.metadata, "RenewDevice", counts, methods)
      protocolHeaders.with { $0.append(request.metadata[stringValues: "kp-protocol"].first(where: { _ in true }) ?? "") }
      return StreamingServerResponse { writer in
        var csrDER = Data()
        for try await m in request.messages { csrDER = m.csrDer }
        let csr = try CertificateSigningRequest(derEncoded: Array(csrDER))
        renewCSRKeys.with { $0.append(csr.publicKey) }
        if let renewReject { throw renewReject }
        let notAfter = Date(timeIntervalSince1970: 1_950_000_000)
        var resp = Kubepulse_V1_RenewDeviceResponse()
        resp.certificateChainDer = [try enrollCA.issueClient(publicKey: csr.publicKey, notAfter: notAfter), enrollCA.der]
        resp.notAfter = reportedNotAfter ?? Google_Protobuf_Timestamp(date: notAfter)
        try await writer.write(resp)
        return [:]
      }
    }
    router.registerHandler(
      forMethod: Kubepulse_V1_PulseService.Method.GetPushConfig.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_GetPushConfigRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_PushConfig>()
    ) { request, _ in
      Self.note(request.metadata, "GetPushConfig", counts, methods)
      let auth = request.metadata[stringValues: "authorization"].first(where: { _ in true }) ?? ""
      auths.with { $0.append(auth) }
      protocolHeaders.with { $0.append(request.metadata[stringValues: "kp-protocol"].first(where: { _ in true }) ?? "") }
      return StreamingServerResponse { writer in
        for try await _ in request.messages {}
        try await writer.write(try pushConfig.get())
        return [:]
      }
    }
    let settings = settings, settingsRequests = settingsRequests
    router.registerHandler(
      forMethod: Kubepulse_V1_PulseService.Method.GetClusterSettings.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_GetClusterSettingsRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_ClusterSettings>()
    ) { request, _ in
      Self.note(request.metadata, "GetClusterSettings", counts, methods)
      let auth = request.metadata[stringValues: "authorization"].first(where: { _ in true }) ?? ""
      auths.with { $0.append(auth) }
      return StreamingServerResponse { writer in
        for try await _ in request.messages {}
        try await writer.write(try settings.get())
        return [:]
      }
    }
    router.registerHandler(
      forMethod: Kubepulse_V1_PulseService.Method.SetClusterSettings.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_SetClusterSettingsRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_ClusterSettings>()
    ) { request, _ in
      Self.note(request.metadata, "SetClusterSettings", counts, methods)
      let auth = request.metadata[stringValues: "authorization"].first(where: { _ in true }) ?? ""
      auths.with { $0.append(auth) }
      return StreamingServerResponse { writer in
        for try await m in request.messages { settingsRequests.with { $0.append(m) } }
        try await writer.write(try settings.get())
        return [:]
      }
    }
    router.registerHandler(
      forMethod: Kubepulse_V1_PulseService.Method.ListEvents.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_ListEventsRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_ListEventsResponse>()
    ) { request, _ in
      Self.note(request.metadata, "ListEvents", counts, methods)
      let auth = request.metadata[stringValues: "authorization"].first(where: { _ in true }) ?? ""
      auths.with { $0.append(auth) }
      protocolHeaders.with { $0.append(request.metadata[stringValues: "kp-protocol"].first(where: { _ in true }) ?? "") }
      return StreamingServerResponse { writer in
        for try await m in request.messages { eventRequests.with { $0.append(m) } }
        try await writer.write(events)
        return [:]
      }
    }
    router.registerHandler(
      forMethod: Kubepulse_V1_PulseService.Method.WatchPulse.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_WatchPulseRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_Pulse>()
    ) { request, _ in
      Self.note(request.metadata, "WatchPulse", counts, methods)
      let auth = request.metadata[stringValues: "authorization"].first(where: { _ in true }) ?? ""
      auths.with { $0.append(auth) }
      protocolHeaders.with { $0.append(request.metadata[stringValues: "kp-protocol"].first(where: { _ in true }) ?? "") }
      return StreamingServerResponse { writer in
        switch script {
        case .sendThenHold(let pulses):
          for p in pulses { try await writer.write(p) }
          await shutdown.wait()  // offen halten, bis der Agent stoppt
          throw RPCError(code: .unavailable, message: "test agent stopped")
        case .sendThenEnd(let pulses):
          for p in pulses { try await writer.write(p) }
        case .reject(let code):
          throw RPCError(code: code, message: "rejected by test agent")
        case .rejectWith(let code, let message, let trailers):
          throw RPCError(code: code, message: message, metadata: trailers)
        case .sendThenReject(let pulses, let code):
          for p in pulses { try await writer.write(p) }
          throw RPCError(code: code, message: "rejected by test agent")
        case .requireToken(let token, let pulses):
          guard auth == "Bearer \(token)" else { throw RPCError(code: .unauthenticated, message: "token rejected") }
          for p in pulses { try await writer.write(p) }
          await shutdown.wait()  // offen halten, bis der Agent stoppt
          throw RPCError(code: .unavailable, message: "test agent stopped")
        }
        return [:]
      }
    }
    router.registerHandler(
      forMethod: Kubepulse_V1_EnrollService.Method.EnrollDevice.descriptor,
      deserializer: ProtobufDeserializer<Kubepulse_V1_EnrollDeviceRequest>(),
      serializer: ProtobufSerializer<Kubepulse_V1_EnrollDeviceResponse>()
    ) { request, _ in
      Self.note(request.metadata, "EnrollDevice", counts, methods)
      let auth = request.metadata[stringValues: "authorization"].first(where: { _ in true }) ?? ""
      auths.with { $0.append(auth) }
      protocolHeaders.with { $0.append(request.metadata[stringValues: "kp-protocol"].first(where: { _ in true }) ?? "") }
      return StreamingServerResponse { writer in
        if let enrollReject { throw enrollReject }
        var csrDER = Data()
        for try await m in request.messages {
          csrDER = m.csrDer
          enrollIDTokens.with { $0.append(m.idToken) }
        }
        let csr = try CertificateSigningRequest(derEncoded: Array(csrDER))
        guard csr.publicKey.isValidSignature(csr.signature, for: csr) else {
          throw RPCError(code: .invalidArgument, message: "bad csr")
        }
        let notAfter = Date(timeIntervalSince1970: 1_900_000_000)
        var resp = Kubepulse_V1_EnrollDeviceResponse()
        resp.certificateChainDer = [try enrollCA.issueClient(publicKey: csr.publicKey, notAfter: notAfter), enrollCA.der]
        resp.notAfter = reportedNotAfter ?? Google_Protobuf_Timestamp(date: notAfter)
        try await writer.write(resp)
        return [:]
      }
    }
  }
}

func pulse(
  _ status: Kubepulse_V1_Status, interval: Int32 = 10, protocolLevel: Int32 = 0, minAppLevel: Int32 = 0
) -> Kubepulse_V1_Pulse {
  var p = Kubepulse_V1_Pulse()
  p.protocolLevel = protocolLevel
  p.minAppLevel = minAppLevel
  p.status = status
  p.intervalSeconds = interval
  p.nodesTotal = 3
  p.nodesReady = 3
  return p
}

/// Cluster-Einrichtung für den Test-Agenten.
func testConfig(addr: String, enrollAddr: String? = nil, serverCA: TestCA) -> ClusterConfig {
  ClusterConfig(
    name: "test", addr: addr, enrollAddr: enrollAddr ?? addr,
    issuer: URL(string: "https://idp.example.test/realms/kube-pulse")!, clientID: "kube-pulse-app",
    serverCADER: serverCA.der)
}

/// Geräte-Kennung, die der Test-Agent beim Einlösen vergibt.
let testInviteDeviceID = "0123456789abcdef0123456789abcdef"

/// Eingeladener Cluster für den Test-Agenten (kein Aussteller, kein Token).
func testInviteConfig(addr: String, enrollAddr: String? = nil, serverCA: TestCA) -> ClusterConfig {
  ClusterConfig(
    name: "invited", addr: addr, enrollAddr: enrollAddr ?? addr,
    access: .invite(person: "anna", deviceID: testInviteDeviceID), serverCADER: serverCA.der)
}

let loopbackV4: [UInt8] = [127, 0, 0, 1]
let loopbackV6: [UInt8] = Array(repeating: 0, count: 15) + [1]
