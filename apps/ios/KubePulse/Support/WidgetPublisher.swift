import Combine
import Foundation
import KubePulseKit
import WidgetKit

/// Hinterlegt den Stand der Cluster für die Widgets, solange die App läuft. Geschrieben wird bei jedem Wechsel
/// (Farbe, Name, Cluster dazu oder weg, Relay an oder aus), sonst höchstens alle `refreshAfter` und beim Gang in
/// den Hintergrund. Die Demo hat keinen (`AppEnvironment.widgets == nil`): Sie zeigt nie Beispiele als echt.
@MainActor final class WidgetPublisher {
  static let refreshAfter: TimeInterval = 5 * 60

  private let vault: WidgetVault
  private let now: @Sendable () -> Date
  private let reload: @MainActor () -> Void
  private var written: [WidgetEntry]?
  private var last: Task<Void, Never>?

  init(
    vault: WidgetVault, now: @escaping @Sendable () -> Date = { Date() },
    reload: @escaping @MainActor () -> Void = { WidgetCenter.shared.reloadAllTimelines() }
  ) {
    self.vault = vault
    self.now = now
    self.reload = reload
  }

  /// Stand eines Clusters, wie ihn die App gerade sicher kennt; `nil`: Sie weiß nichts Frisches (keine
  /// Verbindung, veraltet), dann behält das Widget die letzte Ablesung mit ihrer Zeit.
  static func reading(_ s: ClusterSummary) -> WidgetReading? {
    guard let at = s.receivedAt, !s.isStale else { return nil }
    switch s.display {
    case .updating: return WidgetReading(light: .updating, at: at)
    case .light(.grey): return nil
    case .light(let l): return WidgetReading(light: WidgetLight(l), at: at)
    }
  }

  /// `current`: alle Cluster der App, `reading` `nil` = nichts Neues. Vorgänge laufen strikt nacheinander.
  @discardableResult
  func update(_ current: [WidgetEntry], force: Bool = false) -> Task<Void, Never> {
    let before = last
    let task = Task {
      await before?.value
      await self.write(current, force: force)
    }
    last = task
    return task
  }

  private func write(_ current: [WidgetEntry], force: Bool) async {
    let old: [WidgetEntry]
    if let written {
      old = written
    } else {
      // Nicht lesbar (Gerät noch nie entsperrt): nichts überschreiben, der nächste Wechsel versucht es neu.
      guard let stored = try? await vault.entries() else { return }
      old = stored
    }
    let known = Dictionary(old.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
    let next = current.map { e in
      var e = e
      if e.reading == nil { e.reading = known[e.id]?.reading }
      return e
    }
    guard next != old, force || Self.matters(old, next) else { return }
    guard (try? await vault.put(next)) != nil else { return }
    written = next
    let kept = Set(next.compactMap(\.relayID))
    for gone in Set(old.compactMap(\.relayID)).subtracting(kept) { try? await vault.removeRelay(gone) }
    reload()
  }

  static func matters(_ old: [WidgetEntry], _ next: [WidgetEntry]) -> Bool {
    guard old.count == next.count else { return true }
    return zip(old, next).contains { a, b in
      if a.id != b.id || a.name != b.name || a.relayID != b.relayID || a.reading?.light != b.reading?.light { return true }
      guard let x = a.reading?.at, let y = b.reading?.at else { return false }
      return abs(y.timeIntervalSince(x)) >= refreshAfter
    }
  }
}

extension AppModel {
  /// Was die Widgets gerade über die Cluster wissen sollen.
  func widgetEntries(now: Date) -> [WidgetEntry] {
    clusters.map { c in
      WidgetEntry(
        id: c.id, name: c.config.name, relayID: sleepAvailable(c.id) ? pushRecords[c.id]?.clusterID : nil,
        reading: WidgetPublisher.reading(summary(of: c.id, now: now)))
    }
  }

  func publishWidgets(force: Bool = false) {
    guard let w = env.widgets, widgetsReadable else { return }
    w.update(widgetEntries(now: env.now()), force: force)
  }

  /// Angetipptes Widget (`kubepulse://cluster/<id>`): nur bekannte Cluster, sonst bleibt die App in der Übersicht.
  func openFromWidget(_ id: UUID) {
    guard clusters.contains(where: { $0.id == id }) else { return }
    showSettings = false
    openClusterRequest = id
  }
}

/// Adresse, mit der ein Widget eine Cluster-Seite öffnet. Sie öffnet nur, ändert nichts und liegt hinter der Sperre.
enum WidgetLink {
  static func clusterID(_ url: URL) -> UUID? {
    guard url.scheme?.lowercased() == "kubepulse", url.host()?.lowercased() == "cluster" else { return nil }
    let parts = url.pathComponents.filter { $0 != "/" }
    return parts.count == 1 ? UUID(uuidString: parts[0]) : nil
  }

  static func isWidget(_ url: URL) -> Bool {
    url.scheme?.lowercased() == "kubepulse" && url.host()?.lowercased() == "cluster"
  }
}
