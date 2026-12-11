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

// Neuinstallation: Push-Einträge (Name, Schlüssel, Geräte-ID) gehen mit dem Wipe weg.
final class PushVaultKeychainTests: XCTestCase {
  func testWipeRemovesPushEntries() async throws {
    let vault = PushVault(store: SecureStore(accessGroup: nil))
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = String(repeating: "a", count: 32)
    p.subscribeKey = Data(repeating: 1, count: 32)
    p.detailKey = Data(repeating: 2, count: 32)
    let cfg = try PushClusterConfig(p)
    try await vault.put(PushEntry(name: "Produktion", config: cfg, switches: .defaultNew))
    let before = try await vault.deviceID()
    try KeychainWipe.wipe(accessGroup: nil)
    let entry = try await vault.entry(clusterID: cfg.clusterID)
    XCTAssertNil(entry)
    let after = try await vault.deviceID()
    XCTAssertNotEqual(before, after, "neue Geräte-ID nach Neuinstallation")
  }
}
