import Foundation
import KubePulseKit
import XCTest

// Läuft im Simulator, gehostet in der App (echte iOS-Keychain). Ohne
// Zugriffsgruppe (nil = Standardgruppe der App), damit der Test ohne
// Provisioning-Profil läuft; die geteilte Gruppe greift nur in der signierten App.
final class SecureStoreTests: XCTestCase {
  private let store = SecureStore(accessGroup: nil)
  private var account = ""

  override func setUp() async throws {
    account = "test.\(UUID().uuidString)"
  }

  override func tearDown() async throws {
    try await store.delete(account: account)
  }

  func testSaveLoadDelete() async throws {
    let token = Data(#"{"access":"a","refresh":"r"}"#.utf8)
    try await store.save(token, account: account)
    let loaded = try await store.load(account: account)
    XCTAssertEqual(loaded, token)

    try await store.delete(account: account)
    let gone = try await store.load(account: account)
    XCTAssertNil(gone)
  }

  func testSaveOverwrites() async throws {
    try await store.save(Data("one".utf8), account: account)
    try await store.save(Data("two".utf8), account: account)
    let loaded = try await store.load(account: account)
    XCTAssertEqual(loaded, Data("two".utf8))
  }

  func testMissingAccountIsNil() async throws {
    let loaded = try await store.load(account: account)
    XCTAssertNil(loaded)
    // Löschen eines fehlenden Eintrags ist kein Fehler.
    try await store.delete(account: account)
  }

  func testAccountsAreIndependent() async throws {
    let other = account + ".other"
    try await store.save(Data("a".utf8), account: account)
    try await store.save(Data("b".utf8), account: other)
    try await store.delete(account: other)
    let loaded = try await store.load(account: account)
    XCTAssertEqual(loaded, Data("a".utf8))
  }

  func testEmptyAccountIsRejected() async {
    do {
      try await store.save(Data("x".utf8), account: "")
      XCTFail("leeres Konto angenommen")
    } catch {
      XCTAssertEqual(error as? SecureStorageError, .invalidName)
    }
  }
}
