import Foundation
import GRPCCore
import Testing
@testable import KubePulseKit

@Suite(.serialized, .timeLimit(.minutes(1)))
struct PushVaultTests {
  private func sampleConfig() throws -> PushClusterConfig {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return try PushClusterConfig(p)
  }

  @Test func vaultRoundTrip() async throws {
    let vault = PushVault(store: MemoryTokenStorage())
    let cfg = try sampleConfig()
    #expect(try await vault.entry(clusterID: cfg.clusterID) == nil)
    let e = PushEntry(name: "Produktion", config: cfg, switches: .defaultNew)
    try await vault.put(e)
    #expect(try await vault.entry(clusterID: cfg.clusterID) == e)
    try await vault.remove(clusterID: cfg.clusterID)
    #expect(try await vault.entry(clusterID: cfg.clusterID) == nil)
    #expect(try await vault.entry(clusterID: "../x") == nil, "keine fremden Konten")
  }

  @Test func deviceIDIsStableHex() async throws {
    let store = MemoryTokenStorage()
    let a = try await PushVault(store: store).deviceID()
    let b = try await PushVault(store: store).deviceID()
    #expect(a == b)
    #expect(PushNotice.isClusterID(a), "32 Klein-Hex")
    #expect(try await PushVault(store: MemoryTokenStorage()).deviceID() != a)
  }

  @Test func apnsTokenRoundTrip() async throws {
    let vault = PushVault(store: MemoryTokenStorage())
    #expect(try await vault.apnsToken() == nil)
    try await vault.setAPNsToken("ab" + String(repeating: "0", count: 62))
    #expect(try await vault.apnsToken() == "ab" + String(repeating: "0", count: 62))
  }

  enum Case: Sendable {
    case config, disabled, unimplemented, appTooOld
  }

  @Test(arguments: [Case.config, .disabled, .unimplemented, .appTooOld])
  func pushConfigMapsAgentAnswers(_ c: Case) async throws {
    let serverCA = try TestCA(name: "test server CA")
    let enrollCA = try TestCA(name: "test enrollment CA")
    let device = try testDevice(enrollCA: enrollCA)
    let identity = try makeDeviceIdentity(key: device.key, chain: device.chain)
    let cfg = try sampleConfig()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = cfg.relayURL.absoluteString
    p.clusterID = cfg.clusterID
    p.subscribeKey = cfg.subscribeKey
    p.detailKey = cfg.detailKey
    let answer: Result<Kubepulse_V1_PushConfig, RPCError> =
      switch c {
      case .config: .success(p)
      case .disabled: .failure(RPCError(code: .failedPrecondition, message: "push disabled"))
      case .unimplemented: .failure(RPCError(code: .unimplemented, message: "unknown method"))
      case .appTooOld: .failure(RPCError(code: .failedPrecondition, message: "app_too_old"))
      }
    let agent = try await TestAgent(
      serverCert: try serverCA.issueServer(ips: [loopbackV4]), serverCA: serverCA, enrollCA: enrollCA, pushConfig: answer)
    defer { Task { await agent.stop() } }
    let conn = AgentConnection(config: testConfig(addr: "127.0.0.1:\(agent.port)", serverCA: serverCA), device: identity)
    switch c {
    case .config: #expect(try await conn.pushConfig(accessToken: "tok") == .available(cfg))
    case .disabled: #expect(try await conn.pushConfig(accessToken: "tok") == .disabled)
    case .unimplemented: #expect(try await conn.pushConfig(accessToken: "tok") == .agentTooOld)
    case .appTooOld:
      await #expect(throws: AgentConnectionError.appTooOld(minAppLevel: 2)) { _ = try await conn.pushConfig(accessToken: "tok") }
    }
    #expect(agent.protocolHeaders.with { $0 } == ["1"])
  }

  /// Ablagen der vorigen App-Version kennen „Nicht erreichbar“ nicht: Sie bleiben lesbar, und der Schalter
  /// steht dort auf aus, denn so kennt ihn der Relay. An wird er erst mit der neuen Anmeldung.
  @Test func switchesOfThePreviousVersionStillDecode() throws {
    let on = try JSONDecoder().decode(PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":true}"#.utf8))
    #expect(on == PushSwitches(red: true, yellow: false, green: false, details: true, unreachable: false))
    let off = try JSONDecoder().decode(PushSwitches.self, from: Data(#"{"red":false,"yellow":false,"green":false,"details":false}"#.utf8))
    #expect(off == .off && !off.anyOn)
    let kept = try JSONDecoder().decode(PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false,"unreachable":false}"#.utf8))
    #expect(!kept.unreachable)
  }

  @Test func unreachableAloneKeepsTheSubscription() {
    #expect(PushSwitches(red: false, yellow: false, green: false, details: false, unreachable: true).anyOn)
    #expect(PushSwitches.defaultNew == PushSwitches(red: true, yellow: false, green: false, details: false, unreachable: true, cveMin: .high, certMin: .d30, nodeLost: true, supportEnd: true))
  }
}
