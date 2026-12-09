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

  func testScenarioHasThreeLiveClusters() {
    let model = DemoScenario.makeModel()
    XCTAssertEqual(model.clusters.map(\.config.name), ["Produktion", "Staging", "docker-lab"])
    for c in model.clusters {
      guard case .live = model.state(of: c.id) else { return XCTFail("\(c.config.name) nicht live") }
    }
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
    for name in ["Produktion", "Staging", "docker-lab"] {
      XCTAssertTrue(seen.contains { $0[name] != start[name] }, name)
    }
  }

  func testDriverKeepsDataFresh() {
    let clock = Clock(Date())
    let model = DemoScenario.makeModel(now: clock.now)
    let driver = DemoDriver(model: model, now: { clock.now })
    clock.advance(600)

    driver.refreshTimestamps()

    for c in model.clusters {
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
    let prod = try id(model, "Produktion"), staging = try id(model, "Staging"), lab = try id(model, "docker-lab")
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
