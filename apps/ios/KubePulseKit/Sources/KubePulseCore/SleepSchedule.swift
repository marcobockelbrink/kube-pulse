import Foundation

/// Zeitpunkt in der Woche, auf die Minute.
public struct WeekTime: Codable, Equatable, Sendable {
  /// 1 = Montag … 7 = Sonntag.
  public var day: Int
  /// "HH:MM", 00:00 bis 23:59.
  public var time: String

  public init(day: Int, time: String) {
    self.day = day
    self.time = time
  }

  /// Minuten seit Mitternacht; nil, wenn `time` nicht "HH:MM" ist.
  var minuteOfDay: Int? { SleepSchedule.minutes(time) }
  var isValid: Bool { (1...7).contains(day) && minuteOfDay != nil }
  var minuteOfWeek: Int { (day - 1) * 1440 + (minuteOfDay ?? 0) }
}

/// Wochenfenster; darf über Mitternacht und über das Wochenende laufen. Der Beginn gehört dazu, das Ende nicht.
public struct SleepWindow: Codable, Equatable, Sendable {
  public var from: WeekTime
  public var to: WeekTime

  public init(from: WeekTime, to: WeekTime) {
    self.from = from
    self.to = to
  }
}

/// Schlafzeit eines Clusters, wie sie der Relay speichert (`docs/relay.md`). Die Rechnung ist dieselbe wie im
/// Relay (`internal/pushproto/sleep.go`); die gemeinsamen Vektoren in `testdata/push/vectors.json` legen sie fest.
public struct SleepSchedule: Codable, Equatable, Sendable {
  public static let maxWindows = 14

  /// IANA-Name, z. B. "Europe/Berlin".
  public var tz: String
  public var windows: [SleepWindow]

  public init(tz: String, windows: [SleepWindow]) {
    self.tz = tz
    self.windows = windows
  }

  static func minutes(_ s: String) -> Int? {
    let u = Array(s.utf8)
    guard u.count == 5, u[2] == 58, [0, 1, 3, 4].allSatisfy({ (48...57).contains(u[$0]) }) else { return nil }
    let h = Int(u[0] - 48) * 10 + Int(u[1] - 48)
    let m = Int(u[3] - 48) * 10 + Int(u[4] - 48)
    return h <= 23 && m <= 59 ? h * 60 + m : nil
  }

  static func clock(_ minuteOfDay: Int) -> String { String(format: "%02d:%02d", minuteOfDay / 60, minuteOfDay % 60) }

  /// Die Zeitzone; "Local", leere und ungewöhnliche Namen sind keine.
  var zone: TimeZone? {
    let ok = tz.utf8.allSatisfy {
      (48...57).contains($0) || (65...90).contains($0) || (97...122).contains($0) || [47, 95, 45, 43].contains($0)
    }
    guard ok, !tz.isEmpty, tz != "Local", tz.utf8.count <= 64 else { return nil }
    return TimeZone(identifier: tz)
  }

  public var isValid: Bool {
    guard zone != nil, (1...Self.maxWindows).contains(windows.count) else { return false }
    return windows.allSatisfy { $0.from.isValid && $0.to.isValid && $0.from.minuteOfWeek != $0.to.minuteOfWeek }
  }

  /// Body für `PUT …/sleep/…` in fester Reihenfolge (die Unterschrift gilt über die Bytes).
  public func wireJSON() -> Data {
    func t(_ w: WeekTime) -> String { #"{"day":\#(w.day),"time":"\#(w.time)"}"# }
    let ws = windows.map { #"{"from":\#(t($0.from)),"to":\#(t($0.to))}"# }.joined(separator: ",")
    let zoneJSON = String(decoding: (try? JSONEncoder().encode(tz)) ?? Data(#""""#.utf8), as: UTF8.self)
    return Data(#"{"tz":\#(zoneJSON),"windows":[\#(ws)]}"#.utf8)
  }

  /// Zeitpunkt mit dieser Ortszeit. `naive` ist die Ortszeit, als wäre sie UTC. Zwei Sonderfälle der
  /// Zeitumstellung, wie im Relay: Gibt es die Uhrzeit nicht, rückt sie um die Länge der Lücke vor; gibt es sie
  /// zweimal, gilt das erste Vorkommen.
  static func wallTime(_ naive: Date, in zone: TimeZone) -> Date {
    let before = zone.secondsFromGMT(for: naive.addingTimeInterval(-86400))
    let after = zone.secondsFromGMT(for: naive.addingTimeInterval(86400))
    let a = naive.addingTimeInterval(-Double(before))
    let b = naive.addingTimeInterval(-Double(after))
    let aOK = zone.secondsFromGMT(for: a) == before
    let bOK = zone.secondsFromGMT(for: b) == after
    switch (aOK, bOK) {
    case (true, true): return min(a, b)
    case (true, false): return a
    case (false, true): return b
    case (false, false): return a  // übersprungene Stunde: mit der Zeit vor der Umstellung gerechnet
    }
  }

  /// Schlafenszeiten rund um `t` (zwei Wochen zurück, eine vor), aufsteigend; überlappende und anstoßende
  /// Fenster sind zusammengefasst.
  func spans(around t: Date) -> [(from: Date, to: Date)] {
    guard let zone else { return [] }
    var utc = Calendar(identifier: .gregorian)
    utc.timeZone = TimeZone(identifier: "UTC")!
    // Ortszeit von t, als wäre sie UTC; davon der Montag 00:00 der Woche.
    let local = t.addingTimeInterval(Double(zone.secondsFromGMT(for: t)))
    let midnight = utc.startOfDay(for: local)
    let weekday = (utc.component(.weekday, from: midnight) + 5) % 7  // Montag = 0
    let monday = midnight.addingTimeInterval(-Double(weekday) * 86400)
    func at(_ week: Int, _ w: WeekTime, _ extraDays: Int) -> Date {
      let minutes = (7 * week + w.day - 1 + extraDays) * 1440 + (w.minuteOfDay ?? 0)
      return Self.wallTime(monday.addingTimeInterval(Double(minutes) * 60), in: zone)
    }
    var all: [(from: Date, to: Date)] = []
    for w in windows where w.from.isValid && w.to.isValid && w.from.minuteOfWeek != w.to.minuteOfWeek {
      let wrap = w.to.minuteOfWeek < w.from.minuteOfWeek ? 7 : 0
      for week in -2...1 {
        let span = (from: at(week, w.from, 0), to: at(week, w.to, wrap))
        if span.to > span.from { all.append(span) }  // sonst von der Sommerzeit verschluckt
      }
    }
    all.sort { $0.from < $1.from }
    var merged: [(from: Date, to: Date)] = []
    for s in all {
      if let last = merged.last, s.from <= last.to {
        if s.to > last.to { merged[merged.count - 1].to = s.to }
      } else {
        merged.append(s)
      }
    }
    return merged
  }

  /// Liegt `t` in der Schlafzeit, das Ende der zusammenhängenden Schlafenszeit (die Weckzeit); sonst nil.
  public func asleep(at t: Date) -> Date? {
    spans(around: t).first { $0.from <= t && t < $0.to }?.to
  }

  /// Die jüngste Weckzeit, die nicht nach `t` liegt.
  public func prevWake(at t: Date) -> Date? {
    spans(around: t).last { $0.to <= t }?.to
  }
}

// MARK: - Vorlagen

extension SleepSchedule {
  /// Mo–Do 20:00 bis 07:00 und Fr 20:00 bis Mo 07:00.
  public static func eveningsAndWeekends(tz: String) -> SleepSchedule {
    custom(sleepAt: "20:00", wakeAt: "07:00", allWeekend: true, tz: tz)
  }

  /// Fr 20:00 bis Mo 07:00.
  public static func weekendsOnly(tz: String) -> SleepSchedule {
    SleepSchedule(tz: tz, windows: [SleepWindow(from: WeekTime(day: 5, time: "20:00"), to: WeekTime(day: 1, time: "07:00"))])
  }

  /// Jede Nacht von `sleepAt` bis `wakeAt`; mit `allWeekend` von der Nacht nach Freitag durchgehend bis Montag.
  /// Liegt `sleepAt` nach Mitternacht (vor `wakeAt`), beginnt die Nacht nach einem Tag am Folgetag.
  public static func custom(sleepAt: String, wakeAt: String, allWeekend: Bool, tz: String) -> SleepSchedule {
    let sameDay = (minutes(sleepAt) ?? 0) < (minutes(wakeAt) ?? 0)
    func next(_ d: Int) -> Int { d % 7 + 1 }
    func night(after d: Int) -> SleepWindow {
      SleepWindow(from: WeekTime(day: sameDay ? next(d) : d, time: sleepAt), to: WeekTime(day: next(d), time: wakeAt))
    }
    var windows = (1...(allWeekend ? 4 : 7)).map(night)
    if allWeekend {
      windows.append(SleepWindow(from: night(after: 5).from, to: WeekTime(day: 1, time: wakeAt)))
    }
    return SleepSchedule(tz: tz, windows: windows)
  }
}

/// Die Vorlage, der eine Schlafzeit entspricht (für die Auswahl in der App).
public enum SleepTemplate: Equatable, Sendable {
  case never, eveningsAndWeekends, weekendsOnly
  case custom(sleepAt: String, wakeAt: String, allWeekend: Bool)
  /// Auf einem anderen Gerät gesetzt und hier nicht abbildbar.
  case foreign

  public init(of s: SleepSchedule?) {
    guard let s else {
      self = .never
      return
    }
    if s.windows == SleepSchedule.weekendsOnly(tz: s.tz).windows {
      self = .weekendsOnly
    } else if s.windows == SleepSchedule.eveningsAndWeekends(tz: s.tz).windows {
      self = .eveningsAndWeekends
    } else if let first = s.windows.first, let flag = [false, true].first(where: {
      SleepSchedule.custom(sleepAt: first.from.time, wakeAt: first.to.time, allWeekend: $0, tz: s.tz).windows == s.windows
    }) {
      self = .custom(sleepAt: first.from.time, wakeAt: first.to.time, allWeekend: flag)
    } else {
      self = .foreign
    }
  }

  /// Die Schlafzeit dieser Vorlage; nil für „Nie“ und für eine fremde.
  public func schedule(tz: String) -> SleepSchedule? {
    switch self {
    case .never, .foreign: nil
    case .eveningsAndWeekends: .eveningsAndWeekends(tz: tz)
    case .weekendsOnly: .weekendsOnly(tz: tz)
    case .custom(let sleepAt, let wakeAt, let allWeekend): .custom(sleepAt: sleepAt, wakeAt: wakeAt, allWeekend: allWeekend, tz: tz)
    }
  }
}

// MARK: - Stand beim Relay

/// Antwort von `GET /v1/clusters/{cluster_id}/state/{device_id}`; die App hält die letzte je Cluster vor.
public struct ClusterRelayState: Codable, Equatable, Sendable {
  public var sleep: SleepSchedule?
  public var lastReport: Date
  public var signedOff: Date?
  /// Ampelfarbe laut Relay; `nil` ohne aktuelle Meldung, nach der Abmeldung und bei einem älteren Relay.
  public var status: Light?
  /// Ein Plattform-Update läuft; ohne das Feld (älterer Relay oder Agent) falsch.
  public var updating: Bool

  public init(sleep: SleepSchedule?, lastReport: Date, signedOff: Date?, status: Light? = nil, updating: Bool = false) {
    self.status = status
    self.updating = updating
    self.sleep = sleep
    self.lastReport = lastReport
    self.signedOff = signedOff
  }

  /// Ablagen älterer App-Versionen kennen `updating` nicht.
  public init(from decoder: any Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    sleep = try c.decodeIfPresent(SleepSchedule.self, forKey: .sleep)
    lastReport = try c.decode(Date.self, forKey: .lastReport)
    signedOff = try c.decodeIfPresent(Date.self, forKey: .signedOff)
    status = try c.decodeIfPresent(Light.self, forKey: .status)
    updating = try c.decodeIfPresent(Bool.self, forKey: .updating) ?? false
  }

  /// Liest die Antwort des Relays. Unbekannte Felder werden übergangen, eine ungültige Schlafzeit zählt als
  /// keine; ohne lesbare letzte Meldung nil.
  public init?(json: Data) {
    guard let o = (try? JSONSerialization.jsonObject(with: json)) as? [String: Any],
      let last = (o["last_report"] as? String).flatMap(Self.date)
    else { return nil }
    lastReport = last
    signedOff = (o["signed_off"] as? String).flatMap(Self.date)
    status = switch o["status"] as? String {
    case "green": .green
    case "yellow": .yellow
    case "red": .red
    default: nil
    }
    // Nur ein echtes `true`, nicht 1 (wie Android).
    updating = (o["updating"] as? NSNumber) === kCFBooleanTrue
    if let s = o["sleep"], JSONSerialization.isValidJSONObject(s), let d = try? JSONSerialization.data(withJSONObject: s),
      let sched = try? JSONDecoder().decode(SleepSchedule.self, from: d), sched.isValid
    {
      sleep = sched
    } else {
      sleep = nil
    }
  }

  private static func date(_ s: String) -> Date? { ISO8601DateFormatter().date(from: s) }

  /// Zeiten des Relays in die Uhr des Telefons umgerechnet: `server` ist die Uhr des Relays zum Zeitpunkt `phone`.
  /// Der Relay nimmt bis zu 5 min Abweichung hin; ohne Umrechnung sähe eine frische Meldung alt oder künftig aus.
  /// Bis 2 s bleibt es beim Alten (der Zeitstempel ist auf Sekunden gerundet).
  package func inPhoneTime(server: Date?, phone: Date) -> ClusterRelayState {
    guard let server else { return self }
    let ahead = phone.timeIntervalSince(server)
    guard abs(ahead) > 2 else { return self }
    var out = self
    out.lastReport = lastReport.addingTimeInterval(ahead)
    out.signedOff = signedOff?.addingTimeInterval(ahead)
    return out
  }
}

/// Was die App über einen Cluster ohne Verbindung sagen kann, statt nur „Keine Verbindung“.
public enum SilenceInfo: Equatable, Sendable {
  /// Schwelle wie beim Relay: so lange ohne Meldung gilt als nicht erreichbar.
  public static let threshold: TimeInterval = 20 * 60

  case sleeping(until: Date)
  case signedOff(since: Date)
  case unreachable(since: Date)
  /// Schlafzeit vorbei, keine Meldung seit der Weckzeit.
  case overslept(since: Date)

  public init?(state: ClusterRelayState?, now: Date) {
    guard let state else { return nil }
    let off = state.signedOff.flatMap { $0 >= state.lastReport ? $0 : nil }
    let lastSeen = off ?? state.lastReport
    let silent = now.timeIntervalSince(state.lastReport) >= Self.threshold
    // „Schläft“ nur, wenn er sich abgemeldet hat oder schon still ist: Wer in der Schlafzeit gerade noch
    // gemeldet hat, ist wach, und nur das Telefon erreicht ihn nicht.
    if let until = state.sleep?.asleep(at: now), off != nil || silent {
      self = .sleeping(until: until)
    } else if let wake = state.sleep?.prevWake(at: now), wake > lastSeen, now.timeIntervalSince(wake) >= Self.threshold {
      self = .overslept(since: wake)
    } else if let off {
      self = .signedOff(since: off)
    } else if silent {
      self = .unreachable(since: state.lastReport)
    } else {
      return nil
    }
  }
}
