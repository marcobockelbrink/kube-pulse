import Foundation
import GRPCCore
import Testing
@testable import KubePulseKit

/// Protokollstufe: App sendet `kp-protocol`, erkennt „App-Update nötig“ und
/// „Agent zu alt“ und hört in diesen Zuständen auf zu wiederholen.
@Suite(.serialized, .timeLimit(.minutes(1)))
struct ProtocolLevelTests {
  let serverCA: TestCA
  let enrollCA: TestCA

  init() throws {
    serverCA = try TestCA(name: "test server CA")
    enrollCA = try TestCA(name: "test enrollment CA")
  }

  static let fast = Backoff(initial: .milliseconds(50), maximum: .milliseconds(200), jitter: 0.2)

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

  private func tooOldTrailer(_ level: String?) -> Metadata {
    var m = Metadata()
    if let level { m.addString(level, forKey: "kp-min-app-level") }
    return m
  }

  @Test func sendsProtocolLevelOnEveryCall() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA), device: identity)
    for try await _ in conn.watch(accessToken: { "tok" }) { break }
    _ = try await conn.listEvents(since: nil, accessToken: "tok")

    let enrollAgent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false)
    defer { Task { await enrollAgent.stop() } }
    let enrollConn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(enrollAgent.port)", serverCA: serverCA),
      identity: nil)
    _ = try await enrollConn.enroll(csr: try CSR.make(key: try ephemeralSoftwareKey()), accessToken: "tok", idToken: nil)

    #expect(agent.protocolHeaders.with { $0 } == ["1", "1"])
    #expect(enrollAgent.protocolHeaders.with { $0 } == ["1"])
  }

  @Test func pulseDemandingNewerAppIsUpdateRequiredAndStops() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenEnd([pulse(.green, minAppLevel: 2)]))
    let config = testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA)
    let connects = Locked(0)
    let watcher = PulseWatcher(
      connect: { connects.with { $0 += 1 }; return AgentConnection(config: config, device: identity) },
      accessToken: { _ in "tok" }, backoff: Self.fast)
    await watcher.start()
    let s = await waitFor(watcher) { if case .updateRequired = $0 { true } else { false } }
    if case .updateRequired(let level)? = s { #expect(level == 2) } else { Issue.record("erwartet .updateRequired, war \(String(describing: s))") }
    try await Task.sleep(for: .milliseconds(600))  // > mehrere Backoff-Runden
    #expect(connects.with { $0 } == 1, "kein Wiederholen bei App-Update nötig")
    #expect(light(of: await watcher.state, now: Date()) == .grey)
    await watcher.stop()
    await agent.stop()
  }

  @Test func agentBelowMinimumIsAgentTooOld() {
    let tooOld = PulseWatcher.compatibility(of: pulse(.green, protocolLevel: 1), minAgentLevel: 2)
    if case .agentTooOld? = tooOld {} else { Issue.record("erwartet .agentTooOld, war \(String(describing: tooOld))") }
    #expect(PulseWatcher.compatibility(of: pulse(.green, protocolLevel: 0)) == nil)
    #expect(PulseWatcher.compatibility(of: pulse(.green, protocolLevel: 2, minAppLevel: 1)) == nil)
  }

  @Test func oldAgentWithoutLevelsStaysLive() async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .sendThenHold([pulse(.green)]))
    let config = testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA)
    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: identity) }, accessToken: { _ in "tok" }, backoff: Self.fast)
    await watcher.start()
    let s = await waitFor(watcher) { if case .live = $0 { true } else { false } }
    #expect(s != nil)
    #expect(light(of: await watcher.state, now: Date()) == .green)
    await watcher.stop()
    await agent.stop()
  }

  @Test(arguments: [("3", Int32(3)), (nil, Int32(2))])
  func appTooOldRejectionIsUpdateRequired(trailer: String?, expected: Int32) async throws {
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      watch: .rejectWith(.failedPrecondition, message: "app_too_old", trailers: tooOldTrailer(trailer)))
    let config = testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA)
    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: identity) }, accessToken: { _ in "tok" }, backoff: Self.fast)
    await watcher.start()
    let s = await waitFor(watcher) { if case .updateRequired = $0 { true } else { false } }
    if case .updateRequired(let level)? = s { #expect(level == expected) } else { Issue.record("erwartet .updateRequired") }
    await watcher.stop()
    await agent.stop()
  }

  @Test func otherFailedPreconditionStaysNoConnection() {
    let e = RPCError(code: .failedPrecondition, message: "other")
    #expect(PulseWatcher.classify(e) == .noConnection)
  }

  @Test func enrollRejectedAsTooOldThrowsAppTooOld() async throws {
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA,
      requireClientCert: false,
      enrollReject: RPCError(code: .failedPrecondition, message: "app_too_old", metadata: tooOldTrailer("3")))
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(
      config: testConfig(addr: "127.0.0.1:1", enrollAddr: "127.0.0.1:\(agent.port)", serverCA: serverCA),
      identity: nil)
    await #expect(throws: AgentConnectionError.appTooOld(minAppLevel: 3)) {
      _ = try await conn.enroll(csr: try CSR.make(key: try ephemeralSoftwareKey()), accessToken: "tok", idToken: nil)
    }
  }

  @Test func newStatesAreGrey() {
    #expect(light(of: .updateRequired(minAppLevel: 2), now: Date()) == .grey)
    #expect(light(of: .agentTooOld, now: Date()) == .grey)
  }
}
