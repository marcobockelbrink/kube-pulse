import KubePulseKit
import SwiftUI

struct SettingsView: View {
  @EnvironmentObject private var model: AppModel
  @Environment(\.dismiss) private var dismiss
  @Environment(\.isDemo) private var isDemo
  @EnvironmentObject private var session: AppSession
  @State private var removing: ClusterRecord?
  @State private var path: [UUID] = []
  @State private var showFeedback = false
  @State private var showWatch = false

  var body: some View {
    NavigationStack(path: $path) {
      Form {
        // In der Demo keine App-Sperre (das Demo-Modell hat sie aus).
        if !isDemo {
          Section {
            Toggle("settings.lock", isOn: Binding(
              get: { model.lockEnabled },
              set: { on in Task { await model.setLockEnabled(on) } }))
          } header: {
            Text("settings.security")
          } footer: {
            Text("settings.lockFooter")
          }
        }
        if !isDemo, model.env.push != nil { PushDefaultsSection() }
        if !isDemo, let watch = session.watch { WatchSettingsRow(feed: watch) { showWatch = true } }
        Section {
          if model.clusters.isEmpty {
            Text("settings.noClusters").foregroundStyle(.secondary)
          }
          ForEach(model.clusters) { c in
            NavigationLink(value: c.id) {
              VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: c.config.name)
                Text(verbatim: model.settingsInfo(c.id)?.access ?? "")
                  .font(.footnote)
                  .foregroundStyle(.secondary)
              }
            }
            .accessibilityIdentifier("kp.settings.cluster")
            .swipeActions {
              if !isDemo {
                Button("detail.remove", role: .destructive) { removing = c }
              }
            }
          }
        } header: {
          Text("settings.clusters")
        } footer: {
          if !isDemo { Text("settings.clustersFooter") }
        }
        Section {
          Button {
            showFeedback = true
          } label: {
            Label("settings.feedback", systemImage: "bubble.left.and.text.bubble.right")
          }
          // Demo auch neben eigenen Clustern: Sie läuft in einem eigenen Modell,
          // die echten Cluster bleiben unberührt (testStartDemoDoesNotTouchRealModel).
          if !isDemo {
            Button {
              model.showSettings = false
              session.startDemo()
            } label: {
              Label("demo.start", systemImage: "play.circle")
            }
            .accessibilityHint(Text("demo.startHint"))
          }
        } header: {
          Text("settings.help")
        }
        Section {
          Label("settings.readOnly", systemImage: "eye")
          Link(destination: SiteLinks.privacy()) { Label("settings.privacy", systemImage: "hand.raised") }
          Link(destination: SiteLinks.imprint()) { Label("settings.imprint", systemImage: "info.circle") }
          Link(destination: SiteLinks.github) {
            Label("settings.github", systemImage: "chevron.left.forwardslash.chevron.right")
          }
        } header: {
          Text("settings.about")
        } footer: {
          Text(verbatim: Self.versionLine)
            .font(.footnote)
            .foregroundStyle(.secondary)
            .frame(maxWidth: .infinity)
            .padding(.top, 24)
            .textSelection(.enabled)
            .contextMenu {
              Button("settings.copyVersion", systemImage: "doc.on.doc") {
                UIPasteboard.general.string = Self.versionLine
              }
            }
            .accessibilityLabel(Text(verbatim: Self.versionLine))
        }
      }
      .navigationDestination(for: UUID.self) { ClusterSettingsView(id: $0) }
      .navigationDestination(isPresented: $showFeedback) { FeedbackView() }
      .navigationDestination(isPresented: $showWatch) {
        if let watch = session.watch { WatchSettingsView(feed: watch) }
      }
      .navigationTitle("settings.title")
      .navigationBarTitleDisplayMode(.inline)
      .toolbar {
        ToolbarItem(placement: .confirmationAction) {
          Button("settings.done") { dismiss() }.accessibilityIdentifier("kp.settings.done")
        }
      }
      #if DEBUG
        .onAppear {
          let name = Demo.settings(arguments: ProcessInfo.processInfo.arguments)
          if name == "feedback" {
            showFeedback = true
          } else if let name, let r = model.clusters.first(where: { $0.config.name == name }) {
            path = [r.id]
          }
        }
      #endif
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

  static var versionLine: String { AppInfo.versionLine(info: Bundle.main.infoDictionary) }
}
