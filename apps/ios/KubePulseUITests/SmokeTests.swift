import XCTest

/// UI-Rundgang (Rauchprobe): öffnet die wichtigsten Bildschirme mit den Demo-Daten (`-KPDemo mixed`, nur Debug)
/// und prüft, dass sie aufgehen und bedienbar sind. Kein Netz, keine Keychain, keine Zeit-Texte.
/// The same flows as `DemoFlowTest` on Android; the list is `testdata/uiflows/flows.txt`.
@MainActor
final class SmokeTests: XCTestCase {
  override func setUp() async throws {
    continueAfterFailure = false
    XCUIDevice.shared.orientation = .portrait
  }

  // Not with `defer` in the test: a failed assertion may skip it, and the next tests would start in landscape.
  override func tearDown() async throws {
    XCUIDevice.shared.orientation = .portrait
  }

  /// Startet die App mit den Demo-Daten, fest auf Deutsch. `-KPDemoPush` zeigt bei Produktion den Abschnitt
  /// Benachrichtigungen (Push-Zustand ohne Relay).
  func launchDemo(_ scenario: String = "mixed", language: String = "de", extra: [String] = []) -> XCUIApplication {
    let app = XCUIApplication()
    app.launchArguments = ["-KPDemo", scenario, "-KPDemoPush", "-AppleLanguages", "(\(language))",
      "-AppleLocale", language == "de" ? "de_DE" : "en_US"] + extra
    app.launch()
    return app
  }

  /// Wartet, bis das Element da und antippbar ist (Übergänge fertig), und tippt es an. Ein Tipp mitten in
  /// einer Navigations-Animation ginge sonst ins Leere, und der Rundgang würde wackeln.
  func tap(_ element: XCUIElement, _ what: String, file: StaticString = #filePath, line: UInt = #line) {
    let ready = expectation(for: NSPredicate(format: "exists == true AND hittable == true"), evaluatedWith: element)
    XCTAssertEqual(XCTWaiter().wait(for: [ready], timeout: 10), .completed, "\(what) antippbar", file: file, line: line)
    element.tap()
  }

  /// Eine Ebene zurück. Normal über den Zurück-Knopf; beim zugeklappten iPhone Duo liegt er in der Systemleiste
  /// neben der App und gilt für XCUITest nicht als antippbar – dann wie von Hand vom linken Rand wischen.
  func goBack(_ app: XCUIApplication) {
    // Auf dem Duo gehört der Knopf nicht zur App (XCUITest sieht ihn gar nicht), daher nur kurz warten.
    let button = app.navigationBars.buttons.firstMatch
    let ready = expectation(for: NSPredicate(format: "exists == true AND hittable == true"), evaluatedWith: button)
    if XCTWaiter().wait(for: [ready], timeout: 5) == .completed {
      button.tap()
    } else {
      let edge = app.coordinate(withNormalizedOffset: CGVector(dx: 0.01, dy: 0.5))
      edge.press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: 0.5)))
    }
  }

  /// Schließt das Einstellungs-Blatt. Normal über „Fertig“; beim zugeklappten iPhone Duo liegen die Knöpfe der
  /// Leiste neben der App – dann das Blatt wie von Hand nach unten ziehen.
  func closeSettings(_ app: XCUIApplication) {
    let done = app.buttons["kp.settings.done"]
    let ready = expectation(for: NSPredicate(format: "exists == true AND hittable == true"), evaluatedWith: done)
    if XCTWaiter().wait(for: [ready], timeout: 5) == .completed {
      done.tap()
    } else {
      let top = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.12))
      top.press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.98)))
    }
  }

  /// Öffnet über das Zahnrad die App-Einstellungen und darin die Cluster-Einstellungen von [name].
  func openClusterSettings(_ app: XCUIApplication, _ name: String, file: StaticString = #filePath, line: UInt = #line) {
    tap(app.buttons["kp.overview.settings"], "Knopf Einstellungen", file: file, line: line)
    let row = app.buttons.matching(NSPredicate(format: "identifier == %@ AND label BEGINSWITH %@", "kp.settings.cluster", name)).firstMatch
    tap(row, "Einstellungen zeigen \(name)", file: file, line: line)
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
    tap(app.staticTexts["Produktion"].firstMatch, "Produktion in der Übersicht")
    XCTAssertTrue(app.staticTexts["worker-4"].firstMatch.waitForExistence(timeout: 10), "Detail zeigt den Node worker-4")
    goBack(app)

    // Verlauf: mindestens ein Eintrag.
    tap(app.buttons["kp.overview.history"], "Knopf Verlauf")
    XCTAssertTrue(app.descendants(matching: .any)["kp.event.row"].firstMatch.waitForExistence(timeout: 10), "Verlauf zeigt Einträge")
    goBack(app)

    // App-Einstellungen mit der Zeile Produktion, dann die Cluster-Einstellungen.
    openClusterSettings(app, "Produktion")
    // „Schlafzeiten“ fehlt bewusst: Der Abschnitt erscheint nur bei einer echten Anmeldung beim Relay
    // (`sleepAvailable` → `relayActive`), die die Demo nicht nachbildet.
    for header in ["Nodes", "Benachrichtigungen"] {
      XCTAssertTrue(app.staticTexts[header].firstMatch.waitForExistence(timeout: 10), "Cluster-Einstellungen zeigen \(header)")
    }
  }

  /// Stift beim Namen: umbenennen, Name in den Einstellungen und in der Übersicht, dann Originalnamen zurück.
  func testRenameAndRestoreOriginalName() {
    let app = launchDemo()
    openClusterSettings(app, "Produktion")

    // Die ganze Zeile ist antippbar: XCUITest tippt in ihre Mitte, dort steht weder Text noch Stift.
    tap(app.buttons["kp.cluster.name"], "Namenszeile mit Stift")
    let field = app.textFields["kp.rename.field"]
    XCTAssertTrue(field.waitForExistence(timeout: 10), "Feld im Umbenennen-Blatt")
    // Feld zuverlässig leeren, ohne Bearbeiten-Menü: so oft löschen, wie der Text lang ist.
    field.tap()
    let current = field.value as? String ?? ""
    field.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: current.count))
    let left = field.value as? String ?? ""
    XCTAssertTrue(left.isEmpty || left == field.placeholderValue, "Feld ist leer (oder zeigt nur den Platzhalter): \(left)")
    field.typeText("Live")
    tap(app.buttons["kp.rename.save"], "Sichern")

    XCTAssertTrue(app.buttons.matching(NSPredicate(format: "identifier == %@ AND label CONTAINS %@", "kp.cluster.name", "Live")).firstMatch
      .waitForExistence(timeout: 10), "Namenszeile zeigt Live")
    let restore = app.buttons["kp.cluster.restoreName"]
    XCTAssertTrue(restore.waitForExistence(timeout: 10), "Originalnamen wiederherstellen")

    // Übersicht zeigt den neuen Namen.
    goBack(app)
    closeSettings(app)
    XCTAssertTrue(app.staticTexts["Live"].firstMatch.waitForExistence(timeout: 10), "Übersicht zeigt Live")
    XCTAssertFalse(app.staticTexts["Produktion"].exists, "Übersicht zeigt nicht mehr Produktion")

    // Zurück zum Originalnamen.
    openClusterSettings(app, "Live")
    XCTAssertTrue(restore.waitForExistence(timeout: 10), "Originalnamen wiederherstellen")
    tap(restore, "Originalnamen wiederherstellen")
    XCTAssertTrue(app.buttons.matching(NSPredicate(format: "identifier == %@ AND label CONTAINS %@", "kp.cluster.name", "Produktion")).firstMatch
      .waitForExistence(timeout: 10), "Namenszeile zeigt wieder Produktion")
    XCTAssertFalse(restore.exists, "Wiederherstellen verschwindet")
  }

  func testRotationKeepsThePage() {
    let app = launchDemo()
    openProduction(app)
    for landscape in [true, false] {
      XCUIDevice.shared.orientation = landscape ? .landscapeLeft : .portrait
      let turned = expectation(for: NSPredicate { _, _ in
        let frame = app.windows.firstMatch.frame
        return (frame.width > frame.height) == landscape
      }, evaluatedWith: nil)
      XCTAssertEqual(XCTWaiter().wait(for: [turned], timeout: 10), .completed, "screen turned, landscape \(landscape)")
      assertProductionIsOpen(app)
    }
  }

  /// The demo as users start it, from the start page without clusters.
  func testEndingTheDemoOnAClusterPageShowsTheStart() {
    let app = launchDemo("empty")
    let start = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Demo ansehen")).firstMatch
    tap(start, "Demo ansehen")
    openProduction(app)
    tap(app.buttons["Beenden"], "Beenden")
    XCTAssertTrue(start.waitForExistence(timeout: 10), "start page is back")
    XCTAssertFalse(app.staticTexts["worker-4"].exists, "cluster page is closed")
  }

  /// With large text the title of worker-7 needs two lines: its row must be taller than one with a short title.
  func testLongHistoryTitlesWrap() {
    let app = launchDemo(extra: ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryXXXL"])
    openProduction(app)
    let all = app.buttons["Alle anzeigen"]
    scroll(app, to: all)
    tap(all, "Alle anzeigen")
    let long = rowHeight(app, "Autoscaler")
    let short = rowHeight(app, "Gerät registriert")
    XCTAssertGreaterThan(long, short * 1.2, "long title wraps")
  }

  func testTextsFollowTheLanguage() {
    for (language, texts) in [("de", ["Produktion", "Verlauf"]), ("en", ["Production", "History"])] {
      let app = launchDemo(language: language)
      for text in texts {
        XCTAssertTrue(app.descendants(matching: .any).matching(NSPredicate(format: "label BEGINSWITH %@", text)).firstMatch
          .waitForExistence(timeout: 10), "\(language): \(text)")
      }
      app.terminate()
    }
  }

  private func openProduction(_ app: XCUIApplication) {
    tap(app.staticTexts["Produktion"].firstMatch, "Produktion in der Übersicht")
    assertProductionIsOpen(app)
  }

  /// Cluster page of Produktion: lists the not ready node, and the overview with its settings button is gone.
  private func assertProductionIsOpen(_ app: XCUIApplication, file: StaticString = #filePath, line: UInt = #line) {
    XCTAssertTrue(app.staticTexts["worker-4"].firstMatch.waitForExistence(timeout: 10), "Detail zeigt worker-4", file: file, line: line)
    let behind = expectation(for: NSPredicate(format: "hittable == false"), evaluatedWith: app.buttons["kp.overview.settings"])
    XCTAssertEqual(XCTWaiter().wait(for: [behind], timeout: 10), .completed, "Übersicht ist nicht vorne", file: file, line: line)
  }

  /// Swipes up until the element can be tapped (lists create their rows late).
  private func scroll(_ app: XCUIApplication, to element: XCUIElement) {
    for _ in 0..<15 where !(element.exists && element.isHittable) { app.swipeUp() }
  }

  private func rowHeight(_ app: XCUIApplication, _ title: String, file: StaticString = #filePath, line: UInt = #line) -> CGFloat {
    let row = app.descendants(matching: .any)
      .matching(NSPredicate(format: "identifier == %@ AND label CONTAINS %@", "kp.event.row", title)).firstMatch
    scroll(app, to: row)
    XCTAssertTrue(row.exists, "Zeile \(title)", file: file, line: line)
    return row.frame.height
  }
}
