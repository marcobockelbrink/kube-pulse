import AVFoundation
import XCTest

@testable import KubePulse

final class QRScanTests: XCTestCase {
  func testAvailability() {
    XCTAssertEqual(QRScan.availability(supported: false, available: false, camera: .authorized), .unsupported, "Gerät ohne Scanner")
    XCTAssertEqual(QRScan.availability(supported: true, available: true, camera: .denied), .denied)
    XCTAssertEqual(QRScan.availability(supported: true, available: false, camera: .restricted), .denied, "Bildschirmzeit sperrt die Kamera")
    XCTAssertEqual(QRScan.availability(supported: true, available: false, camera: .notDetermined), .ready, "iOS fragt beim Öffnen")
    XCTAssertEqual(QRScan.availability(supported: true, available: true, camera: .authorized), .ready)
    XCTAssertEqual(QRScan.availability(supported: true, available: false, camera: .authorized), .unsupported, "erlaubt, aber Scanner nicht nutzbar")
  }

  func testPrefersSetupLink() {
    XCTAssertEqual(QRScan.link(from: ["https://example.org", "kubepulse://add?a=1"]), "kubepulse://add?a=1")
    XCTAssertEqual(QRScan.link(from: ["KubePulse://add?a=1"]), "KubePulse://add?a=1", "Schema ohne Groß/Klein")
    XCTAssertEqual(QRScan.link(from: ["foo", "bar"]), "foo", "sonst der erste: add(link:) meldet den ungültigen Link")
    XCTAssertNil(QRScan.link(from: []))
  }
}

extension QRScanTests {
  func testScannerStringsExistInBothLanguages() throws {
    for key in ["add.scanQR", "add.scanHint", "add.scanDenied", "add.openSettings"] {
      for lang in ["de", "en"] {
        XCTAssertNotEqual(L10n.string(key, language: lang), key, "\(key) fehlt (\(lang))")
      }
    }
    // Ohne Erklärtext beendet iOS die App beim Kamera-Zugriff.
    XCTAssertNotNil(Bundle.main.object(forInfoDictionaryKey: "NSCameraUsageDescription"))
    var url = URL(fileURLWithPath: #filePath)
    url.deleteLastPathComponent()
    url.deleteLastPathComponent()
    let catalog = try JSONSerialization.jsonObject(
      with: Data(contentsOf: url.appendingPathComponent("KubePulse/InfoPlist.xcstrings"))) as? [String: Any]
    let entry = (catalog?["strings"] as? [String: Any])?["NSCameraUsageDescription"] as? [String: Any]
    let langs = (entry?["localizations"] as? [String: Any])?.keys.sorted()
    XCTAssertEqual(langs, ["de", "en"])
  }
}

/// Ein fremder QR-Code darf nicht sofort gewinnen: Taucht kurz danach (in einem
/// späteren Erkennungs-Aufruf) ein `kubepulse:`-Link auf, zählt der.
extension QRScanTests {
  func testSetupLinkWinsOverEarlierForeignCode() {
    var pick = QRPick()
    let t0 = Date(timeIntervalSince1970: 1000)
    XCTAssertNil(pick.offer(["https://example.org"], at: t0), "fremder Code allein: noch warten")
    XCTAssertEqual(
      pick.offer(["https://example.org", "kubepulse://add?a=1"], at: t0.addingTimeInterval(0.4)),
      "kubepulse://add?a=1")
  }

  func testSetupLinkIsTakenAtOnce() {
    var pick = QRPick()
    XCTAssertEqual(pick.offer(["kubepulse://add?a=1"], at: Date()), "kubepulse://add?a=1")
  }

  func testForeignCodeIsTakenAfterGrace() {
    var pick = QRPick()
    let t0 = Date(timeIntervalSince1970: 1000)
    XCTAssertNil(pick.offer(["foo"], at: t0))
    XCTAssertNil(pick.due(at: t0.addingTimeInterval(QRPick.grace - 0.1)), "noch in der Wartezeit")
    XCTAssertEqual(pick.due(at: t0.addingTimeInterval(QRPick.grace)), "foo", "dann doch der fremde Code: add(link:) meldet ihn")
  }

  func testFirstForeignCodeIsKept() {
    var pick = QRPick()
    let t0 = Date(timeIntervalSince1970: 1000)
    XCTAssertNil(pick.offer(["foo"], at: t0))
    XCTAssertNil(pick.offer(["foo", "bar"], at: t0.addingTimeInterval(0.5)), "zweiter fremder Code verlängert nichts")
    XCTAssertEqual(pick.pending, "foo")
    XCTAssertEqual(pick.offer(["bar"], at: t0.addingTimeInterval(QRPick.grace)), "foo", "offer liefert nach der Wartezeit selbst")
  }
}
