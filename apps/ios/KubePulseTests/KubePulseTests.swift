import KubePulseKit
import XCTest

@testable import KubePulse

// Rauchtest: die App-Hülle baut, läuft im Simulator und bindet KubePulseKit
// ein; die Logik wird in KubePulseKit getestet.
final class KubePulseTests: XCTestCase {
  func testAppShowsKubePulseName() {
    // ContentView zeigt KubePulseKit.name als Titel.
    XCTAssertEqual(KubePulseKit.name, "kube-pulse")
  }
}
