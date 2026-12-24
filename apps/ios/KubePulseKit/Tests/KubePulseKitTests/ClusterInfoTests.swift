import Foundation
import SwiftProtobuf
import Testing

@testable import KubePulseKit

private let eol = Date(timeIntervalSince1970: 1_803_772_800)  // 28.02.2027, 00:00 UTC

private let listed = eol.addingTimeInterval(-90 * 86_400)

private func pulse(_ edit: (inout Kubepulse_V1_ClusterInfo) -> Void) -> Kubepulse_V1_Pulse {
  var p = Kubepulse_V1_Pulse()
  p.clusterInfo.apiServerVersion = "v1.35.6"
  p.clusterInfo.supportEnds = .init(date: eol)
  p.clusterInfo.listTime = .init(date: listed)
  edit(&p.clusterInfo)
  return p
}

private func count(_ version: String, _ nodes: Int32) -> Kubepulse_V1_VersionCount {
  var v = Kubepulse_V1_VersionCount()
  v.version = version
  v.nodes = nodes
  return v
}

/// Versionen im Puls (Entwurf `2026-12-23-cluster-versions-design.md`).
@Suite struct ClusterInfoTests {
  @Test func olderAgentHasNoInfo() {
    #expect(ClusterInfo(Kubepulse_V1_Pulse()) == nil)
    var empty = Kubepulse_V1_Pulse()
    empty.clusterInfo = .init()
    #expect(ClusterInfo(empty) == nil)
  }

  @Test func patchStates() throws {
    #expect(try #require(ClusterInfo(pulse { $0.newerPatch = "1.35.12" })).patch(now: listed) == .newer("1.35.12"))
    #expect(try #require(ClusterInfo(pulse { _ in })).patch(now: listed) == .current)
    // Ohne Liste ist nichts über den Patch bekannt, bei einem Anbieter gelten eigene.
    #expect(try #require(ClusterInfo(pulse { $0.clearSupportEnds() })).patch(now: listed) == nil)
    #expect(try #require(ClusterInfo(pulse { $0.managed = true })).patch(now: listed) == nil)
    #expect(try #require(ClusterInfo(pulse { _ in })).patch(now: listed.addingTimeInterval(14 * 86_400)) == .current)
    #expect(try #require(ClusterInfo(pulse { _ in })).patch(now: listed.addingTimeInterval(-7200)) == nil, "Liste aus der Zukunft")
    // Eine alte Liste verspricht kein „aktuell“ mehr, ein neuerer Patch bleibt wahr.
    let late = listed.addingTimeInterval(15 * 86_400)
    #expect(try #require(ClusterInfo(pulse { _ in })).patch(now: late) == nil)
    #expect(try #require(ClusterInfo(pulse { $0.clearListTime() })).patch(now: listed) == nil)
    #expect(try #require(ClusterInfo(pulse { $0.newerPatch = "1.35.12" })).patch(now: late) == .newer("1.35.12"))
  }

  /// Gelb ab 60 Tagen vorher, der letzte Tag zählt noch, danach rot.
  @Test func supportTone() throws {
    let info = try #require(ClusterInfo(pulse { _ in }))
    #expect(info.supportTone(now: eol.addingTimeInterval(-61 * 86_400)) == .neutral)
    #expect(info.supportTone(now: eol.addingTimeInterval(-60 * 86_400)) == .warning)
    #expect(info.supportTone(now: eol.addingTimeInterval(86_399)) == .warning)
    #expect(!info.supportEnded(now: eol.addingTimeInterval(86_399)))
    #expect(info.supportTone(now: eol.addingTimeInterval(86_400)) == .critical)
    #expect(info.supportEnded(now: eol.addingTimeInterval(86_400)))
    let managed = try #require(ClusterInfo(pulse { $0.managed = true }))
    #expect(managed.supportTone(now: eol.addingTimeInterval(86_400)) == .neutral)
  }

  @Test func listsAreCleanedAndCapped() throws {
    let info = try #require(ClusterInfo(pulse {
      $0.kubelets = [count("v1.35.6", 12), count("v1.35.4\u{202E}\n", -3), count(" ", 1)]
      $0.kubeletsTotal = 3
      $0.systems = (0..<10).map { count("OS \($0)", 1) }
      $0.systemsTotal = 12
    }))
    #expect(info.kubelets == [.init(version: "v1.35.6", nodes: 12), .init(version: "v1.35.4", nodes: 0)])
    #expect(info.hiddenKubelets == 1)
    #expect(info.systems.count == 5)
    #expect(info.hiddenSystems == 7)
  }

  @Test func hugeListsAndNumbersAreCapped() throws {
    let info = try #require(ClusterInfo(pulse {
      $0.kubelets = [count("a", .max), count("b", .min)] + (0..<5_000).map { count("v\($0)", 1) }
      $0.kubeletsTotal = .max
      $0.systems = [count("x", 1)]
      $0.systemsTotal = .min
    }))
    #expect(info.kubelets.first?.nodes == NodeCounts.maxCount)
    #expect(info.kubelets[1].nodes == 0)
    #expect(info.hiddenKubelets == NodeCounts.maxCount - 5)
    #expect(info.hiddenSystems == 0)
  }

  @Test func senselessDateIsUnknown() throws {
    #expect(try #require(ClusterInfo(pulse { $0.supportEnds.seconds = -5 })).supportEnds == nil)
    #expect(try #require(ClusterInfo(pulse { $0.supportEnds.seconds = .max })).supportEnds == nil)
    for seconds in [Int64.min, .max] {
      #expect(try #require(ClusterInfo(pulse { $0.listTime.seconds = seconds })).patch(now: listed) == nil)
    }
  }
}
