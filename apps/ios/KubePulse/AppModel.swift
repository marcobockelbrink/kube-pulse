import CryptoKit
import Combine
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
  /// Nur Einladung: letzter Verlängerungsversuch (lokale Uhr; höchstens einer am Tag).
  var inviteRenewAttemptAt: Date? = nil

  var id: UUID { config.id }

  /// Ab Tag 20 der Kettenlaufzeit um eine neue Anmeldung bitten.
  static let renewalAfter: TimeInterval = 20 * 86_400

  /// Nur OIDC: eingeladene Geräte verlängern selbst (ohne Anmeldung).
  func needsRenewal(now: Date) -> Bool {
    !config.isInvite && now >= enrolledAt.addingTimeInterval(Self.renewalAfter)
  }

  /// Einladung: Verlängern ist fällig, wenn weniger als 20 Tage übrig sind und der letzte
  /// Versuch mindestens einen Tag zurückliegt (auch bei zurückgestellter Uhr).
  func inviteRenewalDue(now: Date) -> Bool {
    guard config.isInvite, deviceNotAfter.timeIntervalSince(now) < Self.inviteRenewBefore else { return false }
    guard let last = inviteRenewAttemptAt else { return true }
    return abs(now.timeIntervalSince(last)) >= Self.inviteRenewEvery
  }

  /// Verlängern, sobald weniger als 20 Tage übrig sind …
  static let inviteRenewBefore: TimeInterval = 20 * 86_400
  /// … höchstens einmal am Tag (der Agent erlaubt eine Verlängerung je 10 Minuten).
  static let inviteRenewEvery: TimeInterval = 86_400
}

/// Liste der Cluster (nicht geheim).
protocol ClusterStore: Sendable {
  /// Gibt es die Ablage schon? Fehlt sie, ist die App neu installiert (oder
  /// die Liste gelöscht): dann vor allem anderen die Keychain leeren.
  func exists() -> Bool
  func load() throws -> [ClusterRecord]
  func save(_ records: [ClusterRecord]) throws
}

/// Frische Anmeldung (`prompt=login`) im Browser; liefert die Tokens.
/// `signer`: DPoP mit dem Schlüssel des Issuers (`dpop_jkt`, Nachweis beim
/// Code-Tausch). Ungebundene Tokens kommen mit `isBound == false` zurück; ob sie
/// gelten, entscheidet `AppModel` (Warnung und Zustimmung je Issuer).
protocol LoginProvider {
  @MainActor func login(issuer: URL, clientID: String, signer: DPoPSigner) async throws -> Tokens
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
  /// Leert alle Keychain-Einträge der App (`KeychainWipe`); bei Neuinstallation.
  var wipeSecrets: @Sendable () throws -> Void
  /// Verlauf aller Cluster (eine Instanz je App).
  var eventLog: EventLog
  /// Agent-Verlauf (`ListEvents`); `nil`: kein Abruf (Tests, Vorschau).
  var eventSource: (@Sendable (ClusterConfig, DeviceIdentity) -> any EventHistorySource)?
  /// Anlaufzeit und Wartungsfrist (`GetClusterSettings`, `SetClusterSettings`); `nil`: kein Abruf (Tests, Vorschau).
  var settings: (@Sendable (ClusterConfig, DeviceIdentity) -> any ClusterSettingsSource)? = nil
  /// Push; `nil`: Build ohne Push (Debug), Demo, Tests ohne Push.
  var push: PushEnvironment? = nil
  /// Stand für die Widgets; `nil` in Demo und Tests.
  var widgets: WidgetPublisher? = nil
  /// Holt die Server-CA für v2-Einrichtungs-Links (nur bei der Einrichtung).
  var serverCAFetcher: any ServerCAFetcher = TLSServerCAFetcher()
  /// Einlösen, Verlängern und Probeaufruf eingeladener Geräte.
  var invitations: @Sendable (ClusterConfig, DeviceIdentity?) -> any InvitationAPI = { AgentConnection(config: $0, device: $1) }
}

/// Angaben der Cluster-Einstellungen (nur Anzeige).
struct ClusterSettingsInfo: Equatable {
  /// OIDC: Host des Anmeldedienstes; Einladung: „Per Einladung als <Person>“.
  var access: String
  /// Nur Einladung: die ersten 8 Zeichen der Geräte-Kennung (nie vollständig).
  var deviceID: String?
  var certificateExpiry: Date
  /// Nur OIDC: Seriennummer des Gerätezertifikats (für `kubepulse device revoke`);
  /// `nil`, solange nicht geladen.
  var serial: String?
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
  /// SHA-256 der Server-CA (DER) aus dem Link; bei v2 ist `config.serverCADER` noch leer.
  let caSHA256: Data
  /// `caSHA256` als Hex in Gruppen.
  let fingerprint: String
  let agentHost: String
  let enrollHost: String
  let issuerHost: String
  let conflict: Conflict?
  let warnings: [Warning]
  /// Nur Einladung (v3): Einladungs-ID und Code; nie anzeigen oder protokollieren.
  let invite: ParsedSetupLink.Invite?
  /// Nur Einladung: entzogener eingeladener Cluster am selben Agenten, den diese Einladung ersetzt.
  let replaces: UUID?
  var id: UUID { config.id }

  /// Person aus dem Link (`as`), nur Anzeige vor dem Einlösen; maßgeblich ist danach die
  /// Antwort des Agenten.
  var invitePerson: String? { invite?.person }
  /// Nur beim Ersetzen: Name des entzogenen Clusters.
  let replacesName: String?
  /// Nur beim Ersetzen: Die Server-CA aus dem Link (Fingerabdruck) ist nicht die bisherige.
  let caChanged: Bool
  /// „Ersetzt den Cluster „…“ …“; leer ohne Ersetzen.
  var replaceLine: String { replacesName.map { L10n.format("invite.replaces %@", $0) } ?? "" }
  /// „Zugang als anna (Einladung)“; leer bei OIDC.
  var accessLine: String { invitePerson.map { L10n.format("invite.accessAs %@", $0) } ?? "" }

  /// Einladung (v3): vorläufige Einrichtung bis zum Einlösen (ohne Aussteller, Geräte-Kennung
  /// noch leer, Server-CA wird bei der Bestätigung geholt).
  init(invite: ParsedSetupLink.Invite, link: ParsedSetupLink, replaces old: ClusterRecord?) {
    let config = ClusterConfig(
      name: link.name, addr: link.addr, enrollAddr: link.enrollAddr,
      access: .invite(person: invite.person, deviceID: ""), serverCADER: Data())
    self.config = config
    caSHA256 = link.caSHA256
    fingerprint = Self.fingerprint(sha256: link.caSHA256)
    agentHost = Self.host(config.addr)
    enrollHost = Self.host(config.enrollAddr)
    issuerHost = ""
    conflict = nil
    warnings = enrollHost != agentHost ? [.enrollHostDiffers(agentHost: agentHost, enrollHost: enrollHost)] : []
    self.invite = invite
    replaces = old?.id
    replacesName = old?.config.name
    caChanged = old.map { Data(SHA256.hash(data: $0.config.serverCADER)) != link.caSHA256 } ?? false
  }

  /// - Parameter existing: bereits eingerichtete Cluster (für Konflikte und Warnungen).
  /// - Parameter caSHA256: Fingerabdruck aus dem Link; `nil` = aus `config.serverCADER` berechnen.
  init(config: ClusterConfig, existing: [ClusterRecord] = [], caSHA256: Data? = nil) {
    invite = nil
    replaces = nil
    replacesName = nil
    caChanged = false
    self.config = config
    self.caSHA256 = caSHA256 ?? Data(SHA256.hash(data: config.serverCADER))
    fingerprint = Self.fingerprint(sha256: self.caSHA256)
    agentHost = Self.host(config.addr)
    enrollHost = Self.host(config.enrollAddr)
    let oidc = config.oidc
    issuerHost = oidc.map { $0.issuer.host() ?? $0.issuer.absoluteString } ?? ""
    let sameIssuer = oidc.map { o in existing.filter { $0.config.oidc?.issuer == o.issuer } } ?? []
    conflict = sameIssuer.contains { $0.config.oidc?.clientID != oidc?.clientID }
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
  static func fingerprint(_ der: Data) -> String { fingerprint(sha256: Data(SHA256.hash(data: der))) }

  static func fingerprint(sha256: Data) -> String {
    let bytes = sha256.map { String(format: "%02X", $0) }
    return stride(from: 0, to: bytes.count, by: 8)
      .map { bytes[$0..<min($0 + 8, bytes.count)].joined(separator: ":") }
      .joined(separator: "\n")
  }
}

/// Warnung: Der Anmeldedienst bindet Tokens nicht an das Gerät (kein DPoP).
struct UnboundPrompt: Identifiable, Equatable, Sendable {
  /// ID der wartenden Bestätigung (`PendingCluster.id`).
  let id: UUID
  let issuerHost: String
}

enum BusyStep: Equatable { case signingIn, registering, removing }

/// Sichtbarer Fortschritt nach „Weiter zur Anmeldung“ bzw. „Neu anmelden“.
enum AddProgress: Equatable, Sendable {
  /// v2-Link: Server-CA wird beim Agenten geholt und gegen den Fingerabdruck geprüft.
  case checkingServer
  /// Browser-Anmeldung läuft (ab dem Tippen, auch während das Blatt offen ist).
  case signingIn
  /// Rücksprung aus dem Browser ist da, Tokens geholt.
  case signedIn
  /// Gerät wird beim Agenten registriert.
  case registering
  case done
  /// Allgemeine, verständliche Meldung (`UserMessage`), nie Details.
  case failed(String)
}

/// Fortschritt der Erneuerung eines Clusters.
struct RenewProgress: Equatable, Sendable {
  let id: UUID
  let step: AddProgress
}

/// Client-ID je Issuer für die Token-Erneuerung (von TokenManager aus jedem Thread gelesen).
final class ClientIDs: @unchecked Sendable {
  private let lock = NSLock()
  private var map: [String: String] = [:]
  func set(_ clientID: String, for issuer: URL) { lock.lock(); map[issuer.absoluteString] = clientID; lock.unlock() }
  func get(_ issuer: URL) -> String? { lock.lock(); defer { lock.unlock() }; return map[issuer.absoluteString] }
  func remove(_ issuer: URL) { lock.lock(); map[issuer.absoluteString] = nil; lock.unlock() }
}

struct UnknownIssuer: Error {}

/// Merker „Anfrage gesendet“ aus einem `@Sendable`-Closure.
final class SentFlag: @unchecked Sendable {
  private let lock = NSLock()
  private var on = false
  var value: Bool { lock.withLock { on } }
  func set() { lock.withLock { on = true } }
}

/// Die Cluster-Liste ließ sich beim Start nicht lesen: Ändern ist gesperrt,
/// sonst überschriebe das Speichern die echte Liste.
struct ClusterListUnavailable: Error {}

// MARK: AppModel

@MainActor
final class AppModel: ObservableObject {
  @Published private(set) var clusters: [ClusterRecord] = []
  @Published private(set) var states: [UUID: ClusterState] = [:] {
    didSet {
      deriveDetails()
      // Verbindung verloren: beim Relay nachfragen, ob der Cluster schläft oder sich abgemeldet hat.
      for (id, s) in states {
        guard case .noConnection = s, let old = oldValue[id] else { continue }
        if case .noConnection = old { continue }
        Task { await self.refreshRelayState(id, force: true) }
      }
    }
  }
  /// Aufbereitete Anzeige-Daten je Cluster mit Puls: einmal je Puls berechnet
  /// (nicht bei jedem Zeichnen), verworfen, sobald sich der Puls ändert.
  private var details: [UUID: PulseDetails] = [:]
  @Published private(set) var pendingAdd: PendingCluster?
  /// Der Anmeldedienst hat bei der ersten Anmeldung ein ungebundenes Token
  /// geliefert: deutliche Warnung, erst nach Zustimmung weiter.
  @Published private(set) var unboundPrompt: UnboundPrompt?
  @Published private(set) var busy: BusyStep?
  /// Fortschritt beim Hinzufügen (Karte in der Bestätigung).
  @Published private(set) var addProgress: AddProgress?
  /// Fortschritt beim Erneuern (Karte im Detail).
  @Published private(set) var renewProgress: RenewProgress?
  @Published var errorMessage: String?
  /// Einstellungen offen (ein Einrichtungs-Link schließt sie, siehe `add(link:)`).
  @Published var showSettings = false
  @Published private(set) var isLocked: Bool
  @Published var lockEnabled: Bool {
    didSet {
      env.defaults.set(lockEnabled, forKey: Self.lockKey)
      if !lockEnabled { isLocked = false }
    }
  }

  static let lockKey = "lockEnabled"

  // MARK: Push-Zustand (Logik in PushCoordinator.swift)

  /// Voreinstellung für neue Cluster (nur auf dem Gerät).
  @Published var pushDefaults: PushSwitches = .defaultNew {
    didSet { env.defaults.set(try? JSONEncoder().encode(pushDefaults), forKey: Self.pushDefaultsKey) }
  }
  /// Letzter Push-Fehler für die Anzeige; die Ansicht setzt ihn zurück.
  @Published var pushProblem: PushProblem? {
    didSet { if let p = pushProblem { errorMessage = L10n.string(p.messageKey) } }
  }
  /// Einmaliger Hinweis nach dem Update auf die Push-Version.
  @Published var showPushIntro = false
  /// Je Cluster: angemeldete und gewünschte Schalter (nicht geheim, in UserDefaults).
  @Published var pushRecords: [UUID: PushRecord] = [:]
  @Published var pushAvailability: [UUID: PushAvailState] = [:]
  /// Letzter Stand je Cluster beim Relay: Schlafzeit, letzte Meldung, Abmeldung (Logik in SleepCoordinator.swift).
  @Published var relayStates: [UUID: ClusterRelayState] = [:]
  #if DEBUG
    /// Nur Vorschau: fester Zustand des Benachrichtigungs-Abschnitts (`setPushStateForPreview`).
    @Published var pushPreview: [UUID: PushUIState] = [:]
    /// Nur Vorschau: Cluster ohne Verbindung, die bis dahin „schlafen“ (`-KPDemoSleeping`, Bildschirmfotos); die
    /// Demo hat keinen Relay, der das sonst meldet.
    var sleepingPreview: [UUID: Date] = [:]
  #endif
  var relayStateReadAt: [UUID: Date] = [:]
  /// Zähler der gespeicherten Schlafzeit-Änderungen je Cluster (ein älteres Lesen zählt danach nicht mehr).
  var sleepWrites: [UUID: Int] = [:]
  var pushPermission: NotificationPermission = .notAsked
  var pushApplying: Set<UUID> = []
  var pushReapply: Set<UUID> = []
  /// „Weiter zur Anmeldung“ mit Push-Schalter an (gilt bis zum Ende dieses Hinzufügens).
  var pushOnAdd = false
  /// Angetippte Mitteilung: diese Cluster-Seite öffnen; die Ansicht setzt es zurück.
  @Published var openClusterRequest: UUID?

  let env: AppEnvironment
  /// Eine Instanz für Watcher und Registrierung (serialisiert Schlüsselvorgänge).
  let enrollment: DeviceEnrollment
  let tokens: TokenManager
  private let clientIDs = ClientIDs()
  /// Ungebundene Tokens bis zur Entscheidung des Nutzers (nur im Speicher).
  private var heldLogin: (config: ClusterConfig, tokens: Tokens)?
  /// Neuinstallation erkannt, Keychain aber noch nicht geleert (z. B. Gerät
  /// gesperrt): bis dahin wird nichts angemeldet oder registriert.
  private var needsWipe = false
  /// Die gespeicherte Cluster-Liste ließ sich nicht lesen (z. B. Start vor dem
  /// ersten Entsperren). Bis ein erneutes Lesen gelingt, wird nichts
  /// hinzugefügt, erneuert, entfernt oder gespeichert (fail closed).
  private var loadFailed = false
  /// Liste gelesen (sonst schriebe die App den Widgets eine leere).
  var widgetsReadable: Bool { !loadFailed }
  /// Dazu die Keychain nach einer Neuinstallation geleert (sonst gälte für die Uhr noch der alte Stand).
  var keychainReady: Bool { !loadFailed && !needsWipe }
  private var widgetFeed: AnyCancellable?
  private var watchers: [UUID: PulseWatcher] = [:]
  /// Letzter eingereihter Start/Stopp je Watcher (strikt nacheinander).
  private var watcherOps: [UUID: Task<Void, Never>] = [:]
  private var subscriptions: [UUID: Task<Void, Never>] = [:]
  private var active = false
  private var unlocking = false
  /// Kaltstart oder Rückkehr aus dem Hintergrund: Watcher starten und Face ID
  /// einmal automatisch abfragen. Ein Wechsel inactive → active (Kontrollzentrum,
  /// Face-ID-Abfrage selbst) startet nichts neu und fragt nicht erneut.
  private var resumed = true
  /// Zeitpunkt, zu dem die App in den Hintergrund ging (für die Karenzzeit).
  private var backgroundedAt: Date?
  /// Marco 2026-12-08: Face ID erst nach 5 Minuten im Hintergrund erneut, damit
  /// kurzes Sperren/Entsperren des iPhones nicht jedes Mal doppelt fragt.
  static let lockGracePeriod: TimeInterval = 5 * 60
  /// Anzahl der Watcher-Starts (für Tests).
  private(set) var watcherStarts = 0

  /// Verlauf zur Anzeige, neueste zuerst: Einträge bekannter Cluster und
  /// „Cluster entfernt“ (ohne Namen). Spiegel des `EventLog`, nach jeder Änderung neu.
  @Published private(set) var events: [LogEntry] = []
  /// Anlaufzeit und Wartungsfrist je Cluster (`loadNodeSettings`).
  @Published private(set) var nodeSettings: [UUID: NodeSettingsState] = [:]
  /// Letzter eingereihter Vorgang am Verlauf (strikt nacheinander, siehe `logOp`).
  private var logOps: Task<Void, Never>?
  /// Neuinstallation erkannt, Verlauf noch nicht geleert.
  private var needsLogWipe = false
  /// Beobachtung der Zustandswechsel je Lauf eines Watchers (für den Verlauf).
  private var trackers: [UUID: Task<Void, Never>] = [:]
  /// Zählt Starts und Stopps je Watcher; ein Beobachter wertet nur Werte seines Laufs aus.
  private var trackerGen: [UUID: Int] = [:]
  /// Letzter Abruf des Agent-Verlaufs je Cluster (lokale Uhr).
  private var lastFetch: [UUID: Date] = [:]
  private var fetching: Set<UUID> = []
  /// Cluster, deren ganzer Verlauf in dieser Vordergrund-Sitzung schon geholt wurde.
  private var fullFetched: Set<UUID> = []
  /// Laufender Abruf des Agent-Verlaufs je Cluster (`full`: ganzer Verlauf).
  private var fetchTasks: [UUID: (task: Task<Void, Never>, full: Bool)] = [:]
  /// Laufende Aktualisierung (Ziehen) je Cluster; eine zweite schließt sich an.
  private var refreshTasks: [UUID: Task<Void, Never>] = [:]
  /// Cluster, der gerade erneuert bzw. entfernt wird: Aktualisieren lässt ihn
  /// aus (Erneuern/Entfernen stoppen und starten seinen Watcher selbst).
  private var renewing: UUID?
  private var removing: UUID?
  /// Höchstdauer einer Aktualisierung (danach endet der Spinner trotzdem).
  var refreshTimeout: Duration = .seconds(5)
  /// Entfernte Cluster, deren Liste nicht gespeichert wurde: Verlauf nicht löschen.
  private var keepHistory: Set<UUID> = []
  /// Seriennummern der Gerätezertifikate (OIDC) für die Einstellungen, nach `loadSettingsDetails`.
  @Published private(set) var deviceSerials: [UUID: String] = [:]
  /// Einladung: Bestätigungen, bei denen ein Einlöseversuch „nicht erreichbar“ ergab
  /// (danach kann die Einladung schon verbraucht sein).
  private var inviteSawUnavailable: Set<UUID> = []
  /// Einladung: laufende Wartung (Verlängern/Wechsel) je Cluster.
  private var inviteWork: Set<UUID> = []
  /// Einladung: letzter Versuch mit dem ausstehenden Zertifikat (lokale Uhr).
  private var lastPendingTry: [UUID: Date] = [:]
  /// Einladung: laufende Prüfung nach `revoked` mit dem alten Zertifikat.
  private var revokeChecks: Set<UUID> = []
  /// Einladung: „Zugang entzogen“ steht fest, bis der Watcher neu startet.
  private var revokedFinal: Set<UUID> = []
  /// Einladung: Wechsel auf das ausstehende Zertifikat läuft. Ein `revoked` des alten
  /// Streams ist dabei erwartet (der Agent beendet ihn beim ersten Aufruf mit dem neuen).
  private var switching: Set<UUID> = []
  /// Einladung: während eines Wechsels gemeldetes `revoked` (nach dem Wechsel auswerten,
  /// falls er nicht gelingt).
  private var revokedWhileSwitching: [UUID: ClusterState] = [:]
  /// Ausstehendes Zertifikat erst nach so langer Zeit (ohne Erfolg) erneut versuchen.
  static let pendingRetryInterval: TimeInterval = 60
  /// `revoked` auf dem eigenen ausstehenden Zertifikat zählt erst danach (vorher ist es auf
  /// dieser Replika des Agenten vielleicht nur noch nicht sichtbar; der Agent nimmt 3 min).
  static let pendingGrace: TimeInterval = 5 * 60
  /// Agent-Verlauf höchstens so oft je Cluster abrufen (nur im Vordergrund).
  static let eventFetchInterval: TimeInterval = 60
  /// Überlappung beim Abruf ab dem jüngsten gespeicherten Agent-Wechsel (wie
  /// das Replika-Fenster von `EventLog`).
  static let eventFetchOverlap: TimeInterval = 120

  init(environment env: AppEnvironment) {
    self.env = env
    enrollment = DeviceEnrollment(
      keys: env.keys, store: env.secrets, now: env.now, enroller: env.enroller, invitations: env.invitations)
    let ids = clientIDs
    let factory = env.oidcClient
    let keys = env.keys
    tokens = TokenManager(
      storage: env.secrets, now: env.now,
      signer: { issuer in try DeviceEnrollment.existingSigner(for: issuer, keys: keys) }
    ) { issuer in
      guard let clientID = ids.get(issuer) else { throw UnknownIssuer() }
      return try factory(issuer, clientID)
    }
    let lock = env.defaults.object(forKey: Self.lockKey) as? Bool ?? true
    lockEnabled = lock
    isLocked = lock
    // Keychain überlebt die Deinstallation, die Cluster-Liste nicht: alte
    // Schlüssel, Ketten, Tokens und Zustimmungen nie still weiterverwenden.
    if !env.clusterStore.exists() {
      needsWipe = true
      needsLogWipe = true
      do { try wipeIfNeeded() } catch { errorMessage = UserMessage.text(for: error) }
    }
    loadClusters()
    sweepRemovedClusters()
    sweepInviteLeftovers()
    loadPushState()
    Task { [weak self] in await self?.syncCertificateExpiry() }
    if env.widgets != nil {
      // `@Published` meldet vor der Änderung; die Pause fasst Wechsel zusammen und liest danach.
      widgetFeed = Publishers.CombineLatest3($clusters, $states, $pushRecords)
        .debounce(for: .seconds(1), scheduler: RunLoop.main)
        .sink { [weak self] _ in self?.publishWidgets() }
    }
  }

  /// Ablauf je Cluster aus dem gespeicherten Gerätezertifikat übernehmen (die Liste kann
  /// veraltet sein, wenn ihr Speichern nach einem Wechsel scheiterte).
  func syncCertificateExpiry() async {
    for c in clusters { _ = await refreshExpiry(c.id) }
  }

  /// Liest den Ablauf des aktuellen Zertifikats aus der Keychain und übernimmt ihn in den
  /// Datensatz (gespeichert, wenn er sich geändert hat). `nil`, wenn nicht lesbar.
  @discardableResult
  private func refreshExpiry(_ id: UUID) async -> Date? {
    guard let r = record(id), let notAfter = try? await enrollment.currentNotAfter(for: r.config) ?? nil
    else { return nil }
    if let i = clusters.firstIndex(where: { $0.id == id }), clusters[i].deviceNotAfter != notAfter {
      clusters[i].deviceNotAfter = notAfter
      if !loadFailed { try? saveClusters(clusters) }
    }
    return notAfter
  }

  /// Liest die Cluster-Liste; scheitert das, bleibt `loadFailed` gesetzt.
  private func loadClusters() {
    do {
      clusters = try env.clusterStore.load()
      loadFailed = false
    } catch {
      loadFailed = true
      errorMessage = L10n.string("error.loadClusters")
      return
    }
    for c in clusters { if let o = c.config.oidc { clientIDs.set(o.clientID, for: o.issuer) } }
  }

  /// Erneuter Leseversuch nach gescheitertem Start; `true`, wenn er jetzt gelang.
  private func reloadClustersIfNeeded() -> Bool {
    guard loadFailed else { return false }
    loadClusters()
    guard !loadFailed else { return false }
    if errorMessage == L10n.string("error.loadClusters") { errorMessage = nil }
    return true
  }

  /// Anfrage der Uhr vor dem nächsten Vordergrund: Gelingt das Nachlesen hier, muss es alles nachholen, was sonst
  /// `sceneBecameActive` danach tut.
  func readClustersForWatch() {
    guard reloadClustersIfNeeded() else { return }
    sweepInviteLeftovers()
    if active { for c in clusters { startWatcher(c) } }
  }

  /// `false` (mit Hinweis), solange die Cluster-Liste nicht gelesen ist.
  private func clusterListReadable() -> Bool {
    if loadFailed { errorMessage = L10n.string("error.loadClusters") }
    return !loadFailed
  }

  /// Einziger Weg zum Speichern der Liste; nie über eine ungelesene Liste.
  private func saveClusters(_ records: [ClusterRecord]) throws {
    guard !loadFailed else { throw ClusterListUnavailable() }
    try env.clusterStore.save(records)
  }

  /// Benennt einen Cluster um (Name gilt pro Gerät). Leer oder doppelt wird
  /// abgelehnt, der Fehler nennt den kollidierenden Cluster (Adresse/ID) für den
  /// Hinweis. Der Push-Eintrag der geteilten Keychain zieht mit: Aus ihm nimmt die
  /// Notification Service Extension den Namen der Mitteilung.
  func rename(_ id: UUID, to newName: String) async throws {
    guard clusterListReadable(), let i = clusters.firstIndex(where: { $0.id == id }) else { return }
    let name = try ClusterRename.validate(newName: newName, clusters: clusters.map(\.config), id: id)
    try await applyName(name, at: i)
  }

  /// Stellt den Namen aus dem Einrichtungs-Link wieder her; heißt inzwischen ein
  /// anderer Cluster so, wird das wie beim Umbenennen abgelehnt.
  func restoreOriginalName(_ id: UUID) async throws {
    guard clusterListReadable(), let i = clusters.firstIndex(where: { $0.id == id }) else { return }
    let original = clusters[i].config.originalName
    guard original != clusters[i].config.name else { return }
    let name = try ClusterRename.validate(newName: original, clusters: clusters.map(\.config), id: id)
    try await applyName(name, at: i)
  }

  private func applyName(_ name: String, at i: Int) async throws {
    let id = clusters[i].id
    // Erst speichern, dann anzeigen: Schlägt das Speichern fehl, bleibt der alte Name.
    var updated = clusters
    updated[i].config.name = name
    try saveClusters(updated)
    clusters[i].config.name = name
    // Ein noch laufendes Anmelden liest den Namen beim Schreiben selbst neu (PushCoordinator).
    guard let push = env.push, let cid = pushRecords[id]?.clusterID,
          var entry = try? await push.vault.entry(clusterID: cid) else { return }
    // Nach dem Warten zählt der aktuelle Name (zwei schnelle Änderungen hintereinander).
    guard let current = record(id)?.config.name, entry.name != current else { return }
    entry.name = current
    try? await push.vault.put(entry)
  }

  /// Leert die Keychain einmal je Installation und schreibt dann die (leere)
  /// Cluster-Liste als Marker.
  private func wipeIfNeeded() throws {
    guard needsWipe else { return }
    try env.wipeSecrets()
    try saveClusters([])
    needsWipe = false
  }

  // MARK: Ampel

  /// Schlimmster Anzeigezustand über alle Cluster für die Übersicht (Reihenfolge `DisplayLight.rank`: grün,
  /// blau, grau, gelb, rot). Blau verdeckt also weder einen Cluster ohne Verbindung noch Probleme anderswo.
  /// Wer planmäßig schläft, zählt nicht mit; schlafen alle, bleibt Grau.
  func overallDisplay(at now: Date) -> DisplayLight {
    let awake = clusters.filter { !isSleeping($0.id, now: now) }
    let shown = (awake.isEmpty ? clusters : awake).map { summary(of: $0.id, now: now).display }
    return shown.max { $0.rank < $1.rank } ?? .light(.grey)
  }

  /// Der Cluster hat keine Verbindung und schläft laut Schlafzeit.
  func isSleeping(_ id: UUID, now: Date) -> Bool {
    if case .sleeping = silenceInfo(of: id, now: now) { true } else { false }
  }

  func state(of id: UUID) -> ClusterState { states[id] ?? .noConnection }

  /// Mindestens ein Cluster verlangt eine neuere App (Sammelhinweis in der Übersicht).
  var needsAppUpdate: Bool {
    clusters.contains { if case .updateRequired = state(of: $0.id) { true } else { false } }
  }

  func summary(of id: UUID, now: Date) -> ClusterSummary {
    ClusterSummary(
      state: state(of: id), now: now, invite: record(id)?.config.isInvite ?? false, details: details[id],
      silence: silenceInfo(of: id, now: now))
  }

  /// Hält `details` passend zu `states`: derselbe Puls (auch mit neuer
  /// Empfangszeit) behält seine Daten, ein anderer wird einmal aufbereitet.
  private func deriveDetails() {
    var next: [UUID: PulseDetails] = [:]
    for (id, state) in states {
      guard case .live(let pulse, _) = state else { continue }
      if let known = details[id], known.pulse == pulse { next[id] = known } else { next[id] = PulseDetails(pulse) }
    }
    details = next
  }

  /// Cluster, schlimmster zuerst (dann nach Name).
  func rows(now: Date) -> [ClusterRecord] {
    // Schlafende Cluster stehen hinter den grünen, blaue (Plattform-Update) zwischen grau und grün.
    func rank(_ id: UUID) -> Int { isSleeping(id, now: now) ? -1 : summary(of: id, now: now).display.rank }
    return clusters.sorted { a, b in
      let la = rank(a.id), lb = rank(b.id)
      if la != lb { return la > lb }
      return a.config.name.localizedStandardCompare(b.config.name) == .orderedAscending
    }
  }

  func record(_ id: UUID) -> ClusterRecord? { clusters.first { $0.id == id } }

  /// Eingeladener Cluster, dessen Zugang entzogen oder abgelaufen ist: nur eine neue
  /// Einladung hilft (grau mit Hinweis; „Entfernen“ und „Neue Einladung scannen“).
  func needsNewInvitation(_ id: UUID) -> Bool {
    guard record(id)?.config.isInvite == true else { return false }
    switch state(of: id) {
    case .accessRevoked, .deviceExpired: return true
    default: return false
    }
  }

  /// Angaben für die Cluster-Einstellungen.
  func settingsInfo(_ id: UUID) -> ClusterSettingsInfo? {
    guard let r = record(id) else { return nil }
    switch r.config.access {
    case .oidc(let issuer, _):
      return ClusterSettingsInfo(
        access: issuer.host() ?? issuer.absoluteString, deviceID: nil, certificateExpiry: r.deviceNotAfter,
        serial: deviceSerials[id])
    case .invite(let person, let deviceID):
      return ClusterSettingsInfo(
        access: L10n.format("cluster.viaInvite %@", person), deviceID: String(deviceID.prefix(8)),
        certificateExpiry: r.deviceNotAfter, serial: nil)
    }
  }

  // MARK: Anlaufzeit und Wartungsfrist

  /// Hinweis neben den Werten: Der Stand wurde beim Speichern neu geladen, weil er sich inzwischen geändert hatte.
  enum NodeSettingsNote: Equatable { case changed }

  enum NodeSettingsState: Equatable {
    /// Älterer Agent ohne die Aufrufe (UNIMPLEMENTED) oder keine Quelle: kein Abschnitt.
    case unavailable
    /// Noch nichts geladen und das Laden schlug fehl: der Abschnitt zeigt diesen kurzen Fehlertext.
    case failed(String)
    case ready(ClusterGrace, note: NodeSettingsNote?)

    var grace: ClusterGrace? {
      if case .ready(let g, _) = self { g } else { nil }
    }

    var note: NodeSettingsNote? {
      if case .ready(_, let n) = self { n } else { nil }
    }
  }

  /// Kurzer Fehlertext, wenn das (erneute) Laden fehlschlug, obwohl schon ein Stand da ist.
  @Published private(set) var nodeSettingsLoadError: [UUID: String] = [:]

  /// Liest Anlaufzeit und Wartungsfrist beim Agenten. Nur UNIMPLEMENTED (älterer Agent) blendet den Abschnitt aus.
  /// Bei anderen Fehlern bleibt ein schon geladener Stand stehen (Fehlertext daneben); ohne Stand zeigt der
  /// Abschnitt den Fehlertext.
  func loadNodeSettings(_ id: UUID) async {
    do {
      guard let r = record(id), let call = try await settingsCall(r) else {
        if record(id) != nil { nodeSettings[id] = .unavailable }
        return
      }
      let grace = try await call.source.clusterSettings(accessToken: call.token)
      guard record(id) != nil else { return }
      nodeSettings[id] = .ready(grace, note: nil)
      nodeSettingsLoadError[id] = nil
    } catch ClusterSettingsError.unsupported {
      if record(id) != nil { nodeSettings[id] = .unavailable; nodeSettingsLoadError[id] = nil }
    } catch {
      guard record(id) != nil else { return }
      let text = UserMessage.text(for: error)
      if case .ready? = nodeSettings[id] { nodeSettingsLoadError[id] = text } else { nodeSettings[id] = .failed(text) }
    }
  }

  /// Attrappe der Demo (nur im Speicher; die Demo hat weder Gerätezertifikat noch Token).
  var demoSettings: (any ClusterSettingsSource)?

  /// Quelle und Token für einen Aufruf der Einstellungen; `nil` ohne Quelle oder Anmeldung.
  private func settingsCall(_ r: ClusterRecord) async throws -> (source: any ClusterSettingsSource, token: String)? {
    if let demoSettings { return (demoSettings, "") }
    guard let make = env.settings, let token = await Self.callToken(r.config, tokens: tokens) else { return nil }
    return (make(r.config, try await enrollment.identity(for: r.config)), token)
  }

  /// Speichert Anlaufzeit und Wartungsfrist. Hat sich der Stand inzwischen geändert, wird neu geladen und der Hinweis
  /// „Inzwischen geändert“ gezeigt; verweigert der Agent es dem Gerät, gilt der neu geladene Stand (gesperrt).
  /// Schlägt das Neuladen fehl, bleibt der alte Stand (mit dem Hinweis bei „geändert“) und der Fehler wird gezeigt.
  func saveNodeSettings(_ id: UUID, joinMinutes: Int, maintenanceMinutes: Int) async {
    guard let r = record(id), case .ready(let current, _)? = nodeSettings[id] else { return }
    do {
      guard let call = try await settingsCall(r) else { throw URLError(.userAuthenticationRequired) }
      let saved = try await call.source.setClusterSettings(
        joinMinutes: joinMinutes, maintenanceMinutes: maintenanceMinutes, baseVersion: current.version, accessToken: call.token)
      guard record(id) != nil else { return }
      nodeSettings[id] = .ready(saved, note: nil)
      nodeSettingsLoadError[id] = nil
    } catch let e as ClusterSettingsError where e == .changed || e == .notAllowed {
      let note: NodeSettingsNote? = e == .changed ? .changed : nil
      do {
        guard let call = try await settingsCall(r) else { throw URLError(.userAuthenticationRequired) }
        let grace = try await call.source.clusterSettings(accessToken: call.token)
        guard record(id) != nil else { return }
        nodeSettings[id] = .ready(grace, note: note)
        nodeSettingsLoadError[id] = nil
      } catch {
        guard record(id) != nil else { return }
        nodeSettings[id] = .ready(current, note: note)
        errorMessage = UserMessage.text(for: error)
      }
    } catch {
      guard record(id) != nil else { return }
      errorMessage = UserMessage.text(for: error)
    }
  }

  /// Lädt, was die Einstellungen aus der Keychain brauchen (Seriennummer bei OIDC).
  func loadSettingsDetails(_ id: UUID) async {
    guard let r = record(id), !r.config.isInvite else { return }
    guard let serial = try? await enrollment.certificateSerial(for: r.config), record(id) != nil else { return }
    deviceSerials[id] = serial
  }

  /// Client-ID, mit der Tokens dieses Issuers erneuert und widerrufen werden.
  func clientID(for issuer: URL) -> String? { clientIDs.get(issuer) }

  /// Für Tests und die Vorschau.
  func setState(_ state: ClusterState, for id: UUID) { states[id] = state }

  /// Für den Demo-Modus (`DemoDriver`): Vorgang am Verlauf, danach neue Anzeige.
  @discardableResult
  func updateEventLog(_ op: @escaping @MainActor (EventLog) async -> Void) -> Task<Void, Never> { logOp(op) }

  // MARK: Hinzufügen

  /// Einrichtungs-Link (`kubepulse://add?…`). Zeigt nur die Bestätigung; gespeichert
  /// und kontaktiert wird erst nach `confirmAdd()`. Das Schema kann jede App und
  /// jede Webseite öffnen, daher nie ohne Bestätigung übernehmen.
  func add(from url: URL) { add(link: url.absoluteString) }

  func add(link: String) {
    guard busy == nil, clusterListReadable() else { return }
    // Eine offene Bestätigung nie still ersetzen (fremder Link könnte sie austauschen).
    if pendingAdd != nil {
      errorMessage = L10n.string("error.pendingOpen")
      return
    }
    let parsed: ParsedSetupLink
    do {
      parsed = try SetupLink.parse(link.trimmingCharacters(in: .whitespacesAndNewlines))
    } catch {
      errorMessage = L10n.string("error.invalidLink")
      return
    }
    // v3: Einladung. Nie über OIDC; erst die Bestätigung mit „Zugang als <Person>“.
    if let invite = parsed.invite {
      addInvite(invite, parsed)
      return
    }
    guard let config = parsed.config, let oidc = config.oidc else {
      errorMessage = L10n.string("error.invalidLink")
      return
    }
    if clusters.contains(where: { $0.config.addr == config.addr && $0.config.oidc?.issuer == oidc.issuer }) {
      errorMessage = L10n.format("error.duplicate %@", config.addr)
      return
    }
    pendingAdd = PendingCluster(config: config, existing: clusters, caSHA256: parsed.caSHA256)
    // Sonst bliebe die Bestätigung hinter dem Einstellungs-Blatt verborgen.
    showSettings = false
  }

  /// Doppelt ist (wie bei OIDC: Adresse + Aussteller) ein schon per Einladung eingerichteter
  /// Cluster mit derselben Agent-Adresse. Eine Einladung neben einem OIDC-Cluster desselben
  /// Agenten ist erlaubt (andere Identität). Ist der eingeladene Cluster entzogen oder
  /// abgelaufen, ersetzt ihn die neue Einladung (nach erfolgreichem Einlösen).
  private func addInvite(_ invite: ParsedSetupLink.Invite, _ link: ParsedSetupLink) {
    let same = clusters.filter { $0.config.isInvite && $0.config.addr == link.addr }
    let replaceable = same.first { needsNewInvitation($0.id) }
    if !same.isEmpty && (replaceable == nil || same.count > 1) {
      errorMessage = L10n.format("error.duplicate %@", link.addr)
      return
    }
    replacementAcknowledged = nil
    pendingAdd = PendingCluster(invite: invite, link: link, replaces: replaceable)
    showSettings = false
  }

  func cancelAdd() {
    // Offene Warnung (ungebundenes Token) nur über cancelUnbound: dort wird widerrufen.
    guard busy == nil, unboundPrompt == nil else { return }
    if let id = pendingAdd?.id { inviteSawUnavailable.remove(id) }
    pendingAdd = nil
    addProgress = nil
    addNotice = nil
    replacementAcknowledged = nil
  }

  /// Fortschrittskarte schließen (nach „Fertig“ oder vor einem neuen Versuch).
  func clearAddProgress() {
    guard busy == nil else { return }
    addProgress = nil
    addNotice = nil
  }

  /// Nach Bestätigung der angezeigten Bestätigung `id`: frische Anmeldung, Gerät
  /// registrieren, Cluster speichern. Andere `id` oder Konflikt: nichts geschieht.
  /// Liefert der Anmeldedienst beim ersten Cluster seines Issuers ein
  /// ungebundenes Token, wartet die Übernahme auf `confirmUnbound`/`cancelUnbound`.
  func confirmAdd(_ id: UUID, push: Bool = false) async {
    if let pending = pendingAdd, pending.id == id, let invite = pending.invite {
      await confirmInvite(pending, invite, push: push)
      return
    }
    guard let pending = pendingAdd, pending.id == id, pending.conflict == nil, busy == nil, unboundPrompt == nil,
      let (issuer, clientID) = pending.config.oidc, clusterListReadable()
    else { return }
    pushOnAdd = push
    var config = pending.config
    let newIssuer = !hasCluster(of: issuer)
    busy = .signingIn
    // v2-Link: erst die Server-CA holen und prüfen, vor jeder Anmeldung.
    if config.serverCADER.isEmpty {
      addProgress = .checkingServer
      do {
        config.serverCADER = try await env.serverCAFetcher.fetchCA(
          enrollAddr: config.enrollAddr, expectedSHA256: pending.caSHA256)
      } catch {
        busy = nil
        switch error {
        case .unreachable:
          addProgress = .failed(L10n.string("error.network"))
        case .mismatch, .notSent:
          // Kein „Erneut versuchen“: der Link passt nicht zu diesem Agenten (möglicher Angriff).
          addProgress = nil
          pendingAdd = nil
          errorMessage = L10n.string(error == .mismatch ? "error.caMismatch" : "error.caNotSent")
        }
        return
      }
    }
    // Sofort sichtbar, auch während das Anmeldeblatt im Browser offen ist.
    addProgress = .signingIn
    // Endzustand („Fertig“/Fehler) erst, wenn nichts mehr läuft: sonst blieben
    // Schließen, „Erneut versuchen“ und „Abbrechen“ (alle `busy == nil`) wirkungslos.
    var outcome: AddProgress?
    defer {
      busy = nil
      if let outcome { addProgress = outcome }
    }
    var t: Tokens?
    do {
      try wipeIfNeeded()
      // Schlüssel des Issuers vor der Anmeldung (bindet Code und Tokens daran).
      let signer = try await DebugTiming.measure("dpop.key") { try await enrollment.signer(for: issuer) }
      let login = try await env.login.login(issuer: issuer, clientID: clientID, signer: signer)
      t = login
      addProgress = .signedIn
      if try await needsUnboundConsent(login, config: config, newIssuer: newIssuer) {
        heldLogin = (config, login)
        // Die Warnung (Alert) übernimmt; die Karte kommt mit der Zustimmung wieder.
        addProgress = nil
        unboundPrompt = UnboundPrompt(id: config.id, issuerHost: pending.issuerHost)
        return
      }
      try await finishAdd(config, login, newIssuer: newIssuer)
      await pushAfterAdd(config.id)
      outcome = .done
    } catch is LoginCancelled {
      // Bestätigung bleibt offen, kein Fehler.
      addProgress = nil
      if newIssuer { await abandonIssuer(config, tokens: nil) }
    } catch {
      // Meldung in der Fortschrittskarte (mit „Erneut versuchen“), kein Alert;
      // sichtbar erst nach dem Aufräumen (siehe `outcome`).
      outcome = .failed(UserMessage.text(for: error))
      if newIssuer {
        await abandonIssuer(config, tokens: t)
      } else if let t {
        await discardFreshLogin(t, config: config)
      }
    }
  }

  // MARK: Einladung

  /// Einladung bestätigt: Server über die CA aus dem Link prüfen (wie v2), einlösen,
  /// speichern. Kein Anmeldefenster, kein Token. Fehler in der Fortschrittskarte, die
  /// Bestätigung bleibt (bei `access_denied` hilft derselbe Link nach der Freigabe).
  private func confirmInvite(_ pending: PendingCluster, _ invite: ParsedSetupLink.Invite, push: Bool) async {
    guard busy == nil, unboundPrompt == nil, clusterListReadable() else { return }
    // Ersetzen eines entzogenen Clusters nur nach ausdrücklicher Zustimmung.
    guard pending.replaces == nil || replacementAcknowledged == pending.id else { return }
    pushOnAdd = push
    addNotice = nil
    var config = pending.config
    busy = .registering
    addProgress = .checkingServer
    do {
      config.serverCADER = try await env.serverCAFetcher.fetchCA(
        enrollAddr: config.enrollAddr, expectedSHA256: pending.caSHA256)
    } catch {
      busy = nil
      switch error {
      case .unreachable:
        addProgress = .failed(L10n.string("invite.unreachable"))
      case .mismatch, .notSent:
        // Wie v2: der Link passt nicht zu diesem Agenten (möglicher Angriff), kein „Erneut versuchen“.
        addProgress = nil
        pendingAdd = nil
        errorMessage = L10n.string(error == .mismatch ? "error.caMismatch" : "error.caNotSent")
      }
      return
    }
    addProgress = .registering
    var outcome: AddProgress?
    defer {
      busy = nil
      if let outcome { addProgress = outcome }
    }
    let sent = SentFlag()
    do {
      try wipeIfNeeded()
      // Vermerk vor dem Einlösen; gelöscht erst, wenn die Liste gespeichert ist. Ein Rest nach
      // Fehler oder Absturz verschwindet beim nächsten Start (`sweepInviteLeftovers`).
      markInviteInFlight(config.id)
      let r = try await enrollment.redeemInvitation(
        config: config, invitationID: invite.id, code: invite.code, onSent: { sent.set() })
      // Maßgeblich ist die Person aus der Antwort des Agenten, nicht `as` aus dem Link.
      config.access = .invite(person: r.person, deviceID: r.deviceID)
      try await finishInvite(config, notAfter: r.notAfter, replaces: pending.replaces)
      clearInviteInFlight(config.id)
      inviteSawUnavailable.remove(pending.id)
      replacementAcknowledged = nil
      if r.person != invite.person { addNotice = L10n.format("invite.personDiffers %@", r.person) }
      await pushAfterAdd(config.id)
      outcome = .done
    } catch {
      outcome = .failed(Self.inviteMessage(error, afterUnavailable: inviteSawUnavailable.contains(pending.id)))
      if Self.inviteMayBeUsed(error, sent: sent.value) { inviteSawUnavailable.insert(pending.id) }
    }
  }

  /// Kann die Einladung schon verbraucht sein? Entscheidet der Stand des Versuchs: nur wenn
  /// `RedeemInvitation` gesendet wurde (`sent`), und dann bei jedem Fehler außer den
  /// eindeutigen Antworten `invite_invalid`, `access_denied` und „Agent zu alt“ – auch bei
  /// abgelehnter Kette und gescheitertem Speichern von Kette, Schlüssel oder Liste. Fehler des
  /// Verbindungsaufbaus vor dem ersten Byte (Adresse, CA, TLS-Version) zählen nicht.
  static func inviteMayBeUsed(_ error: any Error, sent: Bool) -> Bool {
    guard sent else { return false }
    switch error {
    case InviteError.invalid, InviteError.accessDenied, InviteError.notSupported, AgentConnectionError.appTooOld,
      AgentConnectionError.invalidAddress, AgentConnectionError.invalidCA, AgentConnectionError.tlsVersionTooLow:
      return false
    default: return true
    }
  }

  /// Meldung zu einem gescheiterten Einlösen. `invite_invalid` ist immer dieselbe Meldung;
  /// nach einem „nicht erreichbar“ derselben Bestätigung mit dem Hinweis auf eine neue Einladung
  /// (die Einladung kann beim abgebrochenen Versuch schon verbraucht worden sein).
  static func inviteMessage(_ error: any Error, afterUnavailable: Bool) -> String {
    switch error {
    case InviteError.invalid: L10n.string(afterUnavailable ? "invite.invalidAfterUnavailable" : "invite.invalid")
    case InviteError.accessDenied: L10n.string("invite.noAccess")
    case InviteError.unavailable: L10n.string("invite.unreachable")
    case InviteError.rateLimited: L10n.string("invite.rateLimited")
    case InviteError.notSupported: L10n.string("invite.agentTooOld")
    default: UserMessage.text(for: error)
    }
  }

  /// Speichern nach dem Einlösen; scheitert das, wird die Identität wieder gelöscht. Ersetzt
  /// die Einladung einen entzogenen Cluster, wird dieser erst danach entfernt.
  private func finishInvite(_ config: ClusterConfig, notAfter: Date, replaces: UUID?) async throws {
    guard !loadFailed else { throw ClusterListUnavailable() }
    let record = ClusterRecord(config: config, enrolledAt: env.now(), deviceNotAfter: notAfter, signedInAs: nil)
    let old = replaces.flatMap { self.record($0) }
    let remaining = clusters.filter { $0.id != old?.id }
    do {
      try saveClusters(remaining + [record])
    } catch {
      try? await enrollment.removeIdentity(for: config, lastOfIssuer: false)
      throw error
    }
    // Sofort nach dem Speichern und vor jedem `await`: sonst könnte das Speichern aus der Wartung
    // eines anderen Clusters (`saveClusters(clusters)`) die alte Liste zurückschreiben. Ein
    // deterministischer Test bräuchte einen Haken mitten in dieser Funktion; die Reihenfolge
    // ist deshalb hier festgehalten statt getestet.
    clusters = remaining + [record]
    if let old {
      await stopWatcher(old.id)
      try? await enrollment.removeIdentity(for: old.config, lastOfIssuer: false)
      discardWatcher(old.id)
      states[old.id] = nil
      lastFetch[old.id] = nil
      await forgetPush(old.id)
      removeEvents(of: old.id)
    }
    pendingAdd = nil
    recordEvents([.clusterAdded, .deviceEnrolled], for: config.id)
    if active { startWatcher(record) }
  }

  /// Wartung eines eingeladenen Clusters bei jedem Puls (nur im Vordergrund): ein
  /// ausstehendes neues Zertifikat versuchen (höchstens je `pendingRetryInterval`), sonst
  /// verlängern, wenn fällig (`inviteRenewalDue`).
  private func inviteMaintenance(_ id: UUID) {
    guard active, record(id)?.config.isInvite == true, !inviteWork.contains(id), !isChanging(id) else { return }
    inviteWork.insert(id)
    Task { [weak self] in
      await self?.runInviteMaintenance(id)
      self?.inviteWork.remove(id)
    }
  }

  /// Abgeschlossene Wartungsläufe eingeladener Cluster (für Tests: Signal statt Pause).
  private(set) var inviteMaintenanceRuns = 0
  /// Läuft gerade eine Wartung (für Tests).
  var inviteMaintenanceBusy: Bool { !inviteWork.isEmpty }
  /// Kurzer Hinweis nach erfolgreichem Hinzufügen (z. B. andere Person als im Link).
  @Published private(set) var addNotice: String?
  /// Bestätigung, deren Ersetzen eines entzogenen Clusters ausdrücklich bestätigt ist.
  @Published private(set) var replacementAcknowledged: UUID?

  /// Ausdrückliche Zustimmung zum Ersetzen (`PendingCluster.replaces`); `false` nimmt sie zurück.
  func acknowledgeReplacement(_ id: UUID, _ on: Bool = true) {
    guard pendingAdd?.id == id, pendingAdd?.replaces != nil else { return }
    replacementAcknowledged = on ? id : nil
  }

  static let inviteInFlightKey = "invite.inFlight"
  /// Laufendes Aufräumen nach dem Start (für Tests); `nil`, wenn nichts zu tun war.
  private(set) var inviteSweep: Task<Void, Never>?

  /// Vermerk vor dem Einlösen: stürzt die App ab, bevor die Liste gespeichert ist, räumt der
  /// nächste Start Schlüssel und Kette dieses Clusters weg (`sweepInviteLeftovers`).
  func markInviteInFlight(_ id: UUID) {
    var ids = env.defaults.stringArray(forKey: Self.inviteInFlightKey) ?? []
    if !ids.contains(id.uuidString) { ids.append(id.uuidString) }
    env.defaults.set(ids, forKey: Self.inviteInFlightKey)
  }

  private func clearInviteInFlight(_ id: UUID) {
    let ids = (env.defaults.stringArray(forKey: Self.inviteInFlightKey) ?? []).filter { $0 != id.uuidString }
    env.defaults.set(ids, forKey: Self.inviteInFlightKey)
  }

  /// Beim Start: vermerkte Einlösungen, deren Cluster nicht in der Liste steht, verlieren
  /// Schlüssel und Kette. Bekannte Cluster werden nie angefasst (nur der Vermerk fällt weg);
  /// ohne lesbare Liste geschieht nichts. Ein unlesbarer Eintrag fällt allein weg; scheitert
  /// das Löschen, bleibt der Eintrag für den nächsten Start.
  private func sweepInviteLeftovers() {
    guard !loadFailed else { return }
    let entries = env.defaults.stringArray(forKey: Self.inviteInFlightKey) ?? []
    guard !entries.isEmpty else { return }
    let ids = entries.compactMap(UUID.init(uuidString:))
    env.defaults.set(ids.map(\.uuidString), forKey: Self.inviteInFlightKey)
    let known = Set(clusters.map(\.id))
    let enrollment = enrollment
    inviteSweep = Task { [weak self] in
      for id in ids {
        if !known.contains(id) {
          let leftover = ClusterConfig(
            id: id, name: "", addr: "", enrollAddr: "", access: .invite(person: "", deviceID: ""), serverCADER: Data())
          do { try await enrollment.removeIdentity(for: leftover, lastOfIssuer: false) } catch { continue }
        }
        self?.clearInviteInFlight(id)
      }
    }
  }

  private func runInviteMaintenance(_ id: UUID) async {
    defer { inviteMaintenanceRuns += 1 }
    guard record(id) != nil else { return }
    let now = env.now()
    // Maßgeblich ist der Ablauf des gespeicherten Zertifikats (nicht nur die Liste).
    await refreshExpiry(id)
    guard let r = record(id) else { return }
    if (try? await enrollment.pendingDevice(for: r.config)) != nil {
      if let last = lastPendingTry[id], now >= last, now.timeIntervalSince(last) < Self.pendingRetryInterval { return }
      // Verworfen (eigenes ausstehendes `revoked`): mit dem alten weiter, morgen neu verlängern.
      _ = await trySwitchToPending(id)
      return
    }
    guard r.inviteRenewalDue(now: now), let i = clusters.firstIndex(where: { $0.id == id }) else { return }
    // Erst den Versuch vermerken (auch wenn die Antwort verloren geht: morgen wieder).
    clusters[i].inviteRenewAttemptAt = now
    try? saveClusters(clusters)
    do {
      _ = try await enrollment.renewInvite(config: r.config)
    } catch {
      return  // alter Schlüssel und altes Zertifikat bleiben; nächster Versuch frühestens morgen
    }
    _ = await trySwitchToPending(id)
  }

  /// Ergebnis eines Wechselversuchs: kein ausstehendes; gewechselt; beim alten geblieben
  /// (später erneut); ausstehendes verworfen (`revoked` nach der Gnadenfrist).
  enum PendingSwitch: Equatable { case none, switched, kept, discarded }

  /// Ein Aufruf mit dem ausstehenden Zertifikat. Gelingt er, gilt es beim Agenten: hier zum
  /// aktuellen machen (alten Schlüssel löschen), alte Verbindung schließen, neu verbinden.
  /// `unavailable` (oder `revoked` kurz nach dem Verlängern: auf dieser Replika noch nicht
  /// sichtbar) → beim alten bleiben, später erneut. `revoked` später → ausstehendes Zertifikat
  /// und Schlüssel verwerfen, mit dem alten weiter (der Agent entscheidet über den Zugang).
  private func trySwitchToPending(_ id: UUID) async -> PendingSwitch {
    guard let r = record(id), r.config.isInvite, !switching.contains(id) else { return .kept }
    switching.insert(id)
    let result = await switchToPending(r)
    switching.remove(id)
    // Hat das alte Zertifikat während des Versuchs `revoked` gemeldet und ist der Wechsel nicht
    // gelungen, jetzt auswerten (sonst stünde der gestoppte Watcher still).
    if let refused = revokedWhileSwitching.removeValue(forKey: id), result != .switched {
      currentCertRefused(id, final: refused)
    }
    return result
  }

  private func switchToPending(_ r: ClusterRecord) async -> PendingSwitch {
    let id = r.id, config = r.config
    let pending: PendingDevice
    do {
      // Nur „sicher keins“ (nil) bzw. eine kaputte Kette ist endgültig; ein vorübergehender
      // Keychain-/Secure-Enclave-Fehler lässt den Cluster „nicht verbunden“ (später erneut).
      guard let p = try await enrollment.pendingDevice(for: config) else { return .none }
      pending = p
    } catch is DeviceIdentityError {
      return .none
    } catch {
      return .kept
    }
    lastPendingTry[id] = env.now()
    do {
      try await enrollment.probe(config: config, identity: pending.identity)
    } catch InviteError.revoked {
      guard env.now().timeIntervalSince(pending.receivedAt) >= Self.pendingGrace else { return .kept }
      try? await enrollment.dropPending(config: config)
      return .discarded
    } catch {
      return .kept
    }
    let notAfter: Date
    do { notAfter = try await enrollment.promotePending(config: config) } catch { return .kept }
    guard let i = clusters.firstIndex(where: { $0.id == id }) else { return .switched }
    clusters[i].deviceNotAfter = notAfter
    clusters[i].enrolledAt = env.now()
    clusters[i].inviteRenewAttemptAt = nil
    try? saveClusters(clusters)
    lastPendingTry[id] = nil
    recordEvents([.deviceRenewed], for: id)
    // Alte Verbindung schließen: ihr Stream endet beim Agenten mit `revoked`; der gestoppte
    // Lauf meldet keinen Zustand mehr, angezeigt wird nur der neue.
    await stopWatcher(id)
    restartWatcher(id)
    return .switched
  }

  /// Der Watcher meldet `revoked` (bzw. ein abgelaufenes aktuelles Zertifikat): liegt ein
  /// ausstehendes vor, dieses einmal versuchen, bevor `final` („Zugang entzogen“ bzw.
  /// „abgelaufen – neue Einladung“) gilt.
  private func currentCertRefused(_ id: UUID, final: ClusterState) {
    if switching.contains(id) {
      revokedWhileSwitching[id] = final
      return
    }
    guard !revokeChecks.contains(id) else { return }
    revokeChecks.insert(id)
    states[id] = .noConnection
    Task { [weak self] in
      guard let self else { return }
      guard let r = self.record(id), !self.switching.contains(id) else {
        // Inzwischen läuft ein Wechsel: der wertet die Ablehnung danach aus.
        if self.record(id) != nil { self.revokedWhileSwitching[id] = final }
        self.revokeChecks.remove(id)
        return
      }
      self.switching.insert(id)
      let result = await self.switchToPending(r)
      self.switching.remove(id)
      self.revokedWhileSwitching[id] = nil
      self.revokeChecks.remove(id)
      defer { self.refusalChecks += 1 }
      switch result {
      case .switched: break
      case .none, .discarded: await self.finalRefused(id, final)
      // Nicht entscheidbar (z. B. nicht erreichbar): „nicht erreichbar“, nächster Versuch beim
      // nächsten Start des Watchers (Vordergrund, Ziehen).
      case .kept: self.states[id] = .noConnection
      }
    }
  }

  /// Abgeschlossene Prüfungen nach einer Ablehnung des aktuellen Zertifikats (für Tests).
  private(set) var refusalChecks = 0
  /// Eingeladene Cluster, deren Watcher in einem Endzustand steht (entzogen/abgelaufen). Der
  /// Watcher meldet denselben Endzustand nicht zweimal; der nächste Start (Vordergrund, Ziehen)
  /// nimmt deshalb einen frischen, damit das ausstehende Zertifikat erneut versucht wird.
  private var watcherFinal: Set<UUID> = []

  /// „Zugang entzogen“ bzw. „abgelaufen“ steht fest (bis zum nächsten Start des Watchers).
  private func finalRefused(_ id: UUID, _ final: ClusterState) async {
    guard record(id) != nil else { return }
    revokedFinal.insert(id)
    states[id] = final
  }

  /// Zustand aus dem Watcher übernehmen; eingeladene Cluster prüfen `revoked` erst gegen ein
  /// ausstehendes Zertifikat.
  private func mirror(_ s: ClusterState, id: UUID) {
    if record(id)?.config.isInvite == true {
      switch s {
      case .accessRevoked, .deviceExpired:
        watcherFinal.insert(id)
        currentCertRefused(id, final: s)
        return
      default: break
      }
    }
    if revokedFinal.contains(id) { return }
    states[id] = s
  }

  /// Zustimmung zur Warnung: Dieser Issuer darf ungebundene Tokens liefern.
  func confirmUnbound(_ id: UUID) async {
    guard let prompt = unboundPrompt, prompt.id == id, let held = heldLogin, busy == nil, clusterListReadable()
    else { return }
    unboundPrompt = nil
    heldLogin = nil
    busy = .registering
    addProgress = .signedIn
    var outcome: AddProgress?
    defer {
      busy = nil
      if let outcome { addProgress = outcome }
    }
    guard let issuer = held.config.oidc?.issuer else { return }
    let newIssuer = !hasCluster(of: issuer)
    do {
      try await tokens.allowUnbound(issuer: issuer)
      try await finishAdd(held.config, held.tokens, newIssuer: newIssuer)
      await pushAfterAdd(held.config.id)
      outcome = .done
    } catch {
      outcome = .failed(UserMessage.text(for: error))
      if newIssuer {
        await abandonIssuer(held.config, tokens: held.tokens)
      } else {
        await discardFreshLogin(held.tokens, config: held.config)
      }
    }
  }

  /// Ablehnung der Warnung: Hinzufügen abbrechen, Token widerrufen und verwerfen.
  func cancelUnbound(_ id: UUID) async {
    guard let prompt = unboundPrompt, prompt.id == id, let held = heldLogin, busy == nil else { return }
    unboundPrompt = nil
    heldLogin = nil
    pendingAdd = nil
    busy = .removing
    defer { busy = nil }
    if let issuer = held.config.oidc?.issuer, hasCluster(of: issuer) {
      await revoke(held.tokens, config: held.config)
    } else {
      await abandonIssuer(held.config, tokens: held.tokens)
    }
  }

  /// Registrieren und speichern; scheitert das Speichern, wird zurückgerollt.
  /// Ersetzt die neue Anmeldung eine bestehende Sitzung des Issuers, wird deren
  /// Refresh-Token danach widerrufen (`revokeReplaced`).
  private func finishAdd(_ config: ClusterConfig, _ t: Tokens, newIssuer: Bool) async throws {
    guard !loadFailed else { throw ClusterListUnavailable() }
    guard let (issuer, clientID) = config.oidc else { throw UnknownIssuer() }
    busy = .registering
    addProgress = .registering
    let notAfter = try await enrollment.enrollDevice(config: config, accessToken: t.accessToken, idToken: t.idToken)
    let record = ClusterRecord(
      config: config, enrolledAt: env.now(), deviceNotAfter: notAfter, signedInAs: IDTokenName.parse(t.idToken))
    var replaced: Tokens?
    do {
      try await DebugTiming.measure("save") {
        replaced = try await tokens.store(t, issuer: issuer)
        try saveClusters(clusters + [record])
      }
    } catch {
      try? await enrollment.removeIdentity(for: config, lastOfIssuer: false)
      // Die neuen Tokens sind schon die Sitzung des Issuers; die alte ist ersetzt.
      if let replaced { await revokeReplaced(replaced, by: t, config: config) }
      throw error  // ein neuer Issuer wird vom Aufrufer ganz aufgegeben
    }
    // Erst nach Registrierung und gespeicherten Tokens gilt die Client-ID.
    clientIDs.set(clientID, for: issuer)
    clusters.append(record)
    pendingAdd = nil
    recordEvents([.clusterAdded, .deviceEnrolled], for: config.id)
    if active { startWatcher(record) }
    if let replaced { await revokeReplaced(replaced, by: t, config: config) }
  }

  /// `true`: ungebundenes Token beim ersten Cluster eines Issuers ohne
  /// Zustimmung → Warnung zeigen. Bei einem schon eingerichteten Issuer ohne
  /// Zustimmung (gebunden) wird das Token abgelehnt (der Aufrufer widerruft es,
  /// `discardFreshLogin`): nie Herabstufen, auch nicht per Rückfrage.
  private func needsUnboundConsent(_ t: Tokens, config: ClusterConfig, newIssuer: Bool) async throws -> Bool {
    if t.isBound { return false }
    guard let issuer = config.oidc?.issuer else { throw UnknownIssuer() }
    if try await tokens.allowsUnbound(issuer: issuer) { return false }
    if newIssuer { return true }
    throw OIDCError.notSenderConstrained
  }

  /// Nicht übernommene Anmeldung bei einem schon eingerichteten Issuer
  /// verwerfen (best effort, nichts protokolliert). Widerrufen wird nur, was
  /// nicht die gespeicherte Sitzung ist und diese nicht mitreißen kann:
  /// Keycloak widerruft je Sitzung beim Anmeldedienst (`sid`), und mit der
  /// geteilten Browser-Sitzung (SSO) teilen alte und neue Anmeldung oft eine.
  /// Ungebundene Tokens eines gebundenen Issuers werden immer widerrufen.
  private func discardFreshLogin(_ t: Tokens, config: ClusterConfig) async {
    guard let issuer = config.oidc?.issuer else { return }
    let kept: Tokens?
    do { kept = try await tokens.storedTokens(issuer: issuer) } catch { return }
    if let kept, kept.refreshToken == t.refreshToken { return }  // schon übernommen
    guard !t.isBound || kept == nil || Self.separateSessions(t, kept) else { return }
    await revoke(t, config: config)
  }

  /// Widerruft das Refresh-Token der ersetzten Sitzung des Issuers, nachdem die
  /// neue gespeichert ist (best effort). Nie das neue Token, nie bei gleicher
  /// oder unbekannter Sitzung beim Anmeldedienst (siehe `discardFreshLogin`).
  private func revokeReplaced(_ old: Tokens, by new: Tokens, config: ClusterConfig) async {
    guard let refresh = old.refreshToken, refresh != new.refreshToken, Self.separateSessions(old, new) else { return }
    await revoke(old, config: config)
  }

  /// `true` nur, wenn beide ID-Tokens eine Sitzung (`sid`) nennen und sie sich
  /// unterscheiden. Ungeprüfte Angabe, entscheidet nur über einen Widerruf.
  static func separateSessions(_ a: Tokens, _ b: Tokens?) -> Bool {
    guard let sa = IDTokenName.sessionID(a.idToken), let sb = IDTokenName.sessionID(b?.idToken) else { return false }
    return sa != sb
  }

  /// Widerruft das Refresh-Token einer nicht übernommenen Anmeldung (best effort).
  private func revoke(_ t: Tokens, config: ClusterConfig) async {
    guard let refresh = t.refreshToken, let (issuer, clientID) = config.oidc else { return }
    let signer = try? DeviceEnrollment.existingSigner(for: issuer, keys: env.keys)
    _ = try? await env.oidcClient(issuer, clientID)
      .with(dpop: signer, allowUnbound: true).revoke(refresh)
  }

  /// Gescheiterte erste Einrichtung eines Issuers: Token widerrufen, Sitzung,
  /// Zustimmung, Kette und Schlüssel des Issuers löschen (nichts bleibt zurück).
  private func abandonIssuer(_ config: ClusterConfig, tokens t: Tokens?) async {
    guard let (issuer, clientID) = config.oidc, !hasCluster(of: issuer) else { return }
    if let t { await revoke(t, config: config) }
    // Nur für einen evtl. schon gespeicherten Stand; danach ist der Issuer wieder unbekannt.
    clientIDs.set(clientID, for: issuer)
    _ = try? await tokens.logout(issuer: issuer)
    clientIDs.remove(issuer)
    try? await enrollment.removeIdentity(for: config, lastOfIssuer: true)
  }

  private func hasCluster(of issuer: URL) -> Bool { clusters.contains { $0.config.oidc?.issuer == issuer } }

  /// Neuer Versuch nach `.failed` mit derselben Bestätigung.
  func retryAdd() async {
    guard case .failed = addProgress, let pending = pendingAdd else { return }
    await confirmAdd(pending.id)
  }

  // MARK: Erneuern

  /// Frische Anmeldung beim Issuer des gewählten Clusters und neue Registrierung
  /// **nur** dieses Clusters (keine anderen ungefragt, auch nicht bei gleichem Issuer).
  func renew(_ id: UUID) async {
    guard let target = record(id), busy == nil, let (issuer, clientID) = target.config.oidc, clusterListReadable()
    else { return }
    let config = target.config
    busy = .signingIn
    renewProgress = RenewProgress(id: id, step: .signingIn)
    renewing = id
    // Endzustand erst, wenn nichts mehr läuft (auch der Widerruf der alten Sitzung).
    var outcome: AddProgress?
    defer {
      busy = nil
      renewing = nil
      if let outcome { renewProgress = RenewProgress(id: id, step: outcome) }
    }
    // Frische Anmeldung, solange sie nicht gespeichert ist (bei Fehler verwerfen).
    var fresh: Tokens?
    var replaced: (old: Tokens, new: Tokens)?
    do {
      let signer = try await DebugTiming.measure("dpop.key") { try await enrollment.signer(for: issuer) }
      let t = try await env.login.login(issuer: issuer, clientID: clientID, signer: signer)
      fresh = t
      renewProgress = RenewProgress(id: id, step: .signedIn)
      _ = try await needsUnboundConsent(t, config: config, newIssuer: false)
      busy = .registering
      renewProgress = RenewProgress(id: id, step: .registering)
      await stopWatcher(id)
      let notAfter = try await enrollment.enrollDevice(config: config, accessToken: t.accessToken, idToken: t.idToken)
      try await DebugTiming.measure("save") {
        let old = try await tokens.store(t, issuer: issuer)
        fresh = nil
        if let old { replaced = (old, t) }
        clientIDs.set(clientID, for: issuer)
        if let i = clusters.firstIndex(where: { $0.id == id }) {
          clusters[i].enrolledAt = env.now()
          clusters[i].deviceNotAfter = notAfter
          clusters[i].signedInAs = IDTokenName.parse(t.idToken) ?? clusters[i].signedInAs
        }
        try saveClusters(clusters)
      }
      outcome = .done
      deviceSerials[id] = nil
      recordEvents([.deviceRenewed], for: id)
      // Neue Tokens gelten für alle Cluster des Issuers: deren Watcher neu starten.
      for c in clusters where c.config.oidc?.issuer == issuer { restartWatcher(c.id) }
    } catch is LoginCancelled {
      renewProgress = nil
      restartWatcher(id)
    } catch {
      outcome = .failed(UserMessage.text(for: error))
      if let fresh { await discardFreshLogin(fresh, config: config) }
      restartWatcher(id)
    }
    if let replaced { await revokeReplaced(replaced.old, by: replaced.new, config: config) }
  }

  /// Fortschrittskarte der Erneuerung schließen.
  func clearRenewProgress() {
    guard busy == nil else { return }
    renewProgress = nil
  }

  // MARK: Entfernen

  /// Löscht die Kette des Clusters. War es der letzte Cluster seines Issuers,
  /// zuerst beim Issuer abmelden (Widerruf mit DPoP-Nachweis, Tokens und
  /// Zustimmung löschen), dann auch den Schlüssel des Issuers.
  func remove(_ id: UUID) async {
    guard let target = record(id), busy == nil, clusterListReadable() else { return }
    busy = .removing
    removing = id
    defer {
      busy = nil
      removing = nil
    }
    await stopWatcher(id)
    let issuer = target.config.oidc?.issuer
    let last = issuer.map { i in !clusters.contains { $0.id != id && $0.config.oidc?.issuer == i } } ?? false
    if last, let issuer {
      do {
        _ = try await tokens.logout(issuer: issuer)
      } catch {
        errorMessage = UserMessage.text(for: error)
        if active { startWatcher(target) }
        return
      }
    }
    do {
      try await enrollment.removeIdentity(for: target.config, lastOfIssuer: last)
    } catch {
      errorMessage = UserMessage.text(for: error)
      if active { startWatcher(target) }
      return
    }
    if last, let issuer { clientIDs.remove(issuer) }
    discardWatcher(id)
    let remaining = clusters.filter { $0.id != id }
    clusters = remaining
    states[id] = nil
    lastFetch[id] = nil
    deviceSerials[id] = nil
    nodeSettings[id] = nil
    nodeSettingsLoadError[id] = nil
    await forgetPush(id)
    do {
      try saveClusters(remaining)
    } catch {
      // Beim nächsten Start steht der Cluster wieder in der Liste: Verlauf behalten.
      keepHistory.insert(id)
      errorMessage = L10n.string("error.saveClusters")
      return
    }
    removeEvents(of: id)
  }

  // MARK: Lebenszyklus und Sperre

  /// Nur beim Kaltstart und nach dem Hintergrund: Watcher starten und (gesperrt)
  /// einmal Face ID abfragen. Sonst nichts – sonst löste die Face-ID-Abfrage
  /// selbst (inactive → active) eine Schleife aus. Liefert die Abfrage (Tests).
  @discardableResult
  func sceneBecameActive() -> Task<Void, Never>? {
    active = true
    // Start vor dem ersten Entsperren: Liste jetzt erneut lesen.
    let reloaded = reloadClustersIfNeeded()
    if reloaded { sweepInviteLeftovers() }
    // Verlauf ggf. erst jetzt lesbar: ausstehendes Löschen nachholen.
    sweepRemovedClusters()
    guard resumed else {
      if reloaded { for c in clusters { startWatcher(c) } }
      return nil
    }
    resumed = false
    fullFetched.removeAll()  // je Vordergrund-Sitzung ein ganzer Abruf
    if lockEnabled, let since = backgroundedAt {
      let away = env.now().timeIntervalSince(since)
      // Uhr zurückgestellt (negativ) oder Karenzzeit vorbei: sperren.
      if away < 0 || away >= Self.lockGracePeriod { isLocked = true }
    }
    backgroundedAt = nil
    for c in clusters { startWatcher(c) }
    if env.push != nil {
      Task {
        await self.syncPush()
        await self.refreshRelayStates()
      }
    }
    guard isLocked else { return nil }
    return Task { await unlock() }
  }

  func sceneEnteredBackground() {
    publishWidgets(force: true)  // vor dem Stoppen: danach ist kein Cluster mehr verbunden
    active = false
    resumed = true
    for id in watchers.keys {
      endTracking(id)
      enqueueWatcherOp(id) { await $0.stop() }
    }
    // Gesperrt wird erst beim Zurückkommen, wenn die Karenzzeit vorbei ist.
    // Bis dahin verdeckt die App-Übersicht (Task-Switcher) nichts Neues: der
    // Inhalt ist rein lesend und das iPhone selbst ist gesperrt.
    // Der früheste Zeitpunkt zählt (im Zweifel sperren): Während der Demo
    // kommt das echte Modell nicht zurück, mehrere Hintergrund-Phasen folgen.
    if backgroundedAt == nil { backgroundedAt = env.now() }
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

  /// Startet den Watcher und beobachtet die Zustände dieses Laufs für den
  /// Verlauf. Der Beobachter abonniert in der Warteschlange vor `start()`: so
  /// sieht er nie den Stopp eines früheren Laufs (z. B. Hintergrund).
  private func startWatcher(_ record: ClusterRecord) {
    // Eingeladener Cluster im Endzustand: frischer Watcher, damit die erneute Ablehnung wieder
    // ankommt und das ausstehende Zertifikat versucht wird (je Start einmal, keine Schleife).
    if record.config.isInvite, watcherFinal.remove(record.id) != nil, let old = watchers[record.id] {
      Task { await old.stop() }
      discardWatcher(record.id)
    }
    guard watcher(for: record) != nil else { return }
    watcherStarts += 1
    let id = record.id
    revokedFinal.remove(id)
    endTracking(id)
    let gen = trackerGen[id, default: 0]
    enqueueWatcherOp(id) { [weak self] w in
      let stream = await w.states()
      await w.start()
      await self?.beginTracking(stream, id: id, gen: gen)
    }
  }

  /// Reiht Start/Stopp eines Watchers hinter alle vorher eingereihten ein. So
  /// überholt ein Start aus dem Vordergrund nie den Stopp aus dem Hintergrund
  /// (oder umgekehrt), egal mit welcher Priorität die Aufgaben laufen.
  @discardableResult
  private func enqueueWatcherOp(
    _ id: UUID, _ op: @escaping @Sendable (PulseWatcher) async -> Void
  ) -> Task<Void, Never>? {
    guard let w = watchers[id] else { return nil }
    let previous = watcherOps[id]
    let task = Task {
      await previous?.value
      await op(w)
    }
    watcherOps[id] = task
    return task
  }

  private func restartWatcher(_ id: UUID) {
    guard active, let r = record(id) else { return }
    startWatcher(r)
  }

  private func stopWatcher(_ id: UUID) async {
    endTracking(id)
    await enqueueWatcherOp(id) { await $0.stop() }?.value
  }

  private func discardWatcher(_ id: UUID) {
    endTracking(id)
    watcherFinal.remove(id)
    revokedFinal.remove(id)
    lastPendingTry[id] = nil
    trackerGen[id] = nil
    subscriptions[id]?.cancel()
    subscriptions[id] = nil
    watchers[id] = nil
    watcherOps[id] = nil
  }

  private func watcher(for record: ClusterRecord) -> PulseWatcher? {
    if let w = watchers[record.id] { return w }
    guard let source = env.pulseSource else { return nil }
    let config = record.config, enrollment = enrollment, tokens = tokens
    let w = PulseWatcher(
      connect: {
        let device = try await enrollment.identity(for: config)
        return source(config, device)
      },
      // Eingeladenes Gerät: nie den Token-Manager fragen (die Verbindung sendet ohnehin keins).
      accessToken: { force in
        guard let issuer = config.oidc?.issuer else { return "" }
        return try await tokens.accessToken(issuer: issuer, forceRefresh: force)
      },
      invite: config.isInvite)
    watchers[record.id] = w
    let id = record.id
    subscriptions[id] = Task { [weak self] in
      for await s in await w.states() {
        guard let self else { return }
        self.mirror(s, id: id)
      }
    }
    return w
  }

  // MARK: Verlauf

  /// Einträge eines Clusters, neueste zuerst (wie `events`).
  func events(for id: UUID) -> [LogEntry] { events.filter { $0.clusterID == id } }

  /// Wartet, bis alle eingereihten Vorgänge am Verlauf erledigt sind (Tests).
  func flushEventLog() async {
    while let last = logOps {
      await last.value
      if logOps == last { return }
    }
  }

  /// Reiht einen Vorgang am Verlauf hinter alle vorherigen ein (feste
  /// Reihenfolge auch über `await` hinweg). Davor wird bei Neuinstallation
  /// geleert (scheitert das, unterbleibt der Vorgang und das Leeren wird beim
  /// nächsten versucht), danach die Anzeige erneuert. Fehler der Ablage werden
  /// nicht gemeldet und nicht protokolliert.
  @discardableResult
  private func logOp(_ op: @escaping @MainActor (EventLog) async -> Void) -> Task<Void, Never> {
    let previous = logOps
    let log = env.eventLog
    let task = Task { @MainActor [weak self] in
      await previous?.value
      guard let self else { return }
      if self.needsLogWipe {
        do {
          try await log.wipe()
          self.needsLogWipe = false
        } catch {
          return
        }
      }
      await op(log)
      await self.refreshEvents(log)
    }
    logOps = task
    return task
  }

  private func refreshEvents(_ log: EventLog) async {
    let all = await log.entries(cluster: nil)
    let known = Set(clusters.map(\.id))
    events = all.filter { known.contains($0.clusterID) || $0.kind == .clusterRemoved }
  }

  private func recordEvents(_ kinds: [LogEntry.Kind], for id: UUID) {
    logOp { log in
      for kind in kinds { try? await log.record(kind, clusterID: id) }
    }
  }

  /// Löscht die Einträge des entfernten Clusters und vermerkt nur noch
  /// „Cluster entfernt“. Ist der Verlauf nicht lesbar, holt
  /// `sweepRemovedClusters` das Löschen später nach (die gespeicherte
  /// Cluster-Liste ist die Quelle: der Cluster fehlt darin schon).
  private func removeEvents(of id: UUID) {
    logOp { log in
      do {
        try await log.removeCluster(id)
        try await log.record(.clusterRemoved, clusterID: id)
      } catch {}
    }
  }

  /// Löscht Einträge von Clustern, die nicht mehr in der Liste stehen
  /// (Löschen beim Entfernen scheiterte oder die App wurde vorher beendet).
  /// Nur mit gelesener Cluster-Liste, sonst gälten alle als entfernt.
  private func sweepRemovedClusters() {
    guard !loadFailed else { return }
    logOp { [weak self] log in
      let all = await log.entries(cluster: nil)
      guard let self, !self.loadFailed else { return }
      let known = Set(self.clusters.map(\.id)).union(self.keepHistory)
      let orphans = Set(all.filter { $0.kind != .clusterRemoved && !known.contains($0.clusterID) }.map(\.clusterID))
      for id in orphans {
        do {
          try await log.removeCluster(id)
          try await log.record(.clusterRemoved, clusterID: id)
        } catch {
          return
        }
      }
    }
  }

  /// Beobachtung des laufenden Watchers beenden (vor jedem Stopp und Neustart).
  private func endTracking(_ id: UUID) {
    trackerGen[id, default: 0] += 1
    trackers[id]?.cancel()
    trackers[id] = nil
  }

  private func beginTracking(_ stream: AsyncStream<ClusterState>, id: UUID, gen: Int) {
    guard trackerGen[id, default: 0] == gen else { return }
    trackers[id] = Task { [weak self] in
      // Erster Wert: Zustand vor diesem Lauf, kein Wechsel.
      var wasLive: Bool?
      for await state in stream {
        guard let self, !Task.isCancelled, self.trackerGen[id, default: 0] == gen else { return }
        let previous = wasLive
        if case .live = state { wasLive = true } else { wasLive = false }
        guard let previous else { continue }
        self.observe(state, id: id, wasLive: previous)
      }
    }
  }

  /// Zustandswechsel eines laufenden Watchers in den Verlauf (nur Wechsel;
  /// Wiederholungen derselben Art fängt `EventLog.record` ab).
  private func observe(_ state: ClusterState, id: UUID, wasLive: Bool) {
    switch state {
    case .live:
      if !wasLive { recordRestored(id) }
      fetchAgentHistoryIfDue(id)
      inviteMaintenance(id)
    case .noConnection:
      if wasLive { recordEvents([.connectionLost], for: id) }
    case .loginRequired:
      recordEvents([.loginRequired], for: id)
    case .notAuthorized:
      recordEvents([.notAuthorized], for: id)
    case .deviceExpired:
      break  // zeigt die Ansicht mit Erneuern-Hinweis; keine eigene Art im Verlauf
    case .updateRequired, .agentTooOld, .accessRevoked:
      break  // Hinweis in der Ansicht; keine eigene Art im Verlauf (wie Android)
    }
  }

  /// „Verbindung wiederhergestellt“ nur nach einem gemeldeten Problem
  /// (verloren, Anmeldung nötig, keine Berechtigung), auch über Neustarts hinweg.
  private func recordRestored(_ id: UUID) {
    logOp { log in
      let problems: Set<LogEntry.Kind> = [.connectionLost, .loginRequired, .notAuthorized]
      let appKinds = problems.union([.connectionRestored, .clusterAdded, .deviceEnrolled, .deviceRenewed])
      let last = await log.entries(cluster: id).first { appKinds.contains($0.kind) }
      guard let last, problems.contains(last.kind) else { return }
      try? await log.record(.connectionRestored, clusterID: id)
    }
  }

  /// Agent-Verlauf holen und zusammenführen: höchstens einmal je
  /// `eventFetchInterval` je Cluster, nur im Vordergrund, nie zwei zugleich.
  /// Nur ab dem jüngsten gespeicherten Agent-Wechsel des Clusters minus
  /// `eventFetchOverlap` (Überlappung gegen Uhrenabweichung und Replika-
  /// Versatz; Duplikate fängt `merge` ab), ohne gespeicherten Wechsel der
  /// ganze Verlauf. Der erste Abruf je Vordergrund-Sitzung holt immer den ganzen
  /// Verlauf (nur so zeigt sich eine Lücke, die ein Teil-Abruf verdeckt). Fehler bleiben still (nächster Versuch beim nächsten
  /// fälligen Puls).
  private func fetchAgentHistoryIfDue(_ id: UUID) {
    guard active, env.eventSource != nil, record(id) != nil, !fetching.contains(id) else { return }
    let now = env.now()
    if let last = lastFetch[id], now >= last, now.timeIntervalSince(last) < Self.eventFetchInterval { return }
    startHistoryFetch(id, full: !fullFetched.contains(id))
  }

  /// Startet einen Abruf (nur wenn keiner läuft); `full`: ganzer Verlauf.
  private func startHistoryFetch(_ id: UUID, full: Bool) {
    guard active, let source = env.eventSource, let r = record(id), !fetching.contains(id) else { return }
    lastFetch[id] = env.now()
    fetching.insert(id)
    let config = r.config, enrollment = enrollment, tokens = tokens, log = env.eventLog
    let task = Task { [weak self] in
      defer {
        self?.fetching.remove(id)
        self?.fetchTasks[id] = nil
      }
      // Steht das Leeren nach Neuinstallation noch aus, ist der Stand nicht maßgeblich.
      let wipePending = self?.needsLogWipe ?? true
      let newest = (wipePending || full) ? nil : await log.newestAgentChange(cluster: id)
      let since = newest.map { $0.addingTimeInterval(-Self.eventFetchOverlap) }
      guard
        let device = try? await enrollment.identity(for: config),
        let token = await Self.callToken(config, tokens: tokens),
        let history = try? await source(config, device).listEvents(since: since, accessToken: token),
        let self, self.record(id) != nil
      else { return }
      await self.logOp { [weak self] log in
        guard self?.record(id) != nil else { return }  // inzwischen entfernt
        try? await log.merge(
          agent: history.events, clusterID: id, recordingSince: history.recordingSince,
          coveredSince: history.coveredSince, truncatedBefore: history.truncatedBefore)
      }.value
      if full { self.fullFetched.insert(id) }  // erst nach erfolgreichem Zusammenführen
    }
    fetchTasks[id] = (task, full)
  }

  /// Token für einen Aufruf: bei OIDC vom Token-Manager (oder `nil`), bei einer Einladung
  /// leer, ohne den Token-Manager zu fragen (der Aufruf sendet keins).
  static func callToken(_ config: ClusterConfig, tokens: TokenManager) async -> String? {
    guard let issuer = config.oidc?.issuer else { return "" }
    return try? await tokens.accessToken(issuer: issuer)
  }

  // MARK: Aktualisieren (Ziehen)

  /// Ziehen zum Aktualisieren; `nil` = alle Cluster.
  /// Grauen Clustern (nicht live) sofort neu verbinden, ohne den Backoff
  /// abzuwarten; laufende Live-Streams bleiben. Dazu den ganzen Agent-Verlauf
  /// holen (`since` = nil), auch innerhalb der Minutengrenze automatischer
  /// Abrufe, aber nie parallel zu einem laufenden Abruf. Kehrt zurück, wenn
  /// die neu verbundenen Cluster wieder einen Puls haben und die Abrufe fertig
  /// sind, spätestens nach `refreshTimeout`. Gleichzeitige Aufrufe schließen
  /// sich je Cluster einer laufenden Aktualisierung an.
  func refresh(_ ids: [UUID]?) async {
    guard active else { return }
    let targets = (ids ?? clusters.map(\.id)).filter { record($0) != nil && !isChanging($0) }
    let tasks = targets.map { id in
      if let running = refreshTasks[id] { return running }
      let task = Task { [weak self] in
        await self?.refreshOne(id)
        self?.refreshTasks[id] = nil
      }
      refreshTasks[id] = task
      return task
    }
    for t in tasks { await t.value }
  }

  private func refreshOne(_ id: UUID) async {
    let deadline = ContinuousClock.now + refreshTimeout
    // Nur nicht verbundene Cluster neu verbinden; war er grau, ist jeder
    // Live-Zustand danach ein frischer Puls.
    if !isLive(id), !isChanging(id) { restartWatcher(id) }
    let fetch = Task { [weak self] in await self?.fetchFullHistory(id) }
    while ContinuousClock.now < deadline, !isLive(id), record(id) != nil {
      try? await Task.sleep(for: .milliseconds(50))
    }
    // Abruf höchstens bis zur Frist abwarten (er läuft danach im Hintergrund weiter).
    let remaining = deadline - ContinuousClock.now
    if remaining > .zero {
      await withTaskGroup(of: Void.self) { group in
        group.addTask { await fetch.value }
        group.addTask { try? await Task.sleep(for: remaining) }
        await group.next()
        group.cancelAll()
      }
    }
  }

  private func isChanging(_ id: UUID) -> Bool { id == renewing || id == removing }

  private func isLive(_ id: UUID) -> Bool {
    if case .live = state(of: id) { return true }
    return false
  }

  /// Ganzer Agent-Verlauf auf Wunsch des Nutzers. Läuft schon ein Abruf,
  /// wird er abgewartet; war er schon ein ganzer, genügt das.
  private func fetchFullHistory(_ id: UUID) async {
    while let running = fetchTasks[id] {
      await running.task.value
      if running.full { return }
    }
    startHistoryFetch(id, full: true)
    await fetchTasks[id]?.task.value
  }

  // MARK: Vorschau (nur Debug)

  #if DEBUG
    func setPendingForPreview(_ p: PendingCluster?) { pendingAdd = p.map { PendingCluster(config: $0.config, existing: clusters) } }
    func setAddProgressForPreview(_ p: AddProgress?) { addProgress = p }
    /// Benachrichtigungs-Abschnitt ohne Relay zeigen (Bildschirmfotos, `-KPDemoPush`).
    func setPushStateForPreview(_ s: PushUIState, for id: UUID) { pushPreview[id] = s }
    func setSleepingForPreview(until: Date, for id: UUID) { sleepingPreview[id] = until }
  #endif
}

// MARK: Anzeige eines Clusters

/// Wie ein Cluster oder die Übersicht aussieht: eine Ampelfarbe oder Blau („Plattform-Update läuft“).
/// Blau ist ein Anzeigezustand neben der Ampel, kein neuer Wert in `Light` (die Werte stehen im Verlauf).
enum DisplayLight: Equatable {
  case light(Light)
  case updating

  /// Schwere für Übersicht und Liste: grün 0, blau 1, grau 2, gelb 3, rot 4.
  var rank: Int {
    switch self {
    case .light(.green): 0
    case .updating: 1
    case .light(.grey): 2
    case .light(.yellow): 3
    case .light(.red): 4
    }
  }

  /// Schlüssel des Namens (Vorlesen der großen Ampel).
  var nameKey: String {
    switch self {
    case .light(let l): l.nameKey
    case .updating: "platformUpdate.headline"
    }
  }
}

/// Aufbereiteter Zustand eines Clusters für Übersicht und Detail.
struct ClusterSummary {
  let state: ClusterState
  let light: Light
  let pulse: Kubepulse_V1_Pulse?
  let receivedAt: Date?
  let isStale: Bool
  /// Eingeladener Cluster (ein abgelaufenes Gerät braucht dann eine neue Einladung).
  let invite: Bool
  /// Gesäuberte, gekappte Daten des Pulses; `nil` ohne Puls.
  let details: PulseDetails?
  /// Ohne Verbindung: was der Relay über den Cluster weiß (schläft, abgemeldet …); sonst `nil`.
  let silence: SilenceInfo?
  private let now: Date
  /// Laufendes Plattform-Update laut frischem Puls (auch bei Rot); sonst `nil`.
  let update: PlatformUpdate?
  /// Blau: Update läuft und die Ampel ist grün oder gelb. Rot bleibt rot, Grau (veraltet) bleibt grau.
  var isUpdating: Bool { update != nil && (light == .green || light == .yellow) }
  /// Anzeigezustand: Blau oder die Ampelfarbe.
  var display: DisplayLight { isUpdating ? .updating : .light(light) }
  /// Der Cluster schläft laut Schlafzeit: ruhige Farbe statt Grau.
  var isSleeping: Bool { if case .sleeping = silence { true } else { false } }

  /// `details`: die zum Puls schon aufbereiteten Daten (`AppModel` hält sie je
  /// Puls vor); ohne Angabe werden sie hier berechnet.
  init(state: ClusterState, now: Date, invite: Bool = false, details: PulseDetails? = nil, silence: SilenceInfo? = nil) {
    self.state = state
    self.invite = invite
    self.now = now
    if case .noConnection = state { self.silence = silence } else { self.silence = nil }
    light = KubePulseKitLight.of(state, now: now)
    if case .live(let p, let at) = state {
      pulse = p
      receivedAt = at
      isStale = KubePulseKitLight.stale(p, at, now)
      update = isStale ? nil : PlatformUpdate(p)
      self.details = details ?? PulseDetails(p)
    } else {
      pulse = nil
      receivedAt = nil
      isStale = false
      update = nil
      self.details = nil
    }
  }

  /// Nicht bereite Nodes, Name und Grund gesäubert, höchstens 20.
  var notReadyNodes: [Kubepulse_V1_NotReadyNode] { details?.notReadyNodes ?? [] }
  /// Wie vom Agenten gesendet (ungesäubert); für die Anzeige `problemGroups`.
  var crashingPods: [Kubepulse_V1_CrashingPod] { pulse?.crashingPods ?? [] }
  var hiddenNotReadyNodes: Int { details?.hiddenNotReadyNodes ?? 0 }

  /// Pods, die nicht starten („hängen“); leer bei Agenten ohne das Feld. Ungesäubert wie `crashingPods`.
  var stuckPods: [Kubepulse_V1_StuckPod] { pulse?.stuckPods ?? [] }
  /// Mit den Listen abgeglichen (`PulseDetails.count`): nie negativ, nie kleiner als die Liste.
  private var podsCrashing: Int { details?.podsCrashing ?? 0 }
  private var podsStuck: Int { details?.podsStuck ?? 0 }

  /// Crashende und hängende Pods nach Namespace, gesäubert (höchstens 20 je Art).
  var problemGroups: [ProblemGroup] { details?.problemGroups ?? [] }
  /// Pods mit Problemen, die nicht in `problemGroups` stehen („+N weitere“).
  var hiddenProblemPods: Int { details?.hiddenProblemPods ?? 0 }

  /// Hängende Rollouts, gesäubert, höchstens 20, längste zuerst; leer bei älteren Agenten.
  var stuckRollouts: [ProblemRollout] { details?.stuckRollouts ?? [] }
  /// Hängende Rollouts, die nicht in `stuckRollouts` stehen („+N weitere“).
  var hiddenRollouts: Int { details?.hiddenRollouts ?? 0 }
  /// Alle hängenden Rollouts (gelistet + „+N weitere“) für Kopfzeile und Übersicht;
  /// nie in der Pod-Kachel, Rollouts sind keine Pods.
  private var rolloutsStuck: Int { stuckRollouts.count + hiddenRollouts }
  /// Ob es den Abschnitt „Rollouts“ gibt (nur, wenn einer hängt).
  var showsRollouts: Bool { !stuckRollouts.isEmpty || hiddenRollouts > 0 }

  /// Nodes, die arbeiten, aber Aufmerksamkeit brauchen (Druck, gesperrt); Namen
  /// gesäubert, höchstens 20. Hinweise ohne bekannte Angabe (künftige Arten)
  /// fehlen. Ändern die Farbe nie. Leer bei älteren Agenten.
  var nodeNotices: [Kubepulse_V1_NodeNotice] { details?.nodeNotices ?? [] }
  var hiddenNodeNotices: Int { details?.hiddenNodeNotices ?? 0 }
  /// Ob es die Karte mit den Hinweisen gibt.
  var showsNodeNotices: Bool { !nodeNotices.isEmpty || hiddenNodeNotices > 0 }

  /// Sicherheitslücken laut Puls; `nil` ohne Puls. Ändern die Farbe nie.
  var cve: CVEList? { details?.cve }

  /// Versionen im Cluster; `nil` ohne Puls oder bei älteren Agenten. Ändern die Farbe nie.
  var clusterInfo: ClusterInfo? { details?.clusterInfo }

  /// Kern-Zertifikate laut Puls; `nil` ohne Puls oder bei einem Agenten ohne die Prüfung. Ändern die Farbe nie.
  var certs: CertList? { details?.certs }
  /// Ob es den Abschnitt „Zertifikate“ gibt: Der Agent liefert die Prüfung, und die erste ist durch.
  var showsCerts: Bool { certs?.checkedTime != nil }

  /// Auslastung des Clusters; `nil` bei älteren Agenten (dann gibt es keine Tachos).
  /// Ändert die Farbe nie.
  var resources: ResourceUse? { details?.resources }
  /// Auslastung je Node in der Reihenfolge des Agenten, Namen gesäubert, höchstens 20.
  var nodeResources: [NodeResourceUse] { details?.nodeResources ?? [] }
  /// „Die 20 am stärksten ausgelasteten von 37 Nodes“; `nil`, wenn alle Nodes gelistet sind.
  func nodesListedNote(language: String? = nil) -> String? {
    let listed = nodeResources.count
    guard listed > 0 else { return nil }
    return ResourceText.nodesListed(listed, of: Int(pulse?.nodesTotal ?? 0), language: language)
  }

  /// Überschrift des Pod-Abschnitts: ohne hängende Pods (auch ältere Agenten) wie bisher.
  var podsSectionKey: String { podsStuck > 0 ? "detail.problemPods" : "detail.crashingPods" }

  /// Dritte Kachel im Kopf: ohne hängende Pods die crashenden wie bisher, sonst beide zusammen.
  var podsTile: (value: Int, labelKey: String) {
    podsStuck > 0 ? (podsCrashing + podsStuck, "detail.podsWithProblems") : (podsCrashing, "detail.podsCrashing")
  }

  /// Pod-Teil der Zeile unter der großen Ampel über alle Cluster: „2 Pods
  /// crashen, 1 Pod hängt, 1 Rollout hängt“ oder „keine Crashes“. Veraltete
  /// Daten zählen nicht. Je Cluster höchstens `PulseDetails.maxCount`, die
  /// Summe läuft nie über.
  static func overviewPods(_ summaries: [ClusterSummary], language: String? = nil) -> String {
    var crashing = 0, stuck = 0, rollouts = 0
    for s in summaries where !s.isStale {
      crashing += s.podsCrashing
      stuck += s.podsStuck
      rollouts += s.rolloutsStuck
    }
    return ProblemText.pods(crashing: crashing, stuck: stuck, rollouts: rollouts, language: language)
      ?? L10n.string("overview.noCrashes", language: language)
  }

  /// Zeile unter der großen Ampel über alle Cluster: „3 Cluster · 9 Nodes bereit · keine Crashes · 2 nicht grün“.
  /// Ohne Cluster der Hinweis zum Hinzufügen. „N nicht grün“ steht erst ab zwei und zählt weder Schlafende
  /// noch Blau mit. (Aus `OverviewView` hierher gezogen, damit es ohne Oberfläche prüfbar ist.)
  static func overviewSubline(_ summaries: [ClusterSummary], language: String? = nil) -> String {
    if summaries.isEmpty { return L10n.string("overview.noClustersHint", language: language) }
    var ready = 0, others = 0
    for s in summaries {
      if let p = s.pulse, !s.isStale { ready += Int(p.nodesReady) }
      // Blaue (Plattform-Update) und schlafende Cluster zählen nicht mit.
      if s.display != .light(.green), !s.isUpdating, !s.isSleeping { others += 1 }
    }
    var parts = [L10n.format("overview.clusters %lld", summaries.count, language: language)]
    parts.append(L10n.format("overview.nodesReady %lld", ready, language: language))
    parts.append(overviewPods(summaries, language: language))
    if others > 1 { parts.append(L10n.format("overview.notGreen %lld", others, language: language)) }
    return parts.joined(separator: " · ")
  }

  /// Großer Satz der Übersicht: „Alles grün“ bzw. „Produktion: 1 Node nicht bereit“ (schlimmster Cluster,
  /// `worst`; `nil` ohne Cluster). (Aus `OverviewView` hierher gezogen, damit es ohne Oberfläche prüfbar ist.)
  static func overviewSentence(
    display: DisplayLight, worst: (name: String, summary: ClusterSummary)?, language: String? = nil
  ) -> String {
    guard let worst else { return L10n.string("overview.noClusters", language: language) }
    if display == .light(.green) { return L10n.string("overview.allGreen", language: language) }
    if display == .updating, let update = worst.summary.update {
      return "\(worst.name): \(PlatformUpdateText.headline(update, language: language))"
    }
    return "\(worst.name): \(worst.summary.reason(language: language))"
  }

  /// Zeile unter dem Namen im Detail: „Gelb · 3 Pods crashen“. Nennt der Grund
  /// nur die Farbe (Gelb ohne bekannten Grund), steht sie einmal da.
  func statusLine(language: String? = nil) -> String {
    let name = L10n.string(light.nameKey, language: language)
    let reason = reason(language: language)
    // „schläft bis …“, „abgemeldet seit …“ stehen für sich, ohne „Grau“.
    if silence != nil { return reason.prefix(1).uppercased() + reason.dropFirst() }
    return reason == name ? name : "\(name) · \(reason)"
  }

  /// Kurzer Grund („1 Node nicht bereit“, „Keine Verbindung“ …).
  func reason(language: String? = nil) -> String {
    switch state {
    case .noConnection:
      if let silence { return SilenceText.line(silence, now: now, language: language) }
      return L10n.string("state.noConnection", language: language)
    case .loginRequired: return L10n.string("state.loginRequired", language: language)
    case .deviceExpired:
      return L10n.string(invite ? "state.inviteExpired" : "state.deviceExpired", language: language)
    case .notAuthorized: return L10n.string("state.notAuthorized", language: language)
    case .updateRequired: return L10n.string("state.updateRequired", language: language)
    case .agentTooOld: return L10n.string("state.agentTooOld", language: language)
    case .accessRevoked: return L10n.string("state.accessRevoked", language: language)
    case .live(let p, _):
      if isStale { return L10n.string("state.stale", language: language) }
      switch light {
      case .red:
        if p.nodesTotal <= 0 { return L10n.string("reason.noNodes", language: language) }
        // Als Int gerechnet: Int32-Grenzwerte vom Agenten dürfen nicht überlaufen.
        // Nur die wirklich nicht bereiten: beitretende und Nodes in Wartung färben die Ampel nicht rot.
        let notReady = min(max(1, NodeCounts(p).notReady), PulseDetails.maxCount)
        return L10n.format("reason.nodesNotReady %lld", notReady, language: language)
      case .yellow:
        // Auch gelb nur wegen hängender Pods oder Rollouts hat einen Grund. Ohne jeden
        // bekannten Grund (z. B. künftige Ursache) nur die Farbe, nie „0 Pods crashen“.
        return ProblemText.pods(crashing: podsCrashing, stuck: podsStuck, rollouts: rolloutsStuck, language: language)
          ?? L10n.string(light.nameKey, language: language)
      case .green:
        let line = L10n.format("reason.nodesReady %lld %lld", Int(p.nodesReady), Int(p.nodesTotal), language: language)
        return ([line] + NodeText.groups(NodeCounts(p), language: language)).joined(separator: " · ")
      case .grey:
        return L10n.string("state.unknown", language: language)
      }
    }
  }
}

/// Was das Detail aus einem Puls zeigt, gesäubert und gekappt. Alles hier
/// stammt von einem Agenten, dem die App nicht blind traut; es wird einmal je
/// Puls berechnet (`AppModel.deriveDetails`), nicht bei jedem Zeichnen.
final class PulseDetails: Sendable {
  /// Größte gezeigte Zahl je Zähler (auch Summen über Cluster bleiben so klein).
  static let maxCount = 1_000_000

  /// Der Puls, aus dem die Daten stammen (zum Vergleich mit dem nächsten).
  let pulse: Kubepulse_V1_Pulse
  let notReadyNodes: [Kubepulse_V1_NotReadyNode]
  let hiddenNotReadyNodes: Int
  let podsCrashing: Int
  let podsStuck: Int
  let problemGroups: [ProblemGroup]
  let hiddenProblemPods: Int
  let stuckRollouts: [ProblemRollout]
  let hiddenRollouts: Int
  let nodeNotices: [Kubepulse_V1_NodeNotice]
  let hiddenNodeNotices: Int
  let resources: ResourceUse?
  let nodeResources: [NodeResourceUse]
  /// Sicherheitslücken (gesäubert, gekappt); ändern die Farbe nie.
  let cve: CVEList
  /// Kern-Zertifikate (gesäubert, gekappt); `nil` bei einem Agenten ohne die Prüfung. Ändern die Farbe nie.
  let certs: CertList?
  /// Versionen im Cluster (gesäubert, gekappt); `nil` bei einem älteren Agenten.
  let clusterInfo: ClusterInfo?

  init(_ p: Kubepulse_V1_Pulse) {
    pulse = p
    cve = CVEList(p)
    certs = CertList(p)
    clusterInfo = ClusterInfo(p)
    notReadyNodes = p.notReadyNodes.prefix(ProblemPods.maxListed).map {
      var n = $0
      n.name = EventLog.cleanName(n.name)
      n.reason = EventLog.clean(n.reason, max: EventLog.maxReasonLength)
      return n
    }
    let notReady = Self.count(Int(p.nodesTotal) - Int(p.nodesReady), listed: p.notReadyNodes.count)
    hiddenNotReadyNodes = notReady - notReadyNodes.count

    podsCrashing = Self.count(Int(p.podsCrashing), listed: p.crashingPods.count)
    podsStuck = Self.count(Int(p.podsStuck), listed: p.stuckPods.count)
    problemGroups = ProblemPods.groups(crashing: p.crashingPods, stuck: p.stuckPods)
    hiddenProblemPods =
      podsCrashing - min(p.crashingPods.count, ProblemPods.maxListed)
      + podsStuck - min(p.stuckPods.count, ProblemPods.maxListed)

    stuckRollouts = Rollouts.list(p.stuckRollouts)
    hiddenRollouts = Self.count(Int(p.rolloutsStuck), listed: p.stuckRollouts.count) - stuckRollouts.count

    // Erst kappen, dann aussortieren: ein Hinweis ohne bekannte Angabe (künftige
    // Art) steht nicht da und zählt auch nicht zu „+N weitere“.
    let listed = p.nodeNotices.prefix(ProblemPods.maxListed)
    nodeNotices = listed.filter { $0.memoryPressure || $0.diskPressure || $0.pidPressure || $0.unschedulable }.map {
      var n = $0
      n.name = EventLog.cleanName(n.name)
      return n
    }
    hiddenNodeNotices = min(max(0, Int(p.nodesNoticed) - listed.count), Self.maxCount)

    resources = p.hasResources ? ResourceUse(p.resources) : nil
    nodeResources = Load.nodes(p.nodeResources)
  }

  /// Zähler des Agenten, mit der Liste abgeglichen (wie Android): mindestens so
  /// viele, wie gelistet sind, nie negativ, höchstens `maxCount`.
  static func count(_ counter: Int, listed: Int) -> Int {
    min(max(counter, listed, 0), maxCount)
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
  /// Nutzlast (Claims) des ID-Tokens, ungeprüft.
  private static func claims(_ idToken: String?) -> [String: Any]? {
    guard let parts = idToken?.split(separator: ".", omittingEmptySubsequences: false), parts.count == 3 else {
      return nil
    }
    var b64 = parts[1].replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
    while b64.count % 4 != 0 { b64 += "=" }
    guard let data = Data(base64Encoded: b64) else { return nil }
    return try? JSONSerialization.jsonObject(with: data) as? [String: Any]
  }

  /// Sitzung beim Anmeldedienst (`sid`), ungeprüft; nur für die Entscheidung,
  /// ob ein Widerruf die gespeicherte Sitzung mitreißen könnte.
  static func sessionID(_ idToken: String?) -> String? {
    guard let sid = claims(idToken)?["sid"] as? String, !sid.isEmpty else { return nil }
    return sid
  }

  static func parse(_ idToken: String?) -> String? {
    guard let obj = claims(idToken) else { return nil }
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
