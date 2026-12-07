import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

private func query(_ url: URL) -> [String: String] {
  var out: [String: String] = [:]
  for i in URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? [] {
    out[i.name] = i.value ?? ""
  }
  return out
}

private func b64url(_ d: some DataProtocol) -> String {
  Data(d).base64EncodedString()
    .replacingOccurrences(of: "+", with: "-")
    .replacingOccurrences(of: "/", with: "_")
    .replacingOccurrences(of: "=", with: "")
}

/// Stub mit gültigem Discovery-Dokument; Token-Antworten aus `token`.
private func keycloakStub(
  discovery: String = discoveryJSON(issuer: testIssuer.absoluteString),
  token: @escaping @Sendable (HTTPStub.Request) -> HTTPStub.Response = { _ in .init() }
) -> HTTPStub {
  HTTPStub { r in
    switch r.url.path {
    case discoveryPath: .init(json: discovery)
    default: token(r)
    }
  }
}

@Suite struct OIDCTests {
  // MARK: Discovery

  @Test func httpIssuerIsRejectedWithoutRequest() async throws {
    let stub = keycloakStub()
    let c = OIDCClient(
      issuer: URL(string: "http://idp.example.test/realms/kube-pulse")!, clientID: "kube-pulse",
      session: stub.session)
    await #expect(throws: OIDCError.insecureURL) { try await c.authorizationRequest(fresh: false) }
    #expect(stub.requests.isEmpty)
  }

  @Test func discoveryURLIsBelowIssuer() async throws {
    let stub = keycloakStub()
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    _ = try await c.authorizationRequest(fresh: false)
    #expect(stub.requests.first?.url.absoluteString == testIssuer.absoluteString + "/.well-known/openid-configuration")
  }

  @Test func httpEndpointsInDiscoveryAreRejected() async throws {
    let iss = testIssuer.absoluteString
    for doc in [
      discoveryJSON(issuer: iss, authorization: "http://idp.example.test/auth"),
      discoveryJSON(issuer: iss, token: "http://idp.example.test/token"),
      discoveryJSON(issuer: iss, revocation: .some("http://idp.example.test/revoke")),
    ] {
      let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: keycloakStub(discovery: doc).session)
      await #expect(throws: OIDCError.insecureURL) { try await c.authorizationRequest(fresh: false) }
    }
  }

  @Test func issuerMismatchIsRejected() async throws {
    for other in [
      "https://evil.example.test/realms/kube-pulse",
      testIssuer.absoluteString + "/",
      testIssuer.absoluteString.uppercased(),
    ] {
      let stub = keycloakStub(discovery: discoveryJSON(issuer: other))
      let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
      await #expect(throws: OIDCError.issuerMismatch) { try await c.authorizationRequest(fresh: false) }
    }
  }

  @Test func discoveryWithoutS256IsRejected() async throws {
    let doc = discoveryJSON(issuer: testIssuer.absoluteString)
      .replacingOccurrences(of: #"["plain","S256"]"#, with: #"["plain"]"#)
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: keycloakStub(discovery: doc).session)
    await #expect(throws: OIDCError.invalidDiscovery) { try await c.authorizationRequest(fresh: false) }
  }

  // MARK: Autorisierungs-URL

  @Test func authorizationURLUsesPKCES256() async throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: keycloakStub().session)
    let req = try await c.authorizationRequest(fresh: false)
    #expect(req.url.scheme == "https")
    #expect(req.url.absoluteString.hasPrefix(testIssuer.absoluteString + "/protocol/openid-connect/auth?"))
    let q = query(req.url)
    #expect(q["response_type"] == "code")
    #expect(q["client_id"] == "kube-pulse")
    #expect(q["redirect_uri"] == "io.github.marcobockelbrink.kubepulse:/oauth/callback")
    #expect(q["scope"] == "openid offline_access")
    #expect(q["code_challenge_method"] == "S256")
    #expect(q["code_challenge"] == b64url(Data(SHA256.hash(data: Data(req.verifier.utf8)))))
    #expect(q["state"] == req.state)
    #expect(q["prompt"] == nil)
    #expect(q["max_age"] == nil)
    // 32 Zufallsbytes, base64url ohne Padding
    #expect(req.verifier.count == 43)
    #expect(req.state.count == 43)
    #expect(req.verifier != req.state)
  }

  @Test func freshLoginForcesPromptAndMaxAge() async throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: keycloakStub().session)
    let q = query(try await c.authorizationRequest(fresh: true).url)
    #expect(q["prompt"] == "login")
    #expect(q["max_age"] == "0")
    #expect(q["code_challenge_method"] == "S256")
  }

  @Test func stateAndVerifierDifferPerRequest() async throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: keycloakStub().session)
    let a = try await c.authorizationRequest(fresh: false)
    let b = try await c.authorizationRequest(fresh: false)
    #expect(a.state != b.state)
    #expect(a.verifier != b.verifier)
  }

  // MARK: Rückkehr (Callback)

  @Test func callbackWithMatchingStateYieldsCode() throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: .shared)
    let url = URL(string: "io.github.marcobockelbrink.kubepulse:/oauth/callback?state=s1&code=abc")!
    #expect(try c.authorizationCode(from: url, state: "s1") == "abc")
  }

  @Test func callbackStateMismatchIsRejected() throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: .shared)
    for s in ["?state=other&code=abc", "?code=abc", "?state=&code=abc", "?state=s1&state=other&code=abc"] {
      let url = URL(string: "io.github.marcobockelbrink.kubepulse:/oauth/callback" + s)!
      #expect(throws: OIDCError.stateMismatch, "\(s)") { try c.authorizationCode(from: url, state: "s1") }
    }
  }

  @Test func callbackForOtherRedirectIsRejected() throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: .shared)
    for u in [
      "kubepulse://add?state=s1&code=abc",
      "io.github.marcobockelbrink.kubepulse:/other?state=s1&code=abc",
      "io.github.marcobockelbrink.kubepulse://evil/oauth/callback?state=s1&code=abc",
      "https://idp.example.test/oauth/callback?state=s1&code=abc",
    ] {
      #expect(throws: OIDCError.invalidCallback, "\(u)") {
        try c.authorizationCode(from: URL(string: u)!, state: "s1")
      }
    }
  }

  @Test func callbackErrorAndMissingCode() throws {
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: .shared)
    let base = "io.github.marcobockelbrink.kubepulse:/oauth/callback?state=s1"
    #expect(throws: OIDCError.authorizationFailed("access_denied")) {
      try c.authorizationCode(from: URL(string: base + "&error=access_denied")!, state: "s1")
    }
    #expect(throws: OIDCError.invalidCallback) { try c.authorizationCode(from: URL(string: base)!, state: "s1") }
    #expect(throws: OIDCError.invalidCallback) {
      try c.authorizationCode(from: URL(string: base + "&code=a&code=b")!, state: "s1")
    }
  }

  // MARK: Token-Endpunkt

  @Test func exchangeSendsVerifierAndParsesTokens() async throws {
    let clock = TestClock()
    let stub = keycloakStub { _ in .init(json: tokenJSON(access: "at", refresh: "rt", expiresIn: 300)) }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session, now: clock.closure)
    let t = try await c.exchange(code: "the-code", verifier: "the-verifier")
    #expect(t.accessToken == "at")
    #expect(t.refreshToken == "rt")
    #expect(t.idToken == "idt")
    #expect(t.expiresAt == clock.now.addingTimeInterval(300))

    let posts = stub.requests(to: tokenPath)
    #expect(posts.count == 1)
    let f = posts[0].form
    #expect(posts[0].method == "POST")
    #expect(f["grant_type"] == "authorization_code")
    #expect(f["code"] == "the-code")
    #expect(f["code_verifier"] == "the-verifier")
    #expect(f["redirect_uri"] == "io.github.marcobockelbrink.kubepulse:/oauth/callback")
    #expect(f["client_id"] == "kube-pulse")
  }

  @Test func formValuesAreEncoded() async throws {
    let stub = keycloakStub { _ in .init(json: tokenJSON(access: "at", refresh: "rt")) }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    _ = try await c.refresh("a+b/c=d&e f")
    #expect(stub.requests(to: tokenPath).first?.form["refresh_token"] == "a+b/c=d&e f")
  }

  @Test func refreshInvalidGrant() async throws {
    let stub = keycloakStub { _ in .init(status: 400, json: #"{"error":"invalid_grant","error_description":"Token is not active"}"#) }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    await #expect(throws: OIDCError.invalidGrant) { try await c.refresh("old") }
    let f = stub.requests(to: tokenPath).first?.form
    #expect(f?["grant_type"] == "refresh_token")
    #expect(f?["refresh_token"] == "old")
    #expect(f?["client_id"] == "kube-pulse")
  }

  @Test func tokenResponseWithoutAccessTokenIsRejected() async throws {
    let stub = keycloakStub { _ in .init(json: #"{"token_type":"Bearer","expires_in":300}"#) }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    await #expect(throws: OIDCError.invalidResponse) { try await c.refresh("r") }
  }

  @Test func networkErrorIsRetryable() async throws {
    let stub = keycloakStub { _ in .init(networkError: .notConnectedToInternet) }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    do {
      _ = try await c.refresh("r")
      Issue.record("kein Fehler")
    } catch let e as OIDCError {
      #expect(e == .network(.notConnectedToInternet))
      #expect(e.isRetryable)
    }
  }

  @Test func revokeSendsRefreshToken() async throws {
    let stub = keycloakStub()
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    try await c.revoke("rt")
    let posts = stub.requests(to: revokePath)
    #expect(posts.count == 1)
    #expect(posts.first?.form["token"] == "rt")
    #expect(posts.first?.form["token_type_hint"] == "refresh_token")
    #expect(posts.first?.form["client_id"] == "kube-pulse")
  }

  @Test func revokeWithoutEndpoint() async throws {
    let stub = keycloakStub(discovery: discoveryJSON(issuer: testIssuer.absoluteString, revocation: .none))
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    await #expect(throws: OIDCError.revocationUnsupported) { try await c.revoke("rt") }
  }

  // MARK: Weiterleitungen und Sitzung

  @Test func tokenRequestRedirectIsRefused() async throws {
    let stub = keycloakStub { r in
      r.url.path == tokenPath
        ? .init(status: 307, location: "https://evil.example.test/steal")
        : .init(json: tokenJSON(access: "at", refresh: "rt"))
    }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    await #expect(throws: OIDCError.redirectNotAllowed) { try await c.refresh("secret-rt") }
    await #expect(throws: OIDCError.redirectNotAllowed) { try await c.exchange(code: "c", verifier: "v") }
    #expect(stub.requests(to: "/steal").isEmpty)
  }

  @Test func revokeRedirectIsRefused() async throws {
    let stub = keycloakStub { r in
      r.url.path == revokePath ? .init(status: 308, location: "https://evil.example.test/steal") : .init()
    }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    await #expect(throws: OIDCError.redirectNotAllowed) { try await c.revoke("secret-rt") }
    #expect(stub.requests(to: "/steal").isEmpty)
  }

  @Test func discoveryRedirectIsRefused() async throws {
    let stub = HTTPStub { r in
      r.url.path == discoveryPath
        ? .init(status: 302, location: "https://idp.example.test:8443/elsewhere")
        : .init(json: discoveryJSON(issuer: testIssuer.absoluteString))
    }
    let c = OIDCClient(issuer: testIssuer, clientID: "kube-pulse", session: stub.session)
    await #expect(throws: OIDCError.redirectNotAllowed) { try await c.authorizationRequest(fresh: false) }
    #expect(stub.requests(to: "/elsewhere").isEmpty)
  }

  @Test func makeSessionKeepsNothing() {
    let cfg = OIDCClient.makeSession().configuration
    #expect(cfg.urlCache == nil)
    #expect(cfg.httpCookieStorage == nil)
    #expect(cfg.httpShouldSetCookies == false)
    #expect(cfg.urlCredentialStorage == nil)
    #expect(cfg.requestCachePolicy == .reloadIgnoringLocalAndRemoteCacheData)
  }

  @Test func tokensDoNotPrintSecrets() {
    let t = Tokens(accessToken: "SECRET-A", refreshToken: "SECRET-R", idToken: "SECRET-I", expiresAt: Date())
    for s in [String(describing: t), String(reflecting: t), "\(t)"] {
      #expect(!s.contains("SECRET"))
    }
  }
}
