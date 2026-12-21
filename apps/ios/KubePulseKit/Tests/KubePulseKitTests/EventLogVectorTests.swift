import Foundation
import Testing
@testable import KubePulseKit

/// Gemeinsame Vektoren mit Android (`testdata/eventlog/merge.json`): beide Plattformen führen dieselben
/// Antworten zusammen und müssen denselben Verlauf und dieselbe Zahl Speichervorgänge ergeben.
/// Eine erwartete ID `*` steht für eine zufällige UUID (Lücke, Abschneiden).
private struct Vectors: Decodable {
  struct Entry: Decodable {
    let id: String
    let time: Double
    let kind: String
    let from: String?
    let to: String?
    let reasons: [String]
    let mergedAt: Double?
    /// Standard: erster Cluster.
    let cluster: UUID?
  }
  struct Pod: Decodable {
    let namespace: String
    let name: String
    let restarts: Int32?
    let reason: String?
  }
  struct NodeEvent: Decodable {
    let kind: String
    let name: String
    let reason: String
  }
  struct Event: Decodable {
    let id: String
    let time: Double
    let from: String?
    let to: String?
    let notReadyNodes: [String]?
    let crashingPods: [Pod]?
    let stuckPods: [Pod]?
    let podsCrashing: Int32?
    let podsStuck: Int32?
    let nodeEvent: NodeEvent?
  }
  struct History: Decodable {
    let events: [Event]
    let recordingSince: Double?
    let coveredSince: Double?
    let truncatedBefore: Double?
    /// Setzt die Uhr vor dem Zusammenführen (sonst bleibt sie).
    let now: Double?
    /// Standard: erster Cluster.
    let cluster: UUID?
  }
  struct Case: Decodable {
    let name: String
    let now: Double
    let before: [Entry]
    let histories: [History]
    let after: [Entry]
    let saves: Int
    /// `entries(cluster: nil)`.
    let afterAll: [Entry]?
    /// `entries` des zweiten Clusters.
    let afterOther: [Entry]?
    /// Stand der Ablage nach dem Lauf (nicht nach Alter gefiltert).
    let stored: [Entry]?
  }
  let cluster: UUID
  let cluster2: UUID
  let cases: [Case]

  static func load() throws -> Vectors {
    // apps/ios/KubePulseKit/Tests/KubePulseKitTests/EventLogVectorTests.swift → Repo-Wurzel
    let root = URL(fileURLWithPath: #filePath)
      .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
      .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    let data = try Data(contentsOf: root.appendingPathComponent("testdata/eventlog/merge.json"))
    let d = JSONDecoder()
    d.keyDecodingStrategy = .convertFromSnakeCase
    return try d.decode(Vectors.self, from: data)
  }
}

private func status(_ s: String?) -> Kubepulse_V1_Status {
  switch s {
  case "green": .green
  case "yellow": .yellow
  case "red": .red
  // "grey" und "unspecified" = unbekannt (gleich auf beiden Plattformen)
  case "grey": .unspecified
  default: .unspecified
  }
}

private func light(_ s: String?) -> Light? {
  switch s {
  case "green": .green
  case "grey": .grey
  case "yellow": .yellow
  case "red": .red
  default: nil
  }
}

private func date(_ t: Double?) -> Date? { t.map { Date(timeIntervalSince1970: $0) } }

private func proto(_ e: Vectors.Event) -> Kubepulse_V1_PulseEvent {
  var p = Kubepulse_V1_PulseEvent()
  p.id = e.id
  p.time = .init(date: Date(timeIntervalSince1970: e.time))
  if let n = e.nodeEvent {
    var node = Kubepulse_V1_NodeEvent()
    node.kind = n.kind
    node.name = n.name
    node.reason = n.reason
    p.nodeEvent = node
    return p
  }
  p.from = status(e.from)
  p.to = status(e.to)
  p.notReadyNodes = (e.notReadyNodes ?? []).map { var n = Kubepulse_V1_NotReadyNode(); n.name = $0; return n }
  p.crashingPods = (e.crashingPods ?? []).map {
    var c = Kubepulse_V1_CrashingPod()
    c.namespace = $0.namespace
    c.name = $0.name
    c.restarts = $0.restarts ?? 0
    return c
  }
  p.stuckPods = (e.stuckPods ?? []).map {
    var s = Kubepulse_V1_StuckPod()
    s.namespace = $0.namespace
    s.name = $0.name
    s.reason = $0.reason ?? ""
    return s
  }
  p.podsCrashing = e.podsCrashing ?? 0
  p.podsStuck = e.podsStuck ?? 0
  return p
}

private func logEntry(_ e: Vectors.Entry, cluster: UUID) throws -> LogEntry {
  let cluster = e.cluster ?? cluster
  let kind = try #require(LogEntry.Kind(rawValue: e.kind), "unbekannte Art \(e.kind)")
  return LogEntry(
    id: e.id, clusterID: cluster, time: Date(timeIntervalSince1970: e.time), kind: kind,
    from: light(e.from), to: light(e.to), reasons: e.reasons, mergedAt: date(e.mergedAt))
}

/// Vergleicht die Einträge mit der Erwartung; ID `*` = zufällige UUID.
private func differences(_ got: [LogEntry], _ want: [Vectors.Entry], cluster: UUID, label: String) -> [String] {
  if got.count != want.count { return ["\(label): Zahl der Einträge \(got.count) statt \(want.count): \(got)"] }
  var problems: [String] = []
  for (g, w) in zip(got, want) {
    let same =
      (w.id == "*" || g.id == w.id) && g.clusterID == (w.cluster ?? cluster)
      && g.time.timeIntervalSince1970 == w.time && g.kind.rawValue == w.kind
      && light(w.from) == g.from && light(w.to) == g.to && g.reasons == w.reasons
      && g.mergedAt?.timeIntervalSince1970 == w.mergedAt
    if !same { problems.append("\(label): Eintrag \(g) statt \(w)") }
  }
  return problems
}

@Suite struct EventLogVectorTests {
  @Test func vectorsAreComplete() throws {
    let v = try Vectors.load()
    #expect(v.cases.count >= 60)
    #expect(Set(v.cases.map(\.name)).count == v.cases.count)
  }

  @Test func iosMatchesEverySharedVector() async throws {
    let v = try Vectors.load()
    var failures: [String] = []
    for c in v.cases {
      let clock = TestClock(Date(timeIntervalSince1970: c.now))
      let store = MemoryEventLogStore(try c.before.map { try logEntry($0, cluster: v.cluster) })
      let log = EventLog(store: store, now: clock.closure)
      for h in c.histories {
        if let now = h.now { clock.advance(now - clock.now.timeIntervalSince1970) }
        try await log.merge(
          agent: h.events.map(proto), clusterID: h.cluster ?? v.cluster, recordingSince: date(h.recordingSince),
          coveredSince: date(h.coveredSince), truncatedBefore: date(h.truncatedBefore))
      }
      var problems = differences(await log.entries(cluster: v.cluster), c.after, cluster: v.cluster, label: "after")
      if let want = c.afterAll {
        problems += differences(await log.entries(cluster: nil), want, cluster: v.cluster, label: "after_all")
      }
      if let want = c.afterOther {
        problems += differences(await log.entries(cluster: v.cluster2), want, cluster: v.cluster, label: "after_other")
      }
      if let want = c.stored {
        problems += differences(store.stored.with { $0 }, want, cluster: v.cluster, label: "stored")
      }
      let saves = store.saves.with { $0 }
      if saves != c.saves { problems.append("Speichervorgänge \(saves) statt \(c.saves)") }
      if !problems.isEmpty { failures.append("\(c.name): \(problems.joined(separator: "; "))") }
    }
    #expect(failures.isEmpty, "\(failures.joined(separator: "\n"))")
  }
}
