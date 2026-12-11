import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

/// Abruf der Server-CA für v2-Einrichtungs-Links: TLS-Handshake zur Enroll-Adresse,
/// CA per Fingerabdruck aus der Kette, Leaf (inkl. Hostname) muss von ihr stammen.
@Suite struct ServerCAFetcherTests {
  private func sha(_ d: Data) -> Data { Data(SHA256.hash(data: d)) }

  private func agent(_ ca: TestCA, sendCA: Bool, dns: [String] = [], ips: [[UInt8]] = [[127, 0, 0, 1]]) async throws -> TestAgent {
    try await TestAgent(
      serverCert: try ca.issueServer(dns: dns, ips: ips), serverCA: ca, enrollCA: try TestCA(name: "enroll CA"),
      requireClientCert: false, sendCA: sendCA)
  }

  @Test func fetchReturnsCAWhenChainCarriesIt() async throws {
    let ca = try TestCA(name: "server CA")
    let a = try await agent(ca, sendCA: true)
    let got = try await TLSServerCAFetcher().fetchCA(enrollAddr: "127.0.0.1:\(a.port)", expectedSHA256: sha(ca.der))
    await a.stop()
    #expect(got == ca.der)
  }

  @Test func fetchReportsNotSentForLeafOnly() async throws {
    let ca = try TestCA(name: "server CA")
    let a = try await agent(ca, sendCA: false)
    await #expect(throws: ServerCAFetchError.notSent) {
      try await TLSServerCAFetcher().fetchCA(enrollAddr: "127.0.0.1:\(a.port)", expectedSHA256: self.sha(ca.der))
    }
    await a.stop()
  }

  /// Passende CA, aber das Zertifikat des Agenten gilt nicht für die Enroll-Adresse.
  @Test func fetchRejectsWrongHostname() async throws {
    let ca = try TestCA(name: "server CA")
    let a = try await agent(ca, sendCA: true, dns: ["other.example.org"], ips: [])
    await #expect(throws: ServerCAFetchError.mismatch) {
      try await TLSServerCAFetcher().fetchCA(enrollAddr: "127.0.0.1:\(a.port)", expectedSHA256: self.sha(ca.der))
    }
    await a.stop()
  }

  /// Fremde CA in der Kette (z. B. Angreifer dazwischen): passt nicht zum Link.
  @Test func fetchRejectsForeignCA() async throws {
    let attacker = try TestCA(name: "attacker CA")
    let expected = try TestCA(name: "server CA")
    let a = try await agent(attacker, sendCA: true)
    await #expect(throws: ServerCAFetchError.mismatch) {
      try await TLSServerCAFetcher().fetchCA(enrollAddr: "127.0.0.1:\(a.port)", expectedSHA256: self.sha(expected.der))
    }
    await a.stop()
  }

  /// Der Agent schickt die erwartete CA mit, sein Zertifikat stammt aber von einer anderen CA:
  /// gewählt wird aus der gesendeten Kette, die Prüfung des Leafs scheitert → `.mismatch`.
  @Test func fetchRejectsMatchingCAThatDidNotSignLeaf() async throws {
    let expected = try TestCA(name: "server CA")
    let other = try TestCA(name: "other CA")
    let a = try await TestAgent(
      serverCert: try other.issueServer(ips: [[127, 0, 0, 1]]), serverCA: expected, enrollCA: try TestCA(name: "enroll CA"),
      requireClientCert: false, sendCA: true)
    await #expect(throws: ServerCAFetchError.mismatch) {
      try await TLSServerCAFetcher().fetchCA(enrollAddr: "127.0.0.1:\(a.port)", expectedSHA256: self.sha(expected.der))
    }
    await a.stop()
  }

  @Test func fetchReportsUnreachable() async throws {
    let ca = try TestCA(name: "server CA")
    let a = try await agent(ca, sendCA: true)
    let port = a.port
    await a.stop()
    await #expect(throws: ServerCAFetchError.unreachable) {
      try await TLSServerCAFetcher().fetchCA(enrollAddr: "127.0.0.1:\(port)", expectedSHA256: self.sha(ca.der))
    }
  }
}
