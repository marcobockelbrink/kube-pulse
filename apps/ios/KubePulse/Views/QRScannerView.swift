import AVFoundation
import SwiftUI
import VisionKit

/// Blatt mit Apples QR-Scanner. Der erste passende Code geht genau einmal an `onCode`
/// und schließt das Blatt; verarbeiten soll ihn der Aufrufer erst nach dem Schließen
/// (sonst kann eine Fehlermeldung nicht erscheinen, solange das Blatt noch offen ist).
struct QRScannerSheet: View {
  let onCode: (String) -> Void
  @Environment(\.dismiss) private var dismiss
  @State private var cancelled = false

  var body: some View {
    NavigationStack {
      QRScannerView(onCode: { code in
        guard !cancelled else { return }
        onCode(code)
        dismiss()
      }, onFailure: { dismiss() })
      .ignoresSafeArea()
      .overlay(alignment: .bottom) {
        Text("add.scanHint")
          .font(.subheadline)
          .multilineTextAlignment(.center)
          .padding(.horizontal, 16)
          .padding(.vertical, 12)
          .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
          .padding(24)
      }
      .toolbar {
        ToolbarItem(placement: .cancellationAction) {
          Button("add.scanCancel") {
            cancelled = true
            dismiss()
          }
        }
      }
      .navigationBarTitleDisplayMode(.inline)
    }
  }
}

/// `DataScannerViewController` nur für QR-Codes.
struct QRScannerView: UIViewControllerRepresentable {
  let onCode: (String) -> Void
  /// Scannen ließ sich nicht starten (Kamera weg, Erlaubnis entzogen): Blatt schließen.
  let onFailure: () -> Void

  /// Verfügbarkeit für den Knopf (Gerät, Kamera-Erlaubnis).
  @MainActor static var availability: QRScanAvailability {
    QRScan.availability(
      supported: DataScannerViewController.isSupported,
      available: DataScannerViewController.isAvailable,
      camera: AVCaptureDevice.authorizationStatus(for: .video))
  }

  func makeCoordinator() -> Coordinator { Coordinator(onCode: onCode) }

  func makeUIViewController(context: Context) -> DataScannerViewController {
    let vc = DataScannerViewController(
      recognizedDataTypes: [.barcode(symbologies: [.qr])],
      qualityLevel: .balanced, recognizesMultipleItems: true,
      isHighFrameRateTrackingEnabled: false, isHighlightingEnabled: true)
    vc.delegate = context.coordinator
    return vc
  }

  /// Erst starten, wenn die Ansicht steht (in `make…` ist sie noch nicht im Fenster).
  func updateUIViewController(_ vc: DataScannerViewController, context: Context) {
    guard !vc.isScanning, !context.coordinator.started else { return }
    context.coordinator.started = true
    let fail = onFailure
    Task { @MainActor in
      do { try vc.startScanning() } catch { fail() }
    }
  }

  static func dismantleUIViewController(_ vc: DataScannerViewController, coordinator: Coordinator) {
    coordinator.cancel()
    vc.stopScanning()
  }

  @MainActor final class Coordinator: NSObject, DataScannerViewControllerDelegate {
    private let onCode: (String) -> Void
    private var done = false
    private var pick = QRPick()
    private var waiting = false
    private var timer: Task<Void, Never>?
    var started = false

    init(onCode: @escaping (String) -> Void) { self.onCode = onCode }

    func dataScanner(_ s: DataScannerViewController, didAdd added: [RecognizedItem], allItems: [RecognizedItem]) {
      guard !done else { return }
      let payloads = allItems.compactMap { item -> String? in
        if case .barcode(let b) = item { return b.payloadStringValue }
        return nil
      }
      if let code = pick.offer(payloads, at: Date()) { return finish(s, code) }
      // Nur ein fremder Code: kurz auf einen kubepulse:-Link warten, dann ihn nehmen.
      guard !payloads.isEmpty, !waiting else { return }
      waiting = true
      // Nach der Pause ohne zweiten Uhrenvergleich liefern (Uhr kann springen).
      timer = Task { @MainActor [weak self, weak s] in
        try? await Task.sleep(for: .seconds(QRPick.grace))
        guard !Task.isCancelled, let self, let s, !self.done, let code = self.pick.pending else { return }
        self.finish(s, code)
      }
    }

    /// Blatt geschlossen (Abbrechen, Wischen): nichts mehr liefern.
    func cancel() {
      done = true
      timer?.cancel()
    }

    private func finish(_ s: DataScannerViewController, _ code: String) {
      done = true
      s.stopScanning()
      onCode(code)
    }
  }
}
