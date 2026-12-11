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
