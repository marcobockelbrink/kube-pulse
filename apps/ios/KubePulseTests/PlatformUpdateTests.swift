import Foundation
import KubePulseKit
import SwiftProtobuf
import SwiftUI
import UIKit
import XCTest

@testable import KubePulse

// Plattform-Update in der App (Entwurf `2026-12-22-platform-update-design.md`, Abschnitt „Apps“).
// Blau ist ein Anzeigezustand neben der Ampel, wie „schläft“, kein neuer Wert in `Light`.

private let t0 = Date(timeIntervalSince1970: 1_797_000_000)

/// Ein frischer Puls; `update` = (fertig, gesamt) setzt das Feld `platform_update` mit Beginn `t0 - 600 s`.
private func livePulse(
  _ status: Kubepulse_V1_Status, update: (done: Int32, total: Int32)? = nil, ready: Int32 = 3, total: Int32 = 3
) -> Kubepulse_V1_Pulse {
  var p = pulse(status: status, nodesReady: ready, nodesTotal: total)
  if let update {
    var u = Kubepulse_V1_PlatformUpdate()
    u.since = Google_Protobuf_Timestamp(seconds: Int64(t0.timeIntervalSince1970) - 600, nanos: 0)
    u.nodesDone = update.done
    u.nodesTotal = update.total
    p.platformUpdate = u
  }
  return p
}

private func summary(_ p: Kubepulse_V1_Pulse, receivedAt: Date = t0) -> ClusterSummary {
  ClusterSummary(state: .live(p, receivedAt: receivedAt), now: t0)
}

/// Farbe als 0xRRGGBB im gewählten Erscheinungsbild.
private func hex(_ c: Color, dark: Bool) -> UInt32 {
  let ui = UIColor(c).resolvedColor(with: UITraitCollection(userInterfaceStyle: dark ? .dark : .light))
  var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
  ui.getRed(&r, green: &g, blue: &b, alpha: &a)
  return (UInt32((r * 255).rounded()) << 16) | (UInt32((g * 255).rounded()) << 8) | UInt32((b * 255).rounded())
}

private let utc: Calendar = {
  var c = Calendar(identifier: .gregorian)
  c.timeZone = TimeZone(identifier: "UTC")!
  return c
}()

// MARK: Anzeigezustand eines Clusters

@MainActor
final class PlatformUpdateDisplayTests: XCTestCase {
  /// Grün mit laufendem Update: Blau, mit den Zahlen des Agenten.
  func testGreenWithUpdateIsBlue() throws {
    let s = summary(livePulse(.green, update: (3, 14)))
    XCTAssertEqual(s.display, .updating)
    XCTAssertTrue(s.isUpdating)
    let u = try XCTUnwrap(s.update)
    XCTAssertEqual(u.done, 3)
    XCTAssertEqual(u.total, 14)
  }

  /// Gelb mit Update ist ebenfalls Blau (Pods hängen, weil Knoten wechseln).
  func testYellowWithUpdateIsBlue() {
    let s = summary(livePulse(.yellow, update: (3, 14)))
    XCTAssertEqual(s.display, .updating)
    XCTAssertTrue(s.isUpdating)
  }

  /// Rot bleibt rot; das Update ist trotzdem da (die Karte steht auch bei Rot im Detail).
  func testRedWithUpdateStaysRedButKeepsTheUpdate() {
    let s = summary(livePulse(.red, update: (3, 14)))
    XCTAssertEqual(s.display, .light(.red))
    XCTAssertFalse(s.isUpdating)
    XCTAssertEqual(s.update?.done, 3)
  }

  /// Veraltete Daten bleiben grau, ein altes Update wird nicht mehr gezeigt.
  func testStaleWithUpdateIsGreyWithoutUpdate() {
    let s = summary(livePulse(.green, update: (3, 14)), receivedAt: t0.addingTimeInterval(-3600))
    XCTAssertTrue(s.isStale)
    XCTAssertEqual(s.display, .light(.grey))
    XCTAssertNil(s.update)
    XCTAssertFalse(s.isUpdating)
  }

  /// Ohne das Feld wie heute: die Ampelfarbe, kein Update.
  func testWithoutUpdateEverythingIsAsToday() {
    for (status, light) in [(Kubepulse_V1_Status.green, Light.green), (.yellow, .yellow), (.red, .red)] {
      let s = summary(livePulse(status))
      XCTAssertEqual(s.display, .light(light))
      XCTAssertNil(s.update)
      XCTAssertFalse(s.isUpdating)
    }
  }

  /// Ohne Verbindung grau, nie Blau.
  func testNoConnectionIsGrey() {
    let s = ClusterSummary(state: .noConnection, now: t0)
    XCTAssertEqual(s.display, .light(.grey))
    XCTAssertNil(s.update)
    XCTAssertFalse(s.isUpdating)
  }

  /// Ein Puls ohne bekannte Ampel (grau) mit Update bleibt grau; das Update ist gesetzt, aber nicht blau.
  func testUnknownStatusWithUpdateIsGrey() {
    let s = summary(livePulse(.unspecified, update: (3, 14)))
    XCTAssertEqual(s.display, .light(.grey))
    XCTAssertFalse(s.isUpdating)
    XCTAssertNotNil(s.update)
  }

  /// Die Ampel selbst bleibt, was sie war: Blau ändert `light` nie (der Verlauf speichert nur diese Werte).
  func testLightItselfIsUnchangedByTheUpdate() {
    XCTAssertEqual(summary(livePulse(.green, update: (3, 14))).light, .green)
    XCTAssertEqual(summary(livePulse(.yellow, update: (3, 14))).light, .yellow)
  }

  /// Schwere für Übersicht und Liste: grün < blau < grau < gelb < rot.
  func testRankOrder() {
    XCTAssertEqual(DisplayLight.light(.green).rank, 0)
    XCTAssertEqual(DisplayLight.updating.rank, 1)
    XCTAssertEqual(DisplayLight.light(.grey).rank, 2)
    XCTAssertEqual(DisplayLight.light(.yellow).rank, 3)
    XCTAssertEqual(DisplayLight.light(.red).rank, 4)
  }
}

// MARK: Farbe und Symbol

@MainActor
final class PlatformUpdateStyleTests: XCTestCase {
  /// Kreisende Pfeile, die Farbe ist nie das einzige Zeichen.
  func testUpdatingStyleHasTheCirclingArrows() {
    XCTAssertEqual(LightStyle.updating.symbol, "arrow.triangle.2.circlepath")
  }

  /// Ein blauer Cluster nimmt die blaue Darstellung (Zeile und Kopf), ein roter mit Update bleibt rot.
  func testSummaryStyleFollowsTheDisplay() {
    XCTAssertEqual(LightStyle(summary(livePulse(.green, update: (3, 14)))).symbol, "arrow.triangle.2.circlepath")
    XCTAssertEqual(LightStyle(summary(livePulse(.yellow, update: (3, 14)))).symbol, "arrow.triangle.2.circlepath")
    XCTAssertEqual(LightStyle(summary(livePulse(.red, update: (3, 14)))).symbol, "xmark")
  }

  /// Startwerte aus dem Entwurf (beide Apps gleich): Himmelblau, nicht das Blauviolett von „schläft“.
  func testSkyBlueValuesFromTheDesign() {
    let s = LightStyle.updating
    for dark in [false, true] {
      XCTAssertEqual(hex(s.core, dark: dark), 0x0EA5E9, "Kern")
      XCTAssertEqual(hex(s.symbolColor, dark: dark), 0x082F49, "Symbolfarbe")
    }
    XCTAssertEqual(hex(s.dot, dark: false), 0x0284C7)
    XCTAssertEqual(hex(s.dot, dark: true), 0x38BDF8)
    XCTAssertEqual(hex(s.headerBackground, dark: false), 0xE0F2FE)
    XCTAssertEqual(hex(s.headerBackground, dark: true), 0x082F49)
    XCTAssertEqual(hex(s.headerSecondary, dark: false), 0x0369A1)
    XCTAssertEqual(hex(s.headerSecondary, dark: true), 0x7DD3FC)
    XCTAssertNotEqual(hex(s.core, dark: false), hex(LightStyle.sleeping.core, dark: false))
    XCTAssertNotEqual(hex(s.dot, dark: true), hex(LightStyle.sleeping.dot, dark: true))
  }
}

// MARK: Texte

@MainActor
final class PlatformUpdateTextTests: XCTestCase {
  /// Unabhängig von `PlatformUpdate.init?(_:)` gebaut, damit diese Tests nur die Texte prüfen.
  private func update(done: Int, total: Int, since: Bool = true) throws -> PlatformUpdate {
    PlatformUpdate(since: since ? t0 : nil, done: done, total: total)
  }

  func testHeadline() throws {
    let u = try update(done: 3, total: 14)
    XCTAssertEqual(PlatformUpdateText.headline(u, language: "de"), "Plattform-Update läuft · 3 von 14 Knoten fertig")
    XCTAssertEqual(PlatformUpdateText.headline(u, language: "en"), "Platform update in progress · 3 of 14 nodes done")
  }

  func testHeadlineWithoutTotal() throws {
    let u = try update(done: 0, total: 0)
    XCTAssertEqual(PlatformUpdateText.headline(u, language: "de"), "Plattform-Update läuft")
    XCTAssertEqual(PlatformUpdateText.headline(u, language: "en"), "Platform update in progress")
  }

  /// Vorlesen (VoiceOver): mit Komma statt Mittelpunkt, wie im Entwurf.
  func testSpoken() throws {
    let u = try update(done: 3, total: 14)
    XCTAssertEqual(PlatformUpdateText.spoken(u, language: "de"), "Plattform-Update läuft, 3 von 14 Knoten fertig")
    XCTAssertEqual(PlatformUpdateText.spoken(u, language: "en"), "Platform update in progress, 3 of 14 nodes done")
  }

  func testSpokenWithoutTotal() throws {
    let u = try update(done: 0, total: 0)
    XCTAssertEqual(PlatformUpdateText.spoken(u, language: "de"), "Plattform-Update läuft")
    XCTAssertEqual(PlatformUpdateText.spoken(u, language: "en"), "Platform update in progress")
  }

  func testRow() throws {
    let u = try update(done: 3, total: 14)
    XCTAssertEqual(PlatformUpdateText.row(u, language: "de"), "Update läuft · 3 von 14")
    XCTAssertEqual(PlatformUpdateText.row(u, language: "en"), "Updating · 3 of 14")
  }

  func testRowWithoutTotal() throws {
    let u = try update(done: 0, total: 0)
    XCTAssertEqual(PlatformUpdateText.row(u, language: "de"), "Update läuft")
    XCTAssertEqual(PlatformUpdateText.row(u, language: "en"), "Updating")
  }

  /// In der Anzeige bleibt „3 von 14“ zusammen (geschützte Leerzeichen); sonst ändert sich nichts.
  func testUnbreakableKeepsTheNumberGroupTogether() throws {
    let nb = "\u{00A0}"
    XCTAssertEqual(PlatformUpdateText.unbreakable("Update läuft · 3 von 14"), "Update läuft · 3\(nb)von\(nb)14")
    XCTAssertEqual(PlatformUpdateText.unbreakable("Updating · 3 of 14"), "Updating · 3\(nb)of\(nb)14")
    XCTAssertEqual(PlatformUpdateText.unbreakable("Plattform-Update läuft"), "Plattform-Update läuft")
  }

  func testCardTitle() {
    XCTAssertEqual(PlatformUpdateText.cardTitle(language: "de"), "Plattform-Update")
    XCTAssertEqual(PlatformUpdateText.cardTitle(language: "en"), "Platform update")
  }

  func testCardProgress() throws {
    let u = try update(done: 3, total: 14)
    XCTAssertEqual(PlatformUpdateText.cardProgress(u, language: "de"), "3 von 14 fertig")
    XCTAssertEqual(PlatformUpdateText.cardProgress(u, language: "en"), "3 of 14 done")
  }

  /// Ohne Gesamtzahl gibt es keinen Balken und keinen Stand (Annahme: der Entwurf nennt für diesen Fall
  /// nur „Plattform-Update läuft“).
  func testCardProgressWithoutTotalIsEmpty() throws {
    let u = try update(done: 0, total: 0)
    XCTAssertEqual(PlatformUpdateText.cardProgress(u, language: "de"), "")
    XCTAssertEqual(PlatformUpdateText.cardProgress(u, language: "en"), "")
  }

  /// Beginn wie an den Pods („seit 17:21“, englisch „since 5:21 PM“).
  func testCardSince() throws {
    let u = PlatformUpdate(since: Date(timeIntervalSince1970: 1_797_096_060), done: 3, total: 14)  // 17:21 UTC
    let now = Date(timeIntervalSince1970: 1_797_096_060 + 3600)
    XCTAssertEqual(PlatformUpdateText.cardSince(u, now: now, language: "de", calendar: utc), "seit 17:21")
    XCTAssertEqual(PlatformUpdateText.cardSince(u, now: now, language: "en", calendar: utc), "since 5:21 PM")
  }

  /// Ohne Beginn bleibt die Zeile leer.
  func testCardSinceWithoutSinceIsEmpty() throws {
    let u = try update(done: 3, total: 14, since: false)
    XCTAssertEqual(PlatformUpdateText.cardSince(u, now: t0, language: "de", calendar: utc), "")
    XCTAssertEqual(PlatformUpdateText.cardSince(u, now: t0, language: "en", calendar: utc), "")
  }
}

// MARK: Übersicht: Satz und Unterzeile

@MainActor
final class PlatformUpdateOverviewTextTests: XCTestCase {
  private func notGreen(_ summaries: [ClusterSummary], language: String = "de") -> Bool {
    ClusterSummary.overviewSubline(summaries, language: language).contains(language == "de" ? "nicht grün" : "not green")
  }

  /// „N nicht grün“ zählt Blau nicht mit, auch nicht gelb mit Update: Rot, Grau und Gelb ohne Update sind 3,
  /// die zwei blauen (grün und gelb mit Update) kommen nicht dazu.
  func testNotGreenDoesNotCountBlue() {
    let list = [
      summary(livePulse(.green, update: (3, 14))), summary(livePulse(.yellow, update: (3, 14))),
      summary(livePulse(.red)), summary(livePulse(.yellow)), ClusterSummary(state: .noConnection, now: t0),
    ]
    XCTAssertTrue(ClusterSummary.overviewSubline(list, language: "de").hasSuffix("3 nicht grün"))
    XCTAssertTrue(ClusterSummary.overviewSubline(list, language: "en").hasSuffix("3 not green"))
  }

  /// Ist nur ein Cluster nicht grün und der andere blau, steht „N nicht grün“ nicht da (erst ab zwei).
  func testBlueDoesNotPushTheCountOverOne() {
    let list = [summary(livePulse(.yellow, update: (3, 14))), summary(livePulse(.red))]
    XCTAssertFalse(notGreen(list))
    XCTAssertFalse(notGreen(list, language: "en"))
  }

  /// Rot mit Update zählt weiter als nicht grün (es ist nicht blau).
  func testRedWithUpdateStillCounts() {
    let list = [summary(livePulse(.red, update: (3, 14))), summary(livePulse(.red))]
    XCTAssertTrue(ClusterSummary.overviewSubline(list, language: "de").hasSuffix("2 nicht grün"))
  }

  /// Wie heute: ohne Cluster der Hinweis, sonst Zahl der Cluster und bereiten Nodes.
  func testSublineAsToday() {
    XCTAssertEqual(
      ClusterSummary.overviewSubline([], language: "de"), L10n.string("overview.noClustersHint", language: "de"))
    let list = [summary(livePulse(.green)), summary(livePulse(.green))]
    XCTAssertEqual(
      ClusterSummary.overviewSubline(list, language: "de"),
      "2 Cluster · 6 Nodes bereit · keine Crashes")
  }

  /// Ist Blau das Schlimmste, lautet der Satz „Name: Plattform-Update läuft · 3 von 14 Knoten fertig“.
  func testSentenceForBlue() {
    let blue = summary(livePulse(.green, update: (3, 14)))
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .updating, worst: ("Hetzner Prod", blue), language: "de"),
      "Hetzner Prod: Plattform-Update läuft · 3 von 14 Knoten fertig")
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .updating, worst: ("Hetzner Prod", blue), language: "en"),
      "Hetzner Prod: Platform update in progress · 3 of 14 nodes done")
  }

  /// Ohne brauchbare Gesamtzahl nur „Plattform-Update läuft“.
  func testSentenceForBlueWithoutTotal() {
    let blue = summary(livePulse(.green, update: (0, 0)))
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .updating, worst: ("Hetzner Prod", blue), language: "de"),
      "Hetzner Prod: Plattform-Update läuft")
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .updating, worst: ("Hetzner Prod", blue), language: "en"),
      "Hetzner Prod: Platform update in progress")
  }

  /// Wie heute: kein Cluster, alles grün, schlimmster Cluster mit Grund.
  func testSentenceAsToday() {
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .light(.grey), worst: nil, language: "de"),
      L10n.string("overview.noClusters", language: "de"))
    let green = summary(livePulse(.green))
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .light(.green), worst: ("Produktion", green), language: "de"), "Alles grün")
    let red = summary(livePulse(.red, ready: 5, total: 6))
    XCTAssertEqual(
      ClusterSummary.overviewSentence(display: .light(.red), worst: ("Produktion", red), language: "de"),
      "Produktion: 1 Node nicht bereit")
  }
}

// MARK: Gesamtlicht und Liste im Modell

extension AppModelTests {
  private func date(_ s: String) -> Date { ISO8601DateFormatter().date(from: s)! }

  private func add(_ model: AppModel, _ name: String) async throws -> UUID {
    try await addCluster(model, name: name, issuer: issuerA)
  }

  private func put(_ model: AppModel, _ id: UUID, _ p: Kubepulse_V1_Pulse, now: Date) {
    model.setState(.live(p, receivedAt: now), for: id)
  }

  func testOverallBlueAndGreenIsBlue() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await add(model, "Alpha"), b = try await add(model, "Beta")
    put(model, a, livePulse(.green, update: (3, 14)), now: now)
    put(model, b, livePulse(.green), now: now)
    XCTAssertEqual(model.overallDisplay(at: now), .updating)
  }

  /// Blau verdeckt keinen Cluster ohne Verbindung.
  func testOverallBlueDoesNotHideNoConnection() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await add(model, "Alpha"), b = try await add(model, "Beta")
    put(model, a, livePulse(.green, update: (3, 14)), now: now)
    model.setState(.noConnection, for: b)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.grey))
  }

  /// Blau verdeckt keine Probleme in einem anderen Cluster.
  func testOverallBlueDoesNotHideYellowElsewhere() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await add(model, "Alpha"), b = try await add(model, "Beta")
    put(model, a, livePulse(.green, update: (3, 14)), now: now)
    put(model, b, livePulse(.yellow), now: now)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.yellow))
  }

  /// Ein gelber Cluster mit Update ist blau, nicht gelb: allein ist das Gesamtlicht blau.
  func testOverallYellowWithUpdateIsBlue() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await add(model, "Alpha")
    put(model, a, livePulse(.yellow, update: (3, 14)), now: now)
    XCTAssertEqual(model.overallDisplay(at: now), .updating)
  }

  /// Ohne Update wie `overall(at:)`.
  func testOverallWithoutUpdateIsAsToday() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let a = try await add(model, "Alpha"), b = try await add(model, "Beta")
    put(model, a, livePulse(.green), now: now)
    put(model, b, livePulse(.red), now: now)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.red))
    put(model, b, livePulse(.green), now: now)
    XCTAssertEqual(model.overallDisplay(at: now), .light(.green))
  }

  /// Die Demo beginnt weiter mit Produktion rot.
  func testDemoStillStartsRed() {
    let now = Date()
    XCTAssertEqual(DemoScenario.makeModel(now: now).overallDisplay(at: now), .light(.red))
  }

  /// Zwei Cluster blau, einer schläft: Das Gesamtlicht ist blau (Schlafende zählen nicht mit).
  func testOverallTwoBlueAndOneSleepingIsBlue() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let now = date("2026-12-09T22:00:00Z")
    let model = makeModel(now: { now }, push: rig.env)
    let asleep = try await addCluster(model, name: "Schlaf", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let a = try await addCluster(model, name: "Alpha", push: false)
    let b = try await addCluster(model, name: "Beta", push: false)
    rig.relay.state = ClusterRelayState(sleep: .eveningsAndWeekends(tz: "UTC"), lastReport: date("2026-12-09T19:50:00Z"), signedOff: nil)
    await model.refreshRelayState(asleep, force: true)
    model.setState(.noConnection, for: asleep)
    put(model, a, livePulse(.green, update: (3, 14)), now: now)
    put(model, b, livePulse(.yellow, update: (1, 4)), now: now)
    XCTAssertTrue(model.isSleeping(asleep, now: now))
    XCTAssertEqual(model.overallDisplay(at: now), .updating)
  }

  /// Reihenfolge der Liste: rot, gelb, grau, blau, grün, schlafend. Die Namen laufen gegen die Reihenfolge
  /// (F bis A), damit nur die Schwere sortiert, nicht der Name.
  func testRowsOrderRedYellowGreyBlueGreenSleeping() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let now = date("2026-12-09T22:00:00Z")
    let model = makeModel(now: { now }, push: rig.env)
    let sleeping = try await addCluster(model, name: "A-schlaeft", push: true)
    await model.didReceiveAPNsToken(apnsToken)
    let green = try await addCluster(model, name: "B-gruen", push: false)
    let blue = try await addCluster(model, name: "C-blau", push: false)
    let grey = try await addCluster(model, name: "D-grau", push: false)
    let yellow = try await addCluster(model, name: "E-gelb", push: false)
    let red = try await addCluster(model, name: "F-rot", push: false)
    rig.relay.state = ClusterRelayState(sleep: .eveningsAndWeekends(tz: "UTC"), lastReport: date("2026-12-09T19:50:00Z"), signedOff: nil)
    await model.refreshRelayState(sleeping, force: true)
    model.setState(.noConnection, for: sleeping)
    model.setState(.noConnection, for: grey)
    put(model, green, livePulse(.green), now: now)
    put(model, blue, livePulse(.green, update: (3, 14)), now: now)
    put(model, yellow, livePulse(.yellow), now: now)
    put(model, red, livePulse(.red), now: now)
    XCTAssertTrue(model.isSleeping(sleeping, now: now))
    XCTAssertEqual(model.rows(now: now).map(\.id), [red, yellow, grey, blue, green, sleeping])
  }

  /// Gelb mit Update sortiert als blau (hinter Grau), nicht als gelb; Rot mit Update bleibt vorn.
  func testRowsPlaceYellowWithUpdateAsBlueAndRedWithUpdateAsRed() async throws {
    let now = Date()
    let model = makeModel(now: { now })
    let green = try await add(model, "B-gruen")
    let yellowBlue = try await add(model, "C-gelb-update")
    let redBlue = try await add(model, "D-rot-update")
    let grey = try await add(model, "E-grau")
    put(model, green, livePulse(.green), now: now)
    put(model, yellowBlue, livePulse(.yellow, update: (1, 4)), now: now)
    put(model, redBlue, livePulse(.red, update: (1, 4)), now: now)
    model.setState(.noConnection, for: grey)
    XCTAssertEqual(model.rows(now: now).map(\.id), [redBlue, grey, yellowBlue, green])
  }
}
