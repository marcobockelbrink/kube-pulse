import Foundation
import Testing
@testable import KubePulseKit

private func pulse(_ status: Kubepulse_V1_Status, interval: Int32 = 30, timestamp: Date? = nil) -> Kubepulse_V1_Pulse {
  var p = Kubepulse_V1_Pulse()
  p.status = status
  p.intervalSeconds = interval
  if let timestamp { p.timestamp = .init(date: timestamp) }
  return p
}

@Suite struct LightTests {
  let now = Date(timeIntervalSince1970: 1_800_000_000)

  @Test func severityOrder() {
    #expect(Light.red > .yellow)
    #expect(Light.yellow > .grey)
    #expect(Light.grey > .green)
  }

  @Test func freshStatusesMap() {
    let fresh = now.addingTimeInterval(-5)
    #expect(light(of: .live(pulse(.green), receivedAt: fresh), now: now) == .green)
    #expect(light(of: .live(pulse(.yellow), receivedAt: fresh), now: now) == .yellow)
    #expect(light(of: .live(pulse(.red), receivedAt: fresh), now: now) == .red)
  }

  @Test func unspecifiedIsGrey() {
    #expect(light(of: .live(pulse(.unspecified), receivedAt: now), now: now) == .grey)
  }

  @Test func noConnectionIsNeverGreen() {
    #expect(light(of: .noConnection, now: now) == .grey)
    #expect(light(of: .loginRequired, now: now) == .grey)
    #expect(light(of: .deviceExpired, now: now) == .grey)
    #expect(light(of: .notAuthorized, now: now) == .grey)
  }

  @Test func staleLiveIsGrey() {
    let old = now.addingTimeInterval(-100)  // Intervall 30 -> Schwelle 70 s
    #expect(light(of: .live(pulse(.green, interval: 30), receivedAt: old), now: now) == .grey)
    #expect(light(of: .live(pulse(.red, interval: 30), receivedAt: old), now: now) == .grey)
  }

  @Test func agentTimestampInFutureDoesNotMatter() {
    let future = now.addingTimeInterval(3600)
    let p = pulse(.green, timestamp: future)
    #expect(isStale(receivedAt: now, intervalSeconds: 30, now: now) == false)
    #expect(light(of: .live(p, receivedAt: now), now: now) == .green)
  }

  @Test func agentTimestampLongPastDoesNotMatter() {
    let p = pulse(.green, timestamp: now.addingTimeInterval(-86_400))
    #expect(light(of: .live(p, receivedAt: now), now: now) == .green)
  }

  @Test func staleBoundary() {
    #expect(isStale(receivedAt: now.addingTimeInterval(-70), intervalSeconds: 30, now: now) == false)
    #expect(isStale(receivedAt: now.addingTimeInterval(-70.5), intervalSeconds: 30, now: now) == true)
    #expect(isStale(receivedAt: now.addingTimeInterval(-70), intervalSeconds: 0, now: now) == false)
    #expect(isStale(receivedAt: now.addingTimeInterval(-71), intervalSeconds: 0, now: now) == true)
    #expect(isStale(receivedAt: now.addingTimeInterval(-71), intervalSeconds: -5, now: now) == true)
  }

  @Test func overallWorstWins() {
    let fresh = now
    let states: [ClusterState] = [.live(pulse(.green), receivedAt: fresh), .live(pulse(.red), receivedAt: fresh)]
    #expect(overall(states, now: now) == .red)
    #expect(overall([.live(pulse(.green), receivedAt: fresh), .noConnection], now: now) == .grey)
    #expect(overall([.live(pulse(.green), receivedAt: fresh), .live(pulse(.yellow), receivedAt: fresh)], now: now) == .yellow)
    #expect(overall([.live(pulse(.green), receivedAt: fresh)], now: now) == .green)
  }

  @Test func overallEmptyIsGrey() {
    #expect(overall([], now: now) == .grey)
  }

  @Test func futureAgentTimestampDoesNotRescueOldReceive() {
    let p = pulse(.green, interval: 30, timestamp: now.addingTimeInterval(3600))
    #expect(light(of: .live(p, receivedAt: now.addingTimeInterval(-100)), now: now) == .grey)
  }

  @Test func clockMovedBackwardsIsStale() {
    // receivedAt liegt weit in der Zukunft der Geräteuhr: Uhr wurde zurückgestellt.
    let p = pulse(.green)
    #expect(isStale(receivedAt: now.addingTimeInterval(3600), intervalSeconds: 30, now: now) == true)
    #expect(light(of: .live(p, receivedAt: now.addingTimeInterval(3600)), now: now) == .grey)
    // kleine Abweichung bis 5 s bleibt frisch
    #expect(isStale(receivedAt: now.addingTimeInterval(4), intervalSeconds: 30, now: now) == false)
  }

  @Test func hugeIntervalIsClamped() {
    let old = now.addingTimeInterval(-1000)
    #expect(isStale(receivedAt: old, intervalSeconds: Int32.max, now: now) == true)
    #expect(light(of: .live(pulse(.green, interval: Int32.max), receivedAt: old), now: now) == .grey)
    #expect(isStale(receivedAt: now.addingTimeInterval(-600), intervalSeconds: 300, now: now) == false)
  }
}
