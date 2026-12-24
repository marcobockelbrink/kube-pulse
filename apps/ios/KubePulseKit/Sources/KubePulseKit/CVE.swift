import Foundation

/// Schwelle je Cluster für Mitteilungen zu Sicherheitslücken (`notice_min.cve` beim Relay).
/// `off`: keine Mitteilungen (das Feld fehlt in der Anmeldung).
public enum CVEThreshold: String, Codable, CaseIterable, Sendable {
  case off = "", medium, high, critical
}

/// Schweregrad einer Sicherheitslücke, aufsteigend.
public enum CVELevel: String, Comparable, CaseIterable, Sendable {
  case low, medium, high, critical

  /// Ohne Schweregrad der Quelle gilt „mittel“ (wie beim Agenten).
  public init(_ s: Kubepulse_V1_CveSeverity) {
    switch s {
    case .low: self = .low
    case .high: self = .high
    case .critical: self = .critical
    case .medium, .unspecified, .UNRECOGNIZED: self = .medium
    }
  }

  private var rank: Int { Self.allCases.firstIndex(of: self) ?? 0 }
  public static func < (a: CVELevel, b: CVELevel) -> Bool { a.rank < b.rank }
}

/// Eine Sicherheitslücke, die den Cluster betrifft, gesäubert für die Anzeige.
public struct Vulnerability: Equatable, Sendable {
  public struct Current: Equatable, Sendable {
    public let version: String
    /// Nodes mit dieser Version; 0 beim API-Server.
    public let nodes: Int

    public init(version: String, nodes: Int) {
      self.version = version
      self.nodes = nodes
    }
  }

  public let id: String
  public let component: String
  public let level: CVELevel
  public let current: [Current]
  public let fixed: [String]
  /// Nur `https` mit Host, sonst `nil`.
  public let url: URL?
  /// Managed-Cluster (Anbieter-Zusatz erkannt): Bulletin des Anbieters prüfen.
  public let managed: Bool

  static let maxID = 64
  static let maxComponent = 64
  static let maxVersion = 64
  static let maxURL = 512
  /// Wie die Kappung beim Agenten.
  static let maxCurrent = 20
  static let maxFixed = 10

  init(_ v: Kubepulse_V1_Vulnerability) {
    id = PushText.sanitise(v.id, max: Self.maxID)
    component = PushText.sanitise(v.component, max: Self.maxComponent)
    level = CVELevel(v.severity)
    current = v.current.prefix(Self.maxCurrent).compactMap {
      let version = PushText.sanitise($0.version, max: Self.maxVersion)
      return version.isEmpty ? nil : Current(version: version, nodes: min(max(0, Int($0.nodes)), 1_000_000))
    }
    fixed = v.fixedVersions.prefix(Self.maxFixed).map { PushText.sanitise($0, max: Self.maxVersion) }.filter { !$0.isEmpty }
    url = Self.safeURL(v.url)
    managed = v.managed
  }

  /// Link nur, wenn er `https` mit Host ist, ohne Benutzerangaben (sonst gar keiner).
  public static func safeURL(_ s: String) -> URL? {
    guard !s.isEmpty, s.count <= maxURL, let c = URLComponents(string: s), c.scheme?.lowercased() == "https",
      let host = c.host, !host.isEmpty, c.user == nil, c.password == nil, let url = c.url
    else { return nil }
    return url
  }
}

/// Was der Puls zu Sicherheitslücken sagt (`Pulse.cve`), gesäubert und gekappt.
public struct CVEList: Equatable, Sendable {
  public enum State: Equatable, Sendable {
    /// Agent ohne CVE-Prüfung.
    case agentTooOld
    /// Push ist nicht eingerichtet, der Agent hat keine Liste.
    case noPush
    /// Push eingerichtet, die erste Liste fehlt noch.
    case pending
    case ok
  }

  /// Schild in der Übersicht: Anzahl und höchster Schweregrad.
  public struct Badge: Equatable, Sendable {
    public let count: Int
    public let level: CVELevel

    public init(count: Int, level: CVELevel) {
      self.count = count
      self.level = level
    }
  }

  /// Älter als das gilt die Liste als veraltet (Stand in Gelb).
  public static let staleAfter: TimeInterval = 24 * 3600
  /// Wie die Kappung beim Agenten.
  static let maxListed = 50
  static let maxTotal = 1_000_000

  public let state: State
  /// Schwerste zuerst (Reihenfolge des Agenten).
  public let vulnerabilities: [Vulnerability]
  /// Alle offenen Funde, nie weniger als gelistet.
  public let total: Int
  public let listTime: Date?

  public init(_ p: Kubepulse_V1_Pulse) {
    let c = p.cve
    switch p.hasCve ? c.state : .unspecified {
    case .unspecified: state = .agentTooOld
    case .noPush: state = .noPush
    case .ok: state = .ok
    // Unbekannter Zustand eines neueren Agenten: wie „noch keine Liste“.
    case .pending, .UNRECOGNIZED: state = .pending
    }
    listTime = c.hasListTime ? c.listTime.agentDate : nil
    vulnerabilities = state == .ok ? c.vulnerabilities.prefix(Self.maxListed).map(Vulnerability.init) : []
    total = state == .ok ? min(max(Int(c.vulnerabilitiesTotal), vulnerabilities.count, 0), Self.maxTotal) : 0
  }

  /// Funde, die nicht in der Liste stehen („+N weitere“).
  public var hidden: Int { total - vulnerabilities.count }

  public var highest: CVELevel? { vulnerabilities.map(\.level).max() }

  /// `nil`, solange nichts offen ist (oder keine Liste da ist).
  public var badge: Badge? {
    guard state == .ok, total > 0, let level = highest else { return nil }
    return Badge(count: total, level: level)
  }

  public func isStale(now: Date) -> Bool {
    guard state == .ok, let listTime else { return false }
    return now.timeIntervalSince(listTime) > Self.staleAfter
  }
}
