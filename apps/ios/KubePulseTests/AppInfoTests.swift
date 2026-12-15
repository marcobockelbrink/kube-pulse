import XCTest

@testable import KubePulse

// Verhalten: Links im Einstellungsblatt folgen der Sprache der App-Texte
// (Deutsch → deutsche Seiten, alles andere → englische), die Versionszeile hat ein
// festes Format, und eine fehlende Agent-Version heißt „unbekannt“.
final class AppInfoTests: XCTestCase {
  private let base = "https://kube-puls.bockelbrink.net"

  func testPrivacyLinkFollowsLanguage() {
    XCTAssertEqual(SiteLinks.privacy(language: "de").absoluteString, base + "/datenschutz/")
    XCTAssertEqual(SiteLinks.privacy(language: "en").absoluteString, base + "/en/privacy/")
    XCTAssertEqual(SiteLinks.privacy(language: "fr").absoluteString, base + "/en/privacy/")
  }

  func testImprintLinkFollowsLanguage() {
    XCTAssertEqual(SiteLinks.imprint(language: "de").absoluteString, base + "/impressum/")
    XCTAssertEqual(SiteLinks.imprint(language: "fr").absoluteString, base + "/en/imprint/")
  }

  func testVersionLine() {
    XCTAssertEqual(
      AppInfo.versionLine(info: ["CFBundleShortVersionString": "1.2", "CFBundleVersion": "7"]),
      "Kube Pulse 1.2 (Build 7)")
    XCTAssertEqual(AppInfo.versionLine(info: nil), "Kube Pulse ? (Build ?)")
  }

  func testAgentVersionFallsBackToUnknown() {
    XCTAssertEqual(AgentVersionText.display("0.3.0"), "0.3.0")
    XCTAssertEqual(AgentVersionText.display(""), String(localized: "cluster.agentVersionUnknown"))
    XCTAssertEqual(AgentVersionText.display(nil), String(localized: "cluster.agentVersionUnknown"))
    XCTAssertNotEqual(String(localized: "cluster.agentVersionUnknown"), "cluster.agentVersionUnknown",
                      "Text muss übersetzt sein")
  }
}
