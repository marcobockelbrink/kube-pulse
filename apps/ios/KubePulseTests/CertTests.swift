import Foundation
import KubePulseKit
import XCTest

@testable import KubePulse

// Zertifikate (Plan `2026-12-20-certificates.md`, Aufgabe 7): Schwelle je Cluster beim Relay mit Rückfall auf
// Relays, die nur `cve` kennen, stille Umstellung, Texte im Detail, Beispiel in der Demo.

extension AppModelTests {
  func testNewClusterSubscribesWithBothThresholds() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    guard case .put(_, let switches, _)? = rig.relay.calls.first else { return XCTFail("keine Anmeldung") }
    XCTAssertEqual(switches.cveMin, .high)
    XCTAssertEqual(switches.certMin, .d30)
    XCTAssertEqual(model.pushRecords[id]?.active.certMin, .d30)
    XCTAssertTrue(model.certNoticesSupported(id))
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.switches.certMin, .d30, "die Extension braucht die Schwelle")
  }

  /// Ein Relay, der nur `cve` kennt: angemeldet mit `cve`, `cert` vorgemerkt; die Auswahl für Zertifikate ist
  /// gesperrt, die für Sicherheitslücken nicht.
  func testRelayKnowingOnlyCveKeepsCveAndDefersCert() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noCertNotices = true
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .high, "die Schwelle für Sicherheitslücken geht nicht verloren")
    XCTAssertEqual(model.pushRecords[id]?.active.certMin, .off)
    XCTAssertFalse(model.certNoticesSupported(id))
    XCTAssertTrue(model.noticesSupported(id))
    XCTAssertEqual(model.pushRecords[id]?.deferredCert, .d30)
    XCTAssertNil(model.pushRecords[id]?.deferredCVE)
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.switches.cveMin, .high)
    XCTAssertEqual(entry?.switches.certMin, .off)
  }

  /// Am nächsten Tag kann der Relay Zertifikate: Die App holt die Anmeldung still nach, `cve` bleibt.
  func testDeferredCertIsRetriedTheNextDay() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noCertNotices = true
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let calls = rig.relay.calls.count
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls, "nicht vor Ablauf eines Tages")

    rig.relay.noCertNotices = false
    clock.advance(25 * 3600)
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: .defaultNew, token: apnsToken))
    XCTAssertEqual(model.pushRecords[id]?.active.certMin, .d30)
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .high)
    XCTAssertTrue(model.certNoticesSupported(id))
    XCTAssertNil(model.pushRecords[id]?.deferredCert)
  }

  /// Weiter abgelehnt: Neuer Vermerk, wieder einen Tag Ruhe; nie eine Fehlermeldung.
  func testStillRejectedCertWaitsAnotherDay() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noCertNotices = true
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    clock.advance(25 * 3600)
    await model.syncPush()
    let calls = rig.relay.calls.count
    XCTAssertEqual(model.pushRecords[id]?.deferredCert, .d30)
    XCTAssertFalse(model.certNoticesSupported(id))
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .high)
    clock.advance(3600)
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls)
    XCTAssertNil(model.pushProblem)
  }

  /// Ein anderer Schalter sagt nichts darüber, ob der Relay Zertifikate kann: Vermerk bleibt.
  func testUnrelatedToggleKeepsTheCertDeferral() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noCertNotices = true
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    var s = try XCTUnwrap(model.pushRecords[id]?.active)
    s.yellow = true
    await model.setPush(s, for: id)
    XCTAssertFalse(model.certNoticesSupported(id))
    XCTAssertEqual(model.pushRecords[id]?.deferredCert, .d30)
    XCTAssertEqual(model.pushRecords[id]?.active.cveMin, .high)
  }

  /// Nur die Zertifikats-Schwelle an (alles andere aus) bleibt eine Anmeldung.
  func testCertThresholdAloneKeepsTheSubscription() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let only = PushSwitches(red: false, yellow: false, green: false, details: false, certMin: .d7)
    await model.setPush(only, for: id)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: only, token: apnsToken))
    XCTAssertFalse(rig.relay.calls.contains(.delete(cluster: cfg.clusterID)))
  }

  /// Bestand vor dem Update: Jeder angemeldete Cluster meldet sich einmal neu an, jetzt mit Schwelle „ab 30 Tagen“,
  /// still und ohne aufzugeben. Cluster ohne Schalter bleiben aus.
  func testExistingSubscriptionsGetCertThresholdOnce() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let on = try await addCluster(first, name: "Produktion", push: true)
    let off = try await addCluster(first, name: "Staging", push: false)
    await first.didReceiveAPNsToken(apnsToken)
    // Ablage der vorigen Version: mit `cveMin`, ohne `certMin`.
    let old = #"{"\#(on.uuidString)":{"clusterID":"\#(cfg.clusterID)","active":{"red":true,"yellow":false,"green":false,"details":false,"unreachable":true,"cveMin":"high"},"attempts":0}}"#
    defaults.set(Data(old.utf8), forKey: AppModel.pushRecordsKey)
    defaults.removeObject(forKey: AppModel.certsMigratedKey)
    let before = rig.relay.calls.count

    rig.relay.fail(.unavailable, times: 4)
    let model = makeModel(push: rig.env)
    for _ in 0..<4 { await model.syncPush() }
    XCTAssertNil(model.pushProblem, "keine Fehlermeldung für etwas, das der Nutzer nicht ausgelöst hat")
    XCTAssertEqual(model.pushRecords[on]?.active.certMin, .off, "angemeldet erst, wenn der Relay es angenommen hat")

    await model.syncPush()
    let want = PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true, cveMin: .high, certMin: .d30)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: want, token: apnsToken))
    XCTAssertEqual(model.pushState(of: on), .ready(want, blocked: false))
    XCTAssertEqual(model.pushState(of: off), .ready(.off, blocked: false))

    let count = rig.relay.calls.count
    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, count, "nur einmal")
    XCTAssertGreaterThan(count, before)
  }

  func testMigrationSetsTheCertThresholdInTheDefaults() async throws {
    defaults.set(Data(#"{"red":true,"yellow":true,"green":false,"details":false,"unreachable":true,"cveMin":"high"}"#.utf8), forKey: AppModel.pushDefaultsKey)
    defaults.set(true, forKey: AppModel.silenceMigratedKey)
    defaults.set(true, forKey: AppModel.noticesMigratedKey)
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    XCTAssertEqual(model.pushDefaults.certMin, .d30)
    XCTAssertEqual(model.pushDefaults.cveMin, .high)
  }

  /// „Aus“ nach der Umstellung bleibt auch nach einem Neustart aus.
  func testExplicitCertOffSurvivesRestart() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let id = try await addCluster(first, name: "Produktion", push: true)
    await first.didReceiveAPNsToken(apnsToken)
    var off = PushSwitches.defaultNew
    off.certMin = .off
    await first.setPush(off, for: id)
    let calls = rig.relay.calls.count
    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls)
    XCTAssertEqual(again.pushState(of: id), .ready(off, blocked: false))
  }
}

@MainActor
final class CertAppTests: XCTestCase {
  override func tearDown() async throws {
    DemoScenario.resetDefaults()
  }

  private let day: TimeInterval = 86_400
  private let now = Date(timeIntervalSince1970: 1_800_000_000)

  private func remaining(_ s: TimeInterval, _ lang: String) -> String {
    CertText.remaining(now.addingTimeInterval(s), now: now, language: lang)
  }

  func testRemainingTimeTexts() {
    XCTAssertEqual(remaining(5 * day + 3600, "de"), "läuft ab in 5 Tagen")
    XCTAssertEqual(remaining(5 * day + 3600, "en"), "expires in 5 days")
    XCTAssertEqual(remaining(5.5 * day, "de"), "läuft ab in 5 Tagen", "abgerundet, wie die Mitteilung")
    XCTAssertEqual(remaining(day + 60, "de"), "läuft ab in 1 Tag")
    XCTAssertEqual(remaining(day + 60, "en"), "expires in 1 day")
    XCTAssertEqual(remaining(24 * day, "de"), "läuft ab in 24 Tagen")
    XCTAssertEqual(remaining(23 * 3600, "de"), "läuft heute ab")
    XCTAssertEqual(remaining(23 * 3600, "en"), "expires today")
    XCTAssertEqual(remaining(day - 1, "en"), "expires today")
    XCTAssertEqual(remaining(0, "de"), "abgelaufen")
    XCTAssertEqual(remaining(-3 * day, "en"), "expired")
    XCTAssertEqual(remaining(729 * day, "de"), "läuft ab in 729 Tagen", "unter 2 Jahren in Tagen")
    XCTAssertEqual(remaining(730 * day, "de"), "läuft ab in 2 Jahren")
    XCTAssertEqual(remaining(9 * 365 * day + 3 * day, "de"), "läuft ab in 9 Jahren")
    XCTAssertEqual(remaining(9 * 365 * day + 3 * day, "en"), "expires in 9 years")
  }

  private func list(kubelet: Kubepulse_V1_KubeletCertState, unreachable: Int32 = 0) -> CertList {
    var p = Kubepulse_V1_Pulse()
    p.certs.kubeletState = kubelet
    p.certs.kubeletsUnreachable = unreachable
    return CertList(p)!
  }

  func testKubeletLines() {
    XCTAssertEqual(CertText.kubelet(list(kubelet: .ok), language: "de"), "Kubelet: nur Serving-Zertifikat sichtbar")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .ok), language: "en"), "Kubelet: only the serving certificate is visible")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .noAccess), language: "de"), "Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs setzen")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .noAccess), language: "en"), "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .partial, unreachable: 1), language: "de"), "1 Kubelet nicht erreichbar")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .partial, unreachable: 3), language: "de"), "3 Kubelets nicht erreichbar")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .partial, unreachable: 1), language: "en"), "1 kubelet not reachable")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .partial, unreachable: 3), language: "en"), "3 kubelets not reachable")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .off), language: "de"), "Kubelet-Prüfung im Chart ausgeschaltet")
    XCTAssertEqual(CertText.kubelet(list(kubelet: .off), language: "en"), "Kubelet check switched off in the chart")
    XCTAssertNil(CertText.kubelet(list(kubelet: .unspecified), language: "de"))
  }

  /// Teilweise gelesen: Die Zeile „nur Serving-Zertifikat sichtbar“ gehört auch dazu, nicht nur bei OK.
  func testKubeletLinesPartialAlsoShowsServingNote() {
    XCTAssertEqual(CertText.kubeletLines(list(kubelet: .partial, unreachable: 2), language: "de"),
                   ["2 Kubelets nicht erreichbar", "Kubelet: nur Serving-Zertifikat sichtbar"])
    XCTAssertEqual(CertText.kubeletLines(list(kubelet: .partial, unreachable: 1), language: "en"),
                   ["1 kubelet not reachable", "Kubelet: only the serving certificate is visible"])
    XCTAssertEqual(CertText.kubeletLines(list(kubelet: .ok), language: "en"), ["Kubelet: only the serving certificate is visible"])
    XCTAssertEqual(CertText.kubeletLines(list(kubelet: .noAccess), language: "en"), ["Kubelet certificates not reachable – set networkPolicy.nodeCIDRs"])
    XCTAssertEqual(CertText.kubeletLines(list(kubelet: .off), language: "en"), ["Kubelet check switched off in the chart"])
    XCTAssertEqual(CertText.kubeletLines(list(kubelet: .unspecified), language: "en"), [])
  }

  func testOtherTexts() {
    XCTAssertEqual(L10n.string("cert.title", language: "de"), "Zertifikate")
    XCTAssertEqual(L10n.string("cert.title", language: "en"), "Certificates")
    XCTAssertEqual(L10n.format("cert.checked %@", "vor 3 min", language: "de"), "geprüft vor 3 min")
    XCTAssertEqual(L10n.format("cert.checked %@", "3 min ago", language: "en"), "checked 3 min ago")
    XCTAssertEqual(L10n.format("cert.lastRead %@", "vor 3 min", language: "de"), "zuletzt gelesen vor 3 min")
    XCTAssertEqual(L10n.format("cert.lastRead %@", "3 min ago", language: "en"), "last read 3 min ago")
    XCTAssertEqual(L10n.format("cert.moreLocations %lld", 2, language: "de"), "+2 weitere Fundorte")
    XCTAssertEqual(L10n.format("cert.moreLocations %lld", 2, language: "en"), "+2 more locations")
    XCTAssertEqual(L10n.format("cert.more %lld", 4, language: "de"), "+4 weitere")
    XCTAssertEqual(L10n.format("cert.more %lld", 4, language: "en"), "+4 more")
    XCTAssertEqual(L10n.string("push.cert", language: "de"), "Zertifikate")
    XCTAssertEqual(L10n.string("push.cert", language: "en"), "Certificates")
    XCTAssertEqual(L10n.string("push.cert.off", language: "de"), "Aus")
    XCTAssertEqual(L10n.string("push.cert.off", language: "en"), "Off")
    XCTAssertEqual(L10n.string("push.cert.d30", language: "de"), "Alle Stufen (ab 30 Tagen)")
    XCTAssertEqual(L10n.string("push.cert.d30", language: "en"), "All stages (30 days and less)")
    XCTAssertEqual(L10n.string("push.cert.d7", language: "de"), "Nur 7 Tage und kürzer")
    XCTAssertEqual(L10n.string("push.cert.d7", language: "en"), "Only 7 days and less")
    XCTAssertEqual(L10n.string("push.certUnsupported", language: "de"), "Dein Relay kennt Zertifikats-Hinweise noch nicht")
    XCTAssertEqual(L10n.string("push.certUnsupported", language: "en"), "Your relay does not support certificate notices yet")
    for t in CertThreshold.allCases {
      XCTAssertNotEqual(L10n.string(CertText.thresholdKey(t), language: "de"), CertText.thresholdKey(t))
    }
    XCTAssertEqual(CertText.thresholdKey(.off), "push.cert.off")
    XCTAssertEqual(CertText.thresholdKey(.d7), "push.cert.d7")
  }

  func testBadgeAccessibility() {
    XCTAssertEqual(L10n.format("cert.badge %lld", 1, language: "de"), "1 Zertifikat läuft in 30 Tagen oder früher ab")
    XCTAssertEqual(L10n.format("cert.badge %lld", 2, language: "de"), "2 Zertifikate laufen in 30 Tagen oder früher ab")
    XCTAssertEqual(L10n.format("cert.badge %lld", 1, language: "en"), "1 certificate expires within 30 days")
    XCTAssertEqual(L10n.format("cert.badge %lld", 2, language: "en"), "2 certificates expire within 30 days")
  }

  /// Die Demo zeigt im Staging-Cluster kubelet node-3 in 5 Tagen, apiserver in 24 Tagen, cluster-ca in 9 Jahren.
  func testDemoStagingHasCertificates() throws {
    let model = DemoScenario.makeModel()
    let staging = try XCTUnwrap(model.clusters.first { $0.config.name == "Staging" }?.id)
    let now = Date()
    let s = model.summary(of: staging, now: now)
    let certs = try XCTUnwrap(s.certs)
    XCTAssertEqual(certs.certificates.map { "\($0.kind) \($0.name)" }, ["kubelet node-3", "apiserver 10.0.0.10:6443", "cluster-ca cluster-ca"])
    XCTAssertEqual(certs.certificates.map { Int(($0.notAfter.timeIntervalSince(now) / 86_400).rounded()) }, [5, 24, 9 * 365])
    XCTAssertEqual(certs.certificates.map { $0.tone(now: now) }, [.critical, .warning, .neutral])
    XCTAssertEqual(certs.kubelet, .ok)
    XCTAssertEqual(certs.badge(now: now), CertList.Badge(count: 2, tone: .critical))
    XCTAssertTrue(s.showsCerts)
    let prod = try XCTUnwrap(model.clusters.first { $0.config.name == DemoScenario.productionName }?.id)
    XCTAssertNil(model.summary(of: prod, now: now).certs?.badge(now: now), "kein Symbol ohne Zertifikate ab 30 Tagen")
  }

  /// Ohne Feld (alter Agent) oder ohne erste Prüfung zeigt das Detail keinen Abschnitt.
  func testSectionOnlyWithAChecklist() throws {
    var p = Kubepulse_V1_Pulse()
    XCTAssertNil(CertList(p))
    p.certs.kubeletState = .ok
    XCTAssertNotNil(CertList(p))
    func shows(_ p: Kubepulse_V1_Pulse) -> Bool {
      ClusterSummary(state: .live(p, receivedAt: Date()), now: Date()).showsCerts
    }
    XCTAssertFalse(shows(p), "noch nicht geprüft")
    p.certs.checkedTime = .init(date: Date())
    XCTAssertTrue(shows(p))
    XCTAssertFalse(shows(Kubepulse_V1_Pulse()), "Agent ohne die Prüfung")
  }
}
