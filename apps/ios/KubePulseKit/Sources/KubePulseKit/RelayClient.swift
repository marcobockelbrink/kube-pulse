import CryptoKit
import Foundation

/// Schalter je Cluster: wofür das Gerät eine Mitteilung bekommt.
public struct PushSwitches: Codable, Equatable, Sendable {
  public var red: Bool
  public var yellow: Bool
  public var green: Bool
  public var details: Bool
  /// „Nicht erreichbar“: meldet einen Cluster, der sich 20 Minuten nicht meldet oder nicht aufwacht.
  public var unreachable: Bool
  /// Sicherheitslücken ab dieser Stufe (`notice_min.cve`); `off`: keine.
  public var cveMin: CVEThreshold
  /// Ablaufende Zertifikate ab dieser Stufe (`notice_min.cert`); `off`: keine.
  public var certMin: CertThreshold
  /// „Verschwundene Nodes“ (`notice_min.node = "lost"`); `false`: keine.
  public var nodeLost: Bool
  /// „Support-Ende“ der Kubernetes-Version (`notice_min.support = "due"`); `false`: keine.
  public var supportEnd: Bool

  public init(
    red: Bool, yellow: Bool, green: Bool, details: Bool, unreachable: Bool = false, cveMin: CVEThreshold = .off,
    certMin: CertThreshold = .off, nodeLost: Bool = false, supportEnd: Bool = false
  ) {
    self.red = red
    self.yellow = yellow
    self.green = green
    self.details = details
    self.unreachable = unreachable
    self.cveMin = cveMin
    self.certMin = certMin
    self.nodeLost = nodeLost
    self.supportEnd = supportEnd
  }

  /// Ablagen der vorigen App-Versionen kennen `unreachable`, `cveMin`, `certMin`, `nodeLost` und `supportEnd` nicht: Dort ist alles aus, denn
  /// so kennt es der Relay. Die neue Version meldet solche Cluster einmal neu an (`AppModel.migrateToUnreachable`,
  /// `AppModel.migrateToNotices`, `AppModel.migrateToCerts`, `AppModel.migrateToNodes`,
  /// `AppModel.migrateToSupport`). Eine unbekannte Schwelle gilt als aus.
  public init(from decoder: any Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    red = try c.decode(Bool.self, forKey: .red)
    yellow = try c.decode(Bool.self, forKey: .yellow)
    green = try c.decode(Bool.self, forKey: .green)
    details = try c.decode(Bool.self, forKey: .details)
    unreachable = try c.decodeIfPresent(Bool.self, forKey: .unreachable) ?? false
    cveMin = ((try? c.decodeIfPresent(String.self, forKey: .cveMin)) ?? nil).flatMap(CVEThreshold.init(rawValue:)) ?? .off
    certMin = ((try? c.decodeIfPresent(String.self, forKey: .certMin)) ?? nil).flatMap(CertThreshold.init(rawValue:)) ?? .off
    nodeLost = try c.decodeIfPresent(Bool.self, forKey: .nodeLost) ?? false
    supportEnd = try c.decodeIfPresent(Bool.self, forKey: .supportEnd) ?? false
  }

  /// Mindestens ein Schalter an, der eine Mitteilung auslöst (Details allein melden nichts).
  public var anyOn: Bool {
    red || yellow || green || unreachable || cveMin != .off || certMin != .off || nodeLost || supportEnd
  }

  /// Ein Schalter an, zu dem es Details gibt (alle außer „Nicht erreichbar“).
  public var hasDetails: Bool { red || yellow || green || cveMin != .off || certMin != .off || nodeLost || supportEnd }

  public static let off = PushSwitches(red: false, yellow: false, green: false, details: false)
  /// Voreinstellung für neue Cluster: Rot, „Nicht erreichbar“, Sicherheitslücken ab hoch, Zertifikate ab 30 Tagen,
  /// verschwundene Nodes und Support-Ende.
  public static let defaultNew = PushSwitches(
    red: true, yellow: false, green: false, details: false, unreachable: true, cveMin: .high, certMin: .d30, nodeLost: true,
    supportEnd: true)
}

/// Was der Relay bei der Anmeldung angenommen hat (ältere, selbst betriebene Relays kennen nicht alles).
public struct RelaySupport: Equatable, Sendable {
  /// „Nicht erreichbar“ und Schlafzeiten.
  public var unreachable: Bool
  /// Hinweise (`notice_min`); `true` auch, wenn keine Schwelle verlangt war (dann ist nichts abgelehnt).
  public var notices: Bool
  /// Zertifikats-Hinweise (`notice_min.cert`); `true` auch, wenn keine Schwelle verlangt war. Ein Relay, der nur
  /// `cve` kennt, lehnt `cert` ab: Dann gilt `notices` und `certNotices` ist `false`.
  public var certNotices: Bool
  /// Hinweise zu verschwundenen Nodes (`notice_min.node`); `true` auch, wenn kein Schalter verlangt war. Ein Relay
  /// ohne `node` lehnt es ab: Dann bleiben `cert` und `cve` und `nodeNotices` ist `false`.
  public var nodeNotices: Bool
  /// Hinweise zum Support-Ende (`notice_min.support`); `true` auch, wenn der Schalter nicht verlangt war.
  public var supportNotices: Bool

  public init(
    unreachable: Bool, notices: Bool, certNotices: Bool = true, nodeNotices: Bool = true, supportNotices: Bool = true
  ) {
    self.unreachable = unreachable
    self.notices = notices
    self.certNotices = certNotices
    self.nodeNotices = nodeNotices
    self.supportNotices = supportNotices
  }

  public static let all = RelaySupport(unreachable: true, notices: true)
}

/// Was die App vom Agenten (`GetPushConfig`) für den Relay braucht; geprüft.
public struct PushClusterConfig: Codable, Equatable, Sendable {
  /// `https`, ohne Query, Fragment und abschließenden Schrägstrich.
  public let relayURL: URL
  public let clusterID: String
  public let subscribeKey: Data
  public let detailKey: Data

  public init(_ p: Kubepulse_V1_PushConfig) throws(PushError) {
    guard var c = URLComponents(string: p.relayURL), c.scheme?.lowercased() == "https", let host = c.host, !host.isEmpty,
      c.user == nil, c.password == nil
    else { throw .invalidConfig }
    c.query = nil
    c.fragment = nil
    while c.path.hasSuffix("/") { c.path.removeLast() }
    guard let url = c.url, PushNotice.isClusterID(p.clusterID), p.subscribeKey.count == 32, p.detailKey.count == 32 else {
      throw .invalidConfig
    }
    relayURL = url
    clusterID = p.clusterID
    subscribeKey = p.subscribeKey
    detailKey = p.detailKey
  }
}

/// Fehler beim Relay, grob nach dem, was die App daraus macht.
public enum PushError: Error, Equatable, Sendable {
  case offline, unauthorized, tooManyDevices, rateLimited, unavailable, server, invalidConfig, unknownCluster
  /// `400 invalid_field`: bei der Anmeldung meist ein älterer Relay, der ein neues Feld nicht kennt.
  case invalidField
  /// `409 replayed` beim Lesen: Diese Unterschrift galt schon einmal.
  case replayed
}

/// Unterschrift wie `docs/relay.md`: Hex(HMAC-SHA256(key, METHOD\nPATH\nTS\nHex(SHA-256(body)))).
public enum RelaySignature {
  public static func sign(key: Data, method: String, path: String, timestamp: Int64, body: Data) -> String {
    let bodyHash = hex(Data(SHA256.hash(data: body)))
    let msg = Data("\(method)\n\(path)\n\(timestamp)\n\(bodyHash)".utf8)
    return hex(Data(HMAC<SHA256>.authenticationCode(for: msg, using: SymmetricKey(data: key))))
  }

  static func hex(_ d: Data) -> String { d.map { String(format: "%02x", $0) }.joined() }
}

/// An- und Abmeldung eines Geräts beim Relay sowie Schlafzeit und Stand eines Clusters, unterschrieben mit
/// `subscribe_key`.
public struct RelayClient: Sendable {
  static let maxResponse = 64 * 1024

  private let session: URLSession
  private let now: @Sendable () -> Date
  private let pause: @Sendable (Duration) async -> Void

  public init(
    session: URLSession = .shared, now: @escaping @Sendable () -> Date = { Date() },
    pause: @escaping @Sendable (Duration) async -> Void = { try? await Task.sleep(for: $0) }
  ) {
    self.session = session
    self.now = now
    self.pause = pause
  }

  /// Meldet das Gerät an. Ein älterer Relay lehnt neue Felder ab (`400 invalid_field`): Dann fallen die Arten einzeln
  /// weg, die neueste zuerst (`support`, `node`, `cert`), `cve` zuletzt. Kennt er gar keine Hinweise, gilt die Anmeldung
  /// ohne `notice_min`, beim noch älteren auch ohne „Nicht erreichbar“ (und ohne Schlafzeiten); das sagt das Ergebnis.
  @discardableResult
  public func subscribe(_ c: PushClusterConfig, deviceID: String, apnsToken: String, switches: PushSwitches) async throws(PushError)
    -> RelaySupport
  {
    guard Self.isTokenHex(apnsToken) else { throw .invalidConfig }
    // Feste Reihenfolge (die Unterschrift gilt über die Bytes).
    let old = #"{"platform":"ios","token":"\#(apnsToken)","environment":"production","red":\#(switches.red),"yellow":\#(switches.yellow),"green":\#(switches.green),"details":\#(switches.details)"#
    let silence = old + #","unreachable":\#(switches.unreachable)"#
    let path = "/v1/subscriptions/\(c.clusterID)/\(deviceID)"
    func put(_ body: String) async throws(PushError) {
      try await call(c, deviceID: deviceID, method: "PUT", path: path, body: Data(body.utf8))
    }
    // Verlangte Arten, die älteste zuerst.
    var wanted: [(kind: String, level: String)] = []
    if switches.cveMin != .off { wanted.append(("cve", switches.cveMin.rawValue)) }
    if switches.certMin != .off { wanted.append(("cert", switches.certMin.rawValue)) }
    if switches.nodeLost { wanted.append(("node", "lost")) }
    if switches.supportEnd { wanted.append(("support", "due")) }
    // Nicht verlangt heißt nicht abgelehnt.
    func support(unreachable: Bool, sent: Int) -> RelaySupport {
      let refused = Set(wanted.dropFirst(sent).map(\.kind))
      return RelaySupport(
        unreachable: unreachable, notices: !refused.contains("cve"), certNotices: !refused.contains("cert"),
        nodeNotices: !refused.contains("node"), supportNotices: !refused.contains("support"))
    }
    for sent in stride(from: wanted.count, to: 0, by: -1) {
      let min = wanted.prefix(sent).map { #""\#($0.kind)":"\#($0.level)""# }.joined(separator: ",")
      do {
        try await put(silence + #","notice_min":{"# + min + "}}")
        return support(unreachable: true, sent: sent)
      } catch .invalidField {
        // Relay ohne Hinweise, oder einer, der die neueste Art nicht kennt: ohne sie noch einmal.
      }
    }
    do {
      try await put(silence + "}")
      return support(unreachable: true, sent: 0)
    } catch .invalidField {
      // Älterer Relay: einmal ohne die neuen Felder. Scheitert auch das, lag es nicht an ihnen.
      do {
        try await put(old + "}")
      } catch .invalidField {
        throw .server
      }
      return support(unreachable: false, sent: 0)
    }
  }

  public func unsubscribe(_ c: PushClusterConfig, deviceID: String) async throws(PushError) {
    try await call(c, deviceID: deviceID, method: "DELETE", path: "/v1/subscriptions/\(c.clusterID)/\(deviceID)", body: nil)
  }

  /// Setzt die Schlafzeit des Clusters; sie gilt für alle Geräte.
  public func putSleep(_ c: PushClusterConfig, deviceID: String, schedule: SleepSchedule) async throws(PushError) {
    guard schedule.isValid else { throw .invalidConfig }
    do {
      try await call(c, deviceID: deviceID, method: "PUT", path: "/v1/clusters/\(c.clusterID)/sleep/\(deviceID)", body: schedule.wireJSON())
    } catch .invalidField {
      throw .server
    }
  }

  public func deleteSleep(_ c: PushClusterConfig, deviceID: String) async throws(PushError) {
    try await call(c, deviceID: deviceID, method: "DELETE", path: "/v1/clusters/\(c.clusterID)/sleep/\(deviceID)", body: nil)
  }

  /// Liest Schlafzeit, letzte Meldung und Abmeldung. Jede Unterschrift gilt dabei einmal (Sekundenraster):
  /// Bei `409 replayed` fragt die App eine Sekunde später einmal neu.
  public func state(_ c: PushClusterConfig, deviceID: String) async throws(PushError) -> ClusterRelayState {
    let path = "/v1/clusters/\(c.clusterID)/state/\(deviceID)"
    var answer: Answer
    do {
      answer = try await call(c, deviceID: deviceID, method: "GET", path: path, body: nil, replayIsSuccess: false)
    } catch .replayed {
      await pause(.seconds(1))
      do {
        answer = try await call(c, deviceID: deviceID, method: "GET", path: path, body: nil, replayIsSuccess: false)
      } catch .replayed {
        throw .server
      }
    }
    guard let state = ClusterRelayState(json: answer.body) else { throw .server }
    return state.inPhoneTime(server: answer.date, phone: now())
  }

  public static func isTokenHex(_ s: String) -> Bool {
    (64...200).contains(s.utf8.count) && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
  }

  private struct Answer {
    let body: Data
    /// Uhr des Relays (`Date`-Kopf), falls genannt.
    let date: Date?
  }

  private static func httpDate(_ s: String?) -> Date? {
    guard let s else { return nil }
    let f = DateFormatter()
    f.locale = Locale(identifier: "en_US_POSIX")
    f.timeZone = TimeZone(identifier: "GMT")
    f.dateFormat = "EEE, dd MMM yyyy HH:mm:ss 'GMT'"
    return f.date(from: s)
  }

  /// Schickt eine unterschriebene Anfrage und liefert den Körper der Antwort. `body: nil` heißt: kein Körper
  /// (unterschrieben wird dann der leere).
  @discardableResult
  private func call(
    _ c: PushClusterConfig, deviceID: String, method: String, path: String, body: Data?, replayIsSuccess: Bool = true
  ) async throws(PushError) -> Answer {
    guard PushNotice.isClusterID(deviceID) else { throw .invalidConfig }
    var comps = URLComponents(url: c.relayURL, resolvingAgainstBaseURL: false)
    comps?.path += path
    guard let comps, let url = comps.url else { throw .invalidConfig }
    let ts = Int64(now().timeIntervalSince1970)
    var req = URLRequest(url: url)
    req.httpMethod = method
    req.timeoutInterval = 20
    if let body {
      req.httpBody = body
      req.setValue("application/json", forHTTPHeaderField: "Content-Type")
    }
    req.setValue(String(ts), forHTTPHeaderField: "KP-Timestamp")
    req.setValue(
      RelaySignature.sign(key: c.subscribeKey, method: method, path: comps.percentEncodedPath, timestamp: ts, body: body ?? Data()),
      forHTTPHeaderField: "KP-Signature")

    let status: Int
    let text: Data
    let date: Date?
    do {
      let (bytes, resp) = try await session.bytes(for: req, delegate: NoRedirect.shared)
      guard let http = resp as? HTTPURLResponse else { throw PushError.server }
      status = http.statusCode
      date = Self.httpDate(http.value(forHTTPHeaderField: "Date"))
      var buf = Data()
      for try await b in bytes {
        buf.append(b)
        if buf.count > Self.maxResponse { break }
      }
      text = (buf.count > Self.maxResponse || (300...399).contains(status)) ? Data() : buf
    } catch let e as PushError {
      throw e
    } catch {
      throw .offline
    }
    try Self.map(status: status, body: text, replayIsSuccess: replayIsSuccess)
    return Answer(body: text, date: date)
  }

  static func map(status: Int, body: Data, replayIsSuccess: Bool = true) throws(PushError) {
    let code = ((try? JSONSerialization.jsonObject(with: body)) as? [String: Any])?["error"] as? String
    switch (status, code) {
    case (200, _): return
    // Eine Änderung, die schon gewirkt hat, ist erledigt; eine Abfrage braucht eine neue Unterschrift.
    case (409, "replayed"): if replayIsSuccess { return } else { throw .replayed }
    case (400, "invalid_field"): throw .invalidField
    case (409, "too_many_devices"): throw .tooManyDevices
    case (401, _): throw .unauthorized
    case (429, _): throw .rateLimited
    // Relay kennt den Cluster nicht (noch nie gemeldet oder vergessen): beim Abmelden heißt das „schon weg“.
    case (404, "unknown_cluster"): throw .unknownCluster
    case (502, _), (503, _), (504, _): throw .unavailable
    default: throw .server
    }
  }
}

/// Unterschriebene Anfragen nie an eine andere Adresse weitergeben.
private final class NoRedirect: NSObject, URLSessionTaskDelegate, Sendable {
  static let shared = NoRedirect()

  func urlSession(
    _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest
  ) async -> URLRequest? { nil }
}
