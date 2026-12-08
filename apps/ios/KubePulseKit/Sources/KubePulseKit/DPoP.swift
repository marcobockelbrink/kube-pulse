import CryptoKit
import Foundation
import Security

/// Fehler beim Erzeugen eines DPoP-Nachweises. Enthält nie Schlüssel oder Nachweise.
public enum DPoPError: Error, Equatable, Sendable {
  /// Kein EC-P-256-Schlüssel (oder öffentlicher Teil nicht lesbar).
  case unsupportedKey
  /// Ziel ist keine absolute URL.
  case invalidURL
  /// Signieren gescheitert oder Signatur unlesbar.
  case invalidSignature
  /// Zufallsquelle des Systems lieferte keine Bytes.
  case randomUnavailable
}

/// DPoP-Nachweise (RFC 9449) mit dem Geräteschlüssel eines Anmeldedienstes:
/// JWS `typ: dpop+jwt`, ES256, `jwk` = öffentlicher Schlüssel (nur `kty`,
/// `crv`, `x`, `y`), Claims `jti`, `htm`, `htu` (ohne Query und Fragment),
/// `iat`, optional `nonce`. Wie `internal/cli/dpop.go`.
///
/// Der private Schlüssel bleibt im Secure Enclave; signiert wird mit
/// `SecKeyCreateSignature`. Nachweise und Schlüssel nie protokollieren.
public struct DPoPSigner: @unchecked Sendable, CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
  // @unchecked: SecKey ist ein unveränderliches CF-Objekt und threadsicher nutzbar.
  private let key: SecKey
  private let x: Data
  private let y: Data
  private let now: @Sendable () -> Date
  /// JWK-Fingerabdruck (RFC 7638) des öffentlichen Schlüssels, base64url;
  /// erscheint im Token als `cnf.jkt` und in der Autorisierung als `dpop_jkt`.
  public let jkt: String

  /// - Throws: `DPoPError.unsupportedKey`, wenn `key` kein EC-P-256-Schlüssel ist.
  public init(key: SecKey, now: @escaping @Sendable () -> Date = { Date() }) throws {
    guard let pub = SecKeyCopyPublicKey(key) else { throw DPoPError.unsupportedKey }
    let (x, y) = try Self.coordinates(pub)
    self.key = key
    self.x = x
    self.y = y
    self.now = now
    jkt = Self.thumbprint(x: x, y: y)
  }

  /// RFC-7638-Fingerabdruck eines öffentlichen EC-P-256-Schlüssels.
  public static func thumbprint(publicKey: SecKey) throws -> String {
    let (x, y) = try coordinates(publicKey)
    return thumbprint(x: x, y: y)
  }

  /// Nachweis für eine Anfrage `method` an `url`.
  public func proof(method: String, url: URL, nonce: String?) throws -> String {
    let header = Header(jwk: JWK(x: Self.base64URL(x), y: Self.base64URL(y)))
    let claims = Claims(
      jti: Self.base64URL(try Self.random(16)), htm: method, htu: try Self.htu(url),
      iat: Int64(now().timeIntervalSince1970.rounded(.down)), nonce: nonce)
    let enc = JSONEncoder()
    enc.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
    let signingInput = Self.base64URL(try enc.encode(header)) + "." + Self.base64URL(try enc.encode(claims))
    var err: Unmanaged<CFError>?
    guard let der = SecKeyCreateSignature(
      key, .ecdsaSignatureMessageX962SHA256, Data(signingInput.utf8) as CFData, &err) as Data?
    else {
      err?.release()
      throw DPoPError.invalidSignature
    }
    return signingInput + "." + Self.base64URL(try Self.rawSignature(fromDER: der))
  }

  public var description: String { "DPoPSigner(jkt: \(jkt))" }
  public var debugDescription: String { description }
  public var customMirror: Mirror { Mirror(self, children: ["jkt": jkt]) }

  // MARK: intern

  private struct JWK: Encodable {
    var kty = "EC", crv = "P-256"
    let x: String, y: String
  }

  private struct Header: Encodable {
    var typ = "dpop+jwt", alg = "ES256"
    let jwk: JWK
  }

  private struct Claims: Encodable {
    let jti: String, htm: String, htu: String
    let iat: Int64
    let nonce: String?
  }

  /// x und y (je 32 Byte) aus der X9.63-Form `04 || x || y`.
  private static func coordinates(_ pub: SecKey) throws -> (Data, Data) {
    guard let attrs = SecKeyCopyAttributes(pub) as? [String: Any],
      attrs[kSecAttrKeyType as String] as? String == kSecAttrKeyTypeECSECPrimeRandom as String,
      let raw = SecKeyCopyExternalRepresentation(pub, nil) as Data?, raw.count == 65, raw.first == 0x04
    else { throw DPoPError.unsupportedKey }
    let b = [UInt8](raw)
    return (Data(b[1..<33]), Data(b[33..<65]))
  }

  /// Kanonisches JWK nach RFC 7638 (Mitglieder sortiert, ohne Leerzeichen).
  static func canonicalJWK(x: Data, y: Data) -> String {
    #"{"crv":"P-256","kty":"EC","x":"\#(base64URL(x))","y":"\#(base64URL(y))"}"#
  }

  private static func thumbprint(x: Data, y: Data) -> String {
    base64URL(Data(SHA256.hash(data: Data(canonicalJWK(x: x, y: y).utf8))))
  }

  /// `htu`: Ziel ohne Query und Fragment (RFC 9449 §4.2).
  static func htu(_ url: URL) throws -> String {
    guard var c = URLComponents(url: url, resolvingAgainstBaseURL: true), c.scheme != nil,
      c.host?.isEmpty == false
    else { throw DPoPError.invalidURL }
    c.query = nil
    c.fragment = nil
    guard let s = c.string else { throw DPoPError.invalidURL }
    return s
  }

  /// ECDSA-Signatur von DER (`SEQUENCE { INTEGER r, INTEGER s }`) nach JWS
  /// ES256: `r || s`, je 32 Byte, vorne mit Nullen aufgefüllt.
  static func rawSignature(fromDER der: Data) throws -> Data {
    let b = [UInt8](der)
    var i = 0
    func length() throws -> Int {
      guard i < b.count else { throw DPoPError.invalidSignature }
      let first = Int(b[i])
      i += 1
      if first < 0x80 { return first }
      guard first == 0x81, i < b.count, b[i] >= 0x80 else { throw DPoPError.invalidSignature }
      defer { i += 1 }
      return Int(b[i])
    }
    func integer() throws -> [UInt8] {
      guard i < b.count, b[i] == 0x02 else { throw DPoPError.invalidSignature }
      i += 1
      let n = try length()
      guard n > 0, i + n <= b.count else { throw DPoPError.invalidSignature }
      var v = Array(b[i..<(i + n)])
      i += n
      while v.count > 1, v[0] == 0 { v.removeFirst() }
      guard v.count <= 32 else { throw DPoPError.invalidSignature }
      return [UInt8](repeating: 0, count: 32 - v.count) + v
    }
    guard b.first == 0x30 else { throw DPoPError.invalidSignature }
    i = 1
    let seq = try length()
    guard i + seq == b.count else { throw DPoPError.invalidSignature }
    let r = try integer(), s = try integer()
    guard i == b.count else { throw DPoPError.invalidSignature }
    return Data(r + s)
  }

  private static func random(_ n: Int) throws -> Data {
    var bytes = [UInt8](repeating: 0, count: n)
    guard SecRandomCopyBytes(kSecRandomDefault, n, &bytes) == errSecSuccess else { throw DPoPError.randomUnavailable }
    return Data(bytes)
  }

  static func base64URL(_ d: Data) -> String {
    d.base64EncodedString()
      .replacingOccurrences(of: "+", with: "-")
      .replacingOccurrences(of: "/", with: "_")
      .replacingOccurrences(of: "=", with: "")
  }
}
