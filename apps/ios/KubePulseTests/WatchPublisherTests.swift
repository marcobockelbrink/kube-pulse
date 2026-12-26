import Foundation
import KubePulseKit
import Synchronization
import XCTest

@testable import KubePulse

// Was das iPhone der Uhr gibt. Ohne WatchConnectivity: Der Kanal ist eine Attrappe.

final class FakeWatchChannel: WatchChannel, @unchecked Sendable {
  enum Call: Equatable { case push(WatchPayload), clear }
  private let m = Mutex<(calls: [Call], raw: [Data], fails: Bool)>(([], [], false))
  var calls: [Call] { m.withLock { $0.calls } }
  var raw: [Data] { m.withLock { $0.raw } }
  var payloads: [WatchPayload] { calls.compactMap { if case .push(let p) = $0 { p } else { nil } } }
  var fails: Bool {
    get { m.withLock { $0.fails } }
    set { m.withLock { $0.fails = newValue } }
  }

  func push(_ payload: Data) throws {
    let p = try JSONDecoder().decode(WatchPayload.self, from: payload)
    try m.withLock {
      if $0.fails { throw CocoaError(.featureUnsupported) }
      $0.calls.append(.push(p))
      $0.raw.append(payload)
    }
  }

  func clear() throws {
    try m.withLock {
      if $0.fails { throw CocoaError(.featureUnsupported) }
      $0.calls.append(.clear)
    }
  }
}

/// Ablage, die jedes Schreiben aufhebt (für einen Abbruch mittendrin) und wie eine gesperrte Keychain scheitern kann.
actor LoggedSecrets: TokenStorage {
  private(set) var items: [String: Data] = [:]
  private(set) var saves: [Data] = []
  private var locked = false
  func lock(_ on: Bool) { locked = on }
  func save(_ data: Data, account: String) throws {
    if locked { throw SecureStorageError.locked }
    items[account] = data
    saves.append(data)
  }
  func load(account: String) throws -> Data? {
    if locked { throw SecureStorageError.locked }
    return items[account]
  }
  func delete(account: String) { items[account] = nil }
}

@MainActor final class WatchPublisherTests: XCTestCase {
  let now = Date(timeIntervalSince1970: 1_766_500_000)
  let channel = FakeWatchChannel()
  let store = MemorySecrets()

  private func make() -> WatchPublisher { WatchPublisher(channel: channel, store: store) }

  private func cluster(
    _ name: String = "prod-1", id: UUID = UUID(), _ light: WidgetLight? = .green, at: Date? = nil, faults: [WatchFault] = [],
    relay: WatchRelayAccess? = nil
  ) -> WatchCluster {
    let at = at ?? now
    return WatchCluster(
      id: id, name: name, reading: light.map { WidgetReading(light: $0, at: at) }, faults: faults, moreFaults: 0,
      faultsAt: light == nil ? nil : at, updateText: nil, relay: relay)
  }

  private func access(_ key: UInt8 = 7) -> WatchRelayAccess {
    WatchRelayAccess(
      url: URL(string: "https://relay.example.test")!, clusterID: String(repeating: "a", count: 32),
      deviceID: String(repeating: "b", count: 32), readKey: Data(repeating: key, count: 32))
  }

  // MARK: Senden

  func testSendsChangesButNotEveryPulse() async {
    let p = make(), id = UUID()
    let fault = WatchFault(subject: "api", text: "stürzt ab")
    await p.update([cluster(id: id)], demo: false).value
    await p.update([cluster(id: id, at: now.addingTimeInterval(15))], demo: false).value
    XCTAssertEqual(channel.payloads.count, 1, "gleicher Stand, neuer Puls")
    await p.update([cluster(id: id, .yellow, faults: [fault])], demo: false).value
    XCTAssertEqual(channel.payloads.last?.clusters.first?.faults, [fault])
    await p.update([cluster(id: id, .yellow, faults: [fault, fault])], demo: false).value
    XCTAssertEqual(channel.payloads.count, 3, "neuer Fehler bei gleicher Farbe")
    await p.update([cluster("neu", id: id, .yellow, faults: [fault, fault])], demo: false).value
    await p.update([cluster("neu", id: id, .yellow, faults: [fault, fault], relay: access())], demo: false).value
    XCTAssertEqual(channel.payloads.count, 5, "Name und Relay")
    let later = now.addingTimeInterval(WatchPublisher.refreshAfter)
    await p.update([cluster("neu", id: id, .yellow, at: later, faults: [fault, fault], relay: access())], demo: false).value
    XCTAssertEqual(channel.payloads.count, 6, "nach 5 Minuten aufgefrischt")
    await p.update([cluster("neu", id: id, .yellow, at: later + 1, faults: [fault, fault], relay: access())], demo: false, force: true).value
    await p.update([cluster("neu", id: id, .yellow, at: later + 1, faults: [fault, fault], relay: access())], demo: false, force: true).value
    XCTAssertEqual(channel.payloads.count, 7, "Hintergrund: nur mit neuem Stand")
    XCTAssertEqual(channel.payloads.map(\.seq), Array(1...7))
  }

  /// Ohne Verbindung (auch gleich nach dem Start) behält die Uhr die letzte Ablesung samt ihren Fehlern.
  func testKeepsLastReadingAndItsFaultsWithoutConnection() async {
    let id = UUID(), fault = WatchFault(subject: "api", text: "hängt")
    await make().update([cluster(id: id, .yellow, faults: [fault])], demo: false).value
    let restarted = make()
    await restarted.update([cluster(id: id, nil)], demo: false).value
    XCTAssertEqual(channel.payloads.count, 1)
    await restarted.update([cluster("neu", id: id, nil)], demo: false).value
    let c = channel.payloads.last?.clusters.first
    XCTAssertEqual(c?.name, "neu")
    XCTAssertEqual(c?.reading, WidgetReading(light: .yellow, at: now))
    XCTAssertEqual(c?.faults, [fault])
    XCTAssertEqual(c?.faultsAt, now)
  }

  func testRemovedClusterIsGoneAndEmptyListIsSent() async throws {
    let p = make(), a = cluster("a"), b = cluster("b")
    await p.update([a, b], demo: false).value
    await p.update([b], demo: false).value
    XCTAssertEqual(channel.payloads.last?.clusters.map(\.id), [b.id])
    await p.update([], demo: false).value
    XCTAssertEqual(channel.payloads.last?.clusters, [])
    XCTAssertFalse(channel.calls.contains(.clear))
    for d in await store.items.values { XCTAssertFalse(String(decoding: d, as: UTF8.self).contains(b.id.uuidString)) }
  }

  func testFailedPushIsSentWithTheNextUpdate() async {
    let c = cluster()
    channel.fails = true
    await make().update([c], demo: false).value
    channel.fails = false
    let p = make()
    await p.update([c], demo: false).value
    await p.update([c], demo: false).value
    XCTAssertEqual(channel.payloads.map(\.seq), [2])
  }

  /// App zwischen Speichern und Senden beendet: Der entfernte Cluster geht beim nächsten Start doch noch hinaus.
  func testRemovalIsSentAfterBeingKilledBeforeThePush() async throws {
    let log = LoggedSecrets(), a = cluster("a"), b = cluster("b")
    let p = WatchPublisher(channel: channel, store: log)
    await p.update([a, b], demo: false).value
    let before = await log.saves.count
    await p.update([b], demo: false).value
    let saves = await log.saves
    let killed = LoggedSecrets()
    try await killed.save(saves[before], account: WatchPublisher.account)
    let count = channel.payloads.count
    await WatchPublisher(channel: channel, store: killed).update([b], demo: false).value
    XCTAssertEqual(channel.payloads.count, count + 1)
    XCTAssertEqual(channel.payloads.last?.clusters.map(\.id), [b.id])
    XCTAssertEqual(channel.payloads.last?.seq, 3)
  }

  /// Zu groß für die Übertragung: lieber alle Farben ohne Einzelheiten als gar nichts.
  func testTooLargePayloadDropsFaultTexts() async {
    let text = String(repeating: "\u{1F4A5}", count: 80)
    let many = (0..<40).map { cluster("c\($0)", .red, faults: Array(repeating: WatchFault(subject: text, text: text), count: 5)) }
    await make().update(many, demo: false).value
    XCTAssertEqual(channel.payloads.last?.clusters.count, 40)
    XCTAssertEqual(channel.payloads.last?.clusters.first?.faults, [])
    XCTAssertEqual(channel.payloads.last?.clusters.first?.moreFaults, 5)
    XCTAssertLessThan(channel.raw.last?.count ?? .max, WatchPublisher.maxBytes)
  }

  // MARK: Bestätigen, Nachfragen, Neuinstallation

  func testAckClearsContext() async throws {
    let p = make(), id = UUID()
    await p.update([cluster(id: id)], demo: false).value
    await p.update([cluster(id: id, .red)], demo: false).value
    let epoch = try XCTUnwrap(channel.payloads.last?.epoch)
    await p.acknowledged(seq: 1, epoch: epoch).value
    XCTAssertEqual(channel.calls.count, 2, "altes ack")
    await p.acknowledged(seq: 2, epoch: UUID()).value
    XCTAssertEqual(channel.calls.count, 2, "fremde epoch")
    await p.acknowledged(seq: 2, epoch: epoch).value
    XCTAssertEqual(channel.calls.last, .clear)
    // Danach geht es normal weiter: nichts Neues, nichts gesendet; ein Wechsel schon.
    await p.update([cluster(id: id, .red)], demo: false).value
    XCTAssertEqual(channel.calls.count, 3)
    await p.update([cluster(id: id, .green)], demo: false).value
    XCTAssertEqual(channel.payloads.last?.seq, 3)
  }

  /// Paket gesendet und bestätigt, aber das Leeren scheiterte.
  private func failedClear(_ p: WatchPublisher, _ c: WatchCluster) async throws -> WatchPayload {
    await p.update([c], demo: false).value
    let sent = try XCTUnwrap(channel.payloads.last)
    channel.fails = true
    await p.acknowledged(seq: sent.seq, epoch: sent.epoch).value
    channel.fails = false
    return sent
  }

  func testFailedClearIsRetried() async throws {
    let p = make(), c = cluster()
    _ = try await failedClear(p, c)
    await p.update([c], demo: false).value
    XCTAssertEqual(channel.calls.last, .clear)
    await p.update([c], demo: false).value
    XCTAssertEqual(channel.calls.count, 2)
  }

  func testFailedClearIsRetriedAfterRestart() async throws {
    let c = cluster()
    let sent = try await failedClear(make(), c)
    await make().update([c], demo: false).value
    XCTAssertEqual(channel.calls, [.push(sent), .clear])
    await make().update([c], demo: false).value
    XCTAssertEqual(channel.calls.count, 2)
  }

  func testNeedSendsAgain() async throws {
    let p = make(), c = cluster("prod-1", .yellow, faults: [WatchFault(subject: "api", text: "hängt")])
    await p.requested().value
    XCTAssertEqual(channel.calls, [], "noch nichts zu senden")
    await p.update([c], demo: false).value
    let sent = try XCTUnwrap(channel.payloads.last)
    await p.acknowledged(seq: sent.seq, epoch: sent.epoch).value
    // Auch nach einem Neustart der App, ohne dass sie schon verbunden ist.
    await make().requested().value
    XCTAssertEqual(channel.payloads.last?.clusters, sent.clusters)
    XCTAssertEqual(channel.payloads.last?.seq, 2)
    XCTAssertEqual(channel.payloads.last?.epoch, sent.epoch)
  }

  /// Echte Keychain: Sie überlebt das Löschen der App, erst `KeychainWipe` (erster Start danach) leert sie.
  func testEpochSurvivesRestartAndChangesOnReinstall() async throws {
    let keychain = SecureStore(accessGroup: nil)
    try KeychainWipe.wipe(accessGroup: nil)
    addTeardownBlock { try KeychainWipe.wipe(accessGroup: nil) }
    func start() -> WatchPublisher { WatchPublisher(channel: channel, store: keychain) }
    let id = UUID()
    await start().update([cluster(id: id)], demo: false).value
    await start().update([cluster(id: id, .red)], demo: false).value
    let old = channel.payloads
    XCTAssertEqual(old.map(\.seq), [1, 2])
    XCTAssertEqual(Set(old.map(\.epoch)).count, 1, "Neustart: gleiche epoch")

    try KeychainWipe.wipe(accessGroup: nil)
    let reinstalled = start()
    await reinstalled.update([], demo: false).value
    let new = try XCTUnwrap(channel.payloads.last)
    XCTAssertEqual(channel.payloads.count, 3)
    XCTAssertNotEqual(new.epoch, old[0].epoch)
    XCTAssertEqual(new.clusters, [], "nichts aus der vorigen Installation")
    await reinstalled.acknowledged(seq: new.seq, epoch: old[0].epoch).value
    XCTAssertFalse(channel.calls.contains(.clear))
  }

  /// Keine Uhr-App mehr: Texte und Leseschlüssel verschwinden, `seq` läuft weiter.
  func testForgetRemovesContentButKeepsSeq() async {
    let p = make(), c = cluster(relay: access())
    await p.update([c], demo: false).value
    await p.forget().value
    for d in await store.items.values { XCTAssertFalse(String(decoding: d, as: UTF8.self).contains(c.id.uuidString)) }
    await p.update([c], demo: false).value
    XCTAssertEqual(channel.payloads.map(\.seq), [1, 2])
    XCTAssertEqual(Set(channel.payloads.map(\.epoch)).count, 1)
  }

  /// Auch die Kopie in der Übertragung verschwindet; lehnt das System das ohne Uhr-App ab, bleibt es bei dem einen Versuch.
  func testForgetClearsTheTransferOnce() async throws {
    let p = make(), c = cluster()
    await p.forget().value
    XCTAssertEqual(channel.calls, [], "nie etwas gesendet")
    await p.update([c], demo: false).value
    await p.forget().value
    XCTAssertEqual(channel.calls.last, .clear)
    await p.forget().value
    XCTAssertEqual(channel.calls.count, 2)

    await p.update([c], demo: false).value
    channel.fails = true
    await p.forget().value
    channel.fails = false
    for d in await store.items.values { XCTAssertFalse(String(decoding: d, as: UTF8.self).contains(c.id.uuidString)) }
    await p.update([c], demo: false).value
    await p.update([c], demo: false).value
    XCTAssertEqual(channel.payloads.map(\.seq), [1, 2, 3])
    XCTAssertEqual(channel.calls.count, 4, "kein zweiter Versuch")
  }

  func testDemoHasNoRelayAccessAndKeepsRealReadings() async {
    let p = make(), real = cluster("echt", .red, relay: access())
    await p.update([real], demo: false).value
    await p.update([cluster("Beispiel", relay: access())], demo: true).value
    XCTAssertEqual(channel.payloads.last?.demo, true)
    XCTAssertEqual(channel.payloads.last?.clusters.map(\.name), ["Beispiel"])
    XCTAssertNil(channel.payloads.last?.clusters.first?.relay)
    var silent = real
    (silent.reading, silent.faultsAt) = (nil, nil)
    await p.update([silent], demo: false).value
    XCTAssertEqual(channel.payloads.last?.demo, false)
    XCTAssertEqual(channel.payloads.last?.clusters, [real])
  }

  // MARK: Fehler

  private func summary(_ p: Kubepulse_V1_Pulse, age: TimeInterval = 0) -> ClusterSummary {
    ClusterSummary(state: .live(p, receivedAt: now.addingTimeInterval(-age)), now: now)
  }

  private func broken(_ status: Kubepulse_V1_Status = .red) -> Kubepulse_V1_Pulse {
    var p = pulse(status: status, nodesReady: 1, nodesTotal: 3)
    p.nodesJoining = 1
    p.notReadyNodes = [DemoScenario.worker5(since: now), DemoScenario.worker4(since: now)]
    p.stuckPods = DemoScenario.stuckPods(now: now)
    p.podsStuck = 2
    p.crashingPods = Array(DemoScenario.crashingPods(now: now).prefix(2))
    p.podsCrashing = 3
    p.stuckRollouts = DemoScenario.stuckRollouts(now: now)
    p.rolloutsStuck = 1
    return p
  }

  /// Ein Node, drei abstürzende (einer nicht gelistet), zwei hängende Pods, ein Rollout: 7 Fehler.
  func testFaults() {
    let f = WatchPublisher.faults(summary(broken()))
    XCTAssertEqual(f.shown.map(\.subject), [
      "worker-4", "api-7f9c4d8b6-x2kqp", "checkout-6d5f8c7b9-1", "worker-6c8d5f7b9-hq4zt", "loki-0",
    ])
    XCTAssertEqual(f.more, 2)
    let crash = L10n.string("detail.kindCrashing"), stuck = L10n.string("detail.kindStuck")
    XCTAssertEqual(f.shown.map(\.text), [
      L10n.string("detail.notReady"), crash + " · OOMKilled", crash + " · Error", stuck + " · " + L10n.string("stuck.imagePull"),
      stuck + " · " + L10n.string("stuck.unschedulable"),
    ])

    var p = pulse(status: .yellow)
    p.stuckRollouts = DemoScenario.stuckRollouts(now: now)
    p.rolloutsStuck = 1
    let r = WatchPublisher.faults(summary(p))
    XCTAssertEqual(r.shown, [WatchFault(subject: "web", text: L10n.format("reason.rolloutsStuck %lld", 1))])
    XCTAssertEqual(r.more, 0)
  }

  func testFaultTextsAreCleanAndShort() {
    var p = broken()
    p.notReadyNodes[1].name = "node\u{202E}\u{0007}" + String(repeating: "x", count: 300)
    p.crashingPods[0].reason = "a\nb\u{200B}" + String(repeating: "e\u{0301}", count: 200)
    let shown = WatchPublisher.faults(summary(p)).shown
    XCTAssertEqual(shown.count, 5)
    for f in shown {
      for s in [f.subject, f.text] {
        XCTAssertLessThanOrEqual(s.unicodeScalars.count, 80)
        XCTAssertFalse(s.unicodeScalars.contains { [.control, .format].contains($0.properties.generalCategory) })
      }
    }
    XCTAssertEqual(shown.first?.subject.hasPrefix("nodexxx"), true)
  }

  /// Fehler gehören zu Rot oder Gelb: nicht bei Grün, während eines Updates (Blau) oder veraltet.
  func testNoFaultsUnlessRedOrYellow() {
    XCTAssertEqual(WatchPublisher.faults(summary(broken(.green))).shown, [])
    XCTAssertEqual(WatchPublisher.faults(summary(broken(), age: 3600)).shown, [])
    let blue = WatchPublisher.faults(summary(DemoScenario.productionUpdating(now: now)))
    XCTAssertEqual(blue.shown, [])
    XCTAssertEqual(blue.more, 0)
  }

  /// Neustart-Zähler und Dauern ändern sich ständig und stehen deshalb nicht im Text (sonst ginge jeder Puls zur Uhr).
  func testFaultTextsDoNotChangeWithCounters() {
    var later = broken()
    later.crashingPods[0].restarts += 3
    let before = WatchPublisher.faults(summary(broken())).shown
    XCTAssertEqual(before.count, 5)
    XCTAssertEqual(before, WatchPublisher.faults(summary(later)).shown)
  }

  // MARK: Nachrichten der Uhr

  func testMessagesAreParsedStrictly() {
    let id = UUID()
    XCTAssertEqual(WatchMessage(["ack": 3, "epoch": id.uuidString]), .ack(seq: 3, epoch: id))
    XCTAssertEqual(WatchMessage(["need": true]), .need)
    XCTAssertEqual(WatchMessage(["open": id.uuidString]), .open(id))
    let bad: [[String: Any]] = [
      [:], ["ack": 3], ["ack": true, "epoch": id.uuidString], ["ack": "3", "epoch": id.uuidString], ["ack": 3, "epoch": "x"],
      ["ack": 1.5, "epoch": id.uuidString], ["ack": -1, "epoch": id.uuidString], ["need": false], ["need": 1], ["need": "true"],
      ["open": "quatsch"], ["open": 1], ["open": id.uuidString, "need": true], ["x": 1],
    ]
    for m in bad { XCTAssertNil(WatchMessage(m), "\(m)") }
  }
}

// MARK: Vom Modell bis zum Paket

extension AppModelTests {
  private struct WatchRig {
    let model: AppModel
    let session: AppSession
    let feed: WatchFeed
    let channel: FakeWatchChannel
    let store: MemorySecrets
  }

  private func watchRig(_ model: AppModel, connected: Bool = true, store: MemorySecrets = MemorySecrets()) throws -> WatchRig {
    let channel = FakeWatchChannel(), session = AppSession(real: model)
    session.connectWatch(WatchPublisher(channel: channel, store: store))
    let feed = try XCTUnwrap(session.watch)
    if connected { feed.linkChanged(paired: true, installed: true) }
    return WatchRig(model: model, session: session, feed: feed, channel: channel, store: store)
  }

  /// Die Auslöser fassen Wechsel eine Sekunde lang zusammen.
  private func watchWait(_ done: @MainActor () -> Bool) async -> Bool {
    for _ in 0..<100 {
      if done() { return true }
      try? await Task.sleep(for: .milliseconds(50))
    }
    return done()
  }

  func testPayloadHasNoForbiddenKeys() async throws {
    var c = Kubepulse_V1_PushConfig()
    c.relayURL = "https://relay.example.test"
    c.clusterID = String(repeating: "c", count: 32)
    c.subscribeKey = Data((0..<32).map { $0 + 10 })
    c.detailKey = Data((0..<32).map { $0 + 60 })
    let cfg = try PushClusterConfig(c)
    let rig = pushRig(.available(cfg))
    let w = try watchRig(makeModel(push: rig.env))
    await w.model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(w.model, name: "Produktion", push: true)
    w.model.setState(.live(DemoScenario.stagingYellow(now: Date()), receivedAt: Date()), for: id)
    await w.feed.publish().value

    let sent = try XCTUnwrap(w.channel.payloads.last?.clusters.first)
    let device = try await rig.vault.deviceID()
    XCTAssertEqual(sent.relay, WatchRelayAccess(
      url: cfg.relayURL, clusterID: cfg.clusterID, deviceID: device,
      readKey: stateReadKey(subscribeKey: cfg.subscribeKey, deviceID: device)))
    XCTAssertEqual(sent.faults.count, 5)
    XCTAssertEqual(sent.reading?.light, .yellow)
    var stored: [Data] = []
    for d in await w.store.items.values { stored.append(d) }
    let tokens = await secrets.items.values.map { $0 }
    XCTAssertFalse(tokens.isEmpty)
    for data in w.channel.raw + stored {
      let text = String(decoding: data, as: UTF8.self).lowercased()
      for key in [cfg.subscribeKey, cfg.detailKey] {
        XCTAssertNil(data.range(of: key))
        XCTAssertFalse(text.contains(key.base64EncodedString().dropLast(4).lowercased()))
        XCTAssertFalse(text.contains(key.map { String(format: "%02x", $0) }.joined()))
      }
      for word in ["subscribe", "detail_key", "detailkey", "access-1", "refresh-1", apnsToken] {
        XCTAssertFalse(text.contains(word), word)
      }
    }
  }

  func testClusterWithoutPushHasNoRelayAccess() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let w = try watchRig(makeModel(push: rig.env))
    await w.model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [id])
    XCTAssertNil(w.channel.payloads.last?.clusters.first?.relay)
    await w.model.setPush(.defaultNew, for: id)
    await w.feed.publish().value
    XCTAssertNotNil(w.channel.payloads.last?.clusters.first?.relay)
    await w.model.setPush(.off, for: id)
    await w.feed.publish().value
    XCTAssertNil(w.channel.payloads.last?.clusters.first?.relay)
  }

  func testDeselectedAndRemovedClustersAreGone() async throws {
    let w = try watchRig(makeModel())
    let a = try await addCluster(w.model, name: "A", push: false)
    let b = try await addCluster(w.model, name: "B", push: false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a, b])
    w.feed.select(a, false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [b])
    await w.model.remove(b)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters, [])
  }

  func testNewClusterIsSelected() async throws {
    let w = try watchRig(makeModel())
    let a = try await addCluster(w.model, name: "A", push: false)
    w.feed.select(a, false)
    let b = try await addCluster(w.model, name: "B", push: false)
    // Neustart der App: Die Auswahl bleibt, der neue Cluster ist dabei.
    let again = try watchRig(makeModel())
    await again.feed.publish().value
    XCTAssertEqual(again.channel.payloads.last?.clusters.map(\.id), [b])
    again.feed.select(a, true)
    await again.feed.publish().value
    XCTAssertEqual(again.channel.payloads.last?.clusters.map(\.id), [a, b])
    XCTAssertTrue(again.feed.deselected.isEmpty)
  }

  func testDemoIsMarkedAndEnds() async throws {
    let w = try watchRig(makeModel())
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    w.feed.select(id, true)
    w.session.startDemo()
    defer { w.session.endDemo() }
    await w.feed.publish().value
    let demo = try XCTUnwrap(w.channel.payloads.last)
    XCTAssertTrue(demo.demo)
    XCTAssertEqual(demo.clusters.map(\.name), [DemoScenario.productionName, "Staging", "docker-lab"])
    XCTAssertFalse(demo.clusters.contains { $0.id == id || $0.relay != nil })
    w.session.endDemo()
    // Ohne eigenes Zutun: Das Ende der Demo löst das Senden aus.
    let back = await watchWait { w.channel.payloads.last?.demo == false }
    XCTAssertTrue(back)
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [id])
  }

  /// Ohne Uhr-App passiert nichts, auch in der Ablage; mit ihr geht jeder Wechsel von selbst hinaus.
  func testSendsOnlyWithWatchAppAndOnChanges() async throws {
    let w = try watchRig(makeModel(), connected: false)
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    w.feed.linkChanged(paired: true, installed: false)
    XCTAssertTrue(w.feed.isPaired)
    await w.feed.publish(force: true).value
    XCTAssertEqual(w.channel.calls, [])
    let stored = await w.store.items
    XCTAssertTrue(stored.isEmpty)

    w.feed.linkChanged(paired: true, installed: true)
    let first = await watchWait { w.channel.payloads.count == 1 }
    XCTAssertTrue(first)
    w.model.setState(.live(pulse(status: .green), receivedAt: Date()), for: id)
    let change = await watchWait { w.channel.payloads.last?.clusters.first?.reading?.light == .green }
    XCTAssertTrue(change)
  }

  /// Ein früherer Start der App, der einen Cluster gesendet hat; seine Ablage übernimmt der nächste.
  private func sentBefore() async throws -> (id: UUID, store: MemorySecrets) {
    let w = try watchRig(makeModel())
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [id])
    return (id, w.store)
  }

  private func holds(_ store: MemorySecrets, _ id: UUID) async -> Bool {
    await store.items.values.contains { String(decoding: $0, as: UTF8.self).contains(id.uuidString) }
  }

  /// Neue Sitzung auf dieser Ablage, deren Keychain noch nicht gelesen werden darf: Eine Nachfrage der Uhr sendet nichts.
  private func askedTooEarly(_ store: MemorySecrets) async throws -> WatchRig {
    let w = try watchRig(makeModel(), store: store)
    await w.feed.received(.need).value
    await w.feed.publish(force: true).value
    XCTAssertEqual(w.channel.calls, [])
    return w
  }

  /// Keychain nach einer Neuinstallation noch nicht geleert: Der alte Stand geht nicht hinaus, auch nicht auf Nachfrage.
  func testNothingIsSentBeforeTheKeychainIsWiped() async throws {
    let old = try await sentBefore()
    clusterStore = MemoryClusterStore(missing: true)
    wiper.fail = true
    _ = try await askedTooEarly(old.store)
  }

  func testNeedWaitsUntilTheListIsReadable() async throws {
    let old = try await sentBefore()
    clusterStore.failLoad = true
    let w = try await askedTooEarly(old.store)
    clusterStore.failLoad = false
    w.model.sceneBecameActive()
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.map { $0.clusters.map(\.id) }, [[old.id]], "unverändert, aber angefragt")
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.count, 1)
  }

  func testForgetWaitsUntilTheListIsReadable() async throws {
    let old = try await sentBefore()
    clusterStore.failLoad = true
    let w = try watchRig(makeModel(), connected: false, store: old.store)
    w.feed.linkChanged(paired: true, installed: false)
    await w.feed.publish().value
    var kept = await holds(old.store, old.id)
    XCTAssertTrue(kept)
    clusterStore.failLoad = false
    w.model.sceneBecameActive()
    await w.feed.publish().value
    kept = await holds(old.store, old.id)
    XCTAssertFalse(kept)
    XCTAssertEqual(w.channel.calls, [.clear])
  }

  /// Abgewählt, bevor die Liste lesbar war: Die nachgeholte Nachfrage endet mit dem aktuellen Stand.
  func testHeldNeedEndsWithTheCurrentSelection() async throws {
    let old = try await sentBefore()
    clusterStore.failLoad = true
    let w = try await askedTooEarly(old.store)
    w.feed.select(old.id, false)
    clusterStore.failLoad = false
    w.model.sceneBecameActive()
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters, [])
  }

  /// Das Senden einer Abwahl scheiterte an der Keychain, dann fragt die Uhr nach: Der aktuelle Stand hat das letzte Wort.
  func testNeedEndsWithTheCurrentSelection() async throws {
    let log = LoggedSecrets(), rig = pushRig(.available(try pushConfig(1)))
    let w = try watchRig(makeModel(push: PushEnvironment(
      vault: PushVault(store: log), relay: rig.relay, access: rig.access, configSource: { _, _ in rig.agent })))
    await w.model.didReceiveAPNsToken(apnsToken)
    let a = try await addCluster(w.model, name: "A", push: true)
    let b = try await addCluster(w.model, name: "B", push: false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a, b])
    await log.lock(true)
    w.feed.select(b, false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a, b], "Abwahl noch nicht gesendet")
    await log.lock(false)
    await w.feed.received(.need).value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a])
  }

  /// Gesendet, dann Uhr-App weg, während die Ablage der Uhr nicht beschreibbar ist: Das Vergessen steht noch aus.
  private func forgetFailed() async throws -> (model: AppModel, feed: WatchFeed, channel: FakeWatchChannel, log: LoggedSecrets, id: UUID, session: AppSession) {
    let channel = FakeWatchChannel(), log = LoggedSecrets(), session = AppSession(real: makeModel())
    session.connectWatch(WatchPublisher(channel: channel, store: log))
    let feed = try XCTUnwrap(session.watch)
    feed.linkChanged(paired: true, installed: true)
    let id = try await addCluster(session.real, name: "Produktion", push: false)
    await feed.publish().value
    XCTAssertEqual(channel.payloads.last?.clusters.map(\.id), [id])
    await log.lock(true)
    feed.linkChanged(paired: true, installed: false)
    await feed.publish().value
    let kept = await log.items.values.contains { String(decoding: $0, as: UTF8.self).contains(id.uuidString) }
    XCTAssertTrue(kept)
    return (session.real, feed, channel, log, id, session)
  }

  func testFailedForgetIsRetried() async throws {
    let w = try await forgetFailed()
    await w.log.lock(false)
    await w.feed.publish().value
    let kept = await w.log.items.values.contains { String(decoding: $0, as: UTF8.self).contains(w.id.uuidString) }
    XCTAssertFalse(kept)
    XCTAssertEqual(w.channel.calls.last, .clear)
    let count = w.channel.calls.count
    await w.feed.publish().value
    XCTAssertEqual(w.channel.calls.count, count, "erledigt")
  }

  /// Uhr-App wieder da, bevor das Vergessen gelang: Es läuft vor dem ersten neuen Paket und danach nie mehr.
  func testLateForgetNeverTouchesNewContent() async throws {
    let w = try await forgetFailed()
    let before = w.channel.payloads.count, at = Date()
    await w.log.lock(false)
    // Ab hier ohne Pause: Alle Anlässe sind eingereiht, bevor das Vergessen läuft.
    w.model.setState(.live(pulse(status: .green), receivedAt: at), for: w.id)
    w.feed.linkChanged(paired: true, installed: true)
    w.model.setState(.noConnection, for: w.id)
    w.feed.publish()
    await w.feed.publish().value
    XCTAssertGreaterThan(w.channel.payloads.count, before)
    XCTAssertEqual(w.channel.payloads.last?.clusters.first?.reading, WidgetReading(light: .green, at: at))
    XCTAssertNotEqual(w.channel.calls.last, .clear)
    let kept = await w.log.items.values.contains { String(decoding: $0, as: UTF8.self).contains(w.id.uuidString) }
    XCTAssertTrue(kept)
  }

  /// Ein unlesbarer Push-Eintrag hält die Übertragung nicht auf; eine gesperrte Keychain schon.
  func testBrokenPushEntryDoesNotBlockOtherClusters() async throws {
    let cfg = try pushConfig(1), log = LoggedSecrets(), rig = pushRig(.available(cfg))
    let w = try watchRig(makeModel(push: PushEnvironment(
      vault: PushVault(store: log), relay: rig.relay, access: rig.access, configSource: { _, _ in rig.agent })))
    await w.model.didReceiveAPNsToken(apnsToken)
    let a = try await addCluster(w.model, name: "A", push: true)
    let b = try await addCluster(w.model, name: "B", push: false)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a, b])
    XCTAssertNotNil(w.channel.payloads.last?.clusters.first?.relay)
    await w.model.remove(b)
    await log.lock(true)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a, b], "gesperrt: später noch einmal")
    await log.lock(false)
    try await log.save(Data("kaputt".utf8), account: "push.entry." + cfg.clusterID)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [a])
    XCTAssertNil(w.channel.payloads.last?.clusters.first?.relay)
  }

  func testSwitchedWatchGetsTheLastContent() async throws {
    let w = try watchRig(makeModel())
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    await w.feed.publish().value
    let count = w.channel.payloads.count
    await w.feed.watchSwitched().value
    XCTAssertEqual(w.channel.payloads.count, count + 1)
    XCTAssertEqual(w.channel.payloads.last?.clusters.map(\.id), [id])
  }

  func testAckThroughTheFeedClears() async throws {
    let w = try watchRig(makeModel())
    await w.feed.publish().value
    let sent = try XCTUnwrap(w.channel.payloads.last)
    await w.feed.received(.ack(seq: sent.seq, epoch: sent.epoch)).value
    XCTAssertEqual(w.channel.calls.last, .clear)
  }

  /// Der Gang in den Hintergrund schickt den letzten Stand auch vor Ablauf der 5 Minuten.
  func testBackgroundSendsTheLatestReading() async throws {
    let w = try watchRig(makeModel())
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    let at = Date().addingTimeInterval(-20)
    w.model.setState(.live(pulse(status: .green), receivedAt: at), for: id)
    await w.feed.publish().value
    w.model.setState(.live(pulse(status: .green), receivedAt: at + 15), for: id)
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.clusters.first?.reading?.at, at)
    w.session.sceneEnteredBackground()
    await w.feed.publish().value  // läuft erst nach dem Senden aus dem Hintergrund
    XCTAssertEqual(w.channel.payloads.last?.clusters.first?.reading?.at, at + 15)
  }

  /// Demo offen und App im Hintergrund: Die Uhr bekommt die eigenen Cluster, sonst bliebe ein echtes Rot verdeckt.
  func testBackgroundDuringTheDemoSendsTheRealClusters() async throws {
    let w = try watchRig(makeModel())
    let id = try await addCluster(w.model, name: "Produktion", push: false)
    w.model.setState(.live(pulse(status: .red), receivedAt: Date()), for: id)
    w.session.startDemo()
    defer { w.session.endDemo() }
    await w.feed.publish().value
    XCTAssertEqual(w.channel.payloads.last?.demo, true)
    w.session.sceneEnteredBackground()
    // Auch ein später Wechsel im Demo-Modell holt die Beispiele nicht zurück.
    await w.feed.publish().value
    let real = try XCTUnwrap(w.channel.payloads.last)
    XCTAssertFalse(real.demo)
    XCTAssertEqual(real.clusters.map(\.id), [id])
    XCTAssertEqual(real.clusters.first?.reading?.light, .red)
    w.session.sceneBecameActive()
    let back = await watchWait { w.channel.payloads.last?.demo == true }
    XCTAssertTrue(back, "wieder im Vordergrund")
  }

  /// Die Uhr zeigt dann eigene Cluster: „Auf dem iPhone zeigen“ muss sie auch während der Demo kennen.
  func testOpenKnowsRealClustersDuringTheDemo() async throws {
    let session = AppSession(real: makeModel()), notices = FakeNoticeCenter()
    session.connectWatch(WatchPublisher(channel: FakeWatchChannel(), store: MemorySecrets()), notices: notices)
    let id = try await addCluster(session.real, name: "Produktion", push: false)
    session.startDemo()
    defer { session.endDemo() }
    session.sceneEnteredBackground()
    let answer = await session.watch?.open(id)
    XCTAssertEqual(answer, .shown)
    XCTAssertEqual(notices.delivered.map(\.clusterID), [id])
  }

  /// Gespeichert bleiben nur bekannte Cluster, aber nie anhand einer noch nicht gelesenen Liste.
  func testDeselectionForgetsRemovedClustersButNotWithAnUnreadableList() async throws {
    let w = try watchRig(makeModel())
    let a = try await addCluster(w.model, name: "A", push: false)
    let b = try await addCluster(w.model, name: "B", push: false)
    w.feed.select(a, false)
    clusterStore.failLoad = true
    let unreadable = try watchRig(makeModel())
    unreadable.feed.select(b, false)
    func saved() -> Set<String> { Set(defaults.stringArray(forKey: WatchFeed.deselectedKey) ?? []) }
    XCTAssertEqual(saved(), [a.uuidString, b.uuidString])
    clusterStore.failLoad = false
    let again = try watchRig(makeModel())
    await again.model.remove(a)
    again.feed.select(b, false)
    XCTAssertEqual(saved(), [b.uuidString])
  }

  func testWatchTextsExistInBothLanguages() {
    let keys = [
      "watch.title", "watch.clusters", "watch.clustersFooter", "watch.phoneOnly", "watch.notifications", "watch.notificationsText",
      "watch.face", "watch.faceText",
    ]
    for lang in ["de", "en"] { for k in keys { XCTAssertNotEqual(L10n.string(k, language: lang), k) } }
    XCTAssertEqual(L10n.format("watch.updateNodes %lld %lld", 3, 14, language: "de"), "3 von 14 Nodes")
    XCTAssertEqual(L10n.format("watch.updateNodes %lld %lld", 3, 14, language: "en"), "3 of 14 nodes")
  }
}
