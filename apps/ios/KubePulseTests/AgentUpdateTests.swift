import XCTest

@testable import KubePulse

// Idee 2: Update-Hinweis, wenn Haupt- und Nebennummer des Agenten kleiner sind
// als die der App. Patch-Nummer zählt nicht; leere/unlesbare Version → kein Hinweis.
final class AgentUpdateTests: XCTestCase {

  func testOlderMajorMinorTriggersUpdate() {
    XCTAssertTrue(AgentUpdate.needsUpdate(agent: "1.0.4", app: "1.1.0"))
    XCTAssertTrue(AgentUpdate.needsUpdate(agent: "0.8.0", app: "1.1.0"))
    XCTAssertTrue(AgentUpdate.needsUpdate(agent: "1.1.9", app: "1.2.0"))
  }

  func testPatchOnlyDoesNotTrigger() {
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.1.3", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.1.0", app: "1.1.0"))
  }

  func testNewerOrEqualAgentDoesNotTrigger() {
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.2.0", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "2.0.0", app: "1.1.0"))
  }

  func testEmptyOrUnreadableAgentVersionDoesNotTrigger() {
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: nil, app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "unbekannt", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.1", app: "1.1.0")) // ohne Patch: gleiche Haupt-/Nebennummer
  }

  func testSuffixesAreTolerated() {
    XCTAssertTrue(AgentUpdate.needsUpdate(agent: "1.0.0-dev", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.1.0+build5", app: "1.1.0"))
  }

  func testUpdateLinkPointsToHomepageUpdatePage() {
    XCTAssertEqual(AgentUpdate.link.absoluteString, "https://kube-pulse.app/update")
  }
}
