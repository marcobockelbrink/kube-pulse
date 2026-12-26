import Foundation
import KubePulseKit
import XCTest

@testable import KubePulse

// Demo-Modus: erfundene Cluster ohne Netz, Keychain oder echte Ablagen.

@MainActor
final class DemoTests: XCTestCase {
  override func tearDown() async throws {
    DemoScenario.resetDefaults()
  }

  // MARK: Szenario

  /// Genau drei Cluster, alle mit Daten (wie in Prüfhinweisen, Store-Texten und Website).
  func testScenarioHasThreeLiveClusters() {
    let model = DemoScenario.makeModel()
    XCTAssertEqual(model.clusters.map(\.config.name), [DemoScenario.productionName, "Staging", "docker-lab"])
    for c in model.clusters {
      guard case .live = model.state(of: c.id) else { return XCTFail("\(c.config.name) nicht live") }
    }
  }

  /// The first demo cluster is named in the app's language, like the widget preview; same as Android.
  func testFirstDemoClusterIsNamedInTheAppLanguage() throws {
    for (language, name) in [("en", "Production"), ("de", "Produktion")] {
      let path = try XCTUnwrap(Bundle.main.path(forResource: language, ofType: "lproj"))
      let bundle = try XCTUnwrap(Bundle(path: path))
      XCTAssertEqual(bundle.localizedString(forKey: "demo.cluster.production", value: nil, table: nil), name)
    }
    XCTAssertEqual(
      DemoScenario.makeModel().clusters.first?.config.name,
      Bundle.main.localizedString(forKey: "demo.cluster.production", value: nil, table: nil))
  }

  func testScenarioDoesNotTouchStandardDefaults() {
    let before = Set(UserDefaults.standard.dictionaryRepresentation().keys)
    let model = DemoScenario.makeModel()
    model.sceneBecameActive()
    XCTAssertEqual(Set(UserDefaults.standard.dictionaryRepresentation().keys), before)
    XCTAssertFalse(model.lockEnabled)
    XCTAssertFalse(model.isLocked)
  }

  func testScenarioHasHistory() async {
    let model = DemoScenario.makeModel()
    await model.flushEventLog()
    XCTAssertFalse(model.events.isEmpty)
  }

  /// Staging zeigt alles Neue: Einzelheiten zu crashenden Pods, hängende Pods, einen Node-Hinweis.
  func testStagingShowsProblemDetailsStuckPodsAndANodeNotice() throws {
    let model = DemoScenario.makeModel()
    let s = model.summary(of: try id(model, "Staging"), now: Date())
    let pods = s.problemGroups.flatMap(\.pods)
    let api = try XCTUnwrap(pods.first { $0.name == "api-7f9c4d8b6-x2kqp" })
    XCTAssertEqual(api.reason, "OOMKilled")
    XCTAssertEqual(api.exitCode, 137)
    XCTAssertFalse(api.container.isEmpty)
    XCTAssertFalse(api.image.isEmpty)
    let stuck = pods.filter { $0.kind == .stuck }
    XCTAssertEqual(stuck.count, Int(DemoScenario.stagingStuck))
    XCTAssertTrue(stuck.contains { $0.reason == "Unschedulable" })
    XCTAssertTrue(stuck.allSatisfy { $0.since != nil })
    XCTAssertEqual(s.hiddenProblemPods, 5)
    XCTAssertEqual(s.reason(language: "de"), "25 Pods crashen, 2 Pods hängen, 1 Rollout hängt")
    XCTAssertEqual(s.nodeNotices.map { ProblemText.notice($0, language: "de") }, ["Speicher knapp"])
    XCTAssertEqual(s.nodeNotices.map(\.name), ["worker-2"])
    XCTAssertEqual(s.nodeResources.map(\.name), ["worker-2", "worker-1", "worker-3"])
    XCTAssertEqual(s.light, .yellow)
    // Hinweise ändern die Farbe nie: auch nach dem Wechsel auf Grün bleibt der Hinweis.
    let driver = DemoDriver(model: model)
    driver.step()
    let green = model.summary(of: try id(model, "Staging"), now: Date())
    XCTAssertEqual(green.light, .green)
    XCTAssertTrue(green.problemGroups.isEmpty)
    XCTAssertEqual(green.nodeNotices.count, 1)
  }

  /// Staging zeigt einen hängenden Rollout: Deployment `web`, neue Pods werden nicht bereit (1 von 3).
  func testStagingShowsAStuckRollout() throws {
    let model = DemoScenario.makeModel()
    let s = model.summary(of: try id(model, "Staging"), now: Date())
    let web = try XCTUnwrap(s.stuckRollouts.first)
    XCTAssertEqual(s.stuckRollouts.count, 1)
    XCTAssertEqual(web.name, "web")
    XCTAssertEqual(web.namespace, "shop")
    XCTAssertEqual(web.kind, "Deployment")
    XCTAssertEqual(web.reason, .notReady)
    XCTAssertEqual(web.ready, 1)
    XCTAssertEqual(web.desired, 3)
    XCTAssertNotNil(web.since)
    XCTAssertEqual(s.hiddenRollouts, 0)
    XCTAssertEqual(
      ProblemText.rollout(web, language: "de"), "Rollout von web hängt: neue Pods werden nicht bereit (1 von 3)")
    // Nach dem Wechsel auf Grün ist der Rollout fertig.
    DemoDriver(model: model).step()
    XCTAssertTrue(model.summary(of: try id(model, "Staging"), now: Date()).stuckRollouts.isEmpty)
  }

  /// Säubern und Gruppieren laufen einmal je Puls, nicht bei jedem Zeichnen
  /// (das Detail zeichnet jede Sekunde neu).
  func testViewDataIsDerivedOncePerPulse() throws {
    let model = DemoScenario.makeModel()
    let staging = try id(model, "Staging")
    let now = Date()
    let first = try XCTUnwrap(model.summary(of: staging, now: now).details)
    XCTAssertTrue(model.summary(of: staging, now: now.addingTimeInterval(1)).details === first)
    // Derselbe Puls mit neuer Empfangszeit und ein neuer Zustand eines anderen Clusters: nichts neu.
    guard case .live(let pulse, _) = model.state(of: staging) else { return XCTFail("Staging nicht live") }
    model.setState(.live(pulse, receivedAt: now.addingTimeInterval(2)), for: staging)
    model.setState(.noConnection, for: try id(model, "docker-lab"))
    XCTAssertTrue(model.summary(of: staging, now: now.addingTimeInterval(2)).details === first)
    XCTAssertNil(model.summary(of: try id(model, "docker-lab"), now: now).details)
    // Ein anderer Puls: einmal neu aufbereitet, mit dessen Daten.
    var changed = pulse
    changed.stuckPods = []
    changed.podsStuck = 0
    model.setState(.live(changed, receivedAt: now.addingTimeInterval(3)), for: staging)
    let second = try XCTUnwrap(model.summary(of: staging, now: now.addingTimeInterval(3)).details)
    XCTAssertFalse(second === first)
    XCTAssertEqual(second.podsStuck, 0)
    XCTAssertTrue(model.summary(of: staging, now: now.addingTimeInterval(4)).details === second)
  }

  /// Jeder Cluster zeigt in jedem Zustand des Drehbuchs seine Auslastung: der
  /// Cluster ist die Summe seiner Nodes.
  func testEveryDemoPulseCarriesResourcesThatAddUp() throws {
    let now = Date()
    let pulses: [(String, Kubepulse_V1_Pulse)] = [
      ("Produktion rot", DemoScenario.productionRed(now: now)), ("Produktion grün", DemoScenario.productionGreen()),
      ("Staging gelb", DemoScenario.stagingYellow(now: now)), ("Staging grün", DemoScenario.stagingGreen()),
      ("docker-lab", DemoScenario.labGreen()),
    ]
    for (name, pulse) in pulses {
      let s = ClusterSummary(state: .live(pulse, receivedAt: now), now: now)
      let total = try XCTUnwrap(s.resources, name)
      let nodes = s.nodeResources.map(\.resources)
      XCTAssertEqual(nodes.count, Int(pulse.nodesTotal), name)
      XCTAssertNil(s.nodesListedNote(language: "de"), name)
      XCTAssertEqual(total.cpuCapacityMilli, nodes.map(\.cpuCapacityMilli).reduce(0, +), name)
      XCTAssertEqual(total.cpuRequestedMilli, nodes.map(\.cpuRequestedMilli).reduce(0, +), name)
      XCTAssertEqual(total.memoryCapacityBytes, nodes.map(\.memoryCapacityBytes).reduce(0, +), name)
      XCTAssertEqual(total.memoryRequestedBytes, nodes.map(\.memoryRequestedBytes).reduce(0, +), name)
      XCTAssertEqual(total.pods, nodes.map(\.pods).reduce(0, +), name)
      XCTAssertEqual(total.podsCapacity, nodes.map(\.podsCapacity).reduce(0, +), name)
      XCTAssertEqual(total.pods, Int(pulse.podsRunning), name)
      // Verbrauch nur von den Nodes, die ihn melden (wie der Agent); ohne einen einzigen keiner.
      let cpuUsed = nodes.compactMap(\.cpuUsedMilli), memoryUsed = nodes.compactMap(\.memoryUsedBytes)
      XCTAssertEqual(total.cpuUsedMilli, cpuUsed.isEmpty ? nil : cpuUsed.reduce(0, +), name)
      XCTAssertEqual(total.memoryUsedBytes, memoryUsed.isEmpty ? nil : memoryUsed.reduce(0, +), name)
      // Erfundene Zahlen bleiben glaubwürdig: nichts über 100 %.
      for r in nodes + [total] {
        for share in [r.cpuShare, r.memoryShare, r.podShare] {
          XCTAssertLessThanOrEqual(try XCTUnwrap(share.percent, name), 100, name)
        }
        XCTAssertLessThanOrEqual(try XCTUnwrap(r.cpuShare.requestedPercent, name), 100, name)
        XCTAssertLessThanOrEqual(try XCTUnwrap(r.memoryShare.requestedPercent, name), 100, name)
      }
    }
  }

  /// Staging mit Messwerten, der Node mit dem Hinweis beim Speicher über 90 %;
  /// docker-lab ohne Messwerte (nur Reservierungen).
  func testStagingShowsUsageAndTheLabOnlyRequests() throws {
    let model = DemoScenario.makeModel()
    let staging = model.summary(of: try id(model, "Staging"), now: Date())
    let total = try XCTUnwrap(staging.resources)
    XCTAssertTrue(total.cpuShare.measured)
    XCTAssertTrue(total.memoryShare.measured)
    XCTAssertEqual(ResourceText.cpuGauge(total, language: "de").kind, "genutzt")
    let noticed = try XCTUnwrap(staging.nodeNotices.first?.name)
    let node = try XCTUnwrap(staging.nodeResources.first { $0.name == noticed })
    XCTAssertEqual(node.name, "worker-2")
    XCTAssertGreaterThan(try XCTUnwrap(node.resources.memoryShare.percent), 90)
    XCTAssertEqual(node.resources.memoryShare.light, .red)
    // Die Auslastung ändert die Ampel nie.
    XCTAssertEqual(staging.light, .yellow)

    let lab = model.summary(of: try id(model, "docker-lab"), now: Date())
    let labTotal = try XCTUnwrap(lab.resources)
    XCTAssertFalse(labTotal.cpuShare.measured)
    XCTAssertEqual(ResourceText.cpuGauge(labTotal, language: "de").kind, "reserviert")
    XCTAssertEqual(ResourceText.memoryGauge(labTotal, language: "de").note, "keine Messwerte")
    XCTAssertTrue(lab.nodeResources.allSatisfy { !$0.resources.memoryShare.measured })
    XCTAssertEqual(lab.light, .green)
  }

  /// Der Verlauf beim Start und der Eintrag, den das Drehbuch für „Staging gelb“ schreibt, nennen dieselben Gründe.
  func testStagingYellowHistoryMatchesTheScript() async throws {
    let model = DemoScenario.makeModel()
    await model.flushEventLog()
    let staging = try id(model, "Staging")
    let initial = try XCTUnwrap(model.events.first { $0.clusterID == staging && $0.to == .yellow })
    XCTAssertTrue(initial.reasons.contains { EventLog.stuckParts($0) != nil }, "\(initial.reasons)")
    let driver = DemoDriver(model: model)
    // Bis einschließlich „Staging gelb“ (fünfter Schritt).
    for _ in 0..<5 {
      driver.step()
      await model.flushEventLog()
    }
    let logged = try XCTUnwrap(model.events.first { $0.clusterID == staging && $0.to == .yellow && $0.id != initial.id })
    XCTAssertEqual(logged.reasons, initial.reasons)
  }

  // MARK: Treiber

  private func lights(_ model: AppModel, now: Date = Date()) -> [String: Light] {
    Dictionary(uniqueKeysWithValues: model.clusters.map { ($0.config.name, model.summary(of: $0.id, now: now).light) })
  }

  private func id(_ model: AppModel, _ name: String) throws -> UUID {
    try XCTUnwrap(model.clusters.first { $0.config.name == name }?.id)
  }

  func testStepChangesOneClusterAndLogsOnce() async throws {
    let model = DemoScenario.makeModel()
    await model.flushEventLog()
    let before = model.events.count
    let start = lights(model)
    let driver = DemoDriver(model: model)

    driver.step()
    await model.flushEventLog()

    var expected = start
    expected["Staging"] = .green
    XCTAssertEqual(lights(model), expected)
    XCTAssertEqual(model.events.count, before + 1)
    let newest = try XCTUnwrap(model.events.first)
    XCTAssertEqual(newest.kind, .colorChange)
    XCTAssertEqual(newest.clusterID, try id(model, "Staging"))
    XCTAssertEqual(newest.from, .yellow)
    XCTAssertEqual(newest.to, .green)
  }

  func testScriptCyclesBackToStart() async {
    let model = DemoScenario.makeModel()
    let start = lights(model)
    let driver = DemoDriver(model: model)
    var seen: [[String: Light]] = []
    for _ in 0..<6 {
      driver.step()
      seen.append(lights(model))
    }
    await model.flushEventLog()
    XCTAssertEqual(lights(model), start)
    // Unterwegs war jeder Cluster einmal anders (das Drehbuch bewegt alle drei).
    for name in [DemoScenario.productionName, "Staging", "docker-lab"] {
      XCTAssertTrue(seen.contains { $0[name] != start[name] }, name)
    }
  }

  func testDriverKeepsDataFresh() {
    let clock = Clock(Date())
    let model = DemoScenario.makeModel(now: clock.now)
    let driver = DemoDriver(model: model, now: { clock.now })
    clock.advance(600)

    driver.refreshTimestamps()

    for c in model.clusters.prefix(3) {
      guard case .live(_, let at) = model.state(of: c.id) else { return XCTFail("\(c.config.name) nicht live") }
      XCTAssertEqual(at, clock.now, c.config.name)
    }
  }

  func testStopHaltsDriver() async throws {
    let model = DemoScenario.makeModel()
    let driver = DemoDriver(model: model)
    driver.start(stepEvery: .milliseconds(20), freshEvery: .milliseconds(20))
    XCTAssertTrue(driver.isRunning)
    driver.stop()
    await model.flushEventLog()
    let start = lights(model)
    let events = model.events

    try await Task.sleep(for: .milliseconds(100))
    await model.flushEventLog()

    XCTAssertFalse(driver.isRunning)
    XCTAssertEqual(lights(model), start)
    XCTAssertEqual(model.events, events)
  }

  // MARK: Sitzung (echtes Modell + Demo)

  private struct Real {
    let model: AppModel
    let store: MemoryClusterStore
    let secrets: MemorySecrets
    let events: MemoryEventLogStore
    let defaults: UserDefaults
    let suite: String
  }

  /// Echtes Modell mit Attrappen wie in `AppModelTests` (ein Cluster gespeichert).
  private func makeReal(
    now: @escaping @Sendable () -> Date = { Date() }, owner: any OwnerAuthenticator = AlwaysOwner()
  ) -> Real {
    let store = MemoryClusterStore([DemoScenario.records(now: Date())[2]])
    let secrets = MemorySecrets()
    let events = MemoryEventLogStore()
    let suite = "DemoTests-\(UUID().uuidString)"
    let defaults = UserDefaults(suiteName: suite)!
    let model = AppModel(environment: AppEnvironment(
      clusterStore: store, secrets: secrets, keys: MemoryKeys(), login: FakeLogin(),
      enroller: { _ in FailingEnroller() }, pulseSource: nil,
      oidcClient: { issuer, clientID in OIDCClient(issuer: issuer, clientID: clientID, session: StubIdP.session) },
      ownerAuth: owner, defaults: defaults, now: now, wipeSecrets: {},
      eventLog: EventLog(store: events), eventSource: nil))
    return Real(model: model, store: store, secrets: secrets, events: events, defaults: defaults, suite: suite)
  }

  /// Sitzung, die sich jeden erzeugten Treiber merkt.
  private func makeSession(_ real: AppModel) -> (AppSession, () -> [DemoDriver]) {
    var drivers: [DemoDriver] = []
    let session = AppSession(real: real) {
      let model = DemoScenario.makeModel()
      let driver = DemoDriver(model: model)
      drivers.append(driver)
      return (model, driver)
    }
    return (session, { drivers })
  }

  func testStartDemoDoesNotTouchRealModel() async {
    let real = makeReal()
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    await real.model.flushEventLog()
    let clusters = real.model.clusters.map(\.id)
    let saves = real.store.saves, eventSaves = real.events.saves
    let defaults = real.defaults.dictionaryRepresentation().count
    let standard = Set(UserDefaults.standard.dictionaryRepresentation().keys)
    let (session, drivers) = makeSession(real.model)

    session.startDemo()
    XCTAssertTrue(session.isDemo)
    drivers().first?.step()
    await session.demo?.flushEventLog()
    session.endDemo()
    await real.model.flushEventLog()

    XCTAssertEqual(real.model.clusters.map(\.id), clusters)
    XCTAssertEqual(real.store.saved.map(\.id), clusters)
    XCTAssertEqual(real.store.saves, saves)
    XCTAssertEqual(real.events.saves, eventSaves)
    XCTAssertTrue(real.model.events.isEmpty)
    let secrets = await real.secrets.items
    XCTAssertTrue(secrets.isEmpty)
    XCTAssertEqual(real.defaults.dictionaryRepresentation().count, defaults)
    XCTAssertEqual(Set(UserDefaults.standard.dictionaryRepresentation().keys), standard)
  }

  func testEndDemoStopsDriver() {
    let real = makeReal()
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    let (session, drivers) = makeSession(real.model)
    session.startDemo()
    XCTAssertEqual(drivers().map(\.isRunning), [true])

    session.endDemo()

    XCTAssertNil(session.demo)
    XCTAssertFalse(session.isDemo)
    XCTAssertEqual(drivers().map(\.isRunning), [false])
  }

  func testRestartDemoStartsFresh() async throws {
    let real = makeReal()
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    let (session, drivers) = makeSession(real.model)
    session.startDemo()
    let first = try XCTUnwrap(session.demo)
    let start = lights(first)
    drivers()[0].step()
    XCTAssertNotEqual(lights(first), start)
    session.endDemo()

    session.startDemo()

    let second = try XCTUnwrap(session.demo)
    XCTAssertFalse(second === first)
    XCTAssertEqual(lights(second), start)
    XCTAssertEqual(drivers().map(\.isRunning), [false, true])
    // Zweiter Start ohne Beenden: kein zweiter Takt, keine neue Demo.
    session.startDemo()
    XCTAssertTrue(session.demo === second)
    XCTAssertEqual(drivers().filter(\.isRunning).count, 1)
  }

  func testAddOwnClusterLeavesDemo() {
    let real = makeReal()
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    let (session, drivers) = makeSession(real.model)
    session.startDemo()

    session.endDemoAndAddCluster()

    XCTAssertNil(session.demo)
    XCTAssertTrue(session.openAddRequested)
    XCTAssertEqual(drivers().map(\.isRunning), [false])
  }

  func testSetupLinkEndsDemo() throws {
    let real = makeReal()
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    let (session, drivers) = makeSession(real.model)
    session.startDemo()

    session.handle(url: URL(string: setupLink(
      name: "Produktion", issuer: "https://login.example.org/realms/a", ca: try serverCADER()))!)

    XCTAssertNil(session.demo)
    XCTAssertEqual(drivers().map(\.isRunning), [false])
    XCTAssertEqual(real.model.pendingAdd?.config.name, "Produktion")
  }

  func testRealModelLocksAfterLongBackgroundDuringDemo() async {
    let clock = Clock(Date())
    let real = makeReal(now: { clock.now }, owner: CountingOwner())
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    let (session, _) = makeSession(real.model)
    // Sperre an, aber gerade entsperrt (Ausschalten entsperrt, Einschalten sperrt nicht).
    real.model.lockEnabled = false
    real.model.lockEnabled = true
    session.sceneBecameActive()
    XCTAssertFalse(real.model.isLocked)
    session.startDemo()

    // In der Demo länger als die Karenzzeit im Hintergrund, dann zurück und beenden.
    session.sceneEnteredBackground()
    clock.advance(AppModel.lockGracePeriod + 1)
    session.sceneBecameActive()
    XCTAssertFalse(real.model.isLocked, "die Demo selbst sperrt nicht")
    session.endDemo()
    session.sceneBecameActive()  // neue Wurzelansicht meldet die aktive Szene

    XCTAssertTrue(real.model.isLocked)
  }

  func testLongBackgroundIsNotHiddenByShortOneDuringDemo() {
    let clock = Clock(Date())
    let real = makeReal(now: { clock.now }, owner: CountingOwner())
    defer { real.defaults.removePersistentDomain(forName: real.suite) }
    let (session, _) = makeSession(real.model)
    real.model.lockEnabled = false
    real.model.lockEnabled = true
    session.sceneBecameActive()
    session.startDemo()

    // Lange im Hintergrund, zurück in die Demo, dann nur kurz weg, zurück, Beenden.
    session.sceneEnteredBackground()
    clock.advance(AppModel.lockGracePeriod * 2)
    session.sceneBecameActive()
    session.sceneEnteredBackground()
    clock.advance(30)
    session.sceneBecameActive()
    session.endDemo()
    session.sceneBecameActive()

    XCTAssertTrue(real.model.isLocked)
  }

  func testEveryScriptStepLogsExactlyOneEntry() async throws {
    let model = DemoScenario.makeModel()
    await model.flushEventLog()
    let driver = DemoDriver(model: model)
    let prod = try id(model, DemoScenario.productionName), staging = try id(model, "Staging"), lab = try id(model, "docker-lab")
    // Erwarteter neuester Eintrag je Schritt (Cluster, Art, Farben).
    let script: [(UUID, LogEntry.Kind, Light?, Light?)] = [
      (staging, .colorChange, .yellow, .green),
      (prod, .colorChange, .red, .green),
      (lab, .connectionLost, nil, nil),
      (lab, .connectionRestored, nil, nil),
      (staging, .colorChange, .green, .yellow),
      (prod, .colorChange, .green, .red),
    ]
    for (n, expected) in script.enumerated() {
      let before = model.events.count
      driver.step()
      await model.flushEventLog()
      XCTAssertEqual(model.events.count, before + 1, "Schritt \(n + 1)")
      let newest = try XCTUnwrap(model.events.first)
      XCTAssertEqual(newest.clusterID, expected.0, "Schritt \(n + 1)")
      XCTAssertEqual(newest.kind, expected.1, "Schritt \(n + 1)")
      XCTAssertEqual(newest.from, expected.2, "Schritt \(n + 1)")
      XCTAssertEqual(newest.to, expected.3, "Schritt \(n + 1)")
    }
  }
}
