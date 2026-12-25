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
  /// Hält den Empfänger von WatchConnectivity (`WCSession` tut das nicht).
  var link: AnyObject?

  private weak var session: AppSession?
  private let publisher: WatchPublisher
  private let notices: any OpenNoticeCenter
  private let defaults: UserDefaults
  private var installed = false
  /// Kamen, als die Keychain noch nicht gelesen werden durfte (`keychainReady`); `publish` holt sie nach.
  private var needPending = false
  private var forgetPending = false
  private var changes: AnyCancellable?
  private var removals: AnyCancellable?
  private var demoEnds: AnyCancellable?
  /// Im Hintergrund zählen nur die eigenen Cluster, auch wenn die Demo noch offen ist.
  private var inBackground = false
  private var last: Task<Void, Never>?

  init(session: AppSession, publisher: WatchPublisher, notices: any OpenNoticeCenter) {
    self.session = session
    self.publisher = publisher
    self.notices = notices
    defaults = session.real.env.defaults
    deselected = Set((defaults.stringArray(forKey: Self.deselectedKey) ?? []).compactMap(UUID.init(uuidString:)))
    let real = session.real
    // Wie bei den Widgets: `@Published` meldet vor der Änderung; die Pause fasst Wechsel zusammen und liest danach.
    changes = session.$demo
      .map { ($0 ?? real).objectsForWatch }
      .switchToLatest()
      .debounce(for: .seconds(1), scheduler: RunLoop.main)
      .sink { [weak self] _ in self?.publish() }
    removals = Self.takeBack(real.$clusters.map { Set($0.map(\.id)) }, notices)
    // Mit der Demo gehen auch ihre Cluster.
    demoEnds = Self.takeBack(session.$demo.map { Set(($0?.clusters ?? []).map(\.id)) }, notices)
  }

  /// Verschwindet ein Cluster, verschwindet auch seine Mitteilung „ansehen“.
  private static func takeBack(_ ids: some Publisher<Set<UUID>, Never>, _ notices: any OpenNoticeCenter) -> AnyCancellable {
    ids.scan((old: Set<UUID>(), new: Set<UUID>())) { ($0.new, $1) }
      .sink { change in
        for id in change.old.subtracting(change.new) { Task { await notices.removeOpenNotice(for: id) } }
      }
  }

  /// Vor dem Stoppen der Verbindungen aufrufen. Läuft die Demo, bekommt die Uhr jetzt die eigenen Cluster: Sonst
  /// verdeckten Beispiele ein echtes Rot, solange niemand aufs iPhone sieht.
  func enteredBackground() {
    inBackground = true
    publish(force: true)
  }

  func enteredForeground() {
    guard inBackground else { return }
    inBackground = false
    if session?.isDemo == true { publish() }
  }

  /// Stand der Kopplung laut System.
  func linkChanged(paired: Bool, installed: Bool) {
    if isPaired != paired { isPaired = paired }
    let new = installed && !self.installed
    self.installed = installed
    if new {
      publish(force: true)
    } else if !installed {
      (needPending, forgetPending) = (false, true)
      publish()
    }
  }

  /// Eine andere Uhr ist jetzt aktiv: Sie kennt das zuletzt Gesendete nicht.
  @discardableResult
  func watchSwitched() -> Task<Void, Never> { received(.need) }

  @discardableResult
  func received(_ m: WatchMessage) -> Task<Void, Never> {
    guard let session else { return Task {} }
    let ready = session.real.keychainReady
    switch m {
    // Vor dem Lesen der Liste entfällt nur das Leeren; das nächste Paket bestätigt die Uhr wieder.
    case .ack(let seq, let epoch): if ready { return publisher.acknowledged(seq: seq, epoch: epoch) }
    case .need:
      guard ready else {
        needPending = true
        break
      }
      // Erst das zuletzt Gesendete, dann der aktuelle Stand: Er hat das letzte Wort, auch wenn eine Abwahl noch aussteht.
      let requested = publisher.requested(), current = publish()
      return Task {
        await requested.value
        await current.value
      }
    // Nur mit Rückfrage (`open`): Nachgereicht käme die Mitteilung zu spät, und die Uhr wüsste nichts davon.
    case .open: break
    }
    return Task {}
  }

  /// „Auf dem iPhone zeigen“: Mitteilung für einen bekannten Cluster. Öffnet von sich aus nichts.
  func open(_ id: UUID) async -> WatchOpenAnswer {
    guard let session else { return .failed }
    // Liste beim Start nicht lesbar (iPhone noch nicht entsperrt): einmal nachlesen.
    // Auch während der Demo die eigenen: Im Hintergrund zeigt die Uhr sie.
    func cluster() -> ClusterRecord? { session.shown.record(id) ?? session.real.record(id) }
    if cluster() == nil { session.real.readClustersForWatch() }
    guard cluster() != nil else { return .failed }
    guard await notices.canShow() else { return .off }
    // Inzwischen entfernt: Das Aufräumen (`takeBack`) lief schon und fände eine spätere Mitteilung nicht mehr.
    guard let name = cluster()?.config.name else { return .failed }
    do { try await notices.post(OpenNotice(clusterID: id, name: name)) } catch { return .failed }
    guard cluster() != nil else {
      await notices.removeOpenNotice(for: id)
      return .failed
    }
    return .shown
  }

  func select(_ id: UUID, _ on: Bool) {
    var ids = deselected
    if on { ids.remove(id) } else { ids.insert(id) }
    // Entfernte Cluster vergessen, aber nie anhand einer noch nicht gelesenen Liste: Sonst wären alle wieder gewählt.
    if let real = session?.real, real.keychainReady { ids.formIntersection(real.clusters.map(\.id)) }
    deselected = ids
    defaults.set(deselected.map(\.uuidString), forKey: Self.deselectedKey)
    publish()
  }

  /// Liest den Stand sofort (vor dem Hintergrund sind die Cluster noch verbunden) und sendet ihn der Reihe nach.
  @discardableResult
  func publish(force: Bool = false) -> Task<Void, Never> {
    guard let session, session.real.keychainReady else { return Task {} }
    if forgetPending {
      forgetPending = false
      publisher.forget()  // ab hier merkt sich der Publisher, ob es noch aussteht
    }
    guard installed else { return publisher.retryForget() }
    // Vor dem aktuellen Stand, der danach folgt.
    if needPending {
      needPending = false
      publisher.requested()
    }
    let demo = session.isDemo && !inBackground, model = demo ? session.shown : session.real, now = model.env.now()
    let clusters = model.clusters.filter { demo || !deselected.contains($0.id) }.map { model.watchCluster($0, now: now) }
    let relays = demo ? [:] : clusters.reduce(into: [UUID: String]()) { out, c in
      if model.sleepAvailable(c.id) { out[c.id] = model.pushRecords[c.id]?.clusterID }
    }
    let vault = model.env.push?.vault, publisher = publisher, before = last
    let task = Task { [weak self] in
      await before?.value
      var ready = clusters
      for i in ready.indices {
        guard let vault, let cid = relays[ready[i].id] else { continue }
        do {
          ready[i].relay = try await Self.access(cid, vault)
        } catch is SecureStorageError {
          return  // Keychain gerade nicht lesbar: Der nächste Wechsel versucht es neu.
        } catch {
          // Eintrag dauerhaft unlesbar: Dieser Cluster geht ohne Lesezugang, die anderen dürfen nicht hängen bleiben.
        }
      }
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
