import Foundation
import Synchronization
import Testing
@testable import KubePulseKit

/// Ablage im Speicher (die Data-Protection-Keychain geht unter `swift test`
/// auf macOS nicht; die echte SecureStore prüft ein Simulator-Test).
actor MemoryTokenStorage: TokenStorage {
  private(set) var items: [String: Data] = [:]
  func save(_ data: Data, account: String) { items[account] = data }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

private let account = "token." + testIssuer.absoluteString

/// Keycloak-Attrappe mit Refresh-Rotation: jedes gültige Refresh-Token gilt
/// genau einmal und wird durch ein neues ersetzt.
private final class RotatingIdP: Sendable {
  let stub: HTTPStub

  /// `token_type` der nächsten Antworten (DPoP = gebunden).
  let tokenType = Locked("DPoP")

  init(delay: Duration = .zero, revocation: String?? = .some(nil), revokeDelay: Duration = .zero) {
    let tokenType = self.tokenType
    // gültige Refresh-Tokens und Zähler der ausgegebenen Tokens
    let state = Locked((valid: Set(["r1"]), issued: 1))
    stub = HTTPStub { r in
      switch r.url.path {
      case discoveryPath:
        return .init(json: discoveryJSON(issuer: testIssuer.absoluteString, revocation: revocation))
      case tokenPath:
        let rt = r.form["refresh_token"] ?? ""
        return state.with { s in
          guard s.valid.remove(rt) != nil else {
            return .init(status: 400, json: #"{"error":"invalid_grant"}"#, delay: delay)
          }
          s.issued += 1
          s.valid.insert("r\(s.issued)")
          let type = tokenType.with { $0 }
          return .init(json: tokenJSON(access: "a\(s.issued)", refresh: "r\(s.issued)", type: type), delay: delay)
        }
      case revokePath:
        return .init(delay: revokeDelay)
      default:
        return .init(status: 404)
      }
    }
  }
}

private func manager(
  _ stub: HTTPStub, storage: MemoryTokenStorage, clock: TestClock,
  signer: @escaping @Sendable (URL) throws -> DPoPSigner? = { _ in nil }
) -> TokenManager {
  let session = stub.session
  return TokenManager(storage: storage, now: clock.closure, signer: signer) { issuer in
    OIDCClient(issuer: issuer, clientID: "kube-pulse", session: session, now: clock.closure)
  }
}

private func stored(_ storage: MemoryTokenStorage, _ acc: String = account) async throws -> Tokens? {
  guard let d = await storage.items[acc] else { return nil }
  let dec = JSONDecoder()
  dec.dateDecodingStrategy = .secondsSince1970
  return try dec.decode(Tokens.self, from: d)
}

@Suite struct TokenManagerTests {
  let clock = TestClock()
  let storage = MemoryTokenStorage()

  /// `store` meldet die ersetzte Sitzung, damit die App sie widerrufen kann.
  @Test func storeReturnsReplacedSession() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    let first = try await m.store(
      Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 120), issuer: testIssuer)
    #expect(first == nil)
    let replaced = try await m.store(
      Tokens(accessToken: "b1", refreshToken: "s1", idToken: nil, isBound: true, expiresAt: clock.now + 120), issuer: testIssuer)
    #expect(replaced?.refreshToken == "r1")
    #expect(try await m.storedTokens(issuer: testIssuer)?.refreshToken == "s1")
    #expect(idp.stub.requests.isEmpty, "kein Widerruf im TokenManager")
  }

  @Test func validTokenIsReturnedWithoutNetwork() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 120), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer) == "a1")
    #expect(idp.stub.requests.isEmpty)
    #expect(await storage.items.keys.contains(account))
  }

  @Test func tokenExpiringWithin60sIsRefreshedAndRotated() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 60), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer) == "a2")
    let t = try #require(try await stored(storage))
    #expect(t.refreshToken == "r2")
    #expect(t.expiresAt == clock.now + 300)

    // nächste Erneuerung nutzt das rotierte Token
    clock.advance(260)
    #expect(try await m.accessToken(issuer: testIssuer) == "a3")
    #expect(idp.stub.requests(to: tokenPath).map { $0.form["refresh_token"] } == ["r1", "r2"])
  }

  @Test func parallelCallsTriggerExactlyOneRefresh() async throws {
    let idp = RotatingIdP(delay: .milliseconds(300))
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)

    async let x = m.accessToken(issuer: testIssuer)
    async let y = m.accessToken(issuer: testIssuer)
    let results = try await [x, y]
    #expect(results == ["a2", "a2"])
    #expect(idp.stub.requests(to: tokenPath).count == 1)
    #expect(try await stored(storage)?.refreshToken == "r2")
  }

  @Test func forceRefreshRenewsValidToken() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 3600), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer, forceRefresh: true) == "a2")
    #expect(try await m.accessToken(issuer: testIssuer) == "a2", "danach gilt das neue Token ohne Netz")
    #expect(idp.stub.requests(to: tokenPath).count == 1)
  }

  @Test func parallelForcedRefreshesShareOneRequest() async throws {
    let idp = RotatingIdP(delay: .milliseconds(300))
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 3600), issuer: testIssuer)
    async let x = m.accessToken(issuer: testIssuer, forceRefresh: true)
    async let y = m.accessToken(issuer: testIssuer, forceRefresh: true)
    #expect(try await [x, y] == ["a2", "a2"])
    #expect(idp.stub.requests(to: tokenPath).count == 1)
  }

  @Test func forcedRefreshesAreRateLimitedPerIssuer() async throws {
    // Höchstens 2 erzwungene Erneuerungen je 60 s; danach gilt das aktuelle Token.
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 3600), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer, forceRefresh: true) == "a2")
    clock.advance(10)
    #expect(try await m.accessToken(issuer: testIssuer, forceRefresh: true) == "a3")
    clock.advance(10)
    #expect(try await m.accessToken(issuer: testIssuer, forceRefresh: true) == "a3", "drittes Mal ohne Erneuerung")
    #expect(idp.stub.requests(to: tokenPath).count == 2)
    clock.advance(41)  // erste Erneuerung liegt jetzt 61 s zurück
    #expect(try await m.accessToken(issuer: testIssuer, forceRefresh: true) == "a4")
    #expect(idp.stub.requests(to: tokenPath).count == 3)
  }

  @Test func clockSetBackDoesNotReopenForcedRefreshBudget() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 3600), issuer: testIssuer)
    _ = try await m.accessToken(issuer: testIssuer, forceRefresh: true)
    _ = try await m.accessToken(issuer: testIssuer, forceRefresh: true)
    clock.advance(-3000)  // Uhr zurückgestellt
    #expect(try await m.accessToken(issuer: testIssuer, forceRefresh: true) == "a3")
    #expect(idp.stub.requests(to: tokenPath).count == 2)
  }

  @Test func manyParallelCallsTriggerExactlyOneRefresh() async throws {
    let idp = RotatingIdP(delay: .milliseconds(300))
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    let results = try await withThrowingTaskGroup(of: String.self) { g in
      for _ in 0..<20 { g.addTask { try await m.accessToken(issuer: testIssuer) } }
      return try await g.reduce(into: [String]()) { $0.append($1) }
    }
    #expect(Set(results) == ["a2"])
    #expect(idp.stub.requests(to: tokenPath).count == 1)
  }

  @Test func differentIssuersRefreshIndependently() async throws {
    let other = URL(string: "https://idp.example.test:8443/realms/other")!
    let stub = HTTPStub { r in
      let realm = r.url.path.hasPrefix("/realms/other") ? other : testIssuer
      if r.url.path.hasSuffix("openid-configuration") {
        return .init(json: discoveryJSON(issuer: realm.absoluteString))
      }
      let name = realm == other ? "o" : "k"
      return .init(json: tokenJSON(access: "\(name)-new", refresh: "\(name)-r2"), delay: .milliseconds(200))
    }
    let m = manager(stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "k", refreshToken: "k-r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    try await m.store(Tokens(accessToken: "o", refreshToken: "o-r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: other)
    async let k = m.accessToken(issuer: testIssuer)
    async let o = m.accessToken(issuer: other)
    #expect(try await [k, o] == ["k-new", "o-new"])
    #expect(stub.requests.filter { $0.url.path.hasSuffix("/token") }.count == 2)
  }

  @Test func invalidGrantDeletesTokensAndRequiresLogin() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a0", refreshToken: "used-elsewhere", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
    #expect(await storage.items[account] == nil)
  }

  @Test func networkErrorKeepsTokens() async throws {
    let stub = HTTPStub { r in
      r.url.path == discoveryPath
        ? .init(json: discoveryJSON(issuer: testIssuer.absoluteString))
        : .init(networkError: .timedOut)
    }
    let m = manager(stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    do {
      _ = try await m.accessToken(issuer: testIssuer)
      Issue.record("kein Fehler")
    } catch let e as OIDCError {
      #expect(e == .network(.timedOut))
      #expect(e.isRetryable)
    }
    #expect(try await stored(storage)?.refreshToken == "r1")
  }

  @Test func missingTokensRequireLogin() async throws {
    let m = manager(RotatingIdP().stub, storage: storage, clock: clock)
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
  }

  @Test func expiredWithoutRefreshTokenRequiresLogin() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: nil, idToken: nil, isBound: true, expiresAt: clock.now), issuer: testIssuer)
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
    #expect(idp.stub.requests.isEmpty)
  }

  @Test func logoutRevokesAndDeletes() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 300), issuer: testIssuer)
    let result = try await m.logout(issuer: testIssuer)
    #expect(result == .revoked)
    #expect(idp.stub.requests(to: revokePath).map { $0.form["token"] } == ["r1"])
    #expect(await storage.items[account] == nil)
  }

  @Test func logoutWithoutRevocationEndpointDeletesLocally() async throws {
    let idp = RotatingIdP(revocation: .none)
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 300), issuer: testIssuer)
    #expect(try await m.logout(issuer: testIssuer) == .localOnly(.revocationUnsupported))
    #expect(await storage.items[account] == nil)
  }

  @Test func logoutWhileOfflineDeletesLocally() async throws {
    let stub = HTTPStub { _ in .init(networkError: .notConnectedToInternet) }
    let m = manager(stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 300), issuer: testIssuer)
    #expect(try await m.logout(issuer: testIssuer) == .localOnly(.revocationFailed))
    #expect(await storage.items[account] == nil)
  }

  @Test func logoutDuringRefreshRevokesRotatedTokenAndLeavesNothing() async throws {
    let idp = RotatingIdP(delay: .milliseconds(300))
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    let refresh = Task { try await m.accessToken(issuer: testIssuer) }
    // warten, bis die Erneuerung beim Anmeldedienst angekommen ist
    while idp.stub.requests(to: tokenPath).isEmpty { try await Task.sleep(for: .milliseconds(5)) }
    #expect(try await m.logout(issuer: testIssuer) == .revoked)
    _ = try? await refresh.value
    #expect(idp.stub.requests(to: revokePath).map { $0.form["token"] } == ["r2"])
    #expect(await storage.items[account] == nil)
  }

  @Test func accessTokenDuringLogoutDoesNotRefreshOrResurrect() async throws {
    let idp = RotatingIdP(revokeDelay: .milliseconds(300))
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    let logout = Task { try await m.logout(issuer: testIssuer) }
    // warten, bis der Widerruf beim Anmeldedienst angekommen ist
    while idp.stub.requests(to: revokePath).isEmpty { try await Task.sleep(for: .milliseconds(5)) }
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
    #expect(try await logout.value == .revoked)
    #expect(idp.stub.requests(to: tokenPath).isEmpty)
    #expect(await storage.items[account] == nil)
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
  }

  @Test func loginDuringLogoutIsKept() async throws {
    let idp = RotatingIdP(revokeDelay: .milliseconds(300))
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now + 300), issuer: testIssuer)
    let logout = Task { try await m.logout(issuer: testIssuer) }
    while idp.stub.requests(to: revokePath).isEmpty { try await Task.sleep(for: .milliseconds(5)) }
    let fresh = Tokens(accessToken: "new", refreshToken: "new-r", idToken: nil, isBound: true, expiresAt: clock.now + 300)
    try await m.store(fresh, issuer: testIssuer)
    _ = try await logout.value
    #expect(try await stored(storage) == fresh)
    #expect(try await m.accessToken(issuer: testIssuer) == "new")
  }

  @Test(arguments: [
    #"{"error":"invalid_client"}"#,
    #"{"error":"unauthorized_client"}"#,
  ])
  func clientRejectedRequiresLogin(body: String) async throws {
    let stub = HTTPStub { r in
      r.url.path == discoveryPath
        ? .init(json: discoveryJSON(issuer: testIssuer.absoluteString))
        : .init(status: 401, json: body)
    }
    let m = manager(stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
    #expect(await storage.items[account] == nil)
  }

  @Test(arguments: [
    discoveryJSON(issuer: "https://evil.example.test/realms/kube-pulse"),
    discoveryJSON(issuer: testIssuer.absoluteString, token: "http://idp.example.test/token"),
  ])
  func untrustworthyIssuerDuringRefreshRequiresLogin(discovery: String) async throws {
    let stub = HTTPStub { _ in .init(json: discovery) }
    let m = manager(stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    await #expect(throws: OIDCError.loginRequired) { try await m.accessToken(issuer: testIssuer) }
    #expect(await storage.items[account] == nil)
    #expect(stub.requests(to: tokenPath).isEmpty)
  }

  @Test func storesTokensAsJSONUnderIssuerAccount() async throws {
    let m = manager(RotatingIdP().stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: "i1", isBound: true, expiresAt: clock.now + 300), issuer: testIssuer)
    let t = try #require(try await stored(storage))
    #expect(t == Tokens(accessToken: "a1", refreshToken: "r1", idToken: "i1", isBound: true, expiresAt: clock.now + 300))
  }

  // MARK: DPoP

  private func unbound(_ access: String, _ refresh: String, expiresAt: Date) -> Tokens {
    Tokens(accessToken: access, refreshToken: refresh, idToken: nil, isBound: false, expiresAt: expiresAt)
  }

  @Test func refreshAndRevokeUseTheIssuersSigner() async throws {
    let idp = RotatingIdP()
    let key = try ephemeralSoftwareKey()
    let s = try DPoPSigner(key: key)
    let asked = Locked<[URL]>([])
    let m = manager(idp.stub, storage: storage, clock: clock) { issuer in
      asked.with { $0.append(issuer) }
      return s
    }
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer) == "a2")
    try await m.logout(issuer: testIssuer)
    #expect(asked.with { $0 } == [testIssuer, testIssuer])
    let posts = idp.stub.requests(to: tokenPath) + idp.stub.requests(to: revokePath)
    #expect(posts.count == 2)
    for r in posts {
      let p = try DecodedProof(try #require(r.header("DPoP")))
      let jwk = try #require(p.header["jwk"] as? [String: String])
      let pub = try #require(SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?)
      #expect(b64urlDecode(jwk["x"]!) == pub[1..<33])
    }
  }

  @Test func unboundSessionNeedsExplicitOptIn() async throws {
    let m = manager(RotatingIdP().stub, storage: storage, clock: clock)
    await #expect(throws: OIDCError.notSenderConstrained) {
      try await m.store(unbound("a1", "r1", expiresAt: clock.now + 600), issuer: testIssuer)
    }
    #expect(await storage.items[account] == nil)
    #expect(try await m.allowsUnbound(issuer: testIssuer) == false)

    try await m.allowUnbound(issuer: testIssuer)
    #expect(try await m.allowsUnbound(issuer: testIssuer))
    try await m.store(unbound("a1", "r1", expiresAt: clock.now + 600), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer) == "a1")
    #expect(try await m.allowsUnbound(issuer: URL(string: "https://other.example.test/realms/y")!) == false,
            "Zustimmung gilt nur für diesen Issuer")
  }

  @Test func optedInSessionRefreshesUnbound() async throws {
    let idp = RotatingIdP()
    idp.tokenType.with { $0 = "Bearer" }
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.allowUnbound(issuer: testIssuer)
    try await m.store(unbound("a1", "r1", expiresAt: clock.now - 1), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer) == "a2")
    #expect(try await stored(storage)?.isBound == false)
  }

  @Test func boundSessionIsNeverDowngraded() async throws {
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.store(Tokens(accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: clock.now - 1), issuer: testIssuer)
    idp.tokenType.with { $0 = "Bearer" }
    await #expect(throws: OIDCError.notSenderConstrained) { try await m.accessToken(issuer: testIssuer) }
    #expect(try await stored(storage)?.accessToken == "a1", "ungebundenes Token wird nicht gespeichert")
  }

  @Test func onceBoundOptInEnds() async throws {
    // Zugestimmt (ungebunden), dann liefert der Dienst gebundene Tokens: ab da
    // gilt die Sitzung als gebunden, ein späteres ungebundenes Token wird abgelehnt.
    let idp = RotatingIdP()
    let m = manager(idp.stub, storage: storage, clock: clock)
    try await m.allowUnbound(issuer: testIssuer)
    try await m.store(unbound("a1", "r1", expiresAt: clock.now - 1), issuer: testIssuer)
    #expect(try await m.accessToken(issuer: testIssuer) == "a2")
    #expect(try await stored(storage)?.isBound == true)
    #expect(try await m.allowsUnbound(issuer: testIssuer) == false)

    idp.tokenType.with { $0 = "Bearer" }
    clock.advance(600)
    await #expect(throws: OIDCError.notSenderConstrained) { try await m.accessToken(issuer: testIssuer) }
  }

  @Test func logoutForgetsOptIn() async throws {
    let m = manager(RotatingIdP().stub, storage: storage, clock: clock)
    try await m.allowUnbound(issuer: testIssuer)
    try await m.store(unbound("a1", "r1", expiresAt: clock.now + 600), issuer: testIssuer)
    try await m.logout(issuer: testIssuer)
    #expect(try await m.allowsUnbound(issuer: testIssuer) == false)
    #expect(await storage.items.isEmpty)
  }
}
