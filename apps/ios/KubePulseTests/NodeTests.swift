import Foundation
import KubePulseKit
import XCTest

@testable import KubePulse

// Nodes kommen und gehen (Plan `2026-12-20-node-lifecycle.md`, Aufgabe 7): „tritt bei“ / „in Wartung“ im Detail,
// Einträge im Verlauf, Schalter „Verschwundene Nodes“ mit Rückfall, Einstellungen Anlaufzeit und Wartungsfrist.

/// Agent-Attrappe für `GetClusterSettings` / `SetClusterSettings`.
final class FakeSettings: ClusterSettingsSource, @unchecked Sendable {
  private let lock = NSLock()
  private var grace: ClusterGrace
  private var getFailure: (any Error)?
  private var setFailure: (any Error)?
  private var saved: [(join: Int, maintenance: Int, base: Int64)] = []
  private var reads = 0

  init(_ grace: ClusterGrace = ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 0, editable: true, persisted: true)) {
    self.grace = grace
  }

  /// Stand beim Agenten (ändert sich auch durch ein anderes Gerät).
  var current: ClusterGrace {
    get { lock.lock(); defer { lock.unlock() }; return grace }
    set { lock.lock(); grace = newValue; lock.unlock() }
  }
  var failRead: (any Error)? {
    get { lock.lock(); defer { lock.unlock() }; return getFailure }
    set { lock.lock(); getFailure = newValue; lock.unlock() }
  }
  var failSave: (any Error)? {
    get { lock.lock(); defer { lock.unlock() }; return setFailure }
    set { lock.lock(); setFailure = newValue; lock.unlock() }
  }
  var saves: [(join: Int, maintenance: Int, base: Int64)] { lock.lock(); defer { lock.unlock() }; return saved }
  var readCount: Int { lock.lock(); defer { lock.unlock() }; return reads }

  func clusterSettings(accessToken: String) async throws -> ClusterGrace {
    let (failure, g): ((any Error)?, ClusterGrace) = lock.withLock {
      reads += 1
      return (getFailure, grace)
    }
    if let failure { throw failure }
    return g
  }

  func setClusterSettings(joinMinutes: Int, maintenanceMinutes: Int, baseVersion: Int64, accessToken: String) async throws -> ClusterGrace {
    let (failure, g): ((any Error)?, ClusterGrace) = lock.withLock {
      saved.append((joinMinutes, maintenanceMinutes, baseVersion))
      if setFailure == nil {
        grace.joinMinutes = joinMinutes
        grace.maintenanceMinutes = maintenanceMinutes
        grace.version += 1
      }
      return (setFailure, grace)
    }
    if let failure { throw failure }
    return g
  }
}

extension AppModelTests {
  // MARK: Schalter „Verschwundene Nodes“

  func testNewClusterSubscribesWithTheNodeSwitch() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    guard case .put(_, let switches, _)? = rig.relay.calls.first else { return XCTFail("keine Anmeldung") }
    XCTAssertTrue(switches.nodeLost)
    XCTAssertTrue(model.pushRecords[id]?.active.nodeLost ?? false)
    XCTAssertTrue(model.nodeNoticesSupported(id))
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.switches.nodeLost, true, "die Extension braucht den Schalter")
  }

  /// Ein Relay ohne `node`: angemeldet mit `cve` und `cert`, `node` vorgemerkt; der Schalter ist gesperrt.
  func testRelayWithoutNodeKeepsCertAndCveAndDefersNode() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noNodeNotices = true
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .high)
    XCTAssertEqual(model.pushRecords[id]?.active.certMin, .d30, "die Schwelle für Zertifikate geht nicht verloren")
    XCTAssertEqual(model.pushRecords[id]?.active.nodeLost, false)
    XCTAssertFalse(model.nodeNoticesSupported(id))
    XCTAssertTrue(model.certNoticesSupported(id))
    XCTAssertEqual(model.pushRecords[id]?.deferredNode, true)
    XCTAssertNil(model.pushRecords[id]?.deferredCert)
  }

  func testDeferredNodeSwitchIsRetriedTheNextDay() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noNodeNotices = true
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let calls = rig.relay.calls.count
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls, "nicht vor Ablauf eines Tages")

    rig.relay.noNodeNotices = false
    clock.advance(25 * 3600)
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: .defaultNew, token: apnsToken))
    XCTAssertEqual(model.pushRecords[id]?.active.nodeLost, true)
    XCTAssertTrue(model.nodeNoticesSupported(id))
    XCTAssertNil(model.pushRecords[id]?.deferredNode)
    XCTAssertNil(model.pushProblem)
  }

  /// Nur der Schalter „Verschwundene Nodes“ an (alles andere aus) bleibt eine Anmeldung.
  func testNodeSwitchAloneKeepsTheSubscription() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let only = PushSwitches(red: false, yellow: false, green: false, details: false, nodeLost: true)
    await model.setPush(only, for: id)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: only, token: apnsToken))
    XCTAssertFalse(rig.relay.calls.contains(.delete(cluster: cfg.clusterID)))
  }

  /// Bestand vor dem Update: Jeder angemeldete Cluster meldet sich einmal still neu an, jetzt mit „Verschwundene
  /// Nodes“ an. Cluster ohne Schalter bleiben aus.
  func testExistingSubscriptionsGetTheNodeSwitchOnce() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let on = try await addCluster(first, name: "Produktion", push: true)
    let off = try await addCluster(first, name: "Staging", push: false)
    await first.didReceiveAPNsToken(apnsToken)
    // Ablage der vorigen Version: mit `certMin`, ohne `nodeLost`.
    let old = #"{"\#(on.uuidString)":{"clusterID":"\#(cfg.clusterID)","active":{"red":true,"yellow":false,"green":false,"details":false,"unreachable":true,"cveMin":"high","certMin":"d30"},"attempts":0}}"#
    defaults.set(Data(old.utf8), forKey: AppModel.pushRecordsKey)
    defaults.removeObject(forKey: AppModel.nodesMigratedKey)
    defaults.removeObject(forKey: AppModel.supportMigratedKey)

    rig.relay.fail(.unavailable, times: 4)
    let model = makeModel(push: rig.env)
    for _ in 0..<4 { await model.syncPush() }
    XCTAssertNil(model.pushProblem, "keine Fehlermeldung für etwas, das der Nutzer nicht ausgelöst hat")
    XCTAssertEqual(model.pushRecords[on]?.active.nodeLost, false, "angemeldet erst, wenn der Relay es angenommen hat")

    await model.syncPush()
    let want = PushSwitches.defaultNew
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: want, token: apnsToken))
    XCTAssertEqual(model.pushState(of: on), .ready(want, blocked: false))
    XCTAssertEqual(model.pushState(of: off), .ready(.off, blocked: false))

    let count = rig.relay.calls.count
    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, count, "nur einmal")
  }

  func testMigrationSetsTheNodeSwitchInTheDefaults() async throws {
    defaults.set(Data(#"{"red":true,"yellow":true,"green":false,"details":false,"unreachable":true,"cveMin":"high","certMin":"d30"}"#.utf8), forKey: AppModel.pushDefaultsKey)
    defaults.set(true, forKey: AppModel.silenceMigratedKey)
    defaults.set(true, forKey: AppModel.noticesMigratedKey)
    defaults.set(true, forKey: AppModel.certsMigratedKey)
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    XCTAssertTrue(model.pushDefaults.nodeLost)
    XCTAssertEqual(model.pushDefaults.certMin, .d30)
  }

  /// „Aus“ nach der Umstellung bleibt auch nach einem Neustart aus.
  func testExplicitNodeOffSurvivesRestart() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let id = try await addCluster(first, name: "Produktion", push: true)
    await first.didReceiveAPNsToken(apnsToken)
    var off = PushSwitches.defaultNew
    off.nodeLost = false
    await first.setPush(off, for: id)
    let calls = rig.relay.calls.count
    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls)
    XCTAssertEqual(again.pushState(of: id), .ready(off, blocked: false))
  }

  // MARK: Einstellungen

  func testSettingsLoadForOidcDevice() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 15, maintenanceMinutes: 60, version: 2, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertEqual(model.nodeSettings[id], nil, "vor dem Laden nichts")
    await model.loadNodeSettings(id)
    XCTAssertEqual(model.nodeSettings[id], .ready(fake.current, note: nil))
  }

  /// Älterer Agent ohne den Aufruf: kein Abschnitt, keine Fehlermeldung.
  func testSettingsHiddenForAgentWithoutTheCall() async throws {
    let fake = FakeSettings()
    fake.failRead = ClusterSettingsError.unsupported
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    XCTAssertEqual(model.nodeSettings[id], .unavailable)
    XCTAssertNil(model.errorMessage)
  }

  func testSaveSendsTheBaseVersionAndShowsTheNewState() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 4, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(fake.saves.map { [$0.join, $0.maintenance, Int($0.base)] }, [[20, 90, 4]])
    XCTAssertEqual(model.nodeSettings[id], .ready(fake.current, note: nil))
    XCTAssertEqual(fake.current.version, 5)
  }

  /// Zwischenzeitlich geändert (ABORTED): neu laden, den gültigen Stand zeigen und es sagen.
  func testStaleSaveReloadsAndTellsTheUser() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 1, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    fake.current = ClusterGrace(joinMinutes: 25, maintenanceMinutes: 120, version: 2, editable: true, persisted: true)
    fake.failSave = ClusterSettingsError.changed
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.nodeSettings[id], .ready(fake.current, note: .changed))
    XCTAssertNil(model.errorMessage)
    XCTAssertEqual(fake.readCount, 2, "neu geladen")
  }

  /// Der Hinweis gilt für eine Anzeige: Der nächste Speichern-Versuch räumt ihn weg.
  func testChangedNoteIsClearedByTheNextSave() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 1, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    fake.failSave = ClusterSettingsError.changed
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    fake.failSave = nil
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.nodeSettings[id], .ready(fake.current, note: nil))
  }

  /// Der Agent erlaubt es dem Gerät nicht (mehr): neu laden, jetzt gesperrt.
  func testNotAllowedReloadsAsReadOnly() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 1, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    fake.current.editable = false
    fake.failSave = ClusterSettingsError.notAllowed
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.nodeSettings[id], .ready(fake.current, note: nil))
    XCTAssertEqual(model.nodeSettings[id].flatMap { $0.grace?.editable }, false)
  }

  /// Schritte der Stepper: Anlaufzeit 1 min, Wartungsfrist 5 min (wie Android).
  func testStepperSteps() {
    XCTAssertEqual(NodeSettingsSection.joinStep, 1)
    XCTAssertEqual(NodeSettingsSection.maintenanceStep, 5)
  }

  /// Nur UNIMPLEMENTED blendet den Abschnitt aus; sonst ohne Stand ein Fehlertext im Abschnitt.
  func testLoadErrorWithoutStateShowsTheErrorInTheSection() async throws {
    let fake = FakeSettings()
    fake.failRead = URLError(.notConnectedToInternet)
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    XCTAssertEqual(model.nodeSettings[id], .failed(UserMessage.text(for: URLError(.notConnectedToInternet))))
    XCTAssertNil(model.errorMessage, "kein Fenster, der Text steht im Abschnitt")
  }

  /// Schlägt ein erneutes Laden fehl, bleibt der geladene Stand; der Fehlertext kommt dazu.
  func testLoadErrorKeepsTheLoadedState() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 15, maintenanceMinutes: 60, version: 2, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    fake.failRead = URLError(.timedOut)
    await model.loadNodeSettings(id)
    XCTAssertEqual(model.nodeSettings[id], .ready(fake.current, note: nil))
    XCTAssertEqual(model.nodeSettingsLoadError[id], UserMessage.text(for: URLError(.timedOut)))
    fake.failRead = nil
    await model.loadNodeSettings(id)
    XCTAssertNil(model.nodeSettingsLoadError[id], "gelungenes Laden räumt den Fehler weg")
  }

  /// Zu viele Änderungen (RESOURCE_EXHAUSTED): kurzer Text, die Werte bleiben.
  func testRateLimitedSaveShowsTheShortText() async throws {
    let fake = FakeSettings()
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    let before = model.nodeSettings[id]
    fake.failSave = ClusterSettingsError.rateLimited
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.errorMessage, L10n.string("settings.tooMany"))
    XCTAssertEqual(model.nodeSettings[id], before)
  }

  /// INVALID_ARGUMENT: kurzer Text, die Werte bleiben.
  func testInvalidSaveShowsTheRangeText() async throws {
    let fake = FakeSettings()
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    let before = model.nodeSettings[id]
    fake.failSave = ClusterSettingsError.invalid
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.errorMessage, L10n.string("settings.outOfRange"))
    XCTAssertEqual(model.nodeSettings[id], before)
  }

  /// ABORTED, danach schlägt das Neuladen fehl: Fehler zeigen, „Inzwischen geändert“ bleibt.
  func testFailedReloadAfterAbortedShowsTheErrorAndKeepsTheNote() async throws {
    let fake = FakeSettings(ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 1, editable: true, persisted: true))
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    fake.failSave = ClusterSettingsError.changed
    fake.failRead = URLError(.notConnectedToInternet)
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.nodeSettings[id]?.note, .changed)
    XCTAssertEqual(model.errorMessage, UserMessage.text(for: URLError(.notConnectedToInternet)))
  }

  /// Anderer Fehler: der Stand bleibt, der Nutzer bekommt die Meldung.
  func testOtherSaveFailureKeepsTheStateAndShowsAMessage() async throws {
    let fake = FakeSettings()
    let model = makeModel(settings: fake)
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    await model.loadNodeSettings(id)
    let before = model.nodeSettings[id]
    fake.failSave = URLError(.notConnectedToInternet)
    await model.saveNodeSettings(id, joinMinutes: 20, maintenanceMinutes: 90)
    XCTAssertEqual(model.nodeSettings[id], before)
    XCTAssertNotNil(model.errorMessage)
  }
}

@MainActor
final class NodeAppTests: XCTestCase {
  override func tearDown() async throws {
    DemoScenario.resetDefaults()
  }

  private func pulse(
    _ status: Kubepulse_V1_Status, ready: Int32, total: Int32, joining: Int32 = 0, maintenance: Int32 = 0,
    nodes: [(String, Kubepulse_V1_NodeState)] = []
  ) -> Kubepulse_V1_Pulse {
    var p = Kubepulse_V1_Pulse()
    p.status = status
    p.nodesReady = ready
    p.nodesTotal = total
    p.nodesJoining = joining
    p.nodesMaintenance = maintenance
    p.notReadyNodes = nodes.map { n in
      var x = Kubepulse_V1_NotReadyNode()
      x.name = n.0
      x.state = n.1
      return x
    }
    return p
  }

  private func summary(_ p: Kubepulse_V1_Pulse) -> ClusterSummary {
    ClusterSummary(state: .live(p, receivedAt: Date()), now: Date())
  }

  // MARK: Kopfzeile

  func testHeadlineNamesJoiningAndMaintenanceNodes() {
    let joining = summary(pulse(.green, ready: 4, total: 5, joining: 1))
    XCTAssertEqual(joining.statusLine(language: "de"), "Grün · 4/5 Nodes · 1 tritt bei")
    XCTAssertEqual(joining.statusLine(language: "en"), "Green · 4/5 nodes · 1 joining")
    let maintenance = summary(pulse(.green, ready: 4, total: 5, maintenance: 1))
    XCTAssertEqual(maintenance.statusLine(language: "de"), "Grün · 4/5 Nodes · 1 in Wartung")
    XCTAssertEqual(maintenance.statusLine(language: "en"), "Green · 4/5 nodes · 1 in maintenance")
    let both = summary(pulse(.green, ready: 3, total: 5, joining: 2, maintenance: 0))
    XCTAssertEqual(both.statusLine(language: "de"), "Grün · 3/5 Nodes · 2 treten bei")
    let plain = summary(pulse(.green, ready: 5, total: 5))
    XCTAssertEqual(plain.statusLine(language: "de"), "Grün · 5/5 Nodes", "ohne beitretende Nodes wie bisher")
  }

  /// Rot nennt nur die wirklich nicht bereiten Nodes, nicht die beitretenden oder in Wartung.
  func testRedHeadlineCountsOnlyRealProblems() {
    let s = summary(pulse(.red, ready: 3, total: 6, joining: 1, maintenance: 1))
    XCTAssertEqual(s.statusLine(language: "en"), "Red · 1 node not ready")
    XCTAssertEqual(summary(pulse(.red, ready: 3, total: 5)).statusLine(language: "de"), "Rot · 2 Nodes nicht bereit")
  }

  // MARK: Liste

  func testNodeRowsFollowTheState() {
    let s = summary(pulse(.red, ready: 2, total: 5, joining: 1, maintenance: 1, nodes: [
      ("a", .notReady), ("b", .joining), ("c", .maintenance), ("d", .unspecified),
    ]))
    XCTAssertEqual(s.notReadyNodes.map { NodeKind($0.state) }, [.notReady, .joining, .maintenance, .notReady])
  }

  func testRowTexts() {
    let since = Date(timeIntervalSince1970: 1_800_000_000)
    let now = since.addingTimeInterval(3 * 60)
    func text(_ k: NodeKind, _ lang: String) -> String { NodeText.state(k, since: since, now: now, language: lang) }
    XCTAssertEqual(text(.notReady, "de"), "nicht bereit · 3 min")
    XCTAssertEqual(text(.joining, "de"), "tritt bei · 3 min")
    XCTAssertEqual(text(.maintenance, "de"), "in Wartung · 3 min")
    XCTAssertEqual(text(.notReady, "en"), "not ready · 3 min")
    XCTAssertEqual(text(.joining, "en"), "joining · 3 min")
    XCTAssertEqual(text(.maintenance, "en"), "in maintenance · 3 min")
    XCTAssertEqual(NodeText.state(.joining, since: nil, now: now, language: "de"), "tritt bei")
    XCTAssertEqual(NodeText.state(.maintenance, since: nil, now: now, language: "en"), "in maintenance")
    XCTAssertEqual(NodeText.state(.notReady, since: nil, now: now, language: "de"), "nicht bereit")
  }

  // MARK: Verlauf

  private func entry(_ kind: LogEntry.Kind, _ name: String = "node-3") -> LogEntry {
    LogEntry(id: "aa", clusterID: UUID(), time: Date(), kind: kind, reasons: [name])
  }

  func testEventTexts() {
    let de: [(LogEntry.Kind, String)] = [
      (.nodeLost, "node-3 verschwunden (nicht vom Autoscaler entfernt)"),
      (.nodeRemovedAutoscaler, "node-3 entfernt (Autoscaler)"),
      (.nodeRemovedMaintenance, "node-3 entfernt (Wartung)"),
      (.nodeRemoved, "node-3 entfernt"),
      (.nodeJoined, "node-3 beigetreten"),
      (.nodeChanged, "node-3 geändert"),
    ]
    for (k, text) in de { XCTAssertEqual(EventText.title(entry(k), language: "de"), text) }
    let en: [(LogEntry.Kind, String)] = [
      (.nodeLost, "node-3 disappeared (not removed by an autoscaler)"),
      (.nodeRemovedAutoscaler, "node-3 removed (autoscaler)"),
      (.nodeRemovedMaintenance, "node-3 removed (maintenance)"),
      (.nodeRemoved, "node-3 removed"),
      (.nodeJoined, "node-3 joined"),
      (.nodeChanged, "node-3 changed"),
    ]
    for (k, text) in en { XCTAssertEqual(EventText.title(entry(k), language: "en"), text) }
  }

  /// Der Name steht schon im Titel: keine zweite Zeile „node-3 nicht bereit“.
  func testNodeEventsHaveNoReasonLine() {
    XCTAssertEqual(EventText.reasons(entry(.nodeLost), language: "de"), "")
    XCTAssertEqual(EventText.spokenTitle(entry(.nodeJoined), language: "en"), "node-3 joined")
    for k in [LogEntry.Kind.nodeLost, .nodeRemoved, .nodeJoined, .nodeChanged] {
      XCTAssertFalse(EventText.symbol(k).isEmpty)
    }
  }

  // MARK: Texte

  func testSettingsAndPushTexts() {
    let pairs: [(String, String, String)] = [
      ("push.node", "Verschwundene Nodes", "Disappeared nodes"),
      ("push.nodeFooter",
       "Verschwundene Nodes: Mitteilung, wenn ein Node verschwindet, ohne dass ein Autoscaler oder eine Wartung ihn entfernt hat. Mit „Details mitsenden“ nennt sie den Node. Läuft der Agent nur mit einer Replika auf dem verlorenen Host, kann die Meldung fehlen.",
       "Disappeared nodes: notifies when a node vanishes without an autoscaler or maintenance having removed it. With “Include details” it names the node. If the agent runs as a single replica on the lost host, the notification can be missing."),
      ("nodes.footer",
       "Ein Node, der nicht bereit ist, färbt die Ampel nicht rot, solange er beitritt (Anlaufzeit) oder gesperrt ist (Wartungsfrist).",
       "A node that is not ready does not turn the light red while it joins (join grace) or while it is cordoned (maintenance grace)."),
      ("settings.tooMany", "Zu viele Änderungen, bitte gleich noch einmal versuchen.", "Too many changes, please try again shortly."),
      ("settings.outOfRange", "Wert außerhalb des erlaubten Bereichs.", "Value outside the allowed range."),
      ("nodes.title", "Nodes", "Nodes"),
      ("nodes.join", "Anlaufzeit neuer Nodes", "Join grace for new nodes"),
      ("nodes.maintenance", "Wartungsfrist gesperrter Nodes", "Maintenance grace for cordoned nodes"),
      ("nodes.readOnly", "Nur die Einrichtung per Anmeldung kann das ändern", "Only the setup via sign-in can change this"),
      ("nodes.notPersisted", "Gilt bis zum Neustart des Agents (Push aus)", "Applies until the agent restarts (push off)"),
      ("nodes.changed", "Inzwischen geändert, bitte prüfen", "Changed in the meantime, please check"),
    ]
    for (key, de, en) in pairs {
      XCTAssertEqual(L10n.string(key, language: "de"), de, key)
      XCTAssertEqual(L10n.string(key, language: "en"), en, key)
    }
    XCTAssertEqual(L10n.format("nodes.minutes %lld", 15, language: "de"), "15 min")
    XCTAssertEqual(L10n.format("nodes.minutes %lld", 15, language: "en"), "15 min")
    XCTAssertEqual(L10n.string("push.nodeUnsupported", language: "de"), "Dein Relay kennt Hinweise zu verschwundenen Nodes noch nicht")
    XCTAssertEqual(L10n.string("push.nodeUnsupported", language: "en"), "Your relay does not support notices about disappeared nodes yet")
  }

  // MARK: Demo

  /// Die Demo zeigt im docker-lab einen beitretenden Node und Node-Einträge im Verlauf.
  func testDemoShowsAJoiningNodeAndNodeEvents() async throws {
    let model = DemoScenario.makeModel()
    await model.flushEventLog()
    let lab = try XCTUnwrap(model.clusters.first { $0.config.name == "docker-lab" }?.id)
    let s = model.summary(of: lab, now: Date())
    XCTAssertEqual(s.statusLine(language: "de"), "Grün · 4/5 Nodes · 1 tritt bei")
    XCTAssertEqual(s.notReadyNodes.map { NodeKind($0.state) }, [.joining])
    XCTAssertTrue(model.events(for: lab).contains { $0.kind == .nodeJoined })
    XCTAssertTrue(model.events.contains { $0.kind == .nodeLost || $0.kind == .nodeRemovedAutoscaler })
  }

  /// Die Demo zeigt die Einstellungen mit den Standardwerten, änderbar, ohne Netz.
  func testDemoSettingsAreEditableWithDefaults() async throws {
    let model = DemoScenario.makeModel()
    let lab = try XCTUnwrap(model.clusters.first { $0.config.name == "docker-lab" }?.id)
    await model.loadNodeSettings(lab)
    XCTAssertEqual(model.nodeSettings[lab]?.grace?.joinMinutes, 10)
    XCTAssertEqual(model.nodeSettings[lab]?.grace?.maintenanceMinutes, 30)
    XCTAssertEqual(model.nodeSettings[lab]?.grace?.editable, true)
    await model.saveNodeSettings(lab, joinMinutes: 20, maintenanceMinutes: 45)
    XCTAssertEqual(model.nodeSettings[lab]?.grace?.joinMinutes, 20)
  }
}
