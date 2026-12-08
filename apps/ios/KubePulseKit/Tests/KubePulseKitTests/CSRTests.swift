import CryptoKit
import Foundation
import Security
import SwiftASN1
import Testing
import X509
@testable import KubePulseKit

// Schlüssel nur für diese Tests: nicht permanent (kSecAttrIsPermanent false),
// verfallen mit dem Prozess. Der Software-Schlüssel entsteht ausschließlich im
// Test-Target; die Bibliothek selbst erzeugt Software-Schlüssel nur im Simulator.
private func ephemeralKey(secureEnclave: Bool, bits: Int = 256, type: CFString = kSecAttrKeyTypeECSECPrimeRandom) throws -> SecKey {
  var attrs: [String: Any] = [
    kSecAttrKeyType as String: type,
    kSecAttrKeySizeInBits as String: bits,
    kSecPrivateKeyAttrs as String: [kSecAttrIsPermanent as String: false],
  ]
  if secureEnclave {
    var err: Unmanaged<CFError>?
    guard let access = SecAccessControlCreateWithFlags(nil, kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly, .privateKeyUsage, &err) else {
      throw err!.takeRetainedValue() as Error
    }
    attrs[kSecAttrTokenID as String] = kSecAttrTokenIDSecureEnclave
    attrs[kSecPrivateKeyAttrs as String] = [kSecAttrIsPermanent as String: false, kSecAttrAccessControl as String: access]
  }
  var err: Unmanaged<CFError>?
  guard let key = SecKeyCreateRandomKey(attrs as CFDictionary, &err) else { throw err!.takeRetainedValue() as Error }
  return key
}

/// Prüft eine CSR wie die Gegenseite: DER parsen, Signatur mit dem enthaltenen
/// Schlüssel prüfen, P-256 und ecdsaWithSHA256 verlangen, Subject leer.
private func assertValidP256CSR(_ der: Data, matches key: SecKey) throws {
  let csr = try CertificateSigningRequest(derEncoded: Array(der))
  #expect(csr.publicKey.isValidSignature(csr.signature, for: csr))
  #expect(csr.signatureAlgorithm == .ecdsaWithSHA256)
  #expect(csr.subject == DistinguishedName())
  let p256 = try #require(P256.Signing.PublicKey(csr.publicKey))
  // Der öffentliche Schlüssel in der CSR ist der des übergebenen Schlüssels.
  let pub = try #require(SecKeyCopyPublicKey(key))
  let x963 = try #require(SecKeyCopyExternalRepresentation(pub, nil)) as Data
  #expect(p256.x963Representation == x963)
}

@Suite struct CSRTests {
  @Test func softwareP256KeyYieldsValidPKCS10() throws {
    let key = try ephemeralKey(secureEnclave: false)
    try assertValidP256CSR(try CSR.make(key: key), matches: key)
  }

  // Läuft auf Macs mit Secure Enclave (Apple Silicon, T2); sonst sichtbar übersprungen.
  @Test(.enabled(if: SecureEnclave.isAvailable, "kein Secure Enclave auf diesem Rechner"))
  func secureEnclaveKeyYieldsValidPKCS10() throws {
    let key = try ephemeralKey(secureEnclave: true)
    let der = try CSR.make(key: key)
    try assertValidP256CSR(der, matches: key)
    #expect(der.count < 4096)
  }

  @Test func rejectsOtherCurves() throws {
    let key = try ephemeralKey(secureEnclave: false, bits: 384)
    #expect(throws: SecureStorageError.unsupportedKey) { try CSR.make(key: key) }
  }

  @Test func rejectsRSA() throws {
    let key = try ephemeralKey(secureEnclave: false, bits: 2048, type: kSecAttrKeyTypeRSA)
    #expect(throws: SecureStorageError.unsupportedKey) { try CSR.make(key: key) }
  }

  @Test func rejectsPublicKey() throws {
    let key = try ephemeralKey(secureEnclave: false)
    let pub = try #require(SecKeyCopyPublicKey(key))
    #expect(throws: SecureStorageError.unsupportedKey) { try CSR.make(key: pub) }
  }
}
