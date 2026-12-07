import Foundation
import Security
import Testing
@testable import KubePulseKit

// Die Schlüsselattribute werden hier ohne Keychain geprüft: `swift test` läuft
// unsigniert, permanente Keychain-Einträge scheitern dort mit -34018. Den Weg mit
// echtem, permanentem SE-Schlüssel testet SecureEnclaveKeyTests im Simulator
// (der iOS-27.2-Simulator bildet die SE nach); die geteilte Zugriffsgruppe und
// die Hardware selbst nur ein signiertes Gerät.
@Suite struct DeviceKeyTests {
  let group = "TEAMID.io.github.marcobockelbrink.kubepulse.shared"

  @Test func secureEnclaveCreateAttributes() throws {
    let a = try KeyAttributes.create(tag: "key.c1", accessGroup: group, secureEnclave: true)
    #expect(a[kSecAttrKeyType as String] as? String == kSecAttrKeyTypeECSECPrimeRandom as String)
    #expect(a[kSecAttrKeySizeInBits as String] as? Int == 256)
    #expect(a[kSecAttrTokenID as String] as? String == kSecAttrTokenIDSecureEnclave as String)
    #expect(a[kSecUseDataProtectionKeychain as String] as? Bool == true)
    #expect(a[kSecAttrAccessGroup as String] as? String == group)
    let priv = try #require(a[kSecPrivateKeyAttrs as String] as? [String: Any])
    #expect(priv[kSecAttrIsPermanent as String] as? Bool == true)
    #expect(priv[kSecAttrApplicationTag as String] as? Data == Data("key.c1".utf8))
    #expect(priv[kSecAttrAccessControl as String] != nil)
    // Nie in die iCloud-Keychain.
    #expect(a[kSecAttrSynchronizable as String] as? Bool == false)
  }

  @Test func softwareCreateAttributesHaveNoTokenID() throws {
    let a = try KeyAttributes.create(tag: "key.c1", accessGroup: nil, secureEnclave: false)
    #expect(a[kSecAttrTokenID as String] == nil)
    #expect(a[kSecAttrAccessGroup as String] == nil)
  }

  @Test func lookupIsScopedToTagClassAndToken() {
    let q = KeyAttributes.query(tag: "key.c1", accessGroup: group, secureEnclave: true)
    #expect(q[kSecClass as String] as? String == kSecClassKey as String)
    #expect(q[kSecAttrKeyClass as String] as? String == kSecAttrKeyClassPrivate as String)
    #expect(q[kSecAttrApplicationTag as String] as? Data == Data("key.c1".utf8))
    // Ein Software-Schlüssel mit gleichem Tag wird nie als SE-Schlüssel geliefert.
    #expect(q[kSecAttrTokenID as String] as? String == kSecAttrTokenIDSecureEnclave as String)
    #expect(q[kSecAttrAccessGroup as String] as? String == group)
    #expect(q[kSecUseDataProtectionKeychain as String] as? Bool == true)
  }

  @Test func emptyTagIsRejected() {
    #expect(throws: SecureStorageError.invalidName) {
      try KeyAttributes.create(tag: "", accessGroup: nil, secureEnclave: true)
    }
    #expect(throws: SecureStorageError.invalidName) {
      try SecureEnclaveKeyProvider().key(tag: "")
    }
  }

  @Test func statusMapping() {
    #expect(SecureStorageError(status: errSecMissingEntitlement) == .missingEntitlement)
    #expect(SecureStorageError(status: errSecInteractionNotAllowed) == .locked)
    #expect(SecureStorageError(status: -1) == .unexpected(-1))
  }

  @Test func storeServiceName() {
    #expect(SecureStore.service == "io.github.marcobockelbrink.kubepulse")
  }
}
