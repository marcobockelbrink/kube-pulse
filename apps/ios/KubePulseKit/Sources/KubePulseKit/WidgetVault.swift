import Foundation

/// Ein Cluster, wie ihn die App den Widgets hinterlegt.
public struct WidgetEntry: Codable, Equatable, Sendable, Identifiable {
  public var id: UUID
  public var name: String
  /// Kennung beim Relay; `nil`, solange die App für den Cluster nicht mit ihm spricht.
  public var relayID: String?
  public var reading: WidgetReading?

  public init(id: UUID, name: String, relayID: String?, reading: WidgetReading?) {
    self.id = id
    self.name = name
    self.relayID = relayID
    self.reading = reading
  }
}

/// Lässt Vorgänge aus mehreren Schritten im Prozess strikt nacheinander laufen (ein Actor allein gibt an jedem
/// `await` andere frei).
private actor Gate {
  private var busy = false
  private var waiting: [CheckedContinuation<Void, Never>] = []

  func enter() async {
    if !busy { busy = true; return }
    await withCheckedContinuation { waiting.append($0) }
  }

  func leave() {
    if waiting.isEmpty { busy = false } else { waiting.removeFirst().resume() }
  }
}

/// Daten der Widgets in der geteilten Keychain (App, Mitteilungsdienst, Widgets), also vom Löschen nach einer
/// Neuinstallation (`KeychainWipe`) erfasst. Jedes Konto hat genau eine Sorte Schreiber: `widget.clusters` nur
/// die App, `widget.relay.<cluster_id>` die Widgets, `widget.push.<cluster_id>` der Mitteilungsdienst.
public actor WidgetVault {
  static let clustersAccount = "widget.clusters"
  /// Für alle Instanzen im Prozess: Nur die Widget-Erweiterung schreibt Relay-Ablesungen, oft für mehrere Widgets zugleich.
  private static let relayWrites = Gate()
  private let store: any TokenStorage

  public init(store: any TokenStorage) { self.store = store }

  public func entries() async throws -> [WidgetEntry] {
    guard let d = try await store.load(account: Self.clustersAccount) else { return [] }
    return try JSONDecoder().decode([WidgetEntry].self, from: d)
  }

  public func put(_ entries: [WidgetEntry]) async throws {
    try await store.save(try JSONEncoder().encode(entries), account: Self.clustersAccount)
  }

  public func relayReading(_ relayID: String) async throws -> WidgetRelayReading? {
    guard PushNotice.isClusterID(relayID), let d = try await store.load(account: Self.relayAccount(relayID)) else { return nil }
    return try? JSONDecoder().decode(WidgetRelayReading.self, from: d)
  }

  /// Übernimmt eine Ablesung, wenn sie nicht älter ist als die vorhandene.
  public func put(_ r: WidgetRelayReading, relayID: String) async throws {
    guard PushNotice.isClusterID(relayID) else { return }
    await Self.relayWrites.enter()
    do { try await replace(r, relayID: relayID) } catch {
      await Self.relayWrites.leave()
      throw error
    }
    await Self.relayWrites.leave()
  }

  private func replace(_ r: WidgetRelayReading, relayID: String) async throws {
    let old = try await relayReading(relayID)
    if let old, old.at > r.at, old.at <= Date().addingTimeInterval(clockSkewToleranceSeconds) { return }
    try await store.save(try JSONEncoder().encode(r.keepingColor(of: old)), account: Self.relayAccount(relayID))
  }

  public func removeRelay(_ relayID: String) async throws {
    guard PushNotice.isClusterID(relayID) else { return }
    try await store.delete(account: Self.relayAccount(relayID))
    try await store.delete(account: Self.pushAccount(relayID))
  }

  /// Zu diesem Cluster kam eine Mitteilung: Das nächste Laden fragt den Relay auf jeden Fall. Die Farbe selbst
  /// wird nicht übernommen, denn eine Mitteilung kann verspätet ankommen und nennt ihre Zeit nicht.
  /// `false`: kein Cluster der Widgets.
  @discardableResult
  public func mark(pushFor relayID: String, at now: Date) async throws -> Bool {
    guard PushNotice.isClusterID(relayID), try await isKnown(relayID) else { return false }
    try await store.save(try JSONEncoder().encode(now), account: Self.pushAccount(relayID))
    return true
  }

  func pushed(_ relayID: String) async -> Date? {
    guard let d = try? await store.load(account: Self.pushAccount(relayID)) else { return nil }
    return try? JSONDecoder().decode(Date.self, from: d)
  }

  func isKnown(_ relayID: String) async throws -> Bool { try await entries().contains { $0.relayID == relayID } }

  private static func pushAccount(_ id: String) -> String { "widget.push." + id }
  private static func relayAccount(_ id: String) -> String { "widget.relay." + id }
}

/// Liest den Stand für ein Widget: Cluster-Liste der App, dazu je Cluster den Relay.
public struct WidgetLoader: Sendable {
  public typealias Fetch = @Sendable (PushClusterConfig, _ deviceID: String) async throws -> ClusterRelayState
  /// Mehrere Widgets laden kurz nacheinander: So lange reicht eine Ablesung.
  static let reuse: TimeInterval = 60

  let widgets: WidgetVault
  let push: PushVault
  let fetch: Fetch
  let now: @Sendable () -> Date
  let pause: @Sendable (Duration) async -> Void

  public init(
    store: any TokenStorage, fetch: @escaping Fetch, now: @escaping @Sendable () -> Date = { Date() },
    pause: @escaping @Sendable (Duration) async -> Void = { try? await Task.sleep(for: $0) }
  ) {
    self.pause = pause
    widgets = WidgetVault(store: store)
    push = PushVault(store: store)
    self.fetch = fetch
    self.now = now
  }

  /// Fehler je Cluster bleiben still: Dann gilt der letzte bekannte Stand, der von selbst veraltet.
  /// `chosen`: nur diese fragen den Relay. Wirft nur, wenn die Ablage nicht lesbar ist.
  public func load(chosen: Set<UUID>?) async throws -> [WidgetCluster] {
    let entries = try await widgets.entries().filter { chosen?.contains($0.id) ?? true }
    let device = entries.contains { $0.relayID != nil } ? try? await push.deviceID() : nil
    return await withTaskGroup(of: (Int, WidgetCluster).self) { group in
      for (i, e) in entries.enumerated() {
        group.addTask {
          (i, WidgetCluster(id: e.id, name: e.name, app: e.reading, relay: await reading(e, device: device)))
        }
      }
      var out: [(Int, WidgetCluster)] = []
      for await r in group { out.append(r) }
      return out.sorted { $0.0 < $1.0 }.map(\.1)
    }
  }

  private func reading(_ e: WidgetEntry, device: String?) async -> WidgetRelayReading? {
    guard let rid = e.relayID else { return nil }
    let known = try? await widgets.relayReading(rid)
    // Vor der Anfrage gestempelt: Was währenddessen geschrieben wird, ist jünger und gewinnt.
    let asked = now()
    if let known, (0..<Self.reuse).contains(asked.timeIntervalSince(known.at)) {
      let push = await widgets.pushed(rid)
      if push.map({ $0 < known.at }) ?? true { return known }
    }
    guard let device, let entry = try? await push.entry(clusterID: rid), entry.switches.anyOn else { return known }
    if let state = try? await fetch(entry.config, device) {
      // Inzwischen entfernt: nichts mehr ablegen.
      if (try? await widgets.isKnown(rid)) == true {
        try? await widgets.put(WidgetRelayReading(state: state, at: asked), relayID: rid)
      }
    } else {
      // Fragt ein anderes Widget gerade dasselbe, lehnt der Relay dieses hier ab: dessen Antwort abwarten.
      await pause(.seconds(1))
    }
    // Immer aus der Ablage: Ein anderes Widget kann inzwischen Jüngeres gelesen haben.
    return (try? await widgets.relayReading(rid)) ?? known
  }
}
