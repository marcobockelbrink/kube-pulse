import Foundation
import KubePulseKit

/// Erfundene Cluster für den Demo-Modus (auch in Release-Builds) und die
/// Debug-Vorschau (`Demo`). Nur Attrappen im Speicher: kein Netz, keine
/// Keychain, keine Geräteschlüssel, nicht der echte Cluster-Speicher, nicht das
/// echte Ereignisprotokoll und nicht `UserDefaults.standard`.
@MainActor enum DemoScenario {
  /// Eigene Einstellungs-Ablage der Demo (wird bei jedem Start geleert).
  static let defaultsSuite = "KPDemo"

  /// Drei Cluster im Startzustand des Drehbuchs: Produktion rot (worker-4),
  /// Staging gelb (crashende und hängende Pods, ein hängender Rollout, ein Node-Hinweis), docker-lab
  /// grün; dazu ein Verlauf. Jeder Cluster zeigt seine Auslastung: Produktion
  /// und Staging mit Messwerten, docker-lab ohne (kein Metrics-Server).
  /// App-Sperre aus.
  static func makeModel(now: Date = Date()) -> AppModel {
    let records = records(now: now)
    let model = model(records: records, events: events(records, now: now), locked: false)
    let (prod, staging, lab) = (records[0].id, records[1].id, records[2].id)
    model.setState(.live(productionRed(now: now), receivedAt: now.addingTimeInterval(-6)), for: prod)
    model.setState(.live(stagingYellow(now: now), receivedAt: now.addingTimeInterval(-4)), for: staging)
    model.setState(.live(labGreen(), receivedAt: now.addingTimeInterval(-8)), for: lab)
    return model
  }

  /// Entfernt die Einstellungs-Ablage der Demo.
  static func resetDefaults() {
    UserDefaults(suiteName: defaultsSuite)?.removePersistentDomain(forName: defaultsSuite)
  }

  /// Modell mit Attrappen und den angegebenen Clustern und Einträgen (ohne Zustände).
  static func model(records: [ClusterRecord], events: [LogEntry], locked: Bool) -> AppModel {
    resetDefaults()
    // Nie auf `UserDefaults.standard` ausweichen: ohne eigene Ablage kein Start.
    let defaults = UserDefaults(suiteName: defaultsSuite)!
    defaults.set(locked, forKey: AppModel.lockKey)
    let model = AppModel(environment: AppEnvironment(
      clusterStore: DemoStore(records: records), secrets: DemoSecrets(), keys: DemoKeys(),
      login: DemoLogin(), enroller: { _ in DemoEnroller() }, pulseSource: nil,
      oidcClient: { _, _ in throw URLError(.notConnectedToInternet) },
      ownerAuth: DemoOwner(), defaults: defaults, now: { Date() }, wipeSecrets: {},
      eventLog: EventLog(store: DemoEventStore(entries: events)), eventSource: nil))
    model.demoSettings = DemoSettings()
    return model
  }

  /// Name of the first cluster in the app's language ("Production", German "Produktion"), like the widget preview.
  static var productionName: String { L10n.string("demo.cluster.production") }

  /// `productionName`, "Staging", "docker-lab" (addresses under `example.org`).
  static func records(now: Date) -> [ClusterRecord] {
    [
      record(productionName, enrolledDaysAgo: 3, now: now),
      record("Staging", enrolledDaysAgo: 4, now: now),
      record("docker-lab", enrolledDaysAgo: 8, now: now),
    ]
  }

  // MARK: Bausteine (auch für `DemoDriver`)

  static func pulse(_ status: Kubepulse_V1_Status, ready: Int32, total: Int32, running: Int32) -> Kubepulse_V1_Pulse {
    var p = Kubepulse_V1_Pulse()
    p.status = status
    p.nodesReady = ready
    p.nodesTotal = total
    p.podsRunning = running
    p.podsTotal = running
    p.intervalSeconds = 15
    p.agentVersion = "0.4.0"
    // CVE-Prüfung läuft, ohne Fund (Produktion bekommt einen, `productionCVE`).
    p.cve.state = .ok
    p.cve.listTime = .init(date: Date().addingTimeInterval(-2 * 3600))
    p.clusterInfo = clusterInfo("v1.36.8", nodes: [("v1.36.8", total)], supportDays: 187)
    // Zertifikatsprüfung läuft, ohne Fund (Staging bekommt welche, `stagingCerts`).
    p.certs = certCheck([], now: Date())
    return p
  }

  /// Versionen im Cluster; `patch` = neuerer Patch, `supportDays` = Tage bis zum Ende des Supports.
  static func clusterInfo(
    _ version: String, nodes: [(String, Int32)], patch: String = "", supportDays: Int
  ) -> Kubepulse_V1_ClusterInfo {
    func count(_ v: String, _ n: Int32) -> Kubepulse_V1_VersionCount {
      var c = Kubepulse_V1_VersionCount()
      c.version = v
      c.nodes = n
      return c
    }
    var c = Kubepulse_V1_ClusterInfo()
    c.apiServerVersion = version
    c.kubelets = nodes.map { count($0.0, $0.1) }
    c.kubeletsTotal = Int32(nodes.count)
    c.systems = [count("Talos (v1.13.1)", nodes.reduce(0) { $0 + $1.1 })]
    c.systemsTotal = 1
    c.newerPatch = patch
    c.listTime = .init(date: Date().addingTimeInterval(-3 * 3600))
    // Mitternacht UTC, wie vom Agenten.
    let today = (Date().timeIntervalSince1970 / 86_400).rounded(.down) * 86_400
    c.supportEnds = .init(date: Date(timeIntervalSince1970: today + Double(supportDays) * 86_400))
    return c
  }

  /// Produktion passt zum Beispiel-Fund (`productionCVE`): 1.31.2 auf 6 Nodes, der Support ist vorbei. Beim
  /// Plattform-Update (14 Nodes) laufen die übrigen 8 schon auf 1.31.6.
  static func productionVersions(updating: Bool = false) -> Kubepulse_V1_ClusterInfo {
    var c = clusterInfo(
      updating ? "v1.31.6" : "v1.31.2", nodes: (updating ? [("v1.31.6", 8)] : []) + [("v1.31.2", 6)], patch: "1.31.14", supportDays: 0)
    c.supportEnds = .init(date: Date(timeIntervalSince1970: 1_762_819_200))  // 11.11.2025
    return c
  }

  /// Staging hinkt hinterher: ein Node älter, neuer Patch da, Support endet bald.
  static func stagingVersions() -> Kubepulse_V1_ClusterInfo {
    clusterInfo("v1.35.6", nodes: [("v1.35.6", 2), ("v1.35.4", 1)], patch: "1.35.12", supportDays: 45)
  }

  /// Nicht bereiter Node `worker-4` (Produktion rot).
  static func worker4(since: Date) -> Kubepulse_V1_NotReadyNode {
    var node = Kubepulse_V1_NotReadyNode()
    node.name = "worker-4"
    node.reason = "KubeletNotReady"
    node.since = .init(date: since)
    return node
  }

  /// Crashende Pods in Staging (payments/api zuerst, die meisten Neustarts),
  /// mit Ursache, Exit-Code, Container und Image wie von einem aktuellen
  /// Agenten. `payments` hat die meisten Probleme und steht im Detail oben.
  static func crashingPods(now: Date) -> [Kubepulse_V1_CrashingPod] {
    // Namespace, Pod-Name ohne Nummer, Container, Anzahl.
    let apps: [(String, String, String, Int)] = [
      ("payments", "checkout-6d5f8c7b9", "checkout", 6), ("monitoring", "metrics-exporter-5b7d9", "exporter", 5),
      ("shop", "cart-58c9d7f6b", "cart", 4), ("search", "indexer-7b6c5d4f8", "indexer", 4),
    ]
    let others = apps.flatMap { app in Array(repeating: app, count: app.3) }
    return (0..<20).map { n in
      let app = n == 0 ? ("payments", "api-7f9c4d8b6-x2kqp", "api", 1) : others[n - 1]
      var p = Kubepulse_V1_CrashingPod()
      p.namespace = app.0
      p.name = n == 0 ? app.1 : "\(app.1)-\(n)"
      p.restarts = Int32(max(1, 14 - n))
      p.since = .init(date: now.addingTimeInterval(Double(-60 * (22 - n))))
      p.reason = n == 0 ? "OOMKilled" : "Error"
      p.exitCode = n == 0 ? 137 : 1
      p.container = app.2
      p.image = "registry.example.org/\(app.0)/\(app.2):2.8.1"
      return p
    }
  }

  /// Gesamtzahl crashender Pods in Staging (über die 20 gelisteten hinaus).
  static let stagingCrashing: Int32 = 25

  /// Pods in Staging, die nicht starten: ein Image, das sich nicht laden
  /// lässt (am längsten, deshalb zuerst), und ein Pod, der auf keinen Node passt.
  static func stuckPods(now: Date) -> [Kubepulse_V1_StuckPod] {
    var pull = Kubepulse_V1_StuckPod()
    pull.namespace = "payments"
    pull.name = "worker-6c8d5f7b9-hq4zt"
    pull.reason = "ImagePullBackOff"
    pull.container = "worker"
    pull.image = "registry.example.org/payments/worker:2.9.0"
    pull.since = .init(date: now.addingTimeInterval(-34 * 60))
    var pending = Kubepulse_V1_StuckPod()
    pending.namespace = "monitoring"
    pending.name = "loki-0"
    pending.reason = "Unschedulable"
    pending.since = .init(date: now.addingTimeInterval(-18 * 60))
    return [pull, pending]
  }

  /// Gesamtzahl hängender Pods in Staging (alle gelistet).
  static let stagingStuck: Int32 = 2

  /// Hängender Rollout in Staging: Deployment `web` in `shop`, neue Pods werden
  /// nicht bereit (1 von 3), seit einer Viertelstunde.
  static func stuckRollouts(now: Date) -> [Kubepulse_V1_StuckRollout] {
    var web = Kubepulse_V1_StuckRollout()
    web.namespace = "shop"
    web.name = "web"
    web.kind = "Deployment"
    web.reason = "not_ready"
    web.ready = 1
    web.updated = 3
    web.desired = 3
    web.since = .init(date: now.addingTimeInterval(-15 * 60))
    return [web]
  }

  /// Hinweis zu einem Node in Staging; ändert die Farbe nicht (bleibt auch bei Grün).
  static func stagingNotices() -> [Kubepulse_V1_NodeNotice] {
    var n = Kubepulse_V1_NodeNotice()
    n.name = "worker-2"
    n.memoryPressure = true
    return [n]
  }

  /// Gründe im Verlauf für „Staging gelb“ (wie `DemoDriver`): die zwei
  /// schlimmsten crashenden Pods, der am längsten hängende, Rest als Zähler.
  static func stagingYellowEvent(now: Date) -> Kubepulse_V1_PulseEvent {
    var e = Kubepulse_V1_PulseEvent()
    e.crashingPods = Array(crashingPods(now: now).prefix(2))
    e.podsCrashing = stagingCrashing
    e.stuckPods = Array(stuckPods(now: now).prefix(1))
    e.podsStuck = stagingStuck
    return e
  }

  // MARK: Auslastung

  private static let gib: Int64 = 1024 * 1024 * 1024
  /// Pod-Plätze je Node (Vorgabe des Kubelet).
  private static let podsPerNode: Int32 = 110

  /// Größe der Nodes eines Clusters: Kerne und Speicher in GiB.
  private struct NodeSize {
    let cores: Int64
    let memoryGib: Int64
  }

  private static let productionSize = NodeSize(cores: 16, memoryGib: 64)
  private static let stagingSize = NodeSize(cores: 8, memoryGib: 32)
  private static let labSize = NodeSize(cores: 4, memoryGib: 16)

  /// Ein Node: reserviert und genutzt in Tausendstel Kernen bzw. GiB; ohne `cpuUsed` gibt es keine Messwerte.
  private static func node(
    _ size: NodeSize, _ name: String, pods: Int32, cpu: Int64, memory: Double, cpuUsed: Int64? = nil,
    memoryUsed: Double? = nil
  ) -> Kubepulse_V1_NodeResources {
    var n = Kubepulse_V1_NodeResources()
    n.name = name
    n.resources.cpuCapacityMilli = size.cores * 1000
    n.resources.cpuRequestedMilli = cpu
    if let cpuUsed { n.resources.cpuUsedMilli = cpuUsed }
    n.resources.memoryCapacityBytes = size.memoryGib * gib
    n.resources.memoryRequestedBytes = Int64(memory * Double(gib))
    if let memoryUsed { n.resources.memoryUsedBytes = Int64(memoryUsed * Double(gib)) }
    n.resources.pods = pods
    n.resources.podsCapacity = podsPerNode
    return n
  }

  /// Der Cluster ist die Summe seiner Nodes; Verbrauch nur von denen, die ihn melden (wie der Agent).
  private static func withLoad(_ pulse: Kubepulse_V1_Pulse, _ nodes: [Kubepulse_V1_NodeResources]) -> Kubepulse_V1_Pulse {
    var p = pulse
    var total = Kubepulse_V1_Resources()
    for r in nodes.map(\.resources) {
      total.cpuCapacityMilli += r.cpuCapacityMilli
      total.cpuRequestedMilli += r.cpuRequestedMilli
      if r.hasCpuUsedMilli { total.cpuUsedMilli += r.cpuUsedMilli }
      total.memoryCapacityBytes += r.memoryCapacityBytes
      total.memoryRequestedBytes += r.memoryRequestedBytes
      if r.hasMemoryUsedBytes { total.memoryUsedBytes += r.memoryUsedBytes }
      total.pods += r.pods
      total.podsCapacity += r.podsCapacity
    }
    p.resources = total
    p.nodeResources = nodes
    return p
  }

  /// Nodes der Produktion, der am stärksten ausgelastete zuerst. Solange
  /// `worker-4` nicht bereit ist, meldet er keinen Verbrauch.
  private static func productionNodes(worker4Measured: Bool) -> [Kubepulse_V1_NodeResources] {
    let s = productionSize
    return [
      node(s, "worker-1", pods: 92, cpu: 11_200, memory: 49.6, cpuUsed: 9_900, memoryUsed: 44.2),
      node(s, "worker-5", pods: 88, cpu: 10_800, memory: 47.4, cpuUsed: 9_100, memoryUsed: 45.0),
      node(s, "worker-2", pods: 85, cpu: 10_400, memory: 44.8, cpuUsed: 8_300, memoryUsed: 40.1),
      node(s, "worker-3", pods: 81, cpu: 9_600, memory: 42.2, cpuUsed: 7_400, memoryUsed: 37.6),
      node(s, "worker-6", pods: 76, cpu: 9_000, memory: 39.0, cpuUsed: 6_800, memoryUsed: 33.9),
      worker4Measured
        ? node(s, "worker-4", pods: 65, cpu: 8_200, memory: 35.2, cpuUsed: 5_600, memoryUsed: 30.4)
        : node(s, "worker-4", pods: 65, cpu: 8_200, memory: 35.2),
    ]
  }

  /// Nodes in Staging (Namen wie in den anderen Clustern und in der Android-App):
  /// `worker-2`, der Node mit dem Hinweis „Speicher knapp“, ist beim Speicher über 90 %.
  private static func stagingNodes() -> [Kubepulse_V1_NodeResources] {
    let s = stagingSize
    return [
      node(s, "worker-2", pods: 84, cpu: 6_400, memory: 27.2, cpuUsed: 5_200, memoryUsed: 29.1),
      node(s, "worker-1", pods: 71, cpu: 5_200, memory: 24.0, cpuUsed: 3_900, memoryUsed: 22.4),
      node(s, "worker-3", pods: 57, cpu: 4_000, memory: 18.8, cpuUsed: 2_100, memoryUsed: 17.3),
    ]
  }

  /// Nodes im docker-lab: ohne Metrics-Server, also nur Reservierungen.
  private static func labNodes() -> [Kubepulse_V1_NodeResources] {
    let s = labSize
    return [
      node(s, "worker-1", pods: 29, cpu: 2_600, memory: 9.6),
      node(s, "worker-2", pods: 26, cpu: 2_200, memory: 8.0),
      node(s, "worker-3", pods: 22, cpu: 1_800, memory: 7.2),
      node(s, "worker-4", pods: 19, cpu: 1_400, memory: 5.8),
      // Der beitretende Node hat noch keine Pods.
      node(s, "worker-5", pods: 0, cpu: 0, memory: 0),
    ]
  }

  /// Beitretender Node `worker-5` (docker-lab grün, „tritt bei“).
  static func worker5(since: Date) -> Kubepulse_V1_NotReadyNode {
    var node = Kubepulse_V1_NotReadyNode()
    node.name = "worker-5"
    node.reason = "KubeletNotReady"
    node.state = .joining
    node.since = .init(date: since)
    return node
  }

  // MARK: Zustände

  static func productionRed(now: Date) -> Kubepulse_V1_Pulse {
    var p = pulse(.red, ready: 5, total: 6, running: 487)
    p.notReadyNodes = [worker4(since: now.addingTimeInterval(-180))]
    p.cve = productionCVE(now: now)
    p.clusterInfo = productionVersions()
    return withLoad(p, productionNodes(worker4Measured: false))
  }

  #if DEBUG
    /// Produktion mit 14 Nodes mitten im Plattform-Update: 3 fertig, `worker-2` in Wartung, 2 Pods hängen
    /// (deshalb gelb, mit dem Update blau).
    static func productionUpdating(now: Date) -> Kubepulse_V1_Pulse {
      var p = pulse(.yellow, ready: 13, total: 14, running: 1_040)
      p.nodesMaintenance = 1
      var node = Kubepulse_V1_NotReadyNode()
      node.name = "worker-2"
      node.reason = "NodeUnschedulable"
      node.state = .maintenance
      node.since = .init(date: now.addingTimeInterval(-2 * 60))
      p.notReadyNodes = [node]
      p.stuckPods = stuckPods(now: now)
      p.podsStuck = stagingStuck
      var u = Kubepulse_V1_PlatformUpdate()
      u.since = .init(date: now.addingTimeInterval(-17 * 60))
      u.nodesDone = 3
      u.nodesTotal = 14
      p.platformUpdate = u
      p.cve = productionCVE(now: now)
      p.clusterInfo = productionVersions(updating: true)
      let s = productionSize
      var nodes: [Kubepulse_V1_NodeResources] = []
      for n in 1...14 {
        let k = Int64(n % 4)
        let pods: Int32 = 70 + Int32(n % 5) * 4
        let cpu: Int64 = 8_000 + k * 700
        let memory: Double = 34 + Double(k) * 2.5
        let cpuUsed: Int64 = 6_000 + k * 600
        let memoryUsed: Double = 30 + Double(k) * 2
        nodes.append(self.node(s, "worker-\(n)", pods: pods, cpu: cpu, memory: memory, cpuUsed: cpuUsed, memoryUsed: memoryUsed))
      }
      return withLoad(p, nodes)
    }
  #endif

  static func productionGreen(now: Date = Date()) -> Kubepulse_V1_Pulse {
    var p = pulse(.green, ready: 6, total: 6, running: 487)
    p.cve = productionCVE(now: now)
    p.clusterInfo = productionVersions()
    return withLoad(p, productionNodes(worker4Measured: true))
  }

  /// Ein Beispiel-Fund in Produktion: Kubelet auf 1.31.2 (alle 6 Nodes), behoben in 1.31.6; Liste von vor 2 h.
  /// Ändert die Farbe nicht. Die anderen Cluster haben keinen Fund.
  static func productionCVE(now: Date) -> Kubepulse_V1_CveCheck {
    var c = Kubepulse_V1_CveCheck()
    c.state = .ok
    c.listTime = .init(date: now.addingTimeInterval(-2 * 3600))
    var v = Kubepulse_V1_Vulnerability()
    v.id = "CVE-2025-1767"
    v.component = "kubelet"
    v.severity = .high
    var nodes = Kubepulse_V1_VersionCount()
    nodes.version = "1.31.2"
    nodes.nodes = 6
    v.current = [nodes]
    v.fixedVersions = ["1.31.6"]
    v.url = "https://www.cve.org/CVERecord?id=CVE-2025-1767"
    c.vulnerabilities = [v]
    c.vulnerabilitiesTotal = 1
    return c
  }

  /// Zertifikate in Staging: kubelet node-3 in 5 Tagen (rot), apiserver in 24 Tagen (gelb), cluster-ca in 9 Jahren;
  /// Kubelet-Prüfung ohne Fehler. Ändern die Farbe nicht.
  static func stagingCerts(now: Date) -> Kubepulse_V1_CertCheck {
    certCheck([
      ("kubelet", "node-3", 5 * 86_400 + 3_600), ("apiserver", "10.0.0.10:6443", 24 * 86_400 + 3_600),
      ("cluster-ca", "cluster-ca", 9 * 365 * 86_400 + 3_600),
    ], now: now)
  }

  /// Zertifikatsprüfung von vor 2 Minuten mit den Zertifikaten (Art, Fundort, Restlaufzeit in Sekunden).
  static func certCheck(_ list: [(kind: String, name: String, remaining: TimeInterval)], now: Date) -> Kubepulse_V1_CertCheck {
    var c = Kubepulse_V1_CertCheck()
    c.checkedTime = .init(date: now.addingTimeInterval(-120))
    c.kubeletState = .ok
    c.certificates = list.map { e in
      var x = Kubepulse_V1_Certificate()
      var src = Kubepulse_V1_CertSource()
      src.kind = e.kind
      src.name = e.name
      x.sources = [src]
      x.subject = "CN=\(e.name)"
      x.notAfter = .init(date: now.addingTimeInterval(e.remaining))
      x.fingerprint = String(repeating: "ab", count: 32)
      x.lastRead = c.checkedTime
      return x
    }
    c.certificatesTotal = Int32(list.count)
    return c
  }

  static func stagingYellow(now: Date) -> Kubepulse_V1_Pulse {
    var p = pulse(.yellow, ready: 3, total: 3, running: 212)
    p.podsCrashing = stagingCrashing
    p.crashingPods = crashingPods(now: now)
    p.podsStuck = stagingStuck
    p.stuckPods = stuckPods(now: now)
    p.stuckRollouts = stuckRollouts(now: now)
    p.rolloutsStuck = Int32(p.stuckRollouts.count)
    p.nodeNotices = stagingNotices()
    p.nodesNoticed = Int32(p.nodeNotices.count)
    p.certs = stagingCerts(now: now)
    p.clusterInfo = stagingVersions()
    return withLoad(p, stagingNodes())
  }

  static func stagingGreen() -> Kubepulse_V1_Pulse {
    var p = pulse(.green, ready: 3, total: 3, running: 212)
    p.certs = stagingCerts(now: Date())
    p.clusterInfo = stagingVersions()
    p.nodeNotices = stagingNotices()
    p.nodesNoticed = Int32(p.nodeNotices.count)
    return withLoad(p, stagingNodes())
  }

  /// docker-lab: grün mit einem Node, der noch beitritt (färbt die Ampel nicht).
  static func labGreen() -> Kubepulse_V1_Pulse {
    var p = pulse(.green, ready: 4, total: 5, running: 96)
    p.nodesJoining = 1
    p.notReadyNodes = [worker5(since: Date().addingTimeInterval(-150))]
    return withLoad(p, labNodes())
  }

  /// Erfundener Verlauf (heute, gestern, vor drei Tagen) für die drei Cluster.
  static func events(_ records: [ClusterRecord], now: Date) -> [LogEntry] {
    guard records.count >= 3 else { return [] }
    let (prod, staging, lab) = (records[0].id, records[1].id, records[2].id)
    func ago(_ s: Double) -> Date { now.addingTimeInterval(-s) }
    return [
      LogEntry(id: "d1", clusterID: prod, time: ago(180), kind: .colorChange, from: .green, to: .red, reasons: ["worker-4"]),
      LogEntry(id: "d2", clusterID: staging, time: ago(22 * 60), kind: .colorChange, from: .green, to: .yellow,
               reasons: EventLog.reasons(of: stagingYellowEvent(now: now))),
      LogEntry(id: "n1", clusterID: lab, time: ago(150), kind: .nodeJoined, reasons: ["worker-5"]),
      LogEntry(id: "n2", clusterID: prod, time: ago(5 * 3600), kind: .nodeRemovedAutoscaler, reasons: ["worker-7"]),
      LogEntry(id: "n3", clusterID: staging, time: ago(40 * 3600), kind: .nodeLost, reasons: ["worker-3"]),
      LogEntry(id: "a1", clusterID: lab, time: ago(40 * 60), kind: .connectionRestored),
      LogEntry(id: "a2", clusterID: lab, time: ago(52 * 60), kind: .connectionLost),
      LogEntry(id: "g1", clusterID: prod, time: ago(20 * 3600), kind: .historyGap),
      LogEntry(id: "d3", clusterID: prod, time: ago(26 * 3600), kind: .colorChange, from: .red, to: .green),
      LogEntry(id: "d4", clusterID: prod, time: ago(27 * 3600), kind: .colorChange, from: .green, to: .red,
               reasons: ["worker-2"]),
      LogEntry(id: "a3", clusterID: staging, time: ago(30 * 3600), kind: .loginRequired),
      LogEntry(id: "d5", clusterID: staging, time: ago(50 * 3600), kind: .colorChange, from: .yellow, to: .green),
      LogEntry(id: "a4", clusterID: prod, time: ago(3 * 86_400), kind: .deviceEnrolled),
      LogEntry(id: "a5", clusterID: prod, time: ago(3 * 86_400 + 1), kind: .clusterAdded),
      LogEntry(id: "agent-history-start", clusterID: prod, time: ago(2 * 86_400), kind: .agentHistoryStart),
      LogEntry(id: "agent-history-start", clusterID: staging, time: ago(60 * 3600), kind: .agentHistoryStart),
    ]
  }

  private static func record(_ name: String, enrolledDaysAgo days: Double, now: Date) -> ClusterRecord {
    let enrolled = now.addingTimeInterval(-days * 86_400)
    return ClusterRecord(
      config: ClusterConfig(
        name: name, addr: "\(name.lowercased()).example.org:9090", enrollAddr: "\(name.lowercased()).example.org:9443",
        issuer: URL(string: "https://login.example.org/realms/kube-pulse")!, clientID: "kube-pulse",
        serverCADER: Data()),
      enrolledAt: enrolled, deviceNotAfter: enrolled.addingTimeInterval(30 * 86_400), signedInAs: "alice")
  }
}

// MARK: Attrappen (nur Speicher, nichts verlässt die Demo)

private final class DemoStore: ClusterStore, @unchecked Sendable {
  private let lock = NSLock()
  private var records: [ClusterRecord]
  init(records: [ClusterRecord]) { self.records = records }
  func exists() -> Bool { true }
  func load() throws -> [ClusterRecord] { lock.lock(); defer { lock.unlock() }; return records }
  func save(_ r: [ClusterRecord]) throws { lock.lock(); records = r; lock.unlock() }
}

private final class DemoEventStore: EventLogStore, @unchecked Sendable {
  private let lock = NSLock()
  private var entries: [LogEntry]
  init(entries: [LogEntry]) { self.entries = entries }
  func load() throws -> [LogEntry] { lock.lock(); defer { lock.unlock() }; return entries }
  func save(_ e: [LogEntry]) throws { lock.lock(); entries = e; lock.unlock() }
}

private actor DemoSecrets: TokenStorage {
  var items: [String: Data] = [:]
  func save(_ data: Data, account: String) { items[account] = data }
  func load(account: String) -> Data? { items[account] }
  func delete(account: String) { items[account] = nil }
}

/// Keine Schlüssel: Anlegen scheitert, nichts wird gefunden.
private struct DemoKeys: DeviceKeyProvider {
  struct Unsupported: Error {}
  func createKey(tag: String) throws -> SecKey { throw Unsupported() }
  func key(tag: String) throws -> SecKey? { nil }
  func keys(tag: String) throws -> [SecKey] { [] }
  func deleteKey(tag: String) throws {}
  func deleteKeys(tag: String, keeping keep: SecKey) throws {}
  func promoteKey(from pendingTag: String, to tag: String) throws {}
}

private struct DemoEnroller: DeviceEnroller {
  func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date) {
    throw URLError(.notConnectedToInternet)
  }
}

@MainActor private struct DemoLogin: LoginProvider {
  func login(issuer: URL, clientID: String, signer: DPoPSigner) async throws -> Tokens { throw LoginCancelled() }
}

private struct DemoOwner: OwnerAuthenticator {
  func authenticate(reason: String) async -> Bool { false }
}

/// Einstellungen der Demo: Standardwerte, änderbar, nur im Speicher.
private final class DemoSettings: ClusterSettingsSource, @unchecked Sendable {
  private let lock = NSLock()
  private var grace = ClusterGrace(joinMinutes: 10, maintenanceMinutes: 30, version: 0, editable: true, persisted: true)

  func clusterSettings(accessToken: String) async throws -> ClusterGrace {
    lock.withLock { grace }
  }

  func setClusterSettings(joinMinutes: Int, maintenanceMinutes: Int, baseVersion: Int64, accessToken: String) async throws -> ClusterGrace {
    lock.withLock {
      grace.joinMinutes = joinMinutes
      grace.maintenanceMinutes = maintenanceMinutes
      grace.version += 1
      return grace
    }
  }
}
