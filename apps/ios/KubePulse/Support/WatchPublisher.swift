import Foundation
import KubePulseKit

/// Weg zur Uhr (in der App WatchConnectivity, `SessionChannel`). Beide Aufrufe ersetzen, was zuletzt bereitlag.
protocol WatchChannel: Sendable {
  /// Paket mit den Clustern (`WatchPayload` als JSON).
  func push(_ payload: Data) throws
  /// Nach der Bestätigung: Das System soll keine Kopie der Daten behalten. Heißt **nicht** „alle Cluster entfernt“.
  func clear() throws
}

/// Schickt der Uhr den Stand der gewählten Cluster: bei jedem Wechsel (Farbe, Fehler, Name, Cluster dazu oder weg,
/// Relay an oder aus, Demo), sonst höchstens alle `refreshAfter`. Der Gang in den Hintergrund wartet diese Frist nicht
/// ab (wie `WidgetPublisher`): Danach kommt so bald nichts Neues.
///
/// `epoch`, `seq` und das zuletzt Gesendete liegen in der Keychain unter demselben Dienst wie alle Geheimnisse der App:
/// Sie überstehen einen Neustart, und nach einer Neuinstallation löscht `KeychainWipe` sie mit. Dann entsteht eine
/// neue `epoch`, und die Uhr verwirft das Alte.
@MainActor final class WatchPublisher {
  static let refreshAfter = WidgetPublisher.refreshAfter
  /// Darüber lehnt WatchConnectivity das Paket womöglich ab; dann lieber ohne Fehlertexte.
  static let maxBytes = 60_000
  static let account = "watch.link"

  private struct Stored: Codable {
    var epoch = UUID()
    var seq = 0
    /// Das letzte Paket ging hinaus; sonst schickt der nächste Anlass es auf jeden Fall.
    var sent = false
    /// Bestätigt, aber das Leeren scheiterte: beim nächsten Anlass noch einmal.
    var clearPending = false
    /// Zuletzt gesendete eigene Cluster; `nil`: noch keine. Bleiben während der Demo stehen.
    var real: [WatchCluster]?
    /// Beispiele, solange zuletzt die Demo gesendet wurde.
    var demo: [WatchCluster]?
  }

  private let channel: any WatchChannel
  private let store: any TokenStorage
  private var stored: Stored?
  /// Vergessen steht noch aus (Keychain war nicht les- oder schreibbar).
  private var forgetPending = false
  private var last: Task<Void, Never>?

  init(channel: any WatchChannel, store: any TokenStorage) {
    self.channel = channel
    self.store = store
  }

  /// `clusters`: alle für die Uhr gewählten. Ohne `reading` gilt die letzte Ablesung samt ihren Fehlern weiter.
  @discardableResult
  func update(_ clusters: [WatchCluster], demo: Bool, force: Bool = false) -> Task<Void, Never> {
    enqueue { await $0.write(clusters, demo: demo, force: force) }
  }

  /// Die Uhr hat das Paket `seq` gespeichert. Nur das neueste der eigenen `epoch` zählt.
  @discardableResult
  func acknowledged(seq: Int, epoch: UUID) -> Task<Void, Never> {
    enqueue { p in
      // Auch ohne `sent`: Wer das Paket bestätigt, hat es bekommen (App vor dem Vermerk beendet).
      guard let s = await p.load(), s.epoch == epoch, s.seq == seq else { return }
      await p.clear(s)
    }
  }

  /// Die Uhr hat nichts (neu installiert, neue Uhr): das zuletzt Gesendete noch einmal. Gab es noch nichts, sendet es
  /// der nächste Anlass.
  @discardableResult
  func requested() -> Task<Void, Never> {
    enqueue { p in
      guard await p.finishForget(), let s = await p.load(), s.real != nil || s.demo != nil else { return }
      await p.send(s)
    }
  }

  /// Keine Uhr-App (mehr): Namen, Fehlertexte und Leseschlüssel nicht aufheben. `epoch` und `seq` bleiben. Gelingt es
  /// gerade nicht, holt es der nächste Anlass nach, immer vor einem neuen Paket: Neues geht dadurch nie verloren.
  @discardableResult
  func forget() -> Task<Void, Never> {
    enqueue { p in
      p.forgetPending = true
      _ = await p.finishForget()
    }
  }

  /// Ausstehendes Vergessen nachholen; sonst nichts.
  @discardableResult
  func retryForget() -> Task<Void, Never> {
    enqueue { _ = await $0.finishForget() }
  }

  // MARK: intern

  /// Vorgänge laufen strikt nacheinander.
  private func enqueue(_ op: @escaping @MainActor (WatchPublisher) async -> Void) -> Task<Void, Never> {
    let before = last
    let task = Task {
      await before?.value
      await op(self)
    }
    last = task
    return task
  }

  /// `false`: Das Vergessen steht weiter aus, bis dahin geht nichts Neues hinaus.
  private func finishForget() async -> Bool {
    guard forgetPending else { return true }
    guard var s = await load() else { return false }
    if s.real != nil || s.demo != nil {
      (s.real, s.demo, s.sent, s.clearPending) = (nil, nil, false, false)
      guard await save(s) else { return false }
      // Ohne Uhr-App lehnt das System das womöglich ab; dann überschreibt es erst das nächste Paket.
      try? channel.clear()
    }
    forgetPending = false
    return true
  }

  /// `nil`: nicht lesbar (Gerät noch nie entsperrt). Dann nichts senden, sonst entstünde eine zweite `epoch`.
  private func load() async -> Stored? {
    if let stored { return stored }
    do {
      let data = try await store.load(account: Self.account)
      stored = data.flatMap { try? JSONDecoder().decode(Stored.self, from: $0) } ?? Stored()
      return stored
    } catch { return nil }
  }

  @discardableResult
  private func save(_ s: Stored) async -> Bool {
    guard let data = try? JSONEncoder().encode(s), (try? await store.save(data, account: Self.account)) != nil else { return false }
    stored = s
    return true
  }

  private func write(_ clusters: [WatchCluster], demo: Bool, force: Bool) async {
    guard await finishForget(), var s = await load() else { return }
    let known = Dictionary(((demo ? s.demo : s.real) ?? []).map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
    let next = clusters.map { c in
      var c = c
      if demo { c.relay = nil }
      if c.reading == nil, let k = known[c.id] {
        // Fehler gehören zu ihrer Ablesung und gehen nur mit ihr zusammen.
        (c.reading, c.faults, c.moreFaults, c.faultsAt, c.updateText) = (k.reading, k.faults, k.moreFaults, k.faultsAt, k.updateText)
      }
      return c
    }
    let old = demo ? s.demo : s.demo == nil ? s.real : nil
    if s.sent, let old, old == next || !(force || Self.matters(old, next)) {
      if s.clearPending { await clear(s) }
      return
    }
    if demo { s.demo = next } else { (s.real, s.demo) = (next, nil) }
    await send(s)
  }

  /// Erst speichern, dann senden: Eine `seq` darf nach einem Neustart nie zweimal vorkommen. `sent` erst danach: Endet
  /// die App dazwischen, geht das Paket beim nächsten Anlass noch einmal hinaus.
  private func send(_ stored: Stored) async {
    var s = stored
    s.seq += 1
    (s.sent, s.clearPending) = (false, false)
    guard await save(s) else { return }
    do {
      try channel.push(try Self.encode(WatchPayload(epoch: s.epoch, seq: s.seq, demo: s.demo != nil, clusters: s.demo ?? s.real ?? [])))
    } catch { return }
    s.sent = true
    await save(s)
  }

  private func clear(_ stored: Stored) async {
    var s = stored
    s.sent = true
    s.clearPending = (try? channel.clear()) == nil
    if s.sent != stored.sent || s.clearPending != stored.clearPending { await save(s) }
  }

  private static func encode(_ payload: WatchPayload) throws -> Data {
    let data = try JSONEncoder().encode(payload)
    guard data.count > maxBytes else { return data }
    var short = payload
    for i in short.clusters.indices {
      short.clusters[i].moreFaults += short.clusters[i].faults.count
      short.clusters[i].faults = []
    }
    return try JSONEncoder().encode(short)
  }

  /// Alles außer der Zeit zählt sofort, die Zeit allein erst nach `refreshAfter`.
  private static func matters(_ old: [WatchCluster], _ next: [WatchCluster]) -> Bool {
    guard old.count == next.count else { return true }
    return zip(old, next).contains { a, b in
      if let x = a.reading?.at, let y = b.reading?.at, abs(y.timeIntervalSince(x)) >= refreshAfter { return true }
      var a = a
      if let at = b.reading?.at { a.reading?.at = at }
      a.faultsAt = b.faultsAt
      return a != b
    }
  }
}

// MARK: Fehler in Kurzform

extension WatchPublisher {
  static let maxFaults = 5
  static let maxText = 80

  /// Was kaputt ist, in der Reihenfolge Nodes, abstürzende Pods, hängende Pods, Rollouts; nur bei Rot oder Gelb.
  /// Zähler und Dauern stehen nicht im Text: Sie ändern sich mit fast jedem Puls und wären auf der Uhr gleich veraltet.
  static func faults(_ s: ClusterSummary) -> (shown: [WatchFault], more: Int) {
    guard let p = s.pulse, s.display == .light(.red) || s.display == .light(.yellow) else { return ([], 0) }
    // Beitretende Nodes und Nodes in Wartung sind keine Fehler.
    let nodes = s.notReadyNodes.filter { NodeKind($0.state) == .notReady }
    let pods = s.problemGroups.flatMap(\.pods)
    let all =
      nodes.map { fault($0.name, NodeText.state(.notReady, since: nil, now: .now)) }
      + pods.filter { $0.kind == .crashing }.map { fault($0.name, ProblemText.kind(.crashing), $0.reason) }
      + pods.filter { $0.kind == .stuck }.map {
        fault($0.name, ProblemText.kind(.stuck), $0.reason.isEmpty ? "" : ProblemText.stuckReason($0.reason))
      }
      + s.stuckRollouts.map { fault($0.name, ProblemText.pods(crashing: 0, stuck: 0, rollouts: 1) ?? "") }
    let unlisted = max(0, NodeCounts(p).notReady - nodes.count) + s.hiddenProblemPods + s.hiddenRollouts
    return (Array(all.prefix(maxFaults)), max(0, all.count - maxFaults) + unlisted)
  }

  private static func fault(_ subject: String, _ text: String...) -> WatchFault {
    WatchFault(
      subject: EventLog.clean(subject, max: maxText),
      text: EventLog.clean(text.filter { !$0.isEmpty }.joined(separator: " · "), max: maxText))
  }
}
