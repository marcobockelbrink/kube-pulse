import XCTest

/// iPhone Duo: folding and unfolding keeps the place in the app.
/// Skipped on devices without a hinge (so also in the normal UI tour); run it with
/// `make -C apps/ios ui-test-duo`.
@MainActor
final class FoldTests: XCTestCase {
  private static let closed = 0.0
  private static let half = Double.pi / 2
  private static let open = Double.pi

  override func setUp() async throws {
    continueAfterFailure = false
  }

  private func hinge() throws -> XCUIHinge {
    guard let hinge = XCUIDevice.shared.hinge else { throw XCTSkip("device without a hinge") }
    return hinge
  }

  private func launch(_ arguments: String...) -> XCUIApplication {
    let app = XCUIApplication()
    app.launchArguments = arguments + ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
    app.launch()
    return app
  }

  func testPlaceSurvivesFolding() throws {
    let hinge = try hinge()
    defer { hinge.angle = Self.closed }
    XCUIDevice.shared.orientation = .portrait
    hinge.angle = Self.closed
    let app = launch("-KPDemo", "mixed", "-KPDemoOpen", "Staging")
    let marker = app.staticTexts["RESOURCE USAGE"].firstMatch
    XCTAssertTrue(marker.waitForExistence(timeout: 10), "detail is open while closed")
    let narrow = app.windows.firstMatch.frame.width

    hinge.angle = Self.open
    waitForWidth(of: app, "window grows when unfolded") { $0 > narrow }
    XCTAssertTrue(marker.exists, "detail stays open when unfolded")

    hinge.angle = Self.half
    sleep(2)  // the width does not have to change here
    XCTAssertTrue(marker.exists, "detail stays open when half folded")

    hinge.angle = Self.closed
    waitForWidth(of: app, "window shrinks when folded") { $0 == narrow }
    XCTAssertTrue(marker.exists, "detail stays open when folded")
  }

  /// Waits for the new layout and lets it settle: before that, the old page would still be found.
  private func waitForWidth(of app: XCUIApplication, _ what: String, _ matches: @escaping (CGFloat) -> Bool) {
    let deadline = Date().addingTimeInterval(10)
    while !matches(app.windows.firstMatch.frame.width), Date() < deadline { usleep(200_000) }
    XCTAssertTrue(matches(app.windows.firstMatch.frame.width), what)
    sleep(1)
  }
}
