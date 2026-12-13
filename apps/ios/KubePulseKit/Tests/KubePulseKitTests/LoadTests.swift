import Foundation
import Testing
@testable import KubePulseKit

private let gib: Int64 = 1024 * 1024 * 1024

private func resources(
  cpu: Int64 = 0, cpuRequested: Int64 = 0, cpuUsed: Int64? = nil, memory: Int64 = 0, memoryRequested: Int64 = 0,
  memoryUsed: Int64? = nil, pods: Int32 = 0, podsCapacity: Int32 = 0
) -> Kubepulse_V1_Resources {
  var r = Kubepulse_V1_Resources()
  r.cpuCapacityMilli = cpu
  r.cpuRequestedMilli = cpuRequested
  if let cpuUsed { r.cpuUsedMilli = cpuUsed }
  r.memoryCapacityBytes = memory
  r.memoryRequestedBytes = memoryRequested
  if let memoryUsed { r.memoryUsedBytes = memoryUsed }
  r.pods = pods
  r.podsCapacity = podsCapacity
  return r
}

private func node(_ name: String, _ r: Kubepulse_V1_Resources = resources()) -> Kubepulse_V1_NodeResources {
  var n = Kubepulse_V1_NodeResources()
  n.name = name
  n.resources = r
  return n
}

@Suite struct LoadTests {
  // MARK: Prozent

  @Test func percentIsRoundedToTheNearestInteger() {
    #expect(Load.percent(212, of: 550) == 39)
    #expect(Load.percent(3400, of: 8000) == 43)
    // Die Hälfte rundet auf.
    #expect(Load.percent(1, of: 8) == 13)
    #expect(Load.percent(0, of: 8) == 0)
    #expect(Load.percent(8, of: 8) == 100)
  }

  @Test func withoutCapacityThereIsNoPercent() {
    #expect(Load.percent(5, of: 0) == nil)
    #expect(Load.percent(5, of: -8) == nil)
  }

  @Test func skewedValuesStayInBounds() {
    // Negatives zählt als 0, mehr als 999 wird nicht gezeigt, riesige Werte laufen nicht über.
    #expect(Load.percent(-5, of: 8) == 0)
    #expect(Load.percent(100, of: 8) == 999)
    #expect(Load.percent(.max, of: 1) == 999)
    #expect(Load.percent(.max, of: .max) == 100)
  }

  // MARK: Farbe

  @Test func lightFollowsTheShownNumber() {
    #expect(Load.light(0) == .green)
    #expect(Load.light(79) == .green)
    #expect(Load.light(80) == .yellow)
    #expect(Load.light(89) == .yellow)
    #expect(Load.light(90) == .red)
    #expect(Load.light(999) == .red)
    #expect(Load.light(nil) == .grey)
  }

  // MARK: Anteile

  @Test func usageIsShownWhenTheClusterReportsIt() {
    let r = ResourceUse(resources(
      cpu: 8000, cpuRequested: 5040, cpuUsed: 3400, memory: 32 * gib, memoryRequested: 25 * gib + gib / 2,
      memoryUsed: 29 * gib + gib / 2))
    #expect(r.cpuShare == LoadShare(percent: 43, measured: true, requestedPercent: 63))
    #expect(r.cpuShare.light == .green)
    #expect(r.memoryShare == LoadShare(percent: 92, measured: true, requestedPercent: 80))
    #expect(r.memoryShare.light == .red)
  }

  @Test func withoutUsageTheRequestedShareIsShown() {
    let r = ResourceUse(resources(cpu: 4000, cpuRequested: 3300, memory: 16 * gib, memoryRequested: 8 * gib))
    #expect(r.cpuShare == LoadShare(percent: 83, measured: false, requestedPercent: 83))
    #expect(r.cpuShare.light == .yellow)
    #expect(r.memoryShare == LoadShare(percent: 50, measured: false, requestedPercent: 50))
  }

  @Test func usageOfZeroIsARealValue() {
    let r = ResourceUse(resources(cpu: 4000, cpuRequested: 3300, cpuUsed: 0))
    #expect(r.cpuShare == LoadShare(percent: 0, measured: true, requestedPercent: 83))
  }

  @Test func podShareIsSlotsInUse() {
    let r = ResourceUse(resources(pods: 212, podsCapacity: 550))
    #expect(r.podShare.percent == 39)
    #expect(r.podShare.light == .green)
  }

  @Test func withoutCapacityTheShareIsUnknownAndGrey() {
    let r = ResourceUse(resources(cpuRequested: 500, cpuUsed: 300, memoryUsed: gib, pods: 12))
    for share in [r.cpuShare, r.memoryShare, r.podShare] {
      #expect(share.percent == nil)
      #expect(share.light == .grey)
      #expect(share.fraction == 0)
    }
  }

  @Test func arcIsClampedToTheFullGauge() {
    #expect(LoadShare(percent: 42, measured: true, requestedPercent: nil).fraction == 0.42)
    #expect(LoadShare(percent: 100, measured: true, requestedPercent: nil).fraction == 1)
    #expect(LoadShare(percent: 250, measured: true, requestedPercent: nil).fraction == 1)
    #expect(LoadShare(percent: nil, measured: false, requestedPercent: nil).fraction == 0)
  }

  // MARK: Ungeprüfte Eingaben

  @Test func negativeNumbersFromTheAgentAreNotTrusted() {
    let r = ResourceUse(resources(
      cpu: -8000, cpuRequested: -1, cpuUsed: -5, memory: -1, memoryRequested: -1, memoryUsed: -1, pods: -3,
      podsCapacity: -110))
    // Kapazität und Reservierung 0 (= unbekannt), Verbrauch unbekannt.
    #expect(r == ResourceUse(
      cpuCapacityMilli: 0, cpuRequestedMilli: 0, cpuUsedMilli: nil, memoryCapacityBytes: 0, memoryRequestedBytes: 0,
      memoryUsedBytes: nil, pods: 0, podsCapacity: 0))
    // Negativer Verbrauch bei gültiger Kapazität: wie ohne Messwerte.
    let noUsage = ResourceUse(resources(cpu: 4000, cpuRequested: 2000, cpuUsed: -1))
    #expect(noUsage.cpuShare == LoadShare(percent: 50, measured: false, requestedPercent: 50))
  }

  @Test func nodesKeepTheOrderOfTheAgentAndAreCappedAtTwenty() {
    let sent = (1...25).map { node("node-\($0)", resources(cpu: 4000, cpuRequested: Int64($0) * 100)) }
    let nodes = Load.nodes(sent)
    #expect(nodes.count == 20)
    #expect(nodes.map(\.name) == (1...20).map { "node-\($0)" })
    #expect(nodes.first?.resources.cpuRequestedMilli == 100)
  }

  @Test func nodeWithoutAVisibleNameShowsADash() {
    #expect(Load.nodes([node("\u{200B}\u{00A0}")]).map(\.name) == ["–"])
  }

  @Test func nodeNamesAreCleaned() {
    let nodes = Load.nodes([node("wor\u{1B}[31mker\n-1\u{202E}"), node(String(repeating: "n", count: 500))])
    #expect(nodes.first?.name == "wor[31mker-1")
    #expect(nodes.last?.name.count == EventLog.maxFieldLength)
  }

  @Test func nodeWithoutResourcesShowsNoData() {
    var n = Kubepulse_V1_NodeResources()
    n.name = "node-1"
    let nodes = Load.nodes([n])
    #expect(nodes.first?.resources.cpuShare.percent == nil)
  }
}
