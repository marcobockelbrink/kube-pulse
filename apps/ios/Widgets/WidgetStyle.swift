import KubePulseCore
import SwiftUI

/// Farbe **und** Symbol je Zustand, dieselben Werte wie in der App (`Theme.swift`).
struct WidgetStyle {
  let color: Color
  let symbol: String

  init(_ l: WidgetLight) {
    func c(_ hex: UInt32) -> Color {
      Color(.sRGB, red: Double(hex >> 16 & 0xFF) / 255, green: Double(hex >> 8 & 0xFF) / 255, blue: Double(hex & 0xFF) / 255)
    }
    switch l {
    case .green: (color, symbol) = (c(0x16A34A), "checkmark.circle.fill")
    case .yellow: (color, symbol) = (c(0xD97706), "exclamationmark.triangle.fill")
    case .red: (color, symbol) = (c(0xDC2626), "xmark.octagon.fill")
    case .updating: (color, symbol) = (c(0x0284C7), "arrow.triangle.2.circlepath.circle.fill")
    case .sleeping: (color, symbol) = (c(0x6366F1), "moon.fill")
    case .stale: (color, symbol) = (c(0x64748B), "questionmark.circle.fill")
    case .unreachable: (color, symbol) = (c(0x64748B), "wifi.slash")
    }
  }
}
