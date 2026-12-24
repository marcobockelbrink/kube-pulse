import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

/// Verschlüsselt wie `pushproto.SealNotice` (nur für Tests): AAD = cluster_id "/" kind.
private func sealNotice(_ json: String, key: Data, clusterID: String, kind: String) throws -> String {
  let box = try AES.GCM.seal(Data(json.utf8), using: SymmetricKey(data: key), authenticating: Data("\(clusterID)/\(kind)".utf8))
  return try #require(box.combined).base64EncodedString()
}

private let cid = "66bd7e29306bc0837bebbf2b330fbb46"

/// Kurztext eines Hinweises: gleicher Vektor wie in Go und Android (`testdata/push/vectors.json`, `notice`).
@Suite struct NoticeCipherTests {
  @Test func opensTheSharedVector() throws {
    let v = try PushVectors.load()
    let plain = try NoticeCipher.open(key: hexData(v.detail_key), clusterID: v.notice.cluster_id, kind: v.notice.kind, blob: v.notice.blob)
    #expect(String(decoding: plain, as: UTF8.self) == v.notice.plaintext)
    #expect(try CVEDetails(json: plain)
      == CVEDetails(id: "CVE-2025-1767", component: "kubelet", level: .high, current: "1.31.2×3", fixed: "1.31.5"))
  }

  @Test func refusesWrongInput() throws {
    let v = try PushVectors.load()
    let key = hexData(v.detail_key)
    func fails(_ why: Comment, key: Data = key, clusterID: String = v.notice.cluster_id, kind: String = "cve", blob: String = v.notice.blob) {
      #expect(throws: (any Error).self, why) { try NoticeCipher.open(key: key, clusterID: clusterID, kind: kind, blob: blob) }
    }
    fails("andere Art (AAD)", kind: "eol")
    fails("anderer Cluster (AAD)", clusterID: String(repeating: "0", count: 32))
    fails("Status-Details sind kein Hinweis", blob: v.details.blob)
    fails("kein Base64", blob: "%%%")
    fails("zu kurz", blob: "AAAA")
    fails("falscher Schlüssel", key: Data(repeating: 1, count: 32))
    fails("Schlüssellänge", key: Data(repeating: 1, count: 16))
    fails("zu lang", blob: String(repeating: "A", count: 257))
  }

  @Test func detailsAreCleanedAndNeedAnID() throws {
    #expect(throws: (any Error).self) { try CVEDetails(json: Data(#"{"c":"kubelet","s":"high"}"#.utf8)) }
    #expect(throws: (any Error).self) { try CVEDetails(json: Data("[]".utf8)) }
    let d = try CVEDetails(json: Data(#"{"id":"CVE-1\u202e\n2","c":"kube\u0007let","s":"severe","v":"","f":7}"#.utf8))
    #expect(d.id == "CVE-1 2")
    #expect(d.component == "kube let")
    #expect(d.level == nil, "unbekannte Stufe")
    #expect(d.current == "" && d.fixed == "")
  }
}

@Suite struct PushNoticeCVETests {
  @Test func readsKindCountAndLevel() {
    let n = PushNotice(userInfo: ["cid": cid, "st": "notice_new", "k": "cve", "n": 4, "lvl": "critical"])
    #expect(n?.status == .noticeNew)
    #expect(n?.kind == "cve")
    #expect(n?.count == 4)
    #expect(n?.level == "critical")
    // Die Extension reicht nur Zeichenketten weiter.
    #expect(PushNotice(userInfo: ["cid": cid, "st": "notice_resolved", "k": "cve", "n": "2"])?.count == 2)
    #expect(PushNotice(userInfo: ["cid": cid, "st": "notice_resolved"])?.status == .noticeResolved)
  }

  @Test func ignoresNonsense() {
    func n(_ extra: [String: Any]) -> PushNotice? {
      PushNotice(userInfo: ["cid": cid, "st": "notice_new"].merging(extra) { $1 })
    }
    #expect(n(["n": true])?.count == 0)
    #expect(n(["n": -3])?.count == 0)
    #expect(n(["n": "x"])?.count == 0)
    #expect(n(["n": 10_000_000])?.count == PushNotice.maxCount)
    #expect(n(["k": "CVE"])?.kind == nil)
    #expect(n(["k": String(repeating: "a", count: 33)])?.kind == nil)
    #expect(n(["lvl": "Critical!"])?.level == nil)
  }

  /// Sammelmitteilung ohne Kurztext: Anzahl und höchste Stufe.
  @Test func summaryText() {
    let n = PushNotice(userInfo: ["cid": cid, "st": "notice_new", "k": "cve", "n": 4, "lvl": "critical"])!
    let de = PushText.render(n, name: "Produktion", notice: nil, language: "de")
    #expect(de.title == "Cluster Produktion")
    #expect(de.body == "4 neue Sicherheitslücken, höchste: kritisch")
    let en = PushText.render(n, name: "Produktion", notice: nil, language: "en")
    #expect(en.title == "Cluster Produktion")
    #expect(en.body == "4 new vulnerabilities, highest: critical")
  }
}

/// Was die Notification Service Extension aus einem Hinweis macht.
@Suite struct PushRewriteCVETests {
  private func entry(_ switches: PushSwitches) throws -> (PushVectors, PushEntry) {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.notice.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return (v, PushEntry(name: "Produktion", config: try PushClusterConfig(p), switches: switches))
  }

  private let withDetails = PushSwitches(red: true, yellow: false, green: false, details: true, cveMin: .high)
  private let noDetails = PushSwitches(red: true, yellow: false, green: false, details: false, cveMin: .high)

  private func text(_ c: PushRewrite.Content) -> String { "\(c.title): \(c.body)" }

  @Test func singleNewWithDetails() throws {
    let (v, e) = try entry(withDetails)
    let info: [AnyHashable: Any] = ["cid": cid, "st": "notice_new", "k": "cve", "n": 1, "lvl": "high", "d": v.notice.blob]
    let de = PushRewrite.content(userInfo: info, entry: e, language: "de")
    #expect(text(de) == "Cluster Produktion: CVE-2025-1767 (hoch) in kubelet 1.31.2×3, behoben in 1.31.5")
    #expect(de.thread == cid)
    let en = PushRewrite.content(userInfo: info, entry: e, language: "en")
    #expect(text(en) == "Cluster Produktion: CVE-2025-1767 (high) in kubelet 1.31.2×3, fixed in 1.31.5")
  }

  @Test func singleNewWithoutFixOrVersion() throws {
    let (_, e) = try entry(withDetails)
    let blob = try sealNotice(#"{"id":"CVE-2026-1","c":"kube-apiserver","s":"critical","v":"1.31.2,1.31.4×2","f":""}"#,
                              key: e.config.detailKey, clusterID: cid, kind: "cve")
    let info: [AnyHashable: Any] = ["cid": cid, "st": "notice_new", "k": "cve", "n": 1, "lvl": "critical", "d": blob]
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "de"))
      == "Cluster Produktion: CVE-2026-1 (kritisch) in kube-apiserver 1.31.2, 1.31.4×2, noch kein Fix")
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "en"))
      == "Cluster Produktion: CVE-2026-1 (critical) in kube-apiserver 1.31.2, 1.31.4×2, no fix yet")
  }

  @Test func singleNewWithoutDetailsSwitch() throws {
    let (v, e) = try entry(noDetails)
    let info: [AnyHashable: Any] = ["cid": cid, "st": "notice_new", "k": "cve", "n": 1, "lvl": "high", "d": v.notice.blob]
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "de")) == "Cluster Produktion: 1 neue Sicherheitslücke, höchste: hoch")
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "en")) == "Cluster Produktion: 1 new vulnerability, highest: high")
  }

  @Test func collection() throws {
    let (_, e) = try entry(withDetails)
    let info: [AnyHashable: Any] = ["cid": cid, "st": "notice_new", "k": "cve", "n": 4, "lvl": "critical"]
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "de")) == "Cluster Produktion: 4 neue Sicherheitslücken, höchste: kritisch")
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "en")) == "Cluster Produktion: 4 new vulnerabilities, highest: critical")
  }

  @Test func resolved() throws {
    let (v, e) = try entry(withDetails)
    let one: [AnyHashable: Any] = ["cid": cid, "st": "notice_resolved", "k": "cve", "n": 1, "lvl": "high", "d": v.notice.blob]
    #expect(text(PushRewrite.content(userInfo: one, entry: e, language: "de")) == "Cluster Produktion: CVE-2025-1767 behoben")
    #expect(text(PushRewrite.content(userInfo: one, entry: e, language: "en")) == "Cluster Produktion: CVE-2025-1767 fixed")
    let many: [AnyHashable: Any] = ["cid": cid, "st": "notice_resolved", "k": "cve", "n": 3, "lvl": "high"]
    #expect(text(PushRewrite.content(userInfo: many, entry: e, language: "de")) == "Cluster Produktion: 3 Sicherheitslücken behoben")
    #expect(text(PushRewrite.content(userInfo: many, entry: e, language: "en")) == "Cluster Produktion: 3 vulnerabilities fixed")
    let (_, plain) = try entry(noDetails)
    #expect(text(PushRewrite.content(userInfo: one, entry: plain, language: "de")) == "Cluster Produktion: 1 Sicherheitslücke behoben")
  }

  /// Schwelle aus, fremde Art, unbekannter Cluster: allgemeiner Text ohne Namen.
  @Test func genericWithoutSwitchOrKnownKind() throws {
    let (v, off) = try entry(PushSwitches(red: true, yellow: false, green: false, details: true))
    let info: [AnyHashable: Any] = ["cid": cid, "st": "notice_new", "k": "cve", "n": 1, "lvl": "high", "d": v.notice.blob]
    let generic = PushRewrite.Content(title: "Neuer Hinweis zu einem Cluster", body: "", thread: cid)
    #expect(PushRewrite.content(userInfo: info, entry: off, language: "de") == generic)
    let (_, on) = try entry(withDetails)
    var other = info
    other["k"] = "eol"
    #expect(PushRewrite.content(userInfo: other, entry: on, language: "de") == generic)
    #expect(PushRewrite.content(userInfo: info, entry: nil, language: "en").title == "New notice about a cluster")
  }

  /// Ein Kurztext, der nicht passt (anderer Cluster oder Art), fällt auf die Anzahl zurück.
  @Test func brokenBlobFallsBackToCount() throws {
    let (_, e) = try entry(withDetails)
    let wrongKind = try sealNotice(#"{"id":"CVE-2026-1","c":"x","s":"high","v":"","f":""}"#, key: e.config.detailKey, clusterID: cid, kind: "eol")
    let info: [AnyHashable: Any] = ["cid": cid, "st": "notice_new", "k": "cve", "n": 1, "lvl": "high", "d": wrongKind]
    #expect(text(PushRewrite.content(userInfo: info, entry: e, language: "de")) == "Cluster Produktion: 1 neue Sicherheitslücke, höchste: hoch")
  }
}

/// Schwelle je Cluster in den Push-Schaltern.
@Suite struct CVEThresholdTests {
  @Test func valuesAndDefault() throws {
    #expect(CVEThreshold.allCases.map(\.rawValue) == ["", "medium", "high", "critical"])
    #expect(PushSwitches.defaultNew.cveMin == .high)
    #expect(PushSwitches.off.cveMin == .off)
    #expect(PushSwitches(red: false, yellow: false, green: false, details: false, cveMin: .critical).anyOn)
  }

  /// Ablagen ohne das Feld kennt der Relay ohne Schwelle: aus (die App meldet sie einmal neu an).
  @Test func storedSwitchesWithoutThresholdAreOff() throws {
    let old = try JSONDecoder().decode(PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false}"#.utf8))
    #expect(old.cveMin == .off)
    let odd = try JSONDecoder().decode(PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false,"cveMin":"severe"}"#.utf8))
    #expect(odd.cveMin == .off)
    let s = PushSwitches(red: true, yellow: false, green: true, details: true, unreachable: true, cveMin: .medium)
    #expect(try JSONDecoder().decode(PushSwitches.self, from: JSONEncoder().encode(s)) == s)
  }
}

@Suite struct RelayNoticeMinTests {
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

  @Test func sendsThresholdAsLastField() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    let r = try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token, switches: .defaultNew)
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: true, nodeNotices: true))
    #expect(String(decoding: stub.requests[0].body, as: UTF8.self).hasSuffix(#""unreachable":true,"notice_min":{"cve":"high","cert":"d30","node":"lost","support":"due"}}"#))
  }

  @Test func thresholdOffLeavesTheFieldOut() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token,
      switches: PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true))
    #expect(!String(decoding: stub.requests[0].body, as: UTF8.self).contains("notice_min"))
  }

  /// Ein Relay ohne Hinweise lehnt das Feld ab: ohne es anmelden, „Nicht erreichbar“ bleibt.
  @Test func relayWithoutNotices() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains("notice_min")
        ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token, switches: .defaultNew)
    #expect(r == RelaySupport(unreachable: true, notices: false, certNotices: false, nodeNotices: false, supportNotices: false))
    #expect(stub.requests.count == 5, "mit allen Arten, ohne `support`, ohne `node`, nur mit `cve`, ohne Schwelle")
    #expect(String(decoding: stub.requests[4].body, as: UTF8.self).hasSuffix(#""unreachable":true}"#))
  }

  /// Noch älter: kennt weder Hinweise noch „Nicht erreichbar“.
  @Test func oldestRelay() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      let b = String(decoding: r.body, as: UTF8.self)
      return b.contains("notice_min") || b.contains("unreachable") ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let ts = Date(timeIntervalSince1970: TimeInterval(v.subscription_signature.timestamp))
    let r = try await RelayClient(session: stub.session, now: { ts }).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token,
      switches: PushSwitches(red: true, yellow: false, green: false, details: true, cveMin: .high))
    #expect(r == RelaySupport(unreachable: false, notices: false, certNotices: true))
    #expect(stub.requests.count == 3)
    #expect(String(decoding: stub.requests[2].body, as: UTF8.self) == v.subscription_signature.body)
  }
}

/// Was das Cluster-Detail zu Sicherheitslücken zeigt.
@Suite struct CVEListTests {
  private let now = Date(timeIntervalSince1970: 1_800_000_000)

  private func finding(_ id: String, _ s: Kubepulse_V1_CveSeverity, url: String = "", managed: Bool = false) -> Kubepulse_V1_Vulnerability {
    var x = Kubepulse_V1_Vulnerability()
    x.id = id
    x.component = "kubelet"
    x.severity = s
    var a = Kubepulse_V1_VersionCount()
    a.version = "1.31.2"
    a.nodes = 3
    var api = Kubepulse_V1_VersionCount()
    api.version = "1.31.4"
    x.current = [a, api]
    x.fixedVersions = ["1.31.6"]
    x.url = url
    x.managed = managed
    return x
  }

  private func pulse(_ state: Kubepulse_V1_CveState, listAge: TimeInterval? = nil, _ list: [Kubepulse_V1_Vulnerability] = [], total: Int32 = 0) -> Kubepulse_V1_Pulse {
    var p = Kubepulse_V1_Pulse()
    p.cve.state = state
    if let listAge { p.cve.listTime = .init(date: now.addingTimeInterval(-listAge)) }
    p.cve.vulnerabilities = list
    p.cve.vulnerabilitiesTotal = total
    return p
  }

  @Test func states() {
    #expect(CVEList(Kubepulse_V1_Pulse()).state == .agentTooOld, "Agent ohne das Feld")
    #expect(CVEList(pulse(.unspecified)).state == .agentTooOld)
    #expect(CVEList(pulse(.noPush)).state == .noPush)
    #expect(CVEList(pulse(.pending)).state == .pending)
    let ok = CVEList(pulse(.ok, listAge: 2 * 3600))
    #expect(ok.state == .ok)
    #expect(!ok.isStale(now: now))
    #expect(ok.listTime == now.addingTimeInterval(-2 * 3600))
    #expect(CVEList(pulse(.ok, listAge: 25 * 3600)).isStale(now: now), "älter als 24 h")
    #expect(CVEList(pulse(.ok, listAge: 23 * 3600)).badge == nil, "nichts offen: kein Schild")
    #expect(CVEList(pulse(.noPush)).badge == nil)
  }

  @Test func findings() throws {
    let list = CVEList(pulse(.ok, listAge: 60, [
      finding("CVE-2026-1234", .high, url: "https://www.cve.org/CVERecord?id=CVE-2026-1234"),
      finding("CVE-2026-0987\u{202E}", .unspecified, url: "http://example.org/x", managed: true),
      finding("CVE-2026-0001", .low, url: "javascript:alert(1)"),
    ], total: 2))
    #expect(list.vulnerabilities.map(\.id) == ["CVE-2026-1234", "CVE-2026-0987", "CVE-2026-0001"])
    let first = try #require(list.vulnerabilities.first)
    #expect(first.level == .high)
    #expect(first.component == "kubelet")
    #expect(first.current == [.init(version: "1.31.2", nodes: 3), .init(version: "1.31.4", nodes: 0)])
    #expect(first.fixed == ["1.31.6"])
    #expect(first.url?.absoluteString == "https://www.cve.org/CVERecord?id=CVE-2026-1234")
    #expect(list.vulnerabilities[1].level == .medium, "ohne Stufe gilt mittel")
    #expect(list.vulnerabilities[1].url == nil, "nur https")
    #expect(list.vulnerabilities[1].managed)
    #expect(list.vulnerabilities[2].url == nil)
    #expect(list.total == 3 && list.hidden == 0, "nie weniger als gelistet")
    #expect(list.badge == CVEList.Badge(count: 3, level: .high))
  }

  @Test func moreThanListed() {
    let list = CVEList(pulse(.ok, listAge: 60, [finding("CVE-2026-1", .critical), finding("CVE-2026-2", .medium)], total: 60))
    #expect(list.total == 60)
    #expect(list.hidden == 58)
    #expect(list.badge == CVEList.Badge(count: 60, level: .critical))
  }
}
