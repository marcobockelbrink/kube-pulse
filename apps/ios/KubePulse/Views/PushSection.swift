import KubePulseKit
import SwiftUI
import UIKit

/// Abschnitt „Benachrichtigungen“ auf der Cluster-Seite (wie Android).
struct PushSection: View {
  @EnvironmentObject private var model: AppModel
  @Environment(\.openURL) private var openURL
  let id: UUID

  var body: some View {
    let state = model.pushState(of: id)
    if state != .unavailable {
      Section {
        switch state {
        case .unavailable: EmptyView()
        case .loading:
          HStack(spacing: 10) {
            ProgressView()
            Text("push.loading").foregroundStyle(.secondary)
          }
        case .disabled: Text("push.disabledHint").font(.footnote)
        case .agentTooOld: Text("push.agentTooOldHint").font(.footnote)
        case .failed:
          Text("push.failed").font(.footnote)
          Button("push.retry") { Task { await model.loadPush(id) } }
        case .ready(let s, let blocked):
          if blocked {
            Text("push.blocked").font(.footnote)
            Button("push.openSettings") {
              if let url = URL(string: UIApplication.openNotificationSettingsURLString) { openURL(url) }
            }
          }
          toggle("push.red", s, \.red)
          toggle("push.yellow", s, \.yellow)
          toggle("push.green", s, \.green)
          toggle("push.details", s, \.details).disabled(!s.anyOn)
        }
      } header: {
        Text("push.title")
      } footer: {
        if case .ready = state { Text("push.footer") }
      }
      .task { await model.loadPush(id) }
    }
  }

  private func toggle(_ key: LocalizedStringKey, _ s: PushSwitches, _ path: WritableKeyPath<PushSwitches, Bool>) -> some View {
    Toggle(key, isOn: Binding(
      get: { s[keyPath: path] },
      set: { on in
        var next = s
        next[keyPath: path] = on
        if !next.anyOn { next.details = false }
        Task { await model.setPush(next, for: id) }
      }))
  }
}

/// Voreinstellung für neue Cluster in den Einstellungen.
struct PushDefaultsSection: View {
  @EnvironmentObject private var model: AppModel

  var body: some View {
    Section {
      Toggle("push.red", isOn: $model.pushDefaults.red)
      Toggle("push.yellow", isOn: $model.pushDefaults.yellow)
      Toggle("push.green", isOn: $model.pushDefaults.green)
      Toggle("push.details", isOn: $model.pushDefaults.details)
    } header: {
      Text("settings.push.defaults")
    } footer: {
      Text("push.defaultsFooter")
    }
  }
}
