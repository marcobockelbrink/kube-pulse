import Foundation
import Testing
@testable import KubePulseKit

private func crashing(
  _ namespace: String, _ name: String, restarts: Int32 = 1, reason: String = "", exit: Int32? = nil,
  container: String = "", image: String = "", since: Date? = nil
) -> Kubepulse_V1_CrashingPod {
  var p = Kubepulse_V1_CrashingPod()
  p.namespace = namespace
  p.name = name
  p.restarts = restarts
  p.reason = reason
  if let exit { p.exitCode = exit }
  p.container = container
  p.image = image
  if let since { p.since = .init(date: since) }
  return p
}

private func stuck(
  _ namespace: String, _ name: String, _ reason: String, container: String = "", image: String = "", since: Date? = nil
) -> Kubepulse_V1_StuckPod {
  var p = Kubepulse_V1_StuckPod()
  p.namespace = namespace
  p.name = name
  p.reason = reason
  p.container = container
  p.image = image
  if let since { p.since = .init(date: since) }
  return p
}

@Suite struct ProblemPodsTests {
  @Test func groupsByNamespaceMostProblemsFirstThenName() throws {
    let groups = ProblemPods.groups(
      crashing: [crashing("monitoring", "prom-0"), crashing("owncloud", "appregistry"), crashing("owncloud", "authmachine")],
      stuck: [stuck("owncloud", "collaboration", "ImagePullBackOff"), stuck("backup", "job-1", "Unschedulable")])
    #expect(groups.map(\.namespace) == ["owncloud", "backup", "monitoring"])
    #expect(groups.map(\.pods.count) == [3, 1, 1])
    // In der Gruppe: erst die crashenden, dann die hängenden, je in der Reihenfolge des Agenten.
    let first = try #require(groups.first)
    #expect(first.pods.map(\.name) == ["appregistry", "authmachine", "collaboration"])
    #expect(first.pods.map(\.kind) == [.crashing, .crashing, .stuck])
  }

  /// Bleibt vom Namen nichts übrig, steht „–“ da (nie eine leere Zeile oder Überschrift).
  @Test func namesThatAreEmptyAfterCleaningShowADash() {
    let groups = ProblemPods.groups(
      crashing: [crashing("\u{200B}", "\u{00A0}\u{E0041}")], stuck: [stuck("", "\u{2003}", "Unschedulable")])
    #expect(groups.map(\.namespace) == ["–"])
    #expect(groups.first?.pods.map(\.name) == ["–", "–"])
    #expect(groups.first?.pods.map(\.namespace) == ["–", "–"])
  }

  /// Der Agent kappt Images bei 253 Bytes; die App lässt genauso viel durch.
  @Test func imageKeepsTheLengthTheAgentSends() {
    let image = String(repeating: "r", count: 300)
    let pod = ProblemPods.groups(crashing: [crashing("ns", "a", image: image)], stuck: []).first?.pods.first
    #expect(pod?.image.utf8.count == 253)
  }

  @Test func podsCarryTheDetailsOfTheAgent() {
    let t = Date(timeIntervalSince1970: 1_800_000_000)
    let groups = ProblemPods.groups(
      crashing: [crashing("ns", "a", restarts: 4, reason: "OOMKilled", exit: 137, container: "registry", image: "reg:1", since: t)],
      stuck: [stuck("ns", "b", "ErrImagePull", container: "web", image: "web:2", since: t)])
    #expect(groups.first?.pods == [
      ProblemPod(
        kind: .crashing, namespace: "ns", name: "a", reason: "OOMKilled", exitCode: 137, restarts: 4,
        container: "registry", image: "reg:1", since: t),
      ProblemPod(
        kind: .stuck, namespace: "ns", name: "b", reason: "ErrImagePull", exitCode: nil, restarts: 0,
        container: "web", image: "web:2", since: t),
    ])
  }

  /// Älterer Agent: keine Einzelheiten. Exit-Code 0 ist ein echter Wert, „nicht gesetzt“ heißt unbekannt.
  @Test func olderAgentHasNoDetailsAndExitCodeZeroIsReal() {
    let pods = ProblemPods.groups(
      crashing: [crashing("ns", "old", restarts: 3), crashing("ns", "zero", exit: 0)], stuck: []
    ).first?.pods
    #expect(pods?.map(\.exitCode) == [nil, 0])
    #expect(pods?.first == ProblemPod(
      kind: .crashing, namespace: "ns", name: "old", reason: "", exitCode: nil, restarts: 3,
      container: "", image: "", since: nil))
  }

  @Test func everythingFromTheAgentIsStrippedAndCapped() {
    let long = String(repeating: "x", count: 400)
    let pod = ProblemPods.groups(
      crashing: [crashing("n\u{1B}s", "po\u{202E}d\n", restarts: -5, reason: "OOM\u{7}Killed" + long, container: "c\u{0}", image: long)],
      stuck: []
    ).first?.pods.first
    #expect(pod?.namespace == "ns")
    #expect(pod?.name == "pod")
    #expect(pod?.restarts == 0)
    #expect(pod?.reason == String(("OOMKilled" + long).prefix(EventLog.maxReasonLength)))
    #expect(pod?.container == "c")
    #expect(pod?.image.count == EventLog.maxFieldLength)
    // Listen eines Agenten sind höchstens 20 lang; mehr wird nicht angezeigt.
    let many = (0..<50).map { crashing("ns", "p\($0)") }
    let manyStuck = (0..<50).map { stuck("ns", "s\($0)", "Unschedulable") }
    #expect(ProblemPods.groups(crashing: many, stuck: manyStuck).first?.pods.count == 2 * ProblemPods.maxListed)
  }

  @Test func stuckReasonsAreClassified() {
    #expect(StuckReason("Unschedulable") == .unschedulable)
    for r in ["ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName"] {
      #expect(StuckReason(r) == .imagePull, "\(r)")
    }
    #expect(StuckReason("CreateContainerConfigError") == .configError)
    #expect(StuckReason("CreateContainerError") == .containerStart)
    #expect(StuckReason("RunContainerError") == .containerStart)
    #expect(StuckReason("ContainerCreating") == .containerCreating)
    // Unbekanntes bleibt, wie es ist (gesäubert); Groß-/Kleinschreibung zählt wie bei Kubernetes.
    #expect(StuckReason("PodInitializing") == .other("PodInitializing"))
    #expect(StuckReason("unschedulable") == .other("unschedulable"))
    #expect(StuckReason("Weird\u{202E}\nThing") == .other("WeirdThing"))
    #expect(StuckReason("") == .other(""))
  }
}
