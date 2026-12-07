import CryptoKit
import Foundation
import KubePulseKit
import Security
import SwiftASN1
import X509
import XCTest

// Läuft im Simulator mit echtem Secure-Enclave-Anbieter und echter Keychain:
// Nach einem Absturz mitten in promoteKey liegen zwei Schlüssel unter
// `key.<id>`. identity(for:) muss den zur gespeicherten Kette passenden nehmen
// und den anderen löschen.
final class DeviceIdentityKeychainTests: XCTestCase {
  private let keys = SecureEnclaveKeyProvider(accessGroup: nil)
  private let store = SecureStore(accessGroup: nil)
  private let clusterID = UUID()
  private var tag: String { DeviceEnrollment.keyTag(clusterID) }
  private var account: String { DeviceEnrollment.chainAccount(clusterID) }

  override func tearDown() async throws {
    try keys.deleteKey(tag: tag)
    try keys.deleteKey(tag: tag + ".pending")
    try keys.deleteKey(tag: tag + ".other")
    try await store.delete(account: account)
  }

  private func publicBytes(_ key: SecKey) -> Data? {
    SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }

  /// Benennt einen Schlüssel um, ohne den alten zu löschen (Zustand nach Absturz in promoteKey).
  private func retag(_ key: SecKey, from: String, to: String) throws {
    let attrs = try XCTUnwrap(SecKeyCopyAttributes(key) as? [String: Any])
    let label = try XCTUnwrap(attrs[kSecAttrApplicationLabel as String] as? Data)
    let q: [String: Any] = [
      kSecClass as String: kSecClassKey,
      kSecAttrApplicationTag as String: Data(from.utf8),
      kSecAttrApplicationLabel as String: label,
      kSecUseDataProtectionKeychain as String: true,
    ]
    let status = SecItemUpdate(q as CFDictionary, [kSecAttrApplicationTag as String: Data(to.utf8)] as CFDictionary)
    XCTAssertEqual(status, errSecSuccess)
  }

  /// Kette [Blatt für `key`, Test-CA] im Format der App ablegen (über enrollDevice
  /// mit einer Gegenstelle, die die CSR mit einer Test-CA signiert).
  private struct LocalCA: DeviceEnroller {
    let caKey = P256.Signing.PrivateKey()
    func enroll(csr: Data, accessToken: String) async throws -> (chainDER: [Data], notAfter: Date) {
      let req = try CertificateSigningRequest(derEncoded: Array(csr))
      let name = try DistinguishedName { CommonName("test enrollment CA") }
      let notAfter = Date().addingTimeInterval(86400)
      let ca = try Certificate(
        version: .v3, serialNumber: .init(), publicKey: .init(caKey.publicKey),
        notValidBefore: Date().addingTimeInterval(-60), notValidAfter: notAfter,
        issuer: name, subject: name, signatureAlgorithm: .ecdsaWithSHA256,
        extensions: try Certificate.Extensions { Critical(BasicConstraints.isCertificateAuthority(maxPathLength: nil)) },
        issuerPrivateKey: .init(caKey))
      let leaf = try Certificate(
        version: .v3, serialNumber: .init(), publicKey: req.publicKey,
        notValidBefore: Date().addingTimeInterval(-60), notValidAfter: notAfter,
        issuer: name, subject: try DistinguishedName { CommonName("kube-pulse device") },
        signatureAlgorithm: .ecdsaWithSHA256,
        extensions: try Certificate.Extensions { Critical(BasicConstraints.notCertificateAuthority) },
        issuerPrivateKey: .init(caKey))
      func der(_ c: Certificate) throws -> Data { var s = DER.Serializer(); try s.serialize(c); return Data(s.serializedBytes) }
      return ([try der(leaf), try der(ca)], notAfter)
    }
  }

  func testIdentityPicksMatchingKeyOfTwoAndRepairs() async throws {
    let enrollment = DeviceEnrollment(keys: keys, store: store, enroller: { _ in LocalCA() })
    let config = ClusterConfig(
      id: clusterID, name: "t", addr: "agent.example:443", enrollAddr: "agent.example:8443",
      issuer: URL(string: "https://idp.example/realms/x")!, clientID: "app", serverCADER: Data([1]))
    try await enrollment.enrollDevice(config: config, accessToken: "t")
    let current = try XCTUnwrap(try keys.key(tag: tag))

    // Zweiter (veralteter) SE-Schlüssel unter demselben Tag.
    let stale = try keys.createKey(tag: tag + ".other")
    try retag(stale, from: tag + ".other", to: tag)
    XCTAssertEqual(try keys.keys(tag: tag).count, 2)

    let id = try await enrollment.identity(for: clusterID)
    var key: SecKey?
    XCTAssertEqual(SecIdentityCopyPrivateKey(id.identity, &key), errSecSuccess)
    let k = try XCTUnwrap(key)
    XCTAssertEqual(publicBytes(k), publicBytes(current))
    let attrs = try XCTUnwrap(SecKeyCopyAttributes(k) as? [String: Any])
    XCTAssertEqual(attrs[kSecAttrTokenID as String] as? String, kSecAttrTokenIDSecureEnclave as String)

    let left = try keys.keys(tag: tag)
    XCTAssertEqual(left.count, 1, "nicht passender Schlüssel wird gelöscht")
    XCTAssertEqual(publicBytes(left[0]), publicBytes(current))
  }

  func testNoMatchingKeyNeedsReEnroll() async throws {
    let enrollment = DeviceEnrollment(keys: keys, store: store, enroller: { _ in LocalCA() })
    let config = ClusterConfig(
      id: clusterID, name: "t", addr: "agent.example:443", enrollAddr: "agent.example:8443",
      issuer: URL(string: "https://idp.example/realms/x")!, clientID: "app", serverCADER: Data([1]))
    try await enrollment.enrollDevice(config: config, accessToken: "t")
    try keys.deleteKey(tag: tag)
    _ = try keys.createKey(tag: tag)  // anderer Schlüssel, Kette passt nicht

    do {
      _ = try await enrollment.identity(for: clusterID)
      XCTFail("erwartet: reEnrollNeeded")
    } catch {
      XCTAssertEqual(error as? DeviceIdentityError, .reEnrollNeeded)
    }
  }
}
