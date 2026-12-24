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

/// Klartext eines Hinweises der Art `cert` (`pushproto.CertDetails`): `k` (Art des Zertifikats, z. B. "kubelet"),
/// `n` (Fundort), `cn` (Common Name), `na` (Ablaufdatum `2006-01-02`, UTC). Gesäubert.
public struct CertDetails: Equatable, Sendable {
  public let kind: String
  public let name: String
  /// `nil` ohne gültiges Datum.
  public let notAfter: Date?

  static let maxField = 128

  public init(kind: String, name: String, notAfter: Date?) {
    self.kind = kind
    self.name = name
    self.notAfter = notAfter
  }

  /// Wirft, wenn es kein JSON-Objekt ist oder die Art fehlt.
  public init(json: Data) throws {
    guard let o = (try? JSONSerialization.jsonObject(with: json)) as? [String: Any] else {
      throw NoticeCipher.NoticeError(reason: "not json")
    }
    func text(_ k: String) -> String { PushText.sanitise((o[k] as? String) ?? "", max: Self.maxField) }
    let kind = text("k")
    guard !kind.isEmpty else { throw NoticeCipher.NoticeError(reason: "no kind") }
    self.init(kind: kind, name: text("n"), notAfter: Self.date(text("na")))
  }

  /// `2006-01-02` als Mitternacht UTC; sonst `nil`.
  static func date(_ s: String) -> Date? {
    let parts = s.split(separator: "-", omittingEmptySubsequences: false)
    guard parts.count == 3, parts[0].count == 4, parts[1].count == 2, parts[2].count == 2,
      let y = Int(parts[0]), let m = Int(parts[1]), let d = Int(parts[2])
    else { return nil }
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = TimeZone(identifier: "UTC") ?? .gmt
    let c = DateComponents(year: y, month: m, day: d)
    guard let date = cal.date(from: c), cal.dateComponents([.year, .month, .day], from: date) == c else { return nil }
    return date
  }
}

/// Klartext eines Hinweises der Art `node` (`pushproto.NodeDetails`): `n` (Name), `t` (Zeit des Verschwindens,
/// RFC 3339), `s` (`ready` oder `notready`), `m` (Minuten nicht bereit, 0 wenn bereit), `u` (ohne vorheriges
/// Sperren). Gesäubert.
public struct NodeDetails: Equatable, Sendable {
  public let name: String
  /// `nil` ohne gültige Zeit.
  public let lostAt: Date?
  public let wasReady: Bool
  public let notReadyMinutes: Int
  public let unplanned: Bool

  static let maxField = 128
  /// Der Name im Hinweis wie in der Detailzeile (`PushText.maxDetailName`) und in der Android-App.
  static let maxNodeName = 64
  static let maxMinutes = 1_000_000

  public init(name: String, lostAt: Date?, wasReady: Bool, notReadyMinutes: Int, unplanned: Bool) {
    self.name = name
    self.lostAt = lostAt
    self.wasReady = wasReady
    self.notReadyMinutes = notReadyMinutes
    self.unplanned = unplanned
  }

  /// Wirft, wenn es kein JSON-Objekt ist oder der Name fehlt.
  public init(json: Data) throws {
    guard let o = (try? JSONSerialization.jsonObject(with: json)) as? [String: Any] else {
      throw NoticeCipher.NoticeError(reason: "not json")
    }
    func text(_ k: String) -> String { PushText.sanitise((o[k] as? String) ?? "", max: Self.maxField) }
    let name = PushText.sanitise((o["n"] as? String) ?? "", max: Self.maxNodeName)
    guard !name.isEmpty else { throw NoticeCipher.NoticeError(reason: "no name") }
    let minutes = (o["m"] as? NSNumber).map { Int(truncating: $0) } ?? 0
    self.init(
      name: name, lostAt: ISO8601DateFormatter().date(from: text("t")), wasReady: (o["s"] as? String) == "ready",
      notReadyMinutes: min(max(0, minutes), Self.maxMinutes), unplanned: (o["u"] as? Bool) ?? true)
  }
}

/// Klartext eines Hinweises der Art `support` (`pushproto.SupportDetails`): `v` (Nebenversion, „1.35“), `e` (letzter Tag
/// mit Support, `2006-01-02`, UTC). Gesäubert.
public struct SupportDetails: Equatable, Sendable {
  public let version: String
  /// Mitternacht UTC des letzten Tages mit Support.
  public let ends: Date

  static let maxVersion = 32

  public init(version: String, ends: Date) {
    self.version = version
    self.ends = ends
  }

  /// Wirft, wenn es kein JSON-Objekt ist oder Version oder Datum fehlen.
  public init(json: Data) throws {
    guard let o = (try? JSONSerialization.jsonObject(with: json)) as? [String: Any] else {
      throw NoticeCipher.NoticeError(reason: "not json")
    }
    let version = PushText.sanitise((o["v"] as? String) ?? "", max: Self.maxVersion)
    guard !version.isEmpty, let ends = CertDetails.date((o["e"] as? String) ?? "") else {
      throw NoticeCipher.NoticeError(reason: "no version or date")
    }
    self.init(version: version, ends: ends)
  }
}
