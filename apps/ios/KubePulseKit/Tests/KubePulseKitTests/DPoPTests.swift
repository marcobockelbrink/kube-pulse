import CryptoKit
import Foundation
import Security
import Testing
@testable import KubePulseKit

/// Gemeinsamer Testvektor mit dem Go-Agenten (internal/auth/jwk_test.go).
private struct ThumbprintVector: Decodable {
  struct JWK: Decodable { let crv, kty, x, y: String }
  let privateScalarHex: String
  let jwk: JWK
  let canonicalJSON: String
  let thumbprint: String

  static func load() throws -> ThumbprintVector {
    // apps/ios/KubePulseKit/Tests/KubePulseKitTests/DPoPTests.swift → Repo-Wurzel
    let root = URL(fileURLWithPath: #filePath)
      .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
      .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    let data = try Data(contentsOf: root.appendingPathComponent("testdata/dpop/thumbprint.json"))
    return try JSONDecoder().decode(ThumbprintVector.self, from: data)
  }
}

func b64urlDecode(_ s: some StringProtocol) -> Data? {
  var b = s.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
  while b.count % 4 != 0 { b += "=" }
  return Data(base64Encoded: b)
}

private func hexBytes(_ s: String) -> Data {
  var out = Data()
  var i = s.startIndex
  while i < s.endIndex {
    let j = s.index(i, offsetBy: 2)
    out.append(UInt8(s[i..<j], radix: 16)!)
    i = j
  }
  return out
}

/// Zerlegt einen DPoP-Nachweis in Header, Claims, Signatur-Eingabe und Signatur.
struct DecodedProof {
  let header: [String: Any]
  let claims: [String: Any]
  let signingInput: Data
  let signature: Data

  init(_ jws: String) throws {
    let parts = jws.split(separator: ".", omittingEmptySubsequences: false)
    try #require(parts.count == 3)
    let h = try #require(b64urlDecode(parts[0])), c = try #require(b64urlDecode(parts[1]))
    header = try #require(try JSONSerialization.jsonObject(with: h) as? [String: Any])
    claims = try #require(try JSONSerialization.jsonObject(with: c) as? [String: Any])
    signingInput = Data("\(parts[0]).\(parts[1])".utf8)
    signature = try #require(b64urlDecode(parts[2]))
  }
}

@Suite struct DPoPTests {
  @Test func thumbprintMatchesSharedVector() throws {
    let v = try ThumbprintVector.load()
    let x = try #require(b64urlDecode(v.jwk.x)), y = try #require(b64urlDecode(v.jwk.y))
    #expect(x.count == 32 && x.first == 0, "Vektor prüft feste Breite (führende Null)")
    // Öffentlicher Schlüssel aus x/y des Vektors.
    let pub = try #require(SecKeyCreateWithData(
      Data([0x04]) + x + y as CFData,
      [kSecAttrKeyType: kSecAttrKeyTypeECSECPrimeRandom, kSecAttrKeyClass: kSecAttrKeyClassPublic] as CFDictionary,
      nil))
    #expect(try DPoPSigner.thumbprint(publicKey: pub) == v.thumbprint)
    #expect(DPoPSigner.canonicalJWK(x: x, y: y) == v.canonicalJSON)

    // Derselbe Schlüssel als privater (x||y||d): jkt des Signierers.
    let d = hexBytes(v.privateScalarHex)
    let priv = try #require(SecKeyCreateWithData(
      Data([0x04]) + x + y + d as CFData,
      [kSecAttrKeyType: kSecAttrKeyTypeECSECPrimeRandom, kSecAttrKeyClass: kSecAttrKeyClassPrivate] as CFDictionary,
      nil))
    #expect(try DPoPSigner(key: priv).jkt == v.thumbprint)
  }

  @Test func proofHeaderAndClaims() throws {
    let key = try ephemeralSoftwareKey()
    let now = Date(timeIntervalSince1970: 1_800_000_123.7)
    let signer = try DPoPSigner(key: key, now: { now })
    let url = URL(string: "https://idp.example.test:8443/realms/x/protocol/openid-connect/token?a=b#frag")!
    let p = try DecodedProof(try signer.proof(method: "POST", url: url, nonce: nil))

    #expect(p.header["typ"] as? String == "dpop+jwt")
    #expect(p.header["alg"] as? String == "ES256")
    let jwk = try #require(p.header["jwk"] as? [String: String])
    #expect(Set(jwk.keys) == ["kty", "crv", "x", "y"], "nur öffentliche Teile, kein d")
    #expect(jwk["kty"] == "EC")
    #expect(jwk["crv"] == "P-256")
    let pub = try #require(SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?)
    #expect(b64urlDecode(jwk["x"]!) == pub[1..<33])
    #expect(b64urlDecode(jwk["y"]!) == pub[33..<65])

    #expect(p.claims["htm"] as? String == "POST")
    #expect(p.claims["htu"] as? String == "https://idp.example.test:8443/realms/x/protocol/openid-connect/token")
    #expect(p.claims["iat"] as? Int == 1_800_000_123)
    #expect(p.claims["nonce"] == nil)
    let jti = try #require(p.claims["jti"] as? String)
    #expect(b64urlDecode(jti)?.count == 16)
    #expect(Set(p.claims.keys) == ["jti", "htm", "htu", "iat"])

    let withNonce = try DecodedProof(try signer.proof(method: "POST", url: url, nonce: "n-1"))
    #expect(withNonce.claims["nonce"] as? String == "n-1")
    #expect(withNonce.claims["jti"] as? String != jti, "jti je Nachweis neu")
  }

  @Test func proofSignatureIsRawES256AndVerifies() throws {
    let key = try ephemeralSoftwareKey()
    let signer = try DPoPSigner(key: key)
    for _ in 0..<20 {  // verschiedene r/s-Längen im DER (führende Nullen)
      let p = try DecodedProof(try signer.proof(method: "POST", url: URL(string: "https://idp.example.test/t")!, nonce: nil))
      #expect(p.signature.count == 64, "JWS ES256: r||s je 32 Byte, kein DER")
      let der = try P256.Signing.ECDSASignature(rawRepresentation: p.signature).derRepresentation
      let pub = try #require(SecKeyCopyPublicKey(key))
      var err: Unmanaged<CFError>?
      let ok = SecKeyVerifySignature(pub, .ecdsaSignatureMessageX962SHA256, p.signingInput as CFData, der as CFData, &err)
      err?.release()
      #expect(ok)
    }
  }

  @Test func derToRawPadsAndStrips() throws {
    // r mit führender 0x00 (33 Byte), s kurz (31 Byte) → je 32 Byte.
    let r = Data([0x00, 0x80] + [UInt8](repeating: 1, count: 31))
    let s = Data([UInt8](repeating: 2, count: 31))
    let der = Data([0x30, UInt8(2 + r.count + 2 + s.count), 0x02, UInt8(r.count)]) + r + Data([0x02, UInt8(s.count)]) + s
    let raw = try DPoPSigner.rawSignature(fromDER: der)
    #expect(raw.count == 64)
    #expect(raw.prefix(32) == r.dropFirst())
    #expect(raw.suffix(32) == Data([0]) + s)
    for bad in [Data(), Data([0x30, 0x00]), der.dropLast(), Data([0x31]) + der.dropFirst()] {
      #expect(throws: DPoPError.invalidSignature) { try DPoPSigner.rawSignature(fromDER: bad) }
    }
  }

  @Test func nonP256KeyIsRejected() throws {
    var err: Unmanaged<CFError>?
    let rsa = try #require(SecKeyCreateRandomKey(
      [kSecAttrKeyType: kSecAttrKeyTypeRSA, kSecAttrKeySizeInBits: 2048] as CFDictionary, &err))
    #expect(throws: DPoPError.unsupportedKey) { try DPoPSigner(key: rsa) }
  }

  @Test func targetMustBeAbsolute() throws {
    let signer = try DPoPSigner(key: try ephemeralSoftwareKey())
    #expect(throws: DPoPError.invalidURL) { try signer.proof(method: "POST", url: URL(string: "/token")!, nonce: nil) }
  }

  @Test func signerDoesNotPrintKey() throws {
    let signer = try DPoPSigner(key: try ephemeralSoftwareKey())
    for s in [String(describing: signer), String(reflecting: signer)] {
      #expect(!s.contains("SecKey"))
    }
  }
}
