import Foundation
import KubePulseKit
import Synchronization
import XCTest

@testable import KubePulse

// MARK: Attrappen

final class FakeAccess: NotificationAccess, @unchecked Sendable {
  private let m = Mutex<(permission: NotificationPermission, grant: Bool, requests: Int, registers: Int, removed: [String])>(
    (.notAsked, true, 0, 0, []))
  var permission: NotificationPermission {
    get { m.withLock { $0.permission } }
    set { m.withLock { $0.permission = newValue } }
  }
  var grant: Bool {
    get { m.withLock { $0.grant } }
    set { m.withLock { $0.grant = newValue } }
  }
  var requests: Int { m.withLock { $0.requests } }
  var registers: Int { m.withLock { $0.registers } }
  var removed: [String] { m.withLock { $0.removed } }

  func status() async -> NotificationPermission { permission }
  func request() async -> Bool {
    m.withLock {
      $0.requests += 1
      $0.permission = $0.grant ? .allowed : .denied
      return $0.grant
    }
  }
  func registerForRemote() async { m.withLock { $0.registers += 1 } }
  func removeDelivered(clusterID: String) async { m.withLock { $0.removed.append(clusterID) } }
}

final class FakeRelay: RelayAPI, @unchecked Sendable {
  enum Call: Equatable {
    case put(cluster: String, switches: PushSwitches, token: String), delete(cluster: String)
    case putSleep(cluster: String, SleepSchedule), deleteSleep(cluster: String), state(cluster: String)
  }
  private struct Box {
    var calls: [Call] = []
    var failures: [PushError] = []
    var deleteFailures: [PushError] = []
    var sleepFailures: [PushError] = []
    var stateFailures: [PushError] = []
    var oldRelay = false
    var noNotices = false
    var noCertNotices = false
    var noNodeNotices = false
    var noSupportNotices = false
    var state = ClusterRelayState(sleep: nil, lastReport: Date(timeIntervalSince1970: 0), signedOff: nil)
    var holdState = false
    var stateGate: CheckedContinuation<ClusterRelayState, Never>?
  }
  /// Die nächste Abfrage des Stands wartet, bis `releaseState` ihre Antwort liefert.
  func holdNextState() { m.withLock { $0.holdState = true } }
  func releaseState(_ s: ClusterRelayState) { m.withLock { b in b.stateGate?.resume(returning: s); b.stateGate = nil } }
  private let m = Mutex(Box())
  var calls: [Call] { m.withLock { $0.calls } }
  /// Nur die Aufrufe zu Schlafzeit und Stand.
  var sleepCalls: [Call] {
    calls.filter { if case .put = $0 { false } else if case .delete = $0 { false } else { true } }
  }
  /// Älterer Relay: kennt „Nicht erreichbar“ nicht (Anmeldung gilt ohne den Schalter).
  var oldRelay: Bool {
    get { m.withLock { $0.oldRelay } }
    set { m.withLock { $0.oldRelay = newValue } }
  }
  /// Relay ohne Hinweise: Die Anmeldung gilt ohne Schwelle.
  var noNotices: Bool {
    get { m.withLock { $0.noNotices } }
    set { m.withLock { $0.noNotices = newValue } }
  }
  /// Relay, der nur `cve` kennt: Die Anmeldung gilt ohne Schwelle für Zertifikate.
  var noCertNotices: Bool {
    get { m.withLock { $0.noCertNotices } }
    set { m.withLock { $0.noCertNotices = newValue } }
  }
  /// Relay ohne `node`: Die Anmeldung gilt ohne den Schalter „Verschwundene Nodes“.
  var noNodeNotices: Bool {
    get { m.withLock { $0.noNodeNotices } }
    set { m.withLock { $0.noNodeNotices = newValue } }
  }
  /// Relay ohne `support`: Die Anmeldung gilt ohne den Schalter „Support-Ende“.
  var noSupportNotices: Bool {
    get { m.withLock { $0.noSupportNotices } }
    set { m.withLock { $0.noSupportNotices = newValue } }
  }
  /// Antwort auf die Abfrage des Stands.
  var state: ClusterRelayState {
    get { m.withLock { $0.state } }
    set { m.withLock { $0.state = newValue } }
  }
  /// Nächste Antworten (der Reihe nach), danach Erfolg.
  func fail(_ e: PushError, times: Int) { m.withLock { $0.failures += Array(repeating: e, count: times) } }
  /// Nächste Abmeldungen scheitern (der Reihe nach), danach Erfolg.
  func failDelete(_ e: PushError, times: Int) { m.withLock { $0.deleteFailures += Array(repeating: e, count: times) } }
  func failSleep(_ e: PushError, times: Int) { m.withLock { $0.sleepFailures += Array(repeating: e, count: times) } }
  func failState(_ e: PushError, times: Int) { m.withLock { $0.stateFailures += Array(repeating: e, count: times) } }

  func subscribe(_ c: PushClusterConfig, deviceID: String, apnsToken: String, switches: PushSwitches) async throws(PushError) -> RelaySupport {
    let (f, old, noNotices, noCert, noNode, noSupport): (PushError?, Bool, Bool, Bool, Bool, Bool) = m.withLock {
      $0.calls.append(.put(cluster: c.clusterID, switches: switches, token: apnsToken))
      return (
        $0.failures.isEmpty ? nil : $0.failures.removeFirst(), $0.oldRelay, $0.noNotices || $0.oldRelay,
        $0.noCertNotices || $0.noNotices || $0.oldRelay, $0.noNodeNotices || $0.noCertNotices || $0.noNotices || $0.oldRelay,
        $0.noSupportNotices || $0.noNodeNotices || $0.noCertNotices || $0.noNotices || $0.oldRelay)
    }
    if let f { throw f }
    return RelaySupport(
      unreachable: !old, notices: !noNotices || switches.cveMin == .off, certNotices: !noCert || switches.certMin == .off,
      nodeNotices: !noNode || !switches.nodeLost, supportNotices: !noSupport || !switches.supportEnd)
  }
  func unsubscribe(_ c: PushClusterConfig, deviceID: String) async throws(PushError) {
    let f: PushError? = m.withLock {
      $0.calls.append(.delete(cluster: c.clusterID))
      return $0.deleteFailures.isEmpty ? nil : $0.deleteFailures.removeFirst()
    }
    if let f { throw f }
  }
  func putSleep(_ c: PushClusterConfig, deviceID: String, schedule: SleepSchedule) async throws(PushError) {
    let f: PushError? = m.withLock {
      $0.calls.append(.putSleep(cluster: c.clusterID, schedule))
      if $0.sleepFailures.isEmpty { $0.state.sleep = schedule }
      return $0.sleepFailures.isEmpty ? nil : $0.sleepFailures.removeFirst()
    }
    if let f { throw f }
  }
  func deleteSleep(_ c: PushClusterConfig, deviceID: String) async throws(PushError) {
    let f: PushError? = m.withLock {
      $0.calls.append(.deleteSleep(cluster: c.clusterID))
      if $0.sleepFailures.isEmpty { $0.state.sleep = nil }
      return $0.sleepFailures.isEmpty ? nil : $0.sleepFailures.removeFirst()
    }
    if let f { throw f }
  }
  func state(_ c: PushClusterConfig, deviceID: String) async throws(PushError) -> ClusterRelayState {
    let hold: Bool = m.withLock { b in
      b.calls.append(.state(cluster: c.clusterID))
      defer { b.holdState = false }
      return b.holdState
    }
    if hold { return await withCheckedContinuation { cont in m.withLock { $0.stateGate = cont } } }
    let (f, st): (PushError?, ClusterRelayState) = m.withLock {
      ($0.stateFailures.isEmpty ? nil : $0.stateFailures.removeFirst(), $0.state)
    }
    if let f { throw f }
    return st
  }
}

/// Agent-Antwort auf `GetPushConfig`; optional angehalten, bis `release()`.
final class FakePushAgent: PushConfigSource, @unchecked Sendable {
  private let m = Mutex<(answer: PushAvailability, calls: Int, gate: CheckedContinuation<Void, Never>?, hold: Bool)>(
    (.disabled, 0, nil, false))
  init(_ answer: PushAvailability) { m.withLock { $0.answer = answer } }
  var calls: Int { m.withLock { $0.calls } }
  func holdNext() { m.withLock { $0.hold = true } }
  func release() { m.withLock { s in s.gate?.resume(); s.gate = nil; s.hold = false } }

  func pushConfig(accessToken: String) async throws -> PushAvailability {
    let hold = m.withLock { s -> Bool in s.calls += 1; return s.hold }
    if hold { await withCheckedContinuation { c in m.withLock { $0.gate = c } } }
    return m.withLock { $0.answer }
  }
}

func pushConfig(_ n: Int) throws -> PushClusterConfig {
  var p = Kubepulse_V1_PushConfig()
  p.relayURL = "https://relay.example.test"
  p.clusterID = String(format: "%032x", n)
  p.subscribeKey = Data(repeating: 1, count: 32)
  p.detailKey = Data(repeating: 2, count: 32)
  return try PushClusterConfig(p)
}

let apnsToken = String(repeating: "ab", count: 32)

// MARK: Tests

extension AppModelTests {
  struct PushRig {
    let env: PushEnvironment
    let access: FakeAccess
    let relay: FakeRelay
    let agent: FakePushAgent
    let vault: PushVault
  }

  func pushRig(_ answer: PushAvailability) -> PushRig {
    let agent = FakePushAgent(answer)
    let access = FakeAccess(), relay = FakeRelay(), vault = PushVault(store: MemorySecrets())
    let env = PushEnvironment(vault: vault, relay: relay, access: access, configSource: { _, _ in agent })
    return PushRig(env: env, access: access, relay: relay, agent: agent, vault: vault)
  }

  func addCluster(_ model: AppModel, name: String, push: Bool) async throws -> UUID {
    model.add(from: URL(string: setupLink(name: name, issuer: issuerA, ca: try serverCADER(), host: name.lowercased() + ".example.org"))!)
    let pending = try XCTUnwrap(model.pendingAdd)
    await model.confirmAdd(pending.id, push: push)
    return try XCTUnwrap(model.clusters.first { $0.config.name == name }?.id)
  }

  func testNoRelayContactWithoutConfirmation() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    _ = try await addCluster(model, name: "Produktion", push: false)
    await model.didReceiveAPNsToken(apnsToken)
    XCTAssertEqual(rig.relay.calls, [])
    XCTAssertEqual(rig.access.requests, 0, "keine Erlaubnis-Abfrage ohne Bestätigung")
    XCTAssertEqual(rig.agent.calls, 0, "auch kein GetPushConfig")
  }

  func testConfirmAddWithPushSubscribes() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    XCTAssertEqual(rig.access.requests, 1)
    XCTAssertEqual(rig.access.registers, 1)
    XCTAssertEqual(rig.relay.calls, [], "ohne Token noch keine Anmeldung")
    await model.didReceiveAPNsToken(apnsToken)
    XCTAssertEqual(rig.relay.calls, [.put(cluster: cfg.clusterID, switches: .defaultNew, token: apnsToken)])
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.name, "Produktion")
    XCTAssertEqual(model.pushState(of: id), .ready(.defaultNew, blocked: false))
  }

  func testConfirmAddUsesDefaultsOrRedWhenAllOff() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    model.pushDefaults = PushSwitches(red: true, yellow: true, green: true, details: true)
    let a = try await addCluster(model, name: "A", push: true)
    XCTAssertEqual(model.pushState(of: a), .ready(PushSwitches(red: true, yellow: true, green: true, details: true), blocked: false))
    model.pushDefaults = .off
    let b = try await addCluster(model, name: "B", push: true)
    XCTAssertEqual(model.pushState(of: b), .ready(.defaultNew, blocked: false))
  }

  func testDeniedPermissionTurnsSwitchesOff() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    rig.access.grant = false
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    XCTAssertEqual(rig.relay.calls, [])
    XCTAssertEqual(model.pushProblem, .notificationsOff)
    XCTAssertEqual(model.pushState(of: id), .ready(.off, blocked: true))
  }

  func testAllOffOrRemoveUnsubscribes() async throws {
    let c1 = try pushConfig(1)
    let rig = pushRig(.available(c1))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.setPush(.off, for: id)
    XCTAssertEqual(rig.relay.calls.last, .delete(cluster: c1.clusterID))
    let gone = try await rig.vault.entry(clusterID: c1.clusterID)
    XCTAssertNil(gone)

    await model.setPush(.defaultNew, for: id)
    await model.remove(id)
    XCTAssertEqual(rig.relay.calls.last, .delete(cluster: c1.clusterID))
    XCTAssertEqual(rig.access.removed, [c1.clusterID], "zugestellte Mitteilungen weg")
    let gone2 = try await rig.vault.entry(clusterID: c1.clusterID)
    XCTAssertNil(gone2)
  }

  func testRemovedDuringSubscribeStoresNothing() async throws {
    let c1 = try pushConfig(1)
    let rig = pushRig(.available(c1))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: false)
    rig.agent.holdNext()
    let t = Task { await model.setPush(.defaultNew, for: id) }
    let held = await waitFor { rig.agent.calls == 1 }
    XCTAssertTrue(held)
    await model.remove(id)
    rig.agent.release()
    await t.value
    XCTAssertFalse(rig.relay.calls.contains { if case .put = $0 { true } else { false } }, "keine Anmeldung nach dem Entfernen")
    let entry = try await rig.vault.entry(clusterID: c1.clusterID)
    XCTAssertNil(entry)
  }

  func testNewTokenResubscribesAll() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    _ = try await addCluster(model, name: "Produktion", push: true)
    let other = String(repeating: "cd", count: 32)
    await model.didReceiveAPNsToken(other)
    XCTAssertEqual(rig.relay.calls.last, .put(cluster: try pushConfig(1).clusterID, switches: .defaultNew, token: other))
    let before = rig.relay.calls.count
    await model.didReceiveAPNsToken(other)
    XCTAssertEqual(rig.relay.calls.count, before, "gleiches Token: nichts neu")
  }

  func testFailedSubscribeRetriedThreeTimes() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    rig.relay.fail(.unavailable, times: 5)
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    XCTAssertEqual(rig.relay.calls.count, 1)
    XCTAssertEqual(model.pushProblem, .unavailable)
    await model.syncPush()
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, 3)
    XCTAssertEqual(model.pushProblem, .gaveUp)
    XCTAssertEqual(model.pushState(of: id), .ready(.off, blocked: false), "Wahl verworfen")
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.count, 3, "kein vierter Versuch")
  }

  func testAgentWithoutPushShowsHint() async throws {
    for (answer, expected) in [(PushAvailability.disabled, PushUIState.disabled), (.agentTooOld, .agentTooOld)] {
      let rig = pushRig(answer)
      let model = makeModel(push: rig.env)
      let id = try await addCluster(model, name: "C\(expected)", push: false)
      await model.loadPush(id)
      XCTAssertEqual(model.pushState(of: id), expected)
    }
  }

  func testExistingClustersGetIntroOnce() async throws {
    let first = makeModel()  // Version ohne Push
    _ = try await addCluster(first, name: "Produktion", issuer: issuerA)
    let rig = pushRig(.available(try pushConfig(1)))
    let updated = makeModel(push: rig.env)
    XCTAssertTrue(updated.showPushIntro)
    updated.dismissPushIntro()
    XCTAssertFalse(updated.showPushIntro)
    XCTAssertFalse(makeModel(push: rig.env).showPushIntro, "nur einmal")
  }

  func testFreshInstallGetsNoIntro() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    _ = try await addCluster(model, name: "Produktion", push: true)
    XCTAssertFalse(makeModel(push: rig.env).showPushIntro, "neue Cluster kamen schon mit Push-Frage")
  }

  func testNoPushBuildHasNoPush() async throws {
    let model = makeModel()
    let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
    XCTAssertEqual(model.pushState(of: id), .unavailable)
    XCTAssertFalse(model.showPushIntro)
  }

  private func waitFor(timeout: Duration = .seconds(5), _ condition: () -> Bool) async -> Bool {
    let end = ContinuousClock.now + timeout
    while ContinuousClock.now < end {
      if condition() { return true }
      try? await Task.sleep(for: .milliseconds(10))
    }
    return condition()
  }
}

final class PushStringsTests: XCTestCase {
  static let keys = [
    "add.push.switch", "add.push.defaultsNote", "add.push.footer",
    "push.title", "push.red", "push.yellow", "push.green", "push.details", "push.footer",
    "settings.push.defaults", "push.defaultsFooter",
    "push.disabledHint", "push.agentTooOldHint", "push.loading", "push.failed", "push.retry",
    "push.blocked", "push.openSettings",
    "problem.notificationsOff", "problem.pushUnavailable", "problem.pushRejected",
    "problem.pushTooManyDevices", "problem.pushGaveUp",
    "push.intro.title", "push.intro.message", "push.intro.setUp", "push.intro.later",
    "push.generic",
    "push.unreachable", "push.unreachableFooter",
    "silence.sleeping %@", "silence.signedOff %@", "silence.unreachable %@", "silence.overslept %@",
    "sleep.title", "sleep.never", "sleep.evenings", "sleep.weekends", "sleep.custom", "sleep.foreign",
    "sleep.sleepAt", "sleep.wakeAt", "sleep.allWeekend", "sleep.zone %@", "sleep.footer",
    "sleep.replace.title", "sleep.replace.message", "sleep.replace.confirm", "sleep.replace.cancel", "sleep.saving", "note.sleeping",
  ]

  func testPushStringsExistInBothLanguages() {
    for key in Self.keys {
      for lang in ["de", "en"] {
        let s = L10n.string(key, language: lang)
        XCTAssertNotEqual(s, key, "\(key) fehlt (\(lang))")
        XCTAssertFalse(s.contains("FCM") || s.contains("Google"), "\(key) (\(lang)) nennt Android-Dienste")
      }
    }
    XCTAssertEqual(L10n.string("push.generic", language: "de"), "Ein Cluster hat seinen Status geändert")
    XCTAssertEqual(L10n.string("push.generic", language: "en"), "A cluster changed its status")
  }
}

@MainActor
final class PushSystemTests: XCTestCase {
  func testTokenHexEncoding() {
    XCTAssertEqual(PushAppDelegate.hex(Data([0x00, 0xab, 0x0f, 0xff])), "00ab0fff")
  }

  func testForegroundShowsBanner() {
    XCTAssertEqual(PushAppDelegate.foregroundOptions, [.banner, .sound, .list])
  }
}

extension AppModelTests {
  func testTapOpensCluster() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    model.openFromPush(userInfo: ["cid": cfg.clusterID, "st": "red"])
    XCTAssertEqual(model.openClusterRequest, id)

    model.openClusterRequest = nil
    model.openFromPush(userInfo: ["cid": String(repeating: "f", count: 32), "st": "red"])
    XCTAssertNil(model.openClusterRequest, "unbekannter Cluster: Übersicht")
    model.openFromPush(userInfo: ["st": "red"])
    XCTAssertNil(model.openClusterRequest)
  }
}

// MARK: Nach der Prüfung des ganzen Branches

extension AppModelTests {
  /// Schalter an, aber Apple lieferte (noch) kein Token: Vordergrund fragt erneut nach dem Token.
  func testPendingSwitchAsksForTokenAgainOnForeground() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    _ = try await addCluster(model, name: "Produktion", push: true)
    XCTAssertEqual(rig.access.registers, 1)
    await model.syncPush()
    XCTAssertEqual(rig.access.registers, 2, "erneut beim System nach dem Token fragen")
  }

  /// Ohne Token zählt jeder Vordergrund als Versuch; nach drei Versuchen verworfen, mit Hinweis.
  func testMissingTokenGivesUpAfterThreeAttempts() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.syncPush()
    await model.syncPush()
    XCTAssertEqual(model.pushProblem, .gaveUp)
    XCTAssertEqual(model.pushState(of: id), .ready(.off, blocked: false), "Wahl verworfen")
  }

  /// Wiederholungen im Hintergrund bleiben still; nur das endgültige Aufgeben zeigt einen Hinweis.
  func testBackgroundRetriesAreSilent() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    rig.relay.fail(.unavailable, times: 5)
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    _ = try await addCluster(model, name: "Produktion", push: true)
    XCTAssertEqual(model.pushProblem, .unavailable, "selbst eingeschaltet: Hinweis sofort")
    model.pushProblem = nil
    model.errorMessage = nil
    await model.syncPush()
    XCTAssertNil(model.pushProblem, "zweiter Versuch im Hintergrund: still")
    XCTAssertNil(model.errorMessage)
    await model.syncPush()
    XCTAssertEqual(model.pushProblem, .gaveUp)
  }

  /// Abmelden nach dem Entfernen scheitert (offline): später nachholen; bis dahin nur allgemeiner Text.
  func testFailedUnsubscribeAfterRemoveIsRetried() async throws {
    let c1 = try pushConfig(1)
    let rig = pushRig(.available(c1))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    rig.relay.failDelete(.unavailable, times: 1)
    await model.remove(id)
    XCTAssertEqual(rig.relay.calls.last, .delete(cluster: c1.clusterID))
    let kept = try await rig.vault.entry(clusterID: c1.clusterID)
    XCTAssertEqual(kept?.switches, .off, "Schlüssel für die Abmeldung bleiben, Mitteilungen nur allgemein")
    XCTAssertEqual(rig.access.removed, [c1.clusterID])

    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.filter { $0 == .delete(cluster: c1.clusterID) }.count, 2, "Abmeldung nachgeholt")
    let gone = try await rig.vault.entry(clusterID: c1.clusterID)
    XCTAssertNil(gone)
    await model.syncPush()
    XCTAssertEqual(rig.relay.calls.filter { $0 == .delete(cluster: c1.clusterID) }.count, 2, "danach nichts mehr")
  }

  /// Token kommt, bevor die Sitzung steht (Start durch iOS): es geht nicht verloren.
  func testTokenBeforeAttachIsKept() async throws {
    let rig = pushRig(.available(try pushConfig(1)))
    let model = makeModel(push: rig.env)
    let delegate = PushAppDelegate()
    delegate.application(UIApplication.shared, didRegisterForRemoteNotificationsWithDeviceToken: Data(repeating: 0xab, count: 32))
    delegate.attach(AppSession(real: model))
    var stored: String?
    for _ in 0..<500 where stored == nil {
      stored = try? await rig.vault.apnsToken()
      if stored == nil { try? await Task.sleep(for: .milliseconds(10)) }
    }
    XCTAssertEqual(stored, apnsToken)
  }

  // Umbenennen (PR #112): Die Mitteilung nimmt den Namen aus dem Push-Eintrag der
  // geteilten Keychain; der muss mitziehen, sonst zeigt Push weiter den alten Namen.
  func testRenameUpdatesNameInPushNotifications() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    try await model.rename(id, to: "Prod EU")
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.name, "Prod EU", "Push zeigt den neuen Namen")
  }

  // Umbenennen, während das Push-Anmelden beim Agenten noch läuft: Der Eintrag
  // darf danach nicht mit dem alten Namen überschrieben werden.
  func testRenameDuringPushSubscribeKeepsNewName() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    let id = try await addCluster(model, name: "Produktion", push: true)
    rig.agent.holdNext()
    let subscribe = Task { await model.didReceiveAPNsToken(apnsToken) }
    let held = await waitFor { rig.agent.calls == 1 }
    XCTAssertTrue(held, "Anmelden wartet beim Agenten")
    try await model.rename(id, to: "Prod EU")
    rig.agent.release()
    await subscribe.value
    let entry = try await rig.vault.entry(clusterID: cfg.clusterID)
    XCTAssertEqual(entry?.name, "Prod EU", "Push zeigt den neuen Namen")
  }

  // „Originalname wiederherstellen“ darf keinen doppelten Namen erzeugen.
  func testRestoreOriginalNameRefusesNameOfAnotherCluster() async throws {
    let rig = pushRig(.disabled)
    let model = makeModel(push: rig.env)
    let a = try await addCluster(model, name: "Produktion", push: false)
    let b = try await addCluster(model, name: "Staging", push: false)
    try await model.rename(a, to: "Prod")
    try await model.rename(b, to: "Produktion")
    do {
      try await model.restoreOriginalName(a)
      XCTFail("doppelter Name wurde wiederhergestellt")
    } catch let error as ClusterRenameError {
      guard case .duplicate(let other) = error else { return XCTFail("falscher Fehler: \(error)") }
      XCTAssertEqual(other.id, b)
    }
    XCTAssertEqual(model.record(a)?.config.name, "Prod", "Name bleibt unverändert")
  }
}
