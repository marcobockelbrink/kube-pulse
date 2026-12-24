import Combine
import Foundation
import KubePulseKit

/// Verbindet die Sitzung mit der Uhr: gleiche Auslöser wie bei den Widgets (`WidgetPublisher`), dazu Demo an oder aus
/// und die Auswahl der Seite „Uhr“. Ohne gekoppelte Uhr mit Uhr-App bleibt alles still.
@MainActor final class WatchFeed: ObservableObject {
  /// Gespeichert werden die **abgewählten** Cluster, damit später hinzugefügte von selbst dabei sind.
  static let deselectedKey = "watch.deselected"

  /// Eine Uhr ist gekoppelt (nur dann gibt es die Seite „Uhr“).
  @Published private(set) var isPaired = false
  @Published private(set) var deselected: Set<UUID>
  /// „Auf dem Handy zeigen“ für einen bekannten Cluster. Öffnet von sich aus nichts.
  var onOpen: ((UUID) -> Void)?
  /// Hält den Empfänger von WatchConnectivity (`WCSession` tut das nicht).
  var link: AnyObject?

  private weak var session: AppSession?
  private let publisher: WatchPublisher
  private let defaults: UserDefaults
  private var installed = false
  private var changes: AnyCancellable?
  private var last: Task<Void, Never>?

  init(session: AppSession, publisher: WatchPublisher) {
    self.session = session
    self.publisher = publisher
    defaults = session.real.env.defaults
    deselected = Set((defaults.stringArray(forKey: Self.deselectedKey) ?? []).compactMap(UUID.init(uuidString:)))
    let real = session.real
    // Wie bei den Widgets: `@Published` meldet vor der Änderung; die Pause fasst Wechsel zusammen und liest danach.
    changes = session.$demo
      .map { ($0 ?? real).objectsForWatch }
      .switchToLatest()
      .debounce(for: .seconds(1), scheduler: RunLoop.main)
      .sink { [weak self] _ in self?.publish() }
  }

  /// Stand der Kopplung laut System.
  func linkChanged(paired: Bool, installed: Bool) {
    if isPaired != paired { isPaired = paired }
    let new = installed && !self.installed
    self.installed = installed
    if new {
      publish(force: true)
    } else if !installed, session?.real.keychainReady == true {
      publisher.forget()
    }
  }

  /// Eine andere Uhr ist jetzt aktiv: Sie kennt das zuletzt Gesendete nicht.
  func watchSwitched() { received(.need) }

  func received(_ m: WatchMessage) {
    guard let session, session.real.keychainReady else { return }
    switch m {
    case .ack(let seq, let epoch): publisher.acknowledged(seq: seq, epoch: epoch)
    case .need: publisher.requested()
    case .open(let id): if session.shown.record(id) != nil { onOpen?(id) }
    }
  }

  func select(_ id: UUID, _ on: Bool) {
    if on { deselected.remove(id) } else { deselected.insert(id) }
    defaults.set(deselected.map(\.uuidString), forKey: Self.deselectedKey)
    publish()
  }

  /// Liest den Stand sofort (vor dem Hintergrund sind die Cluster noch verbunden) und sendet ihn der Reihe nach.
  @discardableResult
  func publish(force: Bool = false) -> Task<Void, Never> {
    guard installed, let session, session.real.keychainReady else { return Task {} }
    let model = session.shown, demo = session.isDemo, now = model.env.now()
    let clusters = model.clusters.filter { demo || !deselected.contains($0.id) }.map { model.watchCluster($0, now: now) }
    let relays = demo ? [:] : clusters.reduce(into: [UUID: String]()) { out, c in
      if model.sleepAvailable(c.id) { out[c.id] = model.pushRecords[c.id]?.clusterID }
    }
    let vault = model.env.push?.vault, publisher = publisher, before = last
    let task = Task { [weak self] in
      await before?.value
      var ready = clusters
      do {
        for i in ready.indices {
          if let vault, let cid = relays[ready[i].id] { ready[i].relay = try await Self.access(cid, vault) }
        }
      } catch { return }  // Keychain gerade nicht lesbar: Der nächste Wechsel versucht es neu.
      // Uhr-App inzwischen weg: nichts mehr aufheben (`forget`).
      guard self?.installed == true else { return }
      await publisher.update(ready, demo: demo, force: force).value
    }
    last = task
    return task
  }

  /// Lesezugang für die Uhr. Aus dem Push-Eintrag geht nur der abgeleitete Schlüssel hinaus.
  private static func access(_ clusterID: String, _ vault: PushVault) async throws -> WatchRelayAccess? {
    guard let entry = try await vault.entry(clusterID: clusterID), entry.switches.anyOn else { return nil }
    let device = try await vault.deviceID()
    return WatchRelayAccess(
      url: entry.config.relayURL, clusterID: clusterID, deviceID: device,
      readKey: stateReadKey(subscribeKey: entry.config.subscribeKey, deviceID: device))
  }
}

extension AppModel {
  /// Meldet jeden Wechsel, der für die Uhr zählen kann.
  fileprivate var objectsForWatch: AnyPublisher<Void, Never> {
    Publishers.CombineLatest3($clusters, $states, $pushRecords).map { _ in }.eraseToAnyPublisher()
  }

  /// Ein Cluster für die Uhr, noch ohne Lesezugang. Farbe und Fehler stammen aus derselben Ablesung.
  fileprivate func watchCluster(_ r: ClusterRecord, now: Date) -> WatchCluster {
    let s = summary(of: r.id, now: now)
    let reading = WidgetPublisher.reading(s)
    let faults = reading == nil ? (shown: [], more: 0) : WatchPublisher.faults(s)
    let update = s.isUpdating ? s.update.flatMap { $0.total > 0 ? $0 : nil } : nil
    return WatchCluster(
      id: r.id, name: r.config.name, reading: reading, faults: faults.shown, moreFaults: faults.more, faultsAt: reading?.at,
      updateText: update.map { L10n.format("watch.updateNodes %lld %lld", $0.done, $0.total) }, relay: nil)
  }
}
