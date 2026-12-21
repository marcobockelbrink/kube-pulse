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
  @State private var renameStart: String?

  var body: some View {
    Group {
      if let record = model.record(id), let info = model.settingsInfo(id) {
        Form {
          Section {
            Button {
              renameStart = record.config.name
            } label: {
              LabeledContent("cluster.name") {
                HStack(spacing: 8) {
                  Text(verbatim: record.config.name)
                  // Grauer Stift zeigt, dass der Name änderbar ist; im Demo-Modus geht Umbenennen nicht.
                  if !isDemo {
                    Image(systemName: "pencil")
                      .foregroundStyle(.secondary)
                      .accessibilityHidden(true)
                  }
                }
              }
              // Die ganze Zeile ist antippbar, auch die leere Mitte zwischen „Name“ und dem Wert.
              .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(isDemo)
            .accessibilityIdentifier("kp.cluster.name")
            .accessibilityHint(isDemo ? Text(verbatim: "") : Text("cluster.renameAction"))
            if !isDemo, record.config.name != record.config.originalName {
              Button("cluster.restoreOriginalName") {
                Task {
                  do {
                    try await model.restoreOriginalName(id)
                  } catch is ClusterRenameError {
                    // Name ist schon vergeben: Blatt mit dem Originalnamen, der Hinweis nennt den anderen Cluster.
                    renameStart = record.config.originalName
                  } catch {
                    model.errorMessage = UserMessage.text(for: error)
                  }
                }
              }
              .accessibilityIdentifier("kp.cluster.restoreName")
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
            if AgentUpdate.showHint(agent: ClusterSummary(state: model.state(of: id), now: .now).pulse?.agentVersion,
                                    app: AgentUpdate.appVersion, isDemo: isDemo) {
              Link(destination: AgentUpdate.currentLink) {
                Label("cluster.agentUpdateHint", systemImage: "arrow.up.circle")
              }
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
          NodeSettingsSection(id: id)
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
        .task(id: id) {
          await model.loadSettingsDetails(id)
          await model.loadNodeSettings(id)
        }
      } else {
        Color.clear.onAppear { dismiss() }
      }
    }
    .navigationBarTitleDisplayMode(.inline)
    .sheet(isPresented: Binding(get: { renameStart != nil }, set: { if !$0 { renameStart = nil } })) {
      RenameClusterSheet(id: id, initial: renameStart ?? "")
    }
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

/// Blatt zum Umbenennen: prüft beim Tippen (leer, doppelt) und zeigt den Hinweis
/// direkt unter dem Feld; „Sichern“ geht erst mit gültigem Namen.
private struct RenameClusterSheet: View {
  @EnvironmentObject private var model: AppModel
  @Environment(\.dismiss) private var dismiss
  let id: UUID
  @State private var text: String
  @State private var saving = false

  init(id: UUID, initial: String) {
    self.id = id
    _text = State(initialValue: initial)
  }

  private var problem: ClusterRenameError? {
    do {
      _ = try ClusterRename.validate(newName: text, clusters: model.clusters.map(\.config), id: id)
      return nil
    } catch let error as ClusterRenameError {
      return error
    } catch {
      return nil
    }
  }

  var body: some View {
    NavigationStack {
      Form {
        Section {
          TextField("cluster.name", text: $text)
            .textInputAutocapitalization(.never)
            .autocorrectionDisabled()
            .submitLabel(.done)
            .onSubmit(save)
            .accessibilityIdentifier("kp.rename.field")
        } footer: {
          switch problem {
          case .empty:
            Text("cluster.renameEmpty").foregroundStyle(.red)
          case .duplicate(let other):
            Text(verbatim: L10n.format("cluster.renameDuplicate", other.addr)).foregroundStyle(.red)
          case nil:
            EmptyView()
          }
        }
      }
      .navigationTitle(Text("cluster.renameTitle"))
      .navigationBarTitleDisplayMode(.inline)
      .toolbar {
        ToolbarItem(placement: .cancellationAction) {
          Button("cluster.renameCancel") { dismiss() }
        }
        ToolbarItem(placement: .confirmationAction) {
          Button("cluster.renameSave", action: save).disabled(problem != nil || saving)
            .accessibilityIdentifier("kp.rename.save")
        }
      }
    }
    .presentationDetents([.medium])
  }

  private func save() {
    guard problem == nil, !saving else { return }
    saving = true
    Task {
      defer { saving = false }
      do {
        try await model.rename(id, to: text)
        dismiss()
      } catch is ClusterRenameError {
        // Inzwischen vergeben: Hinweis steht schon unter dem Feld.
      } catch {
        model.errorMessage = UserMessage.text(for: error)
        dismiss()
      }
    }
  }
}

/// Abschnitt „Nodes“: Anlaufzeit neuer Nodes (2–60 min) und Wartungsfrist gesperrter Nodes (5–240 min). Nur ein
/// Gerät mit Anmeldung (`editable`) darf sie ändern; sonst stehen die Werte gesperrt da. Beim älteren Agenten ohne
/// den Aufruf fehlt der Abschnitt.
struct NodeSettingsSection: View {
  @EnvironmentObject private var model: AppModel
  let id: UUID
  @State private var join = ClusterGrace.defaults.joinMinutes
  @State private var maintenance = ClusterGrace.defaults.maintenanceMinutes
  @State private var saving = false

  /// Schritte der Stepper: Anlaufzeit 1 min, Wartungsfrist 5 min (wie Android).
  static let joinStep = 1
  static let maintenanceStep = 5

  var body: some View {
    Group {
      if case .failed(let message)? = model.nodeSettings[id] {
        Section {
          Text(verbatim: message).foregroundStyle(.red)
        } header: {
          Text("nodes.title")
        }
      } else if case .ready(let grace, let note)? = model.nodeSettings[id] {
        Section {
          Stepper(value: $join, in: ClusterGrace.joinRange, step: Self.joinStep) {
            LabeledContent("nodes.join") { Text(verbatim: L10n.format("nodes.minutes %lld", join)) }
          }
          .disabled(!grace.editable)
          Stepper(value: $maintenance, in: ClusterGrace.maintenanceRange, step: Self.maintenanceStep) {
            LabeledContent("nodes.maintenance") { Text(verbatim: L10n.format("nodes.minutes %lld", maintenance)) }
          }
          .disabled(!grace.editable)
          if grace.editable, join != grace.joinMinutes || maintenance != grace.maintenanceMinutes {
            Button("nodes.save") {
              saving = true
              Task {
                await model.saveNodeSettings(id, joinMinutes: join, maintenanceMinutes: maintenance)
                saving = false
              }
            }
            .disabled(saving)
          }
        } header: {
          Text("nodes.title")
        } footer: {
          Text(verbatim: footer(grace, note, loadError: model.nodeSettingsLoadError[id]).joined(separator: "\n\n"))
        }
        .onChange(of: grace) { _, g in adopt(g) }
        .onAppear { adopt(grace) }
      }
    }
  }

  private func adopt(_ g: ClusterGrace) {
    join = g.joinMinutes
    maintenance = g.maintenanceMinutes
  }

  private func footer(_ g: ClusterGrace, _ note: AppModel.NodeSettingsNote?, loadError: String?) -> [String] {
    var lines: [String] = [L10n.string("nodes.footer")]
    if let loadError { lines.append(loadError) }
    if note == .changed { lines.append(L10n.string("nodes.changed")) }
    if !g.editable { lines.append(L10n.string("nodes.readOnly")) }
    if g.version > 0, !g.persisted { lines.append(L10n.string("nodes.notPersisted")) }
    return lines
  }
}
