import Foundation
import Testing

@testable import KubePulseKit

/// Was ein Widget zeigt (abgesprochen am 23.12.2026).
struct WidgetStatusTests {
  let now = Date(timeIntervalSince1970: 1_766_500_000)
  func ago(_ minutes: Double) -> Date { now.addingTimeInterval(-minutes * 60) }

  func cluster(
    _ name: String, app: (WidgetLight, Date)? = nil, relay: (ClusterRelayState, Date)? = nil, id: UUID = UUID()
  ) -> WidgetCluster {
    WidgetCluster(
      id: id, name: name, app: app.map { WidgetReading(light: $0.0, at: $0.1) },
      relay: relay.map { WidgetRelayReading(state: $0.0, at: $0.1) })
  }

  func relay(_ s: Light?, report: Double, signedOff: Date? = nil, sleep: SleepSchedule? = nil) -> ClusterRelayState {
    ClusterRelayState(sleep: sleep, lastReport: ago(report), signedOff: signedOff, status: s)
  }

  /// Schläft rund um die Uhr (Mo 00:00 bis Mo 00:00 gibt es nicht; also zwei Fenster).
  var always: SleepSchedule {
    SleepSchedule(tz: "UTC", windows: [
      SleepWindow(from: WeekTime(day: 1, time: "00:00"), to: WeekTime(day: 7, time: "23:59")),
    ])
  }

  @Test func newerReadingWins() {
    let c = cluster("a", app: (.green, ago(10)), relay: (relay(.red, report: 2), ago(1)))
    #expect(c.status(at: now) == WidgetStatus(light: .red, at: ago(1)))
    let d = cluster("a", app: (.yellow, ago(1)), relay: (relay(.green, report: 12), ago(10)))
    #expect(d.status(at: now) == WidgetStatus(light: .yellow, at: ago(1)))
  }

  @Test func oldReadingTurnsGreyNeverStaysGreen() {
    let c = cluster("a", app: (.green, ago(59)))
    #expect(c.status(at: now).light == .green)
    #expect(c.status(at: now.addingTimeInterval(61)).light == .stale)
    #expect(c.status(at: now.addingTimeInterval(61)).at == ago(59))
    #expect(cluster("a").status(at: now) == WidgetStatus(light: .stale, at: nil))
  }

  /// Uhr zurückgestellt: Ein Stand aus der Zukunft gilt nicht als frisch.
  @Test func readingFromTheFutureIsStale() {
    #expect(cluster("a", app: (.green, now.addingTimeInterval(60))).status(at: now).light == .stale)
  }

  /// Relay ohne Farbe (älter oder eben neu gestartet), Cluster nicht still: Es gilt, was die App sah.
  @Test func relayWithoutStatusKeepsAppReading() {
    let c = cluster("a", app: (.yellow, ago(10)), relay: (relay(nil, report: 3), ago(1)))
    #expect(c.status(at: now) == WidgetStatus(light: .yellow, at: ago(10)))
  }

  @Test func silentClusterIsUnreachable() {
    let c = cluster("a", app: (.green, ago(30)), relay: (relay(nil, report: 31), ago(1)))
    #expect(c.status(at: now).light == .unreachable)
    let off = cluster("a", app: (.green, ago(30)), relay: (relay(nil, report: 31, signedOff: ago(5)), ago(1)))
    #expect(off.status(at: now).light == .unreachable)
  }

  /// Nur das Widget wurde lange nicht aktualisiert: „veraltet“, nie „nicht erreichbar“.
  @Test func staleWidgetNeverClaimsUnreachable() {
    let c = cluster("a", relay: (relay(.green, report: 95), ago(90)))
    #expect(c.status(at: now).light == .stale)
  }

  @Test func plannedSleepIsCalm() {
    let c = cluster("a", app: (.green, ago(300)), relay: (relay(nil, report: 200, signedOff: ago(200), sleep: always), ago(90)))
    #expect(c.status(at: now).light == .sleeping)
  }

  @Test func worstFirstThenName() {
    let all = [
      cluster("grün", app: (.green, now)), cluster("b-rot", app: (.red, now)), cluster("gelb", app: (.yellow, now)),
      cluster("a-rot", app: (.red, now)), cluster("alt"), cluster("blau", app: (.updating, now)),
    ]
    #expect(WidgetBoard(all, chosen: nil, at: now).rows.map(\.name) == ["a-rot", "b-rot", "gelb", "alt", "blau", "grün"])
    #expect(WidgetBoard(all, chosen: nil, at: now).worst == .red)
  }

  @Test func onlyChosenClusters() {
    let a = cluster("a", app: (.green, now)), b = cluster("b", app: (.red, now))
    let board = WidgetBoard([a, b], chosen: [a.id], at: now)
    #expect(board.rows.map(\.name) == ["a"])
    #expect(board.worst == .green)
    // Gewählter Cluster entfernt: nichts anderes unterschieben.
    #expect(WidgetBoard([b], chosen: [a.id], at: now).rows.isEmpty)
    #expect(WidgetBoard([b], chosen: [a.id], at: now).worst == nil)
  }

  @Test func sleepingDoesNotCountForWorst() {
    let s = cluster("s", relay: (relay(nil, report: 200, signedOff: ago(200), sleep: always), ago(1)))
    #expect(WidgetBoard([s, cluster("g", app: (.green, now))], chosen: nil, at: now).worst == .green)
    #expect(WidgetBoard([s], chosen: nil, at: now).worst == .sleeping)
  }

  @Test func moreThanFit() {
    let board = WidgetBoard((1...7).map { cluster("c\($0)", app: (.green, now)) }, chosen: nil, at: now)
    #expect(board.fitting(4).rows.count == 3)
    #expect(board.fitting(4).more == 4)
    #expect(board.fitting(7).rows.count == 7)
    #expect(board.fitting(7).more == 0)
  }

  /// „Stand“ des Widgets ist der älteste gezeigte, nicht der neueste.
  @Test func standIsTheOldestShown() {
    let board = WidgetBoard([cluster("a", app: (.green, ago(3))), cluster("b", app: (.green, ago(40)))], chosen: nil, at: now)
    #expect(board.stand == ago(40))
    // Ein veralteter Cluster sagt das selbst und macht die anderen nicht älter.
    let mixed = WidgetBoard([cluster("a", app: (.green, ago(3))), cluster("b", app: (.green, ago(90)))], chosen: nil, at: now)
    #expect(mixed.stand == ago(3))
  }

  /// Das Widget wird von selbst grau: Der Zeitplan enthält den Moment, in dem der Stand veraltet (volle Minuten).
  @Test func changesWhenReadingsExpire() {
    let c = cluster("a", app: (.green, ago(40)))
    let at = WidgetBoard.changes([c], after: now)
    #expect(at.count == 1)
    #expect(c.status(at: at[0].addingTimeInterval(-61)).light == .green)
    #expect(c.status(at: at[0]).light == .stale)
  }

  /// Auch bei vielen Clustern mit zwei Quellen bleibt am Ende des Zeitplans kein Grün stehen.
  @Test func everyClusterTurnsGreyWithoutReload() {
    let many = (0..<30).map { i in
      cluster("c\(i)", app: (.green, ago(Double(i))), relay: (relay(.green, report: Double(i) / 2), ago(0)))
    }
    let last = WidgetBoard.changes(many, after: now).last!
    #expect(many.allSatisfy { $0.status(at: last).light == .stale })
  }

  /// Der Relay kennt eine Farbe von 13:50, die App sah um 14:00 direkt Rot: Rot gilt, auch wenn später gelesen wurde.
  @Test func appBeatsAnOlderReport() {
    let c = cluster("a", app: (.red, ago(5)), relay: (relay(.green, report: 15), ago(0)))
    #expect(c.status(at: now) == WidgetStatus(light: .red, at: ago(5)))
  }

  /// Zwei Agenten: Der eine meldete Rot, die App ist mit dem anderen verbunden und sieht Grün. Das Schlimmere gilt,
  /// solange der Relay es nach der App noch so nannte.
  @Test func worseReplicaIsNotHiddenByTheApp() {
    let c = cluster("a", app: (.green, ago(5)), relay: (relay(.red, report: 6), ago(0)))
    #expect(c.status(at: now) == WidgetStatus(light: .red, at: ago(0)))
    // Läuft das Rot ab, wird es grau, nicht wieder das ältere Grün der App (die Ablesung der App ist dann 51 min alt).
    let late = cluster("a", app: (.green, ago(5)), relay: (relay(.red, report: 15), ago(4)))
    #expect(late.status(at: now.addingTimeInterval(46 * 60)).light == .stale)
    // Uhr zurückgestellt: Eine Relay-Ablesung aus der Zukunft verdeckt keine frische der App.
    let future = cluster("a", app: (.green, ago(1)), relay: (relay(.red, report: 6), now.addingTimeInterval(600)))
    #expect(future.status(at: now).light == .green)
    // Die App sah den Cluster nach der Relay-Ablesung: inzwischen erholt.
    let healed = cluster("a", app: (.green, ago(1)), relay: (relay(.red, report: 9), ago(8)))
    #expect(healed.status(at: now).light == .green)
    // Blau verdeckt Gelb (wie in der App), nie Rot.
    #expect(cluster("a", app: (.updating, ago(5)), relay: (relay(.yellow, report: 6), ago(0))).status(at: now).light == .updating)
    #expect(cluster("a", app: (.updating, ago(5)), relay: (relay(.red, report: 6), ago(0))).status(at: now).light == .red)
  }

  /// Eine Stunde ab der letzten Meldung, nicht ab dem Lesen: Ein ausgefallener Cluster bleibt nie länger grün.
  @Test func colorExpiresOneHourAfterTheReport() {
    let c = cluster("a", relay: (relay(.green, report: 19), ago(0)))
    #expect(c.status(at: now.addingTimeInterval(40 * 60)).light == .green)
    #expect(c.status(at: now.addingTimeInterval(42 * 60)).light == .stale)
  }

  /// Uhr zurückgestellt: Eine Ablesung aus der Zukunft verdeckt kein frisches Rot.
  @Test func futureAppReadingDoesNotHideRelay() {
    let c = cluster("a", app: (.green, now.addingTimeInterval(7200)), relay: (relay(.red, report: 1), ago(0)))
    #expect(c.status(at: now).light == .red)
  }

  /// Nach der Weckzeit hat der Cluster 20 min (wie beim Relay), danach ist der Stand alt, nicht „nicht erreichbar“.
  @Test func wakeUpHasGrace() {
    // 1_766_500_000 ist Dienstag, 14:26:40 UTC. Schlaf bis 14:30, gelesen um 14:26.
    let until = SleepSchedule(tz: "UTC", windows: [SleepWindow(from: WeekTime(day: 1, time: "20:00"), to: WeekTime(day: 2, time: "14:30"))])
    let before = cluster("a", relay: (relay(nil, report: 600, signedOff: ago(600), sleep: until), now))
    #expect(before.status(at: now.addingTimeInterval(20 * 60)).light == .sleeping)
    #expect(before.status(at: now.addingTimeInterval(25 * 60)).light == .stale)
    // Gelesen nach dem Wecken (14:20), der Cluster startet noch.
    let woke = SleepSchedule(tz: "UTC", windows: [SleepWindow(from: WeekTime(day: 1, time: "20:00"), to: WeekTime(day: 2, time: "14:20"))])
    let after = cluster("a", relay: (relay(nil, report: 600, signedOff: ago(600), sleep: woke), now))
    #expect(after.status(at: now).light == .sleeping)
    #expect(after.status(at: now.addingTimeInterval(15 * 60)).light == .stale)
  }

  /// Der Cluster lief die Nacht durch und meldet sich noch: Er schläft nicht, es gilt die Ablesung der App.
  @Test func awakeClusterAfterWakeTimeIsNotSleeping() {
    let woke = SleepSchedule(tz: "UTC", windows: [SleepWindow(from: WeekTime(day: 1, time: "20:00"), to: WeekTime(day: 2, time: "14:20"))])
    let c = cluster("a", app: (.red, ago(3)), relay: (relay(nil, report: 12, sleep: woke), now))
    #expect(c.status(at: now).light == .red)
  }

  /// Telefon 10 s nach bzw. 2 min vor: Die Zeiten des Relays zählen in Telefonzeit.
  @Test func relayTimesAreConvertedToThePhoneClock() {
    let raw = ClusterRelayState(sleep: nil, lastReport: now.addingTimeInterval(8), signedOff: nil, status: .red)
    let slow = raw.inPhoneTime(server: now.addingTimeInterval(10), phone: now)
    #expect(cluster("a", relay: (slow, now)).status(at: now).light == .red)
    // App sah 60 s vor der Meldung Grün, gestempelt mit der vorgehenden Uhr.
    let real = now.addingTimeInterval(-120)
    let red = ClusterRelayState(sleep: nil, lastReport: real.addingTimeInterval(-10), signedOff: nil, status: .red)
    let c = cluster("a", app: (.green, now.addingTimeInterval(-70)), relay: (red.inPhoneTime(server: real, phone: now), now))
    #expect(c.status(at: now).light == .red)
    #expect(raw.inPhoneTime(server: nil, phone: now) == raw)
    #expect(raw.inPhoneTime(server: now.addingTimeInterval(1), phone: now) == raw)
  }

  @Test func relayStatusIsParsed() {
    func s(_ v: String) -> Light? {
      ClusterRelayState(json: Data(#"{"last_report":"2026-12-09T10:00:00Z","status":\#(v)}"#.utf8))?.status
    }
    #expect(s(#""red""#) == .red)
    #expect(s(#""purple""#) == nil)
    #expect(s("3") == nil)
  }
}
