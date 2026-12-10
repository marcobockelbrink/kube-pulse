import Foundation
import Testing
@testable import KubePulseKit

@Suite struct RelayClientTests {
  static let device = "0123456789abcdef0123456789abcdef"
  static let token = String(repeating: "ab", count: 32)

  private func config(_ v: PushVectors, relay: String = "https://relay.example.test") throws -> PushClusterConfig {
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = relay
    p.clusterID = v.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    return try PushClusterConfig(p)
  }

  @Test func signatureMatchesVectors() throws {
    let v = try PushVectors.load()
    for (s, key) in [(v.status_signature, v.report_key), (v.subscription_signature, v.subscribe_key)] {
      let sig = RelaySignature.sign(key: hexData(key), method: s.method, path: s.path, timestamp: s.timestamp, body: Data(s.body.utf8))
      #expect(sig == s.signature, "\(s.method) \(s.path)")
    }
  }

  @Test func subscribeSendsSignedBody() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200, json: #"{"ok":true}"#) }
    let ts = Date(timeIntervalSince1970: TimeInterval(v.subscription_signature.timestamp))
    let client = RelayClient(session: stub.session, now: { ts })
    try await client.subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token,
      switches: PushSwitches(red: true, yellow: false, green: false, details: true))
    let r = try #require(stub.requests.first)
    #expect(r.method == "PUT")
    #expect(r.url.path == v.subscription_signature.path)
    #expect(String(decoding: r.body, as: UTF8.self) == v.subscription_signature.body)
    #expect(r.header("Content-Type") == "application/json")
    #expect(r.header("KP-Timestamp") == String(v.subscription_signature.timestamp))
    #expect(r.header("KP-Signature") == v.subscription_signature.signature)
  }

  @Test func unsubscribeSendsSignedDelete() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    try await RelayClient(session: stub.session).unsubscribe(try config(v), deviceID: Self.device)
    let r = try #require(stub.requests.first)
    #expect(r.method == "DELETE")
    #expect(r.url.path == "/v1/subscriptions/\(v.cluster_id)/\(Self.device)")
    #expect(r.header("KP-Signature")?.count == 64)
  }

  @Test(arguments: [
    (200, "", nil), (409, "replayed", nil), (409, "too_many_devices", PushError.tooManyDevices),
    (401, "bad_signature", .unauthorized), (429, "rate_limited", .rateLimited),
    (404, "unknown_cluster", .unknownCluster), (502, "", .unavailable), (503, "busy", .unavailable),
    (504, "", .unavailable), (500, "internal", .server), (400, "invalid_field", .server),
  ] as [(Int, String, PushError?)])
  func errorMapping(status: Int, code: String, expected: PushError?) async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: status, json: code.isEmpty ? "{}" : #"{"error":"\#(code)"}"#) }
    let client = RelayClient(session: stub.session)
    do {
      try await client.subscribe(try config(v), deviceID: Self.device, apnsToken: Self.token, switches: .defaultNew)
      #expect(expected == nil, "erwartet \(String(describing: expected))")
    } catch {
      #expect(error as? PushError == expected)
    }
  }

  @Test func offlineAndHugeBody() async throws {
    let v = try PushVectors.load()
    let offline = HTTPStub { _ in .init(networkError: .notConnectedToInternet) }
    await #expect(throws: PushError.offline) {
      try await RelayClient(session: offline.session).unsubscribe(try config(v), deviceID: Self.device)
    }
    let huge = #"{"error":"replayed","pad":""# + String(repeating: "x", count: 70_000) + #""}"#
    let big = HTTPStub { _ in .init(status: 409, json: huge) }
    await #expect(throws: PushError.server, "großer Körper wird nicht gelesen") {
      try await RelayClient(session: big.session).unsubscribe(try config(v), deviceID: Self.device)
    }
  }

  @Test func configValidation() throws {
    let v = try PushVectors.load()
    #expect(throws: PushError.invalidConfig) { try config(v, relay: "http://relay.example.test") }
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = String(v.cluster_id.dropLast())
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    #expect(throws: PushError.invalidConfig) { try PushClusterConfig(p) }
    p.clusterID = v.cluster_id
    p.subscribeKey = Data(count: 16)
    #expect(throws: PushError.invalidConfig) { try PushClusterConfig(p) }

    let c = try config(v, relay: "https://relay.example.test/base/?x=1#f")
    #expect(c.relayURL.absoluteString == "https://relay.example.test/base")
  }

  @Test func prefixedRelayPathIsKept() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    try await RelayClient(session: stub.session).unsubscribe(try config(v, relay: "https://relay.example.test/base/"), deviceID: Self.device)
    #expect(stub.requests.first?.url.path == "/base/v1/subscriptions/\(v.cluster_id)/\(Self.device)")
  }

  @Test func invalidTokenOrDeviceIsRejectedLocally() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    let client = RelayClient(session: stub.session)
    await #expect(throws: PushError.invalidConfig) {
      try await client.subscribe(try config(v), deviceID: Self.device, apnsToken: "XYZ", switches: .defaultNew)
    }
    await #expect(throws: PushError.invalidConfig) {
      try await client.unsubscribe(try config(v), deviceID: "../x")
    }
    #expect(stub.requests.isEmpty)
  }
}
