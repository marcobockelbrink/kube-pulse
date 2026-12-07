import Foundation
import Testing
@testable import KubePulseKit

/// Puls beobachten: bei Abbruch sofort `.noConnection` (nie das letzte Grün
/// stehen lassen), Neuaufbau mit Backoff, `.loginRequired` stoppt die Versuche.
@Suite(.serialized, .timeLimit(.minutes(1)))
struct PulseWatcherTests {
  let serverCA: TestCA
  let enrollCA: TestCA

  init() throws {
    serverCA = try TestCA(name: "test server CA")
    enrollCA = try TestCA(name: "test enrollment CA")
  }

  /// Schneller Backoff für Tests (gleiche Logik, kleinere Zahlen).
  static let fast = Backoff(initial: .milliseconds(50), maximum: .milliseconds(200), jitter: 0.2)

  /// Wartet, bis der Zustand die Bedingung erfüllt (höchstens `timeout`).
  private func waitFor(
    _ watcher: PulseWatcher, timeout: Duration = .seconds(15), _ cond: @Sendable (ClusterState) -> Bool
  ) async -> ClusterState? {
    let deadline = ContinuousClock.now + timeout
    for await s in await watcher.states() {
      if cond(s) { return s }
      if ContinuousClock.now > deadline { return nil }
    }
    return nil
  }

  private func isLive(_ s: ClusterState) -> Bool { if case .live = s { true } else { false } }
  private func isNoConnection(_ s: ClusterState) -> Bool { if case .noConnection = s { true } else { false } }

  @Test func reconnectsAfterServerRestart() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let cert = try serverCA.issueServer(ips: [loopbackV4])
    let agent = try await TestAgent(
      serverCert: cert, serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green), pulse(.yellow)]))
    let port = agent.port
    let config = testConfig(addr: "127.0.0.1:\(port)", serverCA: serverCA)
    let received = Locked<[Kubepulse_V1_Status]>([])

    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: identity) },
      accessToken: { "tok" }, backoff: Self.fast)
    let states = await watcher.states()
    await watcher.start()

    // Zwei Pulse, dann Abbruch durch den Server → sofort .noConnection.
    var sawNoConnectionAfterTwo = false
    for await s in states {
      if case .live(let p, _) = s { received.with { $0.append(p.status) } }
      if received.with({ $0.count }) == 2 && isLive(s) { await agent.stop() }
      if received.with({ $0.count }) == 2 && isNoConnection(s) { sawNoConnectionAfterTwo = true; break }
    }
    #expect(sawNoConnectionAfterTwo)
    #expect(received.with { $0 } == [.green, .yellow])
    #expect(light(of: await watcher.state, now: Date()) == .grey)

    // Server auf demselben Port neu → wieder .live.
    let again = try await TestAgent(
      serverCert: cert, serverCA: serverCA, enrollCA: enrollCA, port: port,
      watch: .sendThenHold([pulse(.red)]))
    let back = await waitFor(watcher) { if case .live(let p, _) = $0 { p.status == .red } else { false } }
    #expect(back != nil)
    if case .live(_, let at)? = back { #expect(abs(at.timeIntervalSinceNow) < 5, "receivedAt = lokale Empfangszeit") }
    await watcher.stop()
    await again.stop()
  }

  @Test func endOfStreamIsNoConnectionThenRetries() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenEnd([pulse(.green)]))
    let config = testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA)
    let tokens = Locked(0)
    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: identity) },
      accessToken: { tokens.with { $0 += 1; return "tok-\($0)" } }, backoff: Self.fast)
    let states = await watcher.states()
    await watcher.start()

    var seq: [String] = []
    for await s in states {
      switch s {
      case .live: seq.append("live")
      case .noConnection: seq.append("none")
      default: seq.append("other")
      }
      if seq.filter({ $0 == "live" }).count == 2 { break }
    }
    await watcher.stop()
    await agent.stop()
    // Nach jedem Ende sofort grau, dann neuer Aufbau mit frischem Token je Verbindung.
    #expect(seq.starts(with: ["none", "live", "none", "live"]))
    #expect(tokens.with { $0 } >= 2)
    #expect(agent.authorizations.with { $0 }.prefix(2) == ["Bearer tok-1", "Bearer tok-2"])
  }

  @Test func loginRequiredStopsRetrying() async throws {
    let connects = Locked(0)
    let tokenCalls = Locked(0)
    let config = testConfig(addr: "127.0.0.1:1", serverCA: serverCA)
    let watcher = PulseWatcher(
      connect: { connects.with { $0 += 1 }; return AgentConnection(config: config, identity: nil) },
      accessToken: { tokenCalls.with { $0 += 1 }; throw OIDCError.loginRequired },
      backoff: Self.fast)
    await watcher.start()
    let s = await waitFor(watcher) { if case .loginRequired = $0 { true } else { false } }
    #expect(s != nil)
    try await Task.sleep(for: .milliseconds(600))  // > mehrere Backoff-Runden
    #expect(tokenCalls.with { $0 } == 1, "nach .loginRequired keine weiteren Versuche")
    if case .loginRequired = await watcher.state {} else { Issue.record("Zustand muss .loginRequired bleiben") }

    // start() versucht es erneut.
    await watcher.start()
    try await Task.sleep(for: .milliseconds(300))
    #expect(tokenCalls.with { $0 } == 2)
    await watcher.stop()
  }

  @Test func deviceIdentityErrorMeansDeviceExpired() async throws {
    let attempts = Locked(0)
    let watcher = PulseWatcher(
      connect: { attempts.with { $0 += 1 }; throw DeviceIdentityError.reEnrollNeeded },
      accessToken: { "tok" }, backoff: Self.fast)
    await watcher.start()
    let s = await waitFor(watcher) { if case .deviceExpired = $0 { true } else { false } }
    #expect(s != nil)
    try await Task.sleep(for: .milliseconds(400))
    #expect(attempts.with { $0 } == 1)
    await watcher.stop()
  }

  @Test func silentStreamTurnsGreyAfterStallTimeout() async throws {
    // Agent sendet einen Puls und schweigt dann (z. B. Netz weg ohne RST):
    // nach der Frist .noConnection, nicht das letzte Grün.
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    let config = testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA)
    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: identity) },
      accessToken: { "tok" }, backoff: Backoff(initial: .seconds(10), maximum: .seconds(10), jitter: 0),
      stallTimeout: { _ in .milliseconds(500) })
    let states = await watcher.states()
    await watcher.start()
    var seq: [String] = []
    for await s in states {
      seq.append(isLive(s) ? "live" : isNoConnection(s) ? "none" : "other")
      if seq.count >= 3 { break }
    }
    #expect(seq == ["none", "live", "none"])
    await watcher.stop()
    await agent.stop()
  }

  @Test func stopCancelsAndDoesNotKeepGreen() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    let config = testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA)
    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: identity) }, accessToken: { "tok" }, backoff: Self.fast)
    await watcher.start()
    #expect(await waitFor(watcher) { isLive($0) } != nil)
    await watcher.stop()
    #expect(isNoConnection(await watcher.state))
    await agent.stop()
  }

  // MARK: Backoff

  @Test func backoffDoublesFromOneToThirtySeconds() {
    let b = Backoff.standard
    #expect(b.initial == .seconds(1))
    #expect(b.maximum == .seconds(30))
    let base = (0..<8).map { b.delay(attempt: $0, random: 0.5) }  // random 0.5 = ohne Streuung
    #expect(base == [.seconds(1), .seconds(2), .seconds(4), .seconds(8), .seconds(16), .seconds(30), .seconds(30), .seconds(30)])
  }

  @Test func backoffJitterStaysWithinBoundsAndCap() {
    let b = Backoff.standard
    #expect(b.delay(attempt: 0, random: 0) == .milliseconds(800))
    #expect(b.delay(attempt: 0, random: 1) == .milliseconds(1200))
    #expect(b.delay(attempt: 10, random: 1) == .seconds(30), "nie über 30 s")
    #expect(b.delay(attempt: 1000, random: 0.5) == .seconds(30), "kein Überlauf")
  }
}
