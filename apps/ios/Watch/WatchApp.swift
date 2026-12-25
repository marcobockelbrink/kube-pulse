import KubePulseCore
import SwiftUI
import WatchKit
import WidgetKit

@main struct WatchApp: App {
  private let root = WatchRoot.make()
  @Environment(\.scenePhase) private var phase

  var body: some Scene {
    WindowGroup {
      if let root {
        ClusterListView(model: root.model, open: root.open)
          .task(id: phase) {
            guard phase == .active else { return }
            root.model.becameActive()
            while !Task.isCancelled {
              await root.model.refresh()
              try? await Task.sleep(for: .seconds(WatchStore.reuse))
            }
          }
      }
    }
    .backgroundTask(.watchConnectivity) { await root?.session?.drain() }
  }
}

@MainActor struct WatchRoot {
  let model: WatchModel
  /// `nil` in der Vorschau.
  var session: WatchSession?
  var open: UUID?

  /// `nil` im Test-Host: keine Keychain, keine Verbindung.
  static func make() -> WatchRoot? {
    if ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil { return nil }
    #if DEBUG
      if let demo = WatchDemo.root(arguments: ProcessInfo.processInfo.arguments) { return demo }
    #endif
    let session = WatchSession()
    let model = WatchModel(
      store: .live(.app), phone: session, defaults: .standard, now: { Date() },
      wipe: {
        // Ohne gültige Gruppe gibt es auch keine Ablage; `nil` träfe alle Gruppen.
        if let group = WatchKeychain.group { try KeychainWipe.wipe(accessGroup: group) }
      },
      reloadFace: { WidgetCenter.shared.reloadAllTimelines() })
    session.onPayload = {
      await model.received($0)
      // Neue Cluster gleich beim Relay nachfragen, aber nur, solange jemand hinsieht.
      if WKApplication.shared().applicationState == .active { Task { await model.refresh() } }
    }
    // Schon beim Start: Ein Paket des iPhones startet die App auch im Hintergrund.
    session.start()
    return WatchRoot(model: model, session: session)
  }
}
