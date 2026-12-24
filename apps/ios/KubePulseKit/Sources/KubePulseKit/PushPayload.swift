import CryptoKit
import Foundation

/// Status in einer Push-Mitteilung (`st`).
public enum PushStatus: String, Sendable {
  case red, yellow, green
  /// Der Cluster meldet sich nicht (20 Minuten), ist nach der Schlafzeit nicht aufgewacht, meldet wieder.
  case unreachable
  case notAwake = "not_awake"
  case reachable
  /// Hinweise (Art in `k`): neue offene Funde bzw. behobene.
  case noticeNew = "notice_new"
  case noticeResolved = "notice_resolved"

  public var isNotice: Bool { self == .noticeNew || self == .noticeResolved }
}

/// Daten einer Push-Mitteilung vom Relay (`cid`, `st`, `d`; bei Hinweisen dazu `k`, `n`, `lvl`); nichts
/// davon ist geheim außer dem verschlüsselten Detailfeld.
public struct PushNotice: Equatable, Sendable {
  /// Längster angenommener Detail-Blob (Zeichen), wie `pushproto.MaxDetails`.
  public static let maxDetails = 2048
  /// Größte angezeigte Anzahl (`n`).
  public static let maxCount = 9999

  public let clusterID: String
  /// `nil`: unbekannter oder fehlender Status (allgemeiner Text).
  public let status: PushStatus?
  public let details: String?
  /// Art des Hinweises (`k`, z. B. `cve`); `nil` bei Statusmitteilungen oder ungültigem Wert.
  public let kind: String?
  /// Anzahl der Funde (`n`); 0, wenn sie fehlt.
  public let count: Int
  /// Höchste Stufe (`lvl`, z. B. `critical`); `nil`, wenn sie fehlt oder ungültig ist.
  public let level: String?

  public init(clusterID: String, status: PushStatus?, details: String?, kind: String? = nil, count: Int = 0, level: String? = nil) {
    self.clusterID = clusterID
    self.status = status
    self.details = details
    self.kind = kind
    self.count = count
    self.level = level
  }

  /// `nil`, wenn `cid` keine cluster_id (32 Klein-Hex) ist.
  public init?(userInfo: [AnyHashable: Any]) {
    guard let cid = userInfo["cid"] as? String, Self.isClusterID(cid) else { return nil }
    clusterID = cid
    status = (userInfo["st"] as? String).flatMap(PushStatus.init(rawValue:))
    if let d = userInfo["d"] as? String, !d.isEmpty, d.count <= Self.maxDetails { details = d } else { details = nil }
    kind = (userInfo["k"] as? String).flatMap { Self.isWord($0) ? $0 : nil }
    level = (userInfo["lvl"] as? String).flatMap { Self.isWord($0) ? $0 : nil }
    count = Self.count(userInfo["n"])
  }

  /// Kleinbuchstaben, Ziffern und `_`, 1 bis 32 Zeichen (Stufen wie `d30`).
  static func isWord(_ s: String) -> Bool {
    (1...32).contains(s.utf8.count) && s.utf8.allSatisfy { (97...122).contains($0) || (48...57).contains($0) || $0 == 95 }
  }

  /// `n` als Zahl (APNs) oder Text (aus der Extension); kein Bool, negativ → 0, gekappt.
  static func count(_ v: Any?) -> Int {
    var n = 0
    if let s = v as? String {
      guard s.utf8.count <= 12, let i = Int(s) else { return 0 }
      n = i
    } else if let num = v as? NSNumber, CFGetTypeID(num) != CFBooleanGetTypeID() {
      n = num.intValue
    }
    return min(max(0, n), maxCount)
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
  /// Hängende Rollouts; 0 bei Agenten ohne das Feld.
  public let rolloutsStuck: Int
  public let names: [String]

  public init(nodesNotReady: Int, podsCrashing: Int, podsStuck: Int = 0, rolloutsStuck: Int = 0, names: [String]) {
    self.nodesNotReady = nodesNotReady
    self.podsCrashing = podsCrashing
    self.podsStuck = podsStuck
    self.rolloutsStuck = rolloutsStuck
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
      rolloutsStuck: count("rollouts_stuck"), names: Array(names))
  }
}

/// Texte der Mitteilung (de, sonst en); Name nur aus der lokalen Ablage. Wie Android `PushText`.
public enum PushText {
  static let maxName = 80
  static let maxDetailName = 64

  /// Fremde Zeichenketten für die Anzeige: Steuer-, Zeilen-/Absatztrenner- und alle Formatzeichen (Unicode Cf, u. a. Bidi, Zero-Width, BOM)
  /// werden zu Leerzeichen, Leerraum zusammengezogen, auf `max` Codepoints gekürzt (wie Android; ein sichtbares Zeichen kann
  /// aus beliebig vielen bestehen).
  public static func sanitise(_ s: String, max: Int) -> String {
    var out = String.UnicodeScalarView()
    for u in s.unicodeScalars {
      let v = u.value
      let bad =
        u.properties.generalCategory == .control || u.properties.generalCategory == .lineSeparator
        || u.properties.generalCategory == .paragraphSeparator || u.properties.generalCategory == .format
        || v == 0x200E || v == 0x200F || (0x202A...0x202E).contains(v) || (0x2066...0x2069).contains(v)
      out.append(bad ? " " : u)
    }
    let collapsed = String(out).split(whereSeparator: { $0.isWhitespace }).joined(separator: " ")
    guard collapsed.unicodeScalars.count > max else { return collapsed }
    return String(String.UnicodeScalarView(collapsed.unicodeScalars.prefix(max))).trimmingCharacters(in: .whitespaces)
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
    case .noticeNew, .noticeResolved: return render(n, name: name, notice: nil, language: language)
    }
    return (title, details.map { body($0, de: de) } ?? "")
  }

  /// Allgemeiner Text eines Hinweises (Cluster unbekannt, Schwelle aus, fremde Art); wie `push.notice`.
  public static func genericNotice(language: String) -> String {
    Locale.Language(identifier: language).languageCode == .german ? "Neuer Hinweis zu einem Cluster" : "New notice about a cluster"
  }

  /// Hinweis zu Sicherheitslücken: Titel „Cluster {name}“, Text mit Kurztext (genau ein Fund, entschlüsselt)
  /// oder Anzahl und höchster Stufe. Ohne Namen oder bei fremdem Status/Art: allgemeiner Text.
  public static func render(_ n: PushNotice, name: String?, notice d: CVEDetails?, language: String) -> (title: String, body: String) {
    let de = Locale.Language(identifier: language).languageCode == .german
    let fallback = (title: genericNotice(language: language), body: "")
    guard let status = n.status, status.isNotice, n.kind == "cve", let raw = name else { return fallback }
    let name = sanitise(raw, max: maxName)
    guard !name.isEmpty else { return fallback }
    let title = "Cluster \(name)"
    let count = max(1, n.count)
    if status == .noticeResolved {
      if let d { return (title, de ? "\(d.id) behoben" : "\(d.id) fixed") }
      let what = de ? (count == 1 ? "Sicherheitslücke" : "Sicherheitslücken") : (count == 1 ? "vulnerability" : "vulnerabilities")
      return (title, de ? "\(count) \(what) behoben" : "\(count) \(what) fixed")
    }
    if let d {
      var body = d.id
      if let level = d.level ?? n.level.flatMap(CVELevel.init(rawValue:)) { body += " (\(levelName(level, de: de)))" }
      if !d.component.isEmpty {
        body += " in \(d.component)"
        if !d.current.isEmpty { body += " " + list(d.current) }
      }
      if !d.fixed.isEmpty {
        body += de ? ", behoben in \(list(d.fixed))" : ", fixed in \(list(d.fixed))"
      } else {
        body += de ? ", noch kein Fix" : ", no fix yet"
      }
      return (title, body)
    }
    var body = de
      ? "\(count) \(count == 1 ? "neue Sicherheitslücke" : "neue Sicherheitslücken")"
      : "\(count) \(count == 1 ? "new vulnerability" : "new vulnerabilities")"
    if let level = n.level.flatMap(CVELevel.init(rawValue:)) {
      body += de ? ", höchste: \(levelName(level, de: de))" : ", highest: \(levelName(level, de: de))"
    }
    return (title, body)
  }

  /// Hinweis zu ablaufenden Zertifikaten: Titel „Cluster {name}“. Ein Zertifikat mit Kurztext: Stufe, Art und Fundort
  /// („Zertifikat läuft in 6 Tagen ab: kubelet node-3“); mehrere: Sammeltext; ohne Kurztext der allgemeine Satz.
  /// Die Tage rechnet die App aus dem Ablaufdatum, innerhalb der Grenzen der Stufe (d30: 8 bis 30, d7: 2 bis 7).
  public static func render(_ n: PushNotice, name: String?, cert d: CertDetails?, language: String, now: Date = Date())
    -> (title: String, body: String)
  {
    let de = Locale.Language(identifier: language).languageCode == .german
    let fallback = (title: genericNotice(language: language), body: "")
    guard let status = n.status, status.isNotice, n.kind == "cert", let raw = name else { return fallback }
    let name = sanitise(raw, max: maxName)
    guard !name.isEmpty else { return fallback }
    let title = "Cluster \(name)"
    let count = max(1, n.count)
    let what = d.map { [$0.kind, $0.name].filter { !$0.isEmpty }.joined(separator: " ") }
    if status == .noticeResolved {
      if count > 1 { return (title, de ? "\(count) Zertifikate erneuert" : "\(count) certificates renewed") }
      let head = de ? "Zertifikat erneuert" : "Certificate renewed"
      return (title, what.map { "\(head): \($0)" } ?? head)
    }
    if count > 1 { return (title, de ? "\(count) Zertifikate laufen bald ab" : "\(count) certificates expire soon") }
    guard let d, let what, let level = n.level.flatMap(CertLevel.init(rawValue:)) else {
      return (title, de ? "Ein Zertifikat läuft bald ab" : "A certificate expires soon")
    }
    if level == .expired { return (title, de ? "Zertifikat abgelaufen: \(what)" : "Certificate expired: \(what)") }
    let days = certDays(level, notAfter: d.notAfter, now: now)
    let unit = de ? (days == 1 ? "Tag" : "Tagen") : (days == 1 ? "day" : "days")
    return (title, de ? "Zertifikat läuft in \(days) \(unit) ab: \(what)" : "Certificate expires in \(days) \(unit): \(what)")
  }

  /// Hinweis zu verschwundenen Nodes: Titel „Cluster {name}“. Ein Node mit Kurztext: „Node {name} ist verschwunden
  /// (nicht vom Autoscaler entfernt)“; mehrere: Sammeltext; ohne Kurztext der allgemeine Satz. Den Hinweis löst der
  /// Agent nie auf; andere Status gelten als allgemeiner Text.
  public static func render(_ n: PushNotice, name: String?, node d: NodeDetails?, language: String)
    -> (title: String, body: String)
  {
    let de = Locale.Language(identifier: language).languageCode == .german
    let fallback = (title: genericNotice(language: language), body: "")
    guard n.status == .noticeNew, n.kind == "node", let raw = name else { return fallback }
    let name = sanitise(raw, max: maxName)
    guard !name.isEmpty else { return fallback }
    let title = "Cluster \(name)"
    if n.count > 1 { return (title, de ? "\(n.count) Nodes verschwunden" : "\(n.count) nodes disappeared") }
    guard let d else { return (title, de ? "Ein Node ist verschwunden" : "A node disappeared") }
    return (title, de
      ? "Node \(d.name) ist verschwunden (nicht vom Autoscaler entfernt)"
      : "Node \(d.name) disappeared (not removed by an autoscaler)")
  }

  /// Hinweis zum Support-Ende: Titel „Cluster {name}“, „Kubernetes 1.35: Support endet in 60 Tagen (28.02.2027)“. Die Tage
  /// rechnet die App in UTC-Tagen, damit der Text auch bei verspäteter Zustellung stimmt. Ohne Kurztext ein Satz ohne
  /// Version und Zeitpunkt. „Behoben“ gibt es für diese Art nicht.
  public static func render(_ n: PushNotice, name: String?, support d: SupportDetails?, language: String, now: Date = Date())
    -> (title: String, body: String)
  {
    let de = Locale.Language(identifier: language).languageCode == .german
    let fallback = (title: genericNotice(language: language), body: "")
    guard n.status == .noticeNew, n.kind == "support", let raw = name else { return fallback }
    let name = sanitise(raw, max: maxName)
    guard !name.isEmpty else { return fallback }
    let title = "Cluster \(name)"
    guard n.count <= 1, let d else {
      return (title, de ? "Support-Ende der Kubernetes-Version: Näheres in der App" : "End of support for the Kubernetes version: see the app")
    }
    let day = utcDay(d.ends, de: de)
    let left = (d.ends.timeIntervalSince1970 / 86_400).rounded(.down) - (now.timeIntervalSince1970 / 86_400).rounded(.down)
    let when =
      switch left {
      case ..<0: de ? "Support endete am \(day)" : "support ended on \(day)"
      case 0: de ? "Support endet heute (\(day))" : "support ends today (\(day))"
      case 1: de ? "Support endet morgen (\(day))" : "support ends tomorrow (\(day))"
      default: de ? "Support endet in \(Int(left)) Tagen (\(day))" : "support ends in \(Int(left)) days (\(day))"
      }
    return (title, "Kubernetes \(d.version): \(when)")
  }

  /// „28.02.2027“ bzw. „Feb 28, 2027“; der Tag gilt in UTC, sonst stünde westlich davon der Vortag da.
  private static func utcDay(_ date: Date, de: Bool) -> String {
    let f = DateFormatter()
    f.locale = Locale(identifier: "en_US_POSIX")
    f.timeZone = .gmt
    f.dateFormat = de ? "dd.MM.yyyy" : "MMM d, yyyy"
    return f.string(from: date)
  }

  /// Ganze Tage bis zum Ablauf (abgerundet, wie in der App), gehalten in den Grenzen der Stufe; ohne Datum die obere Grenze.
  static func certDays(_ level: CertLevel, notAfter: Date?, now: Date) -> Int {
    let range: ClosedRange<Int>
    switch level {
    case .d30: range = 8...30
    case .d7: range = 2...7
    case .d1, .expired: range = 1...1
    }
    guard let notAfter else { return range.upperBound }
    let raw = (notAfter.timeIntervalSince(now) / 86_400).rounded(.down)
    return Int(min(max(raw, Double(range.lowerBound)), Double(range.upperBound)))
  }

  public static func levelName(_ l: CVELevel, de: Bool) -> String {
    switch l {
    case .low: de ? "niedrig" : "low"
    case .medium: de ? "mittel" : "medium"
    case .high: de ? "hoch" : "high"
    case .critical: de ? "kritisch" : "critical"
    }
  }

  /// "1.31.2×3,1.31.4" → "1.31.2×3, 1.31.4".
  private static func list(_ s: String) -> String {
    s.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }.joined(separator: ", ")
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
    if d.rolloutsStuck > 0 {
      let unit =
        de ? (d.rolloutsStuck == 1 ? "Rollout hängt" : "Rollouts hängen") : (d.rolloutsStuck == 1 ? "rollout stuck" : "rollouts stuck")
      parts.append("\(d.rolloutsStuck) \(unit)")
    }
    let head = parts.joined(separator: ", ")
    let names = d.names.map { sanitise($0, max: maxDetailName) }.filter { !$0.isEmpty }.joined(separator: ", ")
    if head.isEmpty { return names }
    if names.isEmpty { return head }
    return "\(head): \(names)"
  }
}
