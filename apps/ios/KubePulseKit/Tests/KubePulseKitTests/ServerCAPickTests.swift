import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

@Suite struct ServerCAPickTests {
  private func sha(_ d: Data) -> Data { Data(SHA256.hash(data: d)) }

  @Test func pickCAFindsMatchAnywhereInChain() throws {
    let ca = try TestCA(name: "server CA")
    let other = try TestCA(name: "other CA")
    let leaf = try ca.issueServer(dns: ["kp.example.com"]).certDER
    // Reihenfolge egal: CA vor dem Leaf, dazu eine fremde CA.
    let got = try ServerCAPick.pick(chainDER: [other.der, ca.der, leaf], expectedSHA256: sha(ca.der))
    #expect(got == ca.der)
  }

  @Test func pickReportsNotSentForLeafOnly() throws {
    let ca = try TestCA(name: "server CA")
    let leaf = try ca.issueServer(dns: ["kp.example.com"]).certDER
    #expect(throws: ServerCAFetchError.notSent) {
      try ServerCAPick.pick(chainDER: [leaf], expectedSHA256: sha(ca.der))
    }
  }

  @Test func pickReportsMismatchForForeignCA() throws {
    let ca = try TestCA(name: "server CA")
    let attacker = try TestCA(name: "attacker CA")
    let leaf = try attacker.issueServer(dns: ["kp.example.com"]).certDER
    #expect(throws: ServerCAFetchError.mismatch) {
      try ServerCAPick.pick(chainDER: [leaf, attacker.der], expectedSHA256: sha(ca.der))
    }
  }

  /// Passt der Fingerabdruck auf ein Zertifikat ohne CA-Flag, wird es nicht zum Anker.
  @Test func pickRejectsMatchingHashOnNonCA() throws {
    let ca = try TestCA(name: "server CA")
    let leaf = try ca.issueServer(dns: ["kp.example.com"]).certDER
    #expect(throws: ServerCAFetchError.self) {
      try ServerCAPick.pick(chainDER: [leaf, ca.der], expectedSHA256: sha(leaf))
    }
  }
}
