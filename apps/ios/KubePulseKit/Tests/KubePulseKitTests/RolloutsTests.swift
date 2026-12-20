import Foundation
import Testing
@testable import KubePulseKit

private func rollout(
  _ namespace: String, _ name: String, kind: String = "Deployment", reason: String = "not_ready", ready: Int32 = 1,
  updated: Int32 = 3, desired: Int32 = 3, restarts: Int32 = 0, since: Date? = nil
) -> Kubepulse_V1_StuckRollout {
  var r = Kubepulse_V1_StuckRollout()
  r.namespace = namespace
  r.name = name
  r.kind = kind
  r.reason = reason
  r.ready = ready
  r.updated = updated
  r.desired = desired
  r.restarts = restarts
  if let since { r.since = .init(date: since) }
  return r
}

@Suite struct RolloutsTests {
  @Test func mapsReasonsAndKeepsTheAgentsOrder() {
    let since = Date(timeIntervalSince1970: 1_797_166_800)
    let list = Rollouts.list([
      rollout("shop", "web", reason: "not_ready", since: since),
      rollout("db", "pg", kind: "StatefulSet", reason: "crashing", ready: 0, updated: 1, desired: 3, restarts: 5),
      rollout("kube-system", "fluent", kind: "DaemonSet", reason: "deadline"),
      rollout("x", "y", reason: "something_new"),
    ])
    #expect(list.map(\.name) == ["web", "pg", "fluent", "y"])
    #expect(list.map(\.reason) == [.notReady, .crashing, .deadline, .unknown])
    #expect(list[0] == ProblemRollout(
      namespace: "shop", name: "web", kind: "Deployment", reason: .notReady, ready: 1, updated: 3, desired: 3,
      restarts: 0, since: since))
    #expect(list[1].restarts == 5)
    #expect(list[1].since == nil)
  }

  /// Unbekannte Arten bleiben, wie sie sind (gesäubert); Namen nie leer; Zahlen nie negativ.
  @Test func cleansTextAndClampsNumbers() throws {
    let r = try #require(Rollouts.list([
      rollout("\u{200B}", "we\u{0007}b\u{202E}", kind: "Rollout\u{0000}X", ready: -1, updated: -2, desired: -3, restarts: -4)
    ]).first)
    #expect(r.namespace == "–")
    #expect(!r.name.unicodeScalars.contains { $0.value < 0x20 || $0.value == 0x202E })
    #expect(!r.kind.unicodeScalars.contains { $0.value < 0x20 })
    #expect(r.kind.hasPrefix("Rollout"))
    #expect([r.ready, r.updated, r.desired, r.restarts] == [Int](repeating: 0, count: 4))
    let long = try #require(Rollouts.list([rollout("ns", String(repeating: "n", count: 400), kind: String(repeating: "K", count: 400))]).first)
    #expect(long.name.count == EventLog.maxFieldLength)
    #expect(long.kind.count <= EventLog.maxReasonLength)
  }

  @Test func listsAtMostTwenty() {
    let many = (0..<30).map { rollout("ns", "r\($0)") }
    #expect(Rollouts.list(many).count == ProblemPods.maxListed)
  }

  /// Crashender Pod eines hängenden Rollouts: Name des Rollouts gesäubert am Pod; sonst leer.
  @Test func crashingPodCarriesItsRollout() {
    var a = Kubepulse_V1_CrashingPod()
    a.namespace = "shop"
    a.name = "web-7d9f-abcde"
    a.rollout = "web\u{0007}"
    var b = Kubepulse_V1_CrashingPod()
    b.namespace = "shop"
    b.name = "cart-1"
    let pods = ProblemPods.groups(crashing: [a, b], stuck: []).flatMap(\.pods)
    #expect(pods.map(\.rollout) == ["web", ""])
  }
}
