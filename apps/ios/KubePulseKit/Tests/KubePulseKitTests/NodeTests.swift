import CryptoKit
import GRPCCore
import Foundation
import SwiftProtobuf
import Testing
@testable import KubePulseKit

private let cid = "66bd7e29306bc0837bebbf2b330fbb46"

private func sealNode(_ json: String, key: Data, clusterID: String = cid, kind: String = "node") throws -> String {
  let box = try AES.GCM.seal(Data(json.utf8), using: SymmetricKey(data: key), authenticating: Data("\(clusterID)/\(kind)".utf8))
  return try #require(box.combined).base64EncodedString()
}

/// Kurztext eines Hinweises `node`: gleicher Vektor wie in Go (`testdata/push/vectors.json`, `notice_node`).
@Suite struct NodeNoticeCipherTests {
  @Test func opensTheSharedVector() throws {
    let v = try PushVectors.load()
    let plain = try NoticeCipher.open(key: hexData(v.detail_key), clusterID: v.notice_node.cluster_id, kind: v.notice_node.kind, blob: v.notice_node.blob)
    #expect(String(decoding: plain, as: UTF8.self) == v.notice_node.plaintext)
    let d = try NodeDetails(json: plain)
    #expect(d.name == "node-3")
    #expect(d.lostAt == Date(timeIntervalSince1970: 1_797_762_600), "2026-12-20 10:30 UTC")
    #expect(d.wasReady == false)
    #expect(d.notReadyMinutes == 12)
    #expect(d.unplanned)
  }

  @Test func detailsAreCleanedAndNeedAName() throws {
    #expect(throws: (any Error).self) { try NodeDetails(json: Data(#"{"t":"2026-12-20T10:30:00Z"}"#.utf8)) }
    #expect(throws: (any Error).self) { try NodeDetails(json: Data("[]".utf8)) }
    let d = try NodeDetails(json: Data(#"{"n":"no\u202ede\n3","t":"gestern","s":"ready","m":-4}"#.utf8))
    #expect(d.name == "no de 3")
    #expect(d.lostAt == nil, "kein Datum")
    #expect(d.wasReady)
    #expect(d.notReadyMinutes == 0, "nie negativ")
  }
}

/// Mitteilungen der Art `node`.
@Suite struct NodePushTests {
  private func entry(_ switches: PushSwitches) throws -> (PushVectors, PushEntry) {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.notice_node.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return (v, PushEntry(name: "Produktion", config: try PushClusterConfig(p), switches: switches))
  }

  private let withDetails = PushSwitches(red: false, yellow: false, green: false, details: true, nodeLost: true)
  private let noDetails = PushSwitches(red: false, yellow: false, green: false, details: false, nodeLost: true)

  private func text(_ c: PushRewrite.Content) -> String { "\(c.title): \(c.body)" }
  private func info(_ st: String = "notice_new", n: Int = 1, blob: String? = nil) -> [AnyHashable: Any] {
    var i: [AnyHashable: Any] = ["cid": cid, "st": st, "k": "node", "n": n, "lvl": "lost"]
    if let blob { i["d"] = blob }
    return i
  }

  @Test func oneNodeWithDetails() throws {
    let (v, e) = try entry(withDetails)
    let i = info(blob: v.notice_node.blob)
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "de")) == "Cluster Produktion: Node node-3 ist verschwunden (nicht vom Autoscaler entfernt)")
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "en")) == "Cluster Produktion: Node node-3 disappeared (not removed by an autoscaler)")
  }

  @Test func collection() throws {
    let (v, e) = try entry(withDetails)
    let i = info(n: 4, blob: v.notice_node.blob)
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "de")) == "Cluster Produktion: 4 Nodes verschwunden")
    #expect(text(PushRewrite.content(userInfo: i, entry: e, language: "en")) == "Cluster Produktion: 4 nodes disappeared")
  }

  @Test func withoutDetailsSwitchOrBlob() throws {
    let (v, plain) = try entry(noDetails)
    let i = info(blob: v.notice_node.blob)
    #expect(text(PushRewrite.content(userInfo: i, entry: plain, language: "de")) == "Cluster Produktion: Ein Node ist verschwunden")
    #expect(text(PushRewrite.content(userInfo: i, entry: plain, language: "en")) == "Cluster Produktion: A node disappeared")
    let (_, e) = try entry(withDetails)
    #expect(text(PushRewrite.content(userInfo: info(), entry: e, language: "de")) == "Cluster Produktion: Ein Node ist verschwunden")
  }

  /// Ein Kurztext, der nicht passt (andere Art im AAD, anderer Cluster, kein JSON), gibt den Satz ohne Details.
  @Test func brokenBlobIsGeneralSentence() throws {
    let (_, e) = try entry(withDetails)
    let json = #"{"n":"node-3","t":"2026-12-20T10:30:00Z","s":"ready","m":0,"u":true}"#
    let wrongKind = try sealNode(json, key: e.config.detailKey, kind: "cert")
    let wrongCluster = try sealNode(json, key: e.config.detailKey, clusterID: String(repeating: "0", count: 32))
    for blob in [wrongKind, wrongCluster, "%%%"] {
      #expect(text(PushRewrite.content(userInfo: info(blob: blob), entry: e, language: "de")) == "Cluster Produktion: Ein Node ist verschwunden")
    }
  }

  /// Schalter aus (auch wenn andere Arten an sind) oder unbekannter Cluster: allgemeiner Text ohne Namen.
  @Test func genericWithoutSwitch() throws {
    let (v, off) = try entry(PushSwitches(red: true, yellow: false, green: false, details: true, cveMin: .high, certMin: .d30))
    let i = info(blob: v.notice_node.blob)
    let generic = PushRewrite.Content(title: "Neuer Hinweis zu einem Cluster", body: "", thread: cid)
    #expect(PushRewrite.content(userInfo: i, entry: off, language: "de") == generic)
    #expect(PushRewrite.content(userInfo: i, entry: nil, language: "en").title == "New notice about a cluster")
  }

  /// Der Schalter öffnet nur die eigene Art.
  @Test func nodeSwitchDoesNotOpenOtherKinds() throws {
    let (_, e) = try entry(withDetails)
    var i = info()
    i["k"] = "cert"
    #expect(PushRewrite.content(userInfo: i, entry: e, language: "de").title == "Neuer Hinweis zu einem Cluster")
  }
}

@Suite struct NodeSwitchTests {
  @Test func storeOfThePreviousVersionDecodesWithTheSwitchOff() throws {
    let old = try JSONDecoder().decode(
      PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false,"unreachable":true,"cveMin":"high","certMin":"d30"}"#.utf8))
    #expect(!old.nodeLost, "so kennt es der Relay; die App meldet einmal still um")
    let roundTrip = try JSONDecoder().decode(PushSwitches.self, from: JSONEncoder().encode(PushSwitches.defaultNew))
    #expect(roundTrip.nodeLost)
  }

  @Test func nodeSwitchAloneKeepsTheSubscriptionAndOffersDetails() {
    let s = PushSwitches(red: false, yellow: false, green: false, details: false, nodeLost: true)
    #expect(s.anyOn && s.hasDetails)
  }
}

@Suite struct NodeSubscribeTests {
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

  private func body(_ r: HTTPStub.Request) -> String { String(decoding: r.body, as: UTF8.self) }

  /// Relay ohne `node` (und damit auch ohne das neuere `support`): `cert` und `cve` gelten weiter.
  @Test func relayWithoutNodeKeepsCertAndCve() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains(#""node""#) ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token, switches: .defaultNew)
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: true, nodeNotices: false, supportNotices: false))
    #expect(stub.requests.count == 3)
    #expect(body(stub.requests[2]).hasSuffix(#""notice_min":{"cve":"high","cert":"d30"}}"#))
  }

  /// Relay, der nur `cve` kennt: `support`, `node` und `cert` fallen weg, `cve` bleibt.
  @Test func relayWithOnlyCveKeepsCve() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      let b = String(decoding: r.body, as: UTF8.self)
      return b.contains(#""node""#) || b.contains(#""cert""#) ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token, switches: .defaultNew)
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: false, nodeNotices: false, supportNotices: false))
    #expect(stub.requests.count == 4, "alle Arten, ohne `support`, ohne `node`, ohne `cert`")
    #expect(body(stub.requests[3]).hasSuffix(#""notice_min":{"cve":"high"}}"#))
  }

  /// Nur `node` an (Rest aus): ein Relay ohne `node` bekommt die Anmeldung ohne `notice_min`.
  @Test func nodeOnlyOnOldRelay() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains("notice_min") ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token,
      switches: PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true, nodeLost: true))
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: true, nodeNotices: false))
    #expect(stub.requests.count == 2)
  }
}

private func nodeState(_ s: Kubepulse_V1_NodeState) -> NodeKind { NodeKind(s) }

@Suite struct NodeCountsTests {
  @Test func stateMapsToKindUnspecifiedIsNotReady() {
    #expect(nodeState(.unspecified) == .notReady, "älterer Agent")
    #expect(nodeState(.notReady) == .notReady)
    #expect(nodeState(.joining) == .joining)
    #expect(nodeState(.maintenance) == .maintenance)
    #expect(nodeState(.UNRECOGNIZED(9)) == .notReady, "unbekannt: wie nicht bereit")
  }

  private func pulse(ready: Int32, total: Int32, joining: Int32 = 0, maintenance: Int32 = 0) -> Kubepulse_V1_Pulse {
    var p = Kubepulse_V1_Pulse()
    p.nodesReady = ready
    p.nodesTotal = total
    p.nodesJoining = joining
    p.nodesMaintenance = maintenance
    return p
  }

  @Test func countsAreClampedToWhatIsNotReady() {
    #expect(NodeCounts(pulse(ready: 4, total: 5, joining: 1)) == NodeCounts(ready: 4, total: 5, joining: 1, maintenance: 0))
    #expect(NodeCounts(pulse(ready: 3, total: 5, joining: 1, maintenance: 1)).maintenance == 1)
    // Ein fehlerhafter Agent: mehr „tritt bei“ als nicht bereite Nodes, negative Zahlen.
    let odd = NodeCounts(pulse(ready: 4, total: 5, joining: 7, maintenance: 3))
    #expect(odd.joining == 1 && odd.maintenance == 0)
    #expect(NodeCounts(pulse(ready: 5, total: 5, joining: -2, maintenance: -1)) == NodeCounts(ready: 5, total: 5, joining: 0, maintenance: 0))
    #expect(NodeCounts(Kubepulse_V1_Pulse()) == NodeCounts(ready: 0, total: 0, joining: 0, maintenance: 0))
  }

  /// Nur „nicht bereit“ zählt als Fehler: der Rest der Nicht-Bereiten ohne die beiden Gruppen.
  @Test func realProblemsAreTheRemainder() {
    #expect(NodeCounts(pulse(ready: 2, total: 5, joining: 1, maintenance: 1)).notReady == 1)
    #expect(NodeCounts(pulse(ready: 4, total: 5, joining: 1)).notReady == 0)
  }
}

/// Einträge im Verlauf zu Änderungen der Node-Liste.
@Suite struct NodeEventLogTests {
  private let cluster = UUID()
  private let base = Date(timeIntervalSince1970: 1_800_000_000)

  private func event(_ kind: String, _ name: String, _ reason: String = "", id: String = "aa11", at: TimeInterval = 0) -> Kubepulse_V1_PulseEvent {
    var e = Kubepulse_V1_PulseEvent()
    e.id = id
    e.time = .init(date: base.addingTimeInterval(at))
    e.from = .green
    e.to = .green
    var n = Kubepulse_V1_NodeEvent()
    n.kind = kind
    n.name = name
    n.reason = reason
    e.nodeEvent = n
    return e
  }

  private func kind(_ k: String, _ r: String = "") -> LogEntry.Kind? {
    EventLog.entry(from: event(k, "node-3", r), clusterID: cluster)?.kind
  }

  @Test func kindsFollowTheEvent() {
    #expect(kind("lost", "unplanned") == .nodeLost)
    #expect(kind("lost") == .nodeLost)
    #expect(kind("removed", "autoscaler") == .nodeRemovedAutoscaler)
    #expect(kind("removed", "maintenance") == .nodeRemovedMaintenance)
    #expect(kind("removed", "irgendwas") == .nodeRemoved, "unbekannter Grund: neutral")
    #expect(kind("joined") == .nodeJoined)
    #expect(kind("zukunft") == .nodeChanged, "unbekannte Art: neutral")
  }

  @Test func nodeEventIsNotAColorChange() throws {
    let e = try #require(EventLog.entry(from: event("lost", "node-3", "unplanned"), clusterID: cluster))
    #expect(e.reasons == ["node-3"])
    #expect(e.from == nil && e.to == nil)
    #expect(e.time == base)
    #expect(e.kind.isAgent)
  }

  @Test func nameIsCleanedAndNeverEmpty() throws {
    let e = try #require(EventLog.entry(from: event("joined", "no\u{202E}de\n7"), clusterID: cluster))
    #expect(e.reasons == ["node7"])
    let empty = try #require(EventLog.entry(from: event("joined", "\u{7}"), clusterID: cluster))
    #expect(empty.reasons == [EventLog.emptyName])
  }

  @Test func eventWithoutValidIdIsDropped() {
    #expect(EventLog.entry(from: event("lost", "n", id: "XYZ"), clusterID: cluster) == nil)
  }

  private func log() -> EventLog { EventLog(store: MemoryEventLogStore(), now: { self.base.addingTimeInterval(600) }) }

  @Test func twoReplicasMakeOneEntry() async throws {
    let l = log()
    try await l.merge(agent: [event("lost", "node-3", "unplanned", id: "aa11", at: 0)], clusterID: cluster, recordingSince: base.addingTimeInterval(-100))
    try await l.merge(agent: [event("lost", "node-3", "unplanned", id: "bb22", at: 20)], clusterID: cluster, recordingSince: base.addingTimeInterval(-100))
    let nodes = await l.entries(cluster: cluster).filter { $0.kind == .nodeLost }
    #expect(nodes.count == 1)
    #expect(nodes[0].time == base, "die frühere Meldung bleibt")
  }

  @Test func differentNodesOrKindsStaySeparate() async throws {
    let l = log()
    try await l.merge(
      agent: [
        event("lost", "node-3", id: "aa11", at: 0), event("lost", "node-4", id: "aa12", at: 5),
        event("joined", "node-3", id: "aa13", at: 10), event("lost", "node-3", id: "aa14", at: 100),
      ], clusterID: cluster, recordingSince: base.addingTimeInterval(-100))
    let nodes = await l.entries(cluster: cluster).filter { $0.kind.isNode }
    #expect(nodes.count == 4, "verloren, anderer Node, beigetreten, wieder verloren dazwischen")
  }

  @Test func nodeEntriesAreCappedApartFromColorChanges() async throws {
    let l = EventLog(store: MemoryEventLogStore(), now: { self.base.addingTimeInterval(7200) }, maxAgentEntries: 200)
    var events: [Kubepulse_V1_PulseEvent] = []
    for i in 0..<(EventLog.maxNodeEntries + 20) {
      events.append(event("joined", "n\(i)", id: String(format: "%04x", i + 1), at: Double(i) * 10))
    }
    var change = Kubepulse_V1_PulseEvent()
    change.id = "ffff"
    change.time = .init(date: base)
    change.from = .green
    change.to = .red
    events.append(change)
    try await l.merge(agent: events, clusterID: cluster, recordingSince: base.addingTimeInterval(-100))
    let all = await l.entries(cluster: cluster)
    #expect(all.filter { $0.kind.isNode }.count == EventLog.maxNodeEntries)
    #expect(all.contains { $0.kind == .colorChange }, "Node-Einträge verdrängen keine Farbwechsel")
  }
}

/// Anlaufzeit und Wartungsfrist beim Agenten.
@Suite struct ClusterGraceTests {
  private func proto(join: Int64, maint: Int64, version: Int64 = 3, editable: Bool = true, persisted: Bool = true) -> Kubepulse_V1_ClusterSettings {
    var s = Kubepulse_V1_ClusterSettings()
    s.joinGrace = .init(seconds: join)
    s.maintenanceGrace = .init(seconds: maint)
    s.version = version
    s.editable = editable
    s.persisted = persisted
    return s
  }

  @Test func readsMinutesAndFlags() {
    let g = ClusterGrace(proto(join: 600, maint: 1800, version: 7, editable: false, persisted: false))
    #expect(g == ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 7, editable: false, persisted: false))
  }

  @Test func agentValuesOutsideTheRangeAreClamped() {
    let g = ClusterGrace(proto(join: 0, maint: 999_999))
    #expect(g.joinMinutes == 2 && g.maintenanceMinutes == 240)
    let low = ClusterGrace(proto(join: 30, maint: 60))
    #expect(low.joinMinutes == 2 && low.maintenanceMinutes == 5)
  }

  @Test func validityFollowsTheRanges() {
    func g(_ j: Int, _ m: Int) -> ClusterGrace { ClusterGrace(joinMinutes: j, maintenanceMinutes: m, version: 1, editable: true, persisted: true) }
    #expect(g(2, 5).isValid && g(60, 240).isValid && g(10, 30).isValid)
    #expect(!g(1, 30).isValid && !g(61, 30).isValid && !g(10, 4).isValid && !g(10, 241).isValid)
    #expect(ClusterGrace.defaults == ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 0, editable: false, persisted: false))
  }
}

/// Einstellungen beim Agenten (`GetClusterSettings`, `SetClusterSettings`).
extension AgentConnectionTests {
  private func settings(join: Int64 = 600, maint: Int64 = 1800, version: Int64 = 3, editable: Bool = true) -> Kubepulse_V1_ClusterSettings {
    var s = Kubepulse_V1_ClusterSettings()
    s.joinGrace = .init(seconds: join)
    s.maintenanceGrace = .init(seconds: maint)
    s.version = version
    s.editable = editable
    s.persisted = true
    return s
  }

  private func connection(
    _ result: Result<Kubepulse_V1_ClusterSettings, RPCError>, invite: Bool = false
  ) async throws -> (AgentConnection, TestAgent) {
    let device = try testDevice(enrollCA: enrollCA)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA, settings: result)
    let addr = "127.0.0.1:\(agent.port)"
    let config = invite ? testInviteConfig(addr: addr, serverCA: serverCA) : testConfig(addr: addr, serverCA: serverCA)
    return (AgentConnection(config: config, device: try makeDeviceIdentity(key: device.key, chain: device.chain)), agent)
  }

  @Test func readsTheSettingsWithBearer() async throws {
    let (conn, agent) = try await connection(.success(settings(editable: false)))
    defer { Task { await agent.stop() } }
    let g = try await conn.clusterSettings(accessToken: "tok-s")
    #expect(g == ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 3, editable: false, persisted: true))
    #expect(agent.methods.with { $0 } == ["GetClusterSettings"])
    #expect(agent.authorizations.with { $0 } == ["Bearer tok-s"])
  }

  @Test func invitedDeviceSendsNoAuthorization() async throws {
    let (conn, agent) = try await connection(.success(settings(editable: false)), invite: true)
    defer { Task { await agent.stop() } }
    _ = try await conn.clusterSettings(accessToken: "must-not-be-sent")
    #expect(agent.authorizationCounts.with { $0 } == [0])
  }

  @Test func savesMinutesWithTheBaseVersion() async throws {
    let (conn, agent) = try await connection(.success(settings(join: 900, maint: 3600, version: 4)))
    defer { Task { await agent.stop() } }
    let g = try await conn.setClusterSettings(
      joinMinutes: 15, maintenanceMinutes: 60, baseVersion: 3, accessToken: "tok-s")
    #expect(g.version == 4 && g.joinMinutes == 15 && g.maintenanceMinutes == 60)
    let sent = try #require(agent.settingsRequests.with { $0 }.first)
    #expect(sent.joinGrace.seconds == 900 && sent.maintenanceGrace.seconds == 3600 && sent.baseVersion == 3)
  }

  @Test func valuesOutsideTheRangeNeverLeaveTheDevice() async throws {
    let (conn, agent) = try await connection(.success(settings()))
    defer { Task { await agent.stop() } }
    for (j, m) in [(1, 30), (61, 30), (10, 4), (10, 241)] {
      await #expect(throws: ClusterSettingsError.invalid) {
        _ = try await conn.setClusterSettings(joinMinutes: j, maintenanceMinutes: m, baseVersion: 0, accessToken: "t")
      }
    }
    #expect(agent.settingsRequests.with { $0 }.isEmpty)
  }

  @Test(arguments: [
    (RPCError.Code.unimplemented, ClusterSettingsError.unsupported),
    (.permissionDenied, .notAllowed),
    (.aborted, .changed),
    (.invalidArgument, .invalid),
    (.resourceExhausted, .rateLimited),
  ])
  func mapsRejections(code: RPCError.Code, expected: ClusterSettingsError) async throws {
    let (conn, agent) = try await connection(.failure(RPCError(code: code, message: "no")))
    defer { Task { await agent.stop() } }
    await #expect(throws: expected) {
      _ = try await conn.setClusterSettings(joinMinutes: 10, maintenanceMinutes: 30, baseVersion: 0, accessToken: "t")
    }
  }

  @Test func oldAgentWithoutTheCallIsUnsupportedOnRead() async throws {
    let (conn, agent) = try await connection(.failure(RPCError(code: .unimplemented, message: "unimplemented")))
    defer { Task { await agent.stop() } }
    await #expect(throws: ClusterSettingsError.unsupported) { _ = try await conn.clusterSettings(accessToken: "t") }
  }

  @Test func otherFailuresStayAsTheyAre() async throws {
    let (conn, agent) = try await connection(.failure(RPCError(code: .unavailable, message: "down")))
    defer { Task { await agent.stop() } }
    await #expect(throws: RPCError.self) { _ = try await conn.clusterSettings(accessToken: "t") }
  }
}

/// Fix-Runde: Namen in Hinweisen und Format-Zeichen.
@Suite struct NodeNameCleaningTests {
  @Test func nodeNameIsCutTo64Characters() throws {
    let d = try NodeDetails(json: Data(("{\"n\":\"" + String(repeating: "a", count: 200) + "\"}").utf8))
    #expect(d.name.count == 64)
  }

  /// Die Länge zählt in Codepoints wie in Android (`SanitiseTest.lengthLimitCountsCodePoints`): Ein Buchstabe mit
  /// Tausenden kombinierenden Akzenten ist sonst „ein Zeichen“ und kommt ungekürzt durch.
  @Test func sanitiseLimitCountsCodePoints() {
    let stacked = "a" + String(repeating: "\u{301}", count: 5000)
    #expect(PushText.sanitise(stacked, max: 64).unicodeScalars.count == 64)
    #expect(PushText.sanitise(String(repeating: "😀", count: 10), max: 3) == "😀😀😀")
    #expect(PushText.sanitise("a\u{200B}  b c", max: 3) == "a b")
    #expect(PushText.sanitise("ab cd", max: 3) == "ab")
    #expect(PushText.sanitise("Cafe\u{301}", max: 5) == "Cafe\u{301}")
  }

  @Test func sanitiseStripsAllFormatCharacters() {
    // U+061C (Arabic letter mark), U+200B-U+200D (zero width), U+FEFF (BOM), U+2060 (word joiner)
    let dirty = "a\u{061C}b\u{200B}c\u{200C}d\u{200D}e\u{FEFF}f\u{2060}g"
    #expect(PushText.sanitise(dirty, max: 80) == "a b c d e f g")
  }
}
