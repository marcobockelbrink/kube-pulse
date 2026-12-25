#if DEBUG
  import Foundation
  import KubePulseCore

  /// Vorschau mit erfundenen Daten für Bildschirmfotos, nur in Debug-Builds; ohne iPhone, Netz und Keychain.
  /// Start: `-KPDemo mixed|aged|calm|demo|details|empty|none|locked` (`aged`: Fehler älter als die Farbe), optional `-KPDemoOpen <Clustername>` (öffnet dessen Seite).
  @MainActor enum WatchDemo {
    /// Dieselbe Markierung wie `Demo.startMarker` der iPhone-App: `scripts/check-no-software-key.sh` sucht sie auch in der
    /// eingebetteten Uhr-App. Sie wird wirklich geschrieben, damit der Compiler sie nicht entfernt.
    static let startMarker = "kp.debug.demo-start-marker"

    static func root(arguments: [String]) -> WatchRoot? {
      func value(_ flag: String) -> String? {
        guard let i = arguments.firstIndex(of: flag), i + 1 < arguments.count else { return nil }
        return arguments[i + 1]
      }
      guard let scenario = value("-KPDemo") else { return nil }
      UserDefaults.standard.set(true, forKey: startMarker)
      var clusters = ["empty", "none", "locked"].contains(scenario) ? [] : samples(Date(), details: scenario != "details", aged: scenario == "aged")
      // Kurze Liste ohne Probleme: „ok“, Update und „Stand“ passen auf ein Bild.
      if scenario == "calm" { clusters = clusters.filter { ["test", "edge"].contains($0.0.name) } }
      let source: WatchContent.Source =
        switch scenario {
        case "empty": .nothing
        case "locked": .unreadable
        case "demo": .demo
        default: .phone
        }
      return WatchRoot(
        model: WatchModel(preview: WatchContent(source: source, clusters: clusters)),
        open: value("-KPDemoOpen").flatMap { name in clusters.first { $0.0.name == name }?.0.id })
    }

    private static func samples(_ now: Date, details: Bool, aged: Bool) -> [(WatchCluster, WidgetCluster)] {
      let de = Locale.current.language.languageCode?.identifier == "de"
      func c(_ name: String, _ light: WidgetLight, _ faults: [(String, String)] = [], more: Int = 0, update: String? = nil, age: TimeInterval? = nil)
        -> (WatchCluster, WidgetCluster)
      {
        let r = WidgetReading(light: light, at: now.addingTimeInterval(-(age ?? (aged ? 1320 : 90))))
        let w = WatchCluster(
          id: UUID(), name: name, reading: r, faults: details ? faults.map { WatchFault(subject: $0.0, text: $0.1) } : [],
          moreFaults: more, faultsAt: r.at, updateText: update, relay: nil)
        guard aged, !faults.isEmpty else { return (w, WidgetCluster(id: w.id, name: name, app: r, relay: nil)) }
        let state = ClusterRelayState(sleep: nil, lastReport: now, signedOff: nil, status: light == .red ? .red : .yellow)
        return (w, WidgetCluster(id: w.id, name: name, app: r, relay: WidgetRelayReading(state: state, at: now)))
      }
      return [
        c("test", .green),
        c(de ? "produktion-eu-central-1" : "production-eu-central-1", .red, [
          ("worker-7", de ? "nicht bereit" : "not ready"),
          ("checkout-api-6d9f7c5b4-x2k8p", de ? "stürzt ab · OOMKilled" : "crashing · OOMKilled"),
          ("postgres-0", de ? "hängt · Image nicht ladbar" : "stuck · image cannot be pulled"),
          ("frontend", de ? "1 Rollout hängt" : "1 rollout stuck"), ("mail", de ? "stürzt ab" : "crashing"),
        ], more: 3),
        c("staging", .yellow, [("api", de ? "stürzt ab" : "crashing")]),
        c("edge", .updating, update: de ? "3 von 14 Nodes" : "3 of 14 nodes"),
        c("lab", .green, age: 5400),
        c("office", .unreachable),
      ]
    }
  }
#endif
