import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

private struct Cases: Decodable {
  struct Expect: Decodable { let name, addr, enroll, issuer, client, caSHA256: String }
  struct Valid: Decodable { let name: String; let link: String; let expect: Expect }
  struct Invalid: Decodable { let name: String; let link: String; let error: String }
  let valid: [Valid]
  let invalid: [Invalid]
}

private func loadCases() throws -> Cases {
  // …/apps/ios/KubePulseKit/Tests/KubePulseKitTests/SetupLinkTests.swift -> Repo-Wurzel
  var url = URL(fileURLWithPath: #filePath)
  for _ in 0..<6 { url.deleteLastPathComponent() }
  url.appendPathComponent("testdata/setuplink/cases.json")
  guard FileManager.default.fileExists(atPath: url.path) else {
    Issue.record("cases.json nicht gefunden: \(url.path)")
    throw CocoaError(.fileNoSuchFile)
  }
  return try JSONDecoder().decode(Cases.self, from: Data(contentsOf: url))
}

@Suite struct SetupLinkTests {
  @Test func casesFileHasContent() throws {
    let c = try loadCases()
    #expect(c.valid.count >= 10)
    #expect(c.invalid.count >= 50)
  }

  @Test func validCasesAccepted() throws {
    for c in try loadCases().valid {
      let cfg = try SetupLink.parse(c.link)
      #expect(cfg.name == c.expect.name, "\(c.name)")
      #expect(cfg.addr == c.expect.addr, "\(c.name)")
      #expect(cfg.enrollAddr == c.expect.enroll, "\(c.name)")
      #expect(cfg.issuer.absoluteString == c.expect.issuer, "\(c.name)")
      #expect(cfg.clientID == c.expect.client, "\(c.name)")
      let sha = SHA256.hash(data: cfg.serverCADER).map { String(format: "%02x", $0) }.joined()
      #expect(sha == c.expect.caSHA256, "\(c.name)")
    }
  }

  @Test func invalidCasesRejectedWithKeyword() throws {
    for c in try loadCases().invalid {
      do {
        _ = try SetupLink.parse(c.link)
        Issue.record("\(c.name): wurde angenommen")
      } catch let e as SetupLinkError {
        #expect(e.keyword == c.error, "\(c.name): \(e.keyword) statt \(c.error)")
      } catch {
        Issue.record("\(c.name): falscher Fehlertyp \(error)")
      }
    }
  }

  @Test func urlOverloadParsesValid() throws {
    let c = try #require(try loadCases().valid.first)
    let cfg = try SetupLink.parse(try #require(URL(string: c.link)))
    #expect(cfg.name == c.expect.name)
  }

  @Test func configRoundTripsThroughCodable() throws {
    let c = try #require(try loadCases().valid.first)
    let cfg = try SetupLink.parse(c.link)
    let back = try JSONDecoder().decode(ClusterConfig.self, from: JSONEncoder().encode(cfg))
    #expect(back.id == cfg.id)
    #expect(back.serverCADER == cfg.serverCADER)
  }
}
