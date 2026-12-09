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
}
