import CryptoKit
import Foundation

/// Status in einer Push-Mitteilung (`st`).
public enum PushStatus: String, Sendable {
  case red, yellow, green
  /// Der Cluster meldet sich nicht (20 Minuten), ist nach der Schlafzeit nicht aufgewacht, meldet wieder.
  case unreachable
  case notAwake = "not_awake"
  case reachable
}

/// Daten einer Push-Mitteilung vom Relay (`cid`, `st`, `d`); nichts davon ist geheim
/// außer dem verschlüsselten Detailfeld.
public struct PushNotice: Equatable, Sendable {
  /// Längster angenommener Detail-Blob (Zeichen), wie `pushproto.MaxDetails`.
  public static let maxDetails = 2048

  public let clusterID: String
  /// `nil`: unbekannter oder fehlender Status (allgemeiner Text).
  public let status: PushStatus?
  public let details: String?

  public init(clusterID: String, status: PushStatus?, details: String?) {
    self.clusterID = clusterID
    self.status = status
    self.details = details
  }

  /// `nil`, wenn `cid` keine cluster_id (32 Klein-Hex) ist.
  public init?(userInfo: [AnyHashable: Any]) {
    guard let cid = userInfo["cid"] as? String, Self.isClusterID(cid) else { return nil }
    clusterID = cid
    status = (userInfo["st"] as? String).flatMap(PushStatus.init(rawValue:))
    if let d = userInfo["d"] as? String, !d.isEmpty, d.count <= Self.maxDetails { details = d } else { details = nil }
  }

  public static func isClusterID(_ s: String) -> Bool {
    s.utf8.count == 32 && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
  }
}

/// Entschlüsselte Kurzfassung einer Statusmeldung.
public struct PushDetails: Equatable, Sendable {
  public let nodesNotReady: Int
  public let podsCrashing: Int
  /// Pods, die nicht starten; 0 bei Agenten ohne das Feld.
  public let podsStuck: Int
  public let names: [String]

  public init(nodesNotReady: Int, podsCrashing: Int, podsStuck: Int = 0, names: [String]) {
    self.nodesNotReady = nodesNotReady
    self.podsCrashing = podsCrashing
    self.podsStuck = podsStuck
    self.names = names
  }
}

/// Öffnet das Detailfeld wie `pushproto.OpenDetails` (Go): Base64(Nonce(12) ‖ Ciphertext ‖ Tag),
/// AES-256-GCM, AAD = cluster_id.
public enum DetailCipher {
  public struct DetailError: Error, Equatable { public let reason: String }

  static let maxNames = 3

  public static func open(key: Data, clusterID: String, blob: String) throws -> PushDetails {
    guard key.count == 32 else { throw DetailError(reason: "bad key") }
    guard let raw = Data(base64Encoded: blob) else { throw DetailError(reason: "not base64") }
    guard raw.count >= 12 + 16 else { throw DetailError(reason: "too short") }
    let plain: Data
    do {
      let box = try AES.GCM.SealedBox(combined: raw)
      plain = try AES.GCM.open(box, using: SymmetricKey(data: key), authenticating: Data(clusterID.utf8))
    } catch {
      throw DetailError(reason: "do not authenticate")
    }
    return try parse(plain)
  }

  /// Wie `open`, aber `nil` bei fehlendem oder unbrauchbarem Blob (dann Text ohne Details).
  public static func openOrNil(key: Data, clusterID: String, blob: String?) -> PushDetails? {
    guard let blob, !blob.isEmpty else { return nil }
    return try? open(key: key, clusterID: clusterID, blob: blob)
  }

  private static func parse(_ plain: Data) throws -> PushDetails {
    guard let o = (try? JSONSerialization.jsonObject(with: plain)) as? [String: Any] else {
      throw DetailError(reason: "not json")
    }
    func count(_ name: String) -> Int {
      // Nur echte Zahlen (kein Bool, kein String); negativ → 0, wie Android.
      guard let n = o[name] as? NSNumber, CFGetTypeID(n) != CFBooleanGetTypeID() else { return 0 }
      return max(0, n.intValue)
    }
    let names = ((o["names"] as? [Any]) ?? []).compactMap { $0 as? String }.prefix(maxNames)
    return PushDetails(
      nodesNotReady: count("nodes_not_ready"), podsCrashing: count("pods_crashing"), podsStuck: count("pods_stuck"),
      names: Array(names))
  }
}

/// Texte der Mitteilung (de, sonst en); Name nur aus der lokalen Ablage. Wie Android `PushText`.
public enum PushText {
  static let maxName = 80
  static let maxDetailName = 64

  /// Fremde Zeichenketten für die Anzeige: Steuer-, Zeilen-/Absatztrenner- und Bidi-Formatzeichen
  /// werden zu Leerzeichen, Leerraum zusammengezogen, auf `max` Zeichen gekürzt.
  public static func sanitise(_ s: String, max: Int) -> String {
    var out = String.UnicodeScalarView()
    for u in s.unicodeScalars {
      let v = u.value
      let bad =
        u.properties.generalCategory == .control || u.properties.generalCategory == .lineSeparator
        || u.properties.generalCategory == .paragraphSeparator
        || v == 0x200E || v == 0x200F || (0x202A...0x202E).contains(v) || (0x2066...0x2069).contains(v)
      out.append(bad ? " " : u)
    }
    let collapsed = String(out).split(whereSeparator: { $0.isWhitespace }).joined(separator: " ")
    return collapsed.count <= max ? collapsed : String(collapsed.prefix(max)).trimmingCharacters(in: .whitespaces)
  }

  /// (Titel, Text). Ohne Namen oder Status: allgemeiner Rückfall. Details nur, wenn entschlüsselt übergeben.
  public static func render(_ n: PushNotice, name: String?, details: PushDetails?, language: String) -> (title: String, body: String) {
    let de = Locale.Language(identifier: language).languageCode == .german
    let fallback = (title: de ? "Ein Cluster hat seinen Status geändert" : "A cluster changed its status", body: "")
    guard let status = n.status, let raw = name else { return fallback }
    let name = sanitise(raw, max: maxName)
    guard !name.isEmpty else { return fallback }
    let title: String
    switch status {
    case .red: title = de ? "\(name) ist rot" : "\(name) is red"
    case .yellow: title = de ? "\(name) ist gelb" : "\(name) is yellow"
    case .green: title = de ? "\(name) ist wieder grün" : "\(name) is green again"
    case .unreachable: title = de ? "\(name) ist nicht erreichbar" : "\(name) is unreachable"
    case .notAwake: title = de ? "\(name) ist nicht aufgewacht" : "\(name) did not wake up"
    case .reachable: title = de ? "\(name) ist wieder erreichbar" : "\(name) is reachable again"
    }
    return (title, details.map { body($0, de: de) } ?? "")
  }

  private static func body(_ d: PushDetails, de: Bool) -> String {
    var parts: [String] = []
    if d.nodesNotReady > 0 {
      let unit = de ? (d.nodesNotReady == 1 ? "Node" : "Nodes") : (d.nodesNotReady == 1 ? "node" : "nodes")
      parts.append("\(d.nodesNotReady) \(unit) \(de ? "nicht bereit" : "not ready")")
    }
    if d.podsCrashing > 0 {
      let unit = de ? (d.podsCrashing == 1 ? "Pod" : "Pods") : (d.podsCrashing == 1 ? "pod" : "pods")
      parts.append("\(d.podsCrashing) \(unit) \(de ? "im Crash-Loop" : "crash-looping")")
    }
    if d.podsStuck > 0 {
      let unit = de ? (d.podsStuck == 1 ? "Pod hängt" : "Pods hängen") : (d.podsStuck == 1 ? "pod stuck" : "pods stuck")
      parts.append("\(d.podsStuck) \(unit)")
    }
    let head = parts.joined(separator: ", ")
    let names = d.names.map { sanitise($0, max: maxDetailName) }.filter { !$0.isEmpty }.joined(separator: ", ")
    if head.isEmpty { return names }
    if names.isEmpty { return head }
    return "\(head): \(names)"
  }
}
