import CryptoKit
import Foundation

/// Schalter je Cluster: wofür das Gerät eine Mitteilung bekommt.
public struct PushSwitches: Codable, Equatable, Sendable {
  public var red: Bool
  public var yellow: Bool
  public var green: Bool
  public var details: Bool

  public init(red: Bool, yellow: Bool, green: Bool, details: Bool) {
    self.red = red
    self.yellow = yellow
    self.green = green
    self.details = details
  }

  /// Mindestens ein Status-Schalter an (Details allein melden nichts).
  public var anyOn: Bool { red || yellow || green }

  public static let off = PushSwitches(red: false, yellow: false, green: false, details: false)
  /// Voreinstellung für neue Cluster: nur Rot.
  public static let defaultNew = PushSwitches(red: true, yellow: false, green: false, details: false)
}

/// Was die App vom Agenten (`GetPushConfig`) für den Relay braucht; geprüft.
public struct PushClusterConfig: Codable, Equatable, Sendable {
  /// `https`, ohne Query, Fragment und abschließenden Schrägstrich.
  public let relayURL: URL
  public let clusterID: String
  public let subscribeKey: Data
  public let detailKey: Data

  public init(_ p: Kubepulse_V1_PushConfig) throws(PushError) {
    guard var c = URLComponents(string: p.relayURL), c.scheme?.lowercased() == "https", let host = c.host, !host.isEmpty,
      c.user == nil, c.password == nil
    else { throw .invalidConfig }
    c.query = nil
    c.fragment = nil
    while c.path.hasSuffix("/") { c.path.removeLast() }
    guard let url = c.url, PushNotice.isClusterID(p.clusterID), p.subscribeKey.count == 32, p.detailKey.count == 32 else {
      throw .invalidConfig
    }
    relayURL = url
    clusterID = p.clusterID
    subscribeKey = p.subscribeKey
    detailKey = p.detailKey
  }
}

/// Fehler beim Relay, grob nach dem, was die App daraus macht.
public enum PushError: Error, Equatable, Sendable {
  case offline, unauthorized, tooManyDevices, rateLimited, unavailable, server, invalidConfig, unknownCluster
}

/// Unterschrift wie `docs/relay.md`: Hex(HMAC-SHA256(key, METHOD\nPATH\nTS\nHex(SHA-256(body)))).
public enum RelaySignature {
  public static func sign(key: Data, method: String, path: String, timestamp: Int64, body: Data) -> String {
    let bodyHash = hex(Data(SHA256.hash(data: body)))
    let msg = Data("\(method)\n\(path)\n\(timestamp)\n\(bodyHash)".utf8)
    return hex(Data(HMAC<SHA256>.authenticationCode(for: msg, using: SymmetricKey(data: key))))
  }

  static func hex(_ d: Data) -> String { d.map { String(format: "%02x", $0) }.joined() }
}

/// An- und Abmeldung eines Geräts beim Relay, unterschrieben mit `subscribe_key`.
public struct RelayClient: Sendable {
  static let maxResponse = 64 * 1024

  private let session: URLSession
  private let now: @Sendable () -> Date

  public init(session: URLSession = .shared, now: @escaping @Sendable () -> Date = { Date() }) {
    self.session = session
    self.now = now
  }

  public func subscribe(_ c: PushClusterConfig, deviceID: String, apnsToken: String, switches: PushSwitches) async throws(PushError) {
    guard Self.isTokenHex(apnsToken) else { throw .invalidConfig }
    // Feste Reihenfolge (die Unterschrift gilt über die Bytes).
    let body = #"{"platform":"ios","token":"\#(apnsToken)","environment":"production","red":\#(switches.red),"yellow":\#(switches.yellow),"green":\#(switches.green),"details":\#(switches.details)}"#
    try await call(c, deviceID: deviceID, method: "PUT", body: Data(body.utf8))
  }

  public func unsubscribe(_ c: PushClusterConfig, deviceID: String) async throws(PushError) {
    try await call(c, deviceID: deviceID, method: "DELETE", body: Data())
  }

  public static func isTokenHex(_ s: String) -> Bool {
    (64...200).contains(s.utf8.count) && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
  }

  private func call(_ c: PushClusterConfig, deviceID: String, method: String, body: Data) async throws(PushError) {
    guard PushNotice.isClusterID(deviceID) else { throw .invalidConfig }
    var comps = URLComponents(url: c.relayURL, resolvingAgainstBaseURL: false)
    comps?.path += "/v1/subscriptions/\(c.clusterID)/\(deviceID)"
    guard let comps, let url = comps.url else { throw .invalidConfig }
    let ts = Int64(now().timeIntervalSince1970)
    var req = URLRequest(url: url)
    req.httpMethod = method
    req.timeoutInterval = 20
    if method == "PUT" {
      req.httpBody = body
      req.setValue("application/json", forHTTPHeaderField: "Content-Type")
    }
    req.setValue(String(ts), forHTTPHeaderField: "KP-Timestamp")
    req.setValue(
      RelaySignature.sign(key: c.subscribeKey, method: method, path: comps.percentEncodedPath, timestamp: ts, body: body),
      forHTTPHeaderField: "KP-Signature")

    let status: Int
    let text: Data
    do {
      let (bytes, resp) = try await session.bytes(for: req, delegate: NoRedirect.shared)
      guard let http = resp as? HTTPURLResponse else { throw PushError.server }
      status = http.statusCode
      var buf = Data()
      for try await b in bytes {
        buf.append(b)
        if buf.count > Self.maxResponse { break }
      }
      text = (buf.count > Self.maxResponse || (300...399).contains(status)) ? Data() : buf
    } catch let e as PushError {
      throw e
    } catch {
      throw .offline
    }
    try Self.map(status: status, body: text)
  }

  static func map(status: Int, body: Data) throws(PushError) {
    let code = ((try? JSONSerialization.jsonObject(with: body)) as? [String: Any])?["error"] as? String
    switch (status, code) {
    case (200, _), (409, "replayed"): return
    case (409, "too_many_devices"): throw .tooManyDevices
    case (401, _): throw .unauthorized
    case (429, _): throw .rateLimited
    // Relay kennt den Cluster nicht (noch nie gemeldet oder vergessen): beim Abmelden heißt das „schon weg“.
    case (404, "unknown_cluster"): throw .unknownCluster
    case (502, _), (503, _), (504, _): throw .unavailable
    default: throw .server
    }
  }
}

/// Unterschriebene Anfragen nie an eine andere Adresse weitergeben.
private final class NoRedirect: NSObject, URLSessionTaskDelegate, Sendable {
  static let shared = NoRedirect()

  func urlSession(
    _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest
  ) async -> URLRequest? { nil }
}
