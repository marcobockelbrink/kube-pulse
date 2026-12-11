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
