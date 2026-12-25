import KubePulseCore
import SwiftUI
import WidgetKit

/// Was das Zifferblatt zeigt: schlimmste Farbe und Zahl der Cluster mit Problem (rot oder gelb), nie Namen. Darum darf es
/// auch bei gesenktem Handgelenk zu sehen sein.
struct ComplicationContent: Equatable, Sendable {
  /// `nil`: nichts Eigenes zu zeigen (Demo, keine Cluster, Keychain nicht lesbar); dann nur das neutrale Symbol der App.
  let light: WidgetLight?
  let problems: Int

  init(board: WidgetBoard, demo: Bool) {
    light = demo ? nil : board.worst
    problems = demo ? 0 : board.problems
  }

  init(_ content: WatchContent, at now: Date) {
    self.init(board: WidgetBoard(content.clusters.map(\.1), chosen: nil, at: now), demo: content.source != .phone)
  }

  var symbol: String { light.map { WidgetStyle($0).symbol } ?? "waveform.path.ecg" }

  /// Eine Zeile neben dem Symbol: „2 mit Problem“, sonst der Zustand.
  func short(language: String? = nil) -> String {
    problems > 0 ? WatchText.format("watch.face.problems %lld", problems, language: language) : state(language)
  }

  /// Für VoiceOver: „Rot, 2 Cluster mit Problem“.
  func spoken(language: String? = nil) -> String {
    problems > 0 ? "\(state(language)), \(WatchText.format("watch.face.spoken %lld", problems, language: language))" : state(language)
  }

  private func state(_ language: String?) -> String {
    light == nil ? "Kube Pulse" : WidgetText.headline(light, language: language)
  }
}

struct ComplicationEntry: TimelineEntry {
  let date: Date
  let content: ComplicationContent

  /// Auch ohne neues Laden wird ein alter Stand grau: Diese Momente stehen schon im Zeitplan.
  static func schedule(_ content: WatchContent, now: Date) -> [ComplicationEntry] {
    let changes = content.source == .phone ? WidgetBoard.changes(content.clusters.map(\.1), after: now) : []
    return ([now] + changes).map { ComplicationEntry(date: $0, content: ComplicationContent(content, at: $0)) }
  }

  /// Bis wann das Gezeigte ohne neue Daten gilt (meist: bis es grau wird); `nil`: ändert sich nicht von selbst.
  static func validUntil(_ content: WatchContent, now: Date) -> Date? {
    let entries = schedule(content, now: now)
    return entries.first { $0.content != entries[0].content }?.date
  }
}

/// Wann die Uhr-App das Zifferblatt nach einer Abfrage oder einem neuen Paket neu lädt: watchOS begrenzt das, also nie im Minutentakt.
enum FaceReload {
  static let shift: TimeInterval = 20 * 60

  /// `shown`: Ende des Stands beim letzten Neuladen, `until`: Ende des jetzigen (`ComplicationEntry.validUntil`).
  static func needed(changed: Bool, shown: Date?, until: Date?, now: Date) -> Bool {
    if changed { return true }
    guard let until else { return false }
    guard let shown else { return true }
    // Schon abgelaufen, oder um 20 min verschoben (auch zurück: Uhr verstellt).
    return shown <= now || abs(until.timeIntervalSince(shown)) >= shift
  }
}

/// Einfarbige Zifferblätter färbt das System selbst; dort unterscheidet nur das Symbol.
struct ComplicationView: View {
  let content: ComplicationContent
  let family: WidgetFamily
  @Environment(\.widgetRenderingMode) private var renderingMode

  var body: some View {
    switch family {
    case .accessoryInline:
      Label { Text(verbatim: content.short()) } icon: { Image(systemName: content.symbol) }
        .accessibilityElement(children: .ignore).accessibilityLabel(Text(verbatim: content.spoken()))
    case .accessoryCorner:
      symbol.font(.title2)
        .accessibilityLabel(Text(verbatim: content.spoken()))
        .widgetLabel { if content.problems > 0 { Text(verbatim: "\(content.problems)").accessibilityHidden(true) } }
    default:
      ZStack {
        AccessoryWidgetBackground()
        VStack(spacing: 0) {
          symbol.font(content.problems > 0 ? .body : .title2)
          if content.problems > 0 { Text(verbatim: "\(content.problems)").font(.headline).monospacedDigit().lineLimit(1).minimumScaleFactor(0.6) }
        }
      }
      .accessibilityElement(children: .ignore).accessibilityLabel(Text(verbatim: content.spoken()))
    }
  }

  private var symbol: some View {
    Image(systemName: content.symbol)
      .foregroundStyle(renderingMode == .fullColor ? content.light.map { WidgetStyle($0).color } ?? .primary : .primary)
      .widgetAccentable()
  }
}
