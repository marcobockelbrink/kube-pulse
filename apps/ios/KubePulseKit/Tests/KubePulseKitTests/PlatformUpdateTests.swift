import Foundation
import SwiftProtobuf
import Testing

@testable import KubePulseKit

/// Ein Puls mit dem Feld `platform_update`; `since` in Sekunden, `nil` = ohne Beginn.
private func pulse(since: Int64? = 1_797_000_000, done: Int32, total: Int32) -> Kubepulse_V1_Pulse {
  var u = Kubepulse_V1_PlatformUpdate()
  if let since { u.since = Google_Protobuf_Timestamp(seconds: since, nanos: 0) }
  u.nodesDone = done
  u.nodesTotal = total
  var p = Kubepulse_V1_Pulse()
  p.status = .green
  p.platformUpdate = u
  return p
}

/// Plattform-Update im Puls (Entwurf `2026-12-22-platform-update-design.md`, Abschnitt „Apps“).
@Suite struct PlatformUpdateTests {
  /// Ein Puls ohne das Feld (älterer Agent, kein Update) zeigt kein Update.
  @Test func withoutTheFieldThereIsNoUpdate() {
    var p = Kubepulse_V1_Pulse()
    p.status = .green
    #expect(!p.hasPlatformUpdate)
    #expect(PlatformUpdate(p) == nil)
  }

  /// Der Normalfall: 3 von 14 fertig, mit Beginn.
  @Test func readsDoneTotalAndSince() throws {
    let u = try #require(PlatformUpdate(pulse(done: 3, total: 14)))
    #expect(u.done == 3)
    #expect(u.total == 14)
    #expect(u.since == Date(timeIntervalSince1970: 1_797_000_000))
  }

  /// „Fertig“ ist nie größer als „gesamt“: 20 von 14 wird 14 von 14.
  @Test func doneNeverExceedsTotal() throws {
    let u = try #require(PlatformUpdate(pulse(done: 20, total: 14)))
    #expect(u.done == 14)
    #expect(u.total == 14)
  }

  /// Negative Zahlen vom Agenten werden zu 0 von 0 (dann gibt es keine brauchbare Gesamtzahl).
  @Test func negativeNumbersBecomeZero() throws {
    let u = try #require(PlatformUpdate(pulse(done: -1, total: -5)))
    #expect(u.done == 0)
    #expect(u.total == 0)
  }

  /// Auch ein negatives „fertig“ bei gültiger Gesamtzahl wird 0.
  @Test func negativeDoneBecomesZero() throws {
    let u = try #require(PlatformUpdate(pulse(done: -3, total: 14)))
    #expect(u.done == 0)
    #expect(u.total == 14)
  }

  /// Die Gesamtzahl hat eine Obergrenze (wie bei den Nodes); „fertig“ folgt ihr.
  @Test func totalIsCapped() throws {
    let u = try #require(PlatformUpdate(pulse(done: .max, total: .max)))
    #expect(u.total == NodeCounts.maxCount)
    #expect(u.done == NodeCounts.maxCount)
  }

  /// Ohne Beginn bleibt das Update gültig, nur `since` fehlt.
  @Test func missingSinceIsNil() throws {
    let u = try #require(PlatformUpdate(pulse(since: nil, done: 3, total: 14)))
    #expect(u.since == nil)
    #expect(u.total == 14)
  }

  /// Ein Beginn von 0 (Unix-Anfang, „nicht gesetzt“) gilt als fehlend.
  @Test func zeroSinceIsNil() throws {
    let u = try #require(PlatformUpdate(pulse(since: 0, done: 3, total: 14)))
    #expect(u.since == nil)
  }

  /// Ein Beginn nach dem Jahr 9999 ist unsinnig und gilt als fehlend; der letzte gültige Tag bleibt.
  @Test func sinceAfterYear9999IsNil() throws {
    let last: Int64 = 253_402_300_799  // 9999-12-31T23:59:59Z
    let ok = try #require(PlatformUpdate(pulse(since: last, done: 1, total: 2)))
    #expect(ok.since == Date(timeIntervalSince1970: TimeInterval(last)))
    let late = try #require(PlatformUpdate(pulse(since: last + 1, done: 1, total: 2)))
    #expect(late.since == nil)
  }
}
