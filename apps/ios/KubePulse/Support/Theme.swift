import KubePulseKit
import SwiftUI
import UIKit

extension Color {
  /// Farbe für helles und dunkles Erscheinungsbild (Systemeinstellung).
  init(light: UInt32, dark: UInt32) {
    self.init(uiColor: UIColor { $0.userInterfaceStyle == .dark ? UIColor(hex: dark) : UIColor(hex: light) })
  }

  init(hex: UInt32) { self.init(uiColor: UIColor(hex: hex)) }
}

extension UIColor {
  convenience init(hex: UInt32) {
    self.init(
      red: CGFloat((hex >> 16) & 0xFF) / 255, green: CGFloat((hex >> 8) & 0xFF) / 255,
      blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
  }
}

/// Farben aus den Entwürfen (Übersicht dunkel, Detail hell) für beide Erscheinungsbilder.
enum Theme {
  static let background = Color(light: 0xF3F4F6, dark: 0x0B1120)
  static let card = Color(light: 0xFFFFFF, dark: 0x131C2E)
  static let text = Color(light: 0x0F172A, dark: 0xF1F5F9)
  static let secondary = Color(light: 0x475569, dark: 0x94A3B8)
  static let separator = Color(light: 0xE5E7EB, dark: 0x1E293B)
  static let control = Color(light: 0xE2E8F0, dark: 0x1E293B)
  static let accent = Color(light: 0x1D4ED8, dark: 0x60A5FA)
  static let primaryButton = Color(light: 0x0F172A, dark: 0xF1F5F9)
  static let primaryButtonText = Color(light: 0xFFFFFF, dark: 0x0F172A)
  static let infoBackground = Color(light: 0xE0E7FF, dark: 0x1E1B4B)
  static let infoText = Color(light: 0x312E81, dark: 0xC7D2FE)
  static let warningBackground = Color(light: 0xFEF3C7, dark: 0x422006)
  static let warningText = Color(light: 0x92400E, dark: 0xFCD34D)
}

/// Darstellung einer Ampelfarbe: Farbton, Helligkeit **und** Symbol unterscheiden
/// sich (grün hell mit ✓, gelb mittel mit △, rot dunkel mit ✕, grau mit ?).
struct LightStyle {
  let core: Color
  let symbolColor: Color
  let dot: Color
  let symbol: String
  let headerBackground: Color
  let headerText: Color
  let headerSecondary: Color
  let tileBackground: Color

  /// Ein Cluster, der laut Schlafzeit schläft: ruhiges Blauviolett mit Mond, weder Rot noch das Grau von
  /// „Keine Verbindung“.
  static let sleeping = LightStyle(
    core: Color(light: 0x6366F1, dark: 0x4F46E5), symbolColor: .white, dot: Color(light: 0x818CF8, dark: 0x6366F1),
    symbol: "moon.fill", headerBackground: Color(light: 0xE0E7FF, dark: 0x1E1B4B),
    headerText: Color(light: 0x0F172A, dark: 0xE0E7FF), headerSecondary: Color(light: 0x3730A3, dark: 0xA5B4FC),
    tileBackground: Color(light: 0xFFFFFF, dark: 0x0F172A).opacity(0.7))

  /// Ein Cluster mit laufendem Plattform-Update: klares Himmelblau mit kreisenden Pfeilen, deutlich anders als
  /// das Blauviolett von `sleeping`. Dieselben Werte nutzt Android.
  static let updating = LightStyle(
    core: Color(hex: 0x0EA5E9), symbolColor: Color(hex: 0x082F49), dot: Color(light: 0x0284C7, dark: 0x38BDF8),
    symbol: "arrow.triangle.2.circlepath", headerBackground: Color(light: 0xE0F2FE, dark: 0x082F49),
    headerText: Color(light: 0x0F172A, dark: 0xE0F2FE), headerSecondary: Color(light: 0x0369A1, dark: 0x7DD3FC),
    tileBackground: Color(light: 0xFFFFFF, dark: 0x0C4A6E))

  private init(
    core: Color, symbolColor: Color, dot: Color, symbol: String, headerBackground: Color, headerText: Color,
    headerSecondary: Color, tileBackground: Color
  ) {
    self.core = core
    self.symbolColor = symbolColor
    self.dot = dot
    self.symbol = symbol
    self.headerBackground = headerBackground
    self.headerText = headerText
    self.headerSecondary = headerSecondary
    self.tileBackground = tileBackground
  }

  /// Darstellung eines Clusters: seine Ampelfarbe, schlafend die ruhige, bei laufendem Update blau.
  init(_ summary: ClusterSummary) {
    self = summary.isSleeping ? .sleeping : LightStyle(summary.display)
  }

  init(_ display: DisplayLight) {
    switch display {
    case .light(let l): self.init(l)
    case .updating: self = .updating
    }
  }

  init(_ light: Light) {
    switch light {
    case .green:
      core = Color(hex: 0x22C55E)
      symbolColor = Color(hex: 0x052E16)
      dot = Color(light: 0x16A34A, dark: 0x22C55E)
      symbol = "checkmark"
      headerBackground = Color(light: 0xDCFCE7, dark: 0x052E16)
      headerText = Color(light: 0x0F172A, dark: 0xDCFCE7)
      headerSecondary = Color(light: 0x15803D, dark: 0x86EFAC)
      // Dunkel: eine Stufe heller als der Kopf, damit die helle Schrift lesbar bleibt.
      tileBackground = Color(light: 0xFFFFFF, dark: 0x14532D)
    case .yellow:
      core = Color(hex: 0xF59E0B)
      symbolColor = Color(hex: 0x451A03)
      dot = Color(light: 0xD97706, dark: 0xF59E0B)
      symbol = "exclamationmark.triangle"
      headerBackground = Color(light: 0xFEF3C7, dark: 0x422006)
      headerText = Color(light: 0x0F172A, dark: 0xFEF3C7)
      headerSecondary = Color(light: 0x92400E, dark: 0xFCD34D)
      tileBackground = Color(light: 0xFFFFFF, dark: 0x713F12)
    case .red:
      core = Color(hex: 0xB91C1C)
      symbolColor = .white
      dot = Color(light: 0xDC2626, dark: 0xEF4444)
      symbol = "xmark"
      headerBackground = Color(hex: 0xB91C1C)
      headerText = .white
      headerSecondary = Color.white.opacity(0.95)
      tileBackground = Color.white.opacity(0.14)
    case .grey:
      core = Color(light: 0x64748B, dark: 0x475569)
      symbolColor = .white
      dot = Color(light: 0x94A3B8, dark: 0x64748B)
      symbol = "questionmark"
      headerBackground = Color(light: 0xE2E8F0, dark: 0x1E293B)
      headerText = Color(light: 0x0F172A, dark: 0xF1F5F9)
      headerSecondary = Color(light: 0x334155, dark: 0xCBD5E1)
      tileBackground = Color(light: 0xFFFFFF, dark: 0x0F172A).opacity(0.7)
    }
  }
}

extension Light {
  var nameKey: String {
    switch self {
    case .green: "light.green"
    case .yellow: "light.yellow"
    case .red: "light.red"
    case .grey: "light.grey"
    }
  }
}

/// Karte wie in den Entwürfen.
struct Card<Content: View>: View {
  var padding: CGFloat = 16
  @ViewBuilder var content: Content
  var body: some View {
    content
      .padding(.horizontal, padding)
      .padding(.vertical, 14)
      .frame(maxWidth: .infinity, alignment: .leading)
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
      .shadow(color: .black.opacity(0.05), radius: 1, y: 1)
  }
}

struct Dot: View {
  let color: Color
  var size: CGFloat = 12
  var body: some View {
    Circle().fill(color).frame(width: size, height: size).accessibilityHidden(true)
  }
}

struct SectionTitle: View {
  let text: Text
  init(_ key: LocalizedStringKey) { text = Text(key) }
  init(verbatim: String) { text = Text(verbatim: verbatim) }
  var body: some View {
    text
      .font(.footnote.weight(.semibold))
      .textCase(.uppercase)
      .tracking(0.8)
      .foregroundStyle(Theme.secondary)
      .padding(.horizontal, 4)
  }
}

/// Farben der Schweregrade von Sicherheitslücken (unabhängig von der Ampel des Clusters).
extension CVELevel {
  var color: Color {
    switch self {
    case .critical: Color(light: 0xB91C1C, dark: 0xF87171)
    case .high: Color(light: 0xC2410C, dark: 0xFB923C)
    case .medium: Theme.warningText
    case .low: Theme.secondary
    }
  }
}

/// Schild mit Anzahl, gefärbt nach dem höchsten Schweregrad.
struct CVEBadge: View {
  let badge: CVEList.Badge

  var body: some View {
    HStack(spacing: 3) {
      Image(systemName: "shield.lefthalf.filled")
      Text(verbatim: "\(badge.count)").monospacedDigit()
    }
    .font(.footnote.weight(.semibold))
    .foregroundStyle(badge.level.color)
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: L10n.format("cve.badge %lld %@", badge.count, CVEText.level(badge.level))))
  }
}

/// Farben der Zertifikate nach Restlaufzeit (unabhängig von der Ampel des Clusters): gelb ab 30 Tagen, rot ab 7.
extension CertTone {
  var color: Color {
    switch self {
    case .critical: Color(light: 0xB91C1C, dark: 0xF87171)
    case .warning: Theme.warningText
    case .neutral: Theme.secondary
    }
  }
}

/// Zertifikats-Symbol mit Anzahl (30 Tage und weniger), gefärbt nach der schlimmsten Restlaufzeit.
struct CertBadge: View {
  let badge: CertList.Badge

  var body: some View {
    HStack(spacing: 3) {
      Image(systemName: "key.horizontal.fill")
      Text(verbatim: "\(badge.count)").monospacedDigit()
    }
    .font(.footnote.weight(.semibold))
    .foregroundStyle(badge.tone.color)
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: L10n.format("cert.badge %lld", badge.count)))
  }
}
