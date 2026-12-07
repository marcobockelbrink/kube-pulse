import CryptoKit
import Foundation
import KubePulseKit
import SwiftUI

// MARK: Abhängigkeiten (in Tests ersetzbar)

/// Gespeicherter Cluster: Einrichtung (nicht geheim) plus Anzeige-Angaben zur
/// Geräte-Registrierung. Schlüssel, Kette und Tokens liegen in der Keychain.
struct ClusterRecord: Codable, Identifiable, Sendable {
  var config: ClusterConfig
  /// Lokaler Zeitpunkt der letzten Registrierung (Beginn der Kettenlaufzeit).
  var enrolledAt: Date
  /// Ablauf des Gerätezertifikats.
  var deviceNotAfter: Date
  /// Name aus dem ID-Token (ungeprüft, nur Anzeige); nie protokollieren.
  var signedInAs: String?

  var id: UUID { config.id }

  /// Ab Tag 20 der Kettenlaufzeit um eine neue Anmeldung bitten.
  static let renewalAfter: TimeInterval = 20 * 86_400

  func needsRenewal(now: Date) -> Bool {
    now >= enrolledAt.addingTimeInterval(Self.renewalAfter)
  }
}

/// Liste der Cluster (nicht geheim).
protocol ClusterStore: Sendable {
  func load() throws -> [ClusterRecord]
  func save(_ records: [ClusterRecord]) throws
}

/// Frische Anmeldung (`prompt=login`) im Browser; liefert die Tokens.
protocol LoginProvider {
  @MainActor func login(issuer: URL, clientID: String) async throws -> Tokens
}

/// Abbruch der Anmeldung durch den Nutzer (keine Fehlermeldung).
struct LoginCancelled: Error {}

/// Face ID bzw. Gerätecode.
protocol OwnerAuthenticator: Sendable {
  func authenticate(reason: String) async -> Bool
}

struct AppEnvironment {
  var clusterStore: any ClusterStore
  /// Keychain (Tokens je Issuer, Kette je Cluster).
  var secrets: any TokenStorage
  var keys: any DeviceKeyProvider
  var login: any LoginProvider
  var enroller: @Sendable (ClusterConfig) -> any DeviceEnroller
  /// `nil`: keine Verbindungen (Tests, Vorschau).
  var pulseSource: (@Sendable (ClusterConfig, DeviceIdentity) -> any PulseSource)?
  /// OIDC-Client je Issuer und Client-ID (in der App mit der einen geteilten Sitzung).
  var oidcClient: @Sendable (_ issuer: URL, _ clientID: String) throws -> OIDCClient
  var ownerAuth: any OwnerAuthenticator
  var defaults: UserDefaults
  var now: @Sendable () -> Date
}

/// Wartet auf Bestätigung; bis dahin ist nichts gespeichert oder kontaktiert.
struct PendingCluster: Identifiable, Sendable {
  /// Blockiert die Übernahme.
  enum Conflict: Equatable, Sendable {
    /// Der Issuer ist schon mit einer anderen Client-ID eingerichtet (Tokens gelten je Issuer).
    case clientIDMismatch(issuerHost: String)
  }

  /// Deutlicher Hinweis vor der Bestätigung (Link kann von Fremden stammen).
  enum Warning: Equatable, Sendable {
    /// Der Link nutzt eine bestehende Anmeldung und schickt sie an einen neuen Server.
    case sharedLogin(issuerHost: String, agentHost: String)
    /// Registrierung läuft über einen anderen Host als der Puls.
    case enrollHostDiffers(agentHost: String, enrollHost: String)
  }

  let config: ClusterConfig
  /// SHA-256 der Server-CA (DER), Hex in Gruppen.
  let fingerprint: String
  let agentHost: String
  let enrollHost: String
  let issuerHost: String
  let conflict: Conflict?
  let warnings: [Warning]
  var id: UUID { config.id }

  /// - Parameter existing: bereits eingerichtete Cluster (für Konflikte und Warnungen).
  init(config: ClusterConfig, existing: [ClusterRecord] = []) {
    self.config = config
    fingerprint = Self.fingerprint(config.serverCADER)
    agentHost = Self.host(config.addr)
    enrollHost = Self.host(config.enrollAddr)
    issuerHost = config.issuer.host() ?? config.issuer.absoluteString
    let sameIssuer = existing.filter { $0.config.issuer == config.issuer }
    conflict = sameIssuer.contains { $0.config.clientID != config.clientID }
      ? .clientIDMismatch(issuerHost: issuerHost) : nil
    var w: [Warning] = []
    if !sameIssuer.isEmpty { w.append(.sharedLogin(issuerHost: issuerHost, agentHost: agentHost)) }
    if enrollHost != agentHost { w.append(.enrollHostDiffers(agentHost: agentHost, enrollHost: enrollHost)) }
    warnings = w
  }

  /// Host aus `host:port` bzw. `[v6]:port` (die Einrichtung hat das Format geprüft).
  static func host(_ addr: String) -> String {
    if addr.hasPrefix("["), let close = addr.firstIndex(of: "]") {
      return String(addr[addr.index(after: addr.startIndex)..<close])
    }
    guard let colon = addr.lastIndex(of: ":") else { return addr }
    return String(addr[..<colon])
  }

  /// „AB:CD:…“, 8 Bytes je Zeile.
  static func fingerprint(_ der: Data) -> String {
    let bytes = SHA256.hash(data: der).map { String(format: "%02X", $0) }
    return stride(from: 0, to: bytes.count, by: 8)
      .map { bytes[$0..<min($0 + 8, bytes.count)].joined(separator: ":") }
      .joined(separator: "\n")
  }
}

enum BusyStep: Equatable { case signingIn, registering, removing }

/// Client-ID je Issuer für die Token-Erneuerung (von TokenManager aus jedem Thread gelesen).
final class ClientIDs: @unchecked Sendable {
  private let lock = NSLock()
  private var map: [String: String] = [:]
  func set(_ clientID: String, for issuer: URL) { lock.lock(); map[issuer.absoluteString] = clientID; lock.unlock() }
  func get(_ issuer: URL) -> String? { lock.lock(); defer { lock.unlock() }; return map[issuer.absoluteString] }
  func remove(_ issuer: URL) { lock.lock(); map[issuer.absoluteString] = nil; lock.unlock() }
}

struct UnknownIssuer: Error {}

private func overallLight(_ states: [ClusterState], now: Date) -> Light { overall(states, now: now) }

// MARK: AppModel

@MainActor
final class AppModel: ObservableObject {
  @Published private(set) var clusters: [ClusterRecord] = []
  @Published private(set) var states: [UUID: ClusterState] = [:]
  @Published private(set) var pendingAdd: PendingCluster?
  @Published private(set) var busy: BusyStep?
  @Published var errorMessage: String?
  @Published private(set) var isLocked: Bool
  @Published var lockEnabled: Bool {
    didSet {
      env.defaults.set(lockEnabled, forKey: Self.lockKey)
      if !lockEnabled { isLocked = false }
    }
  }

  static let lockKey = "lockEnabled"

  private let env: AppEnvironment
  /// Eine Instanz für Watcher und Registrierung (serialisiert Schlüsselvorgänge).
  let enrollment: DeviceEnrollment
  let tokens: TokenManager
  private let clientIDs = ClientIDs()
  private var watchers: [UUID: PulseWatcher] = [:]
  private var subscriptions: [UUID: Task<Void, Never>] = [:]
  private var active = false
  private var unlocking = false
  /// Kaltstart oder Rückkehr aus dem Hintergrund: Watcher starten und Face ID
  /// einmal automatisch abfragen. Ein Wechsel inactive → active (Kontrollzentrum,
  /// Face-ID-Abfrage selbst) startet nichts neu und fragt nicht erneut.
  private var resumed = true
  /// Anzahl der Watcher-Starts (für Tests).
  private(set) var watcherStarts = 0

  init(environment env: AppEnvironment) {
    self.env = env
    enrollment = DeviceEnrollment(keys: env.keys, store: env.secrets, now: env.now, enroller: env.enroller)
    let ids = clientIDs
    let factory = env.oidcClient
    tokens = TokenManager(storage: env.secrets, now: env.now) { issuer in
      guard let clientID = ids.get(issuer) else { throw UnknownIssuer() }
      return try factory(issuer, clientID)
    }
    let lock = env.defaults.object(forKey: Self.lockKey) as? Bool ?? true
    lockEnabled = lock
    isLocked = lock
    do {
      clusters = try env.clusterStore.load()
    } catch {
      errorMessage = L10n.string("error.loadClusters")
    }
    for c in clusters { clientIDs.set(c.config.clientID, for: c.config.issuer) }
  }

  // MARK: Ampel

  var overall: Light { overall(at: env.now()) }

  func overall(at now: Date) -> Light {
    overallLight(clusters.map { state(of: $0.id) }, now: now)
  }

  func state(of id: UUID) -> ClusterState { states[id] ?? .noConnection }

  func summary(of id: UUID, now: Date) -> ClusterSummary { ClusterSummary(state: state(of: id), now: now) }

  /// Cluster, schlimmster zuerst (dann nach Name).
  func rows(now: Date) -> [ClusterRecord] {
    clusters.sorted { a, b in
      let la = light(of: state(of: a.id), now: now), lb = light(of: state(of: b.id), now: now)
      if la != lb { return la > lb }
      return a.config.name.localizedStandardCompare(b.config.name) == .orderedAscending
    }
  }

  func record(_ id: UUID) -> ClusterRecord? { clusters.first { $0.id == id } }

  /// Client-ID, mit der Tokens dieses Issuers erneuert und widerrufen werden.
  func clientID(for issuer: URL) -> String? { clientIDs.get(issuer) }

  /// Für Tests und die Vorschau.
  func setState(_ state: ClusterState, for id: UUID) { states[id] = state }

  // MARK: Hinzufügen

  /// Einrichtungs-Link (`kubepulse://add?…`). Zeigt nur die Bestätigung; gespeichert
  /// und kontaktiert wird erst nach `confirmAdd()`. Das Schema kann jede App und
  /// jede Webseite öffnen, daher nie ohne Bestätigung übernehmen.
  func add(from url: URL) { add(link: url.absoluteString) }

  func add(link: String) {
    guard busy == nil else { return }
    // Eine offene Bestätigung nie still ersetzen (fremder Link könnte sie austauschen).
    if pendingAdd != nil {
      errorMessage = L10n.string("error.pendingOpen")
      return
    }
    let config: ClusterConfig
    do {
      config = try SetupLink.parse(link.trimmingCharacters(in: .whitespacesAndNewlines))
    } catch {
      errorMessage = L10n.string("error.invalidLink")
      return
    }
    if clusters.contains(where: { $0.config.addr == config.addr && $0.config.issuer == config.issuer }) {
      errorMessage = L10n.format("error.duplicate %@", config.addr)
      return
    }
    pendingAdd = PendingCluster(config: config, existing: clusters)
  }

  func cancelAdd() {
    guard busy == nil else { return }
    pendingAdd = nil
  }

  /// Nach Bestätigung der angezeigten Bestätigung `id`: frische Anmeldung, Gerät
  /// registrieren, Cluster speichern. Andere `id` oder Konflikt: nichts geschieht.
  func confirmAdd(_ id: UUID) async {
    guard let pending = pendingAdd, pending.id == id, pending.conflict == nil, busy == nil else { return }
    let config = pending.config
    busy = .signingIn
    defer { busy = nil }
    do {
      let t = try await env.login.login(issuer: config.issuer, clientID: config.clientID)
      busy = .registering
      let notAfter = try await enrollment.enrollDevice(config: config, accessToken: t.accessToken)
      let record = ClusterRecord(
        config: config, enrolledAt: env.now(), deviceNotAfter: notAfter, signedInAs: IDTokenName.parse(t.idToken))
      do {
        try await tokens.store(t, issuer: config.issuer)
        try env.clusterStore.save(clusters + [record])
      } catch {
        try? await enrollment.removeIdentity(for: config.id)
        if !clusters.contains(where: { $0.config.issuer == config.issuer }) {
          // Nur für den Widerruf; danach ist der Issuer wieder unbekannt.
          clientIDs.set(config.clientID, for: config.issuer)
          _ = try? await tokens.logout(issuer: config.issuer)
          clientIDs.remove(config.issuer)
        }
        throw error
      }
      // Erst nach Registrierung und gespeicherten Tokens gilt die Client-ID.
      clientIDs.set(config.clientID, for: config.issuer)
      clusters.append(record)
      pendingAdd = nil
      if active { startWatcher(record) }
    } catch is LoginCancelled {
      // Bestätigung bleibt offen, kein Fehler.
    } catch {
      errorMessage = UserMessage.text(for: error)
    }
  }

  // MARK: Erneuern

  /// Frische Anmeldung beim Issuer des gewählten Clusters und neue Registrierung
  /// **nur** dieses Clusters (keine anderen ungefragt, auch nicht bei gleichem Issuer).
  func renew(_ id: UUID) async {
    guard let target = record(id), busy == nil else { return }
    let config = target.config
    busy = .signingIn
    defer { busy = nil }
    do {
      let t = try await env.login.login(issuer: config.issuer, clientID: config.clientID)
      busy = .registering
      await stopWatcher(id)
      let notAfter = try await enrollment.enrollDevice(config: config, accessToken: t.accessToken)
      try await tokens.store(t, issuer: config.issuer)
      clientIDs.set(config.clientID, for: config.issuer)
      if let i = clusters.firstIndex(where: { $0.id == id }) {
        clusters[i].enrolledAt = env.now()
        clusters[i].deviceNotAfter = notAfter
        clusters[i].signedInAs = IDTokenName.parse(t.idToken) ?? clusters[i].signedInAs
      }
      try env.clusterStore.save(clusters)
      // Neue Tokens gelten für alle Cluster des Issuers: deren Watcher neu starten.
      for c in clusters where c.config.issuer == config.issuer { restartWatcher(c.id) }
    } catch is LoginCancelled {
      restartWatcher(id)
    } catch {
      errorMessage = UserMessage.text(for: error)
      restartWatcher(id)
    }
  }

  // MARK: Entfernen

  /// Löscht Schlüssel und Kette des Clusters und – war es der letzte Cluster
  /// seines Issuers – meldet beim Issuer ab (Widerruf) und löscht die Tokens.
  func remove(_ id: UUID) async {
    guard let target = record(id), busy == nil else { return }
    busy = .removing
    defer { busy = nil }
    await stopWatcher(id)
    do {
      try await enrollment.removeIdentity(for: id)
    } catch {
      errorMessage = UserMessage.text(for: error)
      if active { startWatcher(target) }
      return
    }
    discardWatcher(id)
    let remaining = clusters.filter { $0.id != id }
    clusters = remaining
    states[id] = nil
    do {
      try env.clusterStore.save(remaining)
    } catch {
      errorMessage = L10n.string("error.saveClusters")
    }
    if !remaining.contains(where: { $0.config.issuer == target.config.issuer }) {
      do {
        _ = try await tokens.logout(issuer: target.config.issuer)
        clientIDs.remove(target.config.issuer)
      } catch {
        errorMessage = UserMessage.text(for: error)
      }
    }
  }

  // MARK: Lebenszyklus und Sperre

  /// Nur beim Kaltstart und nach dem Hintergrund: Watcher starten und (gesperrt)
  /// einmal Face ID abfragen. Sonst nichts – sonst löste die Face-ID-Abfrage
  /// selbst (inactive → active) eine Schleife aus. Liefert die Abfrage (Tests).
  @discardableResult
  func sceneBecameActive() -> Task<Void, Never>? {
    active = true
    guard resumed else { return nil }
    resumed = false
    for c in clusters { startWatcher(c) }
    guard isLocked else { return nil }
    return Task { await unlock() }
  }

  func sceneEnteredBackground() {
    active = false
    resumed = true
    for w in watchers.values { Task { await w.stop() } }
    if lockEnabled { isLocked = true }
  }

  func unlock() async {
    guard isLocked, !unlocking else { return }
    unlocking = true
    defer { unlocking = false }
    if await env.ownerAuth.authenticate(reason: L10n.string("lock.reason")) { isLocked = false }
  }

  /// Ausschalten der Sperre nur nach Face ID / Gerätecode.
  func setLockEnabled(_ on: Bool) async {
    if on { lockEnabled = true; return }
    if await env.ownerAuth.authenticate(reason: L10n.string("lock.disableReason")) { lockEnabled = false }
  }

  // MARK: Watcher

  private func startWatcher(_ record: ClusterRecord) {
    guard let w = watcher(for: record) else { return }
    watcherStarts += 1
    Task { await w.start() }
  }

  private func restartWatcher(_ id: UUID) {
    guard active, let r = record(id) else { return }
    startWatcher(r)
  }

  private func stopWatcher(_ id: UUID) async {
    guard let w = watchers[id] else { return }
    await w.stop()
  }

  private func discardWatcher(_ id: UUID) {
    subscriptions[id]?.cancel()
    subscriptions[id] = nil
    watchers[id] = nil
  }

  private func watcher(for record: ClusterRecord) -> PulseWatcher? {
    if let w = watchers[record.id] { return w }
    guard let source = env.pulseSource else { return nil }
    let config = record.config, enrollment = enrollment, tokens = tokens
    let w = PulseWatcher(
      connect: {
        let device = try await enrollment.identity(for: config.id)
        return source(config, device)
      },
      accessToken: { force in try await tokens.accessToken(issuer: config.issuer, forceRefresh: force) })
    watchers[record.id] = w
    let id = record.id
    subscriptions[id] = Task { [weak self] in
      for await s in await w.states() {
        guard let self else { return }
        self.states[id] = s
      }
    }
    return w
  }

  // MARK: Vorschau (nur Debug)

  #if DEBUG
    func setPendingForPreview(_ p: PendingCluster?) { pendingAdd = p.map { PendingCluster(config: $0.config, existing: clusters) } }
  #endif
}

// MARK: Anzeige eines Clusters

/// Aufbereiteter Zustand eines Clusters für Übersicht und Detail.
struct ClusterSummary {
  let state: ClusterState
  let light: Light
  let pulse: Kubepulse_V1_Pulse?
  let receivedAt: Date?
  let isStale: Bool

  init(state: ClusterState, now: Date) {
    self.state = state
    light = KubePulseKitLight.of(state, now: now)
    if case .live(let p, let at) = state {
      pulse = p
      receivedAt = at
      isStale = KubePulseKitLight.stale(p, at, now)
    } else {
      pulse = nil
      receivedAt = nil
      isStale = false
    }
  }

  var notReadyNodes: [Kubepulse_V1_NotReadyNode] { pulse?.notReadyNodes ?? [] }
  var crashingPods: [Kubepulse_V1_CrashingPod] { pulse?.crashingPods ?? [] }
  /// Crashende Pods, die der Agent nicht mehr aufgelistet hat (Liste höchstens 20).
  var hiddenCrashingPods: Int { max(0, Int(pulse?.podsCrashing ?? 0) - crashingPods.count) }
  var hiddenNotReadyNodes: Int {
    guard let p = pulse else { return 0 }
    return max(0, Int(p.nodesTotal - p.nodesReady) - notReadyNodes.count)
  }

  /// Kurzer Grund („1 Node nicht bereit“, „Keine Verbindung“ …).
  func reason(language: String? = nil) -> String {
    switch state {
    case .noConnection: return L10n.string("state.noConnection", language: language)
    case .loginRequired: return L10n.string("state.loginRequired", language: language)
    case .deviceExpired: return L10n.string("state.deviceExpired", language: language)
    case .notAuthorized: return L10n.string("state.notAuthorized", language: language)
    case .live(let p, _):
      if isStale { return L10n.string("state.stale", language: language) }
      switch light {
      case .red:
        if p.nodesTotal <= 0 { return L10n.string("reason.noNodes", language: language) }
        return L10n.format("reason.nodesNotReady %lld", Int(max(1, p.nodesTotal - p.nodesReady)), language: language)
      case .yellow:
        return L10n.format("reason.podsCrashing %lld", Int(p.podsCrashing), language: language)
      case .green:
        return L10n.format("reason.nodesReady %lld %lld", Int(p.nodesReady), Int(p.nodesTotal), language: language)
      case .grey:
        return L10n.string("state.unknown", language: language)
      }
    }
  }
}

/// Zugriff auf die Kit-Funktionen ohne Namenskonflikt mit Eigenschaften.
private enum KubePulseKitLight {
  static func of(_ s: ClusterState, now: Date) -> Light { light(of: s, now: now) }
  static func stale(_ p: Kubepulse_V1_Pulse, _ at: Date, _ now: Date) -> Bool {
    isStale(receivedAt: at, intervalSeconds: p.intervalSeconds, now: now)
  }
}

// MARK: ID-Token (nur Anzeige)

/// Liest den Anzeigenamen aus dem ID-Token, **ohne** Signaturprüfung – nur für
/// „Angemeldet als“. Nie für Entscheidungen verwenden, nie protokollieren.
enum IDTokenName {
  static func parse(_ idToken: String?) -> String? {
    guard let parts = idToken?.split(separator: ".", omittingEmptySubsequences: false), parts.count == 3 else {
      return nil
    }
    var b64 = parts[1].replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
    while b64.count % 4 != 0 { b64 += "=" }
    guard let data = Data(base64Encoded: b64),
      let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
    else { return nil }
    for claim in ["preferred_username", "email", "name"] {
      if let v = obj[claim] as? String {
        let clean = String(v.unicodeScalars.filter { !$0.properties.isWhitespace || $0 == " " }
          .filter { $0.properties.generalCategory != .control && $0.properties.generalCategory != .format }
          .prefix(64).map(Character.init))
        if !clean.trimmingCharacters(in: .whitespaces).isEmpty { return clean }
      }
    }
    return nil
  }
}
