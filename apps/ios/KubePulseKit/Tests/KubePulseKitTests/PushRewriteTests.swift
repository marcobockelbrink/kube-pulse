import Foundation
import Testing
@testable import KubePulseKit

/// Was die Notification Service Extension aus einer Mitteilung macht.
@Suite struct PushRewriteTests {
  private let generic = "Ein Cluster hat seinen Status geändert"

  private func entry(_ switches: PushSwitches) throws -> (PushVectors, PushEntry) {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.details.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return (v, PushEntry(name: "Produktion", config: try PushClusterConfig(p), switches: switches))
  }

  @Test func knownClusterGetsNameAndDetails() throws {
    let (v, e) = try entry(PushSwitches(red: true, yellow: false, green: false, details: true))
    let info: [AnyHashable: Any] = ["cid": v.details.cluster_id, "st": "red", "d": v.details.blob]
    let c = PushRewrite.content(userInfo: info, entry: e, language: "de")
    #expect(c.title == "Produktion ist rot")
    #expect(c.body == "1 Node nicht bereit, 2 Pods im Crash-Loop: node-a, web-7d9f")
    #expect(c.thread == v.details.cluster_id)
  }

  @Test func detailsSwitchOffShowsOnlyTitle() throws {
    let (v, e) = try entry(.defaultNew)
    let info: [AnyHashable: Any] = ["cid": v.details.cluster_id, "st": "red", "d": v.details.blob]
    let c = PushRewrite.content(userInfo: info, entry: e, language: "de")
    #expect(c.title == "Produktion ist rot")
    #expect(c.body == "")
  }

  @Test func statusSwitchOffIsGeneric() throws {
    let (v, e) = try entry(.defaultNew)
    let c = PushRewrite.content(userInfo: ["cid": v.details.cluster_id, "st": "yellow"], entry: e, language: "de")
    #expect(c.title == generic)
    #expect(c.body == "")
    #expect(c.thread == v.details.cluster_id)
  }

  @Test(arguments: [
    ("unreachable", "Produktion ist nicht erreichbar", "Produktion is unreachable"),
    ("not_awake", "Produktion ist nicht aufgewacht", "Produktion did not wake up"),
    ("reachable", "Produktion ist wieder erreichbar", "Produktion is reachable again"),
  ])
  func silenceNoticesCarryTheClusterName(status: String, de: String, en: String) throws {
    let (v, e) = try entry(PushSwitches(red: false, yellow: false, green: false, details: true, unreachable: true))
    let info: [AnyHashable: Any] = ["cid": v.cluster_id, "st": status, "d": v.details.blob]
    #expect(PushRewrite.content(userInfo: info, entry: e, language: "de") == .init(title: de, body: "", thread: v.cluster_id))
    #expect(PushRewrite.content(userInfo: info, entry: e, language: "en").title == en)
  }

  /// Die drei Mitteilungen hängen am Schalter „Nicht erreichbar“, nicht an Rot, Gelb oder Grün.
  @Test func silenceNoticesNeedTheirSwitch() throws {
    let (v, e) = try entry(PushSwitches(red: true, yellow: true, green: true, details: true))
    for status in ["unreachable", "not_awake", "reachable"] {
      let c = PushRewrite.content(userInfo: ["cid": v.cluster_id, "st": status], entry: e, language: "de")
      #expect(c.title == "Ein Cluster hat seinen Status geändert", "\(status)")
    }
    let (_, only) = try entry(PushSwitches(red: false, yellow: false, green: false, details: false, unreachable: true))
    #expect(PushRewrite.content(userInfo: ["cid": v.cluster_id, "st": "red"], entry: only, language: "de").title == "Ein Cluster hat seinen Status geändert")
  }

  @Test func unknownClusterIsGeneric() throws {
    let v = try PushVectors.load()
    let c = PushRewrite.content(userInfo: ["cid": v.details.cluster_id, "st": "red"], entry: nil, language: "en")
    #expect(c.title == "A cluster changed its status")
    #expect(c.thread == v.details.cluster_id)
  }

  @Test func entryOfOtherClusterIsGeneric() throws {
    let (_, e) = try entry(.defaultNew)
    let other = String(repeating: "a", count: 32)
    let c = PushRewrite.content(userInfo: ["cid": other, "st": "red"], entry: e, language: "de")
    #expect(c.title == generic)
  }

  @Test func brokenDetailsStillShowTitle() throws {
    let (v, e) = try entry(PushSwitches(red: true, yellow: false, green: false, details: true))
    let c = PushRewrite.content(userInfo: ["cid": v.details.cluster_id, "st": "red", "d": "AAAA"], entry: e, language: "de")
    #expect(c.title == "Produktion ist rot")
    #expect(c.body == "")
  }

  @Test func invalidPayloadIsGenericWithoutThread() {
    let c = PushRewrite.content(userInfo: ["st": "red"], entry: nil, language: "de")
    #expect(c.title == generic)
    #expect(c.thread == nil)
  }
}
