import Foundation
import Testing

@testable import KubePulseKit

/// Was das Handy der Uhr gibt und welche Fehler sie zeigt (abgesprochen am 24.12.2026).
struct WatchModelTests {
  let now = Date(timeIntervalSince1970: 1_766_500_000)

  func cluster(_ light: WidgetLight?, faults: Int = 1, faultsAt: Date?) -> WatchCluster {
    WatchCluster(
      id: UUID(), name: "prod-1", reading: light.map { WidgetReading(light: $0, at: now) },
      faults: (0..<faults).map { WatchFault(subject: "pod-\($0)", text: "hängt") }, moreFaults: 0, faultsAt: faultsAt,
      updateText: nil, relay: nil)
  }

  func shown(_ c: WatchCluster, _ light: WidgetLight) -> Int {
    c.visibleFaults(status: WidgetStatus(light: light, at: now), now: now).count
  }

  @Test func readKeyMatchesVector() throws {
    let v = try PushVectors.load()
    #expect(stateReadKey(subscribeKey: hexData(v.subscribe_key), deviceID: v.state_read_key.device_id) == hexData(v.state_read_key.key))
    #expect(stateReadKey(subscribeKey: hexData(v.subscribe_key), deviceID: String(repeating: "0", count: 32)) != hexData(v.state_read_key.key))
  }

  @Test func faultsOnlyWithRedAndYellow() {
    for l in WidgetLight.allCases {
      #expect(shown(cluster(l, faultsAt: now), l) == (l == .red || l == .yellow ? 1 : 0), "\(l)")
    }
  }

  /// Die Texte gehören zu der Farbe, mit der das Handy sie schickte.
  @Test func faultsOfAnotherColorAreHidden() {
    #expect(shown(cluster(.yellow, faultsAt: now), .red) == 0)
    #expect(shown(cluster(.red, faultsAt: now), .yellow) == 0)
    #expect(shown(cluster(.red, faultsAt: now), .green) == 0)
    #expect(shown(cluster(nil, faultsAt: now), .red) == 0)
  }

  @Test func faultsExpireAfterAnHour() {
    #expect(shown(cluster(.red, faultsAt: nil), .red) == 0)
    #expect(shown(cluster(.red, faultsAt: now.addingTimeInterval(-3600)), .red) == 1)
    #expect(shown(cluster(.red, faultsAt: now.addingTimeInterval(-3601)), .red) == 0)
    // Uhr zurückgestellt: nur die übliche Abweichung.
    #expect(shown(cluster(.red, faultsAt: now.addingTimeInterval(5)), .red) == 1)
    #expect(shown(cluster(.red, faultsAt: now.addingTimeInterval(6)), .red) == 0)
  }

  @Test func atMostFiveFaultsInOrder() {
    let c = cluster(.yellow, faults: 8, faultsAt: now)
    #expect(c.visibleFaults(status: WidgetStatus(light: .yellow, at: now), now: now) == Array(c.faults.prefix(5)))
  }

  private func payload() throws -> WatchPayload {
    var c = cluster(.red, faultsAt: now)
    c.updateText = "3 von 14 Nodes"
    c.relay = WatchRelayAccess(
      url: try #require(URL(string: "https://relay.example.test")), clusterID: String(repeating: "a", count: 32),
      deviceID: String(repeating: "b", count: 32), readKey: Data(repeating: 7, count: 32))
    return WatchPayload(epoch: UUID(), seq: 3, demo: false, clusters: [c])
  }

  /// Genau diese Felder gehen auf die Uhr: kein `subscribe_key`, `detail_key`, Zertifikat oder Token.
  @Test func payloadCarriesOnlyTheAgreedFields() throws {
    let p = try payload()
    #expect(p.version == 1)
    let d = try JSONEncoder().encode(p)
    #expect(try JSONDecoder().decode(WatchPayload.self, from: d) == p)
    let top = try #require(try JSONSerialization.jsonObject(with: d) as? [String: Any])
    #expect(Set(top.keys) == ["version", "epoch", "seq", "demo", "clusters"])
    let c = try #require((top["clusters"] as? [[String: Any]])?.first)
    #expect(Set(c.keys) == ["id", "name", "reading", "faults", "moreFaults", "faultsAt", "updateText", "relay"])
    #expect(Set(try #require(c["relay"] as? [String: Any]).keys) == ["url", "clusterID", "deviceID", "readKey"])
    #expect(Set(try #require((c["faults"] as? [[String: Any]])?.first).keys) == ["subject", "text"])
    #expect(Set(try #require(c["reading"] as? [String: Any]).keys) == ["light", "at"])
  }

  /// Weder Ausgabe noch `dump` nennen Namen, Fehlertexte oder den Schlüssel.
  @Test func outputHidesNamesFaultsAndKey() throws {
    let p = try payload()
    var out = "\(p) \(String(reflecting: p))"
    dump(p, to: &out)
    for secret in ["prod-1", "pod-0", "hängt", "3 von 14", "32 bytes", "- 7"] { #expect(!out.contains(secret), "\(secret)") }
  }
}
