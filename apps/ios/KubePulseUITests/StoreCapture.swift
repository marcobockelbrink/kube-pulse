import XCTest

/// Drives the app for store material (`AppStore/preview/record.sh`, `AppStore/screenshots/capture.sh`), not a test:
/// skipped unless the script sets `KP_CAPTURE`. `KP_LANG` is `de` or `en`.
@MainActor
final class StoreCapture: XCTestCase {
  private let environment = ProcessInfo.processInfo.environment

  override func setUp() async throws {
    continueAfterFailure = false
  }

  /// Unfolds the iPhone Duo and turns it upright. It stays that way after the run, so
  /// `simctl` can take the pictures.
  func testUnfold() throws {
    try XCTSkipUnless(environment["KP_CAPTURE"] == "unfold", "only for capture.sh")
    try XCTUnwrap(XCUIDevice.shared.hinge, "device without a hinge").angle = Double.pi
    sleep(2)
    XCUIDevice.shared.orientation = .landscapeLeft  // upright when unfolded
    sleep(2)
  }

  /// The scenes of the preview video in one take. Each `mark` is a cut for `render.py`.
  func testPreviewTour() throws {
    try XCTSkipUnless(environment["KP_CAPTURE"] == "preview", "only for record.sh")
    let language = environment["KP_LANG"] ?? "en"
    let locale = ["-AppleLanguages", "(\(language))", "-AppleLocale", language == "de" ? "de_DE" : "en_US"]
    let app = XCUIApplication()
    app.launchEnvironment["TZ"] = Self.morningZone()
    // The driver keeps the data fresh; its first step would come after the take.
    app.launchArguments = ["-KPDemo", "mixed", "-KPDemoLive", "600"] + locale
    app.launch()
    let staging = app.staticTexts["Staging"].firstMatch
    XCTAssertTrue(staging.waitForExistence(timeout: 10), "overview")
    pause(2)

    mark("overview")
    pause(4)
    mark("rollout")
    staging.tap()
    pause(0.8)
    scroll(app, by: 0.40)
    pause(2.5)
    mark("pods")
    scroll(app, by: 0.32)
    pause(3)
    mark("scroll")
    // Down to the certificates: the exact offset depends on the texts.
    let certificate = app.staticTexts["10.0.0.10:6443"].firstMatch
    for _ in 0..<14 where !(certificate.exists && certificate.frame.maxY < app.frame.height * 0.6) {
      scroll(app, by: 0.45)
    }
    XCTAssertTrue(certificate.exists, "certificates")
    mark("certificates")
    pause(5)
    mark("back")
    app.navigationBars.buttons.firstMatch.tap()
    pause(1)
    mark("history")
    app.buttons["kp.overview.history"].tap()
    pause(1)
    scroll(app, by: 0.25)
    pause(3)
    app.terminate()

    app.launchArguments = ["-KPDemo", "mixed", "-KPDemoLive", "4"] + locale
    app.launch()
    XCTAssertTrue(staging.waitForExistence(timeout: 10), "overview")
    mark("green")
    pause(11)
    mark("end")
  }

  /// Time zone in which it is a little before the time in the status bar (9:41), so that no event lies after it.
  /// The newest one is about three minutes old.
  private static func morningZone() -> String {
    let minutes = Int(Date().timeIntervalSince1970 / 60)
    let target = minutes % 60 < 42 ? 9 : 8
    var ahead = target - minutes / 60 % 24
    if ahead < -11 { ahead += 24 }
    return ahead == 0 ? "Etc/GMT" : "Etc/GMT\(ahead > 0 ? "-" : "+")\(abs(ahead))"  // POSIX sign: east is negative
  }

  private func mark(_ name: String) {
    print(String(format: "KPMARK %@ %.3f", name, Date().timeIntervalSince1970))
  }

  private func pause(_ seconds: Double) {
    Thread.sleep(forTimeInterval: seconds)
  }

  /// Calm scrolling at a fixed speed, without a fling at the end.
  private func scroll(_ app: XCUIApplication, by share: Double) {
    let from = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.80))
    let to = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.80 - share))
    from.press(forDuration: 0.02, thenDragTo: to, withVelocity: 450, thenHoldForDuration: 0.1)
  }
}
