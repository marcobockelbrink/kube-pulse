import KubePulseCore
import SwiftUI
import WidgetKit
import XCTest

@testable import KubePulseWatch

final class ComplicationTests: XCTestCase {
  private let now = Date(timeIntervalSince1970: 1_766_500_000)

  private func content(_ lights: [WidgetLight], age: TimeInterval = 90, source: WatchContent.Source = .phone) -> WatchContent {
    WatchContent(source: source, clusters: lights.enumerated().map { i, l in
      let c = watchCluster(UUID(), "geheim-\(i)", l, at: now.addingTimeInterval(-age))
      return (c, WidgetCluster(id: c.id, name: c.name, app: c.reading, relay: nil))
    })
  }

  private func face(_ lights: [WidgetLight], age: TimeInterval = 90, source: WatchContent.Source = .phone) -> ComplicationContent {
    ComplicationContent(content(lights, age: age, source: source), at: now)
  }

  func testWorstColourAndNumberOfProblems() {
    func check(_ c: ComplicationContent, _ light: WidgetLight?, _ problems: Int, line: UInt = #line) {
      XCTAssertEqual(c.light, light, line: line)
      XCTAssertEqual(c.problems, problems, line: line)
    }
    check(face([.green, .yellow, .red]), .red, 2)
    check(face([.yellow, .green]), .yellow, 1)
    check(face([.updating, .green]), .updating, 0)
    check(face([.green, .green]), .green, 0)
    check(face([.red, .yellow], age: 3601), .stale, 0)
    // Demo, leere Liste, noch nie ein Paket, Keychain gesperrt: nichts Eigenes zu zeigen.
    check(face([.red, .yellow], source: .demo), nil, 0)
    check(face([]), nil, 0)
    check(face([], source: .nothing), nil, 0)
    check(face([], source: .unreadable), nil, 0)
  }

  func testScheduleContainsTurningGrey() {
    let entries = ComplicationEntry.schedule(content([.red], age: 600), now: now)
    XCTAssertEqual(entries.first?.date, now)
    XCTAssertEqual(entries.first?.content.light, .red)
    XCTAssertEqual(entries.last?.content.light, .stale)
    let grey = entries.first { $0.content.light == .stale }?.date
    XCTAssertEqual(try XCTUnwrap(grey).timeIntervalSince(now), 3000, accuracy: 61)
    XCTAssertEqual(ComplicationEntry.schedule(content([.red], source: .demo), now: now).map(\.content.light), [nil])
    XCTAssertEqual(ComplicationEntry.schedule(WatchContent(source: .unreadable), now: now).count, 1)
  }

  func testValidUntil() throws {
    let until = try XCTUnwrap(ComplicationEntry.validUntil(content([.red], age: 600), now: now))
    XCTAssertEqual(until.timeIntervalSince(now), 3000, accuracy: 61)
    XCTAssertNil(ComplicationEntry.validUntil(content([.red], age: 3601), now: now), "schon grau")
    XCTAssertNil(ComplicationEntry.validUntil(content([.red], source: .demo), now: now))
  }

  func testReloadDecision() {
    func needed(changed: Bool = false, _ shown: TimeInterval?, _ until: TimeInterval?) -> Bool {
      FaceReload.needed(changed: changed, shown: shown.map { now + $0 }, until: until.map { now + $0 }, now: now)
    }
    XCTAssertTrue(needed(changed: true, 3000, 3000))
    XCTAssertFalse(needed(1800, 1800 + 1199))
    XCTAssertTrue(needed(1800, 1800 + 1200))
    XCTAssertTrue(needed(-1, 600), "auf dem Zifferblatt schon abgelaufen, der Stand gilt aber noch")
    XCTAssertTrue(needed(0, 60))
    XCTAssertTrue(needed(nil, 3000), "unbekannt, was das Zifferblatt hat")
    XCTAssertTrue(needed(9000, 3000), "Uhr zurückgestellt")
    XCTAssertFalse(needed(-1, nil), "grau bleibt grau")
    XCTAssertFalse(needed(nil, nil))
  }

  /// Nicht nur Farbe: eigenes Symbol je Zustand und Worte für VoiceOver, nirgends Namen.
  func testSymbolsAndWords() {
    let all = WidgetLight.allCases.map { face([$0]) } + [face([.red], source: .demo)]
    XCTAssertEqual(Set(all.map(\.symbol)).count, all.count)
    for lang in ["de", "en"] {
      for c in all {
        for text in [c.short(language: lang), c.spoken(language: lang)] {
          XCTAssertFalse(text.isEmpty || text.contains("watch.") || text.contains("widget.") || text.contains("geheim"), text)
        }
      }
    }
    XCTAssertEqual(face([.red, .yellow]).spoken(language: "de"), "Rot, 2 Cluster mit Problem")
    XCTAssertEqual(face([.red, .yellow]).short(language: "de"), "2 mit Problem")
    XCTAssertEqual(face([.yellow]).spoken(language: "en"), "Yellow, 1 cluster with a problem")
    XCTAssertEqual(face([.green]).spoken(language: "de"), "Alles grün")
    XCTAssertEqual(face([.updating]).spoken(language: "de"), WidgetText.light(.updating, language: "de"))
    XCTAssertEqual(face([.red], age: 3601).spoken(language: "de"), "Stand veraltet")
    XCTAssertEqual(face([.red], source: .demo).spoken(language: "de"), "Kube Pulse")
  }

  /// Uhr-App und Zifferblatt nennen dieselbe Gruppe, und das Zifferblatt liest darüber, was die App ablegte.
  func testKeychainGroupMatches() async throws {
    let appex = try XCTUnwrap(Bundle(url: Bundle.main.bundleURL.appending(path: "PlugIns/WatchWidgets.appex")))
    XCTAssertEqual(appex.bundleIdentifier, "io.github.marcobockelbrink.kubepulse.watchkitapp.widgets")
    let key = "KPKeychainAccessGroup", version = "CFBundleVersion"
    let group = try XCTUnwrap(appex.object(forInfoDictionaryKey: key) as? String)
    XCTAssertEqual(group, WatchKeychain.group)
    XCTAssertEqual(appex.object(forInfoDictionaryKey: version) as? String, Bundle.main.object(forInfoDictionaryKey: version) as? String)

    let ios = URL(filePath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
    func groups(_ path: String) throws -> [String]? {
      let plist = try PropertyListSerialization.propertyList(from: Data(contentsOf: ios.appending(path: path)), format: nil)
      return (plist as? [String: Any])?["keychain-access-groups"] as? [String]
    }
    let app = try XCTUnwrap(groups("Watch/Watch.entitlements"))
    XCTAssertEqual(app.count, 1)
    XCTAssertTrue(app[0].hasSuffix("io.github.marcobockelbrink.kubepulse.watch.shared"))
    XCTAssertEqual(try groups("WatchWidgets/WatchWidgets.entitlements"), app)

    let storage = try XCTUnwrap(WatchKeychain.storage()), clock = Clock(), id = UUID()
    func store(_ s: SecureStore, _ w: WatchStore.Writer) -> WatchStore {
      WatchStore(store: s, fetch: { _ in throw PushError.offline }, now: { clock.now }, writer: w)
    }
    _ = try await store(storage, .app).accept(try packed(UUID(), 1, [watchCluster(id, at: clock.now)]))
    let seen = await store(SecureStore(accessGroup: group), .face).content(fetching: false)
    XCTAssertEqual(seen.clusters.map(\.0.id), [id])
    for account in ["watch.payload", "watch.relay.app", "watch.relay.face"] { try await storage.delete(account: account) }
  }

  /// Handoff trägt nur die Kennung: kein Name, nicht für die Suche.
  func testHandoffCarriesOnlyTheID() {
    let id = UUID(), a = NSUserActivity(activityType: WatchHandoff.activityType)
    WatchHandoff.fill(a, clusterID: id)
    XCTAssertEqual(a.userInfo as? [String: String], ["cluster": id.uuidString])
    XCTAssertNil(a.title)
    XCTAssertNil(a.webpageURL)
    XCTAssertTrue(a.isEligibleForHandoff)
    XCTAssertFalse(a.isEligibleForSearch || a.isEligibleForPublicIndexing || a.isEligibleForPrediction)
    XCTAssertEqual(WatchHandoff.clusterID(a), id)
  }

  /// Zeichnet jede Form in Farbe und einfarbig (Absturz- und Sichtprobe); mit `KP_WATCH_SHOTS` landen die Bilder dort.
  /// Einfarbig färbt sonst das System; hier zählt nur, dass sich die Zustände ohne Farbe unterscheiden.
  @MainActor func testRendersEveryFamily() throws {
    let faces: [(String, ComplicationContent)] = [
      ("red2", face([.red, .yellow])), ("yellow1", face([.yellow])), ("blue", face([.updating])), ("green", face([.green])),
      ("grey", face([.red], age: 3601)), ("demo", face([.red], source: .demo)),
    ]
    let families: [(String, WidgetFamily, CGSize)] = [
      ("circular", .accessoryCircular, CGSize(width: 50, height: 50)), ("corner", .accessoryCorner, CGSize(width: 40, height: 40)),
      ("inline", .accessoryInline, CGSize(width: 180, height: 24)),
    ]
    for (mode, tag) in [(WidgetRenderingMode.fullColor, "color"), (.accented, "mono")] {
      for (family, kind, size) in families {
        var seen: Set<Data> = []
        for (name, content) in faces {
          let view = ComplicationView(content: content, family: kind).frame(width: size.width, height: size.height)
            .background(.black).environment(\.colorScheme, .dark).environment(\.widgetRenderingMode, mode)
          let r = ImageRenderer(content: view)
          r.scale = 4
          let png = try XCTUnwrap(r.uiImage?.pngData())
          XCTAssertTrue(seen.insert(png).inserted, "\(family) \(name) \(tag) sieht aus wie ein anderer Zustand")
          if let dir = ProcessInfo.processInfo.environment["KP_WATCH_SHOTS"] {
            try png.write(to: URL(filePath: dir).appending(path: "\(family)-\(tag)-\(name).png"))
          }
        }
      }
    }
  }
}
