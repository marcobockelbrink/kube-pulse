import KubePulseCore
import XCTest

@testable import KubePulseWatch

final class WatchTextTests: XCTestCase {
  private let now = Date(timeIntervalSince1970: 1_766_500_000)

  private func facts(_ c: WatchCluster) -> ClusterFacts {
    ClusterFacts(c, WidgetCluster(id: c.id, name: c.name, app: c.reading, relay: nil), now: now)
  }

  func testHints() {
    func hint(_ source: WatchContent.Source, _ language: String) -> String? { WatchText.hint(WatchContent(source: source), language: language) }
    XCTAssertEqual(hint(.nothing, "de"), "Kube Pulse am iPhone einrichten", "noch nie etwas bekommen")
    XCTAssertEqual(hint(.nothing, "en"), "Set up Kube Pulse on your iPhone")
    XCTAssertEqual(hint(.phone, "de"), "Keine Cluster für die Uhr gewählt. Auswahl am iPhone unter Einstellungen → Uhr.")
    XCTAssertEqual(hint(.phone, "en"), "No clusters selected for the watch. Choose them on your iPhone in Settings → Watch.")
    XCTAssertEqual(hint(.unreadable, "de"), WidgetText.string("widget.locked", language: "de"))
    let c = watchCluster(at: now)
    XCTAssertNil(WatchText.hint(WatchContent(source: .phone, clusters: [(c, WidgetCluster(id: c.id, name: c.name, app: c.reading, relay: nil))])))
  }

  func testAtMostFiveFaultsThenMore() {
    let seven = (1...7).map { WatchFault(subject: "pod-\($0)", text: "hängt") }
    let f = facts(watchCluster(at: now, faults: seven, more: 3))
    XCTAssertEqual(f.faults.count, 5)
    XCTAssertEqual(f.more, 5)
    XCTAssertEqual(f.count, 10)
    XCTAssertNil(f.details(language: "de"))
    XCTAssertEqual(f.spoken(name: "prod-1", language: "de"), "prod-1, Gelb, 10 Fehler")
  }

  func testWithoutTextsPointsToThePhone() {
    // Paket ohne Texte (zu groß) und veraltete Texte: gleich behandelt, ohne Zahl.
    let f = facts(watchCluster(at: now, more: 4))
    XCTAssertEqual(f.count, 0)
    XCTAssertEqual(f.more, 0)
    XCTAssertEqual(f.details(language: "de"), "Gelb. Details am iPhone")
    XCTAssertEqual(facts(watchCluster(UUID(), "prod-1", .red, at: now)).details(language: "de"), "Rot. Details am iPhone")
    XCTAssertNil(facts(watchCluster(UUID(), "prod-1", .green, at: now)).details())
  }

  /// Farbe vom Relay, Fehler vom iPhone: Sind sie über 60 s älter, tragen sie ihre eigene Zeit, und die Liste nennt keine Zahl.
  func testOlderFaultsNameTheirOwnTime() throws {
    let utc = try XCTUnwrap(TimeZone(identifier: "UTC"))
    func facts(_ gap: TimeInterval, faults: [WatchFault] = [WatchFault(subject: "api", text: "stürzt ab")], more: Int = 7) -> ClusterFacts {
      let c = watchCluster(at: now.addingTimeInterval(-gap), faults: faults, more: more)
      let relay = WidgetRelayReading(state: ClusterRelayState(sleep: nil, lastReport: now, signedOff: nil, status: .yellow), at: now)
      return ClusterFacts(c, WidgetCluster(id: c.id, name: c.name, app: c.reading, relay: relay), now: now)
    }
    for gap in [0.0, 60] {
      let f = facts(gap)
      XCTAssertEqual(f.status.at, now)
      XCTAssertEqual(f.summary(now: now, language: "de", timeZone: utc), "8 Fehler · Stand 14:26", "\(gap) s")
      XCTAssertNil(f.seen(language: "de", timeZone: utc))
      XCTAssertEqual(f.listed, 8)
      XCTAssertEqual(f.spoken(name: "prod-1", language: "de"), "prod-1, Gelb, 8 Fehler")
    }
    let old = facts(61)
    XCTAssertEqual(old.summary(now: now, language: "de", timeZone: utc), "Stand 14:26")
    XCTAssertEqual(old.seen(language: "de", timeZone: utc), "8 Fehler, gesehen um 14:25")
    XCTAssertEqual(old.seen(language: "en", timeZone: utc)?.replacingOccurrences(of: "\u{202F}", with: " "), "8 problems, seen at 2:25 PM")
    XCTAssertEqual(old.listed, 0)
    XCTAssertEqual(old.spoken(name: "prod-1", language: "de"), "prod-1, Gelb")
    // Zeit ohne Fehler: nichts zu datieren.
    let none = facts(1300, faults: [], more: 4)
    XCTAssertNil(none.seen(language: "de", timeZone: utc))
    XCTAssertEqual(none.summary(now: now, language: "de", timeZone: utc), "Stand 14:26")
    XCTAssertEqual(none.details(language: "de"), "Gelb. Details am iPhone")
  }

  func testUpdateProgressOnlyWithFreshBlue() {
    XCTAssertEqual(facts(watchCluster(UUID(), "prod-1", .updating, at: now, update: "3 von 14 Nodes")).update, "3 von 14 Nodes")
    XCTAssertNil(facts(watchCluster(UUID(), "prod-1", .updating, at: now.addingTimeInterval(-3601), update: "3 von 14 Nodes")).update)
    XCTAssertNil(facts(watchCluster(UUID(), "prod-1", .red, at: now, update: "3 von 14 Nodes")).update)
  }

  func testTextsInBothLanguages() {
    for lang in ["de", "en"] {
      for key in ["watch.demo", "watch.empty", "watch.ok", "watch.details.red", "watch.details.yellow"] {
        XCTAssertFalse(WatchText.string(key, language: lang).hasPrefix("watch."), "\(key) \(lang)")
      }
      let results = OpenResult.allCases.map { $0.text(language: lang) } + [WatchText.string("watch.open", language: lang)]
      XCTAssertEqual(Set(results).count, results.count)
      for r in results { XCTAssertFalse(r.isEmpty || r.hasPrefix("watch."), r) }
      for l in WidgetLight.allCases { XCTAssertFalse(WidgetText.light(l, language: lang).hasPrefix("widget.")) }
    }
    XCTAssertEqual(WatchText.string("watch.empty", language: "de"), "Kube Pulse am iPhone einrichten")
    XCTAssertEqual(OpenResult.shown.text(language: "de"), "Mitteilung geschickt")
    XCTAssertEqual(OpenResult.unreachable.text(language: "de"), "iPhone nicht erreichbar")
    XCTAssertEqual(WatchText.faults(1, language: "en"), "1 problem")
    XCTAssertEqual(WatchText.faults(2, language: "en"), "2 problems")
  }

  /// Jede Farbe hat ein eigenes Symbol (einfarbige Anzeige, Farbsehschwäche).
  func testOwnSymbolPerColour() {
    XCTAssertEqual(Set(WidgetLight.allCases.map { WidgetStyle($0).symbol }).count, WidgetLight.allCases.count)
  }

  func testNeedsThePhoneApp() {
    let info = Bundle.main.infoDictionary ?? [:]
    XCTAssertEqual(info["WKCompanionAppBundleIdentifier"] as? String, "io.github.marcobockelbrink.kubepulse")
    XCTAssertEqual(info["WKRunsIndependentlyOfCompanionApp"] as? Bool, false)
    XCTAssertNil(info["WKWatchOnly"])
  }

  /// Echte Keychain im Simulator: Gruppe aus der Info.plist passt zu den Rechten.
  func testKeychainGroupWorks() async throws {
    let store = try XCTUnwrap(WatchKeychain.storage())
    try await store.save(Data([1, 2]), account: "watch.test")
    let read = try await store.load(account: "watch.test")
    XCTAssertEqual(read, Data([1, 2]))
    try await store.delete(account: "watch.test")
  }
}
