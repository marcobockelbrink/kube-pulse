import Foundation
import Synchronization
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
    // Die Anmeldung trägt den Schalter „Nicht erreichbar“ als letztes Feld.
    let want = String(v.subscription_signature.body.dropLast()) + #","unreachable":false}"#
    #expect(String(decoding: r.body, as: UTF8.self) == want)
    #expect(r.header("Content-Type") == "application/json")
    #expect(r.header("KP-Timestamp") == String(v.subscription_signature.timestamp))
    let sig = RelaySignature.sign(
      key: hexData(v.subscribe_key), method: "PUT", path: v.subscription_signature.path,
      timestamp: v.subscription_signature.timestamp, body: Data(want.utf8))
    #expect(r.header("KP-Signature") == sig)
  }

  /// Ein älterer Relay lehnt das neue Feld ab: einmal ohne das Feld anmelden und das melden.
  @Test func olderRelayGetsTheSubscriptionWithoutTheNewField() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      String(decoding: r.body, as: UTF8.self).contains("unreachable")
        ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let ts = Date(timeIntervalSince1970: TimeInterval(v.subscription_signature.timestamp))
    let supported = try await RelayClient(session: stub.session, now: { ts }).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token,
      switches: PushSwitches(red: true, yellow: false, green: false, details: true, unreachable: true))
    #expect(!supported.unreachable)
    #expect(stub.requests.count == 2)
    let r = try #require(stub.requests.last)
    #expect(String(decoding: r.body, as: UTF8.self) == v.subscription_signature.body)
    #expect(r.header("KP-Signature") == v.subscription_signature.signature)
  }

  @Test func currentRelaySupportsSilence() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    let supported = try await RelayClient(session: stub.session).subscribe(
      try config(v), deviceID: Self.device, apnsToken: Self.token, switches: .defaultNew)
    #expect(supported.unreachable && stub.requests.count == 1)
    #expect(String(decoding: stub.requests[0].body, as: UTF8.self).contains(#""unreachable":true"#))
  }

  @Test func sleepScheduleCalls() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200, json: #"{"ok":true}"#) }
    let ts = Date(timeIntervalSince1970: 1_797_000_000)
    let client = RelayClient(session: stub.session, now: { ts })
    let sched = SleepSchedule.weekendsOnly(tz: "Europe/Berlin")
    try await client.putSleep(try config(v), deviceID: Self.device, schedule: sched)
    try await client.deleteSleep(try config(v), deviceID: Self.device)
    let path = "/v1/clusters/\(v.cluster_id)/sleep/\(Self.device)"
    let put = stub.requests[0]
    #expect(put.method == "PUT" && put.url.path == path && put.body == sched.wireJSON())
    #expect(put.header("Content-Type") == "application/json")
    #expect(put.header("KP-Signature") == RelaySignature.sign(
      key: hexData(v.subscribe_key), method: "PUT", path: path, timestamp: 1_797_000_000, body: sched.wireJSON()))
    let del = stub.requests[1]
    #expect(del.method == "DELETE" && del.url.path == path)
    #expect(del.header("KP-Signature") == RelaySignature.sign(
      key: hexData(v.subscribe_key), method: "DELETE", path: path, timestamp: 1_797_000_000, body: Data()))
  }

  @Test func invalidScheduleIsRejectedLocally() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200) }
    await #expect(throws: PushError.invalidConfig) {
      try await RelayClient(session: stub.session).putSleep(
        try config(v), deviceID: Self.device, schedule: SleepSchedule(tz: "Europe/Berlin", windows: []))
    }
    #expect(stub.requests.isEmpty)
  }

  @Test func stateIsASignedReadOfAnEmptyBody() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200, json: #"{"last_report":"2026-12-09T10:00:00Z","signed_off":"2026-12-09T10:01:00Z"}"#) }
    let ts = Date(timeIntervalSince1970: 1_797_000_000)
    let st = try await RelayClient(session: stub.session, now: { ts }).state(try config(v), deviceID: Self.device)
    #expect(st.signedOff == ISO8601DateFormatter().date(from: "2026-12-09T10:01:00Z") && st.sleep == nil)
    let r = try #require(stub.requests.first)
    let path = "/v1/clusters/\(v.cluster_id)/state/\(Self.device)"
    #expect(r.method == "GET" && r.url.path == path && r.body.isEmpty)
    #expect(r.header("KP-Signature") == RelaySignature.sign(
      key: hexData(v.subscribe_key), method: "GET", path: path, timestamp: 1_797_000_000, body: Data()))
  }

  /// 1_797_000_000 ist 2026-12-11T14:40:00Z; der Relay geht 1 min nach.
  @Test func stateUsesTheDateHeaderOfTheRelay() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in
      .init(status: 200, json: #"{"last_report":"2026-12-11T14:38:00Z"}"#, headers: ["Date": "Fri, 11 Dec 2026 14:39:00 GMT"])
    }
    let ts = Date(timeIntervalSince1970: 1_797_000_000)
    let st = try await RelayClient(session: stub.session, now: { ts }).state(try config(v), deviceID: Self.device)
    #expect(st.lastReport == ts.addingTimeInterval(-60))
  }

  /// Jede Unterschrift gilt beim Lesen einmal: Bei `409 replayed` fragt die App eine Sekunde später neu.
  @Test func replayedStateReadIsRetriedOnceWithANewTimestamp() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      r.header("KP-Timestamp") == "1797000000"
        ? .init(status: 409, json: #"{"error":"replayed"}"#) : .init(status: 200, json: #"{"last_report":"2026-12-09T10:00:00Z"}"#)
    }
    let clock = Mutex(Date(timeIntervalSince1970: 1_797_000_000))
    let client = RelayClient(
      session: stub.session, now: { clock.withLock { $0 } },
      pause: { d in clock.withLock { $0 += TimeInterval(d.components.seconds) } })
    _ = try await client.state(try config(v), deviceID: Self.device)
    #expect(stub.requests.map { $0.header("KP-Timestamp") } == ["1797000000", "1797000001"])

    let always = HTTPStub { _ in .init(status: 409, json: #"{"error":"replayed"}"#) }
    await #expect(throws: PushError.server) {
      try await RelayClient(session: always.session, pause: { _ in }).state(try config(v), deviceID: Self.device)
    }
    #expect(always.requests.count == 2)
  }

  /// Der Kern kennt nur Text: Eine falsche Kennung darf nicht in den Pfad geraten.
  @Test func stateClientRejectsInvalidIDsLocally() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200, json: #"{"last_report":"2026-12-09T10:00:00Z"}"#) }
    let url = try #require(URL(string: "https://relay.example.test"))
    let client = RelayStateClient(session: stub.session)
    for (cluster, device) in [("../x", Self.device), (v.cluster_id, "../x")] {
      await #expect(throws: PushError.invalidConfig) {
        try await client.state(relayURL: url, clusterID: cluster, deviceID: device, key: hexData(v.subscribe_key))
      }
    }
    #expect(stub.requests.isEmpty)
    _ = try await client.state(relayURL: url, clusterID: v.cluster_id, deviceID: Self.device, key: hexData(v.subscribe_key))
    #expect(stub.requests.count == 1)
  }

  /// Schlüssel falscher Länge und unverschlüsselte Adressen gehen gar nicht erst ins Netz.
  @Test func stateClientRejectsBadKeyAndPlainHTTPLocally() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200, json: #"{"last_report":"2026-12-09T10:00:00Z"}"#) }
    let client = RelayStateClient(session: stub.session)
    let key = hexData(v.subscribe_key)
    for (url, key) in [
      ("https://relay.example.test", Data()), ("https://relay.example.test", key.dropLast()), ("https://relay.example.test", key + [0]),
      ("http://relay.example.test", key), ("relay.example.test", key),
    ] {
      let u = try #require(URL(string: url))
      await #expect(throws: PushError.invalidConfig, "\(url), \(key.count) Byte") {
        try await client.state(relayURL: u, clusterID: v.cluster_id, deviceID: Self.device, key: key)
      }
    }
    #expect(stub.requests.isEmpty)
    let upper = try #require(URL(string: "HTTPS://relay.example.test"))
    _ = try await client.state(relayURL: upper, clusterID: v.cluster_id, deviceID: Self.device, key: key)
    #expect(stub.requests.count == 1)
  }

  /// Eine Weiterleitung bekommt die unterschriebene Anfrage nie zu sehen.
  @Test func stateNeverFollowsARedirect() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { r in
      r.url.host() == "relay.example.test"
        ? .init(status: 302, location: "https://other.example.test/x")
        : .init(status: 200, json: #"{"last_report":"2026-12-09T10:00:00Z"}"#)
    }
    let url = try #require(URL(string: "https://relay.example.test"))
    await #expect(throws: PushError.server) {
      try await RelayStateClient(session: stub.session).state(
        relayURL: url, clusterID: v.cluster_id, deviceID: Self.device, key: hexData(v.subscribe_key))
    }
    #expect(stub.requests.map { $0.url.host() } == ["relay.example.test"])
  }

  /// Die Uhr macht danach so lange Pause; Unlesbares zählt wie nicht genannt.
  @Test(arguments: [("120", 120), (" 7 ", 7), (nil, nil), ("bald", nil), ("-5", nil), ("Fri, 25 Dec 2026 10:00:00 GMT", nil)] as [(String?, TimeInterval?)])
  func rateLimitNamesThePause(header: String?, expected: TimeInterval?) async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 429, json: #"{"error":"rate_limited"}"#, headers: header.map { ["Retry-After": $0] } ?? [:]) }
    await #expect(throws: PushError.rateLimited(retryAfter: expected)) {
      try await RelayClient(session: stub.session).state(try config(v), deviceID: Self.device)
    }
  }

  @Test func unreadableStateIsAnError() async throws {
    let v = try PushVectors.load()
    let stub = HTTPStub { _ in .init(status: 200, json: #"{"ok":true}"#) }
    await #expect(throws: PushError.server) {
      try await RelayClient(session: stub.session).state(try config(v), deviceID: Self.device)
    }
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
    (401, "bad_signature", .unauthorized), (429, "rate_limited", .rateLimited()),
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
