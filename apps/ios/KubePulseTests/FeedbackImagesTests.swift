import ImageIO
import UIKit
import UniformTypeIdentifiers
import XCTest

@testable import KubePulse

// Verhalten: Bilder für Feedback werden auf höchstens 2000 px Kantenlänge
// verkleinert, als JPEG ohne Metadaten (Ort, Gerät) gespeichert; Müll ergibt nil.
// Die Installations-ID wird einmal erzeugt und bleibt dann gleich.
final class FeedbackImagesTests: XCTestCase {
  private func jpeg(width: Int, height: Int, gps: Bool = false) -> Data {
    let img = UIGraphicsImageRenderer(size: CGSize(width: width, height: height), format: {
      let f = UIGraphicsImageRendererFormat()
      f.scale = 1
      return f
    }()).image { ctx in
      UIColor.red.setFill()
      ctx.fill(CGRect(x: 0, y: 0, width: width / 2, height: height))
    }
    let out = NSMutableData()
    let dest = CGImageDestinationCreateWithData(out, UTType.jpeg.identifier as CFString, 1, nil)!
    var props: [CFString: Any] = [:]
    if gps {
      props[kCGImagePropertyGPSDictionary] = [kCGImagePropertyGPSLatitude: 52.1, kCGImagePropertyGPSLongitude: 8.6]
      props[kCGImagePropertyExifDictionary] = [kCGImagePropertyExifUserComment: "secret"]
    }
    CGImageDestinationAddImage(dest, img.cgImage!, props as CFDictionary)
    CGImageDestinationFinalize(dest)
    return out as Data
  }

  private func size(_ d: Data) -> CGSize {
    let src = CGImageSourceCreateWithData(d as CFData, nil)!
    let p = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as! [CFString: Any]
    return CGSize(width: p[kCGImagePropertyPixelWidth] as! Int, height: p[kCGImagePropertyPixelHeight] as! Int)
  }

  func testPrepareDownscalesTo2000() throws {
    let out = try XCTUnwrap(FeedbackImages.prepare(jpeg(width: 4000, height: 3000)))
    XCTAssertEqual(size(out), CGSize(width: 2000, height: 1500))
  }

  func testPrepareKeepsSmallImage() throws {
    let out = try XCTUnwrap(FeedbackImages.prepare(jpeg(width: 800, height: 600)))
    XCTAssertEqual(size(out), CGSize(width: 800, height: 600))
    XCTAssertEqual(Array(out.prefix(2)), [0xFF, 0xD8])
  }

  func testPrepareStripsMetadata() throws {
    let input = jpeg(width: 400, height: 300, gps: true)
    let inProps = CGImageSourceCopyPropertiesAtIndex(CGImageSourceCreateWithData(input as CFData, nil)!, 0, nil) as! [CFString: Any]
    XCTAssertNotNil(inProps[kCGImagePropertyGPSDictionary], "test input lacks GPS")
    let out = try XCTUnwrap(FeedbackImages.prepare(input))
    let p = CGImageSourceCopyPropertiesAtIndex(CGImageSourceCreateWithData(out as CFData, nil)!, 0, nil) as! [CFString: Any]
    XCTAssertNil(p[kCGImagePropertyGPSDictionary])
    let exif = p[kCGImagePropertyExifDictionary] as? [CFString: Any]
    XCTAssertNil(exif?[kCGImagePropertyExifUserComment])
  }

  func testPrepareRejectsGarbage() {
    XCTAssertNil(FeedbackImages.prepare(Data("kein Bild".utf8)))
  }

  func testInstallIDIsStable() {
    let d = UserDefaults(suiteName: "InstallIDTests-\(UUID())")!
    let a = InstallID.current(defaults: d)
    XCTAssertEqual(InstallID.current(defaults: d), a)
  }
}

// Verhalten: Der Zeichenzähler zählt wie der Server (Unicode-Skalare nach
// dem Entfernen von Leerraum am Rand), damit „passt“ in der App auch beim
// Server passt.
final class FeedbackLengthTests: XCTestCase {
  func testCountsLikeServer() {
    XCTAssertEqual(FeedbackView.length("  hallo \n"), 5)
    XCTAssertEqual(FeedbackView.length("👨‍👩‍👧"), 5)  // 1 Graphem, 5 Skalare
    XCTAssertEqual(FeedbackView.length("Ä"), 1)
  }
}
