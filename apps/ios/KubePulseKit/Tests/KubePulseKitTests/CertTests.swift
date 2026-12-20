import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

private let cid = "66bd7e29306bc0837bebbf2b330fbb46"
private let day: TimeInterval = 86_400

/// Verschlüsselt wie `pushproto.SealCert` (nur für Tests): AAD = cluster_id "/cert".
private func sealCert(_ json: String, key: Data, clusterID: String = cid, kind: String = "cert") throws -> String {
  let box = try AES.GCM.seal(Data(json.utf8), using: SymmetricKey(data: key), authenticating: Data("\(clusterID)/\(kind)".utf8))
  return try #require(box.combined).base64EncodedString()
}

/// Kurztext eines Zertifikats-Hinweises: gleicher Vektor wie in Go (`testdata/push/vectors.json`, `notice_cert`).
@Suite struct CertNoticeCipherTests {
  @Test func opensTheSharedVector() throws {
    let v = try PushVectors.load()
    let plain = try NoticeCipher.open(key: hexData(v.detail_key), clusterID: v.notice_cert.cluster_id, kind: v.notice_cert.kind, blob: v.notice_cert.blob)
    #expect(String(decoding: plain, as: UTF8.self) == v.notice_cert.plaintext)
    let d = try CertDetails(json: plain)
    #expect(d.kind == "kubelet" && d.name == "node-3")
    #expect(d.notAfter == Date(timeIntervalSince1970: 1_799_020_800), "2027-01-04 00:00 UTC")
  }

  @Test func detailsAreCleanedAndNeedAKind() throws {
    #expect(throws: (any Error).self) { try CertDetails(json: Data(#"{"n":"x","na":"2027-01-04"}"#.utf8)) }
    #expect(throws: (any Error).self) { try CertDetails(json: Data("[]".utf8)) }
    let d = try CertDetails(json: Data(#"{"k":"kube\u0007let","n":"no\u202ede\n3","cn":3,"na":"gestern"}"#.utf8))
    #expect(d.kind == "kube let")
    #expect(d.name == "no de 3")
    #expect(d.notAfter == nil, "kein Datum")
  }
}

/// Stufen, Farbe und Anzeige-Daten aus dem Puls.
@Suite struct CertListTests {
  private let now = Date(timeIntervalSince1970: 1_800_000_000)

  private func cert(_ kind: String, _ name: String, in remaining: TimeInterval, more: [(String, String)] = [], lastRead: TimeInterval? = nil,
                    checked: TimeInterval = 0) -> Kubepulse_V1_Certificate {
    var c = Kubepulse_V1_Certificate()
    var s = Kubepulse_V1_CertSource()
    s.kind = kind
    s.name = name
    c.sources = [s] + more.map { m in
      var x = Kubepulse_V1_CertSource()
      x.kind = m.0
      x.name = m.1
      return x
    }
    c.subject = "CN=\(name)"
    c.notAfter = .init(date: now.addingTimeInterval(remaining))
    c.fingerprint = String(repeating: "ab", count: 32)
    if let lastRead { c.lastRead = .init(date: now.addingTimeInterval(-lastRead)) }
    return c
  }

  private func pulse(_ list: [Kubepulse_V1_Certificate], total: Int32? = nil, kubelet: Kubepulse_V1_KubeletCertState = .ok,
                     unreachable: Int32 = 0, checkedAgo: TimeInterval? = 120) -> Kubepulse_V1_Pulse {
    var p = Kubepulse_V1_Pulse()
    p.certs.certificates = list
    p.certs.certificatesTotal = total ?? Int32(list.count)
    p.certs.kubeletState = kubelet
    p.certs.kubeletsUnreachable = unreachable
    if let checkedAgo { p.certs.checkedTime = .init(date: now.addingTimeInterval(-checkedAgo)) }
    return p
  }

  @Test func noListWithoutTheField() {
    #expect(CertList(Kubepulse_V1_Pulse()) == nil, "Agent ohne Zertifikatsprüfung: kein Abschnitt")
    #expect(CertList(pulse([]))?.checkedTime == now.addingTimeInterval(-120))
  }

  @Test func levelsFollowTheRemainingTime() {
    #expect(CertLevel(remaining: -1) == .expired)
    #expect(CertLevel(remaining: 0) == .expired)
    #expect(CertLevel(remaining: 1) == .d1)
    #expect(CertLevel(remaining: day) == .d1)
    #expect(CertLevel(remaining: day + 1) == .d7)
    #expect(CertLevel(remaining: 7 * day) == .d7)
    #expect(CertLevel(remaining: 7 * day + 1) == .d30)
    #expect(CertLevel(remaining: 30 * day) == .d30)
    #expect(CertLevel(remaining: 30 * day + 1) == nil)
    #expect(CertLevel.d30 < .d7 && .d7 < .d1 && .d1 < .expired)
  }

  @Test func toneYellowAtThirtyRedAtSeven() throws {
    let list = try #require(CertList(pulse([
      cert("kubelet", "n", in: -day), cert("kubelet", "n", in: 3 * day), cert("kubelet", "n", in: 7 * day),
      cert("kubelet", "n", in: 7 * day + 60), cert("kubelet", "n", in: 30 * day), cert("kubelet", "n", in: 31 * day),
    ])))
    #expect(list.certificates.map { $0.tone(now: now) } == [.critical, .critical, .critical, .warning, .warning, .neutral])
  }

  @Test func entryShowsKindMainLocationAndMore() throws {
    let list = try #require(CertList(pulse([
      cert("cluster-ca", "kube-root-ca.crt", in: 9 * 365 * day, more: [("webhook-ca", "wh1"), ("apiservice-ca", "svc")]),
      cert("mystery\u{202E}kind", "x\u{7}y", in: day),
    ])))
    let ca = list.certificates[0]
    #expect(ca.kind == "cluster-ca" && ca.name == "kube-root-ca.crt")
    #expect(ca.moreLocations == 2)
    #expect(ca.notAfter == now.addingTimeInterval(9 * 365 * day))
    #expect(list.certificates[1].kind == "mystery kind", "unbekannte Art, gesäubert, sonst wie sie ist")
    #expect(list.certificates[1].name == "x y")
    #expect(list.certificates[1].moreLocations == 0)
  }

  @Test func entriesWithoutDateOrLocationAreLeftOut() throws {
    var noDate = cert("kubelet", "a", in: day)
    noDate.clearNotAfter()
    var noSource = cert("kubelet", "b", in: day)
    noSource.sources = []
    let list = try #require(CertList(pulse([noDate, noSource, cert("apiserver", "c", in: day)], total: 3)))
    #expect(list.certificates.map(\.name) == ["c"])
    #expect(list.total == 3)
  }

  @Test func lastReadOnlyWhenOlderThanTheCheckByAMinute() throws {
    // Geprüft vor 120 s: gelesen vor 130 s ist 10 s älter (kein Hinweis), vor 200 s 80 s älter (Hinweis).
    let list = try #require(CertList(pulse([
      cert("kubelet", "fresh", in: day, lastRead: 130), cert("kubelet", "old", in: day, lastRead: 200),
      cert("kubelet", "none", in: day), cert("kubelet", "exact", in: day, lastRead: 180),
    ])))
    #expect(list.certificates.map { list.isLastReadStale($0) } == [false, true, false, false])
  }

  @Test func moreThanListedAndCap() throws {
    let many = (0..<60).map { cert("kubelet", "n\($0)", in: Double($0 + 1) * day) }
    let list = try #require(CertList(pulse(many, total: 120)))
    #expect(list.certificates.count == 50)
    #expect(list.total == 120 && list.hidden == 70)
    // Nie weniger als gelistet, nie negativ.
    #expect(CertList(pulse([cert("kubelet", "a", in: day)], total: 0))?.total == 1)
    #expect(CertList(pulse([], total: -4))?.total == 0)
  }

  @Test func kubeletStates() throws {
    #expect(CertList(pulse([], kubelet: .ok))?.kubelet == .ok)
    #expect(CertList(pulse([], kubelet: .off))?.kubelet == .off)
    #expect(CertList(pulse([], kubelet: .noAccess))?.kubelet == .noAccess)
    let partial = try #require(CertList(pulse([], kubelet: .partial, unreachable: 2)))
    #expect(partial.kubelet == .partial(unreachable: 2))
    #expect(CertList(pulse([], kubelet: .partial, unreachable: -3))?.kubelet == .partial(unreachable: 0))
    #expect(CertList(pulse([], kubelet: .unspecified))?.kubelet == nil, "keine Angabe: keine Zeile")
  }

  @Test func badgeCountsThirtyDaysAndLessWithTheWorstTone() throws {
    let none = try #require(CertList(pulse([cert("cluster-ca", "ca", in: 9 * 365 * day), cert("kubelet", "n", in: 31 * day)])))
    #expect(none.badge(now: now) == nil, "ohne Zertifikate ab 30 Tagen kein Symbol")
    let some = try #require(CertList(pulse([cert("kubelet", "n", in: 5 * day), cert("apiserver", "a", in: 24 * day), cert("cluster-ca", "ca", in: 9 * 365 * day)])))
    #expect(some.badge(now: now) == CertList.Badge(count: 2, tone: .critical))
    let yellow = try #require(CertList(pulse([cert("apiserver", "a", in: 24 * day)])))
    #expect(yellow.badge(now: now) == CertList.Badge(count: 1, tone: .warning))
    // Mehr Zertifikate als gelistet: ab 30 Tagen sind alle gelistet (die kürzesten stehen vorn); die Gesamtzahl zählt nicht.
    #expect(CertList(pulse([], checkedAgo: nil))?.badge(now: now) == nil)
  }
}

/// Mitteilungen der Art `cert`.
@Suite struct CertPushTests {
  private func entry(_ switches: PushSwitches) throws -> (PushVectors, PushEntry) {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.notice_cert.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return (v, PushEntry(name: "Produktion", config: try PushClusterConfig(p), switches: switches))
  }

  private let withDetails = PushSwitches(red: false, yellow: false, green: false, details: true, certMin: .d30)
  private let noDetails = PushSwitches(red: false, yellow: false, green: false, details: false, certMin: .d30)
  /// 2027-01-04 00:00 UTC minus 5,5 Tage.
  private let now = Date(timeIntervalSince1970: 1_799_020_800 - 5.5 * 86_400)

  private func text(_ c: PushRewrite.Content) -> String { "\(c.title): \(c.body)" }
  private func info(_ st: String, lvl: String, n: Int = 1, blob: String? = nil) -> [AnyHashable: Any] {
    var i: [AnyHashable: Any] = ["cid": cid, "st": st, "k": "cert", "n": n, "lvl": lvl]
    if let blob { i["d"] = blob }
    return i
  }

  @Test func newByStage() throws {
    let (v, e) = try entry(withDetails)
    func c(_ lvl: String, _ lang: String) -> String {
      text(PushRewrite.content(userInfo: info("notice_new", lvl: lvl, blob: v.notice_cert.blob), entry: e, language: lang, now: now))
    }
    #expect(c("d7", "de") == "Cluster Produktion: Zertifikat läuft in 5 Tagen ab: kubelet node-3")
    #expect(c("d7", "en") == "Cluster Produktion: Certificate expires in 5 days: kubelet node-3")
    #expect(c("d1", "de") == "Cluster Produktion: Zertifikat läuft in 1 Tag ab: kubelet node-3")
    #expect(c("d1", "en") == "Cluster Produktion: Certificate expires in 1 day: kubelet node-3")
    #expect(c("d30", "de") == "Cluster Produktion: Zertifikat läuft in 8 Tagen ab: kubelet node-3", "mindestens 8 Tage bei d30")
    #expect(c("expired", "de") == "Cluster Produktion: Zertifikat abgelaufen: kubelet node-3")
    #expect(c("expired", "en") == "Cluster Produktion: Certificate expired: kubelet node-3")
  }

  @Test func daysStayInsideTheStage() throws {
    let (v, e) = try entry(withDetails)
    let late = Date(timeIntervalSince1970: 1_799_020_800 + 40 * 86_400)
    let early = Date(timeIntervalSince1970: 1_799_020_800 - 300 * 86_400)
    func c(_ lvl: String, at: Date) -> String {
      PushRewrite.content(userInfo: info("notice_new", lvl: lvl, blob: v.notice_cert.blob), entry: e, language: "de", now: at).body
    }
    #expect(c("d30", at: late) == "Zertifikat läuft in 8 Tagen ab: kubelet node-3", "Datum längst vorbei: untere Grenze der Stufe")
    #expect(c("d7", at: early) == "Zertifikat läuft in 7 Tagen ab: kubelet node-3", "Datum weit weg: obere Grenze der Stufe")
    #expect(c("d1", at: early) == "Zertifikat läuft in 1 Tag ab: kubelet node-3")
  }

  @Test func newWithoutDetailsIsGeneral() throws {
    let (v, e) = try entry(noDetails)
    let i = info("notice_new", lvl: "d7", blob: v.notice_cert.blob)
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "de", now: now)) == "Cluster Produktion: Ein Zertifikat läuft bald ab")
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "en", now: now)) == "Cluster Produktion: A certificate expires soon")
  }

  @Test func collection() throws {
    let (v, e) = try entry(withDetails)
    let i = info("notice_new", lvl: "d7", n: 3, blob: v.notice_cert.blob)
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "de", now: now)) == "Cluster Produktion: 3 Zertifikate laufen bald ab")
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "en", now: now)) == "Cluster Produktion: 3 certificates expire soon")
  }

  @Test func resolvedIsRenewed() throws {
    let (v, e) = try entry(withDetails)
    let one = info("notice_resolved", lvl: "d7", blob: v.notice_cert.blob)
    #expect(text(PushRewrite.content(userInfo: one, entry: e, language: "de", now: now)) == "Cluster Produktion: Zertifikat erneuert: kubelet node-3")
    #expect(text(PushRewrite.content(userInfo: one, entry: e, language: "en", now: now)) == "Cluster Produktion: Certificate renewed: kubelet node-3")
    let many = info("notice_resolved", lvl: "d7", n: 2)
    #expect(text(PushRewrite.content(userInfo: many, entry: e, language: "de", now: now)) == "Cluster Produktion: 2 Zertifikate erneuert")
    #expect(text(PushRewrite.content(userInfo: many, entry: e, language: "en", now: now)) == "Cluster Produktion: 2 certificates renewed")
    let (_, plain) = try entry(noDetails)
    #expect(text(PushRewrite.content(userInfo: one, entry: plain, language: "de", now: now)) == "Cluster Produktion: Zertifikat erneuert")
  }

  /// Ein Kurztext, der nicht passt (andere Art im AAD, anderer Cluster, kein JSON), gibt den allgemeinen Text.
  @Test func brokenBlobIsGeneral() throws {
    let (_, e) = try entry(withDetails)
    let json = #"{"k":"kubelet","n":"node-3","cn":"node-3","na":"2027-01-04"}"#
    let wrongKind = try sealCert(json, key: e.config.detailKey, kind: "cve")
    let wrongCluster = try sealCert(json, key: e.config.detailKey, clusterID: String(repeating: "0", count: 32))
    for blob in [wrongKind, wrongCluster, "%%%"] {
      let c = PushRewrite.content(userInfo: info("notice_new", lvl: "d7", blob: blob), entry: e, language: "de", now: now)
      #expect(text(c) == "Cluster Produktion: Ein Zertifikat läuft bald ab")
    }
  }

  /// Schwelle aus (auch wenn die für Sicherheitslücken an ist), unbekannter Cluster: allgemeiner Text ohne Namen.
  @Test func genericWithoutSwitch() throws {
    let (v, off) = try entry(PushSwitches(red: true, yellow: false, green: false, details: true, cveMin: .high))
    let i = info("notice_new", lvl: "d7", blob: v.notice_cert.blob)
    let generic = PushRewrite.Content(title: "Neuer Hinweis zu einem Cluster", body: "", thread: cid)
    #expect(PushRewrite.content(userInfo: i, entry: off, language: "de", now: now) == generic)
    #expect(PushRewrite.content(userInfo: i, entry: nil, language: "en", now: now).title == "New notice about a cluster")
  }

  /// Die Schwelle der anderen Art schaltet nichts frei.
  @Test func cveThresholdDoesNotOpenCertNotices() throws {
    let (v, e) = try entry(PushSwitches(red: false, yellow: false, green: false, details: true, certMin: .d30))
    var cve = info("notice_new", lvl: "high", blob: v.notice.blob)
    cve["k"] = "cve"
    #expect(PushRewrite.content(userInfo: cve, entry: e, language: "de", now: now).title == "Neuer Hinweis zu einem Cluster")
  }
}

@Suite struct CertThresholdTests {
  @Test func valuesAndDefault() {
    #expect(CertThreshold.allCases.map(\.rawValue) == ["", "d30", "d7"])
    #expect(PushSwitches.defaultNew.certMin == .d30)
    #expect(PushSwitches.off.certMin == .off)
    #expect(PushSwitches(red: false, yellow: false, green: false, details: false, certMin: .d7).anyOn)
    #expect(PushSwitches(red: false, yellow: false, green: false, details: false, certMin: .d7).hasDetails)
  }

  /// Ablagen ohne das Feld kennt der Relay ohne Schwelle: aus (die App meldet sie einmal neu an).
  @Test func storedSwitchesWithoutThresholdAreOff() throws {
    let old = try JSONDecoder().decode(
      PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false,"cveMin":"high"}"#.utf8))
    #expect(old.certMin == .off)
    #expect(old.cveMin == .high)
    let odd = try JSONDecoder().decode(
      PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false,"certMin":"d99"}"#.utf8))
    #expect(odd.certMin == .off)
    let s = PushSwitches(red: true, yellow: false, green: true, details: true, unreachable: true, cveMin: .medium, certMin: .d7)
    #expect(try JSONDecoder().decode(PushSwitches.self, from: JSONEncoder().encode(s)) == s)
  }
}

/// `notice_min` mit beiden Arten und die Rückfall-Kette bei älteren Relays.
@Suite struct RelayCertNoticeMinTests {
  static let device = "0123456789abcdef0123456789abcdef"
  static let token = String(repeating: "ab", count: 32)

  private func config(_ v: PushVectors) throws -> PushClusterConfig {
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return try PushClusterConfig(p)
  }

  private func body(_ stub: HTTPStub, _ i: Int) -> String { String(decoding: stub.requests[i].body, as: UTF8.self) }
  private func subscribe(_ stub: HTTPStub, _ s: PushSwitches) async throws -> RelaySupport {
    let v = try PushVectors.load()
    return try await RelayClient(session: stub.session).subscribe(try config(v), deviceID: Self.device, apnsToken: Self.token, switches: s)
  }

  private let both = PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true, cveMin: .high, certMin: .d30)

  @Test func sendsBothThresholds() async throws {
    let stub = HTTPStub { _ in .init(status: 200) }
    let r = try await subscribe(stub, both)
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: true))
    #expect(body(stub, 0).hasSuffix(#""unreachable":true,"notice_min":{"cve":"high","cert":"d30"}}"#))
  }

  @Test func sendsOnlyTheSetOnes() async throws {
    var s = both
    s.cveMin = .off
    let stub = HTTPStub { _ in .init(status: 200) }
    _ = try await subscribe(stub, s)
    #expect(body(stub, 0).hasSuffix(#""notice_min":{"cert":"d30"}}"#))
    s.certMin = .d7
    s.cveMin = .critical
    let stub2 = HTTPStub { _ in .init(status: 200) }
    _ = try await subscribe(stub2, s)
    #expect(body(stub2, 0).hasSuffix(#""notice_min":{"cve":"critical","cert":"d7"}}"#))
    s.certMin = .off
    let stub3 = HTTPStub { _ in .init(status: 200) }
    _ = try await subscribe(stub3, s)
    #expect(body(stub3, 0).hasSuffix(#""notice_min":{"cve":"critical"}}"#))
  }

  /// Ein Relay, der nur `cve` kennt, lehnt `cert` ab: ohne `cert` anmelden, `cve` bleibt.
  @Test func relayKnowingOnlyCveKeepsCve() async throws {
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains(#""cert""#) ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await subscribe(stub, both)
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: false))
    #expect(stub.requests.count == 2)
    #expect(body(stub, 1).hasSuffix(#""unreachable":true,"notice_min":{"cve":"high"}}"#))
  }

  /// Nur `cert` gewählt und abgelehnt: ohne Schwelle anmelden, sonst nichts verloren.
  @Test func certAloneRejected() async throws {
    var s = both
    s.cveMin = .off
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains("notice_min") ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await subscribe(stub, s)
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: false))
    #expect(stub.requests.count == 2)
    #expect(body(stub, 1).hasSuffix(#""unreachable":true}"#))
  }

  /// Ein Relay ohne Hinweise: beide Schwellen abgelehnt, „Nicht erreichbar“ bleibt.
  @Test func relayWithoutNotices() async throws {
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains("notice_min") ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await subscribe(stub, both)
    #expect(r == RelaySupport(unreachable: true, notices: false, certNotices: false))
    #expect(stub.requests.count == 3)
    #expect(body(stub, 2).hasSuffix(#""unreachable":true}"#))
  }

  /// Noch älter: kennt auch „Nicht erreichbar“ nicht.
  @Test func oldestRelay() async throws {
    let stub = HTTPStub { r in
      let b = String(decoding: r.body, as: UTF8.self)
      return b.contains("notice_min") || b.contains("unreachable") ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await subscribe(stub, both)
    #expect(r == RelaySupport(unreachable: false, notices: false, certNotices: false))
    #expect(stub.requests.count == 4)
  }

  /// Nichts gesendet, nichts abgelehnt.
  @Test func nothingRequestedNothingRejected() async throws {
    let stub = HTTPStub { _ in .init(status: 200) }
    let r = try await subscribe(stub, PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true))
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: true))
    #expect(!body(stub, 0).contains("notice_min"))
  }
}
