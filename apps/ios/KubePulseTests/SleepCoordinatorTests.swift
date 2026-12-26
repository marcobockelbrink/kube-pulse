import Foundation
import KubePulseKit
import Synchronization
import XCTest

@testable import KubePulse

/// Schlafzeit, Abmeldung und Stille in der App (Entwurf `2026-12-15-sleep-and-silence-design.md`).
extension AppModelTests {
  private func at(_ s: String) -> Date { ISO8601DateFormatter().date(from: s)! }

  /// Ein Cluster mit Push an, angemeldet beim Relay.
  private func subscribed(_ rig: PushRig, now: @escaping @Sendable () -> Date = { Date() }) async throws -> (AppModel, UUID) {
    let model = makeModel(now: now, push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    return (model, id)
  }

  func testNewClusterSubscribesWithUnreachable() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let (model, id) = try await subscribed(rig)
    XCTAssertEqual(rig.relay.calls.first, .put(cluster: cfg.clusterID, switches: .defaultNew, token: apnsToken))
    XCTAssertTrue(PushSwitches.defaultNew.unreachable)
    XCTAssertTrue(model.silenceSupported(id))
  }

  /// Bestand aus der vorigen App-Version: Beim ersten Start der neuen meldet sich jeder Cluster mit einem
  /// Schalter an einmal neu an, jetzt mit „Nicht erreichbar“. Cluster ohne Schalter bleiben unberührt.
  func testExistingSubscriptionsGetUnreachableOnce() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let on = try await addCluster(first, name: "Produktion", push: true)
    let off = try await addCluster(first, name: "Staging", push: false)
    await first.didReceiveAPNsToken(apnsToken)
    // Ablage so, wie die vorige Version sie schrieb: ohne das Feld, ohne Vermerk der Umstellung.
    let old = #"{"\#(on.uuidString)":{"clusterID":"\#(cfg.clusterID)","active":{"red":true,"yellow":false,"green":false,"details":false},"attempts":0}}"#
    defaults.set(Data(old.utf8), forKey: AppModel.pushRecordsKey)
    defaults.removeObject(forKey: AppModel.silenceMigratedKey)
    let before = rig.relay.calls.count

    let model = makeModel(push: rig.env)
    await model.syncPush()
    let want = PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true)
    XCTAssertEqual(Array(rig.relay.calls.dropFirst(before)), [.put(cluster: cfg.clusterID, switches: want, token: apnsToken)])
    XCTAssertEqual(model.pushState(of: on), .ready(want, blocked: false))
    XCTAssertEqual(model.pushState(of: off), .ready(.off, blocked: false))

    let again = makeModel(push: rig.env)
    await again.syncPush()
    XCTAssertEqual(rig.relay.calls.count, before + 1, "nur einmal")
  }

  /// Gelingt die neue Anmeldung nach dem Update nicht gleich (Relay weg, Cluster schläft), bleibt der
  /// Schalter aus, wie der Relay ihn kennt. Die App gibt nicht auf, meldet keinen Fehler und holt es nach.
  func testMigrationKeepsTryingAndNeverClaimsWhatTheRelayDoesNotKnow() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let first = makeModel(push: rig.env)
    let id = try await addCluster(first, name: "Produktion", push: true)
    await first.didReceiveAPNsToken(apnsToken)
    let old = #"{"\#(id.uuidString)":{"clusterID":"\#(cfg.clusterID)","active":{"red":true,"yellow":false,"green":false,"details":false},"attempts":0}}"#
    defaults.set(Data(old.utf8), forKey: AppModel.pushRecordsKey)
    defaults.removeObject(forKey: AppModel.silenceMigratedKey)

    rig.relay.fail(.unavailable, times: 5)
    let model = makeModel(push: rig.env)
    for _ in 0..<5 { await model.syncPush() }
    XCTAssertNil(model.pushProblem, "keine Fehlermeldung für etwas, das der Nutzer nicht ausgelöst hat")
    XCTAssertEqual(model.pushRecords[id]?.active, PushSwitches(red: true, yellow: false, green: false, details: false))
    XCTAssertFalse(model.sleepAvailable(id) && model.pushRecords[id]?.active.unreachable == true)

    await model.syncPush()
    XCTAssertEqual(model.pushRecords[id]?.active.unreachable, true, "nachgeholt, sobald der Relay antwortet")
    XCTAssertNil(model.pushRecords[id]?.wanted)
  }

  /// Die Voreinstellung für neue Cluster bekommt den Schalter beim Update ebenfalls.
  func testMigrationTurnsUnreachableOnInTheDefaults() async throws {
    defaults.set(Data(#"{"red":true,"yellow":true,"green":false,"details":false}"#.utf8), forKey: AppModel.pushDefaultsKey)
    defaults.removeObject(forKey: AppModel.silenceMigratedKey)
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    // Dazu kommen die Schwellen für Sicherheitslücken und Zertifikate (eigene Umstellungen, `migrateToNotices`, `migrateToCerts`, `migrateToNodes`, `migrateToSupport`).
    XCTAssertEqual(
      model.pushDefaults, PushSwitches(red: true, yellow: true, green: false, details: false, unreachable: true, cveMin: .high, certMin: .d30, nodeLost: true,
        supportEnd: true))
  }

  /// Wer eine bestehende Schlafzeit bearbeitet, verschiebt sie nicht stillschweigend in die eigene Zeitzone.
  func testEditingKeepsTheZoneOfTheSchedule() {
    let berlin = SleepSchedule.custom(sleepAt: "20:00", wakeAt: "07:00", allWeekend: false, tz: "Europe/Berlin")
    let edited = SleepSection.schedule(.custom(sleepAt: "21:00", wakeAt: "07:00", allWeekend: false), editing: berlin, phoneZone: "America/New_York")
    XCTAssertEqual(edited?.tz, "Europe/Berlin")
    XCTAssertEqual(SleepSection.schedule(.weekendsOnly, editing: nil, phoneZone: "America/New_York")?.tz, "America/New_York")
    XCTAssertNil(SleepSection.schedule(.never, editing: berlin, phoneZone: "America/New_York"))
  }

  /// Ein Lesen, das vor dem Speichern begann, überschreibt die eben gespeicherte Schlafzeit nicht.
  func testLateReadDoesNotOverwriteASavedSchedule() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let clock = Mutex(at("2026-12-09T12:00:00Z"))
    let (model, id) = try await subscribed(rig, now: { clock.withLock { $0 } })
    rig.relay.holdNextState()
    async let read: Void = model.refreshRelayState(id, force: true)
    let started = await waitUntil { rig.relay.sleepCalls.count == 1 }
    XCTAssertTrue(started)
    let weekend = SleepSchedule.weekendsOnly(tz: "Europe/Berlin")
    rig.relay.failState(.offline, times: 1)  // das Nachlesen nach dem Speichern scheitert
    _ = await model.setSleep(weekend, for: id)
    rig.relay.releaseState(ClusterRelayState(sleep: nil, lastReport: at("2026-12-09T11:00:00Z"), signedOff: nil))
    await read
    XCTAssertEqual(model.sleepSchedule(of: id), weekend)
  }

  /// Ein älterer Relay kennt den Schalter nicht: Die App blendet ihn und die Schlafzeiten aus und fragt
  /// den Stand nicht ab.
  func testOlderRelayHidesSilenceAndSleep() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    rig.relay.oldRelay = true
    let (model, id) = try await subscribed(rig)
    XCTAssertFalse(model.silenceSupported(id))
    XCTAssertEqual(model.pushState(of: id), .ready(PushSwitches(red: true, yellow: false, green: false, details: false), blocked: false))
    XCTAssertFalse(model.sleepAvailable(id))
    await model.refreshRelayState(id, force: true)
    XCTAssertEqual(rig.relay.sleepCalls, [])
  }

  func testRelayStateDecidesWhatASilentClusterShows() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let now = at("2026-12-09T22:00:00Z")
    let (model, id) = try await subscribed(rig, now: { now })
    rig.relay.state = ClusterRelayState(
      sleep: .eveningsAndWeekends(tz: "UTC"), lastReport: at("2026-12-09T20:00:00Z"), signedOff: at("2026-12-09T20:01:00Z"))
    await model.refreshRelayState(id, force: true)
    XCTAssertEqual(rig.relay.sleepCalls, [.state(cluster: cfg.clusterID)])
    model.setState(.noConnection, for: id)
    XCTAssertEqual(model.silenceInfo(of: id, now: now), .sleeping(until: at("2026-12-10T07:00:00Z")))
    XCTAssertEqual(
      model.summary(of: id, now: now).reason(language: "de"),
      SilenceText.line(.sleeping(until: at("2026-12-10T07:00:00Z")), now: now, language: "de"))
    XCTAssertTrue(model.summary(of: id, now: now).isSleeping)
    XCTAssertTrue(model.summary(of: id, now: now).statusLine(language: "de").hasPrefix("Schläft bis "), "ohne „Grau“ davor")
    // Meldet der Cluster wieder, zählt nur noch der Puls.
    model.setState(.live(pulse(status: .green), receivedAt: now), for: id)
    XCTAssertNil(model.silenceInfo(of: id, now: now))
    // Andere Gründe als „Keine Verbindung“ bleiben stehen.
    model.setState(.loginRequired, for: id)
    XCTAssertNil(model.silenceInfo(of: id, now: now))
  }

  func testRelayStateIsKeptForWhenTheRelayIsOffline() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let now = at("2026-12-09T22:00:00Z")
    let (model, id) = try await subscribed(rig, now: { now })
    rig.relay.state = ClusterRelayState(sleep: .eveningsAndWeekends(tz: "UTC"), lastReport: at("2026-12-09T19:50:00Z"), signedOff: nil)
    await model.refreshRelayState(id, force: true)

    rig.relay.failState(.offline, times: 5)
    let restarted = makeModel(now: { now }, push: rig.env)
    await restarted.refreshRelayState(id, force: true)
    restarted.setState(.noConnection, for: id)
    XCTAssertEqual(restarted.silenceInfo(of: id, now: now), .sleeping(until: at("2026-12-10T07:00:00Z")))
  }

  /// Ohne Schalter hält die App keine Schlüssel und fragt den Relay nicht: Es bleibt bei „Keine Verbindung“.
  func testNoRelayReadWithoutASwitch() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: false)
    await model.refreshRelayStates()
    XCTAssertEqual(rig.relay.calls, [])
    model.setState(.noConnection, for: id)
    XCTAssertNil(model.silenceInfo(of: id, now: Date()))
    XCTAssertFalse(model.sleepAvailable(id))
    XCTAssertEqual(model.summary(of: id, now: Date()).reason(language: "de"), "Keine Verbindung")
  }

  /// Höchstens eine Abfrage je Cluster und Sekunde, ohne Anlass höchstens eine je Minute.
  func testRelayStateReadsAreSpaced() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let clock = Mutex(at("2026-12-09T12:00:00Z"))
    let (model, id) = try await subscribed(rig, now: { clock.withLock { $0 } })
    await model.refreshRelayState(id, force: true)
    await model.refreshRelayState(id, force: true)
    XCTAssertEqual(rig.relay.sleepCalls.count, 1, "zweite Abfrage in derselben Sekunde entfällt")
    clock.withLock { $0 += 30 }
    await model.refreshRelayStates()
    XCTAssertEqual(rig.relay.sleepCalls.count, 1, "ohne Anlass nicht vor Ablauf einer Minute")
    clock.withLock { $0 += 31 }
    await model.refreshRelayStates()
    XCTAssertEqual(rig.relay.sleepCalls.count, 2)
  }

  /// Verliert ein Cluster die Verbindung, fragt die App den Relay nach dem Grund.
  func testLosingTheConnectionAsksTheRelay() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let (model, id) = try await subscribed(rig)
    model.setState(.live(pulse(status: .green), receivedAt: Date()), for: id)
    XCTAssertEqual(rig.relay.sleepCalls, [])
    model.setState(.noConnection, for: id)
    let asked = await waitUntil { rig.relay.sleepCalls == [.state(cluster: cfg.clusterID)] }
    XCTAssertTrue(asked)
  }

  func testSavingASleepScheduleStoresItAtTheRelay() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let clock = Mutex(at("2026-12-09T12:00:00Z"))
    let (model, id) = try await subscribed(rig, now: { clock.withLock { $0 } })
    XCTAssertTrue(model.sleepAvailable(id))
    let weekend = SleepSchedule.weekendsOnly(tz: "Europe/Berlin")
    let saved = await model.setSleep(weekend, for: id)
    XCTAssertTrue(saved)
    XCTAssertEqual(rig.relay.sleepCalls.first, .putSleep(cluster: cfg.clusterID, weekend))
    XCTAssertEqual(model.sleepSchedule(of: id), weekend)

    clock.withLock { $0 += 5 }
    let removed = await model.setSleep(nil, for: id)
    XCTAssertTrue(removed)
    XCTAssertTrue(rig.relay.sleepCalls.contains(.deleteSleep(cluster: cfg.clusterID)))
    XCTAssertNil(model.sleepSchedule(of: id))
  }

  func testFailedSleepChangeKeepsThePreviousSchedule() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let clock = Mutex(at("2026-12-09T12:00:00Z"))
    let (model, id) = try await subscribed(rig, now: { clock.withLock { $0 } })
    let weekend = SleepSchedule.weekendsOnly(tz: "Europe/Berlin")
    _ = await model.setSleep(weekend, for: id)
    clock.withLock { $0 += 5 }
    rig.relay.failSleep(.unavailable, times: 1)
    let saved = await model.setSleep(.eveningsAndWeekends(tz: "Europe/Berlin"), for: id)
    XCTAssertFalse(saved)
    XCTAssertEqual(model.sleepSchedule(of: id), weekend)
    XCTAssertEqual(model.pushProblem, .unavailable)
  }

  func testRemovingAClusterForgetsItsRelayState() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let (model, id) = try await subscribed(rig)
    await model.refreshRelayState(id, force: true)
    XCTAssertNotNil(model.relayStates[id])
    await model.forgetPush(id)
    XCTAssertNil(model.relayStates[id])
  }

  /// Ein Cluster, der planmäßig schläft, ist kein Problem: Die große Ampel bleibt grün, und er steht in
  /// der Liste hinter den wachen.
  func testSleepingClusterDoesNotDimTheOverview() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let now = at("2026-12-09T22:00:00Z")
    let (model, asleep) = try await subscribed(rig, now: { now })
    let awake = try await addCluster(model, name: "Alpha", push: false)
    rig.relay.state = ClusterRelayState(sleep: .eveningsAndWeekends(tz: "UTC"), lastReport: at("2026-12-09T19:50:00Z"), signedOff: nil)
    await model.refreshRelayState(asleep, force: true)
    model.setState(.noConnection, for: asleep)
    model.setState(.live(pulse(status: .green), receivedAt: now), for: awake)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.green))
    XCTAssertEqual(model.rows(now: now).map(\.id), [awake, asleep])
    // Nicht schlafend und ohne Verbindung zählt weiter als grau und steht vorn.
    rig.relay.state = ClusterRelayState(sleep: nil, lastReport: at("2026-12-09T19:50:00Z"), signedOff: nil)
    await model.setSleep(nil, for: asleep)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.grey))
    XCTAssertEqual(model.rows(now: now).map(\.id), [asleep, awake])
    // Schlafen alle, gibt es nichts Grünes zu zeigen.
    model.setState(.noConnection, for: awake)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.grey))
  }

  /// Die Demo zeigt nur die drei Cluster aus den Texten, keiner schläft.
  func testDemoHasNoSleepingCluster() {
    let now = Date()
    let model = DemoScenario.makeModel(now: now)
    XCTAssertEqual(model.clusters.map(\.config.name), [DemoScenario.productionName, "Staging", "docker-lab"])
    XCTAssertFalse(model.clusters.contains { model.summary(of: $0.id, now: now).isSleeping })
    XCTAssertEqual(model.overallDisplay(at: now), .light(.red), "die Demo beginnt mit Produktion rot")
  }

  func testSilenceTexts() {
    let now = at("2026-12-09T12:00:00Z")  // Mittwoch
    let utc = TimeZone(identifier: "UTC")!
    func text(_ i: SilenceInfo, _ lang: String) -> String { SilenceText.line(i, now: now, timeZone: utc, language: lang) }
    XCTAssertEqual(text(.sleeping(until: at("2026-12-09T19:00:00Z")), "de"), "schläft bis 19:00")
    XCTAssertEqual(text(.sleeping(until: at("2026-12-14T07:00:00Z")), "de"), "schläft bis Mo 07:00")
    XCTAssertEqual(text(.sleeping(until: at("2026-12-14T07:00:00Z")), "en"), "sleeps until Mon 07:00")
    XCTAssertEqual(text(.signedOff(since: at("2026-12-09T11:32:00Z")), "de"), "abgemeldet seit 11:32")
    XCTAssertEqual(text(.signedOff(since: at("2026-12-08T14:32:00Z")), "en"), "signed off since Tue 14:32")
    XCTAssertEqual(text(.unreachable(since: at("2026-12-09T11:32:00Z")), "de"), "nicht erreichbar seit 11:32")
    XCTAssertEqual(text(.unreachable(since: at("2026-12-09T11:32:00Z")), "en"), "unreachable since 11:32")
    XCTAssertEqual(text(.overslept(since: at("2026-12-09T07:00:00Z")), "de"), "sollte seit 07:00 wach sein")
    XCTAssertEqual(text(.overslept(since: at("2026-12-09T07:00:00Z")), "en"), "should be awake since 07:00")
    // Älter als sechs Tage: mit Datum, sonst wäre „Mo“ mehrdeutig.
    XCTAssertEqual(text(.unreachable(since: at("2026-11-16T14:32:00Z")), "de"), "nicht erreichbar seit 16.11. 14:32")
    XCTAssertEqual(text(.unreachable(since: at("2026-11-16T14:32:00Z")), "en"), "unreachable since 16 Nov 14:32")
    // Die Uhrzeit steht in der Zeitzone des Telefons.
    let berlin = TimeZone(identifier: "Europe/Berlin")!
    XCTAssertEqual(SilenceText.line(.sleeping(until: at("2026-12-10T06:00:00Z")), now: now, timeZone: berlin, language: "de"), "schläft bis Do 07:00")
  }
}
