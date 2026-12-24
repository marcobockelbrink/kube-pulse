import Foundation
import KubePulseKit
import SwiftProtobuf
import Testing

@testable import KubePulse

@Suite struct ClusterInfoTextTests {
  private let eol = Date(timeIntervalSince1970: 1_803_772_800)  // 28.02.2027, 00:00 UTC

  private func info(_ edit: (inout Kubepulse_V1_ClusterInfo) -> Void = { _ in }) throws -> ClusterInfo {
    var p = Kubepulse_V1_Pulse()
    p.clusterInfo.apiServerVersion = "v1.35.6"
    p.clusterInfo.supportEnds = .init(date: eol)
    p.clusterInfo.listTime = .init(date: eol.addingTimeInterval(-86_400))
    edit(&p.clusterInfo)
    return try #require(ClusterInfo(p))
  }

  @Test func patchAndSupport() throws {
    let newer = try info { $0.newerPatch = "1.35.12" }
    let before = eol.addingTimeInterval(-86_400), after = eol.addingTimeInterval(2 * 86_400)
    #expect(ClusterInfoText.patch(newer, now: before, language: "de") == "Neuer Patch: v1.35.12")
    #expect(ClusterInfoText.patch(newer, now: before, language: "en") == "New patch: v1.35.12")
    #expect(ClusterInfoText.patch(try info(), now: before, language: "de") == "Aktueller Patch")
    #expect(ClusterInfoText.support(newer, now: before, language: "de") == "Support bis 28. Feb. 2027")
    #expect(ClusterInfoText.support(newer, now: before, language: "en") == "Supported until Feb 28, 2027")
    #expect(ClusterInfoText.support(newer, now: after, language: "de") == "Support endete am 28. Feb. 2027")
  }

  @Test func managedVersionsNameTheProject() throws {
    let gke = try info { $0.managed = true }
    #expect(ClusterInfoText.patch(gke, now: eol, language: "de") == nil)
    #expect(ClusterInfoText.support(gke, now: eol, language: "de") == "Support des Kubernetes-Projekts bis 28. Feb. 2027")
  }

  @Test func endedTexts() throws {
    let after = eol.addingTimeInterval(2 * 86_400)
    #expect(ClusterInfoText.support(try info(), now: after, language: "en") == "Support ended on Feb 28, 2027")
    let gke = try info { $0.managed = true }
    #expect(ClusterInfoText.support(gke, now: after, language: "de") == "Support des Kubernetes-Projekts endete am 28. Feb. 2027")
    #expect(ClusterInfoText.support(gke, now: after, language: "en") == "Kubernetes project support ended on Feb 28, 2027")
  }

  /// Der Beispiel-Fund in „Produktion“ betrifft die Version, die der Abschnitt „Cluster“ nennt.
  @MainActor @Test func demoFindingMatchesTheVersion() throws {
    let p = DemoScenario.productionGreen()
    let affected = try #require(p.cve.vulnerabilities.first?.current.first?.version)
    #expect(p.clusterInfo.kubelets.contains { $0.version == "v" + affected && $0.nodes == p.nodesTotal })
  }

  @Test func nothingWithoutList() throws {
    let own = try info { $0.clearSupportEnds() }
    #expect(ClusterInfoText.patch(own, now: eol) == nil)
    #expect(ClusterInfoText.support(own, now: eol) == nil)
  }

  @Test func versionLines() {
    let counts = [ClusterInfo.Count(version: "v1.35.6", nodes: 12), .init(version: "v1.35.4", nodes: 1)]
    #expect(ClusterInfoText.lines(counts, hidden: 2, language: "de") == ["12 × v1.35.6", "1 × v1.35.4", "+2 weitere"])
    #expect(ClusterInfoText.spoken(counts, hidden: 0, language: "de") == "12 Nodes: v1.35.6, 1 Node: v1.35.4")
    #expect(ClusterInfoText.spoken(counts, hidden: 0, language: "en") == "12 nodes: v1.35.6, 1 node: v1.35.4")
  }

  /// Eine alte Version färbt die Ampel nicht, und die Demo zeigt den Abschnitt.
  @MainActor @Test func neverChangesTheLight() {
    var p = DemoScenario.stagingGreen()
    p.clusterInfo.supportEnds = .init(date: Date(timeIntervalSince1970: 1_000_000_000))
    let s = ClusterSummary(state: .live(p, receivedAt: Date()), now: Date())
    #expect(s.light == .green)
    #expect(s.clusterInfo?.apiServer != nil)
  }
}
