import CryptoKit
import Foundation
import X509

/// Warum die Server-CA eines v2-Links nicht übernommen wurde.
public enum ServerCAFetchError: Error, Equatable, Sendable {
  /// Der Agent schickt keine CA in seiner Kette mit.
  case notSent
  /// Eine CA ist da, passt aber nicht zum Fingerabdruck (oder das Zertifikat des Agenten nicht zu ihr).
  case mismatch
  /// Agent nicht erreichbar.
  case unreachable
}

/// Wählt aus der vom Agenten gesendeten Kette die CA mit dem Fingerabdruck aus dem Link.
/// Verglichen wird der SHA-256 über die kompletten DER-Bytes; das gefundene Zertifikat muss
/// eine CA sein (BasicConstraints CA:true). Ob das Zertifikat des Agenten von ihr stammt,
/// prüft der Aufrufer danach mit ihr als einzigem Anker.
public enum ServerCAPick {
  public static func pick(chainDER: [Data], expectedSHA256: Data) throws(ServerCAFetchError) -> Data {
    var sawCA = false
    for der in chainDER {
      guard isCA(der) else { continue }
      sawCA = true
      if Data(SHA256.hash(data: der)) == expectedSHA256 { return der }
    }
    throw sawCA ? .mismatch : .notSent
  }

  private static func isCA(_ der: Data) -> Bool {
    guard let cert = try? Certificate(derEncoded: Array(der)),
          let bc = try? cert.extensions.basicConstraints, case .isCertificateAuthority = bc
    else { return false }
    return true
  }
}
