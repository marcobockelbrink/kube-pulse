import AuthenticationServices
import Foundation
import KubePulseKit
import LocalAuthentication
import Security
import UIKit
import UserNotifications

/// Fehler beim Zusammenbau der App; die App zeigt dann nur eine Fehlerseite
/// (fail closed, keine Keychain-Zugriffe mit falscher Gruppe).
enum AppConfigError: Error, Equatable {
  /// `KPKeychainAccessGroup` fehlt in Info.plist oder ist ungültig.
  case keychainAccessGroup
  /// Ablageort der Cluster-Liste nicht verfügbar.
  case storage
}

enum KeychainGroup {
  static let infoKey = "KPKeychainAccessGroup"
  static let suffix = "io.github.marcobockelbrink.kubepulse.shared"

  /// Volle Zugriffsgruppe aus Info.plist (`$(AppIdentifierPrefix)…shared`).
  /// Auf dem Gerät Pflicht mit Team-Präfix (10 Zeichen A–Z/0–9 und Punkt); im
  /// Simulator (ad hoc signiert, ohne Team) ist das Präfix leer.
  static func resolve(_ info: [String: Any]?, requireTeamPrefix: Bool) throws -> String {
    guard let group = info?[infoKey] as? String, !group.contains("$("), group.hasSuffix(suffix) else {
      throw AppConfigError.keychainAccessGroup
    }
    let prefix = group.dropLast(suffix.count)
    let isTeam = prefix.count == 11 && prefix.last == "."
      && prefix.dropLast().allSatisfy { ($0 >= "A" && $0 <= "Z") || ($0 >= "0" && $0 <= "9") }
    if isTeam || (!requireTeamPrefix && prefix.isEmpty) { return group }
    throw AppConfigError.keychainAccessGroup
  }
}

extension AppEnvironment {
  /// Echte Abhängigkeiten: Keychain mit geteilter Gruppe, Secure Enclave,
  /// Cluster-Liste in Application Support, eine flüchtige URLSession.
  @MainActor static func production() throws -> AppEnvironment {
    #if targetEnvironment(simulator)
      let requireTeam = false
    #else
      let requireTeam = true
    #endif
    let group = try KeychainGroup.resolve(Bundle.main.infoDictionary, requireTeamPrefix: requireTeam)
    let session = OIDCClient.makeSession()  // eine für Anmeldung, Erneuerung, Widerruf
    let eventStore: FileEventLogStore
    do { eventStore = try FileEventLogStore.standard() } catch { throw AppConfigError.storage }
    return AppEnvironment(
      clusterStore: try FileClusterStore.standard(),
      secrets: SecureStore(accessGroup: group),
      keys: DeviceKeys.provider(accessGroup: group),
      login: WebLogin(session: session),
      enroller: { AgentConnection(config: $0, device: nil) },
      pulseSource: { AgentConnection(config: $0, device: $1) },
      oidcClient: { issuer, clientID in OIDCClient(issuer: issuer, clientID: clientID, session: session) },
      ownerAuth: DeviceOwnerAuth(),
      defaults: .standard,
      now: { Date() },
      wipeSecrets: { try KeychainWipe.wipe(accessGroup: group) },
      eventLog: EventLog(store: eventStore),
      eventSource: { AgentConnection(config: $0, device: $1) },
      settings: { AgentConnection(config: $0, device: $1) },
      push: PushBuild.isEnabled(Bundle.main.infoDictionary)
        ? PushEnvironment(
          vault: PushVault(store: SecureStore(accessGroup: group)),
          relay: RelayClient(),
          access: SystemNotifications(),
          configSource: { AgentConnection(config: $0, device: $1) })
        : nil,
      widgets: WidgetPublisher(vault: WidgetVault(store: SecureStore(accessGroup: group))))
  }
}

/// Push nur in Builds mit `KPPushEnabled = YES` (Release mit `aps-environment`);
/// Debug-Builds zeigen weder Schalter noch Hinweis.
enum PushBuild {
  static let infoKey = "KPPushEnabled"
  static func isEnabled(_ info: [String: Any]?) -> Bool { (info?[infoKey] as? String) == "YES" }
}

// MARK: Mitteilungen

/// Mitteilungen über `UNUserNotificationCenter`; das APNs-Token kommt über `PushAppDelegate`.
struct SystemNotifications: NotificationAccess {
  func status() async -> NotificationPermission {
    switch await UNUserNotificationCenter.current().notificationSettings().authorizationStatus {
    case .authorized, .provisional, .ephemeral: .allowed
    case .denied: .denied
    default: .notAsked
    }
  }

  func request() async -> Bool {
    (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound])) ?? false
  }

  func registerForRemote() async {
    await MainActor.run { UIApplication.shared.registerForRemoteNotifications() }
  }

  func removeDelivered(clusterID: String) async {
    let center = UNUserNotificationCenter.current()
    let ids = await center.deliveredNotifications()
      .filter { $0.request.content.userInfo["cid"] as? String == clusterID }
      .map(\.request.identifier)
    center.removeDeliveredNotifications(withIdentifiers: ids)
  }
}

// MARK: Schlüssel

enum DeviceKeys {
  /// Auf dem Gerät immer Secure Enclave. Im Simulator ebenfalls (iOS 27.2 bildet
  /// sie nach); nur wenn das dort scheitert, Software-Schlüssel (nur Simulator).
  static func provider(accessGroup: String) -> any DeviceKeyProvider {
    #if targetEnvironment(simulator)
      if secureEnclaveWorks() { return SecureEnclaveKeyProvider(accessGroup: accessGroup) }
      return SimulatorSoftwareKeyProvider(accessGroup: accessGroup)
    #else
      return SecureEnclaveKeyProvider(accessGroup: accessGroup)
    #endif
  }

  #if targetEnvironment(simulator)
    /// Probe mit einem flüchtigen (nicht gespeicherten) SE-Schlüssel.
    private static func secureEnclaveWorks() -> Bool {
      let attrs: [String: Any] = [
        kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom,
        kSecAttrKeySizeInBits as String: 256,
        kSecAttrTokenID as String: kSecAttrTokenIDSecureEnclave,
        kSecPrivateKeyAttrs as String: [kSecAttrIsPermanent as String: false],
      ]
      var err: Unmanaged<CFError>?
      let key = SecKeyCreateRandomKey(attrs as CFDictionary, &err)
      err?.release()
      return key != nil
    }
  #endif
}

// MARK: Cluster-Liste

/// JSON in Application Support: Dateischutz „bis zum ersten Entsperren“,
/// nicht im Backup. Enthält nichts Geheimes (Adressen, Issuer, Server-CA).
struct FileClusterStore: ClusterStore {
  let url: URL

  static func standard() throws -> FileClusterStore {
    guard let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else {
      throw AppConfigError.storage
    }
    return FileClusterStore(url: base.appendingPathComponent("KubePulse", isDirectory: true)
      .appendingPathComponent("clusters.json"))
  }

  func exists() -> Bool { FileManager.default.fileExists(atPath: url.path) }

  func load() throws -> [ClusterRecord] {
    guard FileManager.default.fileExists(atPath: url.path) else { return [] }
    let d = JSONDecoder()
    d.dateDecodingStrategy = .secondsSince1970
    return try d.decode([ClusterRecord].self, from: Data(contentsOf: url))
  }

  func save(_ records: [ClusterRecord]) throws {
    var dir = url.deletingLastPathComponent()
    try FileManager.default.createDirectory(
      at: dir, withIntermediateDirectories: true,
      attributes: [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication])
    var noBackup = URLResourceValues()
    noBackup.isExcludedFromBackup = true
    try dir.setResourceValues(noBackup)
    let e = JSONEncoder()
    e.dateEncodingStrategy = .secondsSince1970
    try e.encode(records).write(to: url, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
    // Atomares Schreiben ersetzt die Datei: Attribut jedes Mal neu setzen.
    var file = url
    try file.setResourceValues(noBackup)
  }
}

// MARK: Anmeldung im Browser

/// OIDC Code + PKCE über `ASWebAuthenticationSession`. Immer frische Anmeldung
/// (`prompt=login`, `max_age=0`), weil danach das Gerät registriert wird.
/// DPoP mit dem Schlüssel des Issuers (`dpop_jkt`, Nachweis beim Code-Tausch).
/// Ungebundene Tokens werden hier angenommen (`allowUnbound`) und mit
/// `isBound == false` zurückgegeben, damit `AppModel` warnen, nach Zustimmung
/// fragen und bei Ablehnung widerrufen kann.
@MainActor
final class WebLogin: NSObject, LoginProvider, ASWebAuthenticationPresentationContextProviding {
  static let callbackScheme = "io.github.marcobockelbrink.kubepulse"
  private let session: URLSession
  private var running: ASWebAuthenticationSession?

  init(session: URLSession) {
    self.session = session
  }

  func login(issuer: URL, clientID: String, signer: DPoPSigner) async throws -> Tokens {
    let client = OIDCClient(issuer: issuer, clientID: clientID, session: session, dpop: signer, allowUnbound: true)
    let request = try await client.authorizationRequest(fresh: true)
    let presented = DebugTiming.Mark()
    let callback: URL = try await withCheckedThrowingContinuation { cont in
      let s = ASWebAuthenticationSession(url: request.url, callback: .customScheme(Self.callbackScheme)) { url, error in
        if let url {
          cont.resume(returning: url)
        } else if let e = error as? ASWebAuthenticationSessionError, e.code == .canceledLogin {
          cont.resume(throwing: LoginCancelled())
        } else {
          cont.resume(throwing: OIDCError.invalidCallback)
        }
      }
      // Bestehende Browser-Sitzung des Anmeldedienstes nutzen (SSO); prompt=login
      // erzwingt trotzdem die erneute Eingabe.
      s.prefersEphemeralWebBrowserSession = false
      s.presentationContextProvider = self
      running = s
      if !s.start() {
        running = nil
        cont.resume(throwing: OIDCError.invalidCallback)
      }
    }
    running = nil
    // Enthält die Zeit, die der Nutzer im Browser braucht.
    DebugTiming.end("auth.session", presented)
    let code = try client.authorizationCode(from: callback, state: request.state)
    return try await DebugTiming.measure("auth.exchange") {
      try await client.exchange(code: code, verifier: request.verifier)
    }
  }

  nonisolated func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
    MainActor.assumeIsolated {
      let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
      if let w = scenes.flatMap(\.windows).first(where: \.isKeyWindow) { return w }
      guard let scene = scenes.first else { return ASPresentationAnchor() }
      return UIWindow(windowScene: scene)
    }
  }
}

// MARK: Face ID / Gerätecode

struct DeviceOwnerAuth: OwnerAuthenticator {
  func authenticate(reason: String) async -> Bool {
    let ctx = LAContext()
    var err: NSError?
    guard ctx.canEvaluatePolicy(.deviceOwnerAuthentication, error: &err) else {
      // Ohne Gerätecode gibt es nichts zu prüfen; sonst gesperrt lassen.
      return (err as? LAError)?.code == .passcodeNotSet
    }
    do {
      return try await ctx.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason)
    } catch {
      return false
    }
  }
}
