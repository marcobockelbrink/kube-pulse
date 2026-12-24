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
          // Details gibt es nur zu Rot, Gelb, Grün und Sicherheitslücken.
          toggle("push.details", s, \.details).disabled(!s.hasDetails)
          // Ältere, selbst betriebene Relays kennen den Schalter nicht.
          if model.silenceSupported(id) { toggle("push.unreachable", s, \.unreachable) }
          // Älterer Relay ohne Hinweise: Auswahl gesperrt (die App fragt täglich neu), Grund im Fußtext.
          CVEThresholdPicker(threshold: Binding(
            get: { s.cveMin },
            set: { t in
              var next = s
              next.cveMin = t
              if !next.hasDetails { next.details = false }
              Task { await model.setPush(next, for: id) }
            }))
            .disabled(!model.noticesSupported(id))
          // Relay, der nur `cve` kennt: Auswahl gesperrt (die App fragt täglich neu), Grund im Fußtext.
          CertThresholdPicker(threshold: Binding(
            get: { s.certMin },
            set: { t in
              var next = s
              next.certMin = t
              if !next.hasDetails { next.details = false }
              Task { await model.setPush(next, for: id) }
            }))
            .disabled(!model.certNoticesSupported(id))
          // Relay ohne `node`: Schalter gesperrt (die App fragt täglich neu), Grund im Fußtext.
          toggle("push.node", s, \.nodeLost).disabled(!model.nodeNoticesSupported(id))
          // Relay ohne `support`: ebenso.
          toggle("push.support", s, \.supportEnd).disabled(!model.supportNoticesSupported(id))
        }
      } header: {
        Text("push.title")
      } footer: {
        if case .ready = state {
          let parts = ["push.footer"] + (model.silenceSupported(id) ? ["push.unreachableFooter"] : [])
            + [model.noticesSupported(id) ? "push.cveFooter" : "push.cveUnsupported"]
            + (model.certNoticesSupported(id) ? [] : ["push.certUnsupported"])
            + ["push.nodeFooter"] + (model.nodeNoticesSupported(id) ? [] : ["push.nodeUnsupported"])
            + ["push.supportFooter"] + (model.supportNoticesSupported(id) ? [] : ["push.supportUnsupported"])
          Text(verbatim: parts.map { L10n.string($0) }.joined(separator: "\n\n"))
        }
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
        if !next.hasDetails { next.details = false }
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
      Toggle("push.unreachable", isOn: $model.pushDefaults.unreachable)
      CVEThresholdPicker(threshold: $model.pushDefaults.cveMin)
      CertThresholdPicker(threshold: $model.pushDefaults.certMin)
      Toggle("push.node", isOn: $model.pushDefaults.nodeLost)
      Toggle("push.support", isOn: $model.pushDefaults.supportEnd)
    } header: {
      Text("settings.push.defaults")
    } footer: {
      Text("push.defaultsFooter")
    }
  }
}

/// Auswahl „Sicherheitslücken: aus / ab mittel / ab hoch / ab kritisch“.
struct CVEThresholdPicker: View {
  @Binding var threshold: CVEThreshold

  var body: some View {
    Picker("push.cve", selection: $threshold) {
      ForEach(CVEThreshold.allCases, id: \.self) { t in
        Text(LocalizedStringKey(CVEText.thresholdKey(t))).tag(t)
      }
    }
  }
}

/// Auswahl „Zertifikate: aus / alle Stufen (ab 30 Tagen) / nur 7 Tage und kürzer“.
struct CertThresholdPicker: View {
  @Binding var threshold: CertThreshold

  var body: some View {
    Picker("push.cert", selection: $threshold) {
      ForEach(CertThreshold.allCases, id: \.self) { t in
        Text(LocalizedStringKey(CertText.thresholdKey(t))).tag(t)
      }
    }
  }
}
