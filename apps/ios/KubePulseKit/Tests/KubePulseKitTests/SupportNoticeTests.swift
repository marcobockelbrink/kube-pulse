import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

private let cid = "66bd7e29306bc0837bebbf2b330fbb46"

private func at(_ s: String) throws -> Date { try #require(ISO8601DateFormatter().date(from: s)) }

/// Kurztext eines Hinweises `support`: gleicher Vektor wie in Go (`testdata/push/vectors.json`, `notice_support`).
@Suite struct SupportNoticeCipherTests {
  @Test func opensTheSharedVector() throws {
    let v = try PushVectors.load()
    let n = v.notice_support
    let plain = try NoticeCipher.open(key: hexData(v.detail_key), clusterID: n.cluster_id, kind: n.kind, blob: n.blob)
    #expect(String(decoding: plain, as: UTF8.self) == n.plaintext)
    let d = try SupportDetails(json: plain)
    #expect(d.version == "1.35")
    #expect(d.ends == (try at("2027-02-28T00:00:00Z")))
  }

  @Test(arguments: [
    "[]", "{}", #"{"v":"1.35"}"#, #"{"v":"","e":"2027-02-28"}"#, #"{"v":"1.35","e":"2027-02-30"}"#,
    #"{"v":"1.35","e":"bald"}"#, #"{"v":135,"e":"2027-02-28"}"#,
  ])
  func brokenDetailsAreRejected(json: String) {
    #expect(throws: (any Error).self) { try SupportDetails(json: Data(json.utf8)) }
  }
}

/// Mitteilungen der Art `support`.
@Suite struct SupportPushTests {
  private func entry(details: Bool = true, on: Bool = true) throws -> (blob: String, entry: PushEntry) {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.notice_support.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    let s = PushSwitches(red: true, yellow: false, green: false, details: details, nodeLost: true, supportEnd: on)
    return (v.notice_support.blob, PushEntry(name: "Produktion", config: try PushClusterConfig(p), switches: s))
  }

  private func info(blob: String?, n: Int = 1, st: String = "notice_new") -> [AnyHashable: Any] {
    var i: [AnyHashable: Any] = ["cid": cid, "st": st, "k": "support", "n": n, "lvl": "due"]
    if let blob { i["d"] = blob }
    return i
  }

  /// Die Tage rechnet das Telefon: Kommt die Mitteilung später an, stimmt der Text trotzdem.
  @Test(arguments: [
    ("2026-12-30T08:00:00Z", "Support endet in 60 Tagen (28.02.2027)", "support ends in 60 days (Feb 28, 2027)"),
    ("2027-02-14T08:00:00Z", "Support endet in 14 Tagen (28.02.2027)", "support ends in 14 days (Feb 28, 2027)"),
    ("2027-02-15T23:59:00Z", "Support endet in 13 Tagen (28.02.2027)", "support ends in 13 days (Feb 28, 2027)"),
    ("2027-02-26T12:00:00Z", "Support endet in 2 Tagen (28.02.2027)", "support ends in 2 days (Feb 28, 2027)"),
    ("2027-02-27T12:00:00Z", "Support endet morgen (28.02.2027)", "support ends tomorrow (Feb 28, 2027)"),
    ("2027-02-28T23:59:00Z", "Support endet heute (28.02.2027)", "support ends today (Feb 28, 2027)"),
    ("2027-03-01T08:00:00Z", "Support endete am 28.02.2027", "support ended on Feb 28, 2027"),
  ])
  func textWithDetails(now: String, de: String, en: String) throws {
    let (blob, e) = try entry()
    let when = try at(now)
    let d = PushRewrite.content(userInfo: info(blob: blob), entry: e, language: "de", now: when)
    #expect(d.title == "Cluster Produktion")
    #expect(d.body == "Kubernetes 1.35: " + de)
    #expect(PushRewrite.content(userInfo: info(blob: blob), entry: e, language: "en", now: when).body == "Kubernetes 1.35: " + en)
  }

  /// Ohne „Details mitsenden“, ohne oder mit kaputtem Kurztext und als Sammelmitteilung: der Satz ohne Version und Zeitpunkt.
  @Test func generalSentenceNamesNeitherVersionNorTime() throws {
    let (blob, e) = try entry()
    let (_, plain) = try entry(details: false)
    for (i, entry) in [(info(blob: blob), plain), (info(blob: nil), e), (info(blob: "%%%"), e), (info(blob: blob, n: 2), e)] {
      let de = PushRewrite.content(userInfo: i, entry: entry, language: "de")
      #expect(de.title == "Cluster Produktion")
      #expect(de.body == "Support-Ende der Kubernetes-Version: Näheres in der App")
      #expect(PushRewrite.content(userInfo: i, entry: entry, language: "en").body == "End of support for the Kubernetes version: see the app")
    }
  }

  /// Schalter aus oder ein Status, den es für diese Art nicht gibt: allgemeiner Text ohne Clusternamen.
  @Test func genericWithoutSwitch() throws {
    let (blob, off) = try entry(on: false)
    #expect(PushRewrite.content(userInfo: info(blob: blob), entry: off, language: "de").title == "Neuer Hinweis zu einem Cluster")
    let (_, e) = try entry()
    let resolved = PushRewrite.content(userInfo: info(blob: blob, st: "notice_resolved"), entry: e, language: "de")
    #expect(!resolved.title.contains("Produktion") && resolved.body.isEmpty)
  }
}

@Suite struct SupportSwitchTests {
  @Test func storeOfThePreviousVersionDecodesWithTheSwitchOff() throws {
    let old = try JSONDecoder().decode(
      PushSwitches.self, from: Data(#"{"red":true,"yellow":false,"green":false,"details":false,"unreachable":true,"cveMin":"high","certMin":"d30","nodeLost":true}"#.utf8))
    #expect(!old.supportEnd, "so kennt es der Relay; die App meldet einmal still um")
    #expect(PushSwitches.defaultNew.supportEnd)
    #expect(try JSONDecoder().decode(PushSwitches.self, from: JSONEncoder().encode(PushSwitches.defaultNew)) == .defaultNew)
  }

  @Test func switchAloneKeepsTheSubscriptionAndOffersDetails() {
    let s = PushSwitches(red: false, yellow: false, green: false, details: false, supportEnd: true)
    #expect(s.anyOn && s.hasDetails)
  }
}

@Suite struct SupportSubscribeTests {
  private func subscribe(refuse: [String], _ switches: PushSwitches = .defaultNew) async throws -> (RelaySupport, [String]) {
    let v = try PushVectors.load()
    var p = Kubepulse_V1_PushConfig()
    p.relayURL = "https://relay.example.test"
    p.clusterID = v.cluster_id
    p.subscribeKey = hexData(v.subscribe_key)
    p.detailKey = hexData(v.detail_key)
    let stub = HTTPStub { r in
      let b = String(decoding: r.body, as: UTF8.self)
      return refuse.contains { b.contains("\"\($0)\":") } ? .init(status: 400, json: #"{"error":"invalid_field"}"#) : .init(status: 200)
    }
    let r = try await RelayClient(session: stub.session).subscribe(
      try PushClusterConfig(p), deviceID: "0123456789abcdef0123456789abcdef", apnsToken: String(repeating: "ab", count: 32), switches: switches)
    return (r, stub.requests.map { String(decoding: $0.body, as: UTF8.self) })
  }

  @Test func sendsTheSwitch() async throws {
    let (r, bodies) = try await subscribe(refuse: [])
    #expect(r == .all)
    #expect(bodies.count == 1)
    #expect(bodies[0].hasSuffix(#""notice_min":{"cve":"high","cert":"d30","node":"lost","support":"due"}}"#))
  }

  /// Ein Relay ohne `support` behält alle übrigen Arten.
  @Test func relayWithoutSupportKeepsTheRest() async throws {
    let (r, bodies) = try await subscribe(refuse: ["support"])
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: true, nodeNotices: true, supportNotices: false))
    #expect(bodies.count == 2)
    #expect(bodies[1].hasSuffix(#""notice_min":{"cve":"high","cert":"d30","node":"lost"}}"#))
  }

  @Test func olderRelaysLoseOneKindAfterTheOther() async throws {
    let (r, bodies) = try await subscribe(refuse: ["support", "node", "cert"])
    #expect(r == RelaySupport(unreachable: true, notices: true, certNotices: false, nodeNotices: false, supportNotices: false))
    #expect(bodies.count == 4)
    #expect(bodies[3].hasSuffix(#""notice_min":{"cve":"high"}}"#))
  }

  /// Nur dieser Schalter an: Ein Relay ohne die Art bekommt die Anmeldung ohne `notice_min`.
  @Test func supportOnlyOnOldRelay() async throws {
    let (r, bodies) = try await subscribe(
      refuse: ["notice_min"], PushSwitches(red: false, yellow: false, green: false, details: false, supportEnd: true))
    #expect(r == RelaySupport(unreachable: true, notices: true, supportNotices: false))
    #expect(bodies.count == 2)
    #expect(bodies.last?.contains("notice_min") == false)
  }
}
