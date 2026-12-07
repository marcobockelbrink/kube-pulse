import Foundation

/// Einrichtung eines Clusters. Enthält nichts Geheimes: Adressen, OIDC-Aussteller,
/// Client-ID und die öffentliche Server-CA (DER).
public struct ClusterConfig: Codable, Sendable, Identifiable {
  public var id: UUID
  public var name: String
  public var addr: String
  public var enrollAddr: String
  public var issuer: URL
  public var clientID: String
  public var serverCADER: Data

  public init(id: UUID = UUID(), name: String, addr: String, enrollAddr: String, issuer: URL, clientID: String, serverCADER: Data) {
    self.id = id
    self.name = name
    self.addr = addr
    self.enrollAddr = enrollAddr
    self.issuer = issuer
    self.clientID = clientID
    self.serverCADER = serverCADER
  }
}
