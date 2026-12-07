import Foundation
import Security

/// Liefert den Geräteschlüssel je Cluster (Tag `key.<clusterID>`).
/// Private Schlüssel verlassen das Gerät nie und sind nicht exportierbar.
public protocol DeviceKeyProvider: Sendable {
  /// Legt einen neuen permanenten Schlüssel an; ein vorhandener mit gleichem
  /// Tag wird vorher gelöscht (Neuanmeldung ersetzt den Schlüssel).
  func createKey(tag: String) throws -> SecKey
  /// Der Schlüssel zum Tag, oder `nil`.
  func key(tag: String) throws -> SecKey?
  /// Löscht den Schlüssel zum Tag; fehlt er, ist das kein Fehler.
  func deleteKey(tag: String) throws
}

/// EC-P-256-Schlüssel im Secure Enclave: permanent in der Data-Protection-Keychain,
/// nur auf diesem Gerät, erst nach dem ersten Entsperren nutzbar, nur zum Signieren.
public struct SecureEnclaveKeyProvider: DeviceKeyProvider {
  private let accessGroup: String?

  /// - Parameter accessGroup: volle Keychain-Zugriffsgruppe
  ///   (`<TeamID>.io.github.marcobockelbrink.kubepulse.shared`); `nil` = Standardgruppe.
  public init(accessGroup: String? = nil) {
    self.accessGroup = accessGroup
  }

  public func createKey(tag: String) throws -> SecKey {
    try KeyAttributes.createKey(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }

  public func key(tag: String) throws -> SecKey? {
    try KeyAttributes.findKey(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }

  public func deleteKey(tag: String) throws {
    try KeyAttributes.deleteKey(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }
}

#if targetEnvironment(simulator)
/// Nur im Simulator (kein Secure Enclave): Software-P-256-Schlüssel mit sonst
/// gleichen Attributen. Im Geräte-Build existiert dieser Typ nicht; das prüft
/// apps/ios/scripts/check-no-software-key.sh in CI.
public struct SimulatorSoftwareKeyProvider: DeviceKeyProvider {
  private let accessGroup: String?

  public init(accessGroup: String? = nil) {
    self.accessGroup = accessGroup
  }

  public func createKey(tag: String) throws -> SecKey {
    try KeyAttributes.createKey(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }

  public func key(tag: String) throws -> SecKey? {
    try KeyAttributes.findKey(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }

  public func deleteKey(tag: String) throws {
    try KeyAttributes.deleteKey(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }
}
#endif

/// Keychain-Attribute und -Abfragen der Geräteschlüssel (intern, testbar ohne Keychain).
enum KeyAttributes {
  static func create(tag: String, accessGroup: String?, secureEnclave: Bool) throws -> [String: Any] {
    let tagData = try tagData(tag)
    var err: Unmanaged<CFError>?
    guard let access = SecAccessControlCreateWithFlags(
      nil, kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly, .privateKeyUsage, &err)
    else {
      err?.release()
      throw SecureStorageError.unexpected(errSecParam)
    }
    var a: [String: Any] = [
      kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom,
      kSecAttrKeySizeInBits as String: 256,
      kSecUseDataProtectionKeychain as String: true,
      kSecAttrSynchronizable as String: false,
      kSecPrivateKeyAttrs as String: [
        kSecAttrIsPermanent as String: true,
        kSecAttrApplicationTag as String: tagData,
        kSecAttrAccessControl as String: access,
      ] as [String: Any],
    ]
    if secureEnclave { a[kSecAttrTokenID as String] = kSecAttrTokenIDSecureEnclave }
    if let accessGroup { a[kSecAttrAccessGroup as String] = accessGroup }
    return a
  }

  /// Abfrage nach dem privaten Schlüssel zum Tag; beim SE-Anbieter nur SE-Schlüssel.
  static func query(tag: String, accessGroup: String?, secureEnclave: Bool) -> [String: Any] {
    var q: [String: Any] = [
      kSecClass as String: kSecClassKey,
      kSecAttrKeyClass as String: kSecAttrKeyClassPrivate,
      kSecAttrApplicationTag as String: Data(tag.utf8),
      kSecUseDataProtectionKeychain as String: true,
    ]
    if secureEnclave { q[kSecAttrTokenID as String] = kSecAttrTokenIDSecureEnclave }
    if let accessGroup { q[kSecAttrAccessGroup as String] = accessGroup }
    return q
  }

  static func createKey(tag: String, accessGroup: String?, secureEnclave: Bool) throws -> SecKey {
    let attrs = try create(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    try deleteKey(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    var err: Unmanaged<CFError>?
    guard let key = SecKeyCreateRandomKey(attrs as CFDictionary, &err) else {
      let code = err.map { CFErrorGetCode($0.takeRetainedValue()) } ?? Int(errSecInternalError)
      throw mapCreateError(OSStatus(truncatingIfNeeded: code), secureEnclave: secureEnclave)
    }
    return key
  }

  static func findKey(tag: String, accessGroup: String?, secureEnclave: Bool) throws -> SecKey? {
    _ = try tagData(tag)
    var q = query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    q[kSecReturnRef as String] = true
    q[kSecMatchLimit as String] = kSecMatchLimitOne
    var out: CFTypeRef?
    let status = SecItemCopyMatching(q as CFDictionary, &out)
    switch status {
    case errSecSuccess:
      guard let out, CFGetTypeID(out) == SecKeyGetTypeID() else {
        throw SecureStorageError.unexpected(errSecInternalError)
      }
      return (out as! SecKey)  // Typ oben geprüft
    case errSecItemNotFound: return nil
    default: throw SecureStorageError(status: status)
    }
  }

  static func deleteKey(tag: String, accessGroup: String?, secureEnclave: Bool) throws {
    _ = try tagData(tag)
    let status = SecItemDelete(query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave) as CFDictionary)
    guard status == errSecSuccess || status == errSecItemNotFound else {
      throw SecureStorageError(status: status)
    }
  }

  private static func tagData(_ tag: String) throws -> Data {
    guard !tag.isEmpty else { throw SecureStorageError.invalidName }
    return Data(tag.utf8)
  }

  private static func mapCreateError(_ status: OSStatus, secureEnclave: Bool) -> SecureStorageError {
    switch status {
    case errSecMissingEntitlement, errSecInteractionNotAllowed:
      return SecureStorageError(status: status)
    case errSecUnimplemented, errSecNotAvailable:
      return secureEnclave ? .secureEnclaveUnavailable : .unexpected(status)
    default:
      return .unexpected(status)
    }
  }
}
