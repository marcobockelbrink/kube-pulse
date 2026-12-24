import Foundation
import Testing

@testable import KubePulseKit

private actor MemoryStore: TokenStorage {
  var items: [String: Data] = [:]
  func save(_ data: Data, account: String) { items[account] = data }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

/// Gibt zwischen Lesen und Schreiben andere Vorgänge frei.
private actor SlowStore: TokenStorage {
  var items: [String: Data] = [:]
  private var loads = 0
  func save(_ data: Data, account: String) async { await Task.yield(); items[account] = data }
  func load(account: String) async -> Data? {
    let d = items[account]
    // Unterschiedlich lange, aber immer gleich: Der Test bleibt wiederholbar.
    loads += 1
    for _ in 0..<(loads * 7 % 6) { await Task.yield() }
    return d
  }
  func delete(account: String) { items[account] = nil }
}

private actor Calls {
  var n = 0
  func add() { n += 1 }
}

private final class WidgetClock: @unchecked Sendable {
  private let lock = NSLock()
  private var t: Date
  init(_ t: Date) { self.t = t }
  var now: Date {
    get { lock.withLock { t } }
    set { lock.withLock { t = newValue } }
  }
}

struct WidgetVaultTests {
  let now = Date(timeIntervalSince1970: 1_766_500_000)
  let cid = "00112233445566778899aabbccddeeff"

  private func ready(_ store: MemoryStore, switches: PushSwitches = .defaultNew) async throws -> UUID {
    let id = UUID()
    try await WidgetVault(store: store).put([
      WidgetEntry(id: id, name: "Produktion", relayID: cid, reading: WidgetReading(light: .green, at: now.addingTimeInterval(-600)))
    ])
    let key = Data(repeating: 1, count: 32).base64EncodedString()
    let config = try JSONDecoder().decode(PushClusterConfig.self, from: Data(
      #"{"relayURL":"https://relay.example","clusterID":"\#(cid)","subscribeKey":"\#(key)","detailKey":"\#(key)"}"#.utf8))
    try await PushVault(store: store).put(PushEntry(name: "Produktion", config: config, switches: switches))
    return id
  }

  @Test func fetchesFromRelayAndReuses() async throws {
    let store = MemoryStore(), calls = Calls(), now = now
    _ = try await ready(store)
    let loader = WidgetLoader(store: store, fetch: { _, _ in
      await calls.add()
      return ClusterRelayState(sleep: nil, lastReport: now, signedOff: nil, status: .red)
    }, now: { now }, pause: { _ in })
    #expect(try await loader.load(chosen: nil).first?.status(at: now).light == .red)
    #expect(try await loader.load(chosen: nil).first?.status(at: now).light == .red)
    #expect(await calls.n == 1)
  }

  @Test func relayErrorKeepsLastKnown() async throws {
    let store = MemoryStore(), now = now
    _ = try await ready(store)
    let loader = WidgetLoader(store: store, fetch: { _, _ in throw PushError.offline }, now: { now }, pause: { _ in })
    #expect(try await loader.load(chosen: nil).first?.status(at: now) == WidgetStatus(light: .green, at: now.addingTimeInterval(-600)))
  }

  /// Alle Mitteilungen aus: Die App spricht nicht mit dem Relay, das Widget auch nicht.
  @Test func noRelayContactWithoutSwitches() async throws {
    let store = MemoryStore(), calls = Calls(), now = now
    var off = PushSwitches.defaultNew
    off.red = false; off.yellow = false; off.green = false; off.unreachable = false
    off.cveMin = .off; off.certMin = .off; off.nodeLost = false; off.supportEnd = false
    _ = try await ready(store, switches: off)
    let loader = WidgetLoader(store: store, fetch: { _, _ in
      await calls.add()
      throw PushError.offline
    }, now: { now }, pause: { _ in })
    _ = try await loader.load(chosen: nil)
    #expect(await calls.n == 0)
  }

  @Test func onlyChosenClustersAreAsked() async throws {
    let store = MemoryStore(), calls = Calls(), now = now
    _ = try await ready(store)
    let loader = WidgetLoader(store: store, fetch: { _, _ in
      await calls.add()
      throw PushError.offline
    }, now: { now }, pause: { _ in })
    #expect(try await loader.load(chosen: [UUID()]).isEmpty)
    #expect(await calls.n == 0)
  }

  /// Eine Mitteilung sagt nur „frag nach“: Sie kann verspätet sein und trägt keine Zeit.
  @Test func pushForcesAFreshRead() async throws {
    let store = MemoryStore(), calls = Calls(), clock = WidgetClock(now)
    _ = try await ready(store)
    let loader = WidgetLoader(store: store, fetch: { _, _ in
      await calls.add()
      return ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .yellow)
    }, now: { clock.now }, pause: { _ in })
    _ = try await loader.load(chosen: nil)
    clock.now += 10
    #expect(try await WidgetVault(store: store).mark(pushFor: cid, at: clock.now))
    #expect(try await loader.load(chosen: nil).first?.status(at: clock.now).light == .yellow)
    #expect(await calls.n == 2)
    // Unbekannter oder entfernter Cluster: nichts anlegen.
    #expect(try await !WidgetVault(store: store).mark(pushFor: String(repeating: "f", count: 32), at: now))
  }

  /// Während die Abfrage läuft, schreibt ein anderer eine jüngere Ablesung: Die jüngere bleibt und wird gezeigt.
  @Test func slowAnswerDoesNotReplaceNewer() async throws {
    let store = MemoryStore(), clock = WidgetClock(now), cid = cid
    _ = try await ready(store)
    let loader = WidgetLoader(store: store, fetch: { _, _ in
      let asked = clock.now
      clock.now += 5
      let red = ClusterRelayState(sleep: nil, lastReport: clock.now, signedOff: nil, status: .red)
      try await WidgetVault(store: store).put(WidgetRelayReading(state: red, at: clock.now), relayID: cid)
      clock.now += 3
      return ClusterRelayState(sleep: nil, lastReport: asked, signedOff: nil, status: .green)
    }, now: { clock.now }, pause: { _ in })
    #expect(try await loader.load(chosen: nil).first?.status(at: clock.now).light == .red)
  }

  /// Drei Widgets zugleich: Wer beim Relay scheitert, zeigt, was ein anderes inzwischen gelesen hat.
  @Test func failedReadUsesWhatAnotherWidgetRead() async throws {
    let store = MemoryStore(), now = now, cid = cid
    _ = try await ready(store)
    let loader = WidgetLoader(store: store, fetch: { _, _ in
      let red = ClusterRelayState(sleep: nil, lastReport: now, signedOff: nil, status: .red)
      try await WidgetVault(store: store).put(WidgetRelayReading(state: red, at: now), relayID: cid)
      throw PushError.server
    }, now: { now }, pause: { _ in })
    #expect(try await loader.load(chosen: nil).first?.status(at: now).light == .red)
  }

  /// Viele Widgets schreiben zugleich und in beliebiger Reihenfolge: Am Ende steht immer die jüngste Ablesung.
  @Test func concurrentWritesKeepTheNewest() async throws {
    let store = SlowStore(), now = now, cid = cid
    for round in 0..<20 {
      let base = now.addingTimeInterval(Double(round) * 100)
      await withTaskGroup(of: Void.self) { g in
        for i in (0..<8).map({ ($0 * 5 + round) % 8 }) {
          g.addTask {
            let at = base.addingTimeInterval(Double(i))
            let s = ClusterRelayState(sleep: nil, lastReport: at, signedOff: nil, status: .green)
            try? await WidgetVault(store: store).put(WidgetRelayReading(state: s, at: at), relayID: cid)
          }
        }
      }
      #expect(try await WidgetVault(store: store).relayReading(cid)?.at == base.addingTimeInterval(7))
    }
  }

  @Test func olderReadingNeverReplacesNewer() async throws {
    let vault = WidgetVault(store: MemoryStore())
    func r(_ l: Light, _ at: Date) -> WidgetRelayReading {
      WidgetRelayReading(state: ClusterRelayState(sleep: nil, lastReport: at, signedOff: nil, status: l), at: at)
    }
    try await vault.put(r(.red, now), relayID: cid)
    try await vault.put(r(.green, now.addingTimeInterval(-5)), relayID: cid)
    #expect(try await vault.relayReading(cid)?.state.status == .red)
  }

  /// Relay neu gestartet: gleiche letzte Meldung, noch keine Farbe. Rot bleibt Rot.
  @Test func relayRestartKeepsRed() async throws {
    let store = MemoryStore(), vault = WidgetVault(store: store)
    _ = try await ready(store)
    func r(_ l: Light?, report: Double, read: Double) -> WidgetRelayReading {
      WidgetRelayReading(
        state: ClusterRelayState(sleep: nil, lastReport: now.addingTimeInterval(report), signedOff: nil, status: l),
        at: now.addingTimeInterval(read))
    }
    try await vault.put(r(.red, report: 0, read: 10), relayID: cid)
    try await vault.put(r(nil, report: 0, read: 300), relayID: cid)
    #expect(try await vault.relayReading(cid)?.state.status == .red)
    // Wird der Cluster still, gilt die alte Farbe nicht weiter.
    try await vault.put(r(nil, report: 0, read: 1300), relayID: cid)
    #expect(try await vault.relayReading(cid)?.state.status == nil)
    // Eine andere letzte Meldung ohne Farbe übernimmt nichts.
    try await vault.put(r(.red, report: 1300, read: 1301), relayID: cid)
    try await vault.put(r(nil, report: 1400, read: 1500), relayID: cid)
    #expect(try await vault.relayReading(cid)?.state.status == nil)
  }
}
