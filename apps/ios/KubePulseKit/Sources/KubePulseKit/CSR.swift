import Foundation
import Security
import SwiftASN1
import X509

/// Certificate Signing Request (PKCS#10) für die Geräteanmeldung.
public enum CSR {
  /// Erzeugt eine PKCS#10-CSR (DER) für einen privaten EC-P-256-Schlüssel,
  /// signiert mit ecdsaWithSHA256 durch den Schlüssel selbst (bei einem
  /// Secure-Enclave-Schlüssel signiert die SE; der Schlüssel verlässt sie nicht).
  /// Subject bleibt leer: der Agent setzt die Identität aus dem Token.
  public static func make(key: SecKey) throws -> Data {
    guard isPrivateP256(key) else { throw SecureStorageError.unsupportedKey }
    do {
      let csr = try CertificateSigningRequest(
        version: .v1,
        subject: DistinguishedName(),
        privateKey: try Certificate.PrivateKey(key),
        attributes: CertificateSigningRequest.Attributes(),
        signatureAlgorithm: .ecdsaWithSHA256)
      var ser = DER.Serializer()
      try ser.serialize(csr)
      return Data(ser.serializedBytes)
    } catch {
      // swift-certificates verpackt den CFError von SecKeyCreateSignature in
      // CertificateError(reason: String); ein OSStatus ist hier nicht mehr
      // verfügbar. Ursache nicht weiterreichen (könnte Schlüsseldetails enthalten).
      throw SecureStorageError.csrFailed
    }
  }

  static func isPrivateP256(_ key: SecKey) -> Bool {
    guard let attrs = SecKeyCopyAttributes(key) as? [String: Any] else { return false }
    let type = attrs[kSecAttrKeyType as String] as? String
    let cls = attrs[kSecAttrKeyClass as String] as? String
    let bits = (attrs[kSecAttrKeySizeInBits as String] as? NSNumber)?.intValue
    return type == (kSecAttrKeyTypeECSECPrimeRandom as String)
      && cls == (kSecAttrKeyClassPrivate as String)
      && bits == 256
  }
}
