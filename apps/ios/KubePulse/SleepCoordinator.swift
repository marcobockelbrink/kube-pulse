import Foundation
import KubePulseKit

// Schlafzeit, Abmeldung und Stille: Was die App beim Relay über einen Cluster liest und setzt.
// Der Relay kennt je Cluster die Schlafzeit, die letzte Meldung des Agenten und dessen Abmeldung
// (`docs/relay.md`). Die App spricht nur mit ihm, solange auf dem Gerät ein Mitteilungs-Schalter an ist.

extension AppModel {
  /// Letzter gelesener Stand je Cluster (nicht geheim, in UserDefaults), für die Anzeige ohne Relay.
  static let relayStatesKey = "push.relayStates"
  /// Die Umstellung des Bestands auf „Nicht erreichbar“ ist erledigt.
  static let silenceMigratedKey = "push.unreachableMigrated"
  /// Die Umstellung des Bestands auf die Schwelle für Sicherheitslücken („ab hoch“) ist erledigt.
  static let noticesMigratedKey = "push.noticesMigrated"
  /// Die Umstellung des Bestands auf die Schwelle für Zertifikate („ab 30 Tagen“) ist erledigt.
  static let certsMigratedKey = "push.certsMigrated"
  /// Die Umstellung des Bestands auf „Verschwundene Nodes“ (an) ist erledigt.
  static let nodesMigratedKey = "push.nodesMigrated"
  /// Die Umstellung des Bestands auf „Support-Ende“ (an) ist erledigt.
  static let supportMigratedKey = "push.supportMigrated"
  /// Ohne Anlass fragt die App den Stand eines Clusters höchstens so oft ab.
  static let relayStateInterval: TimeInterval = 60

  func loadRelayStates() {
    guard let d = env.defaults.data(forKey: Self.relayStatesKey),
      let r = try? JSONDecoder().decode([String: ClusterRelayState].self, from: d)
    else { return }
    relayStates = Dictionary(uniqueKeysWithValues: r.compactMap { k, v in UUID(uuidString: k).map { ($0, v) } })
      .filter { record($0.key) != nil }
  }

  private func saveRelayStates() {
    let r = Dictionary(uniqueKeysWithValues: relayStates.map { ($0.key.uuidString, $0.value) })
    env.defaults.set(try? JSONEncoder().encode(r), forKey: Self.relayStatesKey)
  }

  /// Bestand der vorigen App-Version: Jeder Cluster mit einem Schalter an meldet sich einmal neu an, jetzt
  /// mit „Nicht erreichbar“; auch die Voreinstellung bekommt den Schalter. Angemeldet (`active`) bleibt er
  /// aus, bis der Relay die neue Anmeldung angenommen hat.
  func migrateToUnreachable() {
    guard !env.defaults.bool(forKey: Self.silenceMigratedKey) else { return }
    env.defaults.set(true, forKey: Self.silenceMigratedKey)
    if pushDefaults.anyOn, !pushDefaults.unreachable { pushDefaults.unreachable = true }
    var changed = false
    for (id, r) in pushRecords where r.active.anyOn && !r.active.unreachable && r.wanted == nil {
      var wanted = r.active
      wanted.unreachable = true
      pushRecords[id]?.wanted = wanted
      pushRecords[id]?.quiet = true
      pushRecords[id]?.attempts = 0
      changed = true
    }
    if changed { savePushRecords() }
  }

  /// Bestand vor den Hinweisen: Jeder Cluster mit einem Schalter an meldet sich einmal neu an, jetzt mit der
  /// Schwelle „ab hoch“ für Sicherheitslücken (wie neue Cluster); auch die Voreinstellung bekommt sie. Angemeldet
  /// (`active`) bleibt sie aus, bis der Relay die neue Anmeldung angenommen hat.
  func migrateToNotices() {
    guard !env.defaults.bool(forKey: Self.noticesMigratedKey) else { return }
    env.defaults.set(true, forKey: Self.noticesMigratedKey)
    if pushDefaults.anyOn, pushDefaults.cveMin == .off { pushDefaults.cveMin = .high }
    var changed = false
    // Auch auf eine noch offene Umstellung auf „Nicht erreichbar“ (beide Updates auf einmal).
    for (id, r) in pushRecords where r.active.anyOn && r.active.cveMin == .off && (r.wanted == nil || isQuietMigration(r)) {
      var wanted = r.wanted ?? r.active
      wanted.cveMin = .high
      pushRecords[id]?.wanted = wanted
      pushRecords[id]?.quiet = true
      pushRecords[id]?.attempts = 0
      changed = true
    }
    if changed { savePushRecords() }
  }

  /// Bestand vor den Zertifikats-Hinweisen: Jeder Cluster mit einem Schalter an meldet sich einmal neu an, jetzt mit
  /// der Schwelle „ab 30 Tagen“ für Zertifikate (wie neue Cluster); auch die Voreinstellung bekommt sie. Angemeldet
  /// (`active`) bleibt sie aus, bis der Relay die neue Anmeldung angenommen hat. Still, wie die Schwelle für
  /// Sicherheitslücken (`quiet`).
  func migrateToCerts() {
    guard !env.defaults.bool(forKey: Self.certsMigratedKey) else { return }
    env.defaults.set(true, forKey: Self.certsMigratedKey)
    if pushDefaults.anyOn, pushDefaults.certMin == .off { pushDefaults.certMin = .d30 }
    var changed = false
    // Auch auf eine noch offene stille Umstellung (mehrere Updates auf einmal).
    for (id, r) in pushRecords where r.active.anyOn && r.active.certMin == .off && (r.wanted == nil || isQuietMigration(r)) {
      var wanted = r.wanted ?? r.active
      wanted.certMin = .d30
      pushRecords[id]?.wanted = wanted
      pushRecords[id]?.quiet = true
      pushRecords[id]?.attempts = 0
      changed = true
    }
    if changed { savePushRecords() }
  }

  /// Bestand vor den Hinweisen zu verschwundenen Nodes: Jeder Cluster mit einem Schalter an meldet sich einmal neu
  /// an, jetzt mit „Verschwundene Nodes“ an (wie neue Cluster); auch die Voreinstellung bekommt den Schalter.
  /// Angemeldet (`active`) bleibt er aus, bis der Relay die neue Anmeldung angenommen hat. Still (`quiet`).
  func migrateToNodes() {
    guard !env.defaults.bool(forKey: Self.nodesMigratedKey) else { return }
    env.defaults.set(true, forKey: Self.nodesMigratedKey)
    if pushDefaults.anyOn, !pushDefaults.nodeLost { pushDefaults.nodeLost = true }
    var changed = false
    // Auch auf eine noch offene stille Umstellung (mehrere Updates auf einmal).
    for (id, r) in pushRecords where r.active.anyOn && !r.active.nodeLost && (r.wanted == nil || isQuietMigration(r)) {
      var wanted = r.wanted ?? r.active
      wanted.nodeLost = true
      pushRecords[id]?.wanted = wanted
      pushRecords[id]?.quiet = true
      pushRecords[id]?.attempts = 0
      changed = true
    }
    if changed { savePushRecords() }
  }

  /// Bestand vor den Hinweisen zum Support-Ende: wie `migrateToNodes`, jetzt mit „Support-Ende“ an.
  func migrateToSupport() {
    guard !env.defaults.bool(forKey: Self.supportMigratedKey) else { return }
    env.defaults.set(true, forKey: Self.supportMigratedKey)
    if pushDefaults.anyOn, !pushDefaults.supportEnd { pushDefaults.supportEnd = true }
    var changed = false
    // Auch auf eine noch offene stille Umstellung (mehrere Updates auf einmal).
    for (id, r) in pushRecords where r.active.anyOn && !r.active.supportEnd && (r.wanted == nil || isQuietMigration(r)) {
      var wanted = r.wanted ?? r.active
      wanted.supportEnd = true
      pushRecords[id]?.wanted = wanted
      pushRecords[id]?.quiet = true
      pushRecords[id]?.attempts = 0
      changed = true
    }
    if changed { savePushRecords() }
  }

  /// Der offene Wunsch hat der Nutzer nicht ausgelöst (Umstellung beim Update, nachgeholte Schwelle): Er wird
  /// still und ohne Aufgeben nachgeholt. Eine eigene Wahl löscht den Vermerk (`setPush`).
  func isQuietMigration(_ r: PushRecord) -> Bool { r.quiet == true && r.wanted != nil }

  /// Hat der Relay eines Clusters die Schwelle abgelehnt, fragt die App einmal am Tag still neu (der Relay kann
  /// inzwischen aktualisiert sein). Nimmt er sie an, gilt die Schwelle wieder.
  static let noticesRetryInterval: TimeInterval = 24 * 3600

  func retryDeferredNotices() {
    let now = env.now()
    var changed = false
    func due(_ since: Date?) -> Bool { since.map { now.timeIntervalSince($0) >= Self.noticesRetryInterval } ?? false }
    for (id, r) in pushRecords where r.wanted == nil && (r.active.anyOn || r.hasDeferred) {
      var wanted = r.active
      var retry = false
      if due(r.noNoticesSince), let t = r.deferredCVE, t != .off {
        wanted.cveMin = t
        retry = true
      }
      if due(r.noCertNoticesSince), let t = r.deferredCert, t != .off {
        wanted.certMin = t
        retry = true
      }
      if due(r.noNodeNoticesSince), r.deferredNode == true {
        wanted.nodeLost = true
        retry = true
      }
      if due(r.noSupportNoticesSince), r.deferredSupport == true {
        wanted.supportEnd = true
        retry = true
      }
      guard retry else { continue }
      pushRecords[id]?.wanted = wanted
      pushRecords[id]?.quiet = true
      pushRecords[id]?.attempts = 0
      changed = true
    }
    if changed { savePushRecords() }
  }

  /// Der Relay dieses Clusters kennt „Nicht erreichbar“ und Schlafzeiten (ältere, selbst betriebene nicht).
  func silenceSupported(_ id: UUID) -> Bool { pushRecords[id]?.noSilence != true }

  /// Der Relay dieses Clusters kennt Hinweise (Schwelle für Sicherheitslücken).
  func noticesSupported(_ id: UUID) -> Bool { pushRecords[id]?.noNoticesSince == nil }

  /// Der Relay dieses Clusters kennt Zertifikats-Hinweise (Schwelle für Zertifikate); ein Relay, der nur `cve`
  /// kennt, lehnt sie ab.
  func certNoticesSupported(_ id: UUID) -> Bool { pushRecords[id]?.noCertNoticesSince == nil }

  /// Der Relay dieses Clusters kennt Hinweise zu verschwundenen Nodes (`notice_min.node`).
  func nodeNoticesSupported(_ id: UUID) -> Bool { pushRecords[id]?.noNodeNoticesSince == nil }

  /// Der Relay dieses Clusters kennt Hinweise zum Support-Ende (`notice_min.support`).
  func supportNoticesSupported(_ id: UUID) -> Bool { pushRecords[id]?.noSupportNoticesSince == nil }

  /// Die App spricht für diesen Cluster mit dem Relay: angemeldet, mindestens ein Schalter an.
  private func relayActive(_ id: UUID) -> Bool {
    guard env.push != nil, record(id) != nil, let r = pushRecords[id] else { return false }
    return r.active.anyOn && r.clusterID != nil && r.noSilence != true
  }

  /// Ob die Cluster-Seite den Abschnitt „Schlafzeiten“ zeigt.
  func sleepAvailable(_ id: UUID) -> Bool { relayActive(id) }

  func sleepSchedule(of id: UUID) -> SleepSchedule? { relayStates[id]?.sleep }

  /// Was über einen Cluster ohne Verbindung bekannt ist; `nil`, wenn er verbunden ist, aus einem anderen
  /// Grund nicht lesbar ist oder die App den Relay für ihn nicht fragt.
  func silenceInfo(of id: UUID, now: Date) -> SilenceInfo? {
    guard case .noConnection = state(of: id) else { return nil }
    #if DEBUG
      if let until = sleepingPreview[id] { return .sleeping(until: until) }
    #endif
    guard relayActive(id) else { return nil }
    return SilenceInfo(state: relayStates[id], now: now)
  }

  /// Stand aller Cluster lesen (Vordergrund, Ziehen).
  func refreshRelayStates() async {
    for c in clusters { await refreshRelayState(c.id) }
  }

  /// Stand eines Clusters beim Relay lesen und vorhalten. Fehler bleiben still: Dann gilt der letzte
  /// bekannte Stand. `force`: aus Anlass (Verbindung verloren, Schlafzeit geändert), sonst höchstens einmal
  /// je `relayStateInterval`; nie öfter als einmal je Sekunde (jede Unterschrift gilt beim Relay einmal).
  func refreshRelayState(_ id: UUID, force: Bool = false) async {
    guard relayActive(id), let push = env.push, let cid = pushRecords[id]?.clusterID else { return }
    let now = env.now()
    if let last = relayStateReadAt[id] {
      let since = now.timeIntervalSince(last)
      if since >= 0, since < (force ? 1 : Self.relayStateInterval) { return }
    }
    relayStateReadAt[id] = now
    let epoch = sleepWrites[id] ?? 0
    guard let entry = try? await push.vault.entry(clusterID: cid), let device = try? await push.vault.deviceID(),
      let state = try? await push.relay.state(entry.config, deviceID: device)
    else { return }
    // Inzwischen wurde die Schlafzeit gespeichert: Diese Antwort ist älter und zählt nicht.
    guard relayActive(id), pushRecords[id]?.clusterID == cid, (sleepWrites[id] ?? 0) == epoch else { return }
    relayStates[id] = state
    saveRelayStates()
  }

  /// Schlafzeit des Clusters setzen (`nil`: keine). Sie gilt für alle Geräte. `false`: Der Relay hat sie
  /// nicht übernommen; die bisherige bleibt, der Grund steht in `pushProblem`.
  @discardableResult
  func setSleep(_ schedule: SleepSchedule?, for id: UUID) async -> Bool {
    guard relayActive(id), let push = env.push, let cid = pushRecords[id]?.clusterID else { return false }
    do {
      guard let entry = try await push.vault.entry(clusterID: cid) else { throw PushError.invalidConfig }
      let device = try await push.vault.deviceID()
      if let schedule {
        try await push.relay.putSleep(entry.config, deviceID: device, schedule: schedule)
      } else {
        try await push.relay.deleteSleep(entry.config, deviceID: device)
      }
    } catch {
      pushProblem = Self.problem(for: error)
      return false
    }
    guard record(id) != nil else { return true }
    sleepWrites[id, default: 0] += 1
    // Sofort zeigen, dann den Stand des Relays nachlesen (ohne bekannten Stand nur nachlesen: Eine
    // erfundene letzte Meldung stünde sonst als „nicht erreichbar seit …“ da).
    if var state = relayStates[id] {
      state.sleep = schedule
      relayStates[id] = state
      saveRelayStates()
    }
    relayStateReadAt[id] = nil
    await refreshRelayState(id, force: true)
    // Kein Stand bekannt und das Nachlesen scheiterte: die gespeicherte Schlafzeit trotzdem zeigen.
    if relayStates[id] == nil, record(id) != nil {
      relayStates[id] = ClusterRelayState(sleep: schedule, lastReport: env.now(), signedOff: nil)
      saveRelayStates()
    }
    return true
  }

  func forgetRelayState(_ id: UUID) {
    relayStates[id] = nil
    relayStateReadAt[id] = nil
    sleepWrites[id] = nil
    saveRelayStates()
  }
}

/// Zeile für einen Cluster ohne Verbindung: „schläft bis Mo 07:00“, „abgemeldet seit 14:32“ …
enum SilenceText {
  static func line(_ info: SilenceInfo, now: Date, timeZone: TimeZone = .current, language: String? = nil) -> String {
    func t(_ d: Date) -> String { time(d, now: now, timeZone: timeZone, language: language) }
    switch info {
    case .sleeping(let until): return L10n.format("silence.sleeping %@", t(until), language: language)
    case .signedOff(let since): return L10n.format("silence.signedOff %@", t(since), language: language)
    case .unreachable(let since): return L10n.format("silence.unreachable %@", t(since), language: language)
    case .overslept(let since): return L10n.format("silence.overslept %@", t(since), language: language)
    }
  }

  /// „07:00“, an einem anderen Tag als heute „Mo 07:00“ (Uhrzeit des Telefons, 24 Stunden).
  static func time(_ d: Date, now: Date, timeZone: TimeZone = .current, language: String? = nil) -> String {
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = timeZone
    let c = cal.dateComponents([.weekday, .hour, .minute], from: d)
    let clock = String(format: "%02d:%02d", c.hour ?? 0, c.minute ?? 0)
    if cal.isDate(d, inSameDayAs: now) { return clock }
    let lang = language.map { Locale.Language(identifier: $0) } ?? Locale.current.language
    let de = lang.languageCode == .german
    // Mehr als sechs Tage entfernt: mit Datum, sonst wäre der Wochentag mehrdeutig.
    if abs(d.timeIntervalSince(now)) > 6 * 86_400 {
      let dm = cal.dateComponents([.day, .month], from: d)
      let months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"]
      let date = de ? String(format: "%02d.%02d.", dm.day ?? 1, dm.month ?? 1) : "\(dm.day ?? 1) \(months[((dm.month ?? 1) - 1) % 12])"
      return "\(date) \(clock)"
    }
    let days = de ? ["So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"] : ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"]
    return "\(days[((c.weekday ?? 1) - 1) % 7]) \(clock)"
  }
}
