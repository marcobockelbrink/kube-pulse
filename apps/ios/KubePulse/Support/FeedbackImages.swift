import Foundation
import ImageIO
import UniformTypeIdentifiers

/// Bereitet Bilder für Feedback vor: höchstens `maxSide` Pixel Kantenlänge,
/// Ausrichtung eingerechnet, neu als JPEG ohne Metadaten (Ort, Gerät, Zeit).
enum FeedbackImages {
  static func prepare(_ data: Data, maxSide: CGFloat = 2000) -> Data? {
    guard let src = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
      CGImageSourceGetCount(src) > 0,
      let props = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [CFString: Any],
      let w = props[kCGImagePropertyPixelWidth] as? Int, let h = props[kCGImagePropertyPixelHeight] as? Int,
      w > 0, h > 0
    else { return nil }
    let side = min(maxSide, CGFloat(max(w, h)))
    let opts: [CFString: Any] = [
      kCGImageSourceCreateThumbnailFromImageAlways: true,
      kCGImageSourceCreateThumbnailWithTransform: true,
      kCGImageSourceThumbnailMaxPixelSize: side,
    ]
    guard let img = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
    let out = NSMutableData()
    guard let dest = CGImageDestinationCreateWithData(out, UTType.jpeg.identifier as CFString, 1, nil) else { return nil }
    // Nur die Qualität, keine Eigenschaften der Quelle übernehmen.
    CGImageDestinationAddImage(dest, img, [kCGImageDestinationLossyCompressionQuality: 0.85] as CFDictionary)
    guard CGImageDestinationFinalize(dest) else { return nil }
    return out as Data
  }
}

/// Zufällige ID dieser Installation, nur für die Rate-Grenze des Feedbacks
/// (nicht die Geräte-ID von Apple). Einmal erzeugt, dann gleich.
enum InstallID {
  static let key = "feedback.installID"

  static func current(defaults: UserDefaults = .standard) -> UUID {
    if let s = defaults.string(forKey: key), let id = UUID(uuidString: s) { return id }
    let id = UUID()
    defaults.set(id.uuidString, forKey: key)
    return id
  }
}
