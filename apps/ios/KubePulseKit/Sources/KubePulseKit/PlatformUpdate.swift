import Foundation
import SwiftProtobuf

/// Ein laufendes rollendes Plattform-Update („3 von 14 Nodes fertig“) aus dem Puls. Die Zahlen kommen vom
/// Agenten, dem die App nicht blind traut: `total` liegt in 0…`NodeCounts.maxCount`, `done` in 0…`total`,
/// ein fehlender oder unsinniger Beginn (0, nach dem Jahr 9999) wird zu `nil`.
public struct PlatformUpdate: Equatable, Sendable {
  public let since: Date?
  public let done: Int
  public let total: Int

  /// Begrenzt die Zahlen wie bei den Nodes; es gibt keinen unbegrenzten Wert. Ein Beginn, der kein sinnvoller
  /// Zeitpunkt ist (vor 1970-01-01T00:00:01Z oder nach dem Jahr 9999), wird zu `nil`.
  public init(since: Date?, done: Int, total: Int) {
    let total = min(max(0, total), NodeCounts.maxCount)
    self.total = total
    self.done = min(max(0, done), total)
    if let since, since.timeIntervalSince1970 >= 1, since.timeIntervalSince1970 <= Double(Google_Protobuf_Timestamp.lastShownSeconds) {
      self.since = since
    } else {
      self.since = nil
    }
  }

  /// `nil`, wenn der Puls kein Update meldet.
  public init?(_ p: Kubepulse_V1_Pulse) {
    guard p.hasPlatformUpdate else { return nil }
    let u = p.platformUpdate
    self.init(since: u.hasSince ? u.since.agentDate : nil, done: Int(u.nodesDone), total: Int(u.nodesTotal))
  }
}
