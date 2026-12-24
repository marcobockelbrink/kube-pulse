import CryptoKit
import Foundation
import Security
import X509

/// Fehler rund um die Geräte-Identität. Die App zeigt bei `.reEnrollNeeded`
/// und `.expired` „Gerät neu anmelden“ (Zustand `.deviceExpired`).
public enum DeviceIdentityError: Error, Equatable, Sendable {
  /// Für den Cluster ist keine Zertifikatskette gespeichert.
  case notEnrolled
  /// Kein Schlüssel passt zur gespeicherten Kette (z. B. Schlüssel gelöscht).
  case reEnrollNeeded
  /// Das Gerätezertifikat ist abgelaufen.
  case expired
  /// Kette leer, nicht lesbar oder für einen anderen Schlüssel ausgestellt.
  case invalidChain
}

/// Identität für mTLS: `SecIdentity` aus Secure-Enclave-Schlüssel und
/// Blattzertifikat (ohne Keychain-Eintrag, `SecIdentityCreate`), dazu die
/// Zwischenzertifikate (Enrollment-CA), die der Agent im Handshake verlangt.
public struct DeviceIdentity: @unchecked Sendable {
  // @unchecked: SecIdentity/SecCertificate sind unveränderliche CF-Objekte
  // und dürfen zwischen Threads geteilt werden.
  public let identity: SecIdentity
  public let intermediates: [SecCertificate]

  /// - Parameter chainDER: [Blatt, Zwischen-CAs …] wie vom EnrollService.
  ///   Das Blatt muss zum öffentlichen Schlüssel von `key` gehören.
  public init(key: SecKey, chainDER: [Data]) throws {
    guard let leafDER = chainDER.first, let leaf = SecCertificateCreateWithData(nil, leafDER as CFData) else {
      throw DeviceIdentityError.invalidChain
    }
    guard let leafKey = DeviceIdentity.publicKeyBytes(of: leaf), leafKey == DeviceIdentity.publicKeyBytes(of: key) else {
      throw DeviceIdentityError.invalidChain
    }
    var intermediates: [SecCertificate] = []
    for der in chainDER.dropFirst() {
      guard let c = SecCertificateCreateWithData(nil, der as CFData) else { throw DeviceIdentityError.invalidChain }
      intermediates.append(c)
    }
    guard let identity = SecIdentityCreate(nil, leaf, key) else { throw DeviceIdentityError.invalidChain }
    self.identity = identity
    self.intermediates = intermediates
  }

  /// Ablauf des Gerätezertifikats: das frühere Datum aus dem Blatt und der Meldung des Agenten (wie Android). Ein zu
  /// spät gemeldetes Datum ließe die App das Verlängern verpassen.
  static func expiry(chainDER: [Data], reported: Date) throws -> Date {
    guard let leaf = chainDER.first, let cert = try? Certificate(derEncoded: Array(leaf)) else {
      throw DeviceIdentityError.invalidChain
    }
    return min(cert.notValidAfter, reported)
  }

  static func publicKeyBytes(of cert: SecCertificate) -> Data? {
    SecCertificateCopyKey(cert).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }

  static func publicKeyBytes(of key: SecKey) -> Data? {
    SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }
}

/// Gespeicherte Kette eines Clusters (Konto `chain.<clusterID>`, bei einer
/// ausstehenden Verlängerung zusätzlich `chain.<clusterID>.pending`); nicht geheim,
/// liegt aber mit in der Keychain.
struct StoredChain: Codable, Equatable {
  var chainDER: [Data]
  var notAfter: Date
  /// Lokaler Empfangszeitpunkt (nur ausstehende Ketten; fehlt in älteren Einträgen).
  var receivedAt: Date? = nil

  func encoded() throws -> Data {
    let e = JSONEncoder()
    e.dateEncodingStrategy = .secondsSince1970
    return try e.encode(self)
  }

  static func decode(_ data: Data) throws -> StoredChain {
    let d = JSONDecoder()
    d.dateDecodingStrategy = .secondsSince1970
    guard let c = try? d.decode(StoredChain.self, from: data), !c.chainDER.isEmpty else {
      throw DeviceIdentityError.invalidChain
    }
    return c
  }
}

/// Ausstehende Identität eines eingeladenen Geräts nach dem Verlängern: gilt beim
/// Agenten erst nach dem ersten erfolgreichen Aufruf damit.
public struct PendingDevice: Sendable {
  public let identity: DeviceIdentity
  public let notAfter: Date
  /// Lokaler Empfang der Antwort auf `RenewDevice`.
  public let receivedAt: Date
}

/// Gegenstelle für die Geräteanmeldung (in der App `AgentConnection`).
/// `idToken` stammt aus derselben Anmeldung wie `accessToken` (oder nil).
public protocol DeviceEnroller: Sendable {
  func enroll(csr: Data, accessToken: String, idToken: String?) async throws -> (chainDER: [Data], notAfter: Date)
}

/// Anmelden des Geräts und Laden der Identität je Cluster.
///
/// **OIDC: ein Schlüssel je Anmeldedienst** (Issuer) unter `key.<issuerID>`: Alle
/// Cluster desselben Issuers nutzen denselben Secure-Enclave-Schlüssel – für
/// die DPoP-Bindung der Tokens und für ihr jeweils eigenes Gerätezertifikat.
/// Die Kette liegt je Cluster im Konto `chain.<clusterID>`.
///
/// - Der Schlüssel entsteht vor der ersten Anmeldung beim Issuer
///   (`signer(for:)`, nötig für `dpop_jkt`) oder spätestens beim Registrieren;
///   er wird nie still ersetzt (kein Schlüsselwechsel bei Erneuerung).
/// - Passt der Schlüssel nicht zur Kette eines Clusters, ist die Kette veraltet:
///   `.reEnrollNeeded`. Der geteilte Schlüssel wird dabei nie gelöscht.
/// - Gelöscht wird er nur mit dem letzten Cluster des Issuers
///   (`removeIdentity(for:lastOfIssuer: true)`).
///
/// **Einladung: ein Schlüssel je Cluster** unter `key.invite.<clusterID>`, Kette in
/// `chain.<clusterID>`. Beim Verlängern entsteht ein neuer Schlüssel unter
/// `key.invite.<clusterID>.pending` mit der Kette in `chain.<clusterID>.pending`;
/// beide werden erst mit `promotePending` zum aktuellen (der alte Schlüssel wird
/// dabei gelöscht). Alle Schlüssel kommen vom selben `DeviceKeyProvider` (Secure
/// Enclave, „nach dem ersten Entsperren, nur dieses Gerät“) und fallen unter
/// `KeychainWipe` (`key.*`).
///
/// Alle Vorgänge laufen je Issuer bzw. je eingeladenem Cluster strikt nacheinander
/// (auch über `await` hinweg). Die App muss dafür **eine** Instanz für alle Aufrufer
/// teilen (Watcher und Anmelde-Ablauf).
public actor DeviceEnrollment {
  private let keys: any DeviceKeyProvider
  private let store: any TokenStorage
  private let now: @Sendable () -> Date
  private let enroller: @Sendable (ClusterConfig) -> any DeviceEnroller
  private let invitations: @Sendable (ClusterConfig, DeviceIdentity?) -> any InvitationAPI

  public init(
    keys: any DeviceKeyProvider, store: any TokenStorage,
    now: @escaping @Sendable () -> Date = { Date() },
    enroller: @escaping @Sendable (ClusterConfig) -> any DeviceEnroller = { AgentConnection(config: $0, identity: nil) },
    invitations: @escaping @Sendable (ClusterConfig, DeviceIdentity?) -> any InvitationAPI = {
      AgentConnection(config: $0, device: $1)
    }
  ) {
    self.keys = keys
    self.store = store
    self.now = now
    self.enroller = enroller
    self.invitations = invitations
  }

  /// Letzter eingereihter Vorgang je Issuer bzw. eingeladenem Cluster.
  private var tails: [String: Task<Void, Never>] = [:]

  /// Führt `op` aus, nachdem alle vorher unter demselben Schlüssel eingereihten
  /// Vorgänge fertig sind. Abbruch des Aufrufers bricht `op` ab.
  private func serialized<T: Sendable>(
    _ id: String, _ op: @escaping @Sendable () async throws -> T
  ) async throws -> T {
    let previous = tails[id]
    let task = Task {
      await previous?.value
      return try await op()
    }
    tails[id] = Task { _ = try? await task.value }
    return try await withTaskCancellationHandler {
      try await task.value
    } onCancel: {
      task.cancel()
    }
  }

  private func serialized<T: Sendable>(
    issuer: URL, _ op: @escaping @Sendable () async throws -> T
  ) async throws -> T {
    try await serialized(Self.issuerID(issuer), op)
  }

  /// Reihe eines Clusters: je Issuer (OIDC) bzw. je Cluster (Einladung).
  private static func lane(_ config: ClusterConfig) -> String {
    switch config.access {
    case .oidc(let issuer, _): issuerID(issuer)
    case .invite: "invite." + config.id.uuidString
    }
  }

  /// Stabile Kurzform des Issuers: erste 16 Byte von SHA-256 über die
  /// Issuer-URL genau wie in der Einrichtung, hex (32 Zeichen).
  public static func issuerID(_ issuer: URL) -> String {
    SHA256.hash(data: Data(issuer.absoluteString.utf8)).prefix(16).map { String(format: "%02x", $0) }.joined()
  }

  public static func keyTag(issuer: URL) -> String { "key.\(issuerID(issuer))" }
  public static func chainAccount(_ clusterID: UUID) -> String { "chain.\(clusterID.uuidString)" }
  /// Schlüssel eines eingeladenen Clusters.
  public static func inviteKeyTag(_ clusterID: UUID) -> String { "key.invite.\(clusterID.uuidString)" }
  /// Neuer Schlüssel einer laufenden Verlängerung (bis zum Wechsel).
  public static func invitePendingKeyTag(_ clusterID: UUID) -> String { inviteKeyTag(clusterID) + ".pending" }
  /// Kette einer laufenden Verlängerung (bis zum Wechsel).
  public static func pendingChainAccount(_ clusterID: UUID) -> String { chainAccount(clusterID) + ".pending" }

  /// DPoP-Signierer mit dem Schlüssel des Issuers; legt den Schlüssel an,
  /// falls es noch keinen gibt (vor der ersten Anmeldung: `dpop_jkt`).
  public func signer(for issuer: URL) async throws -> DPoPSigner {
    let keys = keys
    return try await serialized(issuer: issuer) { try DPoPSigner(key: try Self.issuerKey(issuer, keys: keys)) }
  }

  /// Signierer mit dem vorhandenen Schlüssel des Issuers, ohne anzulegen
  /// (für Erneuerung und Widerruf der Tokens).
  /// - Throws: `DeviceIdentityError.reEnrollNeeded`, wenn es keinen Schlüssel gibt.
  public static func existingSigner(for issuer: URL, keys: any DeviceKeyProvider) throws -> DPoPSigner {
    guard let key = try keys.key(tag: keyTag(issuer: issuer)) else { throw DeviceIdentityError.reEnrollNeeded }
    return try DPoPSigner(key: key)
  }

  /// Vorhandener Schlüssel des Issuers oder ein neuer (nur wenn keiner existiert).
  private static func issuerKey(_ issuer: URL, keys: any DeviceKeyProvider) throws -> SecKey {
    let tag = keyTag(issuer: issuer)
    if let key = try keys.key(tag: tag) { return key }
    do {
      return try keys.createKey(tag: tag)
    } catch SecureStorageError.keyExists {
      // Inzwischen angelegt (z. B. andere App-Instanz): diesen nehmen, nie ersetzen.
      guard let key = try keys.key(tag: tag) else { throw SecureStorageError.keyNotFound }
      return key
    }
  }

  /// Meldet das Gerät beim Cluster an (nur OIDC): Schlüssel des Issuers (vorhanden
  /// oder neu), CSR, Enroll, Kette prüfen und speichern. Scheitert ein Schritt,
  /// bleiben Schlüssel und bisherige Kette unberührt.
  /// - Returns: Ablaufdatum des Gerätezertifikats.
  @discardableResult
  public func enrollDevice(config: ClusterConfig, accessToken: String, idToken: String?) async throws -> Date {
    guard let issuer = config.oidc?.issuer else { throw DeviceIdentityError.notEnrolled }
    let keys = keys, store = store, enroller = enroller
    return try await serialized(issuer: issuer) {
      let (key, csr) = try await DebugTiming.measure("enroll.keyCSR") {
        let key = try Self.issuerKey(issuer, keys: keys)
        return (key, try CSR.make(key: key))
      }
      let result = try await DebugTiming.measure("enroll.rpc") {
        try await enroller(config).enroll(csr: csr, accessToken: accessToken, idToken: idToken)
      }
      return try await DebugTiming.measure("enroll.saveChain") {
        _ = try DeviceIdentity(key: key, chainDER: result.chainDER)  // Kette passt zum Schlüssel
        let notAfter = try DeviceIdentity.expiry(chainDER: result.chainDER, reported: result.notAfter)
        let stored = StoredChain(chainDER: result.chainDER, notAfter: notAfter)
        try await store.save(try stored.encoded(), account: Self.chainAccount(config.id))
        return notAfter
      }
    }
  }

  // MARK: Einladung

  /// Löst eine Einladung ein: neuer Schlüssel des Clusters (`config.id`), CSR, Aufruf am
  /// Anmelde-Port, Kette prüfen und speichern. `config` ist die vorläufige Einrichtung
  /// (Adressen und Server-CA; die Zugangsart wird nicht gelesen). Scheitert ein Schritt,
  /// bleibt nichts zurück (auch kein Schlüssel).
  /// - Parameter onSent: läuft unmittelbar bevor `RedeemInvitation` gesendet wird (danach kann
  ///   die Einladung verbraucht sein, egal welcher Fehler folgt).
  public func redeemInvitation(
    config: ClusterConfig, invitationID: String, code: Data, onSent: @escaping @Sendable () -> Void = {}
  ) async throws -> InviteRedemption {
    let keys = keys, store = store, invitations = invitations
    let tag = Self.inviteKeyTag(config.id)
    return try await serialized("invite." + config.id.uuidString) {
      // Rest eines abgebrochenen Versuchs (Schlüssel ohne Kette): ersetzen.
      try keys.deleteKey(tag: tag)
      let key = try keys.createKey(tag: tag)
      do {
        let csr = try CSR.make(key: key)
        onSent()
        var r = try await invitations(config, nil).redeem(csr: csr, invitationID: invitationID, code: code)
        _ = try DeviceIdentity(key: key, chainDER: r.chainDER)  // Kette passt zum Schlüssel
        r.notAfter = try DeviceIdentity.expiry(chainDER: r.chainDER, reported: r.notAfter)
        try await store.save(try StoredChain(chainDER: r.chainDER, notAfter: r.notAfter).encoded(),
                             account: Self.chainAccount(config.id))
        return r
      } catch {
        try? keys.deleteKey(tag: tag)
        try? await store.delete(account: Self.chainAccount(config.id))
        throw error
      }
    }
  }

  /// Verlängert das Zertifikat eines eingeladenen Clusters: **neuer** Schlüssel unter dem
  /// ausstehenden Tag, `RenewDevice` mit dem aktuellen Zertifikat, neue Kette als
  /// ausstehend speichern. Aktueller Schlüssel und aktuelle Kette bleiben unberührt; scheitert
  /// etwas, wird der neue Schlüssel wieder gelöscht.
  /// - Returns: Ablauf des neuen (ausstehenden) Zertifikats.
  public func renewInvite(config: ClusterConfig) async throws -> Date {
    guard config.isInvite else { throw DeviceIdentityError.notEnrolled }
    let keys = keys, store = store, now = now, invitations = invitations
    let pendingTag = Self.invitePendingKeyTag(config.id), pendingAccount = Self.pendingChainAccount(config.id)
    return try await serialized(Self.lane(config)) {
      try await Self.repairInvite(config, keys: keys, store: store)
      let current = try await Self.loadIdentity(config, keys: keys, store: store, now: now)
      // Eine ältere ausstehende Verlängerung wird ersetzt (der Agent ersetzt sie ebenso);
      // nie der Schlüssel des aktuellen Zertifikats (`repairInvite` hat ihn schon umbenannt).
      try await store.delete(account: pendingAccount)
      try Self.deletePendingKey(config, current: current, keys: keys)
      let key = try keys.createKey(tag: pendingTag)
      do {
        let r = try await invitations(config, current).renew(csr: try CSR.make(key: key))
        _ = try DeviceIdentity(key: key, chainDER: r.chainDER)
        let notAfter = try DeviceIdentity.expiry(chainDER: r.chainDER, reported: r.notAfter)
        let stored = StoredChain(chainDER: r.chainDER, notAfter: notAfter, receivedAt: now())
        try await store.save(try stored.encoded(), account: pendingAccount)
        return notAfter
      } catch {
        try? await store.delete(account: pendingAccount)
        try? Self.deletePendingKey(config, current: current, keys: keys)
        throw error
      }
    }
  }

  /// Löscht den Schlüssel unter dem ausstehenden Tag – außer er gehört zum aktuellen Zertifikat.
  private static func deletePendingKey(_ config: ClusterConfig, current: DeviceIdentity, keys: any DeviceKeyProvider) throws {
    let tag = invitePendingKeyTag(config.id)
    var leaf: SecCertificate?
    guard SecIdentityCopyCertificate(current.identity, &leaf) == errSecSuccess, let leaf,
      let leafKey = DeviceIdentity.publicKeyBytes(of: leaf)
    else { throw DeviceIdentityError.invalidChain }
    // Schutz zusätzlich zu `repairInvite`: der Schlüssel des aktuellen Zertifikats bleibt.
    if try keys.keys(tag: tag).contains(where: { DeviceIdentity.publicKeyBytes(of: $0) == leafKey }) { return }
    try keys.deleteKey(tag: tag)
  }

  /// Schließt einen unterbrochenen Wechsel ab (idempotent): Gehört ein Schlüssel unter dem
  /// ausstehenden Tag zum aktuellen Zertifikat, wird er zum aktuellen umbenannt (der alte
  /// gelöscht); eine ausstehende Kette, die schon die aktuelle ist, wird danach gelöscht.
  private static func repairInvite(_ config: ClusterConfig, keys: any DeviceKeyProvider, store: any TokenStorage) async throws {
    guard let data = try await store.load(account: chainAccount(config.id)), let current = try? StoredChain.decode(data)
    else { return }
    let pendingTag = invitePendingKeyTag(config.id), currentTag = inviteKeyTag(config.id)
    if try matchingKey(current, tags: [pendingTag], keys: keys) != nil {
      // Zwischen „Kette gespeichert“ und „Schlüssel umbenannt“ unterbrochen.
      try keys.promoteKey(from: pendingTag, to: currentTag)
    }
    // Zwischen „umbenannt“ und „alten gelöscht“ unterbrochen: zwei Schlüssel unter dem
    // aktuellen Tag. Nur den behalten, der zum aktuellen Zertifikat passt.
    if try keys.keys(tag: currentTag).count > 1, let keep = try matchingKey(current, tags: [currentTag], keys: keys) {
      try keys.deleteKeys(tag: currentTag, keeping: keep)
    }
    if let p = try await store.load(account: pendingChainAccount(config.id)), let pending = try? StoredChain.decode(p),
      pending.chainDER == current.chainDER
    {
      try await store.delete(account: pendingChainAccount(config.id))
    }
  }

  /// Ausstehende Identität nach einer Verlängerung, oder `nil`. Eine ausstehende Kette,
  /// die schon die aktuelle ist (Absturz mitten in `promotePending`), wird aufgeräumt.
  public func pendingDevice(for config: ClusterConfig) async throws -> PendingDevice? {
    guard config.isInvite else { return nil }
    let keys = keys, store = store
    return try await serialized(Self.lane(config)) {
      try await Self.loadPending(config, keys: keys, store: store)
    }
  }

  private static func loadPending(
    _ config: ClusterConfig, keys: any DeviceKeyProvider, store: any TokenStorage
  ) async throws -> PendingDevice? {
    try await repairInvite(config, keys: keys, store: store)
    guard let data = try await store.load(account: pendingChainAccount(config.id)) else { return nil }
    let pending = try StoredChain.decode(data)
    guard let key = try matchingKey(pending, tags: [invitePendingKeyTag(config.id)], keys: keys) else {
      // Kette ohne Schlüssel: nicht nutzbar, aufräumen.
      try await store.delete(account: pendingChainAccount(config.id))
      return nil
    }
    return PendingDevice(
      identity: try DeviceIdentity(key: key, chainDER: pending.chainDER), notAfter: pending.notAfter,
      receivedAt: pending.receivedAt ?? .distantPast)
  }

  /// Macht die ausstehende Identität zur aktuellen, nachdem ein Aufruf damit gelungen ist:
  /// Kette übernehmen, Schlüssel umbenennen (der alte wird gelöscht), ausstehende Kette
  /// löschen. Jede Unterbrechung lässt eine ladbare Identität zurück (`loadIdentity`
  /// sucht den passenden Schlüssel unter beiden Tags).
  /// - Returns: Ablauf des nun aktuellen Zertifikats.
  public func promotePending(config: ClusterConfig) async throws -> Date {
    guard config.isInvite else { throw DeviceIdentityError.notEnrolled }
    let keys = keys, store = store
    return try await serialized(Self.lane(config)) {
      try await Self.repairInvite(config, keys: keys, store: store)
      guard let data = try await store.load(account: Self.pendingChainAccount(config.id)) else {
        throw DeviceIdentityError.notEnrolled
      }
      let pending = try StoredChain.decode(data)
      guard try Self.matchingKey(pending, tags: [Self.invitePendingKeyTag(config.id)], keys: keys) != nil else {
        throw DeviceIdentityError.reEnrollNeeded
      }
      try await store.save(try StoredChain(chainDER: pending.chainDER, notAfter: pending.notAfter).encoded(),
                           account: Self.chainAccount(config.id))
      try keys.promoteKey(from: Self.invitePendingKeyTag(config.id), to: Self.inviteKeyTag(config.id))
      try await store.delete(account: Self.pendingChainAccount(config.id))
      return pending.notAfter
    }
  }

  /// Verwirft eine ausstehende Verlängerung (Schlüssel und Kette).
  public func dropPending(config: ClusterConfig) async throws {
    guard config.isInvite else { return }
    let keys = keys, store = store
    try await serialized(Self.lane(config)) {
      // Erst einen unterbrochenen Wechsel abschließen: dann liegt unter dem ausstehenden Tag
      // nie der Schlüssel des aktuellen Zertifikats.
      try await Self.repairInvite(config, keys: keys, store: store)
      try await store.delete(account: Self.pendingChainAccount(config.id))
      try keys.deleteKey(tag: Self.invitePendingKeyTag(config.id))
    }
  }

  /// Probeaufruf mit einer Identität (für den Wechsel auf das ausstehende Zertifikat).
  public func probe(config: ClusterConfig, identity: DeviceIdentity) async throws {
    try await invitations(config, identity).probe()
  }

  // MARK: Entfernen und Laden

  /// Entfernt die Geräte-Identität des Clusters: die Kette, bei OIDC und dem letzten
  /// Cluster seines Issuers auch den Schlüssel des Issuers, bei einer Einladung immer
  /// den eigenen Schlüssel und eine ausstehende Verlängerung. Fehlende Einträge sind
  /// kein Fehler.
  public func removeIdentity(for config: ClusterConfig, lastOfIssuer: Bool) async throws {
    let keys = keys, store = store
    try await serialized(Self.lane(config)) {
      try await store.delete(account: Self.chainAccount(config.id))
      switch config.access {
      case .oidc(let issuer, _):
        if lastOfIssuer { try keys.deleteKey(tag: Self.keyTag(issuer: issuer)) }
      case .invite:
        try await store.delete(account: Self.pendingChainAccount(config.id))
        try keys.deleteKey(tag: Self.invitePendingKeyTag(config.id))
        try keys.deleteKey(tag: Self.inviteKeyTag(config.id))
      }
    }
  }

  /// Identität für den Cluster: Kette laden und den Schlüssel nehmen, dessen
  /// öffentlicher Schlüssel zum Blattzertifikat passt (OIDC: Schlüssel des Issuers;
  /// Einladung: Schlüssel des Clusters). Sonst `.reEnrollNeeded`; gelöscht wird nichts.
  public func identity(for config: ClusterConfig) async throws -> DeviceIdentity {
    let keys = keys, store = store, now = now
    return try await serialized(Self.lane(config)) {
      if config.isInvite { try await Self.repairInvite(config, keys: keys, store: store) }
      return try await Self.loadIdentity(config, keys: keys, store: store, now: now)
    }
  }

  /// Ablauf des aktuell gespeicherten Gerätezertifikats (maßgeblich für Anzeige und
  /// 20-Tage-Regel), `nil` ohne Kette.
  public func currentNotAfter(for config: ClusterConfig) async throws -> Date? {
    let keys = keys, store = store
    return try await serialized(Self.lane(config)) {
      if config.isInvite { try await Self.repairInvite(config, keys: keys, store: store) }
      guard let data = try await store.load(account: Self.chainAccount(config.id)) else { return nil }
      return try StoredChain.decode(data).notAfter
    }
  }

  /// Seriennummer des aktuellen Gerätezertifikats wie beim Agenten (`big.Int.Text(16)`:
  /// Kleinbuchstaben, ohne führende Nullen), für `kubepulse device revoke`. `nil` ohne Kette.
  public func certificateSerial(for config: ClusterConfig) async throws -> String? {
    let store = store
    return try await serialized(Self.lane(config)) {
      guard let data = try await store.load(account: Self.chainAccount(config.id)) else { return nil }
      return try? Self.serialText(StoredChain.decode(data).chainDER[0])
    }
  }

  static func serialText(_ leafDER: Data) throws -> String {
    let cert = try Certificate(derEncoded: Array(leafDER))
    let hex = cert.serialNumber.bytes.map { String(format: "%02x", $0) }.joined()
    let trimmed = hex.drop { $0 == "0" }
    return trimmed.isEmpty ? "0" : String(trimmed)
  }

  private static func loadIdentity(
    _ config: ClusterConfig, keys: any DeviceKeyProvider, store: any TokenStorage, now: @Sendable () -> Date
  ) async throws -> DeviceIdentity {
    guard let data = try await store.load(account: Self.chainAccount(config.id)) else {
      throw DeviceIdentityError.notEnrolled
    }
    let chain = try StoredChain.decode(data)
    guard chain.notAfter > now() else { throw DeviceIdentityError.expired }
    let tags: [String]
    switch config.access {
    case .oidc(let issuer, _): tags = [keyTag(issuer: issuer)]
    // Nach einem Absturz mitten im Wechsel kann der passende Schlüssel noch unter dem
    // ausstehenden Tag liegen.
    case .invite: tags = [inviteKeyTag(config.id), invitePendingKeyTag(config.id)]
    }
    guard let match = try matchingKey(chain, tags: tags, keys: keys) else {
      throw DeviceIdentityError.reEnrollNeeded
    }
    return try DeviceIdentity(key: match, chainDER: chain.chainDER)
  }

  /// Schlüssel unter einem der Tags, dessen öffentlicher Schlüssel zum Blatt passt.
  private static func matchingKey(_ chain: StoredChain, tags: [String], keys: any DeviceKeyProvider) throws -> SecKey? {
    guard let leaf = SecCertificateCreateWithData(nil, chain.chainDER[0] as CFData),
      let leafKey = DeviceIdentity.publicKeyBytes(of: leaf)
    else { throw DeviceIdentityError.invalidChain }
    for tag in tags {
      if let match = try keys.keys(tag: tag).first(where: { DeviceIdentity.publicKeyBytes(of: $0) == leafKey }) {
        return match
      }
    }
    return nil
  }
}
