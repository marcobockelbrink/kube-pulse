import Foundation
import KubePulseKit
import XCTest

// TokenManager mit der echten Keychain (SecureStore) im Simulator. Ohne Netz:
// der OIDC-Client ist hier nicht verfügbar, Abmelden löscht daher nur lokal.
final class TokenManagerKeychainTests: XCTestCase {
  private struct NoClient: Error {}

  private let store = SecureStore(accessGroup: nil)
  private var issuer = URL(string: "https://idp.example.test/realms/kube-pulse")!

  override func setUp() async throws {
    issuer = URL(string: "https://idp.example.test/realms/test-\(UUID().uuidString)")!
  }

  override func tearDown() async throws {
    try await store.delete(account: "token." + issuer.absoluteString)
  }

  func testStoreAccessTokenAndLogoutWithRealKeychain() async throws {
    let m = TokenManager(storage: store, signer: { _ in nil }) { _ in throw NoClient() }
    let tokens = Tokens(
      accessToken: "a1", refreshToken: "r1", idToken: nil, isBound: true, expiresAt: Date().addingTimeInterval(600))
    try await m.store(tokens, issuer: issuer)

    let raw = try await store.load(account: "token." + issuer.absoluteString)
    XCTAssertNotNil(raw)
    let access = try await m.accessToken(issuer: issuer)
    XCTAssertEqual(access, "a1")

    let result = try await m.logout(issuer: issuer)
    XCTAssertEqual(result, .localOnly(.revocationFailed))
    let gone = try await store.load(account: "token." + issuer.absoluteString)
    XCTAssertNil(gone)
    do {
      _ = try await m.accessToken(issuer: issuer)
      XCTFail("nach dem Abmelden noch ein Token")
    } catch {
      XCTAssertEqual(error as? OIDCError, .loginRequired)
    }
  }
}
