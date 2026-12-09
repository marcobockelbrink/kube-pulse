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
}
