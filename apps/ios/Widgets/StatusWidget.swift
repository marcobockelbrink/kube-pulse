import AppIntents
import KubePulseKit
import SwiftUI
import WidgetKit

@main
struct KubePulseWidgets: WidgetBundle {
  var body: some Widget { StatusWidget() }
}

/// Zugriff auf die geteilte Keychain-Gruppe; ohne gültige Gruppe zeigt das Widget nichts.
enum WidgetStore {
  static func make() -> SecureStore? {
    guard let g = Bundle.main.object(forInfoDictionaryKey: "KPKeychainAccessGroup") as? String,
      !g.contains("$("), g.hasSuffix("io.github.marcobockelbrink.kubepulse.shared")
    else { return nil }
    return SecureStore(accessGroup: g)
  }
}

/// Ein Cluster in der Auswahl „Widget bearbeiten“.
struct ClusterChoice: AppEntity {
  static let typeDisplayRepresentation: TypeDisplayRepresentation = "widget.cluster"
  static let defaultQuery = ClusterChoiceQuery()
  let id: UUID
  let name: String
  var displayRepresentation: DisplayRepresentation { DisplayRepresentation(title: "\(name)") }
}

struct ClusterChoiceQuery: EntityQuery {
  private func all() async throws -> [ClusterChoice] {
    guard let store = WidgetStore.make() else { return [] }
    return try await WidgetVault(store: store).entries().map { ClusterChoice(id: $0.id, name: $0.name) }
  }
  /// Entfernte Cluster behalten ihren Platz in der Auswahl: Sonst würde aus „nur dieser“ still „alle“.
  func entities(for identifiers: [UUID]) async throws -> [ClusterChoice] {
    let known = Dictionary(try await all().map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
    return identifiers.map { known[$0] ?? ClusterChoice(id: $0, name: WidgetText.string("widget.removed")) }
  }
  func suggestedEntities() async throws -> [ClusterChoice] { try await all() }
}

struct ChooseClusters: WidgetConfigurationIntent {
  static let title: LocalizedStringResource = "widget.choose"
  static let description = IntentDescription("widget.chooseHint")
  @Parameter(title: "widget.chosen") var clusters: [ClusterChoice]?

  /// Nichts gewählt heißt alle.
  var chosen: Set<UUID>? {
    guard let clusters, !clusters.isEmpty else { return nil }
    return Set(clusters.map(\.id))
  }
}

struct StatusProvider: AppIntentTimelineProvider {
  /// Wunsch an das System; es lädt nach eigenem Ermessen auch seltener.
  static let refresh: TimeInterval = 20 * 60

  func placeholder(in context: Context) -> BoardEntry { Self.sample(Date()) }

  func snapshot(for intent: ChooseClusters, in context: Context) async -> BoardEntry {
    if context.isPreview { return Self.sample(Date()) }
    return await timeline(for: intent, in: context).entries.first ?? Self.sample(Date())
  }

  func timeline(for intent: ChooseClusters, in context: Context) async -> Timeline<BoardEntry> {
    let now = Date()
    let relay = RelayClient()
    guard let store = WidgetStore.make(),
      let clusters = try? await WidgetLoader(store: store, fetch: { try await relay.state($0, deviceID: $1) })
        .load(chosen: intent.chosen)
    else {
      return Timeline(
        entries: [BoardEntry(date: now, board: WidgetBoard([], chosen: nil, at: now), locked: true)],
        policy: .after(now.addingTimeInterval(Self.refresh)))
    }
    // Auch ohne neues Laden wird ein alter Stand grau: Diese Momente stehen schon im Zeitplan.
    let dates = [now] + WidgetBoard.changes(clusters, after: now)
    return Timeline(
      entries: dates.map { BoardEntry(date: $0, board: WidgetBoard(clusters, chosen: nil, at: $0)) },
      policy: .after(now.addingTimeInterval(Self.refresh)))
  }

  /// Beispiel für die Widget-Auswahl des Systems.
  static func sample(_ now: Date) -> BoardEntry {
    func c(_ key: String, _ l: WidgetLight) -> WidgetCluster {
      WidgetCluster(id: UUID(), name: WidgetText.string(key), app: WidgetReading(light: l, at: now), relay: nil)
    }
    return BoardEntry(date: now, board: WidgetBoard(
      [c("widget.sample.production", .green), c("widget.sample.staging", .yellow), c("widget.sample.lab", .green)],
      chosen: nil, at: now))
  }
}

struct StatusWidget: Widget {
  var body: some WidgetConfiguration {
    AppIntentConfiguration(kind: "status", intent: ChooseClusters.self, provider: StatusProvider()) { entry in
      StatusWidgetHost(entry: entry)
    }
    .configurationDisplayName("widget.title")
    .description("widget.description")
    .supportedFamilies([
      .systemSmall, .systemMedium, .systemLarge, .accessoryCircular, .accessoryRectangular, .accessoryInline,
    ])
  }
}

private struct StatusWidgetHost: View {
  @Environment(\.widgetFamily) private var family
  let entry: BoardEntry
  var body: some View {
    StatusWidgetView(entry: entry, family: family).containerBackground(.background, for: .widget)
  }
}
