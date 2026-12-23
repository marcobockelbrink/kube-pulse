import KubePulseKit
import SwiftUI
import WidgetKit

struct BoardEntry: TimelineEntry {
  let date: Date
  let board: WidgetBoard
  /// Die Ablage war nicht lesbar (Gerät seit dem Neustart noch nicht entsperrt).
  var locked = false
}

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

struct StatusWidgetView: View {
  let entry: BoardEntry
  let family: WidgetFamily
  @Environment(\.widgetRenderingMode) private var renderingMode

  var body: some View {
    switch family {
    case .accessoryCircular: circular
    case .accessoryRectangular: rectangular
    case .accessoryInline: inline
    case .systemSmall: small
    case .systemMedium: list(slots: 4)
    case .systemLarge: list(slots: 8)
    default: list(slots: 8)
    }
  }

  private var rows: [WidgetBoard.Row] { entry.board.rows }
  private var style: WidgetStyle { WidgetStyle(entry.board.worst ?? .stale) }
  private var headline: String {
    entry.locked ? WidgetText.string("widget.locked") : WidgetText.headline(entry.board.worst)
  }
  private var stand: String { WidgetText.stand(entry.board.stand, now: entry.date) }

  // MARK: Sperrbildschirm: nie Clusternamen

  private var circular: some View {
    ZStack {
      AccessoryWidgetBackground()
      VStack(spacing: 1) {
        Image(systemName: style.symbol).font(.title3)
        if !rows.isEmpty {
          Text(verbatim: "\(rows.filter { $0.status.light == entry.board.worst }.count)/\(rows.count)")
            .font(.caption2.weight(.semibold)).monospacedDigit()
        }
      }
    }
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: rows.isEmpty ? headline : WidgetText.counts(rows)))
  }

  private var rectangular: some View {
    VStack(alignment: .leading, spacing: 1) {
      Label { Text(verbatim: headline) } icon: { Image(systemName: style.symbol) }
        .font(.headline).widgetAccentable()
      if !rows.isEmpty {
        Text(verbatim: WidgetText.counts(rows, limit: 3)).font(.caption)
        Text(verbatim: stand).font(.caption2).foregroundStyle(.secondary)
      }
    }
    .lineLimit(1).minimumScaleFactor(0.75)
    .frame(maxWidth: .infinity, alignment: .leading)
    .accessibilityElement(children: .combine)
  }

  private var inline: some View {
    Label { Text(verbatim: rows.isEmpty ? headline : WidgetText.counts(rows, limit: 2)) } icon: { Image(systemName: style.symbol) }
  }

  // MARK: Home-Bildschirm

  /// Das kleine Widget geht auf dem iPad auch auf den Sperrbildschirm; dort zeichnet iOS es `vibrant`, dann ohne Namen.
  private var small: some View {
    VStack(alignment: .leading, spacing: 4) {
      Image(systemName: style.symbol).font(.system(size: 34)).foregroundStyle(style.color).widgetAccentable()
      Spacer(minLength: 2)
      Text(verbatim: headline).font(.headline).lineLimit(2).minimumScaleFactor(0.8)
      if let first = rows.first {
        Group {
          if renderingMode != .vibrant, rows.count == 1 || entry.board.worst != .green {
            Text(verbatim: first.name).privacySensitive()
          } else {
            Text(verbatim: WidgetText.counts(rows, limit: 3)).minimumScaleFactor(0.75)
          }
        }
        .font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
        Text(verbatim: stand).font(.caption2).foregroundStyle(.secondary).lineLimit(1).minimumScaleFactor(0.8)
      }
    }
    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
    .accessibilityElement(children: .combine)
    .widgetURL(rows.first.map(\.id).flatMap(Self.url))
  }

  private func list(slots: Int) -> some View {
    let fit = entry.board.fitting(slots)
    return VStack(alignment: .leading, spacing: 7) {
      HStack(spacing: 6) {
        Image(systemName: style.symbol).foregroundStyle(style.color).widgetAccentable()
        Text(verbatim: rows.count > 1 && entry.board.worst != .green ? WidgetText.counts(rows, limit: 3) : headline).font(.headline)
        Spacer(minLength: 4)
        if !rows.isEmpty { Text(verbatim: stand).font(.caption2).foregroundStyle(.secondary) }
      }
      .lineLimit(1).minimumScaleFactor(0.75)
      ForEach(fit.rows) { r in
        if let url = Self.url(r.id) { Link(destination: url) { line(r) }.foregroundStyle(.primary) } else { line(r) }
      }
      if fit.more > 0 {
        Text(verbatim: WidgetText.format("widget.more %lld", fit.more)).font(.caption).foregroundStyle(.secondary)
      }
      Spacer(minLength: 0)
    }
    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
  }

  private func line(_ r: WidgetBoard.Row) -> some View {
    let s = WidgetStyle(r.status.light)
    return HStack(spacing: 8) {
      Image(systemName: s.symbol).foregroundStyle(s.color).frame(width: 20)
      Text(verbatim: r.name).font(.subheadline.weight(.medium)).foregroundStyle(Color.primary).privacySensitive()
      Spacer(minLength: 4)
      Text(verbatim: WidgetText.light(r.status.light)).font(.caption).foregroundStyle(Color.secondary)
    }
    .lineLimit(1)
    .accessibilityElement(children: .combine)
  }

  static func url(_ id: UUID) -> URL? { URL(string: "kubepulse://cluster/\(id.uuidString)") }
}
