import Foundation
import KubePulseKit
import SwiftUI
import Testing
import WidgetKit

@testable import KubePulse

private actor MemoryStore: TokenStorage {
  var items: [String: Data] = [:]
  func save(_ data: Data, account: String) { items[account] = data }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

@MainActor struct WidgetTests {
  let now = Date(timeIntervalSince1970: 1_766_500_000)

  private func entry(_ id: UUID, _ l: WidgetLight?, _ at: Date, name: String = "Produktion", relay: String? = nil) -> WidgetEntry {
    WidgetEntry(id: id, name: name, relayID: relay, reading: l.map { WidgetReading(light: $0, at: at) })
  }

  @Test func publisherKeepsLastReadingWithoutConnection() async throws {
    let store = MemoryStore(), id = UUID(), now = now
    var reloads = 0
    let p = WidgetPublisher(vault: WidgetVault(store: store), now: { now }, reload: { reloads += 1 })
    await p.update([entry(id, .green, now)]).value
    await p.update([entry(id, nil, now)]).value
    #expect(try await WidgetVault(store: store).entries().first?.reading == WidgetReading(light: .green, at: now))
    #expect(reloads == 1)
  }

  @Test func publisherWritesChangesButNotEveryPulse() async throws {
    let id = UUID(), now = now
    var reloads = 0
    let p = WidgetPublisher(vault: WidgetVault(store: MemoryStore()), now: { now }, reload: { reloads += 1 })
    await p.update([entry(id, .green, now)]).value
    await p.update([entry(id, .green, now.addingTimeInterval(30))]).value
    #expect(reloads == 1)
    await p.update([entry(id, .red, now.addingTimeInterval(60))]).value
    #expect(reloads == 2)
    await p.update([entry(id, .red, now.addingTimeInterval(61))], force: true).value
    #expect(reloads == 3)
    await p.update([entry(id, .red, now.addingTimeInterval(61), name: "Neu")]).value
    #expect(reloads == 4)
  }

  @Test func removedClusterLeavesNothingBehind() async throws {
    let store = MemoryStore(), id = UUID(), now = now, cid = "00112233445566778899aabbccddeeff"
    let vault = WidgetVault(store: store)
    let p = WidgetPublisher(vault: vault, now: { now }, reload: {})
    await p.update([entry(id, .green, now, relay: cid)]).value
    let state = ClusterRelayState(sleep: nil, lastReport: now, signedOff: nil, status: .red)
    try await vault.put(WidgetRelayReading(state: state, at: now), relayID: cid)
    #expect(try await vault.mark(pushFor: cid, at: now))
    await p.update([]).value
    #expect(try await vault.entries().isEmpty)
    #expect(try await vault.relayReading(cid) == nil)
    #expect(await store.items.keys.sorted() == ["widget.clusters"])
  }

  @Test func widgetLinkAcceptsOnlyClusterPages() {
    let id = UUID()
    #expect(WidgetLink.clusterID(URL(string: "kubepulse://cluster/\(id.uuidString)")!) == id)
    #expect(WidgetLink.clusterID(URL(string: "kubepulse://cluster/quatsch")!) == nil)
    #expect(WidgetLink.clusterID(URL(string: "kubepulse://cluster/\(id.uuidString)/x")!) == nil)
    #expect(WidgetLink.clusterID(URL(string: "https://cluster/\(id.uuidString)")!) == nil)
    #expect(!WidgetLink.isWidget(URL(string: "kubepulse://add?v=2")!))
  }

  @Test func allTextsExistInBothLanguages() {
    for lang in ["de", "en"] {
      for l in WidgetLight.allCases {
        #expect(!WidgetText.light(l, language: lang).hasPrefix("widget."))
        #expect(!WidgetText.string("widget.count.\(l.rawValue)", language: lang).hasPrefix("widget."))
      }
    }
    #expect(WidgetText.light(.stale, language: "de") == "Stand veraltet")
  }

  @Test func standNamesTheDayWhenItIsNotToday() {
    let utc = TimeZone(identifier: "UTC")!
    #expect(WidgetText.stand(now, now: now, language: "de", timeZone: utc) == "Stand 14:26")
    #expect(WidgetText.stand(now, now: now.addingTimeInterval(86_400), language: "de", timeZone: utc).contains("23.12"))
    #expect(WidgetText.stand(nil, now: now, language: "de") == "Noch kein Stand")
  }

  private var board: WidgetBoard {
    func c(_ n: String, _ l: WidgetLight, _ min: Double = 2) -> WidgetCluster {
      WidgetCluster(id: UUID(), name: n, app: WidgetReading(light: l, at: now.addingTimeInterval(-min * 60)), relay: nil)
    }
    return WidgetBoard([
      c("Produktion", .red), c("Staging", .yellow), c("Hetzner", .green), c("Testlabor", .updating), c("Alt", .green, 90),
    ], chosen: nil, at: now)
  }

  /// Der Sperrbildschirm nennt nie Clusternamen.
  @Test func countsHaveNoNames() {
    #expect(WidgetText.counts(board.rows, language: "de") == "1 rot · 1 gelb · 1 veraltet · 1 im Update · 1 grün")
  }

  /// Auch das kleine Widget nennt auf dem iPad-Sperrbildschirm (dort zeichnet iOS es `vibrant`) keine Clusternamen:
  /// Zwei Boards, die sich nur im Namen unterscheiden, sehen gleich aus. Auf dem Home-Bildschirm steht der Name da.
  @Test(arguments: [[WidgetLight.red], [.green], [.red, .yellow, .green]])
  func smallHasNoNamesOnLockScreen(lights: [WidgetLight]) throws {
    func png(_ name: String, _ mode: WidgetRenderingMode) throws -> Data {
      let clusters = lights.map { WidgetCluster(id: UUID(), name: name, app: WidgetReading(light: $0, at: now), relay: nil) }
      let view = StatusWidgetView(entry: BoardEntry(date: now, board: WidgetBoard(clusters, chosen: nil, at: now)), family: .systemSmall)
        .frame(width: 170, height: 170).environment(\.widgetRenderingMode, mode)
      return try #require(ImageRenderer(content: view).uiImage?.pngData())
    }
    #expect(try png("Produktion", .vibrant) == png("Staging", .vibrant))
    #expect(try png("Produktion", .fullColor) != png("Staging", .fullColor))
  }

  /// Zeichnet jede Größe (Absturz- und Sichtprobe); mit `KP_WIDGET_SHOTS` landen die Bilder dort.
  @Test func rendersEverySize() throws {
    let sizes: [(WidgetFamily, CGSize, String)] = [
      (.systemSmall, CGSize(width: 170, height: 170), "small"), (.systemMedium, CGSize(width: 364, height: 170), "medium"),
      (.systemLarge, CGSize(width: 364, height: 382), "large"), (.accessoryRectangular, CGSize(width: 172, height: 76), "rect"),
      (.accessoryCircular, CGSize(width: 76, height: 76), "circle"),
    ]
    for scheme in [ColorScheme.light, .dark] {
      for (family, size, name) in sizes {
        let view = StatusWidgetView(entry: BoardEntry(date: now, board: board), family: family)
          .padding(name == "rect" || name == "circle" ? 4 : 16).frame(width: size.width, height: size.height)
          .background(scheme == .dark ? Color.black : .white).environment(\.colorScheme, scheme)
        let r = ImageRenderer(content: view)
        r.scale = 3
        let png = try #require(r.uiImage?.pngData())
        if let dir = ProcessInfo.processInfo.environment["KP_WIDGET_SHOTS"] {
          try png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)-\(scheme == .dark ? "dark" : "light").png"))
        }
      }
    }
  }

  /// Widgets für die Store-Bilder (`AppStore/screenshots/widgets.sh`): echte Ansicht, erfundene Cluster, 9:41 Uhr.
  /// Die Sprache kommt vom Testlauf (`-testLanguage`). Ohne `KP_STORE_SHOTS` passiert nichts.
  @Test func rendersStoreShots() throws {
    guard let dir = ProcessInfo.processInfo.environment["KP_STORE_SHOTS"] else { return }
    let en = Locale.current.language.languageCode == .english
    let at = try #require(Calendar.current.date(bySettingHour: 9, minute: 41, second: 0, of: Date()))
    let clusters = [
      (en ? "Production" : "Produktion", WidgetLight.red), ("Staging", .yellow), (en ? "Test lab" : "Testlabor", .updating),
      ("Homelab", .green), ("GitLab", .green), ("Monitoring", .green), ("Edge", .green),
    ].map { WidgetCluster(id: UUID(), name: $0.0, app: WidgetReading(light: $0.1, at: at), relay: nil) }
    func board(_ names: Set<String>?) -> BoardEntry {
      let picked = names.map { n in Set(clusters.filter { n.contains($0.name) }.map(\.id)) }
      return BoardEntry(date: at, board: WidgetBoard(clusters, chosen: picked, at: at))
    }
    let shots: [(String, WidgetFamily, CGSize, BoardEntry)] = [
      ("large", .systemLarge, CGSize(width: 364, height: 382), board(nil)),
      ("medium", .systemMedium, CGSize(width: 364, height: 170), board(["Staging", clusters[2].name, "Homelab"])),
      ("small-red", .systemSmall, CGSize(width: 170, height: 170), board([clusters[0].name])),
      ("small-green", .systemSmall, CGSize(width: 170, height: 170), board(["Homelab", "GitLab", "Monitoring"])),
      ("rect", .accessoryRectangular, CGSize(width: 172, height: 76), board(nil)),
      ("circle", .accessoryCircular, CGSize(width: 76, height: 76), board(nil)),
    ]
    for (name, family, size, entry) in shots {
      let lock = family == .accessoryRectangular || family == .accessoryCircular
      let view = StatusWidgetView(entry: entry, family: family)
        .padding(lock ? 4 : 16).frame(width: size.width, height: size.height)
        .background(lock ? Color.clear : .white).environment(\.colorScheme, lock ? .dark : .light)
      let r = ImageRenderer(content: view)
      r.scale = 4
      try #require(r.uiImage?.pngData()).write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }
  }
}
