import KubePulseCore
import SwiftUI

/// Startseite: gewählte Cluster, der schlimmste zuerst.
struct ClusterListView: View {
  let model: WatchModel
  @State private var path: [UUID]

  init(model: WatchModel, open: UUID? = nil) {
    self.model = model
    _path = State(initialValue: open.map { [$0] } ?? [])
  }

  var body: some View {
    NavigationStack(path: $path) {
      // Jede Minute neu gerechnet: Ein alter Stand wird auch ohne neue Daten grau.
      TimelineView(.everyMinute) { context in
        content(now: max(context.date, Date()))
      }
      .navigationTitle(Text(verbatim: "Kube Pulse"))
      .navigationDestination(for: UUID.self) { ClusterView(model: model, id: $0) }
    }
    .onChange(of: model.content?.clusters.map(\.0.id)) { _, ids in
      // Entfernter Cluster: seine Seite schließen.
      path.removeAll { !(ids ?? []).contains($0) }
    }
  }

  @ViewBuilder private func content(now: Date) -> some View {
    switch model.content?.source {
    case nil: ProgressView()
    case .unreadable?: WatchHint(symbol: "lock.fill", text: WidgetText.string("widget.locked"))
    case .nothing?: WatchHint(symbol: "iphone", text: WatchText.string("watch.empty"))
    case .phone?, .demo?:
      if let clusters = model.content?.clusters, !clusters.isEmpty {
        list(clusters, now: now)
      } else {
        WatchHint(symbol: "iphone", text: WatchText.string("watch.empty"))
      }
    }
  }

  private func list(_ clusters: [(WatchCluster, WidgetCluster)], now: Date) -> some View {
    let board = WidgetBoard(clusters.map(\.1), chosen: nil, at: now)
    let facts = Dictionary(clusters.map { ($0.0.id, ClusterFacts($0.0, $0.1, now: now)) }, uniquingKeysWith: { a, _ in a })
    return List {
      if model.content?.source == .demo { DemoBanner().listRowBackground(Color.clear) }
      ForEach(board.rows) { r in
        if let f = facts[r.id] {
          NavigationLink(value: r.id) { ClusterRow(name: r.name, facts: f) }
        }
      }
      Text(verbatim: WidgetText.stand(board.stand, now: now))
        .font(.footnote).foregroundStyle(.secondary)
        .frame(maxWidth: .infinity)
        .listRowBackground(Color.clear)
    }
  }
}

private struct ClusterRow: View {
  let name: String
  let facts: ClusterFacts

  /// Grün sagt „ok“, bekannte Fehler ihre Zahl (wenn sie so alt ist wie die Farbe); alles andere steht als Wort unter dem Namen.
  private var trailing: String? {
    facts.status.light == .green ? WatchText.string("watch.ok") : facts.listed > 0 ? "\(facts.listed)" : nil
  }

  var body: some View {
    let style = WidgetStyle(facts.status.light)
    HStack(spacing: 8) {
      Image(systemName: style.symbol).foregroundStyle(style.color)
      VStack(alignment: .leading, spacing: 0) {
        Text(verbatim: name).font(.headline).privacySensitive()
        if trailing == nil {
          Text(verbatim: WidgetText.light(facts.status.light)).font(.footnote).foregroundStyle(.secondary)
        }
      }
      Spacer(minLength: 4)
      if let trailing { Text(verbatim: trailing).monospacedDigit().foregroundStyle(.secondary).fixedSize() }
    }
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: facts.spoken(name: name)))
  }
}

struct DemoBanner: View {
  var body: some View {
    Text(verbatim: WatchText.string("watch.demo"))
      .font(.footnote.weight(.semibold)).foregroundStyle(Color(.sRGB, red: 0.78, green: 0.82, blue: 1))
      .padding(.horizontal, 10).padding(.vertical, 2)
      .background(Color(.sRGB, red: 0.12, green: 0.11, blue: 0.29), in: Capsule())
      .frame(maxWidth: .infinity)
  }
}

struct WatchHint: View {
  let symbol: String
  let text: String

  var body: some View {
    ScrollView {
      VStack(spacing: 8) {
        Image(systemName: symbol).font(.title2).foregroundStyle(.secondary).accessibilityHidden(true)
        Text(verbatim: text).font(.headline).multilineTextAlignment(.center)
      }
      .frame(maxWidth: .infinity).padding(.vertical).scenePadding(.horizontal)
    }
  }
}
