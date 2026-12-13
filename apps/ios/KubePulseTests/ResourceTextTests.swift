import Foundation
import KubePulseKit
import XCTest

@testable import KubePulse

// Auslastung (Tachos, Balken je Node): Texte und Aufbereitung für das Detail.

final class ResourceTextTests: XCTestCase {
  private let gib: Int64 = 1024 * 1024 * 1024
  private let mib: Int64 = 1024 * 1024
  private let now = Date(timeIntervalSince1970: 1_797_166_800)

  /// 8 Kerne, 32 GiB, 550 Pod-Plätze; mit Messwerten.
  private var measured: ResourceUse {
    ResourceUse(
      cpuCapacityMilli: 8000, cpuRequestedMilli: 5040, cpuUsedMilli: 3360, memoryCapacityBytes: 32 * gib,
      memoryRequestedBytes: 32 * gib * 8 / 10, memoryUsedBytes: 32 * gib * 3875 / 10000, pods: 212, podsCapacity: 550)
  }

  /// 4 Kerne, 16 GiB; der Cluster meldet keinen Verbrauch.
  private var unmeasured: ResourceUse {
    ResourceUse(
      cpuCapacityMilli: 4000, cpuRequestedMilli: 3300, memoryCapacityBytes: 16 * gib, memoryRequestedBytes: 8 * gib,
      pods: 96, podsCapacity: 440)
  }

  // MARK: Prozent

  func testPercentIsWrittenAsTheLanguageDoes() {
    // Deutsch mit geschütztem Leerzeichen, Englisch ohne.
    XCTAssertEqual(ResourceText.percent(42, language: "de"), "42\u{00A0}%")
    XCTAssertEqual(ResourceText.percent(42, language: "en"), "42%")
    XCTAssertEqual(ResourceText.percent(nil, language: "de"), "–")
    XCTAssertEqual(ResourceText.percent(nil, language: "en"), "–")
  }

  // MARK: Tachos

  func testGaugeShowsUsageWithTheRequestedShareBelow() {
    XCTAssertEqual(
      ResourceText.cpuGauge(measured, language: "de"),
      GaugeTexts(
        title: "CPU", value: "42\u{00A0}%", kind: "genutzt", note: "reserviert 63\u{00A0}%",
        spoken: "CPU: 42 Prozent genutzt, 63 Prozent reserviert, 3,4 von 8 Kernen"))
    XCTAssertEqual(
      ResourceText.cpuGauge(measured, language: "en"),
      GaugeTexts(
        title: "CPU", value: "42%", kind: "used", note: "requested 63%",
        spoken: "CPU: 42 percent used, 63 percent requested, 3.4 of 8 cores"))
    XCTAssertEqual(
      ResourceText.memoryGauge(measured, language: "de"),
      GaugeTexts(
        title: "RAM", value: "39\u{00A0}%", kind: "genutzt", note: "reserviert 80\u{00A0}%",
        spoken: "RAM: 39 Prozent genutzt, 80 Prozent reserviert, 12,4 von 32 GiB"))
  }

  func testGaugeWithoutMetricsShowsTheRequestedShare() {
    XCTAssertEqual(
      ResourceText.cpuGauge(unmeasured, language: "de"),
      GaugeTexts(
        title: "CPU", value: "83\u{00A0}%", kind: "reserviert", note: "keine Messwerte",
        spoken: "CPU: 83 Prozent reserviert, 3,3 von 4 Kernen, keine Messwerte"))
    XCTAssertEqual(
      ResourceText.memoryGauge(unmeasured, language: "en"),
      GaugeTexts(
        title: "RAM", value: "50%", kind: "requested", note: "no metrics",
        spoken: "RAM: 50 percent requested, 8 of 16 GiB, no metrics"))
  }

  func testGaugeWithoutCapacityShowsNoData() {
    let r = ResourceUse(cpuRequestedMilli: 500, cpuUsedMilli: 300, memoryUsedBytes: gib, pods: 12)
    XCTAssertEqual(
      ResourceText.cpuGauge(r, language: "de"),
      GaugeTexts(title: "CPU", value: "–", kind: "", note: "keine Angabe", spoken: "CPU: keine Angabe"))
    XCTAssertEqual(
      ResourceText.memoryGauge(r, language: "en"),
      GaugeTexts(title: "RAM", value: "–", kind: "", note: "no data", spoken: "RAM: no data"))
    XCTAssertEqual(
      ResourceText.podsGauge(r, language: "de"),
      GaugeTexts(title: "Pods", value: "–", kind: "", note: "keine Angabe", spoken: "Pods: keine Angabe"))
  }

  func testPodsGaugeShowsSlotsInUse() {
    XCTAssertEqual(
      ResourceText.podsGauge(measured, language: "de"),
      GaugeTexts(
        title: "Pods", value: "39\u{00A0}%", kind: "belegt", note: "212 / 550", spoken: "Pods: 39 Prozent belegt, 212 von 550"))
    XCTAssertEqual(
      ResourceText.podsGauge(measured, language: "en"),
      GaugeTexts(title: "Pods", value: "39%", kind: "used", note: "212 / 550", spoken: "Pods: 39 percent used, 212 of 550"))
  }

  // MARK: Absolute Werte (nur in der Ansage)

  func testCoresAreSpokenWithAtMostOneDecimal() {
    XCTAssertEqual(ResourceText.cores(3360, of: 8000, language: "de"), "3,4 von 8 Kernen")
    XCTAssertEqual(ResourceText.cores(12_000, of: 96_000, language: "en"), "12 of 96 cores")
    // „von 1 Kern“, sonst „Kernen“ (auch bei 0,5 oder 1,5).
    XCTAssertEqual(ResourceText.cores(500, of: 1000, language: "de"), "0,5 von 1 Kern")
    XCTAssertEqual(ResourceText.cores(500, of: 1000, language: "en"), "0.5 of 1 core")
    XCTAssertEqual(ResourceText.cores(250, of: 1500, language: "de"), "0,3 von 1,5 Kernen")
  }

  func testMemoryIsSpokenInGiBOrBelowOneGiBInMiB() {
    XCTAssertEqual(ResourceText.memory(32 * gib * 3875 / 10000, of: 32 * gib, language: "de"), "12,4 von 32 GiB")
    XCTAssertEqual(ResourceText.memory(gib / 2, of: gib, language: "en"), "0.5 of 1 GiB")
    XCTAssertEqual(ResourceText.memory(256 * mib, of: 512 * mib, language: "de"), "256 von 512 MiB")
    // Ohne Tausendertrennzeichen.
    XCTAssertEqual(ResourceText.memory(1024 * gib, of: 2048 * gib, language: "de"), "1024 von 2048 GiB")
  }

  // MARK: Je Node

  func testNodeRowIsSpokenAsOneSentence() {
    let node = NodeResourceUse(
      name: "node-1",
      resources: ResourceUse(
        cpuCapacityMilli: 8000, cpuRequestedMilli: 6400, cpuUsedMilli: 5200, memoryCapacityBytes: 32 * gib,
        memoryRequestedBytes: 27 * gib, memoryUsedBytes: 29 * gib))
    XCTAssertEqual(ResourceText.nodeSpoken(node, language: "de"), "node-1: CPU 65 Prozent genutzt, RAM 91 Prozent genutzt")
    XCTAssertEqual(ResourceText.nodeSpoken(node, language: "en"), "node-1: CPU 65 percent used, RAM 91 percent used")
    let lab = NodeResourceUse(name: "node-2", resources: unmeasured)
    XCTAssertEqual(
      ResourceText.nodeSpoken(lab, language: "de"), "node-2: CPU 83 Prozent reserviert, RAM 50 Prozent reserviert")
    let unknown = NodeResourceUse(name: "node-3", resources: ResourceUse())
    XCTAssertEqual(ResourceText.nodeSpoken(unknown, language: "de"), "node-3: CPU keine Angabe, RAM keine Angabe")
  }

  func testBarWithoutMetricsCarriesARequestedHint() {
    XCTAssertEqual(ResourceText.barHint(unmeasured.cpuShare, language: "de"), "reserviert")
    XCTAssertEqual(ResourceText.barHint(unmeasured.cpuShare, language: "en"), "requested")
    XCTAssertNil(ResourceText.barHint(measured.cpuShare, language: "de"))
    // Ohne Zahl gibt es nichts zu erklären.
    XCTAssertNil(ResourceText.barHint(ResourceUse().cpuShare, language: "de"))
  }

  func testNoteWhenNotAllNodesAreListed() {
    XCTAssertEqual(
      ResourceText.nodesListed(20, of: 37, language: "de"), "Die 20 am stärksten ausgelasteten von 37 Nodes")
    XCTAssertEqual(ResourceText.nodesListed(20, of: 37, language: "en"), "The 20 most loaded of 37 nodes")
    XCTAssertNil(ResourceText.nodesListed(3, of: 3, language: "de"))
    XCTAssertNil(ResourceText.nodesListed(3, of: 0, language: "de"))
  }

  // MARK: Aufbereitung (ClusterSummary)

  private func summary(_ p: Kubepulse_V1_Pulse) -> ClusterSummary {
    ClusterSummary(state: .live(p, receivedAt: now), now: now)
  }

  private func node(_ name: String, cpu: Int64, requested: Int64) -> Kubepulse_V1_NodeResources {
    var n = Kubepulse_V1_NodeResources()
    n.name = name
    n.resources.cpuCapacityMilli = cpu
    n.resources.cpuRequestedMilli = requested
    return n
  }

  /// Der Zahlen-Formatierer wird je Sprache einmal gebaut und wiederverwendet.
  func testAmountFormatterIsReusedPerLanguage() {
    XCTAssertTrue(ResourceText.amountFormatter(language: "de") === ResourceText.amountFormatter(language: "de"))
    XCTAssertFalse(ResourceText.amountFormatter(language: "de") === ResourceText.amountFormatter(language: "en"))
    XCTAssertTrue(ResourceText.amountFormatter(language: nil) === ResourceText.amountFormatter(language: nil))
    XCTAssertEqual(ResourceText.cores(3400, of: 8000, language: "de"), "3,4 von 8 Kernen")
    XCTAssertEqual(ResourceText.cores(3400, of: 8000, language: "en"), ResourceText.cores(3400, of: 8000, language: "en"))
  }

  func testOlderAgentWithoutResourcesShowsNoGauges() {
    var p = Kubepulse_V1_Pulse()
    p.status = .green
    p.nodesTotal = 3
    let s = summary(p)
    XCTAssertNil(s.resources)
    XCTAssertTrue(s.nodeResources.isEmpty)
    XCTAssertNil(s.nodesListedNote(language: "de"))
  }

  func testSummaryCarriesResourcesAndAtMostTwentyNodes() {
    var p = Kubepulse_V1_Pulse()
    p.status = .green
    p.nodesTotal = 37
    p.resources.cpuCapacityMilli = 148_000
    p.resources.cpuRequestedMilli = -1
    p.resources.cpuUsedMilli = 62_160
    p.nodeResources = (1...25).map { node("node-\($0)\n", cpu: 4000, requested: 2000) }
    let s = summary(p)
    XCTAssertEqual(s.resources?.cpuShare, LoadShare(percent: 42, measured: true, requestedPercent: 0))
    XCTAssertEqual(s.nodeResources.count, 20)
    XCTAssertEqual(s.nodeResources.first?.name, "node-1")
    XCTAssertEqual(s.nodesListedNote(language: "de"), "Die 20 am stärksten ausgelasteten von 37 Nodes")
  }

  func testResourcesNeverChangeTheLight() {
    var p = Kubepulse_V1_Pulse()
    p.status = .green
    p.intervalSeconds = 15
    p.resources.cpuCapacityMilli = 1000
    p.resources.cpuUsedMilli = 1000
    XCTAssertEqual(summary(p).light, .green)
    XCTAssertEqual(summary(p).resources?.cpuShare.light, .red)
  }
}
