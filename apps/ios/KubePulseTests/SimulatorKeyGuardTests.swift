import Foundation
import KubePulseKit
import Security
import X509
import XCTest

// Schutz gegen Software-Schlüssel auf dem Gerät, in zwei Hälften:
// - Hier (Simulator): `SimulatorSoftwareKeyProvider` existiert und funktioniert,
//   damit die Kette Schlüssel → CSR → Keychain ohne Secure Enclave testbar ist.
// - Gerät: dass der Typ im iphoneos-Build fehlt, prüft
//   apps/ios/scripts/check-no-software-key.sh (CI + `make check`) per Symbolsuche
//   im gebauten Binary. Ein Test im Geräte-Build selbst wäre nicht aussagekräftig,
//   weil Code unter `#if targetEnvironment(simulator)` dort gar nicht kompiliert.
//   Den Secure-Enclave-Anbieter selbst testet SecureEnclaveKeyTests (der
//   Simulator auf Apple-Silicon-Macs bildet die SE nach).
final class SimulatorKeyGuardTests: XCTestCase {
  #if targetEnvironment(simulator)
  private let keys = SimulatorSoftwareKeyProvider(accessGroup: nil)
  private var tag = ""

  override func setUp() async throws {
    tag = "key.test-\(UUID().uuidString)"
  }

  override func tearDownWithError() throws {
    try keys.deleteKey(tag: tag)
  }

  func testCreateFindDelete() throws {
    XCTAssertNil(try keys.key(tag: tag))
    let created = try keys.createKey(tag: tag)
    let found = try XCTUnwrap(try keys.key(tag: tag))
    XCTAssertEqual(SecKeyCopyPublicKey(created).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?,
                   SecKeyCopyPublicKey(found).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?)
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

  func testKeyFromStoreSignsCSR() throws {
    _ = try keys.createKey(tag: tag)
    let key = try XCTUnwrap(try keys.key(tag: tag))
    let csr = try CertificateSigningRequest(derEncoded: Array(try CSR.make(key: key)))
    XCTAssertTrue(csr.publicKey.isValidSignature(csr.signature, for: csr))
  }

  func testSecureEnclaveProviderLooksUpNothingWithSoftwareTag() throws {
    // Gleicher Tag, aber der SE-Anbieter fragt nur Secure-Enclave-Schlüssel ab.
    _ = try keys.createKey(tag: tag)
    XCTAssertNil(try SecureEnclaveKeyProvider(accessGroup: nil).key(tag: tag))
  }
  #endif
}
