import Foundation
import Security

/// Liefert Geräteschlüssel nach Tag (in der App `key.<issuerID>`, s. `DeviceEnrollment`).
/// Private Schlüssel verlassen das Gerät nie und sind nicht exportierbar.
///
/// `promoteKey` erlaubt einen Schlüsselwechsel ohne Risiko für die laufende
/// Identität (neuen Schlüssel unter `<tag>.pending` anlegen, erst nach Erfolg
/// befördern). Der App-Ablauf nutzt das seit DPoP nicht mehr (ein Schlüssel je
/// Issuer, kein Wechsel); die Funktion bleibt im Kit.
///
/// Nicht nebenläufig je Tag: Aufrufe für denselben Tag muss der Aufrufer
/// nacheinander ausführen (Prüfen-dann-Anlegen ist nicht atomar).
public protocol DeviceKeyProvider: Sendable {
  /// Legt einen neuen permanenten Schlüssel an. Liegt unter dem Tag schon einer,
  /// wirft das `SecureStorageError.keyExists` (kein stilles Ersetzen).
  func createKey(tag: String) throws -> SecKey
  /// Der Schlüssel zum Tag, oder `nil`.
  func key(tag: String) throws -> SecKey?
  /// Alle Schlüssel unter dem Tag. Normal 0 oder 1; 2 nach einem Absturz
  /// mitten in `promoteKey` (neuer umbenannt, alter noch nicht gelöscht).
  func keys(tag: String) throws -> [SecKey]
  /// Löscht den Schlüssel zum Tag; fehlt er, ist das kein Fehler.
  func deleteKey(tag: String) throws
  /// Löscht alle Schlüssel unter dem Tag außer `keep` (gleicher öffentlicher
  /// Schlüssel). Reparatur nach einem abgebrochenen `promoteKey`.
  func deleteKeys(tag: String, keeping keep: SecKey) throws
  /// Macht den Schlüssel unter `pendingTag` zum Schlüssel unter `tag`: löscht
  /// den alten unter `tag` (falls vorhanden) und benennt den neuen um. Fehlt der
  /// Schlüssel unter `pendingTag`, wirft das `.keyNotFound`, der alte bleibt.
  func promoteKey(from pendingTag: String, to tag: String) throws
}

/// EC-P-256-Schlüssel im Secure Enclave: permanent in der Data-Protection-Keychain,
/// nur auf diesem Gerät, erst nach dem ersten Entsperren nutzbar, nur zum Signieren.
public struct SecureEnclaveKeyProvider: DeviceKeyProvider {
  private let accessGroup: String?

  /// - Parameter accessGroup: volle Keychain-Zugriffsgruppe
  ///   (`<TeamID>.io.github.marcobockelbrink.kubepulse.shared`). Die App muss in
  ///   Produktion diese geteilte Gruppe übergeben. `nil` legt in der Standardgruppe
  ///   an, aber Suchen, Löschen und Umbenennen treffen dann Schlüssel in **allen**
  ///   Gruppen, die die App erreicht; nur für Tests ohne Provisioning-Profil.
  public init(accessGroup: String? = nil) {
    self.accessGroup = accessGroup
  }

  public func createKey(tag: String) throws -> SecKey {
    try KeyAttributes.createKey(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }

  public func key(tag: String) throws -> SecKey? {
    try KeyAttributes.findKey(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }

  public func keys(tag: String) throws -> [SecKey] {
    try KeyAttributes.findKeys(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }

  public func deleteKey(tag: String) throws {
    try KeyAttributes.deleteKey(tag: tag, accessGroup: accessGroup, secureEnclave: true)
  }

  public func deleteKeys(tag: String, keeping keep: SecKey) throws {
    try KeyAttributes.deleteKeys(tag: tag, keeping: keep, accessGroup: accessGroup, secureEnclave: true)
  }

  public func promoteKey(from pendingTag: String, to tag: String) throws {
    try KeyAttributes.promoteKey(from: pendingTag, to: tag, accessGroup: accessGroup, secureEnclave: true)
  }
}

#if targetEnvironment(simulator)
/// Nur im Simulator (kein Secure Enclave): Software-P-256-Schlüssel mit sonst
/// gleichen Attributen. Im Geräte-Build existiert dieser Typ nicht; das prüft
/// apps/ios/scripts/check-no-software-key.sh in CI.
public struct SimulatorSoftwareKeyProvider: DeviceKeyProvider {
  private let accessGroup: String?

  /// - Parameter accessGroup: wie bei `SecureEnclaveKeyProvider`; `nil` trifft
  ///   beim Suchen, Löschen und Umbenennen alle erreichbaren Gruppen.
  public init(accessGroup: String? = nil) {
    self.accessGroup = accessGroup
  }

  public func createKey(tag: String) throws -> SecKey {
    try KeyAttributes.createKey(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }

  public func key(tag: String) throws -> SecKey? {
    try KeyAttributes.findKey(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }

  public func keys(tag: String) throws -> [SecKey] {
    try KeyAttributes.findKeys(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }

  public func deleteKey(tag: String) throws {
    try KeyAttributes.deleteKey(tag: tag, accessGroup: accessGroup, secureEnclave: false)
  }

  public func deleteKeys(tag: String, keeping keep: SecKey) throws {
    try KeyAttributes.deleteKeys(tag: tag, keeping: keep, accessGroup: accessGroup, secureEnclave: false)
  }

  public func promoteKey(from pendingTag: String, to tag: String) throws {
    try KeyAttributes.promoteKey(from: pendingTag, to: tag, accessGroup: accessGroup, secureEnclave: false)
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
    // Nie still ersetzen: eine laufende Identität bleibt, bis promoteKey sie ablöst.
    if try findKey(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave) != nil {
      throw SecureStorageError.keyExists
    }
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

  static func findKeys(tag: String, accessGroup: String?, secureEnclave: Bool) throws -> [SecKey] {
    _ = try tagData(tag)
    var q = query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    q[kSecReturnRef as String] = true
    q[kSecMatchLimit as String] = kSecMatchLimitAll
    var out: CFTypeRef?
    let status = SecItemCopyMatching(q as CFDictionary, &out)
    switch status {
    case errSecSuccess:
      guard let refs = out as? [AnyObject] else { throw SecureStorageError.unexpected(errSecInternalError) }
      return try refs.map {
        guard CFGetTypeID($0) == SecKeyGetTypeID() else { throw SecureStorageError.unexpected(errSecInternalError) }
        return ($0 as! SecKey)  // Typ oben geprüft
      }
    case errSecItemNotFound: return []
    default: throw SecureStorageError(status: status)
    }
  }

  /// Löscht unter dem Tag alle Schlüssel, deren Public-Key-Hash
  /// (kSecAttrApplicationLabel) nicht der von `keep` ist.
  static func deleteKeys(tag: String, keeping keep: SecKey, accessGroup: String?, secureEnclave: Bool) throws {
    guard let attrs = SecKeyCopyAttributes(keep) as? [String: Any],
      let keepLabel = attrs[kSecAttrApplicationLabel as String] as? Data
    else { throw SecureStorageError.unsupportedKey }
    for label in try applicationLabels(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave) where label != keepLabel {
      var q = query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
      q[kSecAttrApplicationLabel as String] = label
      let del = SecItemDelete(q as CFDictionary)
      guard del == errSecSuccess || del == errSecItemNotFound else { throw SecureStorageError(status: del) }
    }
  }

  static func deleteKey(tag: String, accessGroup: String?, secureEnclave: Bool) throws {
    _ = try tagData(tag)
    let status = SecItemDelete(query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave) as CFDictionary)
    guard status == errSecSuccess || status == errSecItemNotFound else {
      throw SecureStorageError(status: status)
    }
  }

  static func promoteKey(from pendingTag: String, to tag: String, accessGroup: String?, secureEnclave: Bool) throws {
    let newTag = try tagData(tag)
    _ = try tagData(pendingTag)
    guard pendingTag != tag else { throw SecureStorageError.invalidName }
    // Genau ein neuer Schlüssel des richtigen Typs (beim SE-Anbieter: SE-Token).
    let pendingLabels = try applicationLabels(tag: pendingTag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    guard let pendingLabel = pendingLabels.first else { throw SecureStorageError.keyNotFound }
    guard pendingLabels.count == 1 else { throw SecureStorageError.keyExists }
    // Reihenfolge: alte Schlüssel merken (Public-Key-Hash), neuen umbenennen,
    // erst dann die alten löschen. Scheitert das Umbenennen, bleibt der alte.
    let oldLabels = try applicationLabels(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    // SecItemUpdate lehnt kSecAttrTokenID in der Abfrage ab (errSecNoSuchAttr);
    // der Public-Key-Hash des oben (mit Token-Filter) gefundenen Schlüssels
    // bestimmt ihn eindeutig.
    var update = query(tag: pendingTag, accessGroup: accessGroup, secureEnclave: false)
    update[kSecAttrApplicationLabel as String] = pendingLabel
    let status = SecItemUpdate(
      update as CFDictionary,
      [kSecAttrApplicationTag as String: newTag] as CFDictionary)
    guard status == errSecSuccess else { throw SecureStorageError(status: status) }
    for label in oldLabels {
      var q = query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
      q[kSecAttrApplicationLabel as String] = label
      let del = SecItemDelete(q as CFDictionary)
      guard del == errSecSuccess || del == errSecItemNotFound else { throw SecureStorageError(status: del) }
    }
  }

  /// Public-Key-Hashes (kSecAttrApplicationLabel) aller Schlüssel unter dem Tag.
  private static func applicationLabels(tag: String, accessGroup: String?, secureEnclave: Bool) throws -> [Data] {
    var q = query(tag: tag, accessGroup: accessGroup, secureEnclave: secureEnclave)
    q[kSecReturnAttributes as String] = true
    q[kSecMatchLimit as String] = kSecMatchLimitAll
    var out: CFTypeRef?
    let status = SecItemCopyMatching(q as CFDictionary, &out)
    switch status {
    case errSecSuccess:
      guard let items = out as? [[String: Any]] else { throw SecureStorageError.unexpected(errSecInternalError) }
      return try items.map {
        guard let label = $0[kSecAttrApplicationLabel as String] as? Data else {
          throw SecureStorageError.unexpected(errSecInternalError)
        }
        return label
      }
    case errSecItemNotFound: return []
    default: throw SecureStorageError(status: status)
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
