import AVFoundation
import Foundation

/// Ob der Knopf „QR-Code scannen“ erscheint und was er zeigt.
enum QRScanAvailability: Equatable {
  /// Scanner öffnen (iOS fragt beim ersten Mal nach der Kamera).
  case ready
  /// Kamera abgelehnt oder gesperrt: Hinweis mit Weg in die Einstellungen.
  case denied
  /// Kein Scanner auf diesem Gerät (oder gerade nicht nutzbar): kein Knopf.
  case unsupported
}

enum QRScan {
  /// `supported`/`available`: `DataScannerViewController.isSupported`/`.isAvailable`.
  /// `isAvailable` ist vor der Erlaubnis falsch, daher zählt dann nur `supported`.
  static func availability(supported: Bool, available: Bool, camera: AVAuthorizationStatus) -> QRScanAvailability {
    guard supported else { return .unsupported }
    switch camera {
    case .denied, .restricted: return .denied
    case .notDetermined: return .ready
    default: return available ? .ready : .unsupported
    }
  }

  /// Aus allen erkannten Codes: ein `kubepulse:`-Link zuerst, sonst der erste
  /// (`AppModel.add(link:)` meldet dann den ungültigen Link).
  static func link(from payloads: [String]) -> String? {
    payloads.first { $0.lowercased().hasPrefix("kubepulse:") } ?? payloads.first
  }
}
