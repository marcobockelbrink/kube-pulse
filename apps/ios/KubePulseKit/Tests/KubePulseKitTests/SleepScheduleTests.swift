import Foundation
import Testing
@testable import KubePulseKit

/// Gemeinsame Schlafzeit-Vektoren (`testdata/push/vectors.json`), dieselben wie für Go und Android.
private struct SleepVectors: Decodable {
  struct Case: Decodable { let at: String; let asleep: Bool; let until: String? }
  struct Group: Decodable { let schedule: SleepSchedule; let cases: [Case] }
  let sleep, sleep_dst: Group

  static func load() throws -> SleepVectors {
    var url = URL(fileURLWithPath: #filePath)
    for _ in 0..<6 { url.deleteLastPathComponent() }
    url.appendPathComponent("testdata/push/vectors.json")
    return try JSONDecoder().decode(SleepVectors.self, from: Data(contentsOf: url))
  }
}

private func utc(_ s: String) -> Date { ISO8601DateFormatter().date(from: s)! }

private func wt(_ day: Int, _ time: String) -> WeekTime { WeekTime(day: day, time: time) }
private func win(_ a: WeekTime, _ b: WeekTime) -> SleepWindow { SleepWindow(from: a, to: b) }

@Suite struct SleepScheduleTests {
  @Test func sharedVectors() throws {
    let v = try SleepVectors.load()
    for (name, g) in [("sleep", v.sleep), ("sleep_dst", v.sleep_dst)] {
      #expect(g.schedule.isValid, "\(name)")
      for c in g.cases {
        let until = g.schedule.asleep(at: utc(c.at))
        #expect((until != nil) == c.asleep, "\(name) \(c.at)")
        #expect(until == c.until.map(utc), "\(name) \(c.at)")
      }
    }
  }

  @Test func prevWakeIsTheLatestEndNotAfterNow() throws {
    let s = try SleepVectors.load().sleep.schedule
    #expect(s.prevWake(at: utc("2026-12-16T06:00:00Z")) == utc("2026-12-16T06:00:00Z"))
    #expect(s.prevWake(at: utc("2026-12-16T12:00:00Z")) == utc("2026-12-16T06:00:00Z"))
    #expect(s.prevWake(at: utc("2026-12-20T12:00:00Z")) == utc("2026-12-18T06:00:00Z"))
  }

  @Test func validation() {
    let ok = win(wt(5, "20:00"), wt(1, "07:00"))
    #expect(SleepSchedule(tz: "Europe/Berlin", windows: [ok]).isValid)
    #expect(!SleepSchedule(tz: "Europe/Berlin", windows: []).isValid)
    #expect(!SleepSchedule(tz: "Europe/Berlin", windows: Array(repeating: ok, count: 15)).isValid)
    #expect(!SleepSchedule(tz: "Europe/Berlin", windows: [win(wt(1, "07:00"), wt(1, "07:00"))]).isValid)
    for bad in [wt(0, "07:00"), wt(8, "07:00"), wt(1, "24:00"), wt(1, "7:00"), wt(1, "07:60"), wt(1, "0७:00")] {
      #expect(!SleepSchedule(tz: "Europe/Berlin", windows: [win(bad, wt(2, "08:00"))]).isValid, "\(bad)")
    }
    for tz in ["", "Local", "Mars/Olympus", "Europe/Berlin; x", String(repeating: "a", count: 65)] {
      #expect(!SleepSchedule(tz: tz, windows: [ok]).isValid, "\(tz)")
    }
  }

  @Test func jsonMatchesTheRelay() throws {
    let s = SleepSchedule(tz: "UTC", windows: [win(wt(5, "20:00"), wt(1, "07:00"))])
    let json = String(decoding: s.wireJSON(), as: UTF8.self)
    #expect(json == #"{"tz":"UTC","windows":[{"from":{"day":5,"time":"20:00"},"to":{"day":1,"time":"07:00"}}]}"#)
    #expect(try JSONDecoder().decode(SleepSchedule.self, from: Data(json.utf8)) == s)
  }

  @Test func templates() {
    let weekend = SleepSchedule.weekendsOnly(tz: "Europe/Berlin")
    #expect(weekend.windows == [win(wt(5, "20:00"), wt(1, "07:00"))])
    let evenings = SleepSchedule.eveningsAndWeekends(tz: "Europe/Berlin")
    #expect(evenings.windows == [
      win(wt(1, "20:00"), wt(2, "07:00")), win(wt(2, "20:00"), wt(3, "07:00")), win(wt(3, "20:00"), wt(4, "07:00")),
      win(wt(4, "20:00"), wt(5, "07:00")), win(wt(5, "20:00"), wt(1, "07:00")),
    ])
    #expect(SleepTemplate(of: nil) == .never)
    #expect(SleepTemplate(of: weekend) == .weekendsOnly)
    #expect(SleepTemplate(of: evenings) == .eveningsAndWeekends)
    let nightly = SleepSchedule.custom(sleepAt: "22:30", wakeAt: "06:15", allWeekend: false, tz: "UTC")
    #expect(nightly.windows.count == 7 && nightly.isValid)
    #expect(SleepTemplate(of: nightly) == .custom(sleepAt: "22:30", wakeAt: "06:15", allWeekend: false))
    let workdays = SleepSchedule.custom(sleepAt: "22:30", wakeAt: "06:15", allWeekend: true, tz: "UTC")
    #expect(SleepTemplate(of: workdays) == .custom(sleepAt: "22:30", wakeAt: "06:15", allWeekend: true))
    // Einschlafen nach Mitternacht: Die Nacht nach Freitag beginnt am Samstag.
    let late = SleepSchedule.custom(sleepAt: "01:00", wakeAt: "07:00", allWeekend: true, tz: "UTC")
    #expect(late.windows.last == win(wt(6, "01:00"), wt(1, "07:00")) && late.isValid)
    #expect(SleepTemplate(of: late) == .custom(sleepAt: "01:00", wakeAt: "07:00", allWeekend: true))
    // Auf einem anderen Gerät gesetzt, hier nicht abbildbar.
    let foreign = SleepSchedule(tz: "UTC", windows: [win(wt(1, "20:00"), wt(2, "07:00")), win(wt(3, "21:00"), wt(4, "05:00"))])
    #expect(SleepTemplate(of: foreign) == .foreign)
  }

  @Test func relayStateDecoding() throws {
    let full = #"{"sleep":{"tz":"UTC","windows":[{"from":{"day":5,"time":"20:00"},"to":{"day":1,"time":"07:00"}}]},"last_report":"2026-12-09T10:00:00Z","signed_off":"2026-12-09T10:01:00Z","future":1}"#
    let st = try #require(ClusterRelayState(json: Data(full.utf8)))
    #expect(st.lastReport == utc("2026-12-09T10:00:00Z") && st.signedOff == utc("2026-12-09T10:01:00Z"))
    #expect(st.sleep?.windows.count == 1)
    // Kaputte Schlafzeit zählt als keine, der Rest bleibt lesbar.
    let broken = #"{"sleep":{"tz":"Mars/Olympus","windows":[]},"last_report":"2026-12-09T10:00:00Z"}"#
    let b = try #require(ClusterRelayState(json: Data(broken.utf8)))
    #expect(b.sleep == nil && b.signedOff == nil)
    #expect(ClusterRelayState(json: Data(#"{"last_report":"gestern"}"#.utf8)) == nil)
    #expect(ClusterRelayState(json: Data("[]".utf8)) == nil)
    // Vorhalten: was die App speichert, liest sie wieder.
    #expect(try JSONDecoder().decode(ClusterRelayState.self, from: JSONEncoder().encode(st)) == st)
  }

  /// Uhr der Fälle: Mittwoch, 09.12.2026, 12:00 UTC; Schlafzeit abends und am Wochenende (UTC).
  @Test func silenceInfoFollowsTheBehaviourTable() {
    let sched = SleepSchedule.eveningsAndWeekends(tz: "UTC")
    func state(_ last: String, off: String? = nil, sleep: SleepSchedule? = sched) -> ClusterRelayState {
      ClusterRelayState(sleep: sleep, lastReport: utc(last), signedOff: off.map(utc))
    }
    let noon = utc("2026-12-09T12:00:00Z")
    let night = utc("2026-12-09T22:00:00Z")
    let wake = utc("2026-12-10T07:00:00Z")
    // Abmeldung oder Stille in der Schlafzeit: schläft.
    #expect(SilenceInfo(state: state("2026-12-09T20:00:00Z", off: "2026-12-09T20:01:00Z"), now: night) == .sleeping(until: wake))
    #expect(SilenceInfo(state: state("2026-12-09T19:50:00Z"), now: night) == .sleeping(until: wake))
    // Gerade noch gemeldet (wach in der Schlafzeit) und nur das Telefon erreicht ihn nicht: kein „schläft“.
    #expect(SilenceInfo(state: state("2026-12-09T21:59:00Z"), now: night) == nil)
    // Abmeldung außerhalb: sofort „abgemeldet seit“.
    #expect(SilenceInfo(state: state("2026-12-09T11:50:00Z", off: "2026-12-09T11:55:00Z"), now: noon) == .signedOff(since: utc("2026-12-09T11:55:00Z")))
    // Stille außerhalb: erst nach 20 Minuten.
    #expect(SilenceInfo(state: state("2026-12-09T11:45:00Z"), now: noon) == nil)
    #expect(SilenceInfo(state: state("2026-12-09T11:40:00Z"), now: noon) == .unreachable(since: utc("2026-12-09T11:40:00Z")))
    // Schlafzeit vorbei, keine Meldung: nach 20 Minuten „sollte wach sein“.
    let slept = state("2026-12-09T19:50:00Z", off: "2026-12-09T20:01:00Z")
    #expect(SilenceInfo(state: slept, now: utc("2026-12-10T07:10:00Z")) == .signedOff(since: utc("2026-12-09T20:01:00Z")))
    #expect(SilenceInfo(state: slept, now: utc("2026-12-10T07:20:00Z")) == .overslept(since: wake))
    // Nach der Weckzeit gemeldet und wieder verstummt: nicht erreichbar, nicht „sollte wach sein“.
    #expect(SilenceInfo(state: state("2026-12-10T07:05:00Z"), now: utc("2026-12-10T08:00:00Z")) == .unreachable(since: utc("2026-12-10T07:05:00Z")))
    // Eine Meldung nach der Abmeldung hebt sie auf.
    #expect(SilenceInfo(state: state("2026-12-09T11:58:00Z", off: "2026-12-09T11:55:00Z"), now: noon) == nil)
    // Ohne Schlafzeit.
    #expect(SilenceInfo(state: state("2026-12-09T19:50:00Z", sleep: nil), now: night) == .unreachable(since: utc("2026-12-09T19:50:00Z")))
    #expect(SilenceInfo(state: nil, now: noon) == nil)
  }
}
