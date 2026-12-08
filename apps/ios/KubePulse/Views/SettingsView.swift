import KubePulseKit
import SwiftUI

struct SettingsView: View {
  @EnvironmentObject private var model: AppModel
  @Environment(\.dismiss) private var dismiss
  @State private var removing: ClusterRecord?

  var body: some View {
    NavigationStack {
      Form {
        Section {
          Toggle("settings.lock", isOn: Binding(
            get: { model.lockEnabled },
            set: { on in Task { await model.setLockEnabled(on) } }))
        } footer: {
          Text("settings.lockFooter")
        }
        Section {
          if model.clusters.isEmpty {
            Text("settings.noClusters").foregroundStyle(.secondary)
          }
          ForEach(model.clusters) { c in
            VStack(alignment: .leading, spacing: 2) {
              Text(verbatim: c.config.name)
              Text(verbatim: c.config.issuer.host() ?? c.config.issuer.absoluteString)
                .font(.footnote)
                .foregroundStyle(.secondary)
            }
            .swipeActions {
              Button("detail.remove", role: .destructive) { removing = c }
            }
          }
        } header: {
          Text("settings.clusters")
        } footer: {
          Text("settings.clustersFooter")
        }
        Section {
          Label("settings.readOnly", systemImage: "eye")
          LabeledContent("settings.version", value: Self.version)
        }
      }
      .navigationTitle("settings.title")
      .navigationBarTitleDisplayMode(.inline)
      .toolbar {
        ToolbarItem(placement: .confirmationAction) {
          Button("settings.done") { dismiss() }
        }
      }
      .confirmationDialog(
        "detail.removeConfirm", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
        titleVisibility: .visible, presenting: removing
      ) { c in
        Button("detail.remove", role: .destructive) { Task { await model.remove(c.id) } }
      } message: { _ in
        Text("detail.removeMessage")
      }
    }
  }

  static var version: String {
    let info = Bundle.main.infoDictionary
    let v = info?["CFBundleShortVersionString"] as? String ?? "?"
    let b = info?["CFBundleVersion"] as? String ?? "?"
    return "\(v) (\(b))"
  }
}
