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
    // Solange die Seite offen ist, bietet das iPhone in der Nähe denselben Cluster per Handoff an. Der Rückruf kommt
    // nicht sicher auf dem Hauptthread, daher `@Sendable`.
    .userActivity(WatchHandoff.activityType) { @Sendable [id] in WatchHandoff.fill($0, clusterID: id) }
  }

  private func page(_ c: WatchCluster, _ f: ClusterFacts, now: Date) -> some View {
    let style = WidgetStyle(f.status.light)
    return VStack(alignment: .leading, spacing: 8) {
      if model.content?.source == .demo { DemoBanner() }
      // Der Name steht im Inhalt: Die Titelzeile neben der Uhrzeit schneidet lange Namen ab.
      Text(verbatim: c.name).font(.title3.weight(.semibold)).privacySensitive().accessibilityAddTraits(.isHeader)
      Label { Text(verbatim: WidgetText.light(f.status.light)) } icon: { Image(systemName: style.symbol).foregroundStyle(style.color) }
        .font(.headline)
      Text(verbatim: f.summary(now: now)).font(.footnote).foregroundStyle(.secondary)
      if let update = f.update { Text(verbatim: update) }
      if let details = f.details() { Text(verbatim: details) }
      if let seen = f.seen() { Text(verbatim: seen).font(.footnote).foregroundStyle(.secondary) }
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
      ShowOnPhone(model: model, id: id).padding(.top, 4)
    }
    .frame(maxWidth: .infinity, alignment: .leading)
  }
}

/// „Auf dem iPhone zeigen“ und was daraus wurde.
private struct ShowOnPhone: View {
  let model: WatchModel
  let id: UUID
  @State private var asking = false
  @State private var result: OpenResult?
  @Environment(\.dynamicTypeSize) private var typeSize

  var body: some View {
    VStack(alignment: .leading, spacing: 4) {
      Button {
        (asking, result) = (true, nil)
        Task {
          let r = await model.open(id)
          (result, asking) = (r, false)
          AccessibilityNotification.Announcement(r.text()).post()
        }
      } label: {
        Group {
          let title = Text(verbatim: WatchText.string("watch.open"))
          // Bei sehr großer Schrift braucht der Text den ganzen Platz, sonst wird „zeigen“ getrennt.
          if typeSize.isAccessibilitySize {
            title.multilineTextAlignment(.center)
          } else {
            Label { title } icon: { Image(systemName: "iphone") }
          }
        }
        .frame(maxWidth: .infinity)
      }
      .disabled(asking)
      if let result { Text(verbatim: result.text()).font(.footnote).foregroundStyle(.secondary) }
    }
  }
}
