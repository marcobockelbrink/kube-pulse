import CryptoKit
import Foundation

/// Öffnet den Kurztext eines Hinweises wie `pushproto.OpenNotice` (Go): Base64(Nonce(12) ‖ Ciphertext ‖ Tag),
/// AES-256-GCM mit `detail_key`, AAD = cluster_id "/" kind.
public enum NoticeCipher {
  public struct NoticeError: Error, Equatable { public let reason: String }

  /// Längster angenommener Blob (Zeichen), wie `pushproto.MaxNoticeBlob`.
  public static let maxBlob = 256

  public static func open(key: Data, clusterID: String, kind: String, blob: String) throws -> Data {
    guard key.count == 32 else { throw NoticeError(reason: "bad key") }
    guard blob.count <= maxBlob, let raw = Data(base64Encoded: blob) else { throw NoticeError(reason: "not base64") }
    guard raw.count >= 12 + 16 else { throw NoticeError(reason: "too short") }
    do {
      let box = try AES.GCM.SealedBox(combined: raw)
      return try AES.GCM.open(box, using: SymmetricKey(data: key), authenticating: Data("\(clusterID)/\(kind)".utf8))
    } catch {
      throw NoticeError(reason: "do not authenticate")
    }
  }
}

/// Klartext eines Hinweises der Art `cve` (`pushproto.CVEDetails`): `id`, `c` (Komponente), `s` (Stufe),
/// `v` (aktuelle Versionen, z. B. "1.31.2×3,1.31.4×1"), `f` (behoben in, kommagetrennt). Gesäubert.
public struct CVEDetails: Equatable, Sendable {
  public let id: String
  public let component: String
  /// `nil` bei unbekannter Stufe.
  public let level: CVELevel?
  public let current: String
  public let fixed: String

  static let maxField = 128

  public init(id: String, component: String, level: CVELevel?, current: String, fixed: String) {
    self.id = id
    self.component = component
    self.level = level
    self.current = current
    self.fixed = fixed
  }

  /// Wirft, wenn es kein JSON-Objekt ist oder die CVE-Nummer fehlt.
  public init(json: Data) throws {
    guard let o = (try? JSONSerialization.jsonObject(with: json)) as? [String: Any] else {
      throw NoticeCipher.NoticeError(reason: "not json")
    }
    func text(_ k: String) -> String { PushText.sanitise((o[k] as? String) ?? "", max: Self.maxField) }
    let id = text("id")
    guard !id.isEmpty else { throw NoticeCipher.NoticeError(reason: "no id") }
    self.init(
      id: id, component: text("c"), level: CVELevel(rawValue: (o["s"] as? String) ?? ""), current: text("v"),
      fixed: text("f"))
  }
}
