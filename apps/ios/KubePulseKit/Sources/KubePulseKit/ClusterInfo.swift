import Foundation

/// Was im Cluster läuft (`Pulse.cluster_info`), gesäubert und gekappt: Version des API-Servers, Versionen und
/// Betriebssysteme der Nodes, dazu neuerer Patch und Ende des Supports, soweit der Agent sie kennt. Ändert die Farbe nie.
public struct ClusterInfo: Equatable, Sendable {
  /// Eine Version und die Zahl der Nodes, auf denen sie läuft.
  public struct Count: Equatable, Sendable {
    public let version: String
    public let nodes: Int

    public init(version: String, nodes: Int) {
      self.version = version
      self.nodes = nodes
    }
  }

  /// Ob die laufende Version der neueste Patch ist.
  public enum Patch: Equatable, Sendable {
    case current
    case newer(String)
  }

  /// So viele Versionen je Zeile zeigt die App, der Rest steht als „+N weitere“ da.
  public static let maxShown = 5
  /// So früh vor dem Ende des Supports warnt die App.
  public static let warnBefore: TimeInterval = 60 * 86_400
  /// Älter darf die Liste für „Aktueller Patch“ nicht sein: Patches erscheinen etwa jeden Monat.
  static let maxListAge: TimeInterval = 14 * 86_400
  /// So viele Versionen nennt der Agent höchstens; mehr übernimmt die App nicht.
  static let maxListed = 10
  /// So weit darf die Uhr des Relays vorgehen.
  static let maxListFuture: TimeInterval = 3600
  static let maxVersion = 64
  static let maxSystem = 96

  /// `nil`, wenn der Agent die Version nicht lesen konnte.
  public let apiServer: String?
  public let kubelets: [Count]
  public let hiddenKubelets: Int
  public let systems: [Count]
  public let hiddenSystems: Int
  private let newerPatch: String?
  private let listTime: Date?
  /// Letzter Tag mit Support (Mitternacht UTC).
  public let supportEnds: Date?
  /// Version eines Anbieters (GKE, EKS, k3s …) mit eigenen Patches und Fristen.
  public let managed: Bool

  /// `nil` bei einem älteren Agenten oder ohne eine einzige brauchbare Angabe.
  public init?(_ p: Kubepulse_V1_Pulse) {
    guard p.hasClusterInfo else { return nil }
    let c = p.clusterInfo
    let api = PushText.sanitise(c.apiServerVersion, max: Self.maxVersion)
    apiServer = api.isEmpty ? nil : api
    (kubelets, hiddenKubelets) = Self.counts(c.kubelets, total: c.kubeletsTotal, max: Self.maxVersion)
    (systems, hiddenSystems) = Self.counts(c.systems, total: c.systemsTotal, max: Self.maxSystem)
    managed = c.managed
    supportEnds = c.hasSupportEnds ? c.supportEnds.agentDate : nil
    let newer = PushText.sanitise(c.newerPatch, max: Self.maxVersion)
    newerPatch = newer.isEmpty ? nil : newer
    listTime = c.hasListTime ? c.listTime.agentDate : nil
    if apiServer == nil, kubelets.isEmpty, systems.isEmpty { return nil }
  }

  /// Neuester Patch der laufenden Version; `nil`, wenn der Agent nichts dazu sagen kann (keine Liste, Anbieter-Version)
  /// oder die Liste zu alt ist, um „aktuell“ zu versprechen.
  public func patch(now: Date) -> Patch? {
    guard apiServer != nil, supportEnds != nil, !managed else { return nil }
    if let newerPatch { return .newer(newerPatch) }
    guard let listTime else { return nil }
    let age = now.timeIntervalSince(listTime)
    guard age <= Self.maxListAge, age >= -Self.maxListFuture else { return nil }
    return .current
  }

  /// Der letzte Tag zählt noch ganz als unterstützt.
  public func supportEnded(now: Date) -> Bool {
    guard let supportEnds else { return false }
    return now >= supportEnds.addingTimeInterval(86_400)
  }

  /// Gelb ab 60 Tagen vor dem Ende, danach rot. Bei Anbieter-Versionen neutral: Dort gelten eigene Fristen.
  public func supportTone(now: Date) -> CertTone {
    guard let supportEnds, !managed else { return .neutral }
    if supportEnded(now: now) { return .critical }
    return supportEnds.timeIntervalSince(now) <= Self.warnBefore ? .warning : .neutral
  }

  private static func counts(_ list: [Kubepulse_V1_VersionCount], total: Int32, max: Int) -> ([Count], Int) {
    let all = list.prefix(maxListed).compactMap { v -> Count? in
      let name = PushText.sanitise(v.version, max: max)
      return name.isEmpty ? nil : Count(version: name, nodes: min(Swift.max(0, Int(v.nodes)), NodeCounts.maxCount))
    }
    let shown = Array(all.prefix(maxShown))
    let known = min(Swift.max(Int(total), list.count), NodeCounts.maxCount)
    return (shown, known - shown.count)
  }
}
