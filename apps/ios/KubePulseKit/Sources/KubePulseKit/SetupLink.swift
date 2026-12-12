import CryptoKit
import Foundation
import X509

/// Fehler beim Lesen eines Einrichtungs-Links; `keyword` ist eines von
/// v, version, name, as, addr, enroll, issuer, client, ca, caf, inv, param, length (wie in Go).
public struct SetupLinkError: Error, Equatable, CustomStringConvertible, Sendable {
  public let keyword: String
  public let detail: String
  public var description: String { "setuplink: \(keyword): \(detail)" }
}

/// Ergebnis von `SetupLink.parse`: Name, Adressen, der SHA-256 der Server-CA und
/// entweder die OIDC-Konfiguration (v1, v2) oder die Einladung (v3), nie beides.
/// Bei v2 und v3 ist `serverCADER` noch leer; die App holt die CA bei der Einrichtung
/// vom Agenten und prüft sie gegen `caSHA256`.
public struct ParsedSetupLink: Sendable, CustomStringConvertible, CustomDebugStringConvertible {
  public let name: String
  public let addr: String
  public let enrollAddr: String
  /// Nur v1: die eingebettete Server-CA (DER); sonst leer.
  public let serverCADER: Data
  public let caSHA256: Data
  /// v1/v2: fertige OIDC-Konfiguration (mit eigener `id`); v3: `nil`. Eine Einladung
  /// hat keinen Aussteller: der Cluster entsteht erst nach dem Einlösen.
  public let config: ClusterConfig?
  /// Nur v3: die eingeladene Person (nur Anzeige), die Einladungs-ID und der 32-Byte-Code.
  public let invite: Invite?

  /// Die Einladung aus einem v3-Link. `description` und `debugDescription` lassen den Code aus,
  /// damit er nicht in Logs oder Debug-Ausgaben landet.
  public struct Invite: Sendable, CustomStringConvertible, CustomDebugStringConvertible {
    public let person: String
    public let id: String
    public let code: Data
    public var description: String { "Invite(person: \(person), id: \(id), code: <redacted>)" }
    public var debugDescription: String { description }
  }

  /// Aussteller und Client-ID (v1, v2); `nil` bei einer Einladung.
  public var oidc: (issuer: URL, clientID: String)? { config?.oidc }

  /// Ohne CA-Bytes und ohne Code (Logs, Debug-Ausgaben).
  public var description: String {
    "ParsedSetupLink(name: \(name), addr: \(addr), enroll: \(enrollAddr), "
      + (invite.map { "\($0)" } ?? "oidc") + ")"
  }
  public var debugDescription: String { description }

  /// OIDC-Link (v1, v2).
  public init(config: ClusterConfig, caSHA256: Data) {
    name = config.name
    addr = config.addr
    enrollAddr = config.enrollAddr
    serverCADER = config.serverCADER
    self.caSHA256 = caSHA256
    self.config = config
    invite = nil
  }

  /// Einladungs-Link (v3).
  public init(name: String, addr: String, enrollAddr: String, caSHA256: Data, invite: Invite) {
    self.name = name
    self.addr = addr
    self.enrollAddr = enrollAddr
    serverCADER = Data()
    self.caSHA256 = caSHA256
    config = nil
    self.invite = invite
  }
}

/// Einrichtungs-Link `kubepulse://add?...`, Format v1 (CA eingebettet, `ca=`) oder
/// v2 (nur SHA-256 der CA, `caf=`) oder v3 (Einladung: `as=`, `inv=<id>.<code>`, kein
/// Aussteller, kein Client, `caf=`). Regeln und Testfälle sind
/// dieselben wie in `internal/setuplink` (Go) und `testdata/setuplink/cases.json`.
/// Ein Link gilt nur, wenn er Byte für Byte dem entspricht, was Build erzeugen würde.
public enum SetupLink {
  static let prefix = "kubepulse://add?"
  static let maxLink = 4096
  static let maxName = 64
  static let maxClient = 128
  static let paramOrderV1 = ["v", "name", "addr", "enroll", "issuer", "client", "ca"]
  static let paramOrderV2 = ["v", "name", "addr", "enroll", "issuer", "client", "caf"]
  static let paramOrderV3 = ["v", "name", "as", "addr", "enroll", "caf", "inv"]
  static let maxPerson = 40
  static let codeBytes = 32

  private struct Fields {
    var name = "", addr = "", enroll = "", issuer = "", client = ""
    /// v3: Person, Einladungs-ID und Code.
    var person = "", inviteID = ""
    var inviteCode = Data()
    var isInvite = false
    /// v1: die CA; v2: leer.
    var caDER = Data()
    /// v2: der Fingerabdruck aus dem Link; v1: leer (wird aus caDER berechnet).
    var caf = Data()
  }

  /// Bekannte Parameter je Version. Solange `v` noch nicht gelesen ist, sind die beider
  /// Versionen erlaubt; eine Mischung fällt dann beim Kanon-Vergleich auf (wie Go).
  private static func known(_ k: String, version: String?) -> Bool {
    switch version {
    case "1": paramOrderV1.contains(k)
    case "2": paramOrderV2.contains(k)
    case "3": paramOrderV3.contains(k)
    default: paramOrderV1.contains(k) || k == "caf" || k == "as" || k == "inv"
    }
  }

  /// Achtung: Foundation kann beim Bau einer URL rohe Leerzeichen oder Nicht-ASCII-Zeichen
  /// normalisieren (prozentkodieren); dann wirkt ein nicht kanonischer Link kanonisch.
  /// Für die strenge Prüfung immer `parse(_: String)` mit dem rohen Link verwenden.
  public static func parse(_ url: URL) throws -> ParsedSetupLink {
    try parse(url.absoluteString)
  }

  public static func parse(_ link: String) throws -> ParsedSetupLink {
    let bytes = Array(link.utf8)
    if bytes.count > maxLink { throw fail("length", "link is \(bytes.count) bytes, limit \(maxLink)") }
    guard bytes.starts(with: prefix.utf8) else { throw fail("param", "link must start with \(prefix)") }
    let raw = Array(bytes.dropFirst(prefix.utf8.count))
    if raw.contains(UInt8(ascii: "+")) { throw fail("param", "raw '+' is not allowed, use %20") }
    if raw.contains(UInt8(ascii: "#")) || raw.contains(UInt8(ascii: "?")) { throw fail("param", "unexpected '#' or '?'") }

    var vals: [String: String] = [:]
    for (i, seg) in raw.split(separator: UInt8(ascii: "&"), omittingEmptySubsequences: false).enumerated() {
      guard let eq = seg.firstIndex(of: UInt8(ascii: "=")), eq > seg.startIndex else {
        throw fail("param", "malformed parameter")
      }
      let k = String(decoding: seg[seg.startIndex..<eq], as: UTF8.self)
      if i == 0 {
        // Die Version kommt zuerst und wird vor allem anderen geprüft (wie Go).
        guard k == "v" else { throw fail("v", "the first parameter must be v") }
        let v = String(decoding: seg[seg.index(after: eq)...], as: UTF8.self)
        guard ["1", "2", "3"].contains(v) else { throw fail("version", "unsupported version") }
      }
      guard known(k, version: vals["v"]) else { throw fail("param", "unknown parameter \(k)") }
      if vals[k] != nil { throw fail("param", "duplicate parameter \(k)") }
      guard let dec = percentDecode(Array(seg[seg.index(after: eq)...])) else {
        throw fail("param", "parameter \(k) is not valid percent-encoding")
      }
      vals[k] = dec
    }
    var f = Fields(name: vals["name"] ?? "", addr: vals["addr"] ?? "", enroll: vals["enroll"] ?? "",
                   issuer: vals["issuer"] ?? "", client: vals["client"] ?? "")
    let cert: Certificate?
    switch vals["v"] {
    case "1":
      guard let der = base64URLDecode(vals["ca"] ?? ""), !der.isEmpty else {
        throw fail("ca", "not base64url without padding")
      }
      do { cert = try Certificate(derEncoded: Array(der)) } catch { throw fail("ca", "not an X.509 certificate") }
      f.caDER = Data(der)
    case "2", "3":
      guard let sum = base64URLDecode(vals["caf"] ?? ""), sum.count == SHA256.byteCount else {
        throw fail("caf", "not \(SHA256.byteCount) bytes of base64url without padding")
      }
      cert = nil
      f.caf = Data(sum)
      if vals["v"] == "3" {
        f.isInvite = true
        f.person = vals["as"] ?? ""
        let inv = vals["inv"] ?? ""
        guard let dot = inv.firstIndex(of: ".") else { throw fail("inv", "must be <id>.<code>") }
        f.inviteID = String(inv[..<dot])
        let code = String(inv[inv.index(after: dot)...])
        guard code.utf8.count == 43, let raw = base64URLDecode(code), raw.count == codeBytes else {
          throw fail("inv", "code is not \(codeBytes) bytes of base64url without padding")
        }
        f.inviteCode = Data(raw)
      }
    default:
      throw fail("v", "unsupported version")
    }
    if f.isInvite { try validateInvite(f) } else { try validate(f, cert: cert) }
    // Ein Fingerabdruck aus lauter Nullen ist kein Fingerabdruck (wie Go).
    if cert == nil && f.caf.allSatisfy({ $0 == 0 }) { throw fail("caf", "missing CA fingerprint") }
    // Byteweise vergleichen: String == nutzt kanonische Äquivalenz (U+212A == "K").
    guard Array(build(f).utf8) == bytes else { throw fail("param", "link is not canonical") }
    let caSHA256 = cert == nil ? f.caf : Data(SHA256.hash(data: f.caDER))
    if f.isInvite {
      return ParsedSetupLink(
        name: f.name, addr: f.addr, enrollAddr: f.enroll, caSHA256: caSHA256,
        invite: .init(person: f.person, id: f.inviteID, code: f.inviteCode))
    }
    // Nach validate() sollte das nie scheitern; falls Foundation den Aussteller dennoch
    // ablehnt, ist das ein Fehler des Ausstellers.
    guard let issuerURL = URL(string: f.issuer) else { throw fail("issuer", "not a valid https URL") }
    let config = ClusterConfig(name: f.name, addr: f.addr, enrollAddr: f.enroll, issuer: issuerURL,
                               clientID: f.client, serverCADER: f.caDER)
    return ParsedSetupLink(config: config, caSHA256: caSHA256)
  }

  // MARK: Canonical form

  private static func build(_ f: Fields) -> String {
    if f.isInvite {
      let vals = ["3", f.name, f.person, f.addr, f.enroll, base64URLEncode(f.caf),
                  f.inviteID + "." + base64URLEncode(f.inviteCode)]
      return prefix + zip(paramOrderV3, vals).map { "\($0)=\(escape($1))" }.joined(separator: "&")
    }
    let v1 = !f.caDER.isEmpty
    let vals = [v1 ? "1" : "2", f.name, f.addr, f.enroll, f.issuer, f.client,
                base64URLEncode(v1 ? f.caDER : f.caf)]
    return prefix + zip(v1 ? paramOrderV1 : paramOrderV2, vals).map { "\($0)=\(escape($1))" }.joined(separator: "&")
  }

  private static func isUnreserved(_ b: UInt8) -> Bool {
    (b >= 0x41 && b <= 0x5A) || (b >= 0x61 && b <= 0x7A) || (b >= 0x30 && b <= 0x39)
      || b == UInt8(ascii: "-") || b == UInt8(ascii: "_") || b == UInt8(ascii: ".") || b == UInt8(ascii: "~")
  }

  private static func escape(_ s: String) -> String {
    var out = ""
    for b in s.utf8 {
      if isUnreserved(b) { out.unicodeScalars.append(Unicode.Scalar(b)) } else { out += String(format: "%%%02X", b) }
    }
    return out
  }

  private static func percentDecode(_ b: [UInt8]) -> String? {
    var out: [UInt8] = []
    var i = 0
    while i < b.count {
      if b[i] == UInt8(ascii: "%") {
        guard i + 2 < b.count, let h = hex(b[i + 1]), let l = hex(b[i + 2]) else { return nil }
        out.append(h << 4 | l)
        i += 3
      } else {
        out.append(b[i])
        i += 1
      }
    }
    // Eingebettetes NUL bleibt erhalten; die Feldprüfungen lehnen es ab (wie Go).
    return String(validating: out, as: UTF8.self)
  }

  private static func hex(_ c: UInt8) -> UInt8? {
    switch c {
    case 0x30...0x39: return c - 0x30
    case 0x41...0x46: return c - 0x41 + 10
    case 0x61...0x66: return c - 0x61 + 10
    default: return nil
    }
  }

  // MARK: base64url (ohne Padding; wie Go: \r und \n werden ignoriert, der Kanon-Vergleich fängt sie ab)

  private static let b64 = Array("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_".utf8)

  private static func base64URLEncode(_ d: Data) -> String {
    var out: [UInt8] = []
    var i = 0
    let a = Array(d)
    while i + 3 <= a.count {
      let n = UInt32(a[i]) << 16 | UInt32(a[i + 1]) << 8 | UInt32(a[i + 2])
      for s in [18, 12, 6, 0] { out.append(b64[Int(n >> UInt32(s)) & 63]) }
      i += 3
    }
    let rest = a.count - i
    if rest == 1 {
      let n = UInt32(a[i]) << 16
      out += [b64[Int(n >> 18) & 63], b64[Int(n >> 12) & 63]]
    } else if rest == 2 {
      let n = UInt32(a[i]) << 16 | UInt32(a[i + 1]) << 8
      out += [b64[Int(n >> 18) & 63], b64[Int(n >> 12) & 63], b64[Int(n >> 6) & 63]]
    }
    return String(decoding: out, as: UTF8.self)
  }

  private static func base64URLDecode(_ s: String) -> Data? {
    var vals: [UInt32] = []
    for c in s.utf8 {
      if c == 0x0A || c == 0x0D { continue }
      guard let idx = b64.firstIndex(of: c) else { return nil }
      vals.append(UInt32(idx))
    }
    if vals.count % 4 == 1 { return nil }
    var out = Data()
    var i = 0
    while i + 4 <= vals.count {
      let n = vals[i] << 18 | vals[i + 1] << 12 | vals[i + 2] << 6 | vals[i + 3]
      out.append(contentsOf: [UInt8(n >> 16 & 255), UInt8(n >> 8 & 255), UInt8(n & 255)])
      i += 4
    }
    let rest = vals.count - i
    if rest == 2 {
      out.append(UInt8((vals[i] << 18 | vals[i + 1] << 12) >> 16 & 255))
    } else if rest == 3 {
      let n = vals[i] << 18 | vals[i + 1] << 12 | vals[i + 2] << 6
      out.append(contentsOf: [UInt8(n >> 16 & 255), UInt8(n >> 8 & 255)])
    }
    return out
  }

  // MARK: Validation

  private static func fail(_ kw: String, _ detail: String) -> SetupLinkError { SetupLinkError(keyword: kw, detail: detail) }

  /// v3: Name, Adressen, Person und Einladungs-ID; kein Aussteller, kein Client, keine CA.
  private static func validateInvite(_ f: Fields) throws {
    try validateName(f.name)
    do { try validHostPort(f.addr) } catch let e as HostError { throw fail("addr", e.msg) }
    do { try validHostPort(f.enroll) } catch let e as HostError { throw fail("enroll", e.msg) }
    if !validLabel(f.person, max: maxPerson) {
      throw fail("as", "must match ^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$ (1-\(maxPerson) characters)")
    }
    if !validLabel(f.inviteID, max: 63) { throw fail("inv", "id must be a DNS label (a-z 0-9 -, 1-63 characters)") }
  }

  /// ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ mit höchstens `max` Zeichen.
  private static func validLabel(_ s: String, max: Int) -> Bool {
    let u = Array(s.utf8)
    if u.isEmpty || u.count > max || u.first == UInt8(ascii: "-") || u.last == UInt8(ascii: "-") { return false }
    return u.allSatisfy { ($0 >= 0x61 && $0 <= 0x7A) || ($0 >= 0x30 && $0 <= 0x39) || $0 == UInt8(ascii: "-") }
  }

  private static func validateName(_ name: String) throws {
    let scalars = Array(name.unicodeScalars)
    if scalars.count < 1 || scalars.count > maxName { throw fail("name", "must be 1-\(maxName) characters") }
    var visible = false
    for s in scalars {
      switch s.properties.generalCategory {
      case .control, .format, .lineSeparator, .paragraphSeparator:
        throw fail("name", "must not contain control, format or line-separator characters")
      default: break
      }
      if !s.properties.isWhitespace { visible = true }
    }
    if !visible { throw fail("name", "must contain a non-space character") }
  }

  private static func validate(_ f: Fields, cert: Certificate?) throws {
    try validateName(f.name)
    do { try validHostPort(f.addr) } catch let e as HostError { throw fail("addr", e.msg) }
    do { try validHostPort(f.enroll) } catch let e as HostError { throw fail("enroll", e.msg) }
    do { try validIssuer(f.issuer) } catch let e as HostError { throw fail("issuer", e.msg) }

    let c = Array(f.client.utf8)
    if c.count < 1 || c.count > maxClient { throw fail("client", "must be 1-\(maxClient) characters") }
    for b in c where !(isUnreserved(b) && b != UInt8(ascii: "~")) {
      throw fail("client", "allowed characters are A-Z a-z 0-9 . _ -")
    }

    // v2: die CA kommt erst bei der Einrichtung (ServerCAPick prüft dort CA:true).
    guard let cert else { return }
    // Basic Constraints muss vorhanden sein und CA:true sagen (nie annehmen).
    guard let bc = try? cert.extensions.basicConstraints, case .isCertificateAuthority = bc else {
      throw fail("ca", "certificate is not a CA (BasicConstraints CA:true)")
    }
  }

  private struct HostError: Error { let msg: String }

  private static func validPort(_ p: String) throws {
    let u = Array(p.utf8)
    if u.isEmpty || u.count > 5 || u.contains(where: { $0 < 0x30 || $0 > 0x39 }) || (u.count > 1 && u[0] == 0x30) {
      throw HostError(msg: "invalid port")
    }
    guard let n = Int(p), n >= 1, n <= 65535 else { throw HostError(msg: "port must be 1-65535") }
  }

  /// Wie Go net.SplitHostPort + Prüfungen.
  private static func validHostPort(_ s: String) throws {
    let u = Array(s.utf8)
    var host: [UInt8], port: [UInt8]
    if u.first == UInt8(ascii: "[") {
      guard let close = u.firstIndex(of: UInt8(ascii: "]")), close + 1 < u.count, u[close + 1] == UInt8(ascii: ":") else {
        throw HostError(msg: "must be host:port")
      }
      host = Array(u[1..<close])
      port = Array(u[(close + 2)...])
    } else {
      guard let colon = u.lastIndex(of: UInt8(ascii: ":")) else { throw HostError(msg: "must be host:port") }
      host = Array(u[..<colon])
      port = Array(u[(colon + 1)...])
      if host.contains(UInt8(ascii: ":")) { throw HostError(msg: "must be host:port") }
    }
    if host.contains(where: { $0 == UInt8(ascii: "[") || $0 == UInt8(ascii: "]") }) { throw HostError(msg: "must be host:port") }
    try validPort(String(decoding: port, as: UTF8.self))
    try validHost(String(decoding: host, as: UTF8.self), bracketed: u.first == UInt8(ascii: "["))
  }

  private static func validHost(_ host: String, bracketed: Bool) throws {
    // Nur Bytes prüfen (Character-Vergleiche gruppieren "%"+Combining-Mark). Darwin-inet_pton
    // nimmt Zonen ("%eth0") an; Go (Zone != "") und wir nicht. Ein IP-Literal besteht nur
    // aus [0-9A-Fa-f:.]; sonst ist es ein DNS-Name.
    let hb = Array(host.utf8)
    let ipChars = !hb.isEmpty && hb.allSatisfy { hex($0) != nil || $0 == UInt8(ascii: ":") || $0 == UInt8(ascii: ".") }
    if !ipChars && (hb.contains(UInt8(ascii: "%")) || hb.contains(0)) { throw HostError(msg: "invalid host") }
    var a4 = in_addr(), a6 = in6_addr()
    let isV4 = ipChars && host.withCString { inet_pton(AF_INET, $0, &a4) } == 1
    let isV6 = ipChars && host.withCString { inet_pton(AF_INET6, $0, &a6) } == 1
    if isV4 || isV6 {
      var mapped = false
      if isV6 {
        let b = withUnsafeBytes(of: a6) { Array($0) }
        mapped = b[0..<10].allSatisfy { $0 == 0 } && b[10] == 0xFF && b[11] == 0xFF
      }
      if bracketed != isV6 || mapped { throw HostError(msg: "IPv6 literals need brackets, IPv4 must not have them") }
      return
    }
    if bracketed { throw HostError(msg: "brackets are only for IPv6 literals") }
    try validDNS(host)
  }

  private static func validDNS(_ h: String) throws {
    if h.isEmpty || h.utf8.count > 253 { throw HostError(msg: "invalid host") }
    let labels = h.split(separator: ".", omittingEmptySubsequences: false)
    for lb in labels {
      let u = Array(lb.utf8)
      if u.isEmpty || u.count > 63 || u.first == UInt8(ascii: "-") || u.last == UInt8(ascii: "-") {
        throw HostError(msg: "invalid host label")
      }
      for b in u where !(isUnreserved(b) && b != UInt8(ascii: "_") && b != UInt8(ascii: ".") && b != UInt8(ascii: "~")) {
        throw HostError(msg: "invalid host character")
      }
    }
    if let last = labels.last, last.utf8.allSatisfy({ $0 >= 0x30 && $0 <= 0x39 }) {
      throw HostError(msg: "host must not end in a numeric label")
    }
  }

  private static func validIssuer(_ s: String) throws {
    let https = "https://"
    let sb = Array(s.utf8)
    guard sb.starts(with: https.utf8), !sb.contains(UInt8(ascii: "?")), !sb.contains(UInt8(ascii: "#")) else {
      throw HostError(msg: "must be an https URL without query or fragment")
    }
    let rest = Array(s.utf8.dropFirst(https.utf8.count))
    let slash = rest.firstIndex(of: UInt8(ascii: "/"))
    if let slash {
      for b in rest[slash...] where !(isUnreserved(b) || b == UInt8(ascii: "/")) {
        throw HostError(msg: "path may only contain A-Z a-z 0-9 . _ ~ - and /")
      }
    }
    let authority = Array(slash.map { rest[..<$0] } ?? rest[...])
    if authority.isEmpty || authority.contains(UInt8(ascii: "@")) || authority.last == UInt8(ascii: ":") {
      throw HostError(msg: "not a valid https URL")
    }
    var host: [UInt8], port: [UInt8]? = nil
    let bracketed = authority.first == UInt8(ascii: "[")
    if bracketed {
      guard let close = authority.firstIndex(of: UInt8(ascii: "]")) else { throw HostError(msg: "not a valid https URL") }
      host = Array(authority[1..<close])
      let tail = authority[(close + 1)...]
      if !tail.isEmpty {
        guard tail.first == UInt8(ascii: ":") else { throw HostError(msg: "not a valid https URL") }
        port = Array(tail.dropFirst())
      }
    } else if let colon = authority.lastIndex(of: UInt8(ascii: ":")) {
      host = Array(authority[..<colon])
      port = Array(authority[(colon + 1)...])
      if host.contains(UInt8(ascii: ":")) { throw HostError(msg: "not a valid https URL") }
    } else {
      host = authority
    }
    if let port { try validPort(String(decoding: port, as: UTF8.self)) }
    try validHost(String(decoding: host, as: UTF8.self), bracketed: bracketed)
  }
}
