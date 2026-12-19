import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

/// Gemeinsame Push-Vektoren (`testdata/push/vectors.json`), dieselben wie für Go und Android.
struct PushVectors: Decodable {
  struct Signature: Decodable { let key, method, path: String; let timestamp: Int64; let body, signature: String }
  struct Details: Decodable { let cluster_id, plaintext, nonce, blob: String }
  /// Hinweis (`pushproto.SealCVE`): AAD = cluster_id "/" kind.
  struct Notice: Decodable { let cluster_id, kind, key, tag, plaintext, nonce, blob: String }
  let report_key, subscribe_key, detail_key, cluster_id: String
  let status_signature, subscription_signature: Signature
  let details: Details
  let notice: Notice

  static func load() throws -> PushVectors {
    var url = URL(fileURLWithPath: #filePath)
    for _ in 0..<6 { url.deleteLastPathComponent() }
    url.appendPathComponent("testdata/push/vectors.json")
    return try JSONDecoder().decode(PushVectors.self, from: Data(contentsOf: url))
  }
}

func hexData(_ s: String) -> Data {
  var d = Data()
  var i = s.startIndex
  while i < s.endIndex {
    let j = s.index(i, offsetBy: 2)
    d.append(UInt8(s[i..<j], radix: 16)!)
    i = j
  }
  return d
}

@Suite struct PushPayloadTests {
  @Test func detailsOpenVector() throws {
    let v = try PushVectors.load()
    let d = try DetailCipher.open(key: hexData(v.detail_key), clusterID: v.details.cluster_id, blob: v.details.blob)
    #expect(d == PushDetails(nodesNotReady: 1, podsCrashing: 2, names: ["node-a", "web-7d9f"]))
  }

  @Test func detailsWrongInputIsNil() throws {
    let v = try PushVectors.load()
    let key = hexData(v.detail_key)
    #expect(DetailCipher.openOrNil(key: key, clusterID: String(repeating: "0", count: 32), blob: v.details.blob) == nil, "falsche AAD")
    #expect(DetailCipher.openOrNil(key: key, clusterID: v.details.cluster_id, blob: "%%%") == nil, "kein Base64")
    #expect(DetailCipher.openOrNil(key: key, clusterID: v.details.cluster_id, blob: "AAAA") == nil, "zu kurz")
    #expect(DetailCipher.openOrNil(key: Data(repeating: 1, count: 32), clusterID: v.details.cluster_id, blob: v.details.blob) == nil, "falscher Schlüssel")
    #expect(DetailCipher.openOrNil(key: Data(repeating: 1, count: 16), clusterID: v.details.cluster_id, blob: v.details.blob) == nil, "Schlüssellänge")
    #expect(DetailCipher.openOrNil(key: key, clusterID: v.details.cluster_id, blob: nil) == nil)
  }

  /// Verschlüsselt wie `pushproto.SealDetails` (nur für Tests).
  private func seal(_ json: String, key: Data, clusterID: String) throws -> String {
    let box = try AES.GCM.seal(Data(json.utf8), using: SymmetricKey(data: key), authenticating: Data(clusterID.utf8))
    return try #require(box.combined).base64EncodedString()
  }

  @Test func detailsCarryStuckPods() throws {
    let cid = "66bd7e29306bc0837bebbf2b330fbb46"
    let key = Data(repeating: 7, count: 32)
    let blob = try seal(#"{"nodes_not_ready":0,"pods_crashing":1,"pods_stuck":2,"names":["shop/cart-0"]}"#, key: key, clusterID: cid)
    #expect(try DetailCipher.open(key: key, clusterID: cid, blob: blob)
      == PushDetails(nodesNotReady: 0, podsCrashing: 1, podsStuck: 2, names: ["shop/cart-0"]))
    // Älterer Agent ohne das Feld, oder Unsinn darin: 0.
    let old = try seal(#"{"nodes_not_ready":1,"pods_crashing":0,"names":[]}"#, key: key, clusterID: cid)
    #expect(try DetailCipher.open(key: key, clusterID: cid, blob: old).podsStuck == 0)
    for bad in ["-3", "true", "\"2\"", "null"] {
      let b = try seal("{\"pods_stuck\":\(bad)}", key: key, clusterID: cid)
      #expect(try DetailCipher.open(key: key, clusterID: cid, blob: b).podsStuck == 0, "\(bad)")
    }
  }

  @Test func textNamesStuckPods() {
    let cid = "66bd7e29306bc0837bebbf2b330fbb46"
    let yellow = PushNotice(clusterID: cid, status: .yellow, details: nil)
    func body(_ d: PushDetails, _ language: String) -> String {
      PushText.render(yellow, name: "Staging", details: d, language: language).body
    }
    let one = PushDetails(nodesNotReady: 0, podsCrashing: 0, podsStuck: 1, names: ["mon/loki-0"])
    #expect(body(one, "de") == "1 Pod hängt: mon/loki-0")
    #expect(body(one, "en") == "1 pod stuck: mon/loki-0")
    let mixed = PushDetails(nodesNotReady: 0, podsCrashing: 1, podsStuck: 2, names: [])
    #expect(body(mixed, "de") == "1 Pod im Crash-Loop, 2 Pods hängen")
    #expect(body(mixed, "en") == "1 pod crash-looping, 2 pods stuck")
  }

  @Test func noticeParsing() {
    let cid = "66bd7e29306bc0837bebbf2b330fbb46"
    let n = PushNotice(userInfo: ["aps": ["mutable-content": 1], "cid": cid, "st": "red", "d": "abc"])
    #expect(n == PushNotice(clusterID: cid, status: .red, details: "abc"))
    #expect(PushNotice(userInfo: ["cid": cid.uppercased(), "st": "red"]) == nil)
    #expect(PushNotice(userInfo: ["cid": String(cid.dropLast()), "st": "red"]) == nil)
    #expect(PushNotice(userInfo: ["st": "red"]) == nil)
    #expect(PushNotice(userInfo: ["cid": cid, "st": "blue"])?.status == nil)
    #expect(PushNotice(userInfo: ["cid": cid])?.status == nil)
    #expect(PushNotice(userInfo: ["cid": cid, "st": "red", "d": String(repeating: "A", count: 2049)])?.details == nil)
    #expect(PushNotice(userInfo: ["cid": cid, "st": "red", "d": ""])?.details == nil)
  }

  @Test func textRender() {
    let cid = "66bd7e29306bc0837bebbf2b330fbb46"
    let red = PushNotice(clusterID: cid, status: .red, details: nil)
    let d = PushDetails(nodesNotReady: 1, podsCrashing: 2, names: ["node-a", "web-7d9f"])
    let de = PushText.render(red, name: "Produktion", details: d, language: "de")
    #expect(de.title == "Produktion ist rot")
    #expect(de.body == "1 Node nicht bereit, 2 Pods im Crash-Loop: node-a, web-7d9f")
    #expect(PushText.render(red, name: "Produktion", details: nil, language: "de").body == "")
    let green = PushNotice(clusterID: cid, status: .green, details: nil)
    #expect(PushText.render(green, name: "Produktion", details: nil, language: "en").title == "Produktion is green again")
    #expect(PushText.render(PushNotice(clusterID: cid, status: .yellow, details: nil), name: "P", details: nil, language: "de").title == "P ist gelb")

    let generic = (title: "Ein Cluster hat seinen Status geändert", body: "")
    let noName = PushText.render(red, name: nil, details: d, language: "de")
    #expect(noName.title == generic.title && noName.body == generic.body)
    let unknown = PushText.render(PushNotice(clusterID: cid, status: nil, details: nil), name: "Produktion", details: d, language: "de")
    #expect(unknown.title == generic.title && unknown.body == generic.body)
    #expect(PushText.render(red, name: "  ", details: nil, language: "en").title == "A cluster changed its status")

    #expect(PushText.render(red, name: "Pro\u{202E}d\nuktion", details: nil, language: "de").title == "Pro d uktion ist rot")
    #expect(PushText.sanitise(String(repeating: "x", count: 100), max: 80).count == 80)
  }
}
