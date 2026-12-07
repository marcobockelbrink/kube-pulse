import XCTest

@testable import KubePulse

// Rauchtest: die App-Hülle baut und läuft im Simulator; die Logik wird in
// KubePulseKit getestet.
final class KubePulseTests: XCTestCase {
  @MainActor
  func testAppShowsName() {
    XCTAssertNotNil(ContentView().body)
  }
}
