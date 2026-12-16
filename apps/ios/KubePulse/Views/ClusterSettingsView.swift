import KubePulseKit
import SwiftUI

/// Unterseite eines Clusters im Einstellungsblatt: Name, Zugang (Anmeldedienst bzw.
/// „Per Einladung als …“ mit Geräte-Kennung), Zertifikat, Agent-Version,
/// Benachrichtigungen und „Cluster entfernen“.
struct ClusterSettingsView: View {
  @EnvironmentObject private var model: AppModel
  @Environment(\.dismiss) private var dismiss
  @Environment(\.isDemo) private var isDemo
  let id: UUID
  @State private var confirmRemove = false
  @State private var showRename = false
  @State private var renameText = ""
  @State private var renameError: ClusterRenameError?

  var body: some View {
    Group {
      if let record = model.record(id), let info = model.settingsInfo(id) {
        Form {
          Section {
            Button {
              renameText = record.config.name
              renameError = nil
              showRename = true
            } label: {
              LabeledContent("cluster.name") { Text(verbatim: record.config.name) }
            }
            .buttonStyle(.plain)
            if record.config.name != record.config.originalName {
              Button("cluster.restoreOriginalName") {
                try? model.restoreOriginalName(id)
              }
            }
            LabeledContent(record.config.isInvite ? "cluster.access" : "cluster.issuer") { Text(verbatim: info.access) }
            if let device = info.deviceID {
              // Nur die ersten 8 Zeichen (so nennt sie auch `kubepulse invite list`).
              LabeledContent("cluster.deviceID") { Text(verbatim: device).monospaced() }
            }
            LabeledContent("cluster.certificateExpiry") {
              Text(verbatim: info.certificateExpiry.formatted(date: .abbreviated, time: .omitted))
            }
            LabeledContent("cluster.agentVersion") {
              Text(verbatim: AgentVersionText.display(
                ClusterSummary(state: model.state(of: id), now: .now).pulse?.agentVersion))
            }
          }
          if let serial = info.serial {
            Section {
              LabeledContent("cluster.serial") {
                Text(verbatim: serial).monospaced().textSelection(.enabled)
              }
            } footer: {
              Text("cluster.serialFooter")
            }
          }
          if !isDemo {
            PushSection(id: id)
            SleepSection(id: id)
          }
          // Die Demo hat nichts zu entfernen.
          if !isDemo {
            Section {
              Button("cluster.remove", role: .destructive) { confirmRemove = true }
                .disabled(model.busy != nil)
            }
          }
        }
        .navigationTitle(Text(verbatim: record.config.name))
        .task(id: id) { await model.loadSettingsDetails(id) }
      } else {
        Color.clear.onAppear { dismiss() }
      }
    }
    .navigationBarTitleDisplayMode(.inline)
    .alert("cluster.renameTitle", isPresented: $showRename, actions: {
      TextField("cluster.name", text: $renameText)
      Button("cluster.renameSave") {
        do {
          try model.rename(id, to: renameText)
          showRename = false
        } catch let error as ClusterRenameError {
          renameError = error
        } catch {
          model.errorMessage = UserMessage.text(for: error)
        }
      }
      Button("cluster.renameCancel", role: .cancel) { showRename = false }
    }, message: {
      if let renameError {
        switch renameError {
        case .empty:
          Text("cluster.renameEmpty")
        case .duplicate(let other):
          Text(L10n.format("cluster.renameDuplicate %@", other.addr))
        }
      }
    })
    .confirmationDialog("detail.removeConfirm", isPresented: $confirmRemove, titleVisibility: .visible) {
      Button("detail.remove", role: .destructive) {
        // Schließen übernimmt der Zweig ohne Datensatz oben (einmal, nicht doppelt).
        Task { await model.remove(id) }
      }
    } message: {
      Text("detail.removeMessage")
    }
  }
}
