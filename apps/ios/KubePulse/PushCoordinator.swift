import Foundation
import KubePulseKit

// MARK: Schnittstellen (in der App echt, in Tests Attrappen)

/// An- und Abmeldung beim Relay sowie Schlafzeit und Stand eines Clusters (`RelayClient`).
protocol RelayAPI: Sendable {
  /// Was der Relay angenommen hat: Ältere gelten ohne Hinweise bzw. ohne „Nicht erreichbar“.
  func subscribe(_ c: PushClusterConfig, deviceID: String, apnsToken: String, switches: PushSwitches) async throws(PushError) -> RelaySupport
  func unsubscribe(_ c: PushClusterConfig, deviceID: String) async throws(PushError)
  func putSleep(_ c: PushClusterConfig, deviceID: String, schedule: SleepSchedule) async throws(PushError)
  func deleteSleep(_ c: PushClusterConfig, deviceID: String) async throws(PushError)
  func state(_ c: PushClusterConfig, deviceID: String) async throws(PushError) -> ClusterRelayState
}

extension RelayClient: RelayAPI {}

enum NotificationPermission: Sendable { case allowed, denied, notAsked }

/// Mitteilungen in iOS: Erlaubnis, APNs-Registrierung, zugestellte Mitteilungen.
protocol NotificationAccess: Sendable {
  func status() async -> NotificationPermission
  /// Systemabfrage (nur einmal möglich); `true`, wenn erlaubt.
  func request() async -> Bool
  /// Startet die APNs-Registrierung; das Token kommt über `AppModel.didReceiveAPNsToken`.
  func registerForRemote() async
  func removeDelivered(clusterID: String) async
}

struct PushEnvironment {
  var vault: PushVault
  var relay: any RelayAPI
  var access: any NotificationAccess
  var configSource: @Sendable (ClusterConfig, DeviceIdentity) -> any PushConfigSource
}

/// Was die Cluster-Seite zu Push zeigt.
enum PushUIState: Equatable {
  /// Build ohne Push oder Demo: kein Abschnitt.
  case unavailable
  case loading
  /// Push im Chart des Agenten aus.
  case disabled
  /// Agent kennt `GetPushConfig` nicht.
  case agentTooOld
  /// `GetPushConfig` scheiterte (Netz, Anmeldung …).
  case failed
  /// Schalter; `blocked`: Mitteilungen sind in iOS aus.
  case ready(PushSwitches, blocked: Bool)
}

enum PushProblem: Equatable {
  case notificationsOff, unavailable, rejected, tooManyDevices, gaveUp

  var messageKey: String {
    switch self {
    case .notificationsOff: "problem.notificationsOff"
    case .unavailable: "problem.pushUnavailable"
    case .rejected: "problem.pushRejected"
    case .tooManyDevices: "problem.pushTooManyDevices"
    case .gaveUp: "problem.pushGaveUp"
    }
  }
}

enum PushAvailState: Equatable { case loading, disabled, agentTooOld, failed, ready }

/// Je Cluster (UserDefaults, nichts Geheimes): `active` ist beim Relay angemeldet, `wanted`
/// wartet auf Anmeldung (Token fehlt noch, oder Versuch gescheitert).
struct PushRecord: Codable, Equatable {
  var clusterID: String?
  var active: PushSwitches = .off
  var wanted: PushSwitches?
  var attempts = 0
  /// `true`: Der Relay dieses Clusters ist älter und kennt „Nicht erreichbar“ und Schlafzeiten nicht.
  var noSilence: Bool?
  /// Seit wann der Relay dieses Clusters eine Schwelle für Sicherheitslücken abgelehnt hat (älterer Relay);
  /// `nil`: kennt Hinweise oder wurde noch nicht mit Schwelle gefragt.
  var noNoticesSince: Date?
  /// Vom Relay abgelehnte Schwelle: wird einmal am Tag still neu versucht (`retryDeferredNotices`).
  var deferredCVE: CVEThreshold?
  /// Seit wann der Relay dieses Clusters `cert` in `notice_min` abgelehnt hat (kennt nur `cve`); `nil`: kennt es
  /// oder wurde noch nicht mit Schwelle gefragt.
  var noCertNoticesSince: Date?
  /// Vom Relay abgelehnte Zertifikats-Schwelle: wird einmal am Tag still neu versucht (`retryDeferredNotices`).
  var deferredCert: CertThreshold?
  /// Seit wann der Relay dieses Clusters `node` in `notice_min` abgelehnt hat; `nil`: kennt es oder wurde noch
  /// nicht mit dem Schalter gefragt.
  var noNodeNoticesSince: Date?
  /// `true`: Der Relay hat „Verschwundene Nodes“ abgelehnt; der Schalter wird einmal am Tag still neu versucht.
  var deferredNode: Bool?
  /// Seit wann der Relay dieses Clusters `support` in `notice_min` abgelehnt hat; `nil`: kennt es oder wurde noch
  /// nicht mit dem Schalter gefragt.
  var noSupportNoticesSince: Date?
  /// `true`: Der Relay hat „Support-Ende“ abgelehnt; der Schalter wird einmal am Tag still neu versucht.
  var deferredSupport: Bool?
  /// `true`: Der offene Wunsch ist eine Umstellung, die der Nutzer nicht ausgelöst hat (Update, Nachholen der
  /// Schwelle). Sie läuft still und gibt nie auf.
  var quiet: Bool?

  /// Mindestens ein vom Relay abgelehnter Schalter ist vorgemerkt. Er zählt auch, wenn sonst nichts an ist.
  var hasDeferred: Bool {
    deferredCVE != nil || deferredCert != nil || deferredNode == true || deferredSupport == true
  }

  /// Alles ausgeschaltet: nichts mehr nachholen; ob der Relay eine Art kennt, zeigt der nächste Versuch.
  mutating func forgetDeferred() {
    (noNoticesSince, noCertNoticesSince, noNodeNoticesSince, noSupportNoticesSince) = (nil, nil, nil, nil)
    (deferredCVE, deferredCert, deferredNode, deferredSupport) = (nil, nil, nil, nil)
  }
}

// MARK: Ablauf (wie Android `AppModel.setPush`, `PushRegistrar`)

extension AppModel {
  static let pushDefaultsKey = "push.defaults"
  static let pushRecordsKey = "push.records"
  static let pushIntroKey = "push.introSeen"
  /// Cluster-IDs, deren Abmeldung nach dem Entfernen noch aussteht (Schlüssel im Vault, Schalter aus).
  static let pushPendingKey = "push.pendingUnsubscribe"
  /// Höchstens so viele Anmeldeversuche, dann wird die Wahl verworfen (Marco).
  static let pushMaxAttempts = 3

  func loadPushState() {
    if let d = env.defaults.data(forKey: Self.pushDefaultsKey), let s = try? JSONDecoder().decode(PushSwitches.self, from: d) {
      pushDefaults = s
    }
    if let d = env.defaults.data(forKey: Self.pushRecordsKey),
      let r = try? JSONDecoder().decode([String: PushRecord].self, from: d)
    {
      pushRecords = Dictionary(uniqueKeysWithValues: r.compactMap { k, v in UUID(uuidString: k).map { ($0, v) } })
    }
    loadRelayStates()
    guard env.push != nil else { return }
    migrateToUnreachable()
    migrateToNotices()
    migrateToCerts()
    migrateToNodes()
    migrateToSupport()
    // Neue Installation (keine Cluster): jeder neue Cluster kommt mit der Push-Frage.
    // Update mit vorhandenen Clustern: einmal den Hinweis zeigen.
    if clusters.isEmpty {
      env.defaults.set(true, forKey: Self.pushIntroKey)
    } else if !env.defaults.bool(forKey: Self.pushIntroKey) {
      showPushIntro = true
    }
  }

  func dismissPushIntro() {
    showPushIntro = false
    env.defaults.set(true, forKey: Self.pushIntroKey)
  }

  func pushState(of id: UUID) -> PushUIState {
    #if DEBUG
      if let preview = pushPreview[id] { return preview }
    #endif
    guard env.push != nil, record(id) != nil else { return .unavailable }
    switch pushAvailability[id] {
    case .loading?: return .loading
    case .disabled?: return .disabled
    case .agentTooOld?: return .agentTooOld
    case .failed?: return .failed
    case .ready?, nil:
      let r = pushRecords[id]
      return .ready(r?.wanted ?? r?.active ?? .off, blocked: pushPermission == .denied)
    }
  }

  /// Beim Öffnen der Cluster-Seite: Angebot des Agenten und Erlaubnis prüfen.
  func loadPush(_ id: UUID) async {
    guard let push = env.push, record(id) != nil else { return }
    pushPermission = await push.access.status()
    if pushAvailability[id] != .ready { pushAvailability[id] = .loading }
    _ = try? await fetchPushConfig(id)  // Fehler steht als `.failed` in pushAvailability
  }

  /// Schalter ändern. Einschalten fragt (einmal) nach der Erlaubnis; abgelehnt → nichts angemeldet.
  func setPush(_ s: PushSwitches, for id: UUID) async {
    #if DEBUG
      if pushPreview[id] != nil {
        pushPreview[id] = .ready(s, blocked: false)
        return
      }
    #endif
    guard let push = env.push, record(id) != nil else { return }
    let before = pushRecords[id].map { $0.wanted ?? $0.active } ?? .off
    let turningOn =
      (s.red && !before.red) || (s.yellow && !before.yellow) || (s.green && !before.green)
      || (s.unreachable && !before.unreachable) || (s.cveMin != .off && before.cveMin == .off)
      || (s.certMin != .off && before.certMin == .off) || (s.nodeLost && !before.nodeLost)
      || (s.supportEnd && !before.supportEnd)
    if turningOn, !(await ensureNotifications(push)) {
      pushProblem = .notificationsOff
      return
    }
    guard record(id) != nil else { return }
    var r = pushRecords[id] ?? PushRecord()
    r.wanted = s
    r.attempts = 0
    // Eigene Wahl: nichts mehr still, eine geänderte Schwelle ersetzt die vorgemerkte.
    r.quiet = nil
    if s.cveMin != before.cveMin { r.deferredCVE = nil }
    if s.certMin != before.certMin { r.deferredCert = nil }
    if s.nodeLost != before.nodeLost { r.deferredNode = nil }
    if s.supportEnd != before.supportEnd { r.deferredSupport = nil }
    if !s.anyOn { r.forgetDeferred() }
    pushRecords[id] = r
    savePushRecords()
    if s.anyOn { await push.access.registerForRemote() }
    await applyPush(id, quiet: false)
  }

  /// Neues (oder gleiches) APNs-Token: bei Wechsel alle angemeldeten Cluster neu anmelden,
  /// sonst nur Offenes nachholen.
  func didReceiveAPNsToken(_ hex: String) async {
    guard let push = env.push, RelayClient.isTokenHex(hex) else { return }
    let old = try? await push.vault.apnsToken()
    if old != hex {
      try? await push.vault.setAPNsToken(hex)
      if old != nil {
        for (id, r) in pushRecords where r.active.anyOn && r.wanted == nil {
          pushRecords[id]?.wanted = r.active
          pushRecords[id]?.attempts = 0
        }
        savePushRecords()
      }
    }
    await syncPush(askForToken: false)
  }

  /// Offenes nachholen (Vordergrund, neues Token): ausstehende Abmeldungen, dann Anmeldungen.
  /// Still bis auf das endgültige Aufgeben. `askForToken`: bei Schaltern an iOS erneut nach dem
  /// APNs-Token fragen (nicht beim Eintreffen eines Tokens, sonst endlose Schleife).
  func syncPush(askForToken: Bool = true) async {
    guard let push = env.push else { return }
    await retryPendingUnsubscribes(push)
    retryDeferredNotices()
    if askForToken, pushRecords.values.contains(where: { ($0.wanted ?? $0.active).anyOn }) {
      await push.access.registerForRemote()
    }
    for id in pushRecords.keys.sorted(by: { $0.uuidString < $1.uuidString }) where pushRecords[id]?.wanted != nil {
      await applyPush(id, quiet: true)
    }
  }

  func pushAfterAdd(_ id: UUID) async {
    guard env.push != nil else { return }
    env.defaults.set(true, forKey: Self.pushIntroKey)
    guard pushOnAdd else { return }
    pushOnAdd = false
    await setPush(pushDefaults.anyOn ? pushDefaults : .defaultNew, for: id)
  }

  /// Angetippte Mitteilung: Cluster über seine `cid` finden. Unbekannt oder ohne
  /// gültige Kennung bleibt die App, wo sie ist (Übersicht).
  func openFromPush(userInfo: [AnyHashable: Any]) {
    guard let notice = PushNotice(userInfo: userInfo),
      let id = pushRecords.first(where: { $0.value.clusterID == notice.clusterID })?.key,
      clusters.contains(where: { $0.id == id })
    else { return }
    showSettings = false
    openClusterRequest = id
  }

  /// Nach dem Entfernen: beim Relay abmelden, Ablage und Mitteilungen weg. Scheitert die
  /// Abmeldung, bleiben nur die Schlüssel (Schalter aus → allgemeiner Text) bis zum Nachholen.
  func forgetPush(_ id: UUID) async {
    guard let push = env.push else { return }
    let r = pushRecords[id]
    pushRecords[id] = nil
    pushAvailability[id] = nil
    savePushRecords()
    forgetRelayState(id)
    guard let cid = r?.clusterID else { return }
    await push.access.removeDelivered(clusterID: cid)
    await unsubscribeOrKeep(cid, push)
  }

  // MARK: intern

  private var pendingUnsubscribes: [String] {
    get { env.defaults.stringArray(forKey: Self.pushPendingKey) ?? [] }
    set { env.defaults.set(newValue, forKey: Self.pushPendingKey) }
  }

  /// Abmelden; gelingt es (oder kennt der Relay den Cluster nicht), Schlüssel löschen,
  /// sonst Schlüssel mit Schaltern aus behalten und vormerken.
  private func unsubscribeOrKeep(_ cid: String, _ push: PushEnvironment) async {
    guard let entry = try? await push.vault.entry(clusterID: cid) else {
      pendingUnsubscribes.removeAll { $0 == cid }
      return
    }
    do {
      let device = try await push.vault.deviceID()
      do {
        try await push.relay.unsubscribe(entry.config, deviceID: device)
      } catch .unknownCluster {}
      try? await push.vault.remove(clusterID: cid)
      pendingUnsubscribes.removeAll { $0 == cid }
    } catch {
      var kept = entry
      kept.switches = .off
      try? await push.vault.put(kept)
      if !pendingUnsubscribes.contains(cid) { pendingUnsubscribes.append(cid) }
    }
  }

  private func retryPendingUnsubscribes(_ push: PushEnvironment) async {
    // Cluster, die inzwischen wieder angemeldet sind, nicht abmelden.
    let active = Set(pushRecords.values.compactMap(\.clusterID))
    for cid in pendingUnsubscribes {
      if active.contains(cid) {
        pendingUnsubscribes.removeAll { $0 == cid }
      } else {
        await unsubscribeOrKeep(cid, push)
      }
    }
  }

  private func ensureNotifications(_ push: PushEnvironment) async -> Bool {
    pushPermission = await push.access.status()
    switch pushPermission {
    case .allowed: return true
    case .denied: return false
    case .notAsked:
      let ok = await push.access.request()
      pushPermission = ok ? .allowed : .denied
      return ok
    }
  }

  /// Ein Cluster zur Zeit; ändert sich der Wunsch währenddessen, läuft es noch einmal.
  private func applyPush(_ id: UUID, quiet: Bool) async {
    if pushApplying.contains(id) {
      pushReapply.insert(id)
      return
    }
    pushApplying.insert(id)
    defer { pushApplying.remove(id) }
    repeat {
      pushReapply.remove(id)
      await applyPushOnce(id, quiet: quiet)
    } while pushReapply.contains(id)
  }

  private struct NoAPNsToken: Error {}

  private func applyPushOnce(_ id: UUID, quiet: Bool) async {
    guard let push = env.push, let rec = pushRecords[id], let wanted = rec.wanted, let cluster = record(id) else { return }
    do {
      let device = try await push.vault.deviceID()
      if wanted.anyOn {
        // Ohne Token zählt es als Versuch (still); das Token kommt über `didReceiveAPNsToken`.
        guard let token = try? await push.vault.apnsToken() else { throw NoAPNsToken() }
        let fetched: PushClusterConfig?
        do {
          fetched = try await fetchPushConfig(id)
        } catch {
          // Agent nicht erreichbar (etwa weil der Cluster schläft): Für eine bestehende Anmeldung genügt
          // der schon abgelegte Zugang.
          guard let cid = rec.clusterID, let entry = try? await push.vault.entry(clusterID: cid) else { throw error }
          fetched = entry.config
        }
        guard let cfg = fetched else {
          // Push beim Agenten aus oder Agent zu alt: Wunsch verwerfen, Hinweis zeigt die Seite.
          if record(id) != nil, pushRecords[id]?.wanted == wanted { pushRecords[id]?.wanted = nil }
          savePushRecords()
          return
        }
        guard record(id) != nil else { return }
        let support = try await push.relay.subscribe(cfg, deviceID: device, apnsToken: token, switches: wanted)
        guard record(id) != nil, pushRecords[id] != nil else {
          // Inzwischen entfernt: Anmeldung zurücknehmen.
          try? await push.relay.unsubscribe(cfg, deviceID: device)
          return
        }
        // Älterer Relay: angemeldet ohne „Nicht erreichbar“ bzw. ohne Hinweise; so wird es auch vermerkt.
        var applied = wanted
        if !support.unreachable { applied.unreachable = false }
        if !support.notices { applied.cveMin = .off }
        if !support.certNotices { applied.certMin = .off }
        if !support.nodeNotices { applied.nodeLost = false }
        if !support.supportNotices { applied.supportEnd = false }
        // Name erst jetzt lesen: Wurde während des Anmeldens umbenannt, gilt der neue.
        try await push.vault.put(PushEntry(name: record(id)?.config.name ?? cluster.config.name, config: cfg, switches: applied))
        guard record(id) != nil, pushRecords[id] != nil else {
          // Während des Speicherns entfernt: nichts zurücklassen.
          try? await push.relay.unsubscribe(cfg, deviceID: device)
          try? await push.vault.remove(clusterID: cfg.clusterID)
          return
        }
        if let old = pushRecords[id]?.clusterID, old != cfg.clusterID { try? await push.vault.remove(clusterID: old) }
        pushRecords[id]?.clusterID = cfg.clusterID
        pushRecords[id]?.active = applied
        pushRecords[id]?.noSilence = support.unreachable ? nil : true
        // Nur eine gesendete Schwelle sagt etwas darüber, ob der Relay Hinweise kann.
        if wanted.cveMin != .off {
          if support.notices {
            pushRecords[id]?.noNoticesSince = nil
            pushRecords[id]?.deferredCVE = nil
          } else {
            pushRecords[id]?.noNoticesSince = env.now()
            pushRecords[id]?.deferredCVE = wanted.cveMin
          }
        }
        if wanted.certMin != .off {
          if support.certNotices {
            pushRecords[id]?.noCertNoticesSince = nil
            pushRecords[id]?.deferredCert = nil
          } else {
            pushRecords[id]?.noCertNoticesSince = env.now()
            pushRecords[id]?.deferredCert = wanted.certMin
          }
        }
        if wanted.nodeLost {
          if support.nodeNotices {
            pushRecords[id]?.noNodeNoticesSince = nil
            pushRecords[id]?.deferredNode = nil
          } else {
            pushRecords[id]?.noNodeNoticesSince = env.now()
            pushRecords[id]?.deferredNode = true
          }
        }
        if wanted.supportEnd {
          pushRecords[id]?.noSupportNoticesSince = support.supportNotices ? nil : env.now()
          pushRecords[id]?.deferredSupport = support.supportNotices ? nil : true
        }
        if !support.unreachable { forgetRelayState(id) }
      } else {
        if let cid = rec.clusterID, let entry = try await push.vault.entry(clusterID: cid) {
          do {
            try await push.relay.unsubscribe(entry.config, deviceID: device)
          } catch .unknownCluster {
            // Relay kennt den Cluster nicht mehr: schon abgemeldet.
          }
          try await push.vault.remove(clusterID: cid)
        }
        pushRecords[id]?.active = .off
        forgetRelayState(id)
      }
      if pushRecords[id]?.wanted == wanted {
        pushRecords[id]?.wanted = nil
        pushRecords[id]?.quiet = nil
      }
      pushRecords[id]?.attempts = 0
      savePushRecords()
    } catch {
      guard let failed = pushRecords[id] else { return }
      // Die Umstellung beim Update (Nicht erreichbar, Schwelle) hat der Nutzer nicht ausgelöst: still weiter versuchen.
      if isQuietMigration(failed) { return }
      let attempts = failed.attempts + 1
      pushRecords[id]?.attempts = attempts
      if attempts >= Self.pushMaxAttempts {
        pushRecords[id]?.wanted = nil
        pushRecords[id]?.quiet = nil
        pushRecords[id]?.attempts = 0
        pushProblem = .gaveUp
      } else if !quiet, !(error is NoAPNsToken) {
        pushProblem = Self.problem(for: error)
      }
      savePushRecords()
    }
  }

  /// `GetPushConfig` beim Agenten; `nil` bei Push aus / Agent zu alt.
  private func fetchPushConfig(_ id: UUID) async throws -> PushClusterConfig? {
    guard let push = env.push, let r = record(id) else { return nil }
    let config = r.config
    do {
      let device = try await enrollment.identity(for: config)
      // Eingeladenes Gerät: kein Token (mTLS genügt), den Token-Manager nicht fragen.
      var token = ""
      if let issuer = config.oidc?.issuer { token = try await tokens.accessToken(issuer: issuer) }
      let a = try await push.configSource(config, device).pushConfig(accessToken: token)
      guard record(id) != nil else { return nil }
      switch a {
      case .available(let cfg):
        pushAvailability[id] = .ready
        return cfg
      case .disabled:
        pushAvailability[id] = .disabled
        return nil
      case .agentTooOld:
        pushAvailability[id] = .agentTooOld
        return nil
      }
    } catch {
      if record(id) != nil, pushAvailability[id] != .ready { pushAvailability[id] = .failed }
      throw error
    }
  }

  func savePushRecords() {
    let r = Dictionary(uniqueKeysWithValues: pushRecords.map { ($0.key.uuidString, $0.value) })
    env.defaults.set(try? JSONEncoder().encode(r), forKey: Self.pushRecordsKey)
  }

  static func problem(for error: any Error) -> PushProblem {
    switch error as? PushError {
    case .tooManyDevices?: return .tooManyDevices
    case .unauthorized?, .invalidConfig?: return .rejected
    default: return .unavailable
    }
  }
}
