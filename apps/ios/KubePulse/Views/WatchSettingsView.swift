import KubePulseKit
import SwiftUI

/// Zeile „Uhr“ in den Einstellungen; nur da, wenn eine Uhr gekoppelt ist.
struct WatchSettingsRow: View {
  @ObservedObject var feed: WatchFeed
  let open: () -> Void

  var body: some View {
    if feed.isPaired {
      Section {
        Button(action: open) { Label("watch.title", systemImage: "applewatch") }
          .accessibilityIdentifier("kp.settings.watch")
      }
    }
  }
}

/// Seite „Uhr“: welche Cluster auf die Apple Watch kommen. Sie ändert keine Schalter des iPhones.
struct WatchSettingsView: View {
  @EnvironmentObject private var model: AppModel
  @ObservedObject var feed: WatchFeed

  var body: some View {
    Form {
      Section {
        if model.clusters.isEmpty {
          Text("settings.noClusters").foregroundStyle(.secondary)
        }
        ForEach(model.clusters) { c in
          Toggle(isOn: Binding(get: { !feed.deselected.contains(c.id) }, set: { feed.select(c.id, $0) })) {
            VStack(alignment: .leading, spacing: 2) {
              Text(verbatim: c.config.name)
              if !model.sleepAvailable(c.id) {
                Text("watch.phoneOnly").font(.footnote).foregroundStyle(.secondary)
              }
            }
          }
          .accessibilityIdentifier("kp.watch.cluster")
        }
      } header: {
        Text("watch.clusters")
      } footer: {
        Text("watch.clustersFooter")
      }
      Section {
        Text("watch.notificationsText")
      } header: {
        Text("watch.notifications")
      }
      Section {
        Text("watch.faceText")
      } header: {
        Text("watch.face")
      }
    }
    .navigationTitle("watch.title")
    .navigationBarTitleDisplayMode(.inline)
  }
}
