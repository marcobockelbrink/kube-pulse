import KubePulseCore
import SwiftUI

/// Ein Cluster: Farbe, Stand und was kaputt ist.
struct ClusterView: View {
  let model: WatchModel
  let id: UUID

  var body: some View {
    TimelineView(.everyMinute) { context in
      if let (cluster, widget) = model.content?.clusters.first(where: { $0.0.id == id }) {
        let now = max(context.date, Date())
        ScrollView { page(cluster, ClusterFacts(cluster, widget, now: now), now: now).padding(.horizontal, 4) }
      }
    }
  }

  private func page(_ c: WatchCluster, _ f: ClusterFacts, now: Date) -> some View {
    let style = WidgetStyle(f.status.light)
    return VStack(alignment: .leading, spacing: 8) {
      if model.content?.source == .demo { DemoBanner() }
      // Der Name steht im Inhalt: Die Titelzeile neben der Uhrzeit schneidet lange Namen ab.
      Text(verbatim: c.name).font(.title3.weight(.semibold)).privacySensitive().accessibilityAddTraits(.isHeader)
      Label { Text(verbatim: WidgetText.light(f.status.light)) } icon: { Image(systemName: style.symbol).foregroundStyle(style.color) }
        .font(.headline)
      Text(verbatim: summary(f, now: now)).font(.footnote).foregroundStyle(.secondary)
      if let update = f.update { Text(verbatim: update) }
      if let details = f.details() { Text(verbatim: details) }
      ForEach(Array(f.faults.enumerated()), id: \.offset) { _, fault in
        VStack(alignment: .leading, spacing: 0) {
          Text(verbatim: fault.subject).font(.headline)
          Text(verbatim: fault.text).font(.footnote).foregroundStyle(.secondary)
        }
        .privacySensitive()
        .accessibilityElement(children: .combine)
      }
      if f.more > 0 {
        Text(verbatim: WidgetText.format("widget.more %lld", f.more)).font(.footnote).foregroundStyle(.secondary)
      }
      // Hier kommt „Auf dem Handy zeigen“ hin.
    }
    .frame(maxWidth: .infinity, alignment: .leading)
  }

  /// „3 Fehler · Stand 22:41“.
  private func summary(_ f: ClusterFacts, now: Date) -> String {
    [f.count > 0 ? WatchText.faults(f.count) : nil, WidgetText.stand(f.status.at, now: now)]
      .compactMap { $0 }.joined(separator: " · ")
  }
}
