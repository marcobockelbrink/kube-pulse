#if DEBUG
  import Foundation
  import KubePulseKit

  /// Vorschau mit erfundenen Daten für Bildschirmfotos und Entwicklung. Nur in
  /// Debug-Builds (Release enthält diesen Code nicht), ohne Netz und Keychain.
  ///
  /// Start: `-KPDemo green|mixed|grey|empty|add|locked` und optional
  /// `-KPDemoOpen <Clustername>` (öffnet das Detail) bzw. bei `add`
  /// `-KPDemoProgress <Schritt>` (Fortschrittskarte, siehe unten).
  @MainActor enum Demo {
    static func model(arguments: [String]) -> AppModel? {
      guard let i = arguments.firstIndex(of: "-KPDemo"), i + 1 < arguments.count else { return nil }
      let scenario = arguments[i + 1]
      let now = Date()
      let records = scenario == "empty" ? [] : [
        record("Produktion", enrolledDaysAgo: 3, now: now),
        record("Staging", enrolledDaysAgo: 4, now: now),
        record("docker-lab", enrolledDaysAgo: 8, now: now),
      ]
      let defaults = UserDefaults(suiteName: "KPDemo")!
      defaults.set(scenario == "locked", forKey: AppModel.lockKey)
      let model = AppModel(environment: AppEnvironment(
        clusterStore: DemoStore(records: records), secrets: DemoSecrets(), keys: DemoKeys(),
        login: DemoLogin(), enroller: { _ in DemoEnroller() }, pulseSource: nil,
        oidcClient: { _, _ in throw URLError(.notConnectedToInternet) },
        ownerAuth: DemoOwner(), defaults: defaults, now: { Date() }, wipeSecrets: {},
        eventLog: EventLog(store: DemoEventStore(entries: events(records, now: now))), eventSource: nil))
      guard records.count == 3 else { return model }
      let (prod, staging, lab) = (records[0].id, records[1].id, records[2].id)
      switch scenario {
      case "green":
        model.setState(.live(pulse(.green, ready: 6, total: 6, running: 487), receivedAt: now.addingTimeInterval(-5)), for: prod)
        model.setState(.live(pulse(.green, ready: 3, total: 3, running: 212), receivedAt: now.addingTimeInterval(-3)), for: staging)
        model.setState(.live(pulse(.green, ready: 4, total: 4, running: 96), receivedAt: now.addingTimeInterval(-8)), for: lab)
      case "grey":
        model.setState(.live(pulse(.green, ready: 6, total: 6, running: 487), receivedAt: now.addingTimeInterval(-5)), for: prod)
        model.setState(.live(pulse(.green, ready: 3, total: 3, running: 212), receivedAt: now.addingTimeInterval(-95)), for: staging)
        model.setState(.notAuthorized, for: lab)
      default:
        var red = pulse(.red, ready: 5, total: 6, running: 487)
        var node = Kubepulse_V1_NotReadyNode()
        node.name = "worker-4"
        node.reason = "KubeletNotReady"
        node.since = .init(date: now.addingTimeInterval(-180))
        red.notReadyNodes = [node]
        model.setState(.live(red, receivedAt: now.addingTimeInterval(-6)), for: prod)
        var yellow = pulse(.yellow, ready: 3, total: 3, running: 212)
        yellow.podsCrashing = 25
        yellow.crashingPods = (0..<20).map { n in
          var p = Kubepulse_V1_CrashingPod()
          p.namespace = n == 0 ? "payments" : "monitoring"
          p.name = n == 0 ? "api-7f9c4d8b6-x2kqp" : "metrics-exporter-5b7d9-\(n)"
          p.restarts = Int32(max(1, 14 - n))
          p.since = .init(date: now.addingTimeInterval(Double(-60 * (22 - n))))
          return p
        }
        model.setState(.live(yellow, receivedAt: now.addingTimeInterval(-4)), for: staging)
        model.setState(.live(pulse(.green, ready: 4, total: 4, running: 96), receivedAt: now.addingTimeInterval(-8)), for: lab)
      }
      if scenario == "add" {
        let ca = Data((0..<400).map { UInt8($0 & 0xFF) })
        model.setPendingForPreview(PendingCluster(config: ClusterConfig(
          name: "Produktion", addr: "pulse.example.org:9090", enrollAddr: "pulse.example.org:9443",
          issuer: URL(string: "https://login.example.org/realms/kube-pulse")!, clientID: "kube-pulse",
          serverCADER: ca)))
        // `-KPDemoProgress signingIn|signedIn|registering|done|failed`: Fortschrittskarte.
        if let j = arguments.firstIndex(of: "-KPDemoProgress"), j + 1 < arguments.count {
          let steps: [String: AddProgress] = [
            "signingIn": .signingIn, "signedIn": .signedIn, "registering": .registering, "done": .done,
            "failed": .failed(L10n.string("error.network")),
          ]
          model.setAddProgressForPreview(steps[arguments[j + 1]])
        }
      }
      return model
    }

    /// Erfundener Verlauf (heute, gestern, vor drei Tagen) für die drei Demo-Cluster.
    private static func events(_ records: [ClusterRecord], now: Date) -> [LogEntry] {
      guard records.count == 3 else { return [] }
      let (prod, staging, lab) = (records[0].id, records[1].id, records[2].id)
      func ago(_ s: Double) -> Date { now.addingTimeInterval(-s) }
      return [
        LogEntry(id: "d1", clusterID: prod, time: ago(180), kind: .colorChange, from: .green, to: .red, reasons: ["worker-4"]),
        LogEntry(id: "d2", clusterID: staging, time: ago(22 * 60), kind: .colorChange, from: .green, to: .yellow,
                 reasons: ["payments/api-7f9c4d8b6-x2kqp (14×)", "monitoring/metrics-exporter-5b7d9-1 (13×)", "+23"]),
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

    /// `-KPDemoSettings <Clustername|->`: Einstellungsblatt öffnen, optional
    /// gleich mit der Unterseite eines Clusters (für Screenshots).
    static func settings(arguments: [String]) -> String? {
      guard let i = arguments.firstIndex(of: "-KPDemoSettings"), i + 1 < arguments.count else { return nil }
      return arguments[i + 1]
    }

    static func openCluster(arguments: [String]) -> String? {
      guard let i = arguments.firstIndex(of: "-KPDemoOpen"), i + 1 < arguments.count else { return nil }
      return arguments[i + 1]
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

    private static func pulse(_ status: Kubepulse_V1_Status, ready: Int32, total: Int32, running: Int32) -> Kubepulse_V1_Pulse {
      var p = Kubepulse_V1_Pulse()
      p.status = status
      p.nodesReady = ready
      p.nodesTotal = total
      p.podsRunning = running
      p.podsTotal = running
      p.intervalSeconds = 15
      p.agentVersion = "0.4.0"
      return p
    }
  }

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
    func enroll(csr: Data, accessToken: String) async throws -> (chainDER: [Data], notAfter: Date) {
      throw URLError(.notConnectedToInternet)
    }
  }

  @MainActor private struct DemoLogin: LoginProvider {
    func login(issuer: URL, clientID: String, signer: DPoPSigner) async throws -> Tokens { throw LoginCancelled() }
  }

  private struct DemoOwner: OwnerAuthenticator {
    func authenticate(reason: String) async -> Bool { false }
  }
#endif
