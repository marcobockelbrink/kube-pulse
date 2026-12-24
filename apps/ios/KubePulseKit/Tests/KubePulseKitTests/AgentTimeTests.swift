import Foundation
import SwiftProtobuf
import Testing
@testable import KubePulseKit

private func stamp(_ seconds: Int64, nanos: Int32 = 0) -> Google_Protobuf_Timestamp {
  var t = Google_Protobuf_Timestamp()
  t.seconds = seconds
  t.nanos = nanos
  return t
}

/// Unsinnige Zeiten vom Agenten gelten als unbekannt; keine davon darf die App abstürzen lassen.
@Suite struct AgentTimeTests {
  private let senseless: [Google_Protobuf_Timestamp] = [stamp(.min), stamp(.max), stamp(-1), stamp(0), stamp(253_402_300_800)]

  @Test func onlyTimesFromTheCalendarCount() {
    for t in senseless { #expect(t.agentDate == nil) }
    #expect(stamp(1).agentDate == Date(timeIntervalSince1970: 1))
    #expect(stamp(253_402_300_799).agentDate != nil)
    #expect(stamp(100, nanos: 500_000_000).agentDate == Date(timeIntervalSince1970: 100.5))
    #expect(stamp(100, nanos: .min).agentDate == Date(timeIntervalSince1970: 100))
  }

  @Test func pulseWithSenselessTimes() throws {
    for t in senseless {
      var crashing = Kubepulse_V1_CrashingPod()
      crashing.since = t
      #expect(ProblemPods.pod(crashing).since == nil)
      var stuck = Kubepulse_V1_StuckPod()
      stuck.since = t
      #expect(ProblemPods.pod(stuck).since == nil)
      var rollout = Kubepulse_V1_StuckRollout()
      rollout.since = t
      #expect(Rollouts.list([rollout]).first?.since == nil)

      var p = Kubepulse_V1_Pulse()
      p.cve.state = .ok
      p.cve.listTime = t
      #expect(CVEList(p).listTime == nil)
      var source = Kubepulse_V1_CertSource()
      source.kind = "apiserver"
      var cert = Kubepulse_V1_Certificate()
      cert.sources = [source]
      cert.notAfter = stamp(1_800_000_000)
      cert.lastRead = t
      var broken = cert
      broken.notAfter = t
      p.certs.certificates = [cert, broken]
      p.certs.checkedTime = t
      let list = try #require(CertList(p))
      #expect(list.checkedTime == nil)
      // Ohne brauchbares Ablaufdatum gibt es nichts zu zeigen.
      #expect(list.certificates.map(\.lastRead) == [nil])
    }
  }

  @Test func eventWithSenselessTimeIsDropped() {
    for t in senseless {
      var e = Kubepulse_V1_PulseEvent()
      e.id = "ab12"
      e.time = t
      e.from = .green
      e.to = .red
      #expect(EventLog.entry(from: e, clusterID: UUID()) == nil)
      e.nodeEvent.kind = "lost"
      e.nodeEvent.name = "worker-1"
      #expect(EventLog.entry(from: e, clusterID: UUID()) == nil)
    }
  }
}
