#if DEBUG
  import Foundation
  import KubePulseKit

  /// Vorschau mit erfundenen Daten für Bildschirmfotos und Entwicklung. Nur in
  /// Debug-Builds (Release enthält diesen Code nicht), ohne Netz und Keychain.
  /// Daten und Attrappen kommen aus `DemoScenario` (wie im Demo-Modus).
  ///
  /// Start: `-KPDemo green|mixed|grey|updating|empty|add|locked` und optional
  /// `-KPDemoOpen <Clustername>` (öffnet das Detail) bzw. bei `add`
  /// `-KPDemoProgress <Schritt>` (Fortschrittskarte, siehe unten). `-KPDemoPush` zeigt bei Produktion den
  /// Abschnitt „Benachrichtigungen“ mit der Voreinstellung (ohne Relay). `-KPDemoOrientation portrait|landscape`
  /// dreht hoch oder quer (`OverviewView`).
  /// `-KPDemoLive <seconds>` plays the script of the demo mode with one step per interval (preview video):
  /// with `mixed` first Staging turns green, then Production.
  @MainActor enum Demo {
    /// Markierung des Demo-Starts für `scripts/check-no-software-key.sh`: Der Text muss mindestens 16 Byte
    /// lang sein, denn kürzere legt der optimierte Build nicht als Text ab (dann fände die Prüfung nichts).
    /// Sie wird beim Start wirklich geschrieben, damit der Compiler sie nicht entfernt.
    static let startMarker = "kp.debug.demo-start-marker"

    static func model(arguments: [String]) -> AppModel? {
      guard let i = arguments.firstIndex(of: "-KPDemo"), i + 1 < arguments.count else { return nil }
      let scenario = arguments[i + 1]
      let now = Date()
      let records = scenario == "empty" ? [] : DemoScenario.records(now: now)
      let model = DemoScenario.model(
        records: records, events: DemoScenario.events(records, now: now), locked: scenario == "locked")
      UserDefaults(suiteName: DemoScenario.defaultsSuite)?.set(true, forKey: startMarker)
      guard records.count >= 3 else { return model }
      let (prod, staging, lab) = (records[0].id, records[1].id, records[2].id)
      switch scenario {
      case "green":
        model.setState(.live(DemoScenario.productionGreen(), receivedAt: now.addingTimeInterval(-5)), for: prod)
        model.setState(.live(DemoScenario.stagingGreen(), receivedAt: now.addingTimeInterval(-3)), for: staging)
        model.setState(.live(DemoScenario.labGreen(), receivedAt: now.addingTimeInterval(-8)), for: lab)
      case "updating":
        // Produktion: Plattform-Update (blau), die anderen grün. `-KPDemoSleeping`: docker-lab ohne Verbindung
        // und „schläft“ (nur Vorschau, ohne Relay), für den Vergleich Blau gegen Blauviolett.
        model.setState(.live(DemoScenario.productionUpdating(now: now), receivedAt: now.addingTimeInterval(-5)), for: prod)
        model.setState(.live(DemoScenario.stagingGreen(), receivedAt: now.addingTimeInterval(-3)), for: staging)
        if arguments.contains("-KPDemoSleeping") {
          model.setState(.noConnection, for: lab)
          model.setSleepingForPreview(until: now.addingTimeInterval(8 * 3600), for: lab)
        } else {
          model.setState(.live(DemoScenario.labGreen(), receivedAt: now.addingTimeInterval(-8)), for: lab)
        }
      case "grey":
        model.setState(.live(DemoScenario.productionGreen(), receivedAt: now.addingTimeInterval(-5)), for: prod)
        model.setState(.live(DemoScenario.stagingGreen(), receivedAt: now.addingTimeInterval(-95)), for: staging)
        model.setState(.notAuthorized, for: lab)
      default:
        model.setState(.live(DemoScenario.productionRed(now: now), receivedAt: now.addingTimeInterval(-6)), for: prod)
        model.setState(.live(DemoScenario.stagingYellow(now: now), receivedAt: now.addingTimeInterval(-4)), for: staging)
        model.setState(.live(DemoScenario.labGreen(), receivedAt: now.addingTimeInterval(-8)), for: lab)
      }
      if arguments.contains("-KPDemoPush") { model.setPushStateForPreview(.ready(.defaultNew, blocked: false), for: prod) }
      if scenario == "add" {
        let ca = Data((0..<400).map { UInt8($0 & 0xFF) })
        model.setPendingForPreview(PendingCluster(config: ClusterConfig(
          name: DemoScenario.productionName, addr: "pulse.example.org:9090", enrollAddr: "pulse.example.org:9443",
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
      if let j = arguments.firstIndex(of: "-KPDemoLive"), j + 1 < arguments.count, let seconds = Double(arguments[j + 1]), seconds > 0 {
        let driver = DemoDriver(model: model)
        driver.start(stepEvery: .seconds(seconds))
        liveDriver = driver
      }
      return model
    }

    /// Keeps the driver of `-KPDemoLive` alive.
    private static var liveDriver: DemoDriver?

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
  }
#endif
