import Foundation
import SwiftProtobuf

extension SwiftProtobuf.Google_Protobuf_Timestamp {
  /// 9999-12-31T23:59:59Z.
  static let lastShownSeconds: Int64 = 253_402_300_799

  /// Zeit vom Agenten; `nil` (unbekannt) vor 1970 oder nach dem Jahr 9999 (wie beim Puls in Android, `ShownTime`), also auch für ein
  /// nicht gesetztes Feld. Für alles, was der Agent schickt, statt `date` nehmen: `date` rechnet mit `Int64` und lässt
  /// die App bei einem unsinnigen Wert abstürzen. Nanosekunden außerhalb ihres Bereichs verschieben die Zeit nicht.
  public var agentDate: Date? {
    guard (1...Self.lastShownSeconds).contains(seconds) else { return nil }
    return Date(timeIntervalSince1970: TimeInterval(seconds) + TimeInterval(min(max(nanos, 0), 999_999_999)) / 1e9)
  }
}
