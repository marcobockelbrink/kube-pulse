import Foundation
import Security
import Testing
import X509
@testable import KubePulseKit

/// Gegenstelle für Einladungen (Einlösen, Verlängern, Probeaufruf) mit der Test-CA.
final class FakeInvitations: @unchecked Sendable {
  private let lock = NSLock()
  let ca: TestCA
  var redeemError: (any Error)?
  var renewError: (any Error)?
  var probeError: (any Error)?
  /// Um so viel weicht das gemeldete Ablaufdatum vom Zertifikat ab.
  var reportedOffset: TimeInterval = 0
  private(set) var csrKeys: [Certificate.PublicKey] = []
  /// Blatt (DER) der Identität, mit der ein Aufruf kam (nil = ohne Client-Zertifikat).
  private(set) var callers: [(method: String, leaf: Data?)] = []

  init(ca: TestCA) { self.ca = ca }

  func api(_ identity: DeviceIdentity?) -> any InvitationAPI { API(fake: self, leaf: identity.flatMap(leafDER)) }

  fileprivate func note(_ method: String, _ leaf: Data?, csr: Data?) throws {
    try lock.withLock {
      callers.append((method, leaf))
      if let csr { csrKeys.append(try CertificateSigningRequest(derEncoded: Array(csr)).publicKey) }
    }
  }

  fileprivate func chain(for csr: Data, notAfter: Date) throws -> [Data] {
    let req = try CertificateSigningRequest(derEncoded: Array(csr))
    return [try ca.issueClient(publicKey: req.publicKey, notAfter: notAfter), ca.der]
  }

  private struct API: InvitationAPI {
    let fake: FakeInvitations
    let leaf: Data?
    func redeem(csr: Data, invitationID: String, code: Data) async throws -> InviteRedemption {
      try fake.note("redeem", leaf, csr: csr)
      if let e = fake.redeemError { throw e }
      let notAfter = Date().addingTimeInterval(30 * 86400)
      return InviteRedemption(
        chainDER: try fake.chain(for: csr, notAfter: notAfter), notAfter: notAfter.addingTimeInterval(fake.reportedOffset), person: "anna",
        deviceID: "0123456789abcdef0123456789abcdef")
    }
    func renew(csr: Data) async throws -> (chainDER: [Data], notAfter: Date) {
      try fake.note("renew", leaf, csr: csr)
      if let e = fake.renewError { throw e }
      let notAfter = Date().addingTimeInterval(60 * 86400)
      return (try fake.chain(for: csr, notAfter: notAfter), notAfter.addingTimeInterval(fake.reportedOffset))
    }
    func probe() async throws {
      try fake.note("probe", leaf, csr: nil)
      if let e = fake.probeError { throw e }
    }
  }
}

func leafDER(_ identity: DeviceIdentity) -> Data? {
  var cert: SecCertificate?
  guard SecIdentityCopyCertificate(identity.identity, &cert) == errSecSuccess, let cert else { return nil }
  return SecCertificateCopyData(cert) as Data
}

/// Ablage der Einladungs-Identität: je Cluster ein eigener Schlüssel im selben
/// Schlüssel-Anbieter wie bei OIDC, beim Verlängern ein zweiter (ausstehender).
@Suite struct InviteEnrollmentTests {
  let ca: TestCA
  let keys = FakeKeys()
  let storage: LoggingStorage
  let invitations: FakeInvitations
  let provisional: ClusterConfig

  init() throws {
    ca = try TestCA(name: "test enrollment CA")
    storage = LoggingStorage(keys: keys)
    invitations = FakeInvitations(ca: ca)
    provisional = ClusterConfig(
      name: "Lab", addr: "kp.example.com:9090", enrollAddr: "kp.example.com:9443",
      access: .invite(person: "anna", deviceID: ""), serverCADER: Data([1]))
  }

  private func enrollment() -> DeviceEnrollment {
    let inv = invitations
    return DeviceEnrollment(
      keys: keys, store: storage, enroller: { _ in FakeEnroller(ca: ca, keys: keys) },
      invitations: { _, identity in inv.api(identity) })
  }

  private func redeemed(_ e: DeviceEnrollment) async throws -> ClusterConfig {
    let r = try await e.redeemInvitation(config: provisional, invitationID: "inv-1", code: Data(count: 32))
    var cfg = provisional
    cfg.access = .invite(person: r.person, deviceID: r.deviceID)
    return cfg
  }

  private func publicKey(_ id: DeviceIdentity) throws -> Data? {
    var key: SecKey?
    #expect(SecIdentityCopyPrivateKey(id.identity, &key) == errSecSuccess)
    return publicBytes(try #require(key))
  }

  @Test func redeemStoresIdentityOfTheCluster() async throws {
    let e = enrollment()
    let cfg = try await redeemed(e)
    let tag = DeviceEnrollment.inviteKeyTag(provisional.id)
    #expect(keys.all(tag).count == 1)
    #expect(tag.hasPrefix("key."), "KeychainWipe löscht nur key.*")
    #expect(invitations.callers.map(\.method) == ["redeem"])
    #expect(invitations.callers.first?.leaf == nil, "Einlösen ohne Client-Zertifikat")
    let id = try await e.identity(for: cfg)
    #expect(try publicKey(id) == publicBytes(keys.all(tag)[0]))
  }

  @Test func redeemFailureLeavesNothing() async throws {
    invitations.redeemError = InviteError.invalid
    let e = enrollment()
    await #expect(throws: InviteError.invalid) {
      _ = try await e.redeemInvitation(config: provisional, invitationID: "inv-1", code: Data(count: 32))
    }
    #expect(keys.all(DeviceEnrollment.inviteKeyTag(provisional.id)).isEmpty)
    #expect(await storage.items.isEmpty)
  }

  /// Verlängern: neuer Schlüssel (nie der aktuelle) unter dem ausstehenden Tag, Aufruf mit
  /// dem aktuellen Zertifikat; der aktuelle Schlüssel und die aktuelle Kette bleiben.
  @Test func renewGeneratesNewKey() async throws {
    let e = enrollment()
    let cfg = try await redeemed(e)
    let current = try await e.identity(for: cfg)
    let currentKey = try publicKey(current)

    let notAfter = try await e.renewInvite(config: cfg)

    let renew = try #require(invitations.callers.last)
    #expect(renew.method == "renew")
    #expect(renew.leaf == leafDER(current), "mit dem aktuellen Zertifikat")
    let csrKey = try #require(invitations.csrKeys.last)
    let pendingTag = DeviceEnrollment.invitePendingKeyTag(cfg.id)
    #expect(keys.all(pendingTag).count == 1)
    #expect(csrKey == (try Certificate.PrivateKey(keys.all(pendingTag)[0]).publicKey))
    #expect(publicBytes(keys.all(pendingTag)[0]) != currentKey, "neuer Schlüssel")
    #expect(try publicKey(try await e.identity(for: cfg)) == currentKey, "aktuell bleibt bis zum Wechsel")
    let pending = try #require(try await e.pendingDevice(for: cfg))
    #expect(try publicKey(pending.identity) == publicBytes(keys.all(pendingTag)[0]))
    #expect(abs(pending.notAfter.timeIntervalSince(notAfter)) < 0.001, "gespeichert als Sekunden (Double)")
  }

  /// Einlösen und Verlängern: Es gilt das frühere Datum. Meldet der Agent ein zu spätes Ablaufdatum, zählt das Zertifikat (wie Android). Sonst hielte die App die
  /// Verlängerung nie für fällig und der Zugang liefe unbemerkt ab.
  @Test(arguments: [(365.0, 0.0), (-10, -10)])
  func reportedExpiryNeverOutlivesTheCertificate(offsetDays: Double, expectedShift: Double) async throws {
    invitations.reportedOffset = offsetDays * 86400
    let e = enrollment()
    let r = try await e.redeemInvitation(config: provisional, invitationID: "inv-1", code: Data(count: 32))
    #expect(abs(r.notAfter.timeIntervalSinceNow - (30 + expectedShift) * 86400) < 60)
    let stored = try StoredChain.decode(try #require(await storage.items[DeviceEnrollment.chainAccount(provisional.id)]))
    #expect(abs(stored.notAfter.timeIntervalSince(r.notAfter)) < 0.001)

    var cfg = provisional
    cfg.access = .invite(person: r.person, deviceID: r.deviceID)
    let renewed = try await e.renewInvite(config: cfg)
    #expect(abs(renewed.timeIntervalSinceNow - (60 + expectedShift) * 86400) < 60)
    let pending = try #require(try await e.pendingDevice(for: cfg))
    #expect(abs(pending.notAfter.timeIntervalSince(renewed)) < 0.001)
    #expect(abs(try await e.promotePending(config: cfg).timeIntervalSince(renewed)) < 0.001)
  }

  @Test func renewFailureKeepsCurrentAndDropsNewKey() async throws {
    let e = enrollment()
    let cfg = try await redeemed(e)
    let before = try publicKey(try await e.identity(for: cfg))
    invitations.renewError = InviteError.unavailable
    await #expect(throws: InviteError.unavailable) { _ = try await e.renewInvite(config: cfg) }
    #expect(keys.all(DeviceEnrollment.invitePendingKeyTag(cfg.id)).isEmpty)
    #expect(try await e.pendingDevice(for: cfg) == nil)
    #expect(try publicKey(try await e.identity(for: cfg)) == before)
  }

  @Test func promotePendingReplacesCurrent() async throws {
    let e = enrollment()
    let cfg = try await redeemed(e)
    let old = try publicKey(try await e.identity(for: cfg))
    _ = try await e.renewInvite(config: cfg)
    let new = try publicKey(try #require(try await e.pendingDevice(for: cfg)).identity)

    _ = try await e.promotePending(config: cfg)

    #expect(try publicKey(try await e.identity(for: cfg)) == new)
    #expect(new != old)
    #expect(try await e.pendingDevice(for: cfg) == nil)
    #expect(keys.all(DeviceEnrollment.invitePendingKeyTag(cfg.id)).isEmpty)
    #expect(keys.all(DeviceEnrollment.inviteKeyTag(cfg.id)).map(publicBytes) == [new], "alter Schlüssel gelöscht")
  }

  @Test func removeInviteIdentityDeletesBothKeysAndChains() async throws {
    let e = enrollment()
    let cfg = try await redeemed(e)
    _ = try await e.renewInvite(config: cfg)
    try await e.removeIdentity(for: cfg, lastOfIssuer: false)
    #expect(keys.all(DeviceEnrollment.inviteKeyTag(cfg.id)).isEmpty)
    #expect(keys.all(DeviceEnrollment.invitePendingKeyTag(cfg.id)).isEmpty)
    #expect(await storage.items.isEmpty)
  }
}

/// Unterbrochener Wechsel (App beendet mitten in `promotePending`): jeder Zwischenstand der
/// Keychain hinterlässt eine funktionierende Identität, auch nach gescheitertem oder
/// gelungenem Verlängern danach.
@Suite struct InterruptedPromotionTests {
  enum Cut: CaseIterable { case afterChainSave, afterKeyRename, afterRenameBeforeOldDelete }
  enum Then: CaseIterable { case load, renewFails, renewSucceeds }

  @Test(arguments: Cut.allCases, Then.allCases)
  func interruptedPromotionKeepsWorkingIdentity(cut: Cut, then: Then) async throws {
    let ca = try TestCA(name: "test enrollment CA")
    let keys = FakeKeys()
    let storage = LoggingStorage(keys: keys)
    let invitations = FakeInvitations(ca: ca)
    let e = DeviceEnrollment(
      keys: keys, store: storage, enroller: { _ in FakeEnroller(ca: ca, keys: keys) },
      invitations: { _, identity in invitations.api(identity) })
    var cfg = ClusterConfig(
      name: "Lab", addr: "kp.example.com:9090", enrollAddr: "kp.example.com:9443",
      access: .invite(person: "anna", deviceID: ""), serverCADER: Data([1]))
    let r = try await e.redeemInvitation(config: cfg, invitationID: "inv-1", code: Data(count: 32))
    cfg.access = .invite(person: r.person, deviceID: r.deviceID)
    _ = try await e.renewInvite(config: cfg)
    let newKey = publicBytes(keys.all(DeviceEnrollment.invitePendingKeyTag(cfg.id))[0])

    // Zwischenstand herstellen, wie ihn `promotePending` hinterließe.
    switch cut {
    case .afterChainSave, .afterKeyRename:
      let pendingChain = try #require(await storage.items[DeviceEnrollment.pendingChainAccount(cfg.id)])
      try await storage.save(pendingChain, account: DeviceEnrollment.chainAccount(cfg.id))
      if cut == .afterKeyRename {
        try keys.promoteKey(from: DeviceEnrollment.invitePendingKeyTag(cfg.id), to: DeviceEnrollment.inviteKeyTag(cfg.id))
      }
    case .afterRenameBeforeOldDelete:
      // Echter Wechsel, abgebrochen zwischen Umbenennen und Löschen des alten Schlüssels.
      keys.cutAfterRename = true
      await #expect(throws: SimulatedCrash.self) { _ = try await e.promotePending(config: cfg) }
      #expect(keys.all(DeviceEnrollment.inviteKeyTag(cfg.id)).count == 2, "zwei Schlüssel unter dem aktuellen Tag")
    }

    func workingKey() async throws -> Data? {
      let id = try await e.identity(for: cfg)
      var key: SecKey?
      #expect(SecIdentityCopyPrivateKey(id.identity, &key) == errSecSuccess)
      return publicBytes(try #require(key))
    }

    switch then {
    case .load:
      #expect(try await workingKey() == newKey)
      #expect(try await e.pendingDevice(for: cfg) == nil, "Wechsel abgeschlossen, nichts mehr ausstehend")
    case .renewFails:
      invitations.renewError = InviteError.unavailable
      await #expect(throws: InviteError.unavailable) { _ = try await e.renewInvite(config: cfg) }
      #expect(try await workingKey() == newKey, "der Schlüssel des aktuellen Zertifikats bleibt")
    case .renewSucceeds:
      _ = try await e.renewInvite(config: cfg)
      #expect(try await workingKey() == newKey, "bis zum nächsten Wechsel das aktuelle")
      #expect(try await e.pendingDevice(for: cfg) != nil)
      _ = try await e.promotePending(config: cfg)
      #expect(try await workingKey() != newKey)
    }
    // Der Schlüssel des aktuellen Zertifikats liegt am Ende unter dem aktuellen Tag, allein.
    let current = try await workingKey()
    #expect(keys.all(DeviceEnrollment.inviteKeyTag(cfg.id)).map(publicBytes) == [current])
  }
}
