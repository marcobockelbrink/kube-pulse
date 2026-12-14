import CryptoKit
import Foundation
import Security

/// Fehler bei Anmeldung, Erneuerung und Abmeldung. Enthält nie Tokens, Codes,
/// Verifier oder `state`, höchstens den OAuth-Fehlercode des Anmeldedienstes.
public enum OIDCError: Error, Equatable, Sendable {
  /// Issuer oder ein Endpunkt ist keine https-URL (oder eine Weiterleitung
  /// führte weg von https).
  case insecureURL
  /// `issuer` im Discovery-Dokument weicht vom eingerichteten Issuer ab.
  case issuerMismatch
  /// Discovery-Dokument unlesbar, unvollständig oder ohne PKCE S256.
  case invalidDiscovery
  /// Rückkehr-URL gehört nicht zu unserer Redirect-URI oder ist unvollständig.
  case invalidCallback
  /// `state` der Rückkehr passt nicht zur Anfrage.
  case stateMismatch
  /// Der Anmeldedienst hat die Anmeldung abgelehnt (OAuth-Fehlercode).
  case authorizationFailed(String)
  /// Code oder Refresh-Token ungültig/abgelaufen (`invalid_grant`).
  case invalidGrant
  /// Anderer OAuth-Fehler des Token-Endpunkts (Fehlercode).
  case tokenEndpoint(String)
  /// Der Anmeldedienst wollte weiterleiten (3xx); Token-Anfragen folgen nie.
  case redirectNotAllowed
  /// Unerwarteter HTTP-Status ohne OAuth-Fehler.
  case httpStatus(Int)
  /// Antwort des Anmeldedienstes unlesbar oder unvollständig.
  case invalidResponse
  /// Netz nicht erreichbar, Zeitüberschreitung usw.; Tokens bleiben erhalten.
  case network(URLError.Code)
  /// Der Anmeldedienst bietet keinen Widerruf an.
  case revocationUnsupported
  /// Keine (gültige) Sitzung für diesen Issuer: neu anmelden.
  case loginRequired
  /// Zufallsquelle des Systems lieferte keine Bytes.
  case randomUnavailable
  /// Der Anmeldedienst hat ein nicht an den Geräteschlüssel gebundenes Token
  /// geliefert (`token_type` nicht `DPoP`), ohne dass der Nutzer dem für
  /// diesen Issuer zugestimmt hat – oder eine gebundene Sitzung würde
  /// ungebunden (nie stilles Herabstufen).
  case notSenderConstrained

  /// Später erneut versuchen sinnvoll (Netz, Überlast); die Sitzung bleibt.
  public var isRetryable: Bool {
    switch self {
    case .network: true
    case .httpStatus(let s): s == 429 || (500...599).contains(s)
    default: false
    }
  }
}

/// Tokens eines Anmeldedienstes. `description` verrät keine Token-Inhalte.
public struct Tokens: Codable, Equatable, Sendable, CustomStringConvertible, CustomDebugStringConvertible,
  CustomReflectable
{
  public var accessToken: String
  public var refreshToken: String?
  /// Nicht geprüft (das macht der Agent), nicht protokollieren.
  public var idToken: String?
  public var expiresAt: Date
  /// `token_type: DPoP`: an den Geräteschlüssel gebunden (`cnf.jkt`).
  public var isBound: Bool

  public init(accessToken: String, refreshToken: String?, idToken: String?, isBound: Bool = false, expiresAt: Date) {
    self.accessToken = accessToken
    self.refreshToken = refreshToken
    self.idToken = idToken
    self.isBound = isBound
    self.expiresAt = expiresAt
  }

  public var description: String {
    "Tokens(access: <redacted>, refresh: \(refreshToken == nil ? "none" : "<redacted>"), bound: \(isBound), expiresAt: \(expiresAt))"
  }
  public var debugDescription: String { description }
  public var customMirror: Mirror { Mirror(self, children: ["expiresAt": expiresAt, "isBound": isBound]) }
}

/// OIDC Authorization Code + PKCE (S256) für einen Public Client, wie das CLI
/// (`internal/cli/login.go`). Das Anzeigen der Anmeldeseite
/// (`ASWebAuthenticationSession`) gehört zur App.
///
/// DPoP (RFC 9449): Mit `dpop` trägt die Autorisierungs-URL `dpop_jkt`, und
/// Code-Tausch, Erneuerung und Widerruf schicken einen Nachweis im Header
/// `DPoP` (nur diese POSTs, nicht Discovery). Verlangt der Dienst eine Nonce
/// (400/401 mit `DPoP-Nonce`), wird genau einmal mit Nonce wiederholt.
/// Tokens müssen `token_type: DPoP` haben; sonst `.notSenderConstrained`,
/// außer `allowUnbound` (ausdrückliche Zustimmung je Issuer).
public struct OIDCClient: Sendable {
  public static let defaultRedirectURI = URL(string: "io.github.marcobockelbrink.kubepulse:/oauth/callback")!
  static let scope = "openid profile offline_access"

  public let issuer: URL
  public let clientID: String
  public let redirectURI: URL
  /// Signiert DPoP-Nachweise mit dem Schlüssel dieses Issuers.
  public private(set) var dpop: DPoPSigner?
  /// Ungebundene Tokens (`Bearer`) annehmen; nur nach Zustimmung je Issuer.
  public private(set) var allowUnbound: Bool
  private let session: URLSession
  private let now: @Sendable () -> Date

  /// - Parameters:
  ///   - session: in Produktion `OIDCClient.makeSession()` (Standard); eigene
  ///     Sitzungen nur für Tests.
  ///   - dpop: Signierer des Issuer-Schlüssels; in der App immer gesetzt.
  ///   - allowUnbound: ungebundene Tokens annehmen (s. o.).
  public init(
    issuer: URL, clientID: String, session: URLSession = OIDCClient.makeSession(),
    redirectURI: URL = OIDCClient.defaultRedirectURI,
    dpop: DPoPSigner? = nil, allowUnbound: Bool = false,
    now: @escaping @Sendable () -> Date = { Date() }
  ) {
    self.issuer = issuer
    self.clientID = clientID
    self.session = session
    self.redirectURI = redirectURI
    self.dpop = dpop
    self.allowUnbound = allowUnbound
    self.now = now
  }

  /// Derselbe Client mit anderem Signierer und anderer Regel für ungebundene Tokens.
  public func with(dpop: DPoPSigner?, allowUnbound: Bool) -> OIDCClient {
    var c = self
    c.dpop = dpop
    c.allowUnbound = allowUnbound
    return c
  }

  /// Sitzung für Anmeldung und Tokens: flüchtig, ohne Cache, Cookies und
  /// gespeicherte Zugangsdaten. In der App immer diese verwenden.
  public static func makeSession() -> URLSession {
    let cfg = URLSessionConfiguration.ephemeral
    cfg.urlCache = nil
    cfg.httpCookieStorage = nil
    cfg.httpShouldSetCookies = false
    cfg.urlCredentialStorage = nil
    cfg.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
    return URLSession(configuration: cfg)
  }

  // MARK: Anmeldung

  /// Baut die Autorisierungs-URL. `verifier` und `state` bis zur Rückkehr
  /// nur im Speicher halten. `fresh` erzwingt eine neue Anmeldung
  /// (`prompt=login`, `max_age=0`), nötig für die Geräte-Registrierung.
  public func authorizationRequest(fresh: Bool) async throws -> (url: URL, verifier: String, state: String) {
    let d = try await discover()
    let verifier = try Self.randomToken()
    let state = try Self.randomToken()
    let challenge = Self.base64URL(Data(SHA256.hash(data: Data(verifier.utf8))))
    guard var c = URLComponents(url: d.authorization, resolvingAgainstBaseURL: false) else {
      throw OIDCError.invalidDiscovery
    }
    var items = c.queryItems ?? []
    items.append(contentsOf: [
      URLQueryItem(name: "response_type", value: "code"),
      URLQueryItem(name: "client_id", value: clientID),
      URLQueryItem(name: "redirect_uri", value: redirectURI.absoluteString),
      URLQueryItem(name: "scope", value: Self.scope),
      URLQueryItem(name: "state", value: state),
      URLQueryItem(name: "code_challenge", value: challenge),
      URLQueryItem(name: "code_challenge_method", value: "S256"),
    ])
    if fresh {
      items.append(URLQueryItem(name: "prompt", value: "login"))
      items.append(URLQueryItem(name: "max_age", value: "0"))
    }
    // bindet schon den Code an den Geräteschlüssel (RFC 9449 §10)
    if let dpop { items.append(URLQueryItem(name: "dpop_jkt", value: dpop.jkt)) }
    c.queryItems = items
    guard let url = c.url, url.scheme == "https", url.host?.isEmpty == false else {
      throw OIDCError.insecureURL
    }
    return (url, verifier, state)
  }

  /// Prüft die Rückkehr-URL (Schema, Pfad, `state`) und liefert den Code.
  public func authorizationCode(from callback: URL, state: String) throws -> String {
    guard callback.scheme?.lowercased() == redirectURI.scheme?.lowercased(),
      (callback.host ?? "").isEmpty, (redirectURI.host ?? "").isEmpty,
      callback.path == redirectURI.path,
      let c = URLComponents(url: callback, resolvingAgainstBaseURL: false)
    else { throw OIDCError.invalidCallback }
    let items = c.queryItems ?? []
    func single(_ name: String) -> String?? {
      let v = items.filter { $0.name == name }
      if v.isEmpty { return .some(nil) }
      return v.count == 1 ? .some(v[0].value ?? "") : .none  // .none: mehrfach
    }
    guard case .some(let got?) = single("state"), !got.isEmpty, !state.isEmpty,
      Self.constantTimeEqual(got, state)
    else { throw OIDCError.stateMismatch }
    if case .some(let err?) = single("error") {
      throw OIDCError.authorizationFailed(Self.oauthCode(err))
    }
    guard case .some(let code?) = single("code"), !code.isEmpty else { throw OIDCError.invalidCallback }
    return code
  }

  /// Tauscht den Code gegen Tokens (mit PKCE-Verifier).
  public func exchange(code: String, verifier: String) async throws -> Tokens {
    let d = try await discover()
    return try await tokenRequest(d.token, [
      ("grant_type", "authorization_code"),
      ("code", code),
      ("code_verifier", verifier),
      ("redirect_uri", redirectURI.absoluteString),
      ("client_id", clientID),
    ])
  }

  /// Erneuert mit dem Refresh-Token. Bei Rotation ist das alte danach ungültig;
  /// liefert der Dienst kein neues, bleibt das bisherige gültig (RFC 6749 §6).
  public func refresh(_ refreshToken: String) async throws -> Tokens {
    let d = try await discover()
    var t = try await tokenRequest(d.token, [
      ("grant_type", "refresh_token"),
      ("refresh_token", refreshToken),
      ("client_id", clientID),
    ])
    if t.refreshToken == nil { t.refreshToken = refreshToken }
    return t
  }

  /// Widerruft das Refresh-Token beim Anmeldedienst (RFC 7009).
  public func revoke(_ refreshToken: String) async throws {
    let d = try await discover()
    guard let endpoint = d.revocation else { throw OIDCError.revocationUnsupported }
    let (data, status) = try await post(endpoint, [
      ("token", refreshToken),
      ("token_type_hint", "refresh_token"),
      ("client_id", clientID),
    ])
    guard status == 200 else { throw Self.oauthError(data, status: status) }
  }

  // MARK: Discovery

  struct Discovery: Sendable {
    let authorization: URL
    let token: URL
    let revocation: URL?
  }

  private struct DiscoveryDocument: Decodable {
    let issuer: String
    let authorization_endpoint: String
    let token_endpoint: String
    let revocation_endpoint: String?
    let code_challenge_methods_supported: [String]?
  }

  func discover() async throws -> Discovery {
    guard Self.isHTTPS(issuer) else { throw OIDCError.insecureURL }
    var base = issuer.absoluteString
    while base.hasSuffix("/") { base.removeLast() }
    guard let url = URL(string: base + "/.well-known/openid-configuration") else { throw OIDCError.insecureURL }
    var req = URLRequest(url: url)
    req.setValue("application/json", forHTTPHeaderField: "Accept")
    let (data, status) = try await send(req)
    guard status == 200 else { throw OIDCError.httpStatus(status) }
    guard let doc = try? JSONDecoder().decode(DiscoveryDocument.self, from: data) else {
      throw OIDCError.invalidDiscovery
    }
    guard doc.issuer == issuer.absoluteString else { throw OIDCError.issuerMismatch }
    if let methods = doc.code_challenge_methods_supported, !methods.contains("S256") {
      throw OIDCError.invalidDiscovery
    }
    let auth = try Self.httpsURL(doc.authorization_endpoint)
    let token = try Self.httpsURL(doc.token_endpoint)
    let revoke = try doc.revocation_endpoint.map(Self.httpsURL)
    return Discovery(authorization: auth, token: token, revocation: revoke)
  }

  // MARK: HTTP

  private struct TokenResponse: Decodable {
    let access_token: String
    let token_type: String?
    let expires_in: Double?
    let refresh_token: String?
    let id_token: String?
  }

  private func tokenRequest(_ endpoint: URL, _ form: [(String, String)]) async throws -> Tokens {
    let (data, status) = try await post(endpoint, form)
    guard status == 200 else { throw Self.oauthError(data, status: status) }
    guard let r = try? JSONDecoder().decode(TokenResponse.self, from: data), !r.access_token.isEmpty,
      let expiresIn = r.expires_in, expiresIn.isFinite, expiresIn > 0
    else { throw OIDCError.invalidResponse }
    let bound: Bool
    switch r.token_type?.lowercased() {
    case "dpop": bound = true
    case "bearer", nil: bound = false
    default: throw OIDCError.invalidResponse
    }
    if !bound && !allowUnbound { throw OIDCError.notSenderConstrained }
    // höchstens einen Tag ansetzen, falls der Dienst Unsinn liefert
    let lifetime = min(expiresIn, 86_400)
    return Tokens(
      accessToken: r.access_token,
      refreshToken: r.refresh_token.flatMap { $0.isEmpty ? nil : $0 },
      idToken: r.id_token,
      isBound: bound,
      expiresAt: now().addingTimeInterval(lifetime))
  }

  private func post(_ endpoint: URL, _ form: [(String, String)]) async throws -> (Data, Int) {
    var req = URLRequest(url: endpoint)
    req.httpMethod = "POST"
    req.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
    req.setValue("application/json", forHTTPHeaderField: "Accept")
    req.httpBody = Data(form.map { "\(Self.formEncode($0))=\(Self.formEncode($1))" }.joined(separator: "&").utf8)
    guard let dpop else { return try await send(req) }
    req.setValue(try dpop.proof(method: "POST", url: endpoint, nonce: nil), forHTTPHeaderField: "DPoP")
    let (data, http) = try await sendHTTP(req)
    // Nonce verlangt (OAuth-Fehler `use_dpop_nonce` + Header `DPoP-Nonce`):
    // genau einmal mit Nonce wiederholen; andere Fehler nie.
    guard http.statusCode == 400 || http.statusCode == 401, Self.oauthErrorCode(data) == "use_dpop_nonce",
      let nonce = http.value(forHTTPHeaderField: "DPoP-Nonce"), Self.isValidNonce(nonce)
    else { return (data, http.statusCode) }
    req.setValue(try dpop.proof(method: "POST", url: endpoint, nonce: nonce), forHTTPHeaderField: "DPoP")
    return try await send(req)
  }

  /// RFC 9449 §8.1: `nonce = 1*NQCHAR` (sichtbares ASCII ohne `"` und `\`); begrenzt.
  static func isValidNonce(_ s: String) -> Bool {
    !s.isEmpty && s.utf8.count <= 512
      && s.unicodeScalars.allSatisfy { $0.value >= 0x21 && $0.value <= 0x7E && $0 != "\"" && $0 != "\\" }
  }

  private func send(_ req: URLRequest) async throws -> (Data, Int) {
    let (data, http) = try await sendHTTP(req)
    return (data, http.statusCode)
  }

  private func sendHTTP(_ req: URLRequest) async throws -> (Data, HTTPURLResponse) {
    var req = req
    req.cachePolicy = .reloadIgnoringLocalAndRemoteCacheData
    req.httpShouldHandleCookies = false
    let data: Data
    let response: URLResponse
    do {
      // Nie weiterleiten: bei 307/308 ginge der Körper (Code, Verifier,
      // Refresh-Token) sonst an das Ziel der Weiterleitung.
      (data, response) = try await session.data(for: req, delegate: NoRedirects.shared)
    } catch let e as URLError {
      throw OIDCError.network(e.code)
    }
    guard let http = response as? HTTPURLResponse else { throw OIDCError.invalidResponse }
    if (300...399).contains(http.statusCode) { throw OIDCError.redirectNotAllowed }
    // Eine Weiterleitung darf nicht von https wegführen.
    guard let final = http.url, Self.isHTTPS(final) else { throw OIDCError.insecureURL }
    return (data, http)
  }

  /// OAuth-Fehlercode (`error`) aus einer JSON-Antwort, sonst `nil`.
  static func oauthErrorCode(_ data: Data) -> String? {
    struct E: Decodable { let error: String }
    return (try? JSONDecoder().decode(E.self, from: data))?.error
  }

  private static func oauthError(_ data: Data, status: Int) -> OIDCError {
    struct E: Decodable { let error: String }
    guard let e = try? JSONDecoder().decode(E.self, from: data) else { return .httpStatus(status) }
    if e.error == "invalid_grant" { return .invalidGrant }
    return .tokenEndpoint(oauthCode(e.error))
  }

  /// OAuth-Fehlercodes sind kurze ASCII-Wörter; alles andere nicht weiterreichen.
  static func oauthCode(_ s: String) -> String {
    let ok = !s.isEmpty && s.count <= 64
      && s.unicodeScalars.allSatisfy { ($0 >= "a" && $0 <= "z") || ($0 >= "A" && $0 <= "Z") || $0 == "_" }
    return ok ? s : "unknown"
  }

  // MARK: Hilfen

  static func isHTTPS(_ url: URL) -> Bool {
    url.scheme?.lowercased() == "https" && url.host?.isEmpty == false
  }

  private static func httpsURL(_ s: String) throws -> URL {
    guard let u = URL(string: s) else { throw OIDCError.invalidDiscovery }
    guard isHTTPS(u) else { throw OIDCError.insecureURL }
    return u
  }

  /// 32 Bytes aus der System-Zufallsquelle, base64url ohne Padding (43 Zeichen).
  static func randomToken() throws -> String {
    var bytes = [UInt8](repeating: 0, count: 32)
    guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else {
      throw OIDCError.randomUnavailable
    }
    return base64URL(Data(bytes))
  }

  static func base64URL(_ d: Data) -> String {
    d.base64EncodedString()
      .replacingOccurrences(of: "+", with: "-")
      .replacingOccurrences(of: "/", with: "_")
      .replacingOccurrences(of: "=", with: "")
  }

  private static let formAllowed: CharacterSet = {
    var s = CharacterSet()
    s.insert(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
    return s
  }()

  static func formEncode(_ s: String) -> String {
    s.addingPercentEncoding(withAllowedCharacters: formAllowed) ?? ""
  }

  private static func constantTimeEqual(_ a: String, _ b: String) -> Bool {
    let x = Array(a.utf8), y = Array(b.utf8)
    guard x.count == y.count else { return false }
    var diff: UInt8 = 0
    for i in x.indices { diff |= x[i] ^ y[i] }
    return diff == 0
  }
}

/// Lehnt jede HTTP-Weiterleitung ab; die 3xx-Antwort wird dann zum Ergebnis.
private final class NoRedirects: NSObject, URLSessionTaskDelegate, Sendable {
  static let shared = NoRedirects()

  func urlSession(
    _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest
  ) async -> URLRequest? { nil }
}
