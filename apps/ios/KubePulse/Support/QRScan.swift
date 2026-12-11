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
    payloads.first(where: isSetupLink) ?? payloads.first
  }

  static func isSetupLink(_ payload: String) -> Bool {
    payload.lowercased().hasPrefix("kubepulse:")
  }
}

/// Wählt über mehrere Erkennungs-Aufrufe hinweg den Code, der ans Blatt geht:
/// ein `kubepulse:`-Link sofort, ein fremder Code erst nach `grace` (liegen
/// mehrere Codes auf einem Blatt, erkennt die Kamera den fremden oft zuerst).
struct QRPick {
  static let grace: TimeInterval = 1.0

  /// Der erste fremde Code, solange kein `kubepulse:`-Link kam.
  private(set) var pending: String?
  private var since: Date?

  /// Erkannte Codes eines Aufrufs. Ergebnis: der Code, der jetzt gilt, sonst `nil`.
  mutating func offer(_ payloads: [String], at now: Date) -> String? {
    if let link = payloads.first(where: QRScan.isSetupLink) { return link }
    if pending == nil, let first = payloads.first {
      pending = first
      since = now
    }
    return due(at: now)
  }

  /// Der fremde Code, sobald die Wartezeit um ist.
  func due(at now: Date) -> String? {
    guard let pending, let since, now.timeIntervalSince(since) >= Self.grace else { return nil }
    return pending
  }
}
