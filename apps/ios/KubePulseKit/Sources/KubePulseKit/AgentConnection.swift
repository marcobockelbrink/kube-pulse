import Foundation
import GRPCCore
import GRPCNIOTransportHTTP2
import GRPCProtobuf
import Network
import NIOCore
import NIOTransportServices
import Security

/// Fehler der Agent-Verbindung. Enthält nie Tokens, Zertifikate oder Adressen.
public enum AgentConnectionError: Error, Equatable, Sendable {
  /// `addr`/`enrollAddr` ist nicht `host:port`.
  case invalidAddress
  /// Die Server-CA der Einrichtung ist kein lesbares DER-Zertifikat.
  case invalidCA
  /// Der Server hat eine ältere TLS-Version als 1.3 ausgehandelt.
  case tlsVersionTooLow
  /// Der Agent hat den Puls-Stream beendet.
  case streamEnded
  /// Antwort des EnrollService ohne Kette oder Ablaufdatum.
  case invalidResponse
  /// Der Agent verlangt eine neuere App (mindestens diese Protokollstufe).
  case appTooOld(minAppLevel: Int32)
}

/// Host und Port aus `host:port` bzw. `[IPv6]:port` (Klammern entfernt).
/// Die Einrichtung (SetupLink) hat die Adresse schon streng geprüft.
struct AgentEndpoint: Equatable, Sendable {
  enum Kind: Sendable { case dns, ipv4, ipv6 }
  let host: String
  let port: Int
  let kind: Kind

  init(_ addr: String) throws {
    let host: Substring, port: Substring
    if addr.hasPrefix("[") {
      guard let close = addr.firstIndex(of: "]"), addr[addr.index(after: close)...].hasPrefix(":") else {
        throw AgentConnectionError.invalidAddress
      }
      host = addr[addr.index(after: addr.startIndex)..<close]
      port = addr[addr.index(close, offsetBy: 2)...]
    } else {
      guard let colon = addr.lastIndex(of: ":") else { throw AgentConnectionError.invalidAddress }
      host = addr[..<colon]
      port = addr[addr.index(after: colon)...]
      if host.contains(":") { throw AgentConnectionError.invalidAddress }
    }
    guard !host.isEmpty, port.allSatisfy(\.isASCII), let p = Int(port), (1...65535).contains(p) else {
      throw AgentConnectionError.invalidAddress
    }
    var a4 = in_addr(), a6 = in6_addr()
    if host.withCString({ inet_pton(AF_INET, $0, &a4) }) == 1 {
      kind = .ipv4
    } else if host.withCString({ inet_pton(AF_INET6, $0, &a6) }) == 1 {
      kind = .ipv6
    } else {
      kind = .dns
    }
    // IPv6 nur in Klammern, Klammern nur für IPv6.
    guard (kind == .ipv6) == addr.hasPrefix("[") else { throw AgentConnectionError.invalidAddress }
    self.host = String(host)
    self.port = p
  }

  /// Host für SNI/Hostnamen-Prüfung: IPv6-Literale in Klammern.
  var authority: String { kind == .ipv6 ? "[\(host)]" : host }

  var target: any ResolvableTarget {
    switch kind {
    case .ipv4: .ipv4(address: host, port: port)
    case .ipv6: .ipv6(address: host, port: port)
    case .dns: .dns(host: host, port: port)
    }
  }
}

/// Quelle für Pulse (in der App `AgentConnection`, in Tests ersetzbar).
public protocol PulseSource: Sendable {
  func watch(accessToken: @escaping @Sendable () async throws -> String) -> AsyncThrowingStream<Kubepulse_V1_Pulse, any Error>
}

/// Verlauf einer Agent-Replika (Antwort von `ListEvents`).
public struct AgentHistory: Sendable {
  /// Neueste zuerst, höchstens `AgentConnection.maxEvents`.
  public var events: [Kubepulse_V1_PulseEvent]
  /// Ab hier ist der Verlauf dieser Replika vollständig; `nil`, wenn nicht gesetzt.
  public var recordingSince: Date?
  /// Ab hier deckt mindestens eine bereite Replika den Verlauf ab; `nil` bei
  /// älteren Agenten (dann gilt `recordingSince`).
  public var coveredSince: Date?
  /// Zeit des ältesten behaltenen Eintrags, sobald der Agent Einträge verworfen
  /// hat (Obergrenze oder Alter); `nil`, wenn nie verworfen oder nicht gesetzt.
  public var truncatedBefore: Date?

  public init(
    events: [Kubepulse_V1_PulseEvent], recordingSince: Date?, coveredSince: Date? = nil, truncatedBefore: Date? = nil
  ) {
    self.events = events
    self.recordingSince = recordingSince
    self.coveredSince = coveredSince
    self.truncatedBefore = truncatedBefore
  }
}

/// Quelle für den Agent-Verlauf (in der App `AgentConnection`, in Tests ersetzbar).
public protocol EventHistorySource: Sendable {
  func listEvents(since: Date?, accessToken: String) async throws -> AgentHistory
}

/// gRPC-Verbindung zum kube-pulse-Agenten über Network.framework.
///
/// Sicherheit: Vertrauensanker ist **nur** `config.serverCADER` (keine
/// System-CAs, kein Abschalten der Prüfung); Hostnamen-Prüfung gegen den Host
/// aus `addr` bzw. `enrollAddr`; TLS 1.3 Pflicht; das Token geht je Aufruf als
/// `authorization: Bearer …` mit. Mit `identity` meldet sich das Gerät per
/// Client-Zertifikat an (mTLS, PulseService); ohne nur TLS (EnrollService).
public struct AgentConnection: PulseSource, EventHistorySource, PushConfigSource, DeviceEnroller, Sendable {
  public let config: ClusterConfig
  private let identity: DeviceIdentity?

  /// Zeitlimit für EnrollDevice.
  static let enrollTimeout: Duration = .seconds(30)
  /// Zeitlimit für ListEvents.
  static let listEventsTimeout: Duration = .seconds(30)
  /// Höchstens so viele Einträge übernimmt die App je Antwort (wie der Ringpuffer des Agenten).
  public static let maxEvents = 200

  public init(config: ClusterConfig, device: DeviceIdentity?) {
    self.config = config
    self.identity = device
  }

  /// - Parameters:
  ///   - identity: Identität aus Secure-Enclave-Schlüssel und Blattzertifikat.
  ///   - intermediates: Zwischenzertifikate (DER), die im Handshake mitgehen.
  public init(config: ClusterConfig, identity: SecIdentity?, intermediates: [SecCertificate] = []) {
    self.config = config
    self.identity = identity.map { DeviceIdentity(identity: $0, intermediates: intermediates) }
  }

  /// Meldet das Gerät an (eigener TLS-Port `enrollAddr`, ohne Client-Zertifikat).
  /// `idToken` (derselben Anmeldung) belegt dem Agenten die Frische der
  /// Anmeldung, wenn das Access-Token kein `auth_time` trägt (RFC 9068, Zitadel).
  public func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date) {
    let transport = try Self.makeTransport(
      endpoint: try AgentEndpoint(config.enrollAddr), serverCA: config.serverCADER, identity: nil)
    var request = Kubepulse_V1_EnrollDeviceRequest()
    request.csrDer = csr
    if let idToken { request.idToken = idToken }
    var options = CallOptions.defaults
    options.waitForReady = false
    options.timeout = Self.enrollTimeout
    let response: Kubepulse_V1_EnrollDeviceResponse
    do {
      response = try await withGRPCClient(transport: transport) { client in
        try await Kubepulse_V1_EnrollService.Client(wrapping: client).enrollDevice(
          request, metadata: Self.bearer(accessToken), options: options)
      }
    } catch let e as RPCError {
      if let level = ProtocolLevel.requiredLevel(rejectedBy: e) { throw AgentConnectionError.appTooOld(minAppLevel: level) }
      throw e
    }
    guard !response.certificateChainDer.isEmpty, response.hasNotAfter else {
      throw AgentConnectionError.invalidResponse
    }
    return (response.certificateChainDer, response.notAfter.date)
  }

  /// Holt Relay-Adresse, Cluster-ID und Schlüssel für Push (unärer Aufruf wie
  /// `listEvents`). Push im Chart aus → `.disabled`, alter Agent ohne die RPC →
  /// `.agentTooOld`; `app_too_old` wie beim Enrollment.
  public func pushConfig(accessToken: String) async throws -> PushAvailability {
    let transport = try Self.makeTransport(
      endpoint: try AgentEndpoint(config.addr), serverCA: config.serverCADER, identity: identity)
    var options = CallOptions.defaults
    options.waitForReady = false
    options.timeout = Self.listEventsTimeout
    do {
      let p = try await withGRPCClient(transport: transport) { client in
        try await Kubepulse_V1_PulseService.Client(wrapping: client).getPushConfig(
          Kubepulse_V1_GetPushConfigRequest(), metadata: Self.bearer(accessToken), options: options)
      }
      return .available(try PushClusterConfig(p))
    } catch let e as RPCError {
      if let level = ProtocolLevel.requiredLevel(rejectedBy: e) { throw AgentConnectionError.appTooOld(minAppLevel: level) }
      switch e.code {
      case .failedPrecondition: return .disabled
      case .unimplemented: return .agentTooOld
      default: throw e
      }
    }
  }

  /// Holt den Farbwechsel-Verlauf einer Agent-Replika (ein unärer Aufruf über
  /// denselben Weg wie `watch`: nur Server-CA als Anker, TLS 1.3, mTLS mit dem
  /// Gerätezertifikat, Token als Bearer). Kappt die Antwort auf `maxEvents`.
  public func listEvents(since: Date?, accessToken: String) async throws -> AgentHistory {
    let transport = try Self.makeTransport(
      endpoint: try AgentEndpoint(config.addr), serverCA: config.serverCADER, identity: identity)
    var request = Kubepulse_V1_ListEventsRequest()
    if let since { request.since = .init(date: since) }
    var options = CallOptions.defaults
    options.waitForReady = false
    options.timeout = Self.listEventsTimeout
    let response = try await withGRPCClient(transport: transport) { client in
      try await Kubepulse_V1_PulseService.Client(wrapping: client).listEvents(
        request, metadata: Self.bearer(accessToken), options: options)
    }
    return AgentHistory(
      events: Array(response.events.prefix(Self.maxEvents)),
      recordingSince: response.hasRecordingSince ? response.recordingSince.date : nil,
      coveredSince: response.hasCoveredSince ? response.coveredSince.date : nil,
      truncatedBefore: response.hasTruncatedBefore ? response.truncatedBefore.date : nil)
  }

  /// Ein Watch-Aufruf: holt das Token, baut die Verbindung auf und liefert die
  /// Pulse. Der Stream endet mit einem Fehler (Verbindung, TLS, Token) oder mit
  /// `AgentConnectionError.streamEnded`; neu verbinden ist Sache des Aufrufers.
  /// Abbrechen der Iteration beendet die Verbindung.
  public func watch(
    accessToken: @escaping @Sendable () async throws -> String
  ) -> AsyncThrowingStream<Kubepulse_V1_Pulse, any Error> {
    let (stream, continuation) = AsyncThrowingStream.makeStream(of: Kubepulse_V1_Pulse.self)
    let config = config, identity = identity
    let task = Task {
      do {
        let token = try await accessToken()
        let transport = try Self.makeTransport(
          endpoint: try AgentEndpoint(config.addr), serverCA: config.serverCADER, identity: identity)
        var options = CallOptions.defaults
        options.waitForReady = false
        try await withGRPCClient(transport: transport) { client in
          try await Kubepulse_V1_PulseService.Client(wrapping: client).watchPulse(
            Kubepulse_V1_WatchPulseRequest(), metadata: Self.bearer(token), options: options
          ) { response in
            for try await pulse in response.messages { continuation.yield(pulse) }
          }
        }
        continuation.finish(throwing: AgentConnectionError.streamEnded)
      } catch {
        continuation.finish(throwing: error)
      }
    }
    continuation.onTermination = { _ in task.cancel() }
    return stream
  }

  /// Token und Protokollstufe; jeder Aufruf an den Agenten trägt beides.
  static func bearer(_ token: String) -> Metadata {
    ["authorization": "Bearer \(token)", ProtocolLevel.metadataKey: "\(ProtocolLevel.app)"]
  }

  /// Transport mit festem Vertrauensanker (nur Server-CA), voller Prüfung
  /// inklusive Hostname (= Host aus der Adresse) und TLS-1.3-Pflicht.
  static func makeTransport(
    endpoint: AgentEndpoint, serverCA: Data, identity: DeviceIdentity?
  ) throws -> HTTP2ClientTransport.TransportServices {
    // grpc-swift bricht bei unlesbarem DER mit fatalError ab; vorher prüfen.
    guard !serverCA.isEmpty, SecCertificateCreateWithData(nil, serverCA as CFData) != nil else {
      throw AgentConnectionError.invalidCA
    }
    let pin: (inout HTTP2ClientTransport.TransportServices.TLS) -> Void = { tls in
      tls.trustRoots = .certificates([.bytes(Array(serverCA), format: .der)])
      tls.serverCertificateVerification = .fullVerification
      tls.additionalCertificates = identity?.intermediates ?? []
    }
    let security: HTTP2ClientTransport.TransportServices.TransportSecurity
    if let identity {
      let id = identity
      security = .mTLS(identityProvider: { id.identity }, configure: pin)
    } else {
      security = .tls(configure: pin)
    }
    return try HTTP2ClientTransport.TransportServices(
      target: endpoint.target,
      transportSecurity: security,
      config: .defaults { c in
        // SNI und Hostnamen-Prüfung gegen den Host aus der Adresse. IPv6 in
        // Klammern (wie im :authority-Header); ohne erkennt Network.framework
        // das IP-SAN nicht (Test ipv6AddressIsVerifiedAgainstIPSAN).
        c.http2.authority = endpoint.authority
        c.channelDebuggingCallbacks.onCreateTCPConnection = { channel in
          channel.eventLoop.makeCompletedFuture {
            try channel.pipeline.syncOperations.addHandler(RequireTLS13Handler(), position: .first)
          }
        }
      })
  }
}

extension DeviceIdentity {
  init(identity: SecIdentity, intermediates: [SecCertificate]) {
    self.identity = identity
    self.intermediates = intermediates
  }
}

/// Lässt die Verbindung erst weiter, wenn TLS 1.3 ausgehandelt ist.
///
/// Verlässt sich darauf, dass grpc-swift-nio-transport
/// `channelDebuggingCallbacks.onCreateTCPConnection` im Channel-Initializer
/// aufruft, also bevor die Verbindung aktiv wird (Stand 2.13.3). Beim Anheben
/// der Version `swift test --filter tls12OnlyServerIsRejected` erneut laufen
/// lassen; scheitert er, ist die TLS-1.3-Pflicht weg. grpc-swift
/// bietet keine Mindestversion an; Network.framework meldet die Verbindung erst
/// nach dem Handshake als aktiv. Steht vorn in der Pipeline: ohne TLS 1.3 sieht
/// HTTP/2 nie `channelActive`, es geht also kein Byte (und kein Token) hinaus.
final class RequireTLS13Handler: ChannelInboundHandler, RemovableChannelHandler, Sendable {
  typealias InboundIn = NIOAny

  func channelActive(context: ChannelHandlerContext) {
    let metadata = try? context.channel.syncOptions?.getOption(NIOTSChannelOptions.metadata(NWProtocolTLS.definition))
    guard let tls = metadata as? NWProtocolTLS.Metadata,
      sec_protocol_metadata_get_negotiated_tls_protocol_version(tls.securityProtocolMetadata) == .TLSv13
    else {
      context.fireErrorCaught(AgentConnectionError.tlsVersionTooLow)
      context.close(promise: nil)
      return
    }
    context.fireChannelActive()
    context.pipeline.syncOperations.removeHandler(context: context, promise: nil)
  }
}
