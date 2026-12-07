import CryptoKit
import Foundation
import KubePulseKit
import Security
import X509
import XCTest

// Der iOS-Simulator auf Apple-Silicon-Macs bildet den Secure Enclave nach
// (Token com.apple.setoken, Schlüssel nicht exportierbar). Damit läuft hier der
// echte SecureEnclaveKeyProvider mit permanentem Schlüssel in der Keychain.
// Ohne SE (Intel-Mac) schlägt der Test fehl, statt still übersprungen zu werden.
// Die geteilte Zugriffsgruppe und der Hardware-Schutz selbst lassen sich nur
// auf einem signierten Gerät prüfen.
final class SecureEnclaveKeyTests: XCTestCase {
  private let keys = SecureEnclaveKeyProvider(accessGroup: nil)
  private var tag = ""

  override func setUp() async throws {
    tag = "key.test-\(UUID().uuidString)"
  }

  override func tearDownWithError() throws {
    try keys.deleteKey(tag: tag)
  }

  private func publicBytes(_ key: SecKey) -> Data? {
    SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }

  func testCreatesNonExportableSecureEnclaveKey() throws {
    XCTAssertNil(try keys.key(tag: tag))
    let created = try keys.createKey(tag: tag)
    let attrs = try XCTUnwrap(SecKeyCopyAttributes(created) as? [String: Any])
    XCTAssertEqual(attrs[kSecAttrTokenID as String] as? String, kSecAttrTokenIDSecureEnclave as String)
    XCTAssertNil(SecKeyCopyExternalRepresentation(created, nil), "privater SE-Schlüssel darf nicht exportierbar sein")

    let found = try XCTUnwrap(try keys.key(tag: tag))
    XCTAssertEqual(publicBytes(found), publicBytes(created))

    try keys.deleteKey(tag: tag)
    XCTAssertNil(try keys.key(tag: tag))
  }

  func testCreateOnExistingTagThrowsAndKeepsKey() throws {
    try KeyRotationChecks.createOnExistingTagThrowsAndKeepsKey(keys, tag: tag)
  }

  func testPromoteReplacesOldWithPending() throws {
    try KeyRotationChecks.promoteReplacesOldWithPending(keys, tag: tag)
  }

  func testPromoteWithoutPendingKeepsOld() throws {
    try KeyRotationChecks.promoteWithoutPendingKeepsOld(keys, tag: tag)
  }

  func testPromoteWithoutOldKeyRenames() throws {
    try KeyRotationChecks.promoteWithoutOldKeyRenames(keys, tag: tag)
  }

  func testStoredKeySignsValidCSR() throws {
    _ = try keys.createKey(tag: tag)
    let key = try XCTUnwrap(try keys.key(tag: tag))
    let csr = try CertificateSigningRequest(derEncoded: Array(try CSR.make(key: key)))
    XCTAssertTrue(csr.publicKey.isValidSignature(csr.signature, for: csr))
    let csrKey = try XCTUnwrap(P256.Signing.PublicKey(csr.publicKey))
    XCTAssertEqual(publicBytes(key), csrKey.x963Representation)
  }

  func testDeleteMissingKeyIsNoError() throws {
    try keys.deleteKey(tag: tag)
  }
}

