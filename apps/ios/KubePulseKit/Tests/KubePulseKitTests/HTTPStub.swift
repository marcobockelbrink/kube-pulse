import Foundation
import Synchronization

/// Beantwortet HTTP-Anfragen im Test ohne Netz. Jede Sitzung bekommt eine
/// eigene ID (Header `X-Stub-ID`), damit parallel laufende Tests sich nicht
/// in die Quere kommen.
final class HTTPStub: Sendable {
  struct Request: Sendable {
    let method: String
    let url: URL
    let form: [String: String]
    var headers: [String: String] = [:]
    /// Roher Körper der Anfrage (z. B. multipart).
    var body = Data()

    func header(_ name: String) -> String? {
      headers.first { $0.key.caseInsensitiveCompare(name) == .orderedSame }?.value
    }
  }

  struct Response: Sendable {
    var status: Int = 200
    var json: String = "{}"
    /// Statt einer Antwort einen Netzfehler liefern.
    var networkError: URLError.Code?
    /// Antwort erst nach dieser Zeit schicken (Nebenläufigkeit sichtbar machen).
    var delay: Duration = .zero
    /// Weiterleitung (3xx) an diese Adresse; der Körper wird mitgeschickt (wie bei 307/308).
    var location: String?
    /// Zusätzliche Antwort-Header (z. B. `DPoP-Nonce`).
    var headers: [String: String] = [:]
  }

  typealias Handler = @Sendable (Request) -> Response

  let id = UUID().uuidString
  private let handler: Handler
  private let log = Mutex<[Request]>([])

  init(_ handler: @escaping Handler) {
    self.handler = handler
    StubProtocol.register(self)
  }

  deinit { StubProtocol.unregister(id) }

  var session: URLSession {
    let cfg = URLSessionConfiguration.ephemeral
    cfg.protocolClasses = [StubProtocol.self]
    cfg.httpAdditionalHeaders = ["X-Stub-ID": id]
    return URLSession(configuration: cfg)
  }

  var requests: [Request] { log.withLock { $0 } }

  func requests(to path: String) -> [Request] { requests.filter { $0.url.path == path } }

  fileprivate func handle(_ r: Request) -> Response {
    log.withLock { $0.append(r) }
    return handler(r)
  }
}

final class StubProtocol: URLProtocol, @unchecked Sendable {
  private static let stubs = Mutex<[String: HTTPStub]>([:])

  static func register(_ s: HTTPStub) { stubs.withLock { $0[s.id] = s } }
  static func unregister(_ id: String) { _ = stubs.withLock { $0.removeValue(forKey: id) } }

  override class func canInit(with request: URLRequest) -> Bool {
    request.value(forHTTPHeaderField: "X-Stub-ID") != nil
  }

  override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

  override func startLoading() {
    let id = request.value(forHTTPHeaderField: "X-Stub-ID") ?? ""
    guard let stub = Self.stubs.withLock({ $0[id] }), let url = request.url else {
      client?.urlProtocol(self, didFailWithError: URLError(.unsupportedURL))
      return
    }
    let body = Self.body(of: request)
    // Nur URL-kodierte Körper als Formular lesen (multipart würde URLComponents sprengen).
    // JSON ebenfalls nicht (URLComponents bricht bei `{` hart ab).
    let type = request.value(forHTTPHeaderField: "Content-Type") ?? ""
    let notForm = type.hasPrefix("multipart/") || type.hasPrefix("application/json")
    let req = HTTPStub.Request(
      method: request.httpMethod ?? "GET", url: url, form: notForm ? [:] : Self.form(body), headers: request.allHTTPHeaderFields ?? [:],
      body: body)
    let resp = stub.handle(req)
    // `client` wird genau einmal von dieser Queue aus bedient, nachdem
    // startLoading zurückgekehrt ist.
    let proto = self
    let seconds = Double(resp.delay.components.seconds)
      + Double(resp.delay.components.attoseconds) / 1e18
    DispatchQueue.global().asyncAfter(deadline: .now() + seconds) {
      proto.deliver(resp, url: url, body: body)
    }
  }

  private func deliver(_ resp: HTTPStub.Response, url: URL, body: Data) {
    if let code = resp.networkError {
      client?.urlProtocol(self, didFailWithError: URLError(code))
      return
    }
    var headers = ["Content-Type": "application/json"]
    if let loc = resp.location { headers["Location"] = loc }
    headers.merge(resp.headers) { _, new in new }
    let http = HTTPURLResponse(
      url: url, statusCode: resp.status, httpVersion: "HTTP/1.1", headerFields: headers)!
    if let loc = resp.location, let target = URL(string: loc) {
      var next = request
      next.url = target
      next.httpBody = body
      client?.urlProtocol(self, wasRedirectedTo: next, redirectResponse: http)
    }
    client?.urlProtocol(self, didReceive: http, cacheStoragePolicy: .notAllowed)
    client?.urlProtocol(self, didLoad: Data(resp.json.utf8))
    client?.urlProtocolDidFinishLoading(self)
  }

  override func stopLoading() {}

  private static func body(of r: URLRequest) -> Data {
    if let b = r.httpBody { return b }
    guard let s = r.httpBodyStream else { return Data() }
    s.open()
    defer { s.close() }
    var out = Data()
    var buf = [UInt8](repeating: 0, count: 4096)
    while s.hasBytesAvailable {
      let n = s.read(&buf, maxLength: buf.count)
      if n <= 0 { break }
      out.append(buf, count: n)
    }
    return out
  }

  private static func form(_ body: Data) -> [String: String] {
    var c = URLComponents()
    c.percentEncodedQuery = String(decoding: body, as: UTF8.self)
    var out: [String: String] = [:]
    for item in c.queryItems ?? [] { out[item.name] = item.value ?? "" }
    return out
  }
}

/// Veränderlicher Zustand für Stubs (Mutex lässt sich nicht in Closures fangen).
final class Locked<T: Sendable>: Sendable {
  private let m: Mutex<T>
  init(_ v: T) { m = Mutex(v) }
  func with<R: Sendable>(_ f: (inout T) -> R) -> R { m.withLock { f(&$0) } }
}

/// Testuhr, die sich vorstellen lässt.
final class TestClock: Sendable {
  private let value: Mutex<Date>
  init(_ start: Date = Date(timeIntervalSince1970: 1_800_000_000)) { value = Mutex(start) }
  var now: Date { value.withLock { $0 } }
  func advance(_ seconds: TimeInterval) { value.withLock { $0 += seconds } }
  var closure: @Sendable () -> Date { { [self] in now } }
}

/// Discovery-Dokument wie vom Dev-Keycloak, Endpunkte unter dem Issuer.
func discoveryJSON(
  issuer: String, authorization: String? = nil, token: String? = nil,
  revocation: String?? = .some(nil)
) -> String {
  let auth = authorization ?? issuer + "/protocol/openid-connect/auth"
  let tok = token ?? issuer + "/protocol/openid-connect/token"
  var doc = """
    {"issuer":"\(issuer)","authorization_endpoint":"\(auth)","token_endpoint":"\(tok)",
    "code_challenge_methods_supported":["plain","S256"]
    """
  switch revocation {
  case .none: break  // kein Revoke-Endpunkt
  case .some(.none): doc += #","revocation_endpoint":"\#(issuer)/protocol/openid-connect/revoke""#
  case .some(.some(let r)): doc += #","revocation_endpoint":"\#(r)""#
  }
  return doc + "}"
}

let testIssuer = URL(string: "https://idp.example.test:8443/realms/kube-pulse")!
let discoveryPath = "/realms/kube-pulse/.well-known/openid-configuration"
let tokenPath = "/realms/kube-pulse/protocol/openid-connect/token"
let revokePath = "/realms/kube-pulse/protocol/openid-connect/revoke"

/// Token-Antwort; standardmäßig DPoP-gebunden (`token_type: DPoP`).
func tokenJSON(access: String, refresh: String?, expiresIn: Int = 300, type: String = "DPoP") -> String {
  var s = #"{"access_token":"\#(access)","token_type":"\#(type)","expires_in":\#(expiresIn),"id_token":"idt""#
  if let refresh { s += #","refresh_token":"\#(refresh)""# }
  return s + "}"
}
