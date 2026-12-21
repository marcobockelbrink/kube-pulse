import SwiftUI
import XCTest

@testable import KubePulse

// Darstellung auf allen iOS-Geräten: iPhone hoch und quer, iPhone Duo, iPad.

final class LayoutTests: XCTestCase {
  /// Wenig Höhe (iPhone quer): kleine Ampel neben der Überschrift, damit die Liste sichtbar bleibt.
  func testCompactHeightShowsSmallLight() {
    XCTAssertEqual(OverviewLayout.light(verticalSizeClass: .compact), .small)
  }

  /// Genug Höhe (iPhone hoch, iPad in jeder Lage): große Ampel wie bisher.
  func testRegularHeightKeepsBigLight() {
    XCTAssertEqual(OverviewLayout.light(verticalSizeClass: .regular), .large)
    XCTAssertEqual(OverviewLayout.light(verticalSizeClass: nil), .large)
  }

  /// Schmale Bildschirme (iPhone, Duo zugeklappt): kein zusätzlicher Rand.
  func testNarrowScreensUseFullWidth() {
    XCTAssertEqual(ReadableColumn.margin(containerWidth: 402), 0)
    XCTAssertEqual(ReadableColumn.margin(containerWidth: ReadableColumn.maxWidth), 0)
  }

  /// Breite Bildschirme (iPad, Duo aufgeklappt, iPhone quer): Inhalt mittig, höchstens `maxWidth` breit.
  func testWideScreensCenterAColumn() {
    XCTAssertEqual(ReadableColumn.maxWidth, 640)
    XCTAssertEqual(ReadableColumn.margin(containerWidth: 1032), 196)  // iPad Pro 13" hoch
    XCTAssertEqual(ReadableColumn.margin(containerWidth: 1376), 368)  // iPad Pro 13" quer
  }

  /// Die App ist für iPhone und iPad freigegeben, das iPad in allen vier Lagen (Multitasking).
  func testAppRunsOnIPhoneAndIPad() throws {
    // Die Datei selbst lesen: `Bundle.object(forInfoDictionaryKey:)` blendet Schlüssel mit `~ipad` auf dem iPhone aus.
    let url = try XCTUnwrap(Bundle.main.url(forResource: "Info", withExtension: "plist"))
    let info = try XCTUnwrap(PropertyListSerialization.propertyList(from: Data(contentsOf: url), format: nil) as? [String: Any])
    let families = try XCTUnwrap(info["UIDeviceFamily"] as? [Int])
    XCTAssertEqual(Set(families), [1, 2])
    let pad = try XCTUnwrap(info["UISupportedInterfaceOrientations~ipad"] as? [String])
    XCTAssertEqual(Set(pad), [
      "UIInterfaceOrientationPortrait", "UIInterfaceOrientationPortraitUpsideDown",
      "UIInterfaceOrientationLandscapeLeft", "UIInterfaceOrientationLandscapeRight",
    ])
    // Die Mitteilungs-Erweiterung muss dieselben Geräte haben, sonst lehnt App Store Connect den Build ab.
    let ext = try XCTUnwrap(Bundle.main.builtInPlugInsURL?.appendingPathComponent("NotificationService.appex/Info.plist"))
    let extInfo = try XCTUnwrap(PropertyListSerialization.propertyList(from: Data(contentsOf: ext), format: nil) as? [String: Any])
    XCTAssertEqual(Set(try XCTUnwrap(extInfo["UIDeviceFamily"] as? [Int])), [1, 2])
    let phone = try XCTUnwrap(info["UISupportedInterfaceOrientations"] as? [String])
    XCTAssertEqual(Set(phone), [
      "UIInterfaceOrientationPortrait", "UIInterfaceOrientationLandscapeLeft", "UIInterfaceOrientationLandscapeRight",
    ])
  }
}
