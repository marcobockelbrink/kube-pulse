import XCTest

/// UI-Rundgang (Rauchprobe): öffnet die wichtigsten Bildschirme mit den Demo-Daten (`-KPDemo mixed`, nur Debug)
/// und prüft, dass sie aufgehen und bedienbar sind. Kein Netz, keine Keychain, keine Zeit-Texte.
final class SmokeTests: XCTestCase {
  override func setUp() {
    continueAfterFailure = false
  }

  /// Startet die App mit den Demo-Daten, fest auf Deutsch.
  func launchDemo() -> XCUIApplication {
    let app = XCUIApplication()
    app.launchArguments = ["-KPDemo", "mixed", "-AppleLanguages", "(de)", "-AppleLocale", "de_DE"]
    app.launch()
    return app
  }

  func testOverviewShowsDemoClusters() {
    let app = launchDemo()
    for name in ["Produktion", "Staging", "docker-lab"] {
      XCTAssertTrue(app.staticTexts[name].waitForExistence(timeout: 10), "Übersicht zeigt \(name)")
    }
  }
}
