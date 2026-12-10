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

  func testAgeUnderFiveSecondsIsJustNow() {
    let t = Date(timeIntervalSince1970: 1_000_000)
    XCTAssertEqual(L10n.age(since: t, now: t, language: "de"), "gerade eben")
    XCTAssertEqual(L10n.age(since: t, now: t + 4, language: "de"), "gerade eben")
    XCTAssertEqual(L10n.age(since: t, now: t + 4, language: "en"), "just now")
    XCTAssertEqual(L10n.age(since: t, now: t + 5, language: "de"), "vor 5 s")
    XCTAssertEqual(L10n.age(since: t, now: t - 30, language: "de"), "gerade eben", "Uhr vorgestellt")
  }
}
