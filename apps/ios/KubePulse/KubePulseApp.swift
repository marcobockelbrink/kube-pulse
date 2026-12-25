import KubePulseKit
import SwiftUI

@main
struct KubePulseApp: App {
  @UIApplicationDelegateAdaptor(PushAppDelegate.self) private var pushDelegate
  @State private var boot = Boot.make()

  var body: some Scene {
    WindowGroup {
      switch boot {
      case .ready(let session): SessionRootView(session: session).onAppear { pushDelegate.attach(session) }
      case .failed(let error): ConfigErrorView(error: error)
      case .testHost: Color.clear
      }
    }
  }
}

/// Start der App: echte Abhängigkeiten, im Test-Host nichts, in Debug-Builds
/// optional die Vorschau (`-KPDemo <szenario>`). Die Demo hängt an der Sitzung.
enum Boot {
  case ready(AppSession)
  case failed(AppConfigError)
  case testHost

  @MainActor static func make() -> Boot {
    // Unit-Tests laufen in der App als Host: keine Keychain, keine Verbindungen.
    if ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil { return .testHost }
    #if DEBUG
      if let demo = Demo.model(arguments: ProcessInfo.processInfo.arguments) { return .ready(AppSession(real: demo)) }
    #endif
    do {
      let session = AppSession(real: AppModel(environment: try AppEnvironment.production()))
      WatchLink.connect(session)
      return .ready(session)
    } catch let e as AppConfigError {
      return .failed(e)
    } catch {
      return .failed(.storage)
    }
  }
}

struct RootView: View {
  @ObservedObject var model: AppModel
  @EnvironmentObject private var session: AppSession
  @Environment(\.scenePhase) private var phase
  @State private var path: [UUID] = []

  var body: some View {
    NavigationStack(path: $path) {
      OverviewView(path: $path)
        .navigationDestination(for: UUID.self) { id in ClusterDetailView(id: id) }
    }
    .tint(Theme.accent)
    .lockCover()
    .environmentObject(model)
    .onOpenURL { url in
      // Nur Einrichtungs-Links; die OIDC-Rückkehr nimmt ASWebAuthenticationSession selbst an.
      guard url.scheme?.lowercased() == "kubepulse" else { return }
      if WidgetLink.isWidget(url) {
        if let id = WidgetLink.clusterID(url) { session.openFromWidget(id) }
        return
      }
      path = []
      session.handle(url: url)
    }
    .onContinueUserActivity(WatchHandoff.activityType) { activity in
      // Handoff von der Uhr: wie der Link der Widgets, nur bekannte Cluster.
      if let id = WatchHandoff.clusterID(activity) { session.openFromWatch(id) }
    }
    .onChange(of: model.openClusterRequest, initial: true) { _, id in
      // Angetippte Mitteilung: direkt auf die Cluster-Seite.
      guard let id else { return }
      path = [id]
      model.openClusterRequest = nil
    }
    .onChange(of: phase, initial: true) { _, p in
      switch p {
      case .active: session.sceneBecameActive()
      case .background: session.sceneEnteredBackground()
      default: break
      }
    }
    #if DEBUG
      .onAppear {
        if let name = Demo.openCluster(arguments: ProcessInfo.processInfo.arguments),
          let r = model.clusters.first(where: { $0.config.name == name })
        {
          path = [r.id]
        }
        if Demo.settings(arguments: ProcessInfo.processInfo.arguments) != nil { model.showSettings = true }
      }
    #endif
  }
}

/// Fehlermeldung als Alert; `enabled` verhindert doppelte Alerts, solange ein Blatt offen ist.
struct ErrorAlert: ViewModifier {
  @EnvironmentObject private var model: AppModel
  let enabled: Bool

  func body(content: Content) -> some View {
    content.alert(
      "error.title",
      isPresented: Binding(get: { enabled && model.errorMessage != nil }, set: { if !$0 { model.errorMessage = nil } })
    ) {
      Button("error.ok", role: .cancel) { model.errorMessage = nil }
    } message: {
      Text(verbatim: model.errorMessage ?? "")
    }
  }
}

extension View {
  func errorAlert(enabled: Bool = true) -> some View { modifier(ErrorAlert(enabled: enabled)) }
}

struct ConfigErrorView: View {
  let error: AppConfigError
  var body: some View {
    VStack(spacing: 16) {
      Image(systemName: "exclamationmark.octagon")
        .font(.system(size: 48))
        .foregroundStyle(LightStyle(.red).dot)
      Text("config.title").font(.title2.weight(.bold))
      Text(error == .keychainAccessGroup ? "config.keychain" : "config.storage")
        .multilineTextAlignment(.center)
        .foregroundStyle(Theme.secondary)
    }
    .padding(32)
    .frame(maxWidth: .infinity, maxHeight: .infinity)
    .background(Theme.background.ignoresSafeArea())
  }
}
