import CryptoKit
import Foundation
import KubePulseKit
import Security
import SwiftASN1
import X509
import XCTest

// Läuft im Simulator mit echtem Secure-Enclave-Anbieter und echter Keychain:
// ein Schlüssel je Anmeldedienst (`key.<issuerID>`), geteilt von allen
// Clustern dieses Issuers, signiert auch die DPoP-Nachweise.
final class DeviceIdentityKeychainTests: XCTestCase {
  private let keys = SecureEnclaveKeyProvider(accessGroup: nil)
  private let store = SecureStore(accessGroup: nil)
  private var issuer = URL(string: "https://idp.example/realms/x")!
  private var first: ClusterConfig!
  private var second: ClusterConfig!
  private var tag: String { DeviceEnrollment.keyTag(issuer: issuer) }

  override func setUp() async throws {
    issuer = URL(string: "https://idp.example/realms/test-\(UUID().uuidString)")!
    first = ClusterConfig(
      name: "a", addr: "a.example:443", enrollAddr: "a.example:8443", issuer: issuer, clientID: "app", serverCADER: Data([1]))
    second = ClusterConfig(
      name: "b", addr: "b.example:443", enrollAddr: "b.example:8443", issuer: issuer, clientID: "app", serverCADER: Data([1]))
  }

  override func tearDown() async throws {
    try keys.deleteKey(tag: tag)
    try await store.delete(account: DeviceEnrollment.chainAccount(first.id))
    try await store.delete(account: DeviceEnrollment.chainAccount(second.id))
  }

  private func publicBytes(_ key: SecKey) -> Data? {
    SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }

  private func privateKey(_ id: DeviceIdentity) throws -> SecKey {
    var key: SecKey?
    XCTAssertEqual(SecIdentityCopyPrivateKey(id.identity, &key), errSecSuccess)
    return try XCTUnwrap(key)
  }

  /// Kette [Blatt für `key`, Test-CA] im Format der App ablegen (über enrollDevice
  /// mit einer Gegenstelle, die die CSR mit einer Test-CA signiert).
  private struct LocalCA: DeviceEnroller {
    let caKey = P256.Signing.PrivateKey()
    func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date) {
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

  func testClustersOfOneIssuerShareSecureEnclaveKeyAndSignDPoP() async throws {
    let enrollment = DeviceEnrollment(keys: keys, store: store, enroller: { _ in LocalCA() })
    let signer = try await enrollment.signer(for: issuer)
    try await enrollment.enrollDevice(config: first, accessToken: "t", idToken: nil)
    try await enrollment.enrollDevice(config: second, accessToken: "t", idToken: nil)

    XCTAssertEqual(try keys.keys(tag: tag).count, 1, "ein Schlüssel je Issuer")
    let k1 = try privateKey(try await enrollment.identity(for: first))
    let k2 = try privateKey(try await enrollment.identity(for: second))
    XCTAssertEqual(publicBytes(k1), publicBytes(k2))
    let attrs = try XCTUnwrap(SecKeyCopyAttributes(k1) as? [String: Any])
    XCTAssertEqual(attrs[kSecAttrTokenID as String] as? String, kSecAttrTokenIDSecureEnclave as String)
    XCTAssertEqual(try DPoPSigner(key: k1).jkt, signer.jkt)

    // DPoP-Nachweis mit dem SE-Schlüssel: raw r||s, mit SecKeyVerifySignature prüfbar.
    let proof = try signer.proof(method: "POST", url: URL(string: "https://idp.example/token")!, nonce: nil)
    let parts = proof.split(separator: ".")
    XCTAssertEqual(parts.count, 3)
    var b64 = parts[2].replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
    while b64.count % 4 != 0 { b64 += "=" }
    let raw = try XCTUnwrap(Data(base64Encoded: b64))
    XCTAssertEqual(raw.count, 64)
    let der = try P256.Signing.ECDSASignature(rawRepresentation: raw).derRepresentation
    XCTAssertTrue(SecKeyVerifySignature(
      try XCTUnwrap(SecKeyCopyPublicKey(k1)), .ecdsaSignatureMessageX962SHA256,
      Data("\(parts[0]).\(parts[1])".utf8) as CFData, der as CFData, nil))
  }

  func testRemovingFirstKeepsKeyRemovingLastDeletesIt() async throws {
    let enrollment = DeviceEnrollment(keys: keys, store: store, enroller: { _ in LocalCA() })
    try await enrollment.enrollDevice(config: first, accessToken: "t", idToken: nil)
    try await enrollment.enrollDevice(config: second, accessToken: "t", idToken: nil)

    try await enrollment.removeIdentity(for: first, lastOfIssuer: false)
    XCTAssertNotNil(try keys.key(tag: tag))
    _ = try await enrollment.identity(for: second)

    try await enrollment.removeIdentity(for: second, lastOfIssuer: true)
    XCTAssertNil(try keys.key(tag: tag))
  }

  func testStaleChainNeedsReEnrollAndKeepsSharedKey() async throws {
    let enrollment = DeviceEnrollment(keys: keys, store: store, enroller: { _ in LocalCA() })
    try await enrollment.enrollDevice(config: first, accessToken: "t", idToken: nil)
    try keys.deleteKey(tag: tag)
    let other = try keys.createKey(tag: tag)  // anderer Schlüssel, Kette passt nicht

    do {
      _ = try await enrollment.identity(for: first)
      XCTFail("erwartet: reEnrollNeeded")
    } catch {
      XCTAssertEqual(error as? DeviceIdentityError, .reEnrollNeeded)
    }
    XCTAssertEqual(publicBytes(try XCTUnwrap(try keys.key(tag: tag))), publicBytes(other), "nichts gelöscht")
  }

  func testWipeRemovesAllAppKeychainItems() async throws {
    let enrollment = DeviceEnrollment(keys: keys, store: store, enroller: { _ in LocalCA() })
    try await enrollment.enrollDevice(config: first, accessToken: "t", idToken: nil)
    _ = try keys.createKey(tag: tag + ".pending")
    try await store.save(Data("x".utf8), account: "token." + issuer.absoluteString)
    try await store.save(Data("1".utf8), account: "unbound." + issuer.absoluteString)

    try KeychainWipe.wipe(accessGroup: nil)

    XCTAssertNil(try keys.key(tag: tag))
    XCTAssertNil(try keys.key(tag: tag + ".pending"))
    let chain = try await store.load(account: DeviceEnrollment.chainAccount(first.id))
    let token = try await store.load(account: "token." + issuer.absoluteString)
    let consent = try await store.load(account: "unbound." + issuer.absoluteString)
    XCTAssertNil(chain)
    XCTAssertNil(token)
    XCTAssertNil(consent)
  }
}
