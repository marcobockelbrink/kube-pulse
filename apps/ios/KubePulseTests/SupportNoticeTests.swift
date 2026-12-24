import KubePulseKit
import XCTest

@testable import KubePulse

extension AppModelTests {
  // MARK: Schalter „Support-Ende“

  func testNewClusterSubscribesWithTheSupportSwitch() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    XCTAssertEqual(rig.relay.calls.first, .put(cluster: cfg.clusterID, switches: .defaultNew, token: apnsToken))
    XCTAssertTrue(PushSwitches.defaultNew.supportEnd)
    XCTAssertTrue(model.supportNoticesSupported(id))
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.switches.supportEnd, true, "die Extension braucht den Schalter")
  }

  /// Ein Relay ohne `support`: Die übrigen Schalter gelten, dieser ist gesperrt und wird am nächsten Tag still nachgeholt.
  func testRelayWithoutSupportDefersOnlyThisSwitch() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noSupportNotices = true
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    var rest = PushSwitches.defaultNew
    rest.supportEnd = false
    XCTAssertEqual(model.pushRecords[id]?.active, rest)
    XCTAssertFalse(model.supportNoticesSupported(id))
    XCTAssertTrue(model.nodeNoticesSupported(id))
    let calls = rig.relay.calls.count
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls, "nicht vor Ablauf eines Tages")

    rig.relay.noSupportNotices = false
    clock.advance(25 * 3600)
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: .defaultNew, token: apnsToken))
    XCTAssertEqual(model.pushRecords[id]?.active, .defaultNew)
    XCTAssertTrue(model.supportNoticesSupported(id))
    XCTAssertNil(model.pushRecords[id]?.deferredSupport)
    XCTAssertNil(model.pushProblem)
  }

  /// Bestand vor dem Update: Cluster mit Mitteilungen bekommen den Schalter einmal still dazu, Cluster ohne bleiben aus.
  func testExistingSubscriptionsGetTheSupportSwitchOnce() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let on = try await addCluster(first, name: "Produktion", push: true)
    let off = try await addCluster(first, name: "Staging", push: false)
    await first.didReceiveAPNsToken(apnsToken)
    // Ablage der vorigen Version: Zertifikate bewusst aus, ohne `supportEnd`.
    let old = #"{"\#(on.uuidString)":{"clusterID":"\#(cfg.clusterID)","active":{"red":true,"yellow":true,"green":false,"details":false,"unreachable":true,"cveMin":"high","nodeLost":true},"attempts":0}}"#
    defaults.set(Data(old.utf8), forKey: AppModel.pushRecordsKey)
    defaults.removeObject(forKey: AppModel.supportMigratedKey)

    rig.relay.fail(.unavailable, times: 1)
    let model = makeModel(push: rig.env)
    await model.syncPush()
    XCTAssertNil(model.pushProblem, "keine Fehlermeldung für etwas, das der Nutzer nicht ausgelöst hat")
    XCTAssertEqual(model.pushRecords[on]?.active.supportEnd, false, "angemeldet erst, wenn der Relay es angenommen hat")

    await model.syncPush()
    let want = PushSwitches(red: true, yellow: true, green: false, details: false, unreachable: true, cveMin: .high, nodeLost: true, supportEnd: true)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: want, token: apnsToken))
    XCTAssertEqual(model.pushState(of: on), .ready(want, blocked: false), "die übrigen Schalter bleiben")
    XCTAssertEqual(model.pushState(of: off), .ready(.off, blocked: false))

    // Wer danach ausschaltet, bleibt aus.
    var without = want
    without.supportEnd = false
    await model.setPush(without, for: on)
    let count = rig.relay.calls.count
    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, count, "nur einmal")
    XCTAssertEqual(again.pushState(of: on), .ready(without, blocked: false))
  }

  /// Nur „Support-Ende“ an und der Relay kennt es nicht: Auch ohne einen anderen Schalter fragt die App am nächsten Tag neu.
  func testOnlyADeferredSwitchIsRetriedToo() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    rig.relay.noSupportNotices = true
    let only = PushSwitches(red: false, yellow: false, green: false, details: false, supportEnd: true)
    var rest = PushSwitches.defaultNew
    rest.supportEnd = false
    await model.setPush(rest, for: id)
    await model.setPush(only, for: id)
    XCTAssertEqual(model.pushRecords[id]?.active, .off)
    XCTAssertFalse(model.supportNoticesSupported(id))

    rig.relay.noSupportNotices = false
    rig.relay.fail(.unavailable, times: 4)
    clock.advance(25 * 3600)
    for _ in 0..<4 { await model.syncPush() }
    XCTAssertNil(model.pushProblem, "still und ohne aufzugeben")
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: cfg.clusterID, switches: only, token: apnsToken))
    XCTAssertEqual(model.pushRecords[id]?.active, only)
    XCTAssertTrue(model.supportNoticesSupported(id))
  }

  /// Wer alles ausschaltet, bekommt nichts nachgeholt; der Schalter ist wieder frei.
  func testAllOffForgetsTheDeferral() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    rig.relay.noSupportNotices = true
    let clock = Clock(Date())
    let model = makeModel(now: { clock.now }, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    await model.setPush(.off, for: id)
    let calls = rig.relay.calls.count
    clock.advance(25 * 3600)
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, calls)
    XCTAssertEqual(model.pushState(of: id), .ready(.off, blocked: false))
    XCTAssertTrue(model.supportNoticesSupported(id))
  }

  /// Der letzte Tag gilt in UTC: Westlich davon steht nicht der Vortag da.
  func testDayIsTheSameWestOfUTC() throws {
    let before = NSTimeZone.default
    defer { NSTimeZone.default = before }
    NSTimeZone.default = try XCTUnwrap(TimeZone(identifier: "America/Los_Angeles"))
    let iso = ISO8601DateFormatter()
    let d = SupportDetails(version: "1.35", ends: try XCTUnwrap(iso.date(from: "2027-02-28T00:00:00Z")))
    let n = PushNotice(userInfo: ["cid": String(repeating: "a", count: 32), "st": "notice_new", "k": "support", "n": 1, "lvl": "due"])
    let t = PushText.render(try XCTUnwrap(n), name: "P", support: d, language: "de", now: try XCTUnwrap(iso.date(from: "2027-02-14T08:00:00Z")))
    XCTAssertEqual(t.body, "Kubernetes 1.35: Support endet in 14 Tagen (28.02.2027)")
  }

  func testMigrationSetsTheSupportSwitchInTheDefaults() async throws {
    defaults.set(Data(#"{"red":true,"yellow":true,"green":false,"details":false,"unreachable":true,"cveMin":"high","certMin":"d30","nodeLost":true}"#.utf8), forKey: AppModel.pushDefaultsKey)
    for k in [AppModel.silenceMigratedKey, AppModel.noticesMigratedKey, AppModel.certsMigratedKey, AppModel.nodesMigratedKey] {
      defaults.set(true, forKey: k)
    }
    let model = makeModel(push: pushRig(.available(try pushConfig(1))).env)
    XCTAssertTrue(model.pushDefaults.supportEnd)
  }

  func testSupportTexts() {
    for (key, de, en) in [
      ("push.support", "Support-Ende", "End of support"),
      ("push.supportFooter",
        "Support-Ende: Mitteilung 60 und 14 Tage bevor der Support der Kubernetes-Version endet und am Tag danach. Mit „Details mitsenden“ nennt sie Version und Datum. Nicht bei Anbieter-Versionen wie GKE, EKS oder k3s.",
        "End of support: notifies 60 and 14 days before support for the Kubernetes version ends, and the day after. With “Include details” it names version and date. Not for provider versions such as GKE, EKS or k3s."),
      ("push.supportUnsupported", "Dein Relay kennt Hinweise zum Support-Ende noch nicht",
        "Your relay does not support notices about the end of support yet"),
    ] {
      XCTAssertEqual(L10n.string(key, language: "de"), de)
      XCTAssertEqual(L10n.string(key, language: "en"), en)
    }
    XCTAssertTrue(L10n.string("add.push.defaultsNote", language: "de").contains("Support-Ende"))
    XCTAssertTrue(L10n.string("add.push.defaultsNote", language: "en").contains("end of support"))
  }
}
