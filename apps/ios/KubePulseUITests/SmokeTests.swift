import XCTest

/// UI-Rundgang (Rauchprobe): öffnet die wichtigsten Bildschirme mit den Demo-Daten (`-KPDemo mixed`, nur Debug)
/// und prüft, dass sie aufgehen und bedienbar sind. Kein Netz, keine Keychain, keine Zeit-Texte.
final class SmokeTests: XCTestCase {
  override func setUp() {
    continueAfterFailure = false
  }

  /// Startet die App mit den Demo-Daten, fest auf Deutsch. `-KPDemoPush` zeigt bei Produktion die Abschnitte
  /// Benachrichtigungen und Schlafzeiten (Push-Zustand ohne Relay).
  func launchDemo() -> XCUIApplication {
    let app = XCUIApplication()
    app.launchArguments = ["-KPDemo", "mixed", "-KPDemoPush", "-AppleLanguages", "(de)", "-AppleLocale", "de_DE"]
    app.launch()
    return app
  }

  func testOverviewShowsDemoClusters() {
    let app = launchDemo()
    for name in ["Produktion", "Staging", "docker-lab"] {
      XCTAssertTrue(app.staticTexts[name].waitForExistence(timeout: 10), "Übersicht zeigt \(name)")
    }
  }

  /// Übersicht → Detail → Verlauf → App-Einstellungen → Cluster-Einstellungen.
  func testTourThroughScreens() {
    let app = launchDemo()
    // Detail: Produktion ist rot, weil worker-4 nicht bereit ist.
    app.staticTexts["Produktion"].firstMatch.tap()
    XCTAssertTrue(app.staticTexts["worker-4"].firstMatch.waitForExistence(timeout: 10), "Detail zeigt den Node worker-4")
    app.navigationBars.buttons.firstMatch.tap()

    // Verlauf: mindestens ein Eintrag.
    let history = app.buttons["kp.overview.history"]
    XCTAssertTrue(history.waitForExistence(timeout: 10), "Knopf Verlauf")
    history.tap()
    XCTAssertTrue(app.descendants(matching: .any)["kp.event.row"].firstMatch.waitForExistence(timeout: 10), "Verlauf zeigt Einträge")
    app.navigationBars.buttons.firstMatch.tap()

    // App-Einstellungen mit der Zeile Produktion, dann die Cluster-Einstellungen.
    let settings = app.buttons["kp.overview.settings"]
    XCTAssertTrue(settings.waitForExistence(timeout: 10), "Knopf Einstellungen")
    settings.tap()
    let row = app.buttons.matching(NSPredicate(format: "identifier == %@ AND label BEGINSWITH %@", "kp.settings.cluster", "Produktion")).firstMatch
    XCTAssertTrue(row.waitForExistence(timeout: 10), "Einstellungen zeigen Produktion")
    row.tap()
    // „Schlafzeiten“ fehlt bewusst: Der Abschnitt erscheint nur bei einer echten Anmeldung beim Relay
    // (`sleepAvailable` → `relayActive`), die die Demo nicht nachbildet.
    for header in ["Nodes", "Benachrichtigungen"] {
      XCTAssertTrue(app.staticTexts[header].firstMatch.waitForExistence(timeout: 10), "Cluster-Einstellungen zeigen \(header)")
    }
  }
}

