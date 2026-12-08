import Foundation

/// Ablage für Tokens; in der App die Keychain (`SecureStore`), in Tests ein
/// Speicher-Ersatz.
public protocol TokenStorage: Sendable {
  func save(_ data: Data, account: String) async throws
  func load(account: String) async throws -> Data?
  func delete(account: String) async throws
}

extension SecureStore: TokenStorage {}

/// Ergebnis der Abmeldung. Lokal gelöscht wird immer.
public enum LogoutResult: Equatable, Sendable {
  /// Refresh-Token beim Anmeldedienst widerrufen und lokal gelöscht.
  case revoked
  /// Nur lokal gelöscht; das Refresh-Token läuft beim Anmeldedienst von selbst ab.
  case localOnly(Reason)

  public enum Reason: Equatable, Sendable {
    /// Es war keine Sitzung (bzw. kein Refresh-Token) gespeichert.
    case nothingStored
    /// Der Anmeldedienst bietet keinen Widerruf an (kein `revocation_endpoint`).
    case revocationUnsupported
    /// Widerruf fehlgeschlagen (Netz, Dienst).
    case revocationFailed
  }
}

/// Tokens je Anmeldedienst (Issuer): liefert gültige Access-Tokens, erneuert
/// sie rechtzeitig (Refresh-Rotation), höchstens eine Erneuerung je Issuer
/// gleichzeitig, und meldet ab. Tokens liegen als JSON unter `token.<issuer>`.
///
/// DPoP: Erneuerung und Widerruf tragen Nachweise mit dem Schlüssel des Issuers
/// (`signer`). Ungebundene Tokens nur nach ausdrücklicher Zustimmung je Issuer
/// (`allowUnbound(issuer:)`, Eintrag `unbound.<issuer>`); eine gebundene Sitzung
/// wird nie ungebunden, und sobald ein gebundenes Token kommt, endet die Zustimmung.
public actor TokenManager {
  /// Restlaufzeit, unter der das Access-Token erneuert wird.
  static let refreshMargin: TimeInterval = 60

  private let storage: any TokenStorage
  private let now: @Sendable () -> Date
  private let client: @Sendable (URL) throws -> OIDCClient
  private let signer: @Sendable (URL) throws -> DPoPSigner?

  /// Laufende Erneuerung je Issuer; weitere Aufrufer warten auf dieselbe.
  private var inFlight: [String: Task<Tokens, any Error>] = [:]
  /// Wird bei `store` und `logout` erhöht; eine ältere Erneuerung speichert
  /// dann nicht mehr (sonst kämen gelöschte oder ersetzte Tokens zurück).
  private var generation: [String: Int] = [:]
  /// Zeitpunkte der erzwungenen Erneuerungen je Issuer (Begrenzung).
  private var forcedAt: [String: [Date]] = [:]
  /// Höchstens so viele erzwungene Erneuerungen je Issuer in `forcedWindow`.
  static let maxForcedRefreshes = 2
  static let forcedWindow: TimeInterval = 60
  /// Laufende Abmeldungen je Issuer; solange > 0, gibt es weder Token noch Erneuerung.
  private var loggingOut: [String: Int] = [:]

  /// - Parameters:
  ///   - signer: DPoP-Signierer mit dem Schlüssel des Issuers (in der App
  ///     `DeviceEnrollment.existingSigner`); wirft er, scheitert die Erneuerung.
  ///   - client: OIDC-Client für einen Issuer (Client-ID aus der
  ///     Cluster-Einrichtung). Wirft er, ist keine Erneuerung/kein Widerruf möglich.
  public init(
    storage: any TokenStorage,
    now: @escaping @Sendable () -> Date = { Date() },
    signer: @escaping @Sendable (URL) throws -> DPoPSigner?,
    client: @escaping @Sendable (URL) throws -> OIDCClient
  ) {
    self.storage = storage
    self.now = now
    self.signer = signer
    self.client = client
  }

  static func account(_ issuer: URL) -> String { "token." + issuer.absoluteString }
  static func unboundAccount(_ issuer: URL) -> String { "unbound." + issuer.absoluteString }

  /// Hat der Nutzer für diesen Issuer ungebundenen Tokens zugestimmt?
  public func allowsUnbound(issuer: URL) async throws -> Bool {
    try await storage.load(account: Self.unboundAccount(issuer)) != nil
  }

  /// Zustimmung des Nutzers: Dieser Issuer darf ungebundene Tokens liefern
  /// (Dienst ohne DPoP, z. B. Zitadel). Gilt bis zur Abmeldung oder bis der
  /// Dienst ein gebundenes Token liefert.
  public func allowUnbound(issuer: URL) async throws {
    try await storage.save(Data("1".utf8), account: Self.unboundAccount(issuer))
  }

  /// Gültiges Access-Token (noch mindestens 60 s), sonst wird erneuert.
  /// `forceRefresh` erneuert auch ein noch gültiges Token (z. B. wenn der Agent
  /// es abgelehnt hat); auch dann höchstens eine Erneuerung je Issuer gleichzeitig.
  /// Höchstens 2 erzwungene Erneuerungen je Issuer und 60 s; darüber hinaus wird
  /// `forceRefresh` ignoriert und das aktuelle (noch gültige) Token geliefert.
  /// Eine zurückgestellte Uhr öffnet das Fenster nicht vorzeitig.
  /// - Throws: `OIDCError.loginRequired`, wenn keine Sitzung (mehr) besteht;
  ///   bei Netzfehlern `OIDCError.network` (Tokens bleiben, später erneut versuchen).
  public func accessToken(issuer: URL, forceRefresh: Bool = false) async throws -> String {
    let key = Self.account(issuer)
    guard !isLoggingOut(key) else { throw OIDCError.loginRequired }
    if let running = inFlight[key] { return try await running.value.accessToken }

    let stored = try await load(key)
    // Während `load` kann eine Abmeldung begonnen oder ein anderer Aufrufer
    // die Erneuerung gestartet haben.
    guard !isLoggingOut(key), let stored else { throw OIDCError.loginRequired }
    let valid = stored.expiresAt.timeIntervalSince(now()) > Self.refreshMargin
    let forcing = valid && forceRefresh && forcedRefreshAllowed(key)
    if valid && !forcing { return stored.accessToken }

    if let running = inFlight[key] { return try await running.value.accessToken }
    guard let refreshToken = stored.refreshToken else { throw OIDCError.loginRequired }

    let gen = generation[key, default: 0]
    let wasBound = stored.isBound
    let task = Task {
      try await self.refresh(issuer: issuer, key: key, refreshToken: refreshToken, wasBound: wasBound, generation: gen)
    }
    inFlight[key] = task
    if forcing { forcedAt[key, default: []].append(now()) }
    defer { if inFlight[key] == task { inFlight[key] = nil } }
    return try await task.value.accessToken
  }

  /// Speichert Tokens nach einer Anmeldung (ersetzt eine bestehende Sitzung).
  /// - Returns: die ersetzte Sitzung (zum Widerrufen durch den Aufrufer), sonst `nil`.
  /// - Throws: `.notSenderConstrained` für ungebundene Tokens ohne Zustimmung.
  @discardableResult
  public func store(_ tokens: Tokens, issuer: URL) async throws -> Tokens? {
    let key = Self.account(issuer)
    if !tokens.isBound, !(try await allowsUnbound(issuer: issuer)) { throw OIDCError.notSenderConstrained }
    // Läuft gerade eine Erneuerung, ist deren (rotiertes) Refresh-Token das gültige.
    var previous: Tokens?
    if let running = inFlight[key] { previous = try? await running.value }
    if previous == nil { previous = try? await load(key) }
    generation[key, default: 0] += 1
    try await storage.save(try Self.encode(tokens), account: key)
    if tokens.isBound { try await storage.delete(account: Self.unboundAccount(issuer)) }
    return previous
  }

  /// Gespeicherte Sitzung des Issuers (ohne Erneuerung), sonst `nil`.
  public func storedTokens(issuer: URL) async throws -> Tokens? {
    try await load(Self.account(issuer))
  }

  /// Widerruft das Refresh-Token (falls möglich) und löscht die Tokens des
  /// Issuers. Wirft nur, wenn das lokale Löschen scheitert.
  @discardableResult
  public func logout(issuer: URL) async throws -> LogoutResult {
    let key = Self.account(issuer)
    // Vor dem ersten await: ab hier startet keine neue Erneuerung mehr.
    loggingOut[key, default: 0] += 1
    defer {
      loggingOut[key, default: 1] -= 1
      if loggingOut[key] == 0 { loggingOut[key] = nil }
    }
    generation[key, default: 0] += 1
    let myGen = generation[key, default: 0]
    // Läuft gerade eine Erneuerung, ist deren (rotiertes) Refresh-Token das gültige.
    var refreshToken: String?
    if let running = inFlight[key] { refreshToken = (try? await running.value)?.refreshToken }
    if refreshToken == nil { refreshToken = (try? await load(key))?.refreshToken }

    var result = LogoutResult.localOnly(.nothingStored)
    if let refreshToken {
      do {
        // Ohne Schlüssel (schon gelöscht) trotzdem versuchen; der Dienst kann ablehnen.
        try await client(issuer).with(dpop: try? signer(issuer), allowUnbound: true).revoke(refreshToken)
        result = .revoked
      } catch OIDCError.revocationUnsupported {
        result = .localOnly(.revocationUnsupported)
      } catch {
        result = .localOnly(.revocationFailed)
      }
    }
    // Hat sich währenddessen jemand neu angemeldet (`store`), bleibt dessen Sitzung.
    if generation[key, default: 0] == myGen {
      try await storage.delete(account: key)
      try await storage.delete(account: Self.unboundAccount(issuer))
    }
    return result
  }

  // MARK: intern

  /// Noch Platz im Fenster? Einträge zählen, bis sie 60 s alt sind; Einträge
  /// „in der Zukunft“ (Uhr zurückgestellt) zählen weiter.
  private func forcedRefreshAllowed(_ key: String) -> Bool {
    let t = now()
    let recent = forcedAt[key, default: []].filter { t.timeIntervalSince($0) < Self.forcedWindow }
    forcedAt[key] = recent
    return recent.count < Self.maxForcedRefreshes
  }

  private func refresh(
    issuer: URL, key: String, refreshToken: String, wasBound: Bool, generation gen: Int
  ) async throws -> Tokens {
    // Eine gebundene Sitzung bleibt gebunden; ungebunden nur mit Zustimmung.
    let allowUnbound = wasBound ? false : try await allowsUnbound(issuer: issuer)
    let tokens: Tokens
    do {
      tokens = try await client(issuer).with(dpop: try signer(issuer), allowUnbound: allowUnbound).refresh(refreshToken)
    } catch let e as OIDCError where Self.endsSession(e) {
      // Refresh-Token abgelaufen/widerrufen/benutzt, Client abgelehnt oder
      // Anmeldedienst nicht mehr vertrauenswürdig: die Sitzung ist weg.
      if generation[key, default: 0] == gen { try? await storage.delete(account: key) }
      throw OIDCError.loginRequired
    }
    if generation[key, default: 0] == gen {
      try await storage.save(try Self.encode(tokens), account: key)
      if tokens.isBound { try await storage.delete(account: Self.unboundAccount(issuer)) }
    }
    return tokens
  }

  private func isLoggingOut(_ key: String) -> Bool { loggingOut[key, default: 0] > 0 }

  /// Fehler, nach denen ein erneuter Versuch mit demselben Refresh-Token nie gelingt.
  static func endsSession(_ e: OIDCError) -> Bool {
    switch e {
    case .invalidGrant, .issuerMismatch, .insecureURL: true
    case .tokenEndpoint(let code): code == "invalid_client" || code == "unauthorized_client"
    default: false
    }
  }

  private func load(_ key: String) async throws -> Tokens? {
    guard let data = try await storage.load(account: key) else { return nil }
    guard let t = try? Self.decoder.decode(Tokens.self, from: data) else {
      // Unlesbarer Eintrag: verwerfen, neu anmelden.
      try? await storage.delete(account: key)
      return nil
    }
    return t
  }

  private static func encode(_ t: Tokens) throws -> Data {
    let e = JSONEncoder()
    e.dateEncodingStrategy = .secondsSince1970
    return try e.encode(t)
  }

  private static let decoder: JSONDecoder = {
    let d = JSONDecoder()
    d.dateDecodingStrategy = .secondsSince1970
    return d
  }()
}
