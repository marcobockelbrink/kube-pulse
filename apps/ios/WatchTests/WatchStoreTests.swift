import KubePulseCore
import Synchronization
import WatchConnectivity
import XCTest

@testable import KubePulseWatch

actor MemoryStore: TokenStorage {
  var items: [String: Data] = [:]
  var locked = false
  /// Was ein anderer Prozess ablegt, unmittelbar bevor dieses Konto das nächste Mal geschrieben wird.
  private var racing: (before: String, account: String, data: Data)?
  func race(before: String, account: String, data: Data) { racing = (before, account, data) }
  func save(_ data: Data, account: String) throws {
    if locked { throw SecureStorageError.locked }
    if let r = racing, r.before == account {
      items[r.account] = r.data
      racing = nil
    }
    items[account] = data
  }
  func load(account: String) throws -> Data? {
    if locked { throw SecureStorageError.locked }
    return items[account]
  }
  func delete(account: String) throws {
    if locked { throw SecureStorageError.locked }
    items[account] = nil
  }
  func lock(_ on: Bool) { locked = on }
  /// Alles Abgelegte als Text (JSON), für „steht nicht mehr darin“.
  var text: String { items.values.map { String(decoding: $0, as: UTF8.self) }.joined(separator: "\n") }
}

/// Relay-Attrappe: zählt Anfragen je Kennung.
actor FakeRelay {
  private(set) var asked: [String] = []
  var answer: @Sendable (WatchRelayAccess) async throws -> ClusterRelayState
  init(_ answer: @escaping @Sendable (WatchRelayAccess) async throws -> ClusterRelayState) { self.answer = answer }
  func set(_ a: @escaping @Sendable (WatchRelayAccess) async throws -> ClusterRelayState) { answer = a }
  func state(_ a: WatchRelayAccess) async throws -> ClusterRelayState {
    asked.append(a.clusterID)
    return try await answer(a)
  }
}

final class Clock: @unchecked Sendable {
  private let lock = NSLock()
  private var t = Date(timeIntervalSince1970: 1_766_500_000)
  var now: Date { lock.withLock { t } }
  func advance(_ s: TimeInterval) { lock.withLock { t += s } }
}

/// Lässt eine Attrappe warten, bis der Test sie freigibt.
actor Latch {
  private var open = false
  private var waiting: [CheckedContinuation<Void, Never>] = []
  func wait() async { if !open { await withCheckedContinuation { waiting.append($0) } } }
  func release() {
    open = true
    waiting.forEach { $0.resume() }
    waiting = []
  }
}

let prodRelay = "00112233445566778899aabbccddeeff"
let labRelay = "ffeeddccbbaa99887766554433221100"

func watchAccess(_ relayID: String, key: UInt8 = 1) -> WatchRelayAccess {
  WatchRelayAccess(url: URL(string: "https://relay.example.org")!, clusterID: relayID, deviceID: "geraet", readKey: Data(repeating: key, count: 32))
}

func watchCluster(
  _ id: UUID = UUID(), _ name: String = "prod-1", _ light: WidgetLight = .yellow, at: Date, faults: [WatchFault] = [], more: Int = 0,
  update: String? = nil, relay: WatchRelayAccess? = nil
) -> WatchCluster {
  WatchCluster(id: id, name: name, reading: WidgetReading(light: light, at: at), faults: faults, moreFaults: more, faultsAt: at, updateText: update, relay: relay)
}

func packed(_ epoch: UUID, _ seq: Int, _ clusters: [WatchCluster], demo: Bool = false) throws -> Data {
  try JSONEncoder().encode(WatchPayload(epoch: epoch, seq: seq, demo: demo, clusters: clusters))
}

final class WatchStoreTests: XCTestCase {
  private let clock = Clock(), memory = MemoryStore(), epoch = UUID()
  private let faults = [WatchFault(subject: "api", text: "stürzt ab")]

  private func make(_ relay: FakeRelay, writer: WatchStore.Writer = .app) -> WatchStore {
    let clock = clock
    return WatchStore(store: memory, fetch: { try await relay.state($0) }, now: { clock.now }, writer: writer)
  }

  /// Relay, der jetzt diese Farbe meldet.
  private func reporting(_ light: Light, updating: Bool = false) -> FakeRelay {
    let clock = clock
    return FakeRelay { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: light, updating: updating) }
  }

  private var offline: FakeRelay { FakeRelay { _ in throw PushError.offline } }

  private func light(_ rows: [(WatchCluster, WidgetCluster)], _ id: UUID) -> WidgetLight? {
    rows.first { $0.0.id == id }?.1.status(at: clock.now).light
  }

  func testAcceptReplacesAndDeletes() async throws {
    let store = make(reporting(.red)), prod = UUID(), lab = UUID()
    let ack = try await store.accept(try packed(epoch, 1, [
      watchCluster(prod, "prod-1", at: clock.now, faults: faults, relay: watchAccess(prodRelay, key: 7)),
      watchCluster(lab, "labor", .green, at: clock.now, relay: watchAccess(labRelay)),
    ]))
    XCTAssertEqual(ack.epoch, epoch)
    XCTAssertEqual(ack.seq, 1)
    let both = await store.load()
    XCTAssertEqual(both.map(\.0.id), [prod, lab])
    XCTAssertEqual(light(both, lab), .red)

    _ = try await store.accept(try packed(epoch, 2, [watchCluster(lab, "labor", .green, at: clock.now, relay: watchAccess(labRelay))]))
    let left = await store.load().map(\.0.id)
    XCTAssertEqual(left, [lab])
    let text = await memory.text
    XCTAssertFalse(text.isEmpty)
    for gone in [prod.uuidString, "prod-1", "stürzt ab", prodRelay, Data(repeating: 7, count: 32).base64EncodedString()] {
      XCTAssertFalse(text.contains(gone))
    }

    // Leere Liste: alles weg, auch die Ablesungen; die Bestätigung nennt das neue Paket.
    let last = try await store.accept(try packed(epoch, 3, []))
    XCTAssertEqual(last.seq, 3)
    let rest = await memory.text
    XCTAssertFalse(rest.contains(lab.uuidString))
    let content = await store.content(fetching: false)
    XCTAssertEqual(content.source, .phone)
    XCTAssertTrue(content.clusters.isEmpty)
  }

  func testOlderSeqIsIgnored() async throws {
    let store = make(offline), a = UUID(), b = UUID()
    _ = try await store.accept(try packed(epoch, 5, [watchCluster(a, at: clock.now)]))
    for seq in [4, 5] {
      let ack = try await store.accept(try packed(epoch, seq, [watchCluster(b, at: clock.now)]))
      XCTAssertEqual(ack.seq, 5)
      let ids = await store.load().map(\.0.id)
      XCTAssertEqual(ids, [a])
    }
  }

  func testNewEpochReplacesEverything() async throws {
    let relay = reporting(.red), store = make(relay), face = make(relay, writer: .face), old = UUID(), kept = UUID(), new = UUID()
    _ = try await store.accept(try packed(epoch, 9, [
      watchCluster(old, at: clock.now), watchCluster(kept, .init("labor"), .green, at: clock.now, relay: watchAccess(labRelay)),
    ]))
    _ = await store.load()
    clock.advance(61)
    _ = await face.load()
    await relay.set { _ in throw PushError.offline }
    let ack = try await store.accept(try packed(new, 1, [watchCluster(kept, "labor", .green, at: clock.now, relay: watchAccess(labRelay))]))
    XCTAssertEqual(ack.epoch, new)
    XCTAssertEqual(ack.seq, 1)
    let rows = await store.load()
    XCTAssertEqual(rows.map(\.0.id), [kept])
    XCTAssertEqual(light(rows, kept), .green, "auch die Ablesungen der alten Installation sind weg")
  }

  func testFetchDuringAcceptIsDropped() async throws {
    let started = expectation(description: "Abfrage läuft"), go = Latch(), clock = clock, prod = UUID(), lab = UUID()
    let relay = FakeRelay { a in
      if a.clusterID == prodRelay {
        started.fulfill()
        await go.wait()
      }
      return ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .red)
    }
    let store = make(relay)
    let stays = watchCluster(lab, "labor", .green, at: clock.now)
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(prod, at: clock.now, relay: watchAccess(prodRelay)), stays]))
    async let loading = store.load()
    await fulfillment(of: [started], timeout: 10)
    _ = try await store.accept(try packed(epoch, 2, [stays]))
    await go.release()
    let ids = await loading.map(\.0.id)
    XCTAssertEqual(ids, [lab])
    let text = await memory.text
    XCTAssertTrue(text.contains(lab.uuidString))
    XCTAssertFalse(text.contains(prod.uuidString))
  }

  /// Das Zifferblatt (eigener Prozess) legt noch ein neueres Ergebnis ab, während die App das Paket ohne `prod` übernimmt.
  func testFaceResultDuringRemovalSurvives() async throws {
    let clock = clock, prod = UUID(), lab = UUID(), relay = reporting(.green), store = make(relay), face = make(relay, writer: .face)
    let stays = watchCluster(lab, "labor", .green, at: clock.now, relay: watchAccess(labRelay))
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(prod, at: clock.now, relay: watchAccess(prodRelay, key: 7)), stays]))
    _ = await store.load()
    clock.advance(61)
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .red) }
    _ = await face.load()
    let late = await memory.items["watch.relay.face"]
    try await memory.delete(account: "watch.relay.face")
    await memory.race(before: "watch.payload", account: "watch.relay.face", data: try XCTUnwrap(late))

    _ = try await store.accept(try packed(epoch, 2, [stays]))
    let rows = await store.content(fetching: false).clusters
    XCTAssertEqual(rows.map(\.0.id), [lab])
    XCTAssertEqual(light(rows, lab), .red, "das jüngere Ergebnis bleibt")
    // Bis das Zifferblatt selbst aufräumt, bleibt vom entfernten Cluster nur die Kennung mit Farbe und Zeiten.
    let left = await memory.text
    for gone in ["prod-1", prodRelay, Data(repeating: 7, count: 32).base64EncodedString()] { XCTAssertFalse(left.contains(gone)) }

    let seen = await face.content(fetching: false).clusters
    XCTAssertEqual(light(seen, lab), .red)
    let text = await memory.text
    XCTAssertFalse(text.contains(prod.uuidString), "das Zifferblatt räumt sein Konto beim nächsten Laden auf")

    // Kein Cluster mehr: Die App löscht auch das Konto des Zifferblatts.
    _ = try await store.accept(try packed(epoch, 3, []))
    let face3 = await memory.items["watch.relay.face"]
    XCTAssertNil(face3)
  }

  /// Nach einem 429 so lange Pause, wie der Relay sagt, mindestens 60 s und höchstens eine Stunde; ohne Angabe 10 min.
  func testRateLimitPausesThisCluster() async throws {
    for (named, pause) in [(nil, 600.0), (5, 60), (300, 300), (86_400, 3600)] as [(TimeInterval?, TimeInterval)] {
      let clock = clock, memory = MemoryStore(), id = UUID(), lab = UUID()
      let relay = FakeRelay { a in
        if a.clusterID == prodRelay { throw PushError.rateLimited(retryAfter: named) }
        return ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .green)
      }
      func make(_ writer: WatchStore.Writer) -> WatchStore {
        WatchStore(store: memory, fetch: { try await relay.state($0) }, now: { clock.now }, writer: writer)
      }
      func asked(_ c: String) async -> Int { await relay.asked.filter { $0 == c }.count }
      let store = make(.app)
      _ = try await store.accept(try packed(UUID(), 1, [
        watchCluster(id, at: clock.now, relay: watchAccess(prodRelay)), watchCluster(lab, at: clock.now, relay: watchAccess(labRelay)),
      ]))
      _ = await store.load()
      clock.advance(pause - 1)
      // Auch nach einem Neustart und im anderen Prozess.
      _ = await store.load()
      let rows = await make(.face).load()
      XCTAssertEqual(light(rows, id), .yellow, "der letzte Stand bleibt")
      var n = await asked(prodRelay)
      XCTAssertEqual(n, 1, "genannt: \(String(describing: named))")
      if pause > 60 {
        let others = await asked(labRelay)
        XCTAssertEqual(others, 2, "der andere Cluster macht keine Pause")
      }
      clock.advance(1)
      _ = await store.load()
      n = await asked(prodRelay)
      XCTAssertEqual(n, 2, "genannt: \(String(describing: named))")
    }
  }

  /// Uhr zurückgestellt: Die Pause dauert trotzdem nie länger als eine Stunde.
  func testRateLimitPauseEndsWhenTheClockIsSetBack() async throws {
    let relay = FakeRelay { _ in throw PushError.rateLimited(retryAfter: 3600) }, store = make(relay)
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(at: clock.now, relay: watchAccess(prodRelay))]))
    _ = await store.load()
    clock.advance(-7200)
    _ = await store.load()
    let n = await relay.asked.count
    XCTAssertEqual(n, 2)
  }

  func testGreenDeletesFaults() async throws {
    for (healthy, updating) in [(Light.green, false), (.yellow, true)] {
      let relay = offline, store = make(relay), id = UUID(), epoch = UUID(), clock = clock
      let sent = watchCluster(id, at: clock.now, faults: faults, more: 2, relay: watchAccess(prodRelay))
      _ = try await store.accept(try packed(epoch, 1, [sent]))
      let first = await store.load()
      XCTAssertEqual(first.first?.0.faults, faults)

      clock.advance(61)
      await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: healthy, updating: updating) }
      let ok = await store.load()
      XCTAssertEqual(ok.first?.0.faults, [])
      XCTAssertEqual(ok.first?.0.moreFaults, 0)
      let text = await memory.text
      XCTAssertFalse(text.contains("stürzt ab"))

      clock.advance(61)
      await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .yellow) }
      let again = await store.load()
      XCTAssertEqual(light(again, id), .yellow)
      XCTAssertEqual(again.first?.0.faults, [])

      // Dasselbe Paket noch einmal (`need`): Die Texte gehören weiter zum alten Gelb.
      _ = try await store.accept(try packed(epoch, 2, [sent]))
      let resent = await store.load()
      XCTAssertEqual(resent.first?.0.faults, [])
      // Neue Fehler nach dem Grün gelten.
      _ = try await store.accept(try packed(epoch, 3, [watchCluster(id, at: clock.now, faults: faults, relay: watchAccess(prodRelay))]))
      let fresh = await store.load()
      XCTAssertEqual(fresh.first?.0.faults, faults)
    }
  }

  /// Ein Grün, das der Cluster vor den Fehlern meldete, löscht sie nicht.
  func testOlderGreenKeepsFaults() async throws {
    let clock = clock, id = UUID(), before = clock.now.addingTimeInterval(-300)
    let store = make(FakeRelay { _ in ClusterRelayState(sleep: nil, lastReport: before, signedOff: nil, status: .green) })
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(id, at: clock.now, faults: faults, relay: watchAccess(prodRelay))]))
    clock.advance(1)
    let rows = await store.load()
    XCTAssertEqual(light(rows, id), .yellow)
    XCTAssertEqual(rows.first?.0.faults, faults)
  }

  func testUnknownVersionKeepsOldData() async throws {
    let store = make(offline), id = UUID()
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(id, at: clock.now)]))
    var other = WatchPayload(epoch: UUID(), seq: 1, demo: false, clusters: [])
    other.version = 2
    for data in [try JSONEncoder().encode(other), Data("quatsch".utf8)] {
      do {
        _ = try await store.accept(data)
        XCTFail("muss abgelehnt werden")
      } catch {}
    }
    let ids = await store.load().map(\.0.id)
    XCTAssertEqual(ids, [id])
  }

  func testUnauthorizedFallsBackToPhone() async throws {
    let clock = clock, id = UUID(), lab = UUID()
    let relay = FakeRelay { a in
      if a.clusterID == prodRelay { throw PushError.unauthorized }
      return ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .green)
    }
    let store = make(relay)
    func send(_ seq: Int, key: UInt8) async throws {
      _ = try await store.accept(try packed(epoch, seq, [
        watchCluster(id, at: clock.now, relay: watchAccess(prodRelay, key: key)), watchCluster(lab, at: clock.now, relay: watchAccess(labRelay)),
      ]))
    }
    func asked() async -> Int { await relay.asked.filter { $0 == prodRelay }.count }
    try await send(1, key: 1)
    let rows = await store.load()
    XCTAssertEqual(light(rows, id), .yellow)
    XCTAssertEqual(light(rows, lab), .green, "der andere Cluster wird trotzdem gelesen")

    // Ein neues Paket mit demselben Schlüssel ändert nichts.
    clock.advance(1800)
    try await send(2, key: 1)
    _ = await store.load()
    clock.advance(1799)
    _ = await store.load()
    var n = await asked()
    XCTAssertEqual(n, 1)
    clock.advance(1)
    _ = await store.load()
    n = await asked()
    XCTAssertEqual(n, 2, "nach einer Stunde wieder")
    try await send(3, key: 2)
    _ = await store.load()
    n = await asked()
    XCTAssertEqual(n, 3, "neuer Schlüssel sofort")
  }

  func testOfflineBecomesGrey() async throws {
    let store = make(offline), id = UUID()
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(id, "prod-1", .green, at: clock.now, relay: watchAccess(prodRelay))]))
    clock.advance(3600)
    let edge = await store.load()
    XCTAssertEqual(light(edge, id), .green)
    clock.advance(1)
    let rows = await store.load()
    XCTAssertEqual(light(rows, id), .stale)
  }

  func testReuseWithin60s() async throws {
    let relay = reporting(.green), store = make(relay), face = make(relay, writer: .face)
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(at: clock.now, relay: watchAccess(prodRelay))]))
    async let a = store.load()
    async let b = store.load()
    _ = await (a, b)
    clock.advance(59)
    // Auch das Zifferblatt (eigener Prozess, eigenes Konto) fragt nicht noch einmal und sieht dieselbe Farbe.
    let seen = await face.load()
    XCTAssertEqual(seen.first?.1.status(at: clock.now).light, .green)
    var n = await relay.asked.count
    XCTAssertEqual(n, 1)
    clock.advance(1)
    _ = await face.load()
    _ = await store.load()
    n = await relay.asked.count
    XCTAssertEqual(n, 2)
  }

  /// App und Zifferblatt schreiben nie dasselbe Konto; das Paket schreibt nur die App.
  func testEachAccountHasOneWriter() async throws {
    let relay = offline, app = make(relay), face = make(relay, writer: .face), clock = clock, id = UUID()
    _ = try await app.accept(try packed(epoch, 1, [watchCluster(id, at: clock.now, faults: faults, relay: watchAccess(prodRelay))]))
    let before = await memory.items
    clock.advance(1)
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .green) }
    let shown = await face.load()
    XCTAssertEqual(shown.first?.0.faults, [], "das Zifferblatt blendet die Texte aus")
    let after = await memory.items
    XCTAssertEqual(after.filter { before[$0.key] != nil }, before)
    XCTAssertEqual(after.count, before.count + 1)
    // Wieder gelb, bevor die App je lief: Das Grün dazwischen zählt trotzdem.
    clock.advance(61)
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .yellow) }
    let again = await face.load()
    XCTAssertEqual(light(again, id), .yellow)
    XCTAssertEqual(again.first?.0.faults, [])
    // Die App löscht sie dann aus der Ablage.
    _ = await app.load()
    let text = await memory.text
    XCTAssertFalse(text.contains("stürzt ab"))
  }

  /// Uhr zurückgestellt: Eine Antwort aus der Zukunft verdeckt den Stand vom iPhone nicht und wird neu geholt.
  func testAnswerFromTheFutureIsIgnored() async throws {
    let clock = clock, id = UUID(), relay = reporting(.red), store = make(relay)
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(id, "prod-1", .green, at: clock.now.addingTimeInterval(-7200), relay: watchAccess(prodRelay))]))
    _ = await store.load()
    clock.advance(-7200)
    await relay.set { _ in throw PushError.offline }
    let rows = await store.load()
    XCTAssertEqual(light(rows, id), .green)
    let n = await relay.asked.count
    XCTAssertEqual(n, 2)
  }

  /// Die Uhr ging vor, als der Cluster grün war: Diese Zeit darf spätere Grün-Meldungen nicht verdrängen.
  func testGreenFromTheFutureDoesNotBlockLaterGreen() async throws {
    let clock = clock, id = UUID(), relay = reporting(.green), store = make(relay), face = make(relay, writer: .face)
    func send(_ seq: Int) async throws {
      _ = try await store.accept(try packed(epoch, seq, [watchCluster(id, at: clock.now, faults: faults, relay: watchAccess(prodRelay))]))
    }
    try await send(1)
    clock.advance(7200)
    _ = await face.load()
    clock.advance(-7100)
    try await send(2)
    clock.advance(61)
    let seen = await face.load()
    XCTAssertEqual(seen.first?.0.faults, [])
    _ = await store.load()
    let text = await memory.text
    XCTAssertFalse(text.contains("stürzt ab"))
  }

  /// Demo an und aus, danach dasselbe Paket mit den alten Texten: Das Grün davor gilt weiter.
  func testDemoKeepsSettledFaultsSettled() async throws {
    let clock = clock, id = UUID(), relay = reporting(.green), store = make(relay)
    let sent = watchCluster(id, at: clock.now, faults: faults, relay: watchAccess(prodRelay))
    _ = try await store.accept(try packed(epoch, 1, [sent]))
    clock.advance(61)
    _ = await store.load()
    let demo = UUID()
    _ = try await store.accept(try packed(epoch, 2, [watchCluster(demo, at: clock.now, faults: faults)], demo: true))
    let shown = await store.load()
    XCTAssertEqual(shown.map(\.0.id), [demo])
    XCTAssertEqual(shown.first?.0.faults, faults)
    clock.advance(61)
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .yellow) }
    _ = try await store.accept(try packed(epoch, 3, [sent]))
    let back = await store.load()
    XCTAssertEqual(light(back, id), .yellow)
    XCTAssertEqual(back.first?.0.faults, [])
  }

  func testDemoKeepsThePauseAfter401() async throws {
    let relay = FakeRelay { _ in throw PushError.unauthorized }, store = make(relay)
    let sent = watchCluster(at: clock.now, relay: watchAccess(prodRelay))
    _ = try await store.accept(try packed(epoch, 1, [sent]))
    _ = await store.load()
    _ = try await store.accept(try packed(epoch, 2, [], demo: true))
    _ = await store.load()
    _ = try await store.accept(try packed(epoch, 3, [sent]))
    clock.advance(3599)
    _ = await store.load()
    let n = await relay.asked.count
    XCTAssertEqual(n, 1)
  }

  func testNewKeyKeepsSettledFaultsSettled() async throws {
    let clock = clock, id = UUID(), relay = reporting(.green), store = make(relay), start = clock.now
    func send(_ seq: Int, key: UInt8) async throws {
      _ = try await store.accept(try packed(epoch, seq, [watchCluster(id, at: start, faults: faults, relay: watchAccess(prodRelay, key: key))]))
    }
    try await send(1, key: 1)
    clock.advance(61)
    _ = await store.load()
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .yellow) }
    try await send(2, key: 2)
    let rows = await store.load()
    XCTAssertEqual(light(rows, id), .yellow, "neuer Schlüssel fragt sofort")
    XCTAssertEqual(rows.first?.0.faults, [])
  }

  /// Der Relay kennt die Farbe nach einem Neustart erst wieder mit der nächsten Meldung.
  func testRelayWithoutColourKeepsRed() async throws {
    let clock = clock, id = UUID(), relay = reporting(.red), store = make(relay), start = clock.now
    _ = try await store.accept(try packed(epoch, 1, [watchCluster(id, "prod-1", .green, at: start, relay: watchAccess(prodRelay))]))
    _ = await store.load()
    clock.advance(61)
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: start, signedOff: nil) }
    let rows = await store.load()
    XCTAssertEqual(light(rows, id), .red)
  }
}

/// Meldet wie das echte System auf einem Hintergrundthread, dass das iPhone nicht erreichbar ist.
private final class UnreachablePhone: WCSession {
  override func sendMessage(_ message: [String: Any], replyHandler: (([String: Any]) -> Void)?, errorHandler: ((any Error) -> Void)?) {
    nonisolated(unsafe) let handler = errorHandler
    DispatchQueue.global().async { handler?(PushError.offline) }
  }
}

/// Antwortet auf `sendMessage` wie das echte System auf einem Hintergrundthread. Der Zustand ist statisch: Das Objekt
/// entsteht ohne `init`, eigene Felder wären nicht angelegt.
private final class FakeSession: WCSession {
  enum Behaviour: Sendable { case reply([String: String]), fail(WCError.Code), silence }
  static let state = Mutex<(behaviour: Behaviour, sent: [String: String]?)>((.silence, nil))

  override func sendMessage(_ message: [String: Any], replyHandler: (([String: Any]) -> Void)?, errorHandler: ((any Error) -> Void)?) {
    nonisolated(unsafe) let (reply, fail) = (replyHandler, errorHandler)
    let sent = message as? [String: String]
    let behaviour = Self.state.withLock { s in
      s.sent = sent
      return s.behaviour
    }
    DispatchQueue.global().async {
      switch behaviour {
      case .reply(let r): reply?(r)
      case .fail(let code): fail?(WCError(code))
      case .silence: break
      }
    }
  }
}

@MainActor private final class FakePhone: PhoneChannel {
  var sent: [PhoneMessage] = []
  var latestPayload: Data?
  func send(_ m: PhoneMessage) { sent.append(m) }
  func open(_ id: UUID) async -> OpenResult { .unreachable }
}

@MainActor final class WatchModelTests: XCTestCase {
  private let clock = Clock(), memory = MemoryStore(), phone = FakePhone()
  private var wipes = 0, faceReloads = 0

  private func make(_ fetch: @escaping WatchStore.Fetch = { _ in throw PushError.offline }) -> WatchModel {
    let clock = clock, defaults = UserDefaults(suiteName: "WatchModelTests")!
    defaults.removePersistentDomain(forName: "WatchModelTests")
    return WatchModel(
      store: WatchStore(store: memory, fetch: fetch, now: { clock.now }), phone: phone, defaults: defaults, now: { clock.now },
      wipe: { [weak self] in self?.wipes += 1 }, reloadFace: { [weak self] in self?.faceReloads += 1 })
  }

  /// `init` sperrt das SDK; benutzt werden nur die überschriebenen Methoden.
  nonisolated private func fake<T: WCSession>(_ type: T.Type) throws -> sending T {
    try XCTUnwrap(class_createInstance(type, 0) as? T, "Attrappe \(type) lässt sich nicht anlegen")
  }

  func testEmptyStoreAsksPhone() async throws {
    let model = make()
    model.becameActive()
    await model.refresh()
    XCTAssertEqual(phone.sent, [.need])
    XCTAssertEqual(model.content?.source, .nothing)
    // Keine Schleife: weder beim Neuladen jede Minute noch bei schnellem Auf und Zu.
    clock.advance(300)
    await model.refresh()
    model.becameActive()
    await model.refresh()
    model.becameActive()
    await model.refresh()
    XCTAssertEqual(phone.sent, [.need, .need])
    // „Alles abgewählt“ ist eine Antwort, kein leerer Speicher.
    let epoch = UUID()
    await model.received(try packed(epoch, 1, []))
    clock.advance(300)
    model.becameActive()
    await model.refresh()
    XCTAssertEqual(phone.sent, [.need, .need, .ack(seq: 1, epoch: epoch)])
    XCTAssertEqual(wipes, 1, "Reste einer früheren Installation nur einmal löschen")
  }

  func testUnreadableStoreNeitherAsksNorAcknowledges() async throws {
    let model = make()
    await memory.lock(true)
    model.becameActive()
    await model.refresh()
    await model.received(try packed(UUID(), 1, []))
    await model.received(Data("quatsch".utf8))
    XCTAssertEqual(phone.sent, [])
    XCTAssertEqual(model.content?.source, .unreadable)
  }

  func testPhoneDataShowsBeforeTheRelayAnswers() async throws {
    let go = Latch(), id = UUID(), now = clock.now
    let model = make { _ in
      await go.wait()
      return ClusterRelayState(sleep: nil, lastReport: now, signedOff: nil, status: .red)
    }
    await model.received(try packed(UUID(), 1, [watchCluster(id, "prod-1", .green, at: now, relay: watchAccess(prodRelay))]))
    XCTAssertEqual(model.content?.clusters.first?.1.status(at: now).light, .green)
    await go.release()
    await model.refresh()
    XCTAssertEqual(model.content?.clusters.first?.1.status(at: now).light, .red)
  }

  /// Vor dem ersten Entsperren kam ein Paket: Es liegt noch beim System und wird beim Öffnen nachgeholt.
  func testPayloadMissedWhileLockedIsReadAgain() async throws {
    let model = make(), epoch = UUID(), id = UUID()
    let data = try packed(epoch, 4, [watchCluster(id, at: clock.now)])
    phone.latestPayload = data
    await memory.lock(true)
    await model.received(data)
    model.becameActive()
    await model.refresh()
    XCTAssertEqual(phone.sent, [])
    await memory.lock(false)
    // Auch ohne erneutes Öffnen, sobald die Keychain lesbar ist.
    await model.refresh()
    XCTAssertEqual(phone.sent, [.ack(seq: 4, epoch: epoch)])
    XCTAssertEqual(model.content?.clusters.map(\.0.id), [id])
    await model.refresh()
    XCTAssertEqual(phone.sent.count, 1, "nur einmal je Öffnen")
  }

  /// Neu geladen wird das Zifferblatt nach einem neuen Paket und wenn sich zeigt, was darauf steht, nie im Minutentakt.
  func testFaceReloadsOnlyWhenNeeded() async throws {
    let clock = clock, id = UUID(), epoch = UUID(), relay = FakeRelay { _ in throw PushError.offline }
    let model = make { try await relay.state($0) }
    func answer(_ l: Light) async {
      await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: l) }
    }
    let data = try packed(epoch, 1, [watchCluster(id, "prod-1", .green, at: clock.now, relay: watchAccess(prodRelay))])
    await model.received(data)
    let start = faceReloads
    XCTAssertGreaterThan(start, 0, "neues Paket")
    await model.received(data)
    XCTAssertEqual(faceReloads, start, "dasselbe Paket noch einmal")
    await answer(.green)
    for _ in 0..<5 {
      await model.refresh()
      clock.advance(61)
    }
    XCTAssertEqual(faceReloads, start, "Grün bleibt Grün")
    await answer(.red)
    await model.refresh()
    XCTAssertEqual(faceReloads, start + 1)
    clock.advance(61)
    await model.refresh()
    XCTAssertEqual(faceReloads, start + 1)
    await model.received(try packed(epoch, 2, [], demo: true))
    XCTAssertEqual(faceReloads, start + 2, "auch die Demo räumt das Zifferblatt")
  }

  /// Auch ein neues Paket lädt das Zifferblatt nur neu, wenn sich dort etwas ändert oder der Stand viel länger gilt.
  func testPayloadReloadsTheFaceOnlyWhenNeeded() async throws {
    let clock = clock, id = UUID(), epoch = UUID(), start = clock.now
    let model = make()
    func send(_ seq: Int, _ name: String, _ light: WidgetLight) async throws {
      await model.received(try packed(epoch, seq, [watchCluster(id, name, light, at: clock.now)]))
    }
    try await send(1, "prod-1", .green)
    var n = faceReloads
    try await send(2, "umbenannt", .green)
    for seq in 3...6 {
      clock.advance(280)
      try await send(seq, "umbenannt", .green)
    }
    XCTAssertEqual(clock.now.timeIntervalSince(start), 1120)
    XCTAssertEqual(faceReloads, n, "Name und Zeit stehen nicht darauf")
    clock.advance(80)
    try await send(7, "umbenannt", .green)
    XCTAssertEqual(faceReloads, n + 1, "20 min länger gültig")
    try await send(8, "umbenannt", .red)
    XCTAssertEqual(faceReloads, n + 2, "neue Farbe")
    n = faceReloads
    // Neustart im Hintergrund: Verglichen wird mit dem Gespeicherten.
    let defaults = UserDefaults(suiteName: "WatchModelTests")!
    let again = WatchModel(
      store: WatchStore(store: memory, fetch: { _ in throw PushError.offline }, now: { clock.now }), phone: phone, defaults: defaults,
      now: { clock.now }, wipe: {}, reloadFace: { [weak self] in self?.faceReloads += 1 })
    await again.received(try packed(epoch, 9, [watchCluster(id, "prod-1", .red, at: clock.now)]))
    XCTAssertEqual(faceReloads, n)
  }

  /// Konnte das Zifferblatt selbst nicht laden, holt die App es nach: gleiche Farbe, aber viel länger gültig.
  func testFaceReloadsWhenTheSameColourLastsLonger() async throws {
    let clock = clock, relay = FakeRelay { _ in throw PushError.offline }, start = clock.now
    let model = make { try await relay.state($0) }
    await model.received(try packed(UUID(), 1, [watchCluster(UUID(), "prod-1", .green, at: start, relay: watchAccess(prodRelay))]))
    let before = faceReloads
    clock.advance(600)
    await model.refresh()
    await relay.set { _ in ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .green) }
    // Eine Stunde im Minutentakt offen: alle 20 min einmal, nicht 60-mal.
    var at: [Int] = []
    for minute in 11...70 {
      clock.advance(61)
      let n = faceReloads
      await model.refresh()
      if faceReloads != n { at.append(minute) }
    }
    XCTAssertTrue((3...4).contains(faceReloads - before), "\(at)")
    XCTAssertTrue(at.first.map { $0 <= 21 } ?? false, "\(at)")
  }

  /// Nach einer Neuinstallation steht auf dem Zifferblatt noch das Alte, bis die Keychain geleert ist.
  func testFaceReloadsAfterTheWipe() async {
    let model = make()
    await model.refresh()
    XCTAssertEqual([wipes, faceReloads], [1, 1])
    await model.refresh()
    XCTAssertEqual(faceReloads, 1)
  }

  /// Fehler kommen in beliebiger Reihenfolge: Eine ältere Bestätigung verdrängt die neuere nicht.
  func testOlderFailedAckDoesNotReplaceANewerOne() {
    let epoch = UUID(), first = PhoneMessage.ack(seq: 1, epoch: epoch), second = PhoneMessage.ack(seq: 2, epoch: epoch)
    let newInstall = PhoneMessage.ack(seq: 1, epoch: UUID())
    for (sent, failing) in [([first, second], [second, first]), ([first, second], [first, second]), ([second, newInstall], [newInstall, second])] {
      let waiting = Mutex<[PhoneMessage]>([])
      let outbox = PhoneOutbox(
        cancel: { key in waiting.withLock { $0.removeAll { $0.key == key } } }, transfer: { m in waiting.withLock { $0.append(m) } })
      outbox.queue(.need)
      sent.forEach(outbox.sending)
      failing.forEach(outbox.queue)
      XCTAssertEqual(waiting.withLock { $0 }, [.need, sent[1]])
    }
  }

  /// WatchConnectivity meldet Fehler auf einem Hintergrundthread; das darf nicht abstürzen und nichts verlieren.
  func testUndeliveredMessageIsQueuedOffTheMainThread() async throws {
    let done = expectation(description: "eingereiht")
    let session = try fake(UnreachablePhone.self)
    WatchSession.post(.need, over: session) { m in
      XCTAssertEqual(m, .need)
      XCTAssertFalse(Thread.isMainThread)
      done.fulfill()
    }
    await fulfillment(of: [done], timeout: 10)
  }

  /// Antwort und Fehler kommen auf einem Hintergrundthread; „gezeigt“ heißt es nur, wenn das iPhone das sagt.
  func testOpenAnswersOffTheMainThread() async throws {
    let id = UUID()
    func ask(_ behaviour: FakeSession.Behaviour, limit: Duration = .seconds(15)) async throws -> OpenResult {
      let session = try fake(FakeSession.self)
      FakeSession.state.withLock { $0 = (behaviour, nil) }
      let result = await WatchSession.ask(id, over: session, limit: limit)
      XCTAssertEqual(FakeSession.state.withLock { $0.sent }, ["open": id.uuidString])
      return result
    }
    for (reply, want) in [
      (["open": "shown"], OpenResult.shown), (["open": "off"], .off), (["open": "failed"], .failed), ([:], .failed), (["open": "x"], .failed),
    ] {
      let got = try await ask(.reply(reply))
      XCTAssertEqual(got, want)
    }
    for (code, want) in [
      (WCError.Code.notReachable, OpenResult.unreachable), (.companionAppNotInstalled, .unreachable), (.deliveryFailed, .unreachable),
      (.messageReplyTimedOut, .failed), (.messageReplyFailed, .failed),
    ] {
      let got = try await ask(.fail(code))
      XCTAssertEqual(got, want, "\(code)")
    }
    let silent = try await ask(.silence, limit: .milliseconds(50))
    XCTAssertEqual(silent, .failed, "der Knopf wartet nicht ewig")
  }

  func testMessagesMatchTheProtocol() {
    let epoch = UUID()
    let ack = PhoneMessage.ack(seq: 3, epoch: epoch).dictionary
    XCTAssertEqual(ack.count, 2)
    XCTAssertEqual(ack["ack"] as? Int, 3)
    XCTAssertEqual(ack["epoch"] as? String, epoch.uuidString)
    XCTAssertEqual(PhoneMessage.need.dictionary as? [String: Bool], ["need": true])
    XCTAssertEqual(WatchContext.payload(["p": Data([1])]), Data([1]))
    XCTAssertNil(WatchContext.payload(["ackd": true]))
    XCTAssertNil(WatchContext.payload(["p": "Text"]))
    XCTAssertNil(WatchContext.payload([:]))
  }
}
