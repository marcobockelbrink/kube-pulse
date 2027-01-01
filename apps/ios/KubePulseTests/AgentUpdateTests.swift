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
    // Patch-Release nur der Apps (z. B. 1.2.1) mit Agent 1.2.0: kein Hinweis.
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.2.0", app: "1.2.1"))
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

  // Ein unlesbarer Teil heißt „unbekannt“, nicht „ältere Version“.
  func testMalformedVersionPartsDoNotTrigger() {
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "v1.0.0", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.x.0", app: "1.1.0"))
  }

  func testSuffixesAreTolerated() {
    XCTAssertTrue(AgentUpdate.needsUpdate(agent: "1.0.0-dev", app: "1.1.0"))
    XCTAssertFalse(AgentUpdate.needsUpdate(agent: "1.1.0+build5", app: "1.1.0"))
  }

  // Link auf den Abschnitt „Agent aktualisieren“ der Homepage, je Sprache.
  func testUpdateLinkPointsToUpdateSectionInAppLanguage() {
    XCTAssertEqual(AgentUpdate.link(language: "de").absoluteString, "https://kube-pulse.app/de/#update")
    XCTAssertEqual(AgentUpdate.link(language: "de-DE").absoluteString, "https://kube-pulse.app/de/#update")
    XCTAssertEqual(AgentUpdate.link(language: "en").absoluteString, "https://kube-pulse.app/en/#update")
    XCTAssertEqual(AgentUpdate.link(language: "fr").absoluteString, "https://kube-pulse.app/en/#update")
  }

  // Die Demo zeigt nie „Agent aktualisieren“ (ihre Cluster haben einen alten Agenten).
  func testDemoNeverShowsUpdateHint() {
    XCTAssertFalse(AgentUpdate.showHint(agent: "0.4.0", app: "1.2", isDemo: true))
    XCTAssertTrue(AgentUpdate.showHint(agent: "0.4.0", app: "1.2", isDemo: false))
  }
}
