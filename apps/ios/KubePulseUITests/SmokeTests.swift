import XCTest

/// UI-Rundgang (Rauchprobe): öffnet die wichtigsten Bildschirme mit den Demo-Daten (`-KPDemo mixed`, nur Debug)
/// und prüft, dass sie aufgehen und bedienbar sind. Kein Netz, keine Keychain, keine Zeit-Texte.
@MainActor
final class SmokeTests: XCTestCase {
  override func setUp() async throws {
    continueAfterFailure = false
  }

  /// Startet die App mit den Demo-Daten, fest auf Deutsch. `-KPDemoPush` zeigt bei Produktion den Abschnitt
  /// Benachrichtigungen (Push-Zustand ohne Relay).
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

  /// Stift beim Namen: umbenennen, Name in den Einstellungen und in der Übersicht, dann Originalnamen zurück.
  func testRenameAndRestoreOriginalName() {
    let app = launchDemo()
    let settings = app.buttons["kp.overview.settings"]
    XCTAssertTrue(settings.waitForExistence(timeout: 10), "Knopf Einstellungen")
    settings.tap()
    let row = app.buttons.matching(NSPredicate(format: "identifier == %@ AND label BEGINSWITH %@", "kp.settings.cluster", "Produktion")).firstMatch
    XCTAssertTrue(row.waitForExistence(timeout: 10), "Einstellungen zeigen Produktion")
    row.tap()

    // Auf Name und Stift rechts tippen: Die Zeile reagiert nur dort, nicht in ihrer leeren Mitte.
    let nameRow = app.buttons["kp.cluster.name"]
    let ready = expectation(for: NSPredicate(format: "hittable == true"), evaluatedWith: nameRow)
    XCTAssertEqual(XCTWaiter().wait(for: [ready], timeout: 10), .completed, "Namenszeile mit Stift antippbar")
    nameRow.coordinate(withNormalizedOffset: CGVector(dx: 0.92, dy: 0.5)).tap()
    let field = app.textFields["kp.rename.field"]
    XCTAssertTrue(field.waitForExistence(timeout: 10), "Feld im Umbenennen-Blatt")
    field.tap()
    field.press(forDuration: 1.0)
    if app.menuItems["Alles auswählen"].waitForExistence(timeout: 2) { app.menuItems["Alles auswählen"].tap() }
    field.typeText(XCUIKeyboardKey.delete.rawValue)
    field.typeText("Live")
    app.buttons["kp.rename.save"].tap()

    XCTAssertTrue(app.buttons.matching(NSPredicate(format: "identifier == %@ AND label CONTAINS %@", "kp.cluster.name", "Live")).firstMatch
      .waitForExistence(timeout: 10), "Namenszeile zeigt Live")
    let restore = app.buttons["kp.cluster.restoreName"]
    XCTAssertTrue(restore.waitForExistence(timeout: 10), "Originalnamen wiederherstellen")

    // Übersicht zeigt den neuen Namen.
    app.navigationBars.buttons.firstMatch.tap()
    app.buttons["kp.settings.done"].tap()
    XCTAssertTrue(app.staticTexts["Live"].firstMatch.waitForExistence(timeout: 10), "Übersicht zeigt Live")
    XCTAssertFalse(app.staticTexts["Produktion"].exists, "Übersicht zeigt nicht mehr Produktion")

    // Zurück zum Originalnamen.
    settings.tap()
    let renamed = app.buttons.matching(NSPredicate(format: "identifier == %@ AND label BEGINSWITH %@", "kp.settings.cluster", "Live")).firstMatch
    XCTAssertTrue(renamed.waitForExistence(timeout: 10), "Einstellungen zeigen Live")
    renamed.tap()
    XCTAssertTrue(restore.waitForExistence(timeout: 10), "Originalnamen wiederherstellen")
    restore.tap()
    XCTAssertTrue(app.buttons.matching(NSPredicate(format: "identifier == %@ AND label CONTAINS %@", "kp.cluster.name", "Produktion")).firstMatch
      .waitForExistence(timeout: 10), "Namenszeile zeigt wieder Produktion")
    XCTAssertFalse(restore.exists, "Wiederherstellen verschwindet")
  }
}

