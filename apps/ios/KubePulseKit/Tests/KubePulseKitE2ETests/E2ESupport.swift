import Foundation
import KubePulseKit
import Security
import Synchronization

// Hilfen für den Ende-zu-Ende-Test gegen docker-lab und den Dev-Keycloak.
// Nie Passwörter, Tokens, Codes oder Antwortkörper ausgeben: Fehler nennen nur
// den Schritt, HTTP-Status oder OAuth-/gRPC-Codes.

/// Umgebung des Tests, nur aus Variablen `KUBE_PULSE_E2E_*` (wie der Go-E2E).
struct E2EEnvironment: Sendable {
  static let names = [
    "KUBE_PULSE_E2E_ISSUER", "KUBE_PULSE_E2E_PULSE_ADDR", "KUBE_PULSE_E2E_ENROLL_ADDR",
    "KUBE_PULSE_E2E_SERVER_CA", "KUBE_PULSE_E2E_ALICE_PASSWORD", "KUBE_PULSE_E2E_BOB_PASSWORD",
  ]
  /// Öffentlicher Client des Dev-Realms (hack/dev/keycloak).
  static let clientID = "kube-pulse"

  let issuer: URL
  let pulseAddr: String
  let enrollAddr: String
  /// Dev-Server-CA (DER): Vertrauensanker für Keycloak und Agent, nur in diesem Test.
  let serverCADER: Data
  let alicePassword: String
  let bobPassword: String

  /// Alle Variablen gesetzt (nicht leer)?
  static var isConfigured: Bool {
    let env = ProcessInfo.processInfo.environment
    return names.allSatisfy { !(env[$0] ?? "").isEmpty }
  }

  static func load() throws -> E2EEnvironment {
    let env = ProcessInfo.processInfo.environment
    func value(_ name: String) throws -> String {
      guard let v = env[name], !v.isEmpty else { throw E2EError.setup("\(name) not set") }
      return v
    }
    guard let issuer = URL(string: try value("KUBE_PULSE_E2E_ISSUER")), issuer.scheme == "https" else {
      throw E2EError.setup("KUBE_PULSE_E2E_ISSUER must be an https URL")
    }
    let caPath = try value("KUBE_PULSE_E2E_SERVER_CA")
    guard let pem = try? String(contentsOfFile: caPath, encoding: .utf8) else {
      throw E2EError.setup("cannot read KUBE_PULSE_E2E_SERVER_CA")
    }
    return E2EEnvironment(
      issuer: issuer,
      pulseAddr: try value("KUBE_PULSE_E2E_PULSE_ADDR"),
      enrollAddr: try value("KUBE_PULSE_E2E_ENROLL_ADDR"),
      serverCADER: try derFromPEM(pem),
      alicePassword: try value("KUBE_PULSE_E2E_ALICE_PASSWORD"),
      bobPassword: try value("KUBE_PULSE_E2E_BOB_PASSWORD"))
  }

  func cluster() -> ClusterConfig {
    ClusterConfig(
      name: "docker-lab", addr: pulseAddr, enrollAddr: enrollAddr, issuer: issuer,
      clientID: Self.clientID, serverCADER: serverCADER)
  }
}

enum E2EError: Error, CustomStringConvertible {
  case setup(String)
  case login(String)
  case watch(String)

  var description: String {
    switch self {
    case .setup(let s): "setup: \(s)"
    case .login(let s): "login: \(s)"
    case .watch(let s): "watch: \(s)"
    }
  }
}

/// Erstes Zertifikat einer PEM-Datei als DER.
func derFromPEM(_ pem: String) throws -> Data {
  let lines = pem.split(whereSeparator: \.isNewline).map { $0.trimmingCharacters(in: .whitespaces) }
  guard let begin = lines.firstIndex(of: "-----BEGIN CERTIFICATE-----"),
    let end = lines[begin...].firstIndex(of: "-----END CERTIFICATE-----"),
    let der = Data(base64Encoded: lines[(begin + 1)..<end].joined()),
    SecCertificateCreateWithData(nil, der as CFData) != nil
  else { throw E2EError.setup("KUBE_PULSE_E2E_SERVER_CA is not a PEM certificate") }
  return der
}

// MARK: TLS nur für diesen Test

/// Vertraut für https **nur** der Dev-Server-CA (keine System-CAs), mit
/// Hostnamen-Prüfung. Gilt nur für die URLSessions dieses Tests, nie global.
final class PinnedCATrust: NSObject, URLSessionDelegate, Sendable {
  private let anchor: SecCertificate

  init(caDER: Data) throws {
    guard let c = SecCertificateCreateWithData(nil, caDER as CFData) else { throw E2EError.setup("server CA unreadable") }
    anchor = c
  }

  func urlSession(
    _ session: URLSession, didReceive challenge: URLAuthenticationChallenge
  ) async -> (URLSession.AuthChallengeDisposition, URLCredential?) {
    evaluate(challenge)
  }

  func evaluate(_ challenge: URLAuthenticationChallenge) -> (URLSession.AuthChallengeDisposition, URLCredential?) {
    let space = challenge.protectionSpace
    guard space.authenticationMethod == NSURLAuthenticationMethodServerTrust, let trust = space.serverTrust else {
      return (.performDefaultHandling, nil)
    }
    guard SecTrustSetPolicies(trust, SecPolicyCreateSSL(true, space.host as CFString)) == errSecSuccess,
      SecTrustSetAnchorCertificates(trust, [anchor] as CFArray) == errSecSuccess,
      SecTrustSetAnchorCertificatesOnly(trust, true) == errSecSuccess,
      SecTrustEvaluateWithError(trust, nil)
    else { return (.cancelAuthenticationChallenge, nil) }
    return (.useCredential, URLCredential(trust: trust))
  }

  /// Sitzung für `OIDCClient`: wie `OIDCClient.makeSession()` (flüchtig, ohne
  /// Cache/Cookies), nur mit diesem Vertrauensanker. POSTs (Token-Endpunkt)
  /// laufen über `TokenErrorRecorder`, damit ein Fehlschlag die Beschreibung
  /// des Anmeldedienstes zeigt; auch dort nur dieser Anker, keine Weiterleitung.
  func oidcSession() -> URLSession {
    TokenErrorRecorder.install(inner: Self.session(Self.oidcConfiguration(), delegate: NoRedirectPinned(self)))
    let cfg = Self.oidcConfiguration()
    cfg.protocolClasses = [TokenErrorRecorder.self]
    return Self.session(cfg, delegate: self)
  }

  private static func oidcConfiguration() -> URLSessionConfiguration {
    let cfg = URLSessionConfiguration.ephemeral
    cfg.urlCache = nil
    cfg.httpCookieStorage = nil
    cfg.httpShouldSetCookies = false
    cfg.urlCredentialStorage = nil
    cfg.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
    return cfg
  }

  private static func session(_ cfg: URLSessionConfiguration, delegate: any URLSessionDelegate) -> URLSession {
    URLSession(configuration: cfg, delegate: delegate, delegateQueue: nil)
  }

  /// „Browser“ für das Anmeldeformular: flüchtig, mit Cookies im Speicher.
  func browserSession() -> URLSession {
    let cfg = URLSessionConfiguration.ephemeral
    cfg.urlCache = nil
    cfg.urlCredentialStorage = nil
    cfg.httpShouldSetCookies = true
    cfg.httpCookieAcceptPolicy = .always
    cfg.timeoutIntervalForRequest = 20
    return URLSession(configuration: cfg, delegate: self, delegateQueue: nil)
  }
}

/// Wie `PinnedCATrust`, folgt aber keiner Weiterleitung (die 3xx-Antwort
/// geht unverändert an `OIDCClient`, der sie ablehnt).
private final class NoRedirectPinned: NSObject, URLSessionTaskDelegate, Sendable {
  private let trust: PinnedCATrust
  init(_ trust: PinnedCATrust) { self.trust = trust }

  func urlSession(
    _ session: URLSession, didReceive challenge: URLAuthenticationChallenge
  ) async -> (URLSession.AuthChallengeDisposition, URLCredential?) {
    trust.evaluate(challenge)
  }

  func urlSession(
    _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest
  ) async -> URLRequest? { nil }
}

/// Leitet POSTs der OIDC-Sitzung über eine innere (gleich gepinnte) Sitzung
/// und merkt sich bei HTTP >= 400 nur `error` und `error_description` des
/// Anmeldedienstes – nie Tokens oder andere Teile der Antwort. Statischer
/// Zustand: die Suite läuft `.serialized`.
final class TokenErrorRecorder: URLProtocol, @unchecked Sendable {
  // @unchecked: `inFlight` wird nur von start/stopLoading des Ladesystems gesetzt.
  private static let inner = Mutex<URLSession?>(nil)
  private static let last = Mutex<String?>(nil)
  private var inFlight: URLSessionDataTask?

  static func install(inner session: URLSession) { inner.withLock { $0 = session } }
  static func reset() { last.withLock { $0 = nil } }
  /// „error: description“ der letzten abgelehnten Anfrage, falls vorhanden.
  static func take() -> String? { last.withLock { v in defer { v = nil }; return v } }

  override class func canInit(with request: URLRequest) -> Bool { request.httpMethod == "POST" }
  override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

  override func startLoading() {
    guard let session = Self.inner.withLock({ $0 }) else {
      client?.urlProtocol(self, didFailWithError: URLError(.cancelled))
      return
    }
    var req = request
    if req.httpBody == nil, let stream = req.httpBodyStream {
      // Reihenfolge wichtig: httpBodyStream setzen löscht httpBody.
      req.httpBodyStream = nil
      req.httpBody = Self.readAll(stream)
    }
    let t = session.dataTask(with: req) { [weak self] data, response, error in
      guard let self else { return }
      if let error {
        self.client?.urlProtocol(self, didFailWithError: error)
        return
      }
      guard let response else {
        self.client?.urlProtocol(self, didFailWithError: URLError(.badServerResponse))
        return
      }
      if let http = response as? HTTPURLResponse, http.statusCode >= 400, let data {
        Self.record(data)
      }
      self.client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
      if let data { self.client?.urlProtocol(self, didLoad: data) }
      self.client?.urlProtocolDidFinishLoading(self)
    }
    inFlight = t
    t.resume()
  }

  override func stopLoading() { inFlight?.cancel() }

  private static func record(_ data: Data) {
    struct E: Decodable { let error: String; let error_description: String? }
    guard let e = try? JSONDecoder().decode(E.self, from: data) else { return }
    let text = e.error_description.map { "\(e.error): \($0)" } ?? e.error
    last.withLock { $0 = printable(text) }
  }

  private static func readAll(_ stream: InputStream) -> Data {
    stream.open()
    defer { stream.close() }
    var out = Data()
    var buf = [UInt8](repeating: 0, count: 4096)
    while true {  // bis Ende (0) oder Fehler (< 0); hasBytesAvailable ist dafür unzuverlässig
      let n = stream.read(&buf, maxLength: buf.count)
      if n <= 0 { break }
      out.append(buf, count: n)
    }
    return out
  }
}

/// Nur druckbares ASCII, höchstens 200 Zeichen (Text vom Anmeldedienst).
func printable(_ s: String) -> String {
  String(String.UnicodeScalarView(s.unicodeScalars.filter { $0.value >= 0x20 && $0.value <= 0x7E }).prefix(200))
}

// MARK: Anmeldung am Formular (statt ASWebAuthenticationSession)

/// Folgt https-Weiterleitungen; die Weiterleitung auf die Redirect-URI der App
/// (eigenes Schema) wird abgelehnt und nur gemerkt.
private final class CallbackCatcher: NSObject, URLSessionTaskDelegate, Sendable {
  let callback = Mutex<URL?>(nil)

  func urlSession(
    _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest
  ) async -> URLRequest? {
    guard let url = request.url, url.scheme?.lowercased() != "https" else { return request }
    callback.withLock { $0 = url }
    return nil
  }
}

/// Frische Anmeldung mit PKCE und `dpop_jkt` wie die App, aber das Formular
/// wird per HTTP ausgefüllt (wie `formBrowser` in test/e2e/enroll_test.go).
/// Der Code-Tausch läuft über `OIDCClient.exchange` mit DPoP-Nachweis.
func formLogin(client: OIDCClient, browser: URLSession, user: String, password: String) async throws -> Tokens {
  let request = try await client.authorizationRequest(fresh: true)

  let (page, pageResponse) = try await browser.data(from: request.url)
  guard (pageResponse as? HTTPURLResponse)?.statusCode == 200 else {
    throw E2EError.login("login page: HTTP \((pageResponse as? HTTPURLResponse)?.statusCode ?? 0)")
  }
  let html = String(decoding: page, as: UTF8.self)
  guard let match = html.firstMatch(of: /action="([^"]+)"/) else { throw E2EError.login("login form not found") }
  let actionString = String(match.1).replacingOccurrences(of: "&amp;", with: "&")
  guard let action = URL(string: actionString, relativeTo: pageResponse.url)?.absoluteURL, action.scheme == "https"
  else { throw E2EError.login("login form action is not https") }

  var post = URLRequest(url: action)
  post.httpMethod = "POST"
  post.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
  post.httpBody = Data("username=\(formEncode(user))&password=\(formEncode(password))".utf8)
  let catcher = CallbackCatcher()
  let (_, postResponse) = try await browser.data(for: post, delegate: catcher)
  guard let callback = catcher.callback.withLock({ $0 }) else {
    // z. B. falsches Passwort: Keycloak zeigt das Formular erneut (200).
    throw E2EError.login("no redirect to the app (HTTP \((postResponse as? HTTPURLResponse)?.statusCode ?? 0))")
  }
  let code: String
  do {
    code = try client.authorizationCode(from: callback, state: request.state)
  } catch {
    // Fehlerbeschreibung aus der Rückkehr-URL (nie Code oder state).
    let desc = URLComponents(url: callback, resolvingAgainstBaseURL: false)?
      .queryItems?.first { $0.name == "error_description" }?.value
    throw E2EError.login("authorization: \(error)\(desc.map { " - " + printable($0) } ?? "")")
  }
  TokenErrorRecorder.reset()
  do {
    return try await client.exchange(code: code, verifier: request.verifier)
  } catch {
    throw E2EError.login("token endpoint: \(error)\(TokenErrorRecorder.take().map { " - " + $0 } ?? "")")
  }
}

private func formEncode(_ s: String) -> String {
  var allowed = CharacterSet()
  allowed.insert(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
  return s.addingPercentEncoding(withAllowedCharacters: allowed) ?? ""
}

// MARK: Schlüssel und Ablage im Speicher

/// Flüchtige Geräteschlüssel (nicht in der Keychain: das Test-Bundle hat keine
/// Keychain-Berechtigung). Im Simulator bevorzugt Secure Enclave (iOS 27.2
/// bildet sie nach), sonst Software-P-256. Ein Exemplar = ein Gerät.
final class EphemeralKeys: DeviceKeyProvider, @unchecked Sendable {
  // @unchecked: Zugriff nur unter `lock`; SecKey ist unveränderlich.
  private let lock = NSLock()
  private var store: [String: SecKey] = [:]
  private var secureEnclave = false

  /// Wurde ein (nachgebildeter) Secure-Enclave-Schlüssel angelegt?
  var usedSecureEnclave: Bool { lock.lock(); defer { lock.unlock() }; return secureEnclave }

  func createKey(tag: String) throws -> SecKey {
    lock.lock()
    defer { lock.unlock() }
    guard store[tag] == nil else { throw SecureStorageError.keyExists }
    let key: SecKey
    if let se = Self.make(secureEnclave: true) {
      key = se
      secureEnclave = true
    } else if let sw = Self.make(secureEnclave: false) {
      key = sw
    } else {
      throw SecureStorageError.unexpected(errSecInternalError)
    }
    store[tag] = key
    return key
  }

  func key(tag: String) throws -> SecKey? { lock.lock(); defer { lock.unlock() }; return store[tag] }
  func keys(tag: String) throws -> [SecKey] { try key(tag: tag).map { [$0] } ?? [] }
  func deleteKey(tag: String) throws { lock.lock(); store[tag] = nil; lock.unlock() }
  func deleteKeys(tag: String, keeping keep: SecKey) throws {}
  func promoteKey(from pendingTag: String, to tag: String) throws { throw SecureStorageError.keyNotFound }

  private static func make(secureEnclave: Bool) -> SecKey? {
    var attrs: [String: Any] = [
      kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom,
      kSecAttrKeySizeInBits as String: 256,
      kSecPrivateKeyAttrs as String: [kSecAttrIsPermanent as String: false],
    ]
    if secureEnclave { attrs[kSecAttrTokenID as String] = kSecAttrTokenIDSecureEnclave }
    var err: Unmanaged<CFError>?
    let key = SecKeyCreateRandomKey(attrs as CFDictionary, &err)
    err?.release()
    return key
  }
}

actor MemoryStorage: TokenStorage {
  private var items: [String: Data] = [:]
  func save(_ data: Data, account: String) { items[account] = data }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

// MARK: Warten

/// Ergebnis von `operation` oder Fehler nach `limit`.
func within<T: Sendable>(
  _ limit: Duration, _ what: String, _ operation: @escaping @Sendable () async throws -> T
) async throws -> T {
  try await withThrowingTaskGroup(of: T.self) { group in
    group.addTask { try await operation() }
    group.addTask {
      try await Task.sleep(for: limit)
      throw E2EError.watch("\(what): no result within \(limit)")
    }
    defer { group.cancelAll() }
    guard let first = try await group.next() else { throw E2EError.watch("\(what): no result") }
    return first
  }
}
