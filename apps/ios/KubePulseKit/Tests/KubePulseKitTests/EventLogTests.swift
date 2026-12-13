import Foundation
import Testing
@testable import KubePulseKit

/// Ablage im Speicher; zählt Speichervorgänge, kann Fehler werfen.
final class MemoryEventLogStore: EventLogStore, Sendable {
  enum LoadFailure: Sendable { case none, readError, corrupt }
  let stored: Locked<[LogEntry]>
  let saves = Locked(0)
  let failSave = Locked(false)
  let loadFailure: Locked<LoadFailure>
  init(_ entries: [LogEntry] = [], loadFailure: LoadFailure = .none) {
    stored = Locked(entries)
    self.loadFailure = Locked(loadFailure)
  }
  func load() throws -> [LogEntry] {
    switch loadFailure.with({ $0 }) {
    case .none: return stored.with { $0 }
    // z. B. Datei vor dem ersten Entsperren noch geschützt
    case .readError: throw CocoaError(.fileReadNoPermission)
    case .corrupt: throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "corrupt"))
    }
  }
  func save(_ entries: [LogEntry]) throws {
    if failSave.with({ $0 }) { throw CocoaError(.fileWriteOutOfSpace) }
    stored.with { $0 = entries }
    saves.with { $0 += 1 }
  }
}

private func event(
  _ id: String, at time: Date, from: Kubepulse_V1_Status, to: Kubepulse_V1_Status,
  nodes: [String] = [], pods: [(String, String, Int32)] = [], crashing: Int32? = nil
) -> Kubepulse_V1_PulseEvent {
  var e = Kubepulse_V1_PulseEvent()
  e.id = id
  e.time = .init(date: time)
  e.from = from
  e.to = to
  e.notReadyNodes = nodes.map { var n = Kubepulse_V1_NotReadyNode(); n.name = $0; return n }
  e.crashingPods = pods.map {
    var c = Kubepulse_V1_CrashingPod()
    c.namespace = $0.0
    c.name = $0.1
    c.restarts = $0.2
    return c
  }
  e.podsCrashing = crashing ?? Int32(pods.count)
  return e
}

@Suite struct EventLogTests {
  let clock = TestClock()
  let a = UUID()
  let b = UUID()

  private func makeLog(_ store: MemoryEventLogStore = MemoryEventLogStore()) -> EventLog {
    EventLog(store: store, now: clock.closure)
  }

  @Test func mergingTheSameResponseTwiceHasNoDuplicates() async throws {
    let log = makeLog()
    let t = clock.now
    let shared = event("aaaa", at: t.addingTimeInterval(-600), from: .green, to: .yellow, pods: [("ns", "web", 3)])
    let onlyA = event("bbbb", at: t.addingTimeInterval(-300), from: .yellow, to: .green)
    try await log.merge(agent: [onlyA, shared], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [shared], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [shared, onlyA], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).map(\.id) == ["bbbb", "aaaa"])
  }

  @Test func sameChangeSeenByTwoReplicasIsOneEntryKeepingTheEarlier() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    // Jede Replika hasht ihre eigene Pulszeit: andere ID, gleicher Inhalt, 7 s versetzt.
    let replicaA = event("aaaa", at: t.addingTimeInterval(7), from: .green, to: .yellow, pods: [("ns", "web", 3)])
    let replicaB = event("bbbb", at: t, from: .green, to: .yellow, pods: [("ns", "web", 3)])
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaB], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    let entries = await log.entries(cluster: a)
    #expect(entries.map(\.id) == ["bbbb"])
    #expect(entries.map(\.time) == [t])
  }

  @Test func sameChangeWithDifferentPodsPerReplicaIsOneEntryNamingAllPods() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    // Zwei Replikas messen Sekunden versetzt, während Pods gerade abstürzen:
    // jede sieht eine andere Auswahl.
    let replicaA = event("aaaa", at: t.addingTimeInterval(7), from: .green, to: .yellow, pods: [("ns", "web", 1), ("ns", "auth", 1)])
    let replicaB = event("bbbb", at: t, from: .green, to: .yellow, pods: [("ns", "web", 1), ("ns", "api", 1)])
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaB], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    let entries = await log.entries(cluster: a)
    #expect(entries.map(\.id) == ["bbbb"])
    #expect(entries.map(\.time) == [t])
    #expect(Set(entries.first?.reasons ?? []) == ["ns/web (1×)", "ns/api (1×)", "ns/auth (1×)"])
  }

  @Test func mergingAgainAfterReplicasWereJoinedDoesNotWrite() async throws {
    let store = MemoryEventLogStore()
    let log = makeLog(store)
    let t = clock.now.addingTimeInterval(-600)
    let replicaA = event("aaaa", at: t.addingTimeInterval(7), from: .green, to: .yellow, pods: [("ns", "auth", 1)])
    let replicaB = event("bbbb", at: t, from: .green, to: .yellow, pods: [("ns", "api", 1)])
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaB], clusterID: a, recordingSince: nil)
    let saves = store.saves.with { $0 }
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaB], clusterID: a, recordingSince: nil)
    #expect(store.saves.with { $0 } == saves)
  }

  @Test func nodeNamesThatLookLikeARemainderNeitherCrashNorCount() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    // Ein Agent ist nicht vertrauenswürdig: "+N" ist dem Rest-Zähler vorbehalten.
    let hostile = ["+9223372036854775807", "+9223372036854775807", "+-9223372036854775808"]
    let first = event("aaaa", at: t, from: .green, to: .red, nodes: hostile + ["node-1"])
    let second = event("bbbb", at: t.addingTimeInterval(5), from: .green, to: .red, nodes: ["node-2"])
    try await log.merge(agent: [first, second], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).map(\.reasons) == [["node-1", "node-2"]])
  }

  @Test func nodeSeenOnlyByTheOtherReplicaLeavesThePodRemainderAlone() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    let kept = event("aaaa", at: t, from: .green, to: .red, pods: [("ns", "web", 1)], crashing: 6)
    let other = event("bbbb", at: t.addingTimeInterval(5), from: .green, to: .red, nodes: ["node-1"], pods: [("ns", "web", 2), ("ns", "api", 1)], crashing: 6)
    try await log.merge(agent: [kept, other], clusterID: a, recordingSince: nil)
    // Der neu genannte Pod zählt zu den fünf ungenannten, der Node nicht.
    #expect(await log.entries(cluster: a).map(\.reasons) == [["ns/web (1×)", "node-1", "ns/api (1×)", "+4"]])
  }

  @Test func mergedReasonsAreCappedAndStable() {
    let kept = (0..<30).map { "ns/a\($0) (1×)" }
    let other = (0..<30).map { "ns/b\($0) (1×)" }
    let once = EventLog.mergedReasons(kept, other)
    #expect(once.count == EventLog.maxMergedReasons + 1)
    #expect(once.last == "+20")
    #expect(EventLog.mergedReasons(once, other) == once)
  }

  @Test func flapWithDifferentPodsStaysThreeEntries() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    let up = event("aaaa", at: t, from: .green, to: .yellow, pods: [("ns", "web", 3)])
    let down = event("bbbb", at: t.addingTimeInterval(30), from: .yellow, to: .green)
    let upAgain = event("cccc", at: t.addingTimeInterval(60), from: .green, to: .yellow, pods: [("ns", "api", 1)])
    try await log.merge(agent: [upAgain, up, down], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).map(\.id) == ["cccc", "bbbb", "aaaa"])
  }

  @Test func flapsWithinTheReplicaWindowAreNotMerged() async throws {
    let t = clock.now.addingTimeInterval(-600)
    let up = event("aaaa", at: t, from: .green, to: .yellow, pods: [("ns", "web", 3)])
    let down = event("bbbb", at: t.addingTimeInterval(30), from: .yellow, to: .green, pods: [("ns", "web", 3)])
    let upAgain = event("cccc", at: t.addingTimeInterval(60), from: .green, to: .yellow, pods: [("ns", "web", 3)])
    for order in [[up, down, upAgain], [upAgain, down, up], [upAgain, up, down]] {
      let log = makeLog()
      try await log.merge(agent: order, clusterID: a, recordingSince: nil)
      let entries = await log.entries(cluster: a)
      #expect(entries.map(\.id) == ["cccc", "bbbb", "aaaa"])
      #expect(entries.first?.to == .yellow)
    }
  }

  @Test func replicasSamplingSecondsApartMatchDespiteCounts() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    let replicaA = event("aaaa", at: t.addingTimeInterval(5), from: .green, to: .yellow, pods: [("ns", "web", 4)], crashing: 4)
    let replicaB = event("bbbb", at: t, from: .green, to: .yellow, pods: [("ns", "web", 3)], crashing: 3)
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaB], clusterID: a, recordingSince: nil)
    let entries = await log.entries(cluster: a)
    #expect(entries.map(\.id) == ["bbbb"])
    // Angezeigt werden die Zähler des behaltenen Eintrags.
    #expect(entries.first?.reasons == ["ns/web (3×)", "+2"])
  }

  @Test func failedSaveIsRetriedOnNextChangeFreeCall() async throws {
    let store = MemoryEventLogStore()
    let log = makeLog(store)
    store.failSave.with { $0 = true }
    await #expect(throws: (any Error).self) { try await log.record(.clusterAdded, clusterID: a) }
    #expect(await log.entries(cluster: a).map(\.kind) == [.clusterAdded])
    store.failSave.with { $0 = false }
    try await log.merge(agent: [], clusterID: a, recordingSince: nil)
    #expect(store.stored.with { $0 }.map(\.kind) == [.clusterAdded])
  }

  @Test func sameChangeTenMinutesApartIsARealRepeat() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-3600)
    try await log.merge(
      agent: [
        event("aaaa", at: t.addingTimeInterval(600), from: .green, to: .yellow),
        event("bbbb", at: t, from: .green, to: .yellow),
      ], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).count == 2)
  }

  @Test func agentStartEntriesAreNotShown() async throws {
    let log = makeLog()
    try await log.merge(
      agent: [event("aaaa", at: clock.now, from: .unspecified, to: .green)], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).isEmpty)
  }

  @Test func agentTimesFarInTheFutureAreRejected() async throws {
    let log = makeLog()
    try await log.merge(
      agent: [
        event("aaaa", at: clock.now.addingTimeInterval(301), from: .green, to: .red),
        event("bbbb", at: clock.now.addingTimeInterval(299), from: .red, to: .green),
      ], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).map(\.id) == ["bbbb"])
  }

  @Test func mergeWithoutNewsDoesNotWrite() async throws {
    let store = MemoryEventLogStore()
    let log = makeLog(store)
    let e = event("aaaa", at: clock.now, from: .green, to: .red)
    try await log.merge(agent: [e], clusterID: a, recordingSince: clock.now.addingTimeInterval(-60))
    #expect(store.saves.with { $0 } == 1)
    try await log.merge(agent: [e], clusterID: a, recordingSince: clock.now.addingTimeInterval(-60))
    try await log.merge(agent: [], clusterID: a, recordingSince: nil)
    #expect(store.saves.with { $0 } == 1)
  }

  /// Abrufe jede Minute ohne Neues schreiben nicht jedes Mal (nur der Zeitpunkt
  /// des letzten Zusammenführens ändert sich); die Lückenerkennung nutzt trotzdem
  /// den genauen letzten Abruf.
  @Test func periodicMergesWithoutNewsWriteRarelyButDetectGapsPrecisely() async throws {
    let store = MemoryEventLogStore()
    let log = makeLog(store)
    let since = clock.now.addingTimeInterval(-3600)
    try await log.merge(agent: [], clusterID: a, recordingSince: since)
    for _ in 0..<9 {
      clock.advance(60)
      try await log.merge(agent: [], clusterID: a, recordingSince: since)
    }
    #expect(store.saves.with { $0 } == 1, "keine Schreibvorgänge nur für den Abrufzeitpunkt")
    // Eine Replika startet 30 s nach dem letzten Abruf neu: Was ihr fehlt, ist
    // schon abgerufen – keine Lücke.
    clock.advance(30)
    let restart = clock.now
    clock.advance(30)
    try await log.merge(agent: [], clusterID: a, recordingSince: restart)
    #expect(!(await log.entries(cluster: a)).contains { $0.kind == .historyGap })
  }

  @Test func sameAgentIDInTwoClustersStaysSeparate() async throws {
    let log = makeLog()
    let e = event("aaaa", at: clock.now, from: .green, to: .red)
    try await log.merge(agent: [e], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [e], clusterID: b, recordingSince: nil)
    #expect(await log.entries(cluster: nil).count == 2)
    #expect(await log.entries(cluster: a).count == 1)
  }

  /// Obergrenzen je Cluster: ein Agent, der viele Wechsel liefert, verdrängt
  /// weder andere Cluster noch die App-Ereignisse des eigenen Clusters.
  @Test func floodingClusterCannotEvictOtherHistory() async throws {
    let log = makeLog()
    try await log.record(.clusterAdded, clusterID: a)
    clock.advance(1)
    try await log.record(.connectionLost, clusterID: b)
    try await log.merge(
      agent: [event("ffff", at: clock.now.addingTimeInterval(-30), from: .green, to: .red)], clusterID: b,
      recordingSince: nil)
    // 600 Wechsel für A, 200 s Abstand (kein Replika-Duplikat), neueste zuerst.
    let events = (0..<600).map { i in
      event(String(format: "%04x", i), at: clock.now.addingTimeInterval(-200 * Double(i)), from: .green, to: .yellow)
    }
    for chunk in stride(from: 0, to: 600, by: 200) {
      try await log.merge(agent: Array(events[chunk..<chunk + 200]), clusterID: a, recordingSince: nil)
    }
    let ofA = await log.entries(cluster: a)
    let changesA = ofA.filter { $0.kind == .colorChange }
    #expect(changesA.count == 200, "höchstens 200 Agent-Wechsel je Cluster")
    #expect(changesA.first?.time == clock.now)
    #expect(changesA.last?.time == clock.now.addingTimeInterval(-200 * 199), "älteste zuerst verworfen")
    #expect(ofA.contains { $0.kind == .clusterAdded }, "App-Ereignis von A bleibt")
    #expect(await log.entries(cluster: b).map(\.kind) == [.connectionLost, .colorChange], "B unberührt")
  }

  @Test func capsAppEventsPerClusterAt100() async throws {
    let log = makeLog()
    for i in 0..<120 {
      clock.advance(1)
      try await log.record(i % 2 == 0 ? .connectionLost : .connectionRestored, clusterID: a)
    }
    try await log.record(.clusterAdded, clusterID: b)
    #expect(await log.entries(cluster: a).count == 100)
    #expect(await log.entries(cluster: b).count == 1)
  }

  @Test func recordingSinceOutsideTheWindowIsIgnored() async throws {
    let log = makeLog()
    try await log.merge(agent: [], clusterID: a, recordingSince: clock.now.addingTimeInterval(301))
    try await log.merge(agent: [], clusterID: b, recordingSince: clock.now.addingTimeInterval(-8 * 86400))
    #expect(await log.entries(cluster: nil).isEmpty)
    // Gültige Marke, danach eine aus der Zukunft: Marke bleibt.
    let valid = clock.now.addingTimeInterval(-60)
    try await log.merge(agent: [], clusterID: a, recordingSince: valid)
    try await log.merge(agent: [], clusterID: a, recordingSince: clock.now.addingTimeInterval(3600))
    #expect(await log.entries(cluster: a).map(\.time) == [valid])
  }

  @Test func mergeTakesAtMost200EventsPerResponse() async throws {
    let log = makeLog()
    let events = (0..<250).map { i in
      event(String(format: "%04x", i), at: clock.now.addingTimeInterval(-200 * Double(i)), from: .green, to: .yellow)
    }
    try await log.merge(agent: events, clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).count == 200)
  }

  @Test func dropsEntriesOlderThanSevenDays() async throws {
    let log = makeLog()
    let day: TimeInterval = 86400
    try await log.merge(
      agent: [
        event("0001", at: clock.now.addingTimeInterval(-6 * day), from: .green, to: .red),
        event("0002", at: clock.now.addingTimeInterval(-8 * day), from: .red, to: .green),
      ], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).map(\.time) == [clock.now.addingTimeInterval(-6 * day)])

    clock.advance(2 * day)
    try await log.record(.connectionLost, clusterID: a)
    #expect(await log.entries(cluster: a).map(\.kind) == [.connectionLost])
  }

  @Test func removeClusterDeletesOnlyItsEntries() async throws {
    let store = MemoryEventLogStore()
    let log = makeLog(store)
    try await log.record(.clusterAdded, clusterID: a)
    try await log.record(.clusterAdded, clusterID: b)
    try await log.merge(agent: [event("aaaa", at: clock.now, from: .green, to: .red)], clusterID: a, recordingSince: clock.now)
    try await log.removeCluster(a)
    #expect(await log.entries(cluster: a).isEmpty)
    #expect(await log.entries(cluster: nil).map(\.clusterID) == [b])
    #expect(store.stored.with { $0 }.map(\.clusterID) == [b])
  }

  @Test func repeatedAppStateIsRecordedOnce() async throws {
    let log = makeLog()
    try await log.record(.connectionLost, clusterID: a)
    clock.advance(10)
    try await log.record(.connectionLost, clusterID: a)
    // Ein Agent-Farbwechsel dazwischen ist kein App-Zustandswechsel.
    try await log.merge(agent: [event("aaaa", at: clock.now, from: .green, to: .red)], clusterID: a, recordingSince: nil)
    clock.advance(10)
    try await log.record(.connectionLost, clusterID: a)
    // Anderer Cluster zählt eigenständig.
    try await log.record(.connectionLost, clusterID: b)
    clock.advance(10)
    try await log.record(.connectionRestored, clusterID: a)
    clock.advance(10)
    try await log.record(.connectionLost, clusterID: a)

    #expect(await log.entries(cluster: a).map(\.kind) == [.connectionLost, .connectionRestored, .colorChange, .connectionLost])
    #expect(await log.entries(cluster: b).map(\.kind) == [.connectionLost])
  }

  @Test func recordIgnoresAgentKinds() async throws {
    let log = makeLog()
    try await log.record(.colorChange, clusterID: a)
    try await log.record(.agentHistoryStart, clusterID: a)
    #expect(await log.entries(cluster: a).isEmpty)
  }

  @Test func appEventsUseLocalTimeAndUUIDIDs() async throws {
    let log = makeLog()
    try await log.record(.deviceEnrolled, clusterID: a)
    let e = try #require(await log.entries(cluster: a).first)
    #expect(e.time == clock.now)
    #expect(UUID(uuidString: e.id) != nil)
    #expect(e.from == nil && e.to == nil && e.reasons.isEmpty)
  }

  @Test func entriesAreSortedNewestFirstAcrossSources() async throws {
    let log = makeLog()
    try await log.record(.clusterAdded, clusterID: a)  // jetzt
    clock.advance(100)
    try await log.record(.loginRequired, clusterID: b)  // jetzt + 100
    try await log.merge(
      agent: [
        event("0001", at: clock.now.addingTimeInterval(-50), from: .green, to: .yellow),
        event("0002", at: clock.now.addingTimeInterval(-150), from: .yellow, to: .green),
      ], clusterID: a, recordingSince: nil)
    let times = await log.entries(cluster: nil).map(\.time)
    #expect(times == times.sorted(by: >))
    #expect(await log.entries(cluster: nil).map(\.kind) == [.loginRequired, .colorChange, .clusterAdded, .colorChange])
  }

  @Test func recordingSinceKeepsTheEarliestMarkerPerCluster() async throws {
    let log = makeLog()
    let early = clock.now.addingTimeInterval(-3600)
    let late = clock.now.addingTimeInterval(-1800)
    try await log.merge(agent: [], clusterID: a, recordingSince: late)
    try await log.merge(agent: [], clusterID: b, recordingSince: late)
    try await log.merge(agent: [], clusterID: a, recordingSince: early)
    // Eine andere Replika mit späterem Beginn verschiebt die Marke nicht.
    try await log.merge(agent: [], clusterID: a, recordingSince: late)

    func markers(_ c: UUID) async -> [Date] {
      await log.entries(cluster: c).filter { $0.kind == .agentHistoryStart }.map(\.time)
    }
    #expect(await markers(a) == [early])
    #expect(await markers(b) == [late])

    // Ohne recording_since bleibt die Marke unverändert.
    try await log.merge(agent: [], clusterID: a, recordingSince: nil)
    #expect(await markers(a) == [early])
  }

  /// Alle Replikas neu gestartet (Speicher weg): Der Agent beginnt später als
  /// der letzte Abruf, dazwischen fehlen Wechsel. Die App vermerkt die Lücke
  /// und behauptet keinen vollständigen Verlauf ab dem alten Datum.
  @Test func agentRestartAfterTheLastFetchMarksAGap() async throws {
    let log = makeLog()
    let day: TimeInterval = 86400
    // Montag: Agent läuft seit Sonntag.
    try await log.merge(agent: [], clusterID: a, recordingSince: clock.now.addingTimeInterval(-day))
    // Donnerstag: Agent läuft erst seit Mittwoch.
    clock.advance(3 * day)
    let wednesday = clock.now.addingTimeInterval(-day)
    try await log.merge(agent: [], clusterID: a, recordingSince: wednesday)

    let entries = await log.entries(cluster: a)
    #expect(entries.filter { $0.kind == .historyGap }.map(\.time) == [wednesday])
    #expect(entries.filter { $0.kind == .agentHistoryStart }.map(\.time) == [wednesday])
  }

  /// Läuft der Agent länger als 7 Tage, bleibt die Marke (verborgen) gespeichert,
  /// solange zuletzt innerhalb von 7 Tagen zusammengeführt: Ein Neustart danach
  /// wird trotzdem als Lücke erkannt.
  @Test func gapIsDetectedEvenWhenTheMarkerIsOlderThanSevenDays() async throws {
    let log = makeLog()
    let day: TimeInterval = 86400
    try await log.merge(agent: [], clusterID: a, recordingSince: clock.now.addingTimeInterval(-6 * day))
    for _ in 0..<3 {
      clock.advance(day)
      try await log.merge(agent: [], clusterID: a, recordingSince: nil)
    }
    #expect(await log.entries(cluster: a).isEmpty, "Marke älter als 7 Tage wird nicht angezeigt")
    clock.advance(3600)
    let restart = clock.now.addingTimeInterval(-600)
    try await log.merge(agent: [], clusterID: a, recordingSince: restart)
    let entries = await log.entries(cluster: a)
    #expect(entries.filter { $0.kind == .historyGap }.map(\.time) == [restart])
    #expect(entries.filter { $0.kind == .agentHistoryStart }.map(\.time) == [restart])
  }

  private func markers(_ log: EventLog) async -> [Date] {
    await log.entries(cluster: a).filter { $0.kind == .agentHistoryStart }.map(\.time)
  }

  /// Eine Replika startet neu, eine Schwester deckt den Zeitraum ab (`coveredSince`
  /// weit vor dem letzten Abruf): keine Lücke.
  @Test func replicaRestartCoveredBySiblingIsNoGap() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-3600))
    clock.advance(3600 + 3600)
    try await log.merge(
      agent: [], clusterID: a, recordingSince: t.addingTimeInterval(3600), coveredSince: t.addingTimeInterval(-86400))
    #expect(!(await log.entries(cluster: a)).contains { $0.kind == .historyGap })
    #expect(await markers(log) == [t.addingTimeInterval(-86400)])
  }

  /// Alle Replikas neu gestartet: `coveredSince` liegt nach dem letzten Abruf.
  @Test func allReplicasRestartedIsGap() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-3600))
    clock.advance(2 * 3600)
    let restart = t.addingTimeInterval(3600)
    try await log.merge(agent: [], clusterID: a, recordingSince: restart, coveredSince: restart)
    let entries = await log.entries(cluster: a)
    #expect(entries.filter { $0.kind == .historyGap }.map(\.time) == [restart])
    #expect(!entries.contains { $0.kind == .historyTruncated })
    #expect(await markers(log) == [restart])
  }

  /// Der Agent hat Einträge verworfen (Obergrenze), aber durchgehend aufgezeichnet:
  /// kein „Neustart“, sondern „ältere Einträge nicht mehr verfügbar“.
  @Test func truncationIsNotLabelledRestart() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-3600))
    clock.advance(2 * 3600)
    let cut = t.addingTimeInterval(3600)
    try await log.merge(
      agent: [], clusterID: a, recordingSince: cut, coveredSince: t.addingTimeInterval(-86400), truncatedBefore: cut)
    let entries = await log.entries(cluster: a)
    #expect(entries.filter { $0.kind == .historyTruncated }.map(\.time) == [cut])
    #expect(!entries.contains { $0.kind == .historyGap })
    #expect(await markers(log) == [cut])
  }

  /// Nach dem Verwerfen bleibt die Marke bei `truncatedBefore`; ein weiterer
  /// Abruf mit denselben Marken zieht sie nicht auf `coveredSince` zurück.
  @Test func secondMergeAfterTruncationKeepsTheMarkerAtTheCut() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-3600))
    clock.advance(2 * 3600)
    let cut = t.addingTimeInterval(3600)
    let covered = t.addingTimeInterval(-86400)
    try await log.merge(agent: [], clusterID: a, recordingSince: cut, coveredSince: covered, truncatedBefore: cut)
    clock.advance(60)
    try await log.merge(agent: [], clusterID: a, recordingSince: cut, coveredSince: covered, truncatedBefore: cut)
    #expect(await markers(log) == [cut])
    #expect((await log.entries(cluster: a)).filter { $0.kind == .historyTruncated }.count == 1)
  }

  /// Erste Marke eines gekürzten Verlaufs beginnt bei `truncatedBefore`.
  @Test func firstMarkerNeverClaimsASpanBeforeTheCut() async throws {
    let log = makeLog()
    let t = clock.now
    let cut = t.addingTimeInterval(-3600)
    try await log.merge(
      agent: [], clusterID: a, recordingSince: nil, coveredSince: t.addingTimeInterval(-86400), truncatedBefore: cut)
    #expect(await markers(log) == [cut])
  }

  /// Verwerfen vor dem letzten Abruf: dort war nichts, was wir nicht schon haben.
  @Test func quietWeekTruncationBeforeLastMergeIsSilent() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-86400))
    clock.advance(2 * 3600)
    try await log.merge(
      agent: [], clusterID: a, recordingSince: nil, coveredSince: t.addingTimeInterval(-86400),
      truncatedBefore: t.addingTimeInterval(-3600))
    let entries = await log.entries(cluster: a)
    #expect(!entries.contains { $0.kind == .historyTruncated || $0.kind == .historyGap })
  }

  /// Ruhige Woche: Der Agent hat den letzten Eintrag vor dem letzten Abruf
  /// verworfen (`truncatedBefore` = jüngster verworfener Eintrag) und danach
  /// kam ein neuer Wechsel. Nichts, was die App nicht hatte, fehlt: keine
  /// Kürzungsmarke, auch wenn der neue Eintrag nach dem letzten Abruf liegt.
  @Test func newestDroppedBeforeLastFetchIsSilentEvenWithLaterChange() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-86400))
    clock.advance(3600)
    let dropped = t.addingTimeInterval(-1800)
    let change = event("abcd", at: t.addingTimeInterval(3000), from: .green, to: .red)
    try await log.merge(
      agent: [change], clusterID: a, recordingSince: nil, coveredSince: t.addingTimeInterval(-86400),
      truncatedBefore: dropped)
    let entries = await log.entries(cluster: a)
    #expect(!entries.contains { $0.kind == .historyTruncated || $0.kind == .historyGap })
    #expect(entries.contains { $0.kind == .colorChange })
  }

  /// Älterer Agent ohne die neuen Felder: unverändert `recordingSince` allein.
  @Test func oldAgentWithoutCoverageKeepsTodaysBehaviour() async throws {
    let log = makeLog()
    let t = clock.now
    try await log.merge(agent: [], clusterID: a, recordingSince: t.addingTimeInterval(-3600))
    clock.advance(2 * 3600)
    let restart = t.addingTimeInterval(3600)
    try await log.merge(agent: [], clusterID: a, recordingSince: restart)
    #expect((await log.entries(cluster: a)).filter { $0.kind == .historyGap }.map(\.time) == [restart])
  }

  /// Replikas mit verschiedenem Beginn, beide vor dem letzten Abruf: keine Lücke.
  @Test func alternatingReplicasStartedBeforeTheLastFetchMakeNoGap() async throws {
    let log = makeLog()
    let early = clock.now.addingTimeInterval(-3600)
    let late = clock.now.addingTimeInterval(-1800)
    for _ in 0..<3 {
      try await log.merge(agent: [], clusterID: a, recordingSince: late)
      clock.advance(60)
      try await log.merge(agent: [], clusterID: a, recordingSince: early)
      clock.advance(60)
    }
    let entries = await log.entries(cluster: a)
    #expect(!entries.contains { $0.kind == .historyGap })
    #expect(entries.filter { $0.kind == .agentHistoryStart }.map(\.time) == [early])
  }

  /// Die Reihenfolge der Pods kann je Replika wechseln: derselbe Wechsel.
  @Test func replicasListingPodsInAnotherOrderMatch() async throws {
    let log = makeLog()
    let t = clock.now.addingTimeInterval(-600)
    let replicaA = event("aaaa", at: t, from: .green, to: .yellow, pods: [("ns", "web", 3), ("ns", "api", 1)])
    let replicaB = event("bbbb", at: t.addingTimeInterval(5), from: .green, to: .yellow, pods: [("ns", "api", 1), ("ns", "web", 3)])
    try await log.merge(agent: [replicaA], clusterID: a, recordingSince: nil)
    try await log.merge(agent: [replicaB], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).map(\.id) == ["aaaa"])
  }

  /// Für den Abruf ab: jüngster gespeicherter Agent-Wechsel des Clusters.
  @Test func newestAgentChangeTimeIsPerCluster() async throws {
    let log = makeLog()
    #expect(await log.newestAgentChange(cluster: a) == nil)
    let t = clock.now.addingTimeInterval(-600)
    try await log.merge(
      agent: [
        event("aaaa", at: t, from: .green, to: .yellow),
        event("bbbb", at: t.addingTimeInterval(-300), from: .yellow, to: .green),
      ], clusterID: a, recordingSince: clock.now.addingTimeInterval(-3600))
    try await log.merge(agent: [event("cccc", at: t.addingTimeInterval(60), from: .green, to: .red)], clusterID: b, recordingSince: nil)
    try await log.record(.connectionLost, clusterID: a)
    #expect(await log.newestAgentChange(cluster: a) == t)
  }

  @Test func reasonsAreBuiltLikeTheCLIAndStripped() async throws {
    let log = makeLog()
    let e = event(
      "aaaa", at: clock.now, from: .green, to: .red,
      nodes: ["node-1", "no\u{1B}[2Jde-2\n"], pods: [("kube\u{7}-system", "dns\u{202E}", 4)], crashing: 7)
    try await log.merge(agent: [e], clusterID: a, recordingSince: nil)
    let entry = try #require(await log.entries(cluster: a).first)
    #expect(entry.from == .green)
    #expect(entry.to == .red)
    #expect(entry.reasons == ["node-1", "no[2Jde-2", "kube-system/dns (4×)", "+6"])
  }

  @Test func invalidAgentEventsAreSkipped() async throws {
    let log = makeLog()
    let empty = event("", at: clock.now, from: .green, to: .red)
    let tooLong = event(String(repeating: "a", count: 65), at: clock.now, from: .green, to: .red)
    let notHex = event("zz\u{1B}", at: clock.now, from: .green, to: .red)
    try await log.merge(agent: [empty, tooLong, notHex], clusterID: a, recordingSince: nil)
    #expect(await log.entries(cluster: a).isEmpty)
  }

  @Test func wipeClearsEverythingAndPersists() async throws {
    let store = MemoryEventLogStore()
    let log = makeLog(store)
    try await log.record(.clusterAdded, clusterID: a)
    try await log.wipe()
    #expect(await log.entries(cluster: nil).isEmpty)
    #expect(store.stored.with { $0 }.isEmpty)
  }

  @Test func loadsPersistedEntriesAndPrunesThem() async throws {
    let old = LogEntry(
      id: UUID().uuidString, clusterID: a, time: clock.now.addingTimeInterval(-8 * 86400), kind: .clusterAdded,
      from: nil, to: nil, reasons: [])
    let fresh = LogEntry(
      id: UUID().uuidString, clusterID: a, time: clock.now.addingTimeInterval(-60), kind: .connectionLost,
      from: nil, to: nil, reasons: [])
    let log = makeLog(MemoryEventLogStore([old, fresh]))
    #expect(await log.entries(cluster: a).map(\.id) == [fresh.id])
    // Zustand nach dem Laden zählt für die Wiederholungs-Unterdrückung.
    try await log.record(.connectionLost, clusterID: a)
    #expect(await log.entries(cluster: a).count == 1)
  }

  @Test func unreadableStoreIsNeverOverwrittenAndRetried() async throws {
    let kept = LogEntry(id: UUID().uuidString, clusterID: a, time: clock.now, kind: .clusterAdded)
    let store = MemoryEventLogStore([kept], loadFailure: .readError)
    let log = makeLog(store)
    #expect(await log.entries(cluster: nil).isEmpty)
    await #expect(throws: (any Error).self) { try await log.record(.connectionLost, clusterID: a) }
    await #expect(throws: (any Error).self) {
      try await log.merge(agent: [event("aaaa", at: self.clock.now, from: .green, to: .red)], clusterID: a, recordingSince: nil)
    }
    await #expect(throws: (any Error).self) { try await log.removeCluster(b) }
    #expect(store.saves.with { $0 } == 0)
    #expect(store.stored.with { $0 } == [kept])

    // Nach dem Entsperren: neuer Versuch liest den Verlauf.
    store.loadFailure.with { $0 = .none }
    clock.advance(10)
    try await log.record(.connectionLost, clusterID: a)
    #expect(await log.entries(cluster: a).map(\.kind) == [.connectionLost, .clusterAdded])
  }

  @Test func corruptStoreStartsEmptyAndIsReplaced() async throws {
    let store = MemoryEventLogStore(loadFailure: .corrupt)
    let log = makeLog(store)
    #expect(await log.entries(cluster: nil).isEmpty)
    try await log.record(.clusterAdded, clusterID: a)
    #expect(await log.entries(cluster: nil).count == 1)
    #expect(store.stored.with { $0 }.count == 1)
  }

  @Test func fileStoreRoundTripsWithProtectionAndNoBackup() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let store = FileEventLogStore(url: dir.appendingPathComponent("events.json"))
    #expect(try store.load().isEmpty)
    let entry = LogEntry(
      id: "x", clusterID: a, time: Date(timeIntervalSince1970: 1_800_000_000), kind: .colorChange,
      from: .green, to: .red, reasons: ["ns/pod (2×)"])
    try store.save([entry])
    let loaded = try store.load()
    #expect(loaded.count == 1)
    #expect(loaded.first?.reasons == ["ns/pod (2×)"])
    #expect(loaded.first?.to == .red)
    let values = try store.url.resourceValues(forKeys: [.isExcludedFromBackupKey])
    #expect(values.isExcludedFromBackup == true)
  }
}
