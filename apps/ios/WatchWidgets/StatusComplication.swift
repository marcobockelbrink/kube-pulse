import SwiftUI
import WidgetKit

@main
struct KubePulseWatchWidgets: WidgetBundle {
  var body: some Widget { StatusComplication() }
}

struct ComplicationProvider: TimelineProvider {
  /// Wunsch an das System; es lädt nach eigenem Ermessen auch seltener.
  static let refresh: TimeInterval = 20 * 60
  /// Eine Instanz je Prozess (Grenze von einer Abfrage je Minute).
  private static let store = WatchStore.live(.face)

  func placeholder(in context: Context) -> ComplicationEntry { Self.entries(nil, Date())[0] }

  /// Auch in der Auswahl des Systems nur Eigenes, nie Beispiele; ohne Netz, damit es sofort da ist.
  func getSnapshot(in context: Context, completion: @escaping @Sendable (ComplicationEntry) -> Void) {
    Task { completion(Self.entries(await Self.store?.content(fetching: false), Date())[0]) }
  }

  func getTimeline(in context: Context, completion: @escaping @Sendable (Timeline<ComplicationEntry>) -> Void) {
    Task {
      let content = await Self.store?.content(fetching: true)
      let now = Date()
      completion(Timeline(entries: Self.entries(content, now), policy: .after(now.addingTimeInterval(Self.refresh))))
    }
  }

  private static func entries(_ content: WatchContent?, _ now: Date) -> [ComplicationEntry] {
    ComplicationEntry.schedule(content ?? WatchContent(source: .unreadable), now: now)
  }
}

struct StatusComplication: Widget {
  var body: some WidgetConfiguration {
    StaticConfiguration(kind: "status", provider: ComplicationProvider()) { entry in
      ComplicationHost(content: entry.content)
    }
    .configurationDisplayName("widget.title")
    .description("widget.description")
    .supportedFamilies([.accessoryCircular, .accessoryCorner, .accessoryInline])
  }
}

private struct ComplicationHost: View {
  @Environment(\.widgetFamily) private var family
  let content: ComplicationContent

  var body: some View {
    ComplicationView(content: content, family: family).containerBackground(.clear, for: .widget)
  }
}
