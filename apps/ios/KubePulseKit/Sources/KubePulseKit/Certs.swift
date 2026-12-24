import Foundation

/// Schwelle je Cluster für Mitteilungen zu ablaufenden Zertifikaten (`notice_min.cert` beim Relay).
/// `off`: keine Mitteilungen (das Feld fehlt in der Anmeldung). `d30`: alle Stufen (30, 7, 1 Tag, abgelaufen),
/// `d7`: erst ab 7 Tagen.
public enum CertThreshold: String, Codable, CaseIterable, Sendable {
  case off = "", d30, d7
}

/// Stufe eines Zertifikats nach der Restlaufzeit, aufsteigend (wie die Stufen der Art `cert` beim Relay).
public enum CertLevel: String, Comparable, CaseIterable, Sendable {
  case d30, d7, d1, expired

  /// Restlaufzeit `r`: `r <= 0` abgelaufen, `<= 24 h` d1, `<= 7 Tage` d7, `<= 30 Tage` d30; sonst `nil` (nichts zu melden).
  public init?(remaining r: TimeInterval) {
    switch r {
    case ...0: self = .expired
    case ...(24 * 3600): self = .d1
    case ...(7 * 24 * 3600): self = .d7
    case ...(30 * 24 * 3600): self = .d30
    default: return nil
    }
  }

  private var rank: Int { Self.allCases.firstIndex(of: self) ?? 0 }
  public static func < (a: CertLevel, b: CertLevel) -> Bool { a.rank < b.rank }
}

/// Farbe eines Zertifikats: gelb ab 30 Tagen, rot ab 7 Tagen und abgelaufen, sonst neutral.
public enum CertTone: Equatable, Comparable, Sendable {
  case neutral, warning, critical

  init(_ level: CertLevel?) {
    switch level {
    case nil: self = .neutral
    case .d30?: self = .warning
    case .d7?, .d1?, .expired?: self = .critical
    }
  }
}

/// Ein Zertifikat für die Anzeige, gesäubert: Art und Name des Hauptfundorts, Zahl weiterer Fundorte.
public struct CertEntry: Equatable, Sendable {
  public let kind: String
  public let name: String
  /// Fundorte außer dem Hauptfundort.
  public let moreLocations: Int
  public let notAfter: Date
  public let lastRead: Date?

  static let maxKind = 64
  static let maxName = 128
  static let maxLocations = 1_000

  public init(kind: String, name: String, moreLocations: Int = 0, notAfter: Date, lastRead: Date? = nil) {
    self.kind = kind
    self.name = name
    self.moreLocations = moreLocations
    self.notAfter = notAfter
    self.lastRead = lastRead
  }

  /// `nil` ohne brauchbares Ablaufdatum oder ohne Fundort (nichts, was die App sinnvoll zeigen kann).
  init?(_ c: Kubepulse_V1_Certificate) {
    guard c.hasNotAfter, let end = c.notAfter.agentDate, let main = c.sources.first else { return nil }
    kind = PushText.sanitise(main.kind, max: Self.maxKind)
    name = PushText.sanitise(main.name, max: Self.maxName)
    moreLocations = min(c.sources.count - 1, Self.maxLocations)
    notAfter = end
    lastRead = c.hasLastRead ? c.lastRead.agentDate : nil
  }

  public func remaining(now: Date) -> TimeInterval { notAfter.timeIntervalSince(now) }

  /// `nil`: mehr als 30 Tage.
  public func level(now: Date) -> CertLevel? { CertLevel(remaining: remaining(now: now)) }

  public func tone(now: Date) -> CertTone { CertTone(level(now: now)) }
}

/// Was der Puls zu Kern-Zertifikaten sagt (`Pulse.certs`), gesäubert und gekappt.
public struct CertList: Equatable, Sendable {
  /// Was der Agent von den Kubelets lesen konnte.
  public enum Kubelet: Equatable, Sendable {
    case off, noAccess, ok
    case partial(unreachable: Int)
  }

  /// Symbol in der Übersicht: Anzahl der Zertifikate ab 30 Tagen und die schlimmste Farbe.
  public struct Badge: Equatable, Sendable {
    public let count: Int
    public let tone: CertTone

    public init(count: Int, tone: CertTone) {
      self.count = count
      self.tone = tone
    }
  }

  /// Wie die Kappung beim Agenten.
  static let maxListed = 50
  static let maxTotal = 1_000_000
  /// Gelesen vor mehr als dieser Zeit vor der Prüfung gilt als „zuletzt gelesen vor …“.
  static let lastReadGrace: TimeInterval = 60

  /// `nil`: erste Prüfung steht aus.
  public let checkedTime: Date?
  /// Kürzeste Restlaufzeit zuerst (Reihenfolge des Agenten).
  public let certificates: [CertEntry]
  /// Alle Zertifikate, nie weniger als gelistet.
  public let total: Int
  /// `nil`: keine Angabe (älterer Agent).
  public let kubelet: Kubelet?

  /// `nil`, wenn der Agent keine Zertifikate liefert (älter als die Prüfung).
  public init?(_ p: Kubepulse_V1_Pulse) {
    guard p.hasCerts else { return nil }
    let c = p.certs
    checkedTime = c.hasCheckedTime ? c.checkedTime.agentDate : nil
    certificates = c.certificates.prefix(Self.maxListed).compactMap(CertEntry.init)
    total = min(max(Int(c.certificatesTotal), certificates.count, 0), Self.maxTotal)
    switch c.kubeletState {
    case .off: kubelet = .off
    case .noAccess: kubelet = .noAccess
    case .ok: kubelet = .ok
    case .partial: kubelet = .partial(unreachable: min(max(0, Int(c.kubeletsUnreachable)), Self.maxTotal))
    case .unspecified, .UNRECOGNIZED: kubelet = nil
    }
  }

  /// Zertifikate, die nicht in der Liste stehen („+N weitere“).
  public var hidden: Int { total - certificates.count }

  /// Zuletzt gelesen vor mehr als einer Minute vor der Prüfung: Der Eintrag stammt aus einem älteren Lesen
  /// (der Fundort war inzwischen nicht lesbar).
  public func isLastReadStale(_ e: CertEntry) -> Bool {
    guard let checkedTime, let lastRead = e.lastRead else { return false }
    return lastRead < checkedTime.addingTimeInterval(-Self.lastReadGrace)
  }

  /// `nil`, solange kein Zertifikat in 30 Tagen oder früher abläuft.
  public func badge(now: Date) -> Badge? {
    let due = certificates.filter { $0.level(now: now) != nil }
    guard let worst = due.map({ $0.tone(now: now) }).max() else { return nil }
    return Badge(count: due.count, tone: worst)
  }
}
