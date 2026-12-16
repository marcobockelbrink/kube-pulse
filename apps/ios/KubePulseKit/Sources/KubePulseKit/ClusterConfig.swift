import Foundation

/// Wie das Gerät beim Cluster angemeldet ist.
public enum ClusterAccess: Equatable, Sendable {
  /// OIDC-Anmeldung: Aussteller und Client-ID; Aufrufe tragen ein Token.
  case oidc(issuer: URL, clientID: String)
  /// Per Einladung: Person und Geräte-Kennung aus der Antwort des Agenten.
  /// Aufrufe tragen kein Token, nur das Gerätezertifikat.
  case invite(person: String, deviceID: String)
}

/// Einrichtung eines Clusters. Enthält nichts Geheimes: Adressen, Zugangsart
/// (OIDC-Aussteller und Client-ID bzw. Person und Geräte-Kennung) und die
/// öffentliche Server-CA (DER).
public struct ClusterConfig: Codable, Sendable, Identifiable, Equatable {
  public var id: UUID
  /// Anzeigename; vom Nutzer änderbar (siehe ClusterRename).
  public var name: String
  /// Name aus dem Einrichtungs-Link; bleibt auch nach dem Umbenennen erhalten
  /// („Originalname wiederherstellen“).
  public var originalName: String
  public var addr: String
  public var enrollAddr: String
  public var access: ClusterAccess
  public var serverCADER: Data

  public init(id: UUID = UUID(), name: String, addr: String, enrollAddr: String, access: ClusterAccess, serverCADER: Data,
              originalName: String? = nil) {
    self.id = id
    self.name = name
    self.originalName = originalName ?? name
    self.addr = addr
    self.enrollAddr = enrollAddr
    self.access = access
    self.serverCADER = serverCADER
  }

  /// OIDC-Cluster (wie bisher).
  public init(id: UUID = UUID(), name: String, addr: String, enrollAddr: String, issuer: URL, clientID: String, serverCADER: Data,
              originalName: String? = nil) {
    self.init(id: id, name: name, addr: addr, enrollAddr: enrollAddr, access: .oidc(issuer: issuer, clientID: clientID),
              serverCADER: serverCADER, originalName: originalName)
  }

  /// Aussteller und Client-ID bei OIDC; `nil` bei Einladung (dort gibt es keinen Aussteller).
  public var oidc: (issuer: URL, clientID: String)? {
    if case .oidc(let issuer, let clientID) = access { return (issuer, clientID) }
    return nil
  }

  /// `true` bei einem per Einladung hinzugefügten Cluster.
  public var isInvite: Bool {
    if case .invite = access { return true }
    return false
  }

  // MARK: Codable
  //
  // Format der gespeicherten Liste: OIDC-Cluster schreiben wie bis Build 10
  // `issuer` und `clientID` auf oberster Ebene (alte Listen lesen sich ohne
  // Umbau; ein OIDC-Eintrag bleibt auch für ältere Builds lesbar). Eingeladene
  // Cluster schreiben stattdessen `invitePerson` und `inviteDeviceID`.

  private enum CodingKeys: String, CodingKey {
    case id, name, originalName, addr, enrollAddr, issuer, clientID, invitePerson, inviteDeviceID, serverCADER
  }

  public init(from decoder: any Decoder) throws {
    let c = try decoder.container(keyedBy: CodingKeys.self)
    id = try c.decode(UUID.self, forKey: .id)
    name = try c.decode(String.self, forKey: .name)
    // Einträge ohne originalName (ältere Builds) bekommen den Anzeigenamen.
    originalName = try c.decodeIfPresent(String.self, forKey: .originalName) ?? name
    addr = try c.decode(String.self, forKey: .addr)
    enrollAddr = try c.decode(String.self, forKey: .enrollAddr)
    serverCADER = try c.decode(Data.self, forKey: .serverCADER)
    if let person = try c.decodeIfPresent(String.self, forKey: .invitePerson) {
      // Nie beides: ein Eintrag mit Aussteller und Einladung ist kaputt.
      guard !c.contains(.issuer), !c.contains(.clientID) else {
        throw DecodingError.dataCorruptedError(forKey: .invitePerson, in: c, debugDescription: "invite with issuer")
      }
      access = .invite(person: person, deviceID: try c.decode(String.self, forKey: .inviteDeviceID))
    } else {
      access = .oidc(issuer: try c.decode(URL.self, forKey: .issuer), clientID: try c.decode(String.self, forKey: .clientID))
    }
  }

  public func encode(to encoder: any Encoder) throws {
    var c = encoder.container(keyedBy: CodingKeys.self)
    try c.encode(id, forKey: .id)
    try c.encode(name, forKey: .name)
    try c.encode(originalName, forKey: .originalName) // unbekannter Schlüssel: ältere Builds ignorieren ihn beim Lesen
    try c.encode(addr, forKey: .addr)
    try c.encode(enrollAddr, forKey: .enrollAddr)
    switch access {
    case .oidc(let issuer, let clientID):
      try c.encode(issuer, forKey: .issuer)
      try c.encode(clientID, forKey: .clientID)
    case .invite(let person, let deviceID):
      try c.encode(person, forKey: .invitePerson)
      try c.encode(deviceID, forKey: .inviteDeviceID)
    }
    try c.encode(serverCADER, forKey: .serverCADER)
  }
}
