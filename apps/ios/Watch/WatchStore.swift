import CryptoKit
import Foundation
import KubePulseCore

/// Was die Uhr zeigt, samt Herkunft.
struct WatchContent: Sendable {
  enum Source: Sendable {
    /// Keychain nicht lesbar (Uhr seit dem Neustart noch nicht entsperrt).
    case unreadable
    /// Noch nie ein Paket bekommen.
    case nothing
    case phone
    /// Beispiele vom iPhone; nie auf dem Zifferblatt zeigen.
    case demo
  }
  var source: Source
  var clusters: [(WatchCluster, WidgetCluster)] = []
}

enum WatchStoreError: Error { case unknownVersion }

/// Lässt Vorgänge aus mehreren Schritten im Prozess strikt nacheinander laufen (wie bei `WidgetVault`).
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

/// Ablage der Uhr in ihrer Keychain, geteilt zwischen App und Zifferblatt (eigener Prozess).
///
/// Jedes Konto beschreibt genau ein Prozess: `watch.payload` (letztes Paket vom iPhone) nur die App,
/// `watch.relay.app` und `watch.relay.face` (Antworten des Relays) je der genannte. Gelesen werden immer beide
/// Antworten, die jüngere gilt. Lesen und Schreiben sind über Prozesse hinweg nicht in einem Schritt möglich.
/// Darum beschreibt die App das Konto des Zifferblatts nie und löscht es nur, wenn kein Cluster mehr übrig ist oder es
/// zu einer alten `epoch` gehört. Einträge entfernter Cluster zählen sofort nicht mehr; das Zifferblatt löscht sie bei
/// seinem nächsten Laden (gewünscht alle 20 min; liegt es auf keinem Zifferblatt mehr, erst mit dem letzten Cluster).
/// Bis dahin stehen dort Kennung, Farbe, Schlafzeit, Zeiten und ein Hash des Zugangs, nie Namen, Texte oder Schlüssel.
actor WatchStore {
  typealias Fetch = @Sendable (WatchRelayAccess) async throws -> ClusterRelayState
  enum Writer: String, Sendable, CaseIterable { case app, face }

  /// So lange reicht eine Abfrage, auch eine gescheiterte.
  static let reuse: TimeInterval = 60
  /// So lange fragt die Uhr nach einem 401 nicht mehr (älterer Relay, neuer Schlüssel des Agenten).
  static let deniedFor: TimeInterval = 3600
  /// Pause nach einem 429: so lange, wie der Relay sagt, in diesen Grenzen; ohne Angabe `pauseDefault`.
  static let pauseLimits: ClosedRange<TimeInterval> = 60...3600
  static let pauseDefault: TimeInterval = 600
  private static let payloadAccount = "watch.payload"
  private static let gate = Gate()

  /// Letzte Abfrage eines Clusters. Ohne Namen, Texte und Schlüssel.
  private struct Note: Codable, Equatable {
    /// Zugang, zu dem sie gehört (`tag`): Mit neuem Schlüssel oder neuem Relay zählt nur noch `healthyAt`.
    var tag: String
    var asked: Date
    var reading: WidgetRelayReading?
    /// Jüngste Meldung mit Grün oder Blau: Fehlertexte von davor sind erledigt, auch wenn es danach wieder gelb wird.
    var healthyAt: Date?
    var deniedAt: Date?
    var pausedUntil: Date?
  }

  private struct Notes: Codable, Equatable {
    var epoch: UUID
    var byCluster: [UUID: Note]
  }

  private enum Outcome { case state(ClusterRelayState), denied, limited(TimeInterval), failed }

  private let store: any TokenStorage
  private let fetch: Fetch
  private let now: @Sendable () -> Date
  private let writer: Writer
  /// Letzter Versuch und laufende Abfrage je Zugang: Gleichzeitiges Laden fragt nur einmal.
  private var attempts: [String: Date] = [:]
  private var running: [String: Task<Void, Never>] = [:]

  init(store: any TokenStorage, fetch: @escaping Fetch, now: @escaping @Sendable () -> Date, writer: Writer = .app) {
    self.store = store
    self.fetch = fetch
    self.now = now
    self.writer = writer
  }

  /// Übernimmt ein Paket des iPhones, wenn es neuer ist, und nennt das jetzt gespeicherte (für die Bestätigung). Nur
  /// die App ruft das auf. `isNew`: übernommen. Wirft bei Unlesbarem und unbekannter Version; dann bleibt alles, wie es war.
  func accept(_ data: Data) async throws -> (epoch: UUID, seq: Int, isNew: Bool) {
    var next = try JSONDecoder().decode(WatchPayload.self, from: data)
    guard next.version == 1 else { throw WatchStoreError.unknownVersion }
    return try await exclusive {
      if let old = try await payload(), old.epoch == next.epoch, old.seq >= next.seq { return (old.epoch, old.seq, false) }
      let notes = try await merged(for: next)
      _ = Self.dropSettledFaults(&next, notes)
      try await store.save(try JSONEncoder().encode(next), account: Self.payloadAccount)
      await tidy(next, notes)
      return (next.epoch, next.seq, true)
    }
  }

  /// Wie `content`, nur die Cluster; fragt den Relay, wo es nötig ist. Fehler einzelner Cluster bleiben still: Dann gilt
  /// der letzte bekannte Stand, der von selbst veraltet.
  func load() async -> [(WatchCluster, WidgetCluster)] { await content(fetching: true).clusters }

  func content(fetching: Bool) async -> WatchContent {
    if fetching, let due = try? await exclusive({ try await due() }) {
      let tasks = due.compactMap { epoch, id, access in ask(epoch, id, access) }
      for t in tasks { await t.value }
    }
    // Immer frisch aus der Ablage: Inzwischen kann ein neues Paket gekommen sein.
    do { return try await exclusive { try await current() } } catch { return WatchContent(source: .unreadable) }
  }

  // MARK: Relay

  private func due() async throws -> [(UUID, UUID, WatchRelayAccess)] {
    guard let p = try await payload(), !p.demo else { return [] }
    let notes = try await merged(for: p), now = now()
    return p.clusters.compactMap { c in
      guard let access = c.relay else { return nil }
      if let n = notes[c.id] {
        if Self.within(n.asked, Self.reuse, now) { return nil }
        if let denied = n.deniedAt, Self.within(denied, Self.deniedFor, now) { return nil }
        if let until = n.pausedUntil, now < until { return nil }
      }
      return (p.epoch, c.id, access)
    }
  }

  /// Startet die Abfrage oder gibt die schon laufende zurück. Kein `await` darin, sonst fragten zwei zugleich.
  private func ask(_ epoch: UUID, _ id: UUID, _ access: WatchRelayAccess) -> Task<Void, Never>? {
    let tag = Self.tag(access), asked = now()
    if let task = running[tag] { return task }
    if let last = attempts[tag], Self.within(last, Self.reuse, asked) { return nil }
    attempts = attempts.filter { Self.within($0.value, Self.reuse, asked) }
    attempts[tag] = asked
    let task = Task {
      let outcome: Outcome
      do {
        outcome = .state(try await fetch(access))
      } catch PushError.unauthorized {
        outcome = .denied
      } catch PushError.rateLimited(let retryAfter) {
        outcome = .limited(retryAfter.map { min(max($0, Self.pauseLimits.lowerBound), Self.pauseLimits.upperBound) } ?? Self.pauseDefault)
      } catch {
        outcome = .failed
      }
      try? await exclusive { try await note(outcome, epoch: epoch, id: id, tag: tag, asked: asked) }
      running[tag] = nil
    }
    running[tag] = task
    return task
  }

  /// Legt das Ergebnis ab, aber nur, wenn der Cluster noch mit demselben Zugang im aktuellen Paket steht.
  private func note(_ outcome: Outcome, epoch: UUID, id: UUID, tag: String, asked: Date) async throws {
    guard let p = try await payload(), p.epoch == epoch, !p.demo,
      p.clusters.contains(where: { $0.id == id && $0.relay.map(Self.tag) == tag })
    else { return }
    let old = try await merged(for: p)[id]
    var own = try await notes(of: writer, for: p)
    var n = own[id] ?? Note(tag: tag, asked: asked)
    n.asked = asked
    n.pausedUntil = nil
    switch outcome {
    case .state(let state):
      let r = WidgetRelayReading(state: state, at: asked).keepingColor(of: old?.reading)
      n.reading = r
      n.deniedAt = nil
      if r.light == .green || r.light == .updating { n.healthyAt = max(n.healthyAt ?? .distantPast, r.state.lastReport) }
    case .denied:
      n.reading = nil
      n.deniedAt = asked
    case .limited(let pause): n.pausedUntil = asked.addingTimeInterval(pause)
    case .failed: break
    }
    own[id] = n
    try await store.save(try JSONEncoder().encode(Notes(epoch: p.epoch, byCluster: own)), account: Self.account(writer))
  }

  // MARK: Ablage

  private func current() async throws -> WatchContent {
    guard var p = try await payload() else { return WatchContent(source: .nothing) }
    if writer == .face { await tidyFace(p) }
    let notes = try await merged(for: p)
    // Auch aus der Ablage löschen; das Paket schreibt nur die App.
    if Self.dropSettledFaults(&p, notes), writer == .app {
      try await store.save(try JSONEncoder().encode(p), account: Self.payloadAccount)
    }
    let rows = p.clusters.map { ($0, WidgetCluster(id: $0.id, name: $0.name, app: $0.reading, relay: notes[$0.id]?.reading)) }
    return WatchContent(source: p.demo ? .demo : .phone, clusters: rows)
  }

  /// Unlesbar Gewordenes zählt wie nichts: Dann schickt das iPhone es neu.
  private func payload() async throws -> WatchPayload? {
    guard let d = try await store.load(account: Self.payloadAccount), let p = try? JSONDecoder().decode(WatchPayload.self, from: d),
      p.version == 1
    else { return nil }
    return p
  }

  private func raw(_ w: Writer) async throws -> Notes? {
    try await store.load(account: Self.account(w)).flatMap { try? JSONDecoder().decode(Notes.self, from: $0) }
  }

  /// Nur, was zu den Clustern dieses Pakets gehört, und nie Zeiten aus der Zukunft (Uhr zurückgestellt): Sie würden
  /// jüngere verdrängen. Passt der Zugang nicht mehr, bleibt allein das letzte Grün.
  private func notes(of w: Writer, for p: WatchPayload) async throws -> [UUID: Note] {
    guard !p.demo, let all = try await raw(w), all.epoch == p.epoch else { return [:] }
    let limit = now().addingTimeInterval(5)
    let tags = Dictionary(p.clusters.map { ($0.id, $0.relay.map(Self.tag) ?? "") }, uniquingKeysWith: { a, _ in a })
    return all.byCluster.reduce(into: [:]) { out, e in
      guard let tag = tags[e.key] else { return }
      var n = e.value.tag == tag ? e.value : Note(tag: tag, asked: .distantPast, healthyAt: e.value.healthyAt)
      if let r = n.reading, r.at > limit { n.reading = nil }
      if let ok = n.healthyAt, ok > limit { n.healthyAt = nil }
      if let denied = n.deniedAt, denied > limit { n.deniedAt = nil }
      if let until = n.pausedUntil, until > limit.addingTimeInterval(Self.pauseLimits.upperBound) { n.pausedUntil = nil }
      out[e.key] = n
    }
  }

  /// App und Zifferblatt zusammen: je Cluster die jüngste Antwort.
  private func merged(for p: WatchPayload) async throws -> [UUID: Note] {
    let app = try await notes(of: .app, for: p), face = try await notes(of: .face, for: p)
    return app.merging(face) { a, b in
      var n = a.asked >= b.asked ? a : b
      n.reading = [a.reading, b.reading].compactMap { $0 }.max { $0.at < $1.at }
      n.healthyAt = [a.healthyAt, b.healthyAt].compactMap { $0 }.max()
      n.deniedAt = [a.deniedAt, b.deniedAt].compactMap { $0 }.max()
      n.pausedUntil = [a.pausedUntil, b.pausedUntil].compactMap { $0 }.max()
      return n
    }.mapValues { n in
      var n = n
      // Nach einem 401 zählt nur noch der Stand vom iPhone, bis der Relay wieder antwortet.
      if let r = n.reading, let denied = n.deniedAt {
        if r.at > denied { n.deniedAt = nil } else { n.reading = nil }
      }
      return n
    }
  }

  /// Nach einem neuen Paket: Antworten zu entfernten Clustern löschen, beim Zifferblatt nur nach den Regeln oben (`WatchStore`).
  private func tidy(_ p: WatchPayload, _ notes: [UUID: Note]) async {
    if p.demo {
      // Die Demo ist nur dazwischen: Letztes Grün und die Pause nach einem 401 gelten danach weiter.
      for w in Writer.allCases {
        if let old = try? await raw(w), old.epoch != p.epoch { try? await store.delete(account: Self.account(w)) }
      }
      return
    }
    if notes.isEmpty {
      try? await store.delete(account: Self.account(.app))
    } else if let d = try? JSONEncoder().encode(Notes(epoch: p.epoch, byCluster: notes)) {
      try? await store.save(d, account: Self.account(.app))
    }
    if let face = try? await raw(.face), p.clusters.isEmpty || face.epoch != p.epoch {
      try? await store.delete(account: Self.account(.face))
    }
  }

  /// Das Zifferblatt löscht in seinem eigenen Konto, was nicht mehr zum Paket gehört.
  private func tidyFace(_ p: WatchPayload) async {
    guard !p.demo, let own = try? await raw(.face) else { return }
    let ids = Set(p.clusters.map(\.id)), kept = own.epoch == p.epoch ? own.byCluster.filter { ids.contains($0.key) } : [:]
    guard kept.count != own.byCluster.count else { return }
    if kept.isEmpty {
      try? await store.delete(account: Self.account(.face))
    } else if let d = try? JSONEncoder().encode(Notes(epoch: p.epoch, byCluster: kept)) {
      try? await store.save(d, account: Self.account(.face))
    }
  }

  /// Texte weg, sobald der Cluster nach ihnen Grün oder Blau meldete. `true`: etwas gelöscht.
  private static func dropSettledFaults(_ p: inout WatchPayload, _ notes: [UUID: Note]) -> Bool {
    var changed = false
    for i in p.clusters.indices {
      let c = p.clusters[i]
      guard !c.faults.isEmpty || c.moreFaults != 0, let ok = notes[c.id]?.healthyAt, ok > c.faultsAt ?? .distantPast else { continue }
      p.clusters[i].faults = []
      p.clusters[i].moreFaults = 0
      changed = true
    }
    return changed
  }

  private static func within(_ t: Date, _ span: TimeInterval, _ now: Date) -> Bool { (0..<span).contains(now.timeIntervalSince(t)) }

  private static func account(_ w: Writer) -> String { "watch.relay." + w.rawValue }

  private static func tag(_ a: WatchRelayAccess) -> String {
    var h = SHA256()
    for part in [Data(a.url.absoluteString.utf8), Data(a.clusterID.utf8), Data(a.deviceID.utf8), a.readKey] {
      h.update(data: Data(SHA256.hash(data: part)))
    }
    return h.finalize().map { String(format: "%02x", $0) }.joined()
  }

  private func exclusive<T: Sendable>(_ body: () async throws -> T) async throws -> T {
    await Self.gate.enter()
    do {
      let out = try await body()
      await Self.gate.leave()
      return out
    } catch {
      await Self.gate.leave()
      throw error
    }
  }
}

/// Geteilte Keychain-Gruppe der Uhr (App und Zifferblatt); `nil` ohne gültige Gruppe.
enum WatchKeychain {
  static var group: String? {
    guard let g = Bundle.main.object(forInfoDictionaryKey: "KPKeychainAccessGroup") as? String,
      !g.contains("$("), g.hasSuffix("io.github.marcobockelbrink.kubepulse.watch.shared")
    else { return nil }
    return g
  }

  static func storage() -> SecureStore? { group.map { SecureStore(accessGroup: $0) } }
}

extension WatchStore {
  /// Echte Ablage und echter Relay; je Prozess eine Instanz behalten (Grenze von einer Abfrage je Minute).
  static func live(_ writer: Writer) -> WatchStore? {
    guard let storage = WatchKeychain.storage() else { return nil }
    let relay = RelayStateClient()
    return WatchStore(
      store: storage,
      fetch: { try await relay.state(relayURL: $0.url, clusterID: $0.clusterID, deviceID: $0.deviceID, key: $0.readKey) },
      now: { Date() }, writer: writer)
  }
}
