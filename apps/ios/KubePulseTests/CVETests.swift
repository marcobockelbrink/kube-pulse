import Foundation
import KubePulseKit
import XCTest

@testable import KubePulse

// Sicherheitslücken (Entwurf `2026-12-18-kubernetes-cve-design.md`): Schwelle je Cluster beim Relay,
// Texte im Detail, Beispiel-Fund in der Demo.

extension AppModelTests {
  func testNewClusterSubscribesWithThresholdHigh() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    guard case .put(_, let switches, _)? = rig.relay.calls.first else { return XCTFail("keine Anmeldung") }
    XCTAssertEqual(switches.cveMin, .high)
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .high)
    XCTAssertTrue(model.noticesSupported(id))
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.switches.cveMin, .high, "die Extension braucht die Schwelle")
  }

  func testChangingTheThresholdSubscribesAgain() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    var s = PushSwitches.defaultNew
    s.cveMin = .critical
    await model.setPush(s, for: id)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: s, token: apnsToken))
    XCTAssertEqual(model.pushState(of: id), .ready(s, blocked: false))
  }

  /// Nur die Schwelle an (alles andere aus) bleibt eine Anmeldung.
  func testThresholdAloneKeepsTheSubscription() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let only = PushSwitches(red: false, yellow: false, green: false, details: false, cveMin: .medium)
    await model.setPush(only, for: id)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: only, token: apnsToken))
    XCTAssertFalse(rig.relay.calls.contains(.delete(cluster: cfg.clusterID)))
  }

  /// Ein Relay ohne Hinweise: Die Schwelle steht aus, wie der Relay sie kennt; die Auswahl verschwindet.
  func testRelayWithoutNoticesKeepsTheThresholdOff() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noNotices = true
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .off)
    XCTAssertTrue(model.pushRecords[id]?.active.unreachable == true)
    XCTAssertFalse(model.noticesSupported(id))
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.switches.cveMin, .off)
  }

  /// Bestand vor dem Update: Jeder angemeldete Cluster meldet sich einmal neu an, jetzt mit Schwelle „ab hoch“,
  /// still und ohne aufzugeben. Cluster ohne Schalter bleiben aus.
  func testExistingSubscriptionsGetThresholdHighOnce() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let on = try await addCluster(first, name: "Produktion", push: true)
    let off = try await addCluster(first, name: "Staging", push: false)
    await first.didReceiveAPNsToken(apnsToken)
    let old = #"{"\#(on.uuidString)":{"clusterID":"\#(cfg.clusterID)","active":{"red":true,"yellow":false,"green":false,"details":false,"unreachable":true},"attempts":0}}"#
    defaults.set(Data(old.utf8), forKey: AppModel.pushRecordsKey)
    defaults.removeObject(forKey: AppModel.noticesMigratedKey)
    let before = rig.relay.calls.count

    rig.relay.fail(.unavailable, times: 4)
    let model = makeModel(push: rig.env)
    for _ in 0..<4 { await model.syncPush() }
    XCTAssertNil(model.pushProblem, "keine Fehlermeldung für etwas, das der Nutzer nicht ausgelöst hat")
    XCTAssertEqual(model.pushRecords[on]?.active.cveMin, .off, "angemeldet erst, wenn der Relay es angenommen hat")

    await model.syncPush()
    let want = PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true, cveMin: .high)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: want, token: apnsToken))
    XCTAssertEqual(model.pushState(of: on), .ready(want, blocked: false))
    XCTAssertEqual(model.pushState(of: off), .ready(.off, blocked: false))

    let count = rig.relay.calls.count
    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, count, "nur einmal")
    XCTAssertGreaterThan(count, before)
  }

  func testMigrationSetsTheThresholdInTheDefaults() async throws {
    defaults.set(Data(#"{"red":true,"yellow":true,"green":false,"details":false,"unreachable":true}"#.utf8), forKey: AppModel.pushDefaultsKey)
    defaults.set(true, forKey: AppModel.silenceMigratedKey)
    defaults.removeObject(forKey: AppModel.noticesMigratedKey)
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    XCTAssertEqual(model.pushDefaults.cveMin, .high)
  }
}

@MainActor
final class CVEAppTests: XCTestCase {
  override func tearDown() async throws {
    DemoScenario.resetDefaults()
  }

  private func finding(current: [(String, Int32)], fixed: [String]) -> Vulnerability {
    var x = Kubepulse_V1_Vulnerability()
    x.id = "CVE-2026-1234"
    x.component = "kubelet"
    x.severity = .high
    x.current = current.map {
      var c = Kubepulse_V1_VersionCount()
      c.version = $0.0
      c.nodes = $0.1
      return c
    }
    x.fixedVersions = fixed
    var p = Kubepulse_V1_Pulse()
    p.cve.state = .ok
    p.cve.vulnerabilities = [x]
    return CVEList(p).vulnerabilities[0]
  }

  func testVersionLine() {
    let v = finding(current: [("1.31.2", 3), ("1.31.4", 1)], fixed: ["1.31.6", "1.32.1"])
    XCTAssertEqual(CVEText.versions(v, language: "de"), "1.31.2 (3 Nodes), 1.31.4 (1 Node) → behoben in 1.31.6, 1.32.1")
    XCTAssertEqual(CVEText.versions(v, language: "en"), "1.31.2 (3 nodes), 1.31.4 (1 node) → fixed in 1.31.6, 1.32.1")
    let api = finding(current: [("1.31.2", 0)], fixed: [])
    XCTAssertEqual(CVEText.versions(api, language: "de"), "1.31.2 → noch kein Fix")
    XCTAssertEqual(CVEText.versions(api, language: "en"), "1.31.2 → no fix yet")
  }

  func testTexts() {
    XCTAssertEqual(CVEText.level(.critical, language: "de"), "kritisch")
    XCTAssertEqual(CVEText.level(.medium, language: "en"), "medium")
    XCTAssertEqual(L10n.string("cve.noPush", language: "de"), "CVE-Prüfung braucht eingerichtete Mitteilungen")
    XCTAssertEqual(L10n.string("cve.agentTooOld", language: "de"), "Agent kennt die CVE-Prüfung noch nicht, bitte aktualisieren")
    XCTAssertEqual(L10n.string("cve.managed", language: "de"), "Managed-Cluster: Bulletin des Anbieters prüfen")
    XCTAssertEqual(L10n.format("cve.more %lld", 3, language: "de"), "+3 weitere")
    XCTAssertEqual(L10n.string("push.notice", language: "de"), PushText.genericNotice(language: "de"), "Rückfalltext des Relays")
    XCTAssertEqual(L10n.string("push.notice", language: "en"), PushText.genericNotice(language: "en"))
    for t in CVEThreshold.allCases {
      XCTAssertNotEqual(L10n.string(CVEText.thresholdKey(t), language: "de"), CVEText.thresholdKey(t))
    }
  }

  /// Die Demo zeigt einen Beispiel-Fund (Produktion, auch nach dem Wechsel auf Grün), die Farbe bleibt.
  func testDemoProductionHasAFinding() throws {
    let model = DemoScenario.makeModel()
    let prod = try XCTUnwrap(model.clusters.first { $0.config.name == "Produktion" }?.id)
    let s = model.summary(of: prod, now: Date())
    XCTAssertEqual(s.cve?.badge, CVEList.Badge(count: 1, level: .high))
    XCTAssertEqual(s.cve?.isStale(now: Date()), false)
    XCTAssertNotNil(s.cve?.vulnerabilities.first?.url)
    XCTAssertEqual(s.light, .red)
    XCTAssertEqual(CVEList(DemoScenario.productionGreen()).badge?.count, 1)
    let lab = try XCTUnwrap(model.clusters.first { $0.config.name == "docker-lab" }?.id)
    XCTAssertNil(model.summary(of: lab, now: Date()).cve?.badge)
  }
}
