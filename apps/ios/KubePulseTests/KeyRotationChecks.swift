import Foundation
import KubePulseKit
import Security
import XCTest

// Gemeinsame Prüfungen für beide Schlüssel-Anbieter (SE und Simulator-Software):
// kein stilles Löschen beim Anlegen, Austausch nur über promoteKey.
// Ablauf bei Neuanmeldung (Task 11/12): Schlüssel unter `key.<id>.pending`
// anlegen → CSR → Enroll → Kette speichern → promoteKey(from: pending, to: key.<id>).
enum KeyRotationChecks {
  static func publicBytes(_ key: SecKey) -> Data? {
    SecKeyCopyPublicKey(key).flatMap { SecKeyCopyExternalRepresentation($0, nil) } as Data?
  }

  static func createOnExistingTagThrowsAndKeepsKey(_ keys: some DeviceKeyProvider, tag: String,
                                                    file: StaticString = #filePath, line: UInt = #line) throws {
    let first = try keys.createKey(tag: tag)
    XCTAssertThrowsError(try keys.createKey(tag: tag), file: file, line: line) {
      XCTAssertEqual($0 as? SecureStorageError, .keyExists, file: file, line: line)
    }
    let found = try XCTUnwrap(try keys.key(tag: tag), file: file, line: line)
    XCTAssertEqual(publicBytes(found), publicBytes(first), file: file, line: line)
  }

  static func promoteReplacesOldWithPending(_ keys: some DeviceKeyProvider, tag: String,
                                            file: StaticString = #filePath, line: UInt = #line) throws {
    let pending = tag + ".pending"
    defer { try? keys.deleteKey(tag: pending) }
    let old = try keys.createKey(tag: tag)
    let new = try keys.createKey(tag: pending)
    XCTAssertNotEqual(publicBytes(old), publicBytes(new), file: file, line: line)

    try keys.promoteKey(from: pending, to: tag)

    let found = try XCTUnwrap(try keys.key(tag: tag), file: file, line: line)
    XCTAssertEqual(publicBytes(found), publicBytes(new), file: file, line: line)
    XCTAssertNil(try keys.key(tag: pending), file: file, line: line)
  }

  static func promoteWithoutPendingKeepsOld(_ keys: some DeviceKeyProvider, tag: String,
                                            file: StaticString = #filePath, line: UInt = #line) throws {
    let old = try keys.createKey(tag: tag)
    XCTAssertThrowsError(try keys.promoteKey(from: tag + ".pending", to: tag), file: file, line: line) {
      XCTAssertEqual($0 as? SecureStorageError, .keyNotFound, file: file, line: line)
    }
    let found = try XCTUnwrap(try keys.key(tag: tag), file: file, line: line)
    XCTAssertEqual(publicBytes(found), publicBytes(old), file: file, line: line)
  }

  static func promoteWithoutOldKeyRenames(_ keys: some DeviceKeyProvider, tag: String,
                                          file: StaticString = #filePath, line: UInt = #line) throws {
    let pending = tag + ".pending"
    defer { try? keys.deleteKey(tag: pending) }
    let new = try keys.createKey(tag: pending)
    try keys.promoteKey(from: pending, to: tag)
    let found = try XCTUnwrap(try keys.key(tag: tag), file: file, line: line)
    XCTAssertEqual(publicBytes(found), publicBytes(new), file: file, line: line)
  }
}
