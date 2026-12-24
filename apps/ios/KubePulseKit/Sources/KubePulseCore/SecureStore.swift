import Foundation
import Security

/// Fehler rund um Gerät-Schlüssel, CSR und Keychain. Enthält bewusst keine
/// Schlüssel, Tokens, Konten oder Tags, nur den Fehlerfall (und den OSStatus).
public enum SecureStorageError: Error, Equatable, Sendable {
  /// Kein Keychain-Zugriff: fehlende Entitlement / Zugriffsgruppe (-34018).
  case missingEntitlement
  /// Gerät seit dem Neustart noch nicht entsperrt (errSecInteractionNotAllowed).
  case locked
  /// Kein Secure Enclave (z. B. Simulator) oder Schlüsseltyp dort nicht möglich.
  case secureEnclaveUnavailable
  /// Leerer Tag bzw. leeres Konto.
  case invalidName
  /// Unter dem Tag liegt schon ein Schlüssel (kein stilles Überschreiben).
  case keyExists
  /// Kein Schlüssel unter dem Tag (z. B. fehlender `.pending`-Schlüssel).
  case keyNotFound
  /// Der Schlüssel ist kein privater EC-P-256-Schlüssel.
  case unsupportedKey
  /// Die CSR ließ sich nicht erzeugen oder signieren.
  case csrFailed
  case unexpected(Int32)

  package init(status: OSStatus) {
    switch status {
    case errSecMissingEntitlement: self = .missingEntitlement
    case errSecInteractionNotAllowed: self = .locked
    default: self = .unexpected(status)
    }
  }
}

/// Ablage für Tokens; in der App die Keychain (`SecureStore`), in Tests ein
/// Speicher-Ersatz.
public protocol TokenStorage: Sendable {
  func save(_ data: Data, account: String) async throws
  func load(account: String) async throws -> Data?
  func delete(account: String) async throws
}

/// Ablage kleiner Geheimnisse in der iOS-Keychain (generic password).
/// Konten: `token.<issuer>` (Access/Refresh-Token als JSON), `chain.<clusterID>`
/// (Zertifikatskette des Geräts, DER). Nur auf diesem Gerät, erst nach dem
/// ersten Entsperren lesbar, nie in iCloud, in der Data-Protection-Keychain.
public actor SecureStore: TokenStorage {
  package static let service = "io.github.marcobockelbrink.kubepulse"

  private let accessGroup: String?

  /// - Parameter accessGroup: volle Keychain-Zugriffsgruppe
  ///   (`<TeamID>.io.github.marcobockelbrink.kubepulse.shared`). Die App muss in
  ///   Produktion diese geteilte Gruppe übergeben. `nil` speichert in der
  ///   Standardgruppe, aber Laden, Überschreiben und Löschen treffen dann Einträge
  ///   in **allen** Gruppen, die die App erreicht; nur für Tests ohne Profil.
  public init(accessGroup: String?) {
    self.accessGroup = accessGroup
  }

  public func save(_ data: Data, account: String) throws {
    var query = try baseQuery(account: account)
    let update: [String: Any] = [
      kSecValueData as String: data,
      kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
    ]
    var status = SecItemUpdate(query as CFDictionary, update as CFDictionary)
    if status == errSecItemNotFound {
      query.merge(update) { _, new in new }
      status = SecItemAdd(query as CFDictionary, nil)
    }
    guard status == errSecSuccess else { throw SecureStorageError(status: status) }
  }

  public func load(account: String) throws -> Data? {
    var query = try baseQuery(account: account)
    query[kSecReturnData as String] = true
    query[kSecMatchLimit as String] = kSecMatchLimitOne
    var out: CFTypeRef?
    let status = SecItemCopyMatching(query as CFDictionary, &out)
    switch status {
    case errSecSuccess:
      guard let data = out as? Data else { throw SecureStorageError.unexpected(errSecInternalError) }
      return data
    case errSecItemNotFound: return nil
    default: throw SecureStorageError(status: status)
    }
  }

  public func delete(account: String) throws {
    let status = SecItemDelete(try baseQuery(account: account) as CFDictionary)
    guard status == errSecSuccess || status == errSecItemNotFound else {
      throw SecureStorageError(status: status)
    }
  }

  private func baseQuery(account: String) throws -> [String: Any] {
    guard !account.isEmpty else { throw SecureStorageError.invalidName }
    var q: [String: Any] = [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: Self.service,
      kSecAttrAccount as String: account,
      kSecUseDataProtectionKeychain as String: true,
      kSecAttrSynchronizable as String: false,
    ]
    if let accessGroup { q[kSecAttrAccessGroup as String] = accessGroup }
    return q
  }
}

/// Leert alle Keychain-Einträge der App: Konten von `SecureStore` (`token.*`,
/// `chain.*`, `unbound.*`) und alle Geräteschlüssel `key.*` (auch `.pending`,
/// Secure Enclave und Software). Die Keychain überlebt das Löschen der App, die
/// Cluster-Liste nicht: nach einer Neuinstallation dürfen alte Tokens,
/// Schlüssel oder Zustimmungen nicht still weiter gelten.
public enum KeychainWipe {
  /// - Parameter accessGroup: wie bei `SecureStore`; `nil` trifft alle Gruppen
  ///   der App (nur Tests).
  public static func wipe(accessGroup: String?) throws {
    var items: [String: Any] = [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: SecureStore.service,
      kSecUseDataProtectionKeychain as String: true,
    ]
    if let accessGroup { items[kSecAttrAccessGroup as String] = accessGroup }
    try check(SecItemDelete(items as CFDictionary))

    var keys: [String: Any] = [
      kSecClass as String: kSecClassKey,
      kSecAttrKeyClass as String: kSecAttrKeyClassPrivate,
      kSecUseDataProtectionKeychain as String: true,
      kSecReturnAttributes as String: true,
      kSecMatchLimit as String: kSecMatchLimitAll,
    ]
    if let accessGroup { keys[kSecAttrAccessGroup as String] = accessGroup }
    var out: CFTypeRef?
    let status = SecItemCopyMatching(keys as CFDictionary, &out)
    if status == errSecItemNotFound { return }
    guard status == errSecSuccess, let found = out as? [[String: Any]] else {
      throw SecureStorageError(status: status == errSecSuccess ? errSecInternalError : status)
    }
    let prefix = Data("key.".utf8)
    for attrs in found {
      guard let tag = attrs[kSecAttrApplicationTag as String] as? Data, tag.starts(with: prefix),
        let label = attrs[kSecAttrApplicationLabel as String] as? Data
      else { continue }
      var q: [String: Any] = [
        kSecClass as String: kSecClassKey,
        kSecAttrKeyClass as String: kSecAttrKeyClassPrivate,
        kSecAttrApplicationTag as String: tag,
        kSecAttrApplicationLabel as String: label,
        kSecUseDataProtectionKeychain as String: true,
      ]
      if let accessGroup { q[kSecAttrAccessGroup as String] = accessGroup }
      try check(SecItemDelete(q as CFDictionary))
    }
  }

  private static func check(_ status: OSStatus) throws {
    guard status == errSecSuccess || status == errSecItemNotFound else { throw SecureStorageError(status: status) }
  }
}
