import Foundation

// Was die Widgets zeigen. Zwei Quellen je Cluster: was die App zuletzt selbst sah und was der Relay zuletzt
// meldete; die jüngere gilt. Android rechnet gleich (`core/widget/WidgetStatus.kt`).

/// Anzeigezustand eines Clusters im Widget.
public enum WidgetLight: String, Codable, Equatable, Sendable, CaseIterable {
  case sleeping, green, updating
  /// Stand unbekannt oder zu alt.
  case stale
  /// Der Cluster meldet sich laut Relay nicht mehr (still oder abgemeldet).
  case unreachable
  case yellow, red

  /// Schwere: schläft < grün < blau < grau < gelb < rot (wie die Übersicht); beide Grau gleich.
  public var rank: Int {
    switch self {
    case .sleeping: -1
    case .green: 0
    case .updating: 1
    case .stale, .unreachable: 2
    case .yellow: 3
    case .red: 4
    }
  }

  public init(_ l: Light) {
    switch l {
    case .green: self = .green
    case .yellow: self = .yellow
    case .red: self = .red
    case .grey: self = .stale
    }
  }
}

/// Eine Ablesung der App (Empfangszeit des Pulses).
public struct WidgetReading: Codable, Equatable, Sendable {
  public var light: WidgetLight
  public var at: Date
  public init(light: WidgetLight, at: Date) {
    self.light = light
    self.at = at
  }
}

/// Eine Antwort des Relays und wann sie gelesen wurde.
public struct WidgetRelayReading: Codable, Equatable, Sendable {
  public var state: ClusterRelayState
  public var at: Date
  public init(state: ClusterRelayState, at: Date) {
    self.state = state
    self.at = at
  }

  /// Farbe laut Relay. Läuft ein Plattform-Update, erscheinen Grün und Gelb wie am Handy als Blau; Rot geht vor.
  public var light: WidgetLight? {
    guard let s = state.status else { return nil }
    return state.updating && (s == .green || s == .yellow) ? .updating : WidgetLight(s)
  }

  /// Nach einem Neustart kennt der Relay die Farbe erst wieder mit der nächsten Meldung (bis 15 min). Fehlt sie bei
  /// unveränderter letzter Meldung und ist der Cluster nicht still, gilt die bisher gelesene weiter (samt laufendem
  /// Update): Aus Rot würde sonst wieder ein älteres Grün der App.
  public func keepingColor(of old: WidgetRelayReading?) -> WidgetRelayReading {
    guard state.status == nil, let old, let color = old.state.status, SilenceInfo(state: state, now: at) == nil,
      abs(state.lastReport.timeIntervalSince(old.state.lastReport)) <= clockSkewToleranceSeconds
    else { return self }
    var kept = self
    kept.state.status = color
    kept.state.updating = old.state.updating
    return kept
  }
}

public struct WidgetStatus: Equatable, Sendable {
  public let light: WidgetLight
  /// Von wann der Stand ist; `nil`, wenn es nie einen gab.
  public let at: Date?
  public init(light: WidgetLight, at: Date?) {
    self.light = light
    self.at = at
  }
}

public struct WidgetCluster: Equatable, Sendable, Identifiable {
  /// So lange gilt ein Stand. Das System lädt Widgets nur alle 20 bis 60 min neu; danach wird es grau.
  public static let validFor: TimeInterval = 3600

  public let id: UUID
  public let name: String
  public let app: WidgetReading?
  public let relay: WidgetRelayReading?

  public init(id: UUID, name: String, app: WidgetReading?, relay: WidgetRelayReading?) {
    self.id = id
    self.name = name
    self.app = app
    self.relay = relay
  }

  static func isFresh(_ at: Date, _ now: Date) -> Bool {
    let age = now.timeIntervalSince(at)
    return age >= -clockSkewToleranceSeconds && age <= validFor
  }

  /// Der Relay sah den Cluster beim Lesen schlafen, oder die Weckzeit war keine 20 min her (so lange wartet auch
  /// der Relay): ruhig bis 20 min nach dem Wecken.
  private static func restsUntil(_ r: WidgetRelayReading) -> Date? {
    if case .sleeping(let until)? = SilenceInfo(state: r.state, now: r.at) { return until.addingTimeInterval(SilenceInfo.threshold) }
    let seen = max(r.state.lastReport, r.state.signedOff ?? .distantPast)
    // Wer sich noch meldet, ist wach (auch ohne Farbe vom Relay).
    guard SilenceInfo(state: r.state, now: r.at) != nil, let wake = r.state.sleep?.prevWake(at: r.at), wake > seen, r.at.timeIntervalSince(wake) < SilenceInfo.threshold
    else { return nil }
    return wake.addingTimeInterval(SilenceInfo.threshold)
  }

  /// Welche Quelle gilt:
  /// - Farbe des Relays: ab der letzten **Meldung** des Clusters gerechnet (sie kann beim Lesen 20 min alt sein).
  ///   Sah die App ihn danach selbst, gilt die App (der Agent meldet Wechsel sofort, ein neuerer hätte eine jüngere
  ///   Meldung), außer der Relay nannte beim späteren Lesen eine schlimmere Farbe.
  /// - Stille laut Relay: gilt, wenn sie nach der App gelesen wurde.
  public func status(at now: Date) -> WidgetStatus {
    // Uhr zurückgestellt: Eine Ablesung aus der Zukunft darf keine echte verdecken.
    let seen = app.flatMap { now.timeIntervalSince($0.at) >= -clockSkewToleranceSeconds ? $0 : nil }
    if let relay {
      if let light = relay.light {
        let valid = Self.isFresh(relay.state.lastReport, now) && Self.isFresh(relay.at, now)
        // Nach der App gelesen und schlimmer: vermutlich ein zweiter Agent, den die App nicht sieht. Im Zweifel gilt das
        // Schlimmere; nur Blau verdeckt wie in der App ein Gelb.
        let hides = seen?.light == .updating ? WidgetLight.yellow.rank : seen?.light.rank ?? -1
        // Auch abgelaufen: Dann ist der Stand grau, nicht wieder das ältere Grün der App.
        let past = now.timeIntervalSince(relay.at) >= -clockSkewToleranceSeconds
        let worse = past && relay.at >= (seen?.at ?? .distantPast) && light.rank > hides
        if let seen, !worse, seen.at > relay.state.lastReport, Self.isFresh(seen.at, now) {
          return WidgetStatus(light: seen.light, at: seen.at)
        }
        return WidgetStatus(light: valid ? light : .stale, at: relay.at)
      }
      if relay.at >= (seen?.at ?? .distantPast) {
        if let until = Self.restsUntil(relay) { return WidgetStatus(light: now < until ? .sleeping : .stale, at: relay.at) }
        if SilenceInfo(state: relay.state, now: relay.at) != nil {
          return WidgetStatus(light: Self.isFresh(relay.at, now) ? .unreachable : .stale, at: relay.at)
        }
        // Relay ohne Farbe, Cluster nicht still: Es gilt, was die App sah.
      }
    }
    guard let app = seen ?? app else { return WidgetStatus(light: .stale, at: nil) }
    return WidgetStatus(light: Self.isFresh(app.at, now) ? app.light : .stale, at: app.at)
  }

  /// Zeitpunkte, zu denen sich der Zustand ohne neue Daten ändern kann.
  var expiries: [Date] {
    var out = [app?.at, relay?.at, relay?.state.status == nil ? nil : relay?.state.lastReport]
      .compactMap { $0?.addingTimeInterval(Self.validFor) }
    if let relay, relay.state.status == nil, let until = Self.restsUntil(relay) { out.append(until) }
    return out
  }
}

/// Inhalt eines Widgets: die gewählten Cluster, schlimmster zuerst.
public struct WidgetBoard: Equatable, Sendable {
  public struct Row: Equatable, Sendable, Identifiable {
    public let id: UUID
    public let name: String
    public let status: WidgetStatus
  }

  public let rows: [Row]

  /// `chosen` `nil`: alle. Ein gewählter, inzwischen entfernter Cluster fehlt einfach.
  public init(_ clusters: [WidgetCluster], chosen: Set<UUID>?, at now: Date) {
    rows = clusters.filter { chosen?.contains($0.id) ?? true }
      .map { Row(id: $0.id, name: $0.name, status: $0.status(at: now)) }
      .sorted { a, b in
        if a.status.light.rank != b.status.light.rank { return a.status.light.rank > b.status.light.rank }
        return a.name.localizedStandardCompare(b.name) == .orderedAscending
      }
  }

  /// Schlimmster Zustand; Schlafende zählen nur, wenn alle schlafen. `nil` ohne Cluster.
  public var worst: WidgetLight? { rows.first?.status.light }

  /// Zahl der Cluster mit Problem (rot oder gelb).
  public var problems: Int { rows.count { $0.status.light == .red || $0.status.light == .yellow } }

  /// Ältester gezeigter Stand. Veraltete und schlafende Cluster tragen ihren eigenen Hinweis und zählen nur,
  /// wenn es keine anderen gibt.
  public var stand: Date? {
    let current = rows.filter { $0.status.light != .sleeping && $0.status.light != .stale }
    return (current.isEmpty ? rows : current).compactMap(\.status.at).min()
  }

  /// Was in `slots` Zeilen passt; reicht es nicht, bleibt die letzte Zeile für „+N weitere“.
  public func fitting(_ slots: Int) -> (rows: [Row], more: Int) {
    if rows.count <= slots { return (rows, 0) }
    let shown = max(0, slots - 1)
    return (Array(rows.prefix(shown)), rows.count - shown)
  }

  /// Zeitpunkte nach `now`, zu denen sich die Anzeige ohne neue Daten ändern kann, auf die nächste volle Minute
  /// gelegt und zusammengefasst (sonst sprengten viele Cluster den Zeitplan des Widgets).
  public static func changes(_ clusters: [WidgetCluster], after now: Date) -> [Date] {
    let minutes = clusters.flatMap(\.expiries).filter { $0 >= now }
      .map { (floor($0.timeIntervalSince1970 / 60) + 1) * 60 }
    return Set(minutes).sorted().map { Date(timeIntervalSince1970: $0) }
  }
}
