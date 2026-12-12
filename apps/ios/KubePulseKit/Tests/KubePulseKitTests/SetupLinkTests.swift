import CryptoKit
import Foundation
import Testing
@testable import KubePulseKit

private struct Cases: Decodable {
  struct Expect: Decodable {
    let name, addr, enroll, caSHA256: String
    let issuer, client, person, inviteId, inviteCode: String?  // issuer/client fehlen bei v3; person, inviteId, inviteCode nur bei v3
    let version: Int
  }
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
    #expect(c.valid.count == 19)
    #expect(c.invalid.count == 96)
  }

  /// Der Einladungs-Code darf in keiner Zeichenkettenform auftauchen (Logs, Debug-Ausgaben).
  @Test func inviteStringFormsDoNotContainTheCode() throws {
    let c = try #require(try loadCases().valid.first(where: { $0.name == "v3 basic" }))
    let parsed = try SetupLink.parse(c.link)
    let inv = try #require(parsed.invite)
    #expect(inv.code.count == 32)
    let hex = inv.code.map { String(format: "%02x", $0) }.joined()
    let b64 = inv.code.base64EncodedString()
    let b64url = b64.replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_")
      .replacingOccurrences(of: "=", with: "")
    for s in ["\(inv)", String(describing: inv), String(reflecting: inv), "\(parsed)", String(describing: parsed.invite as Any)] {
      #expect(!s.contains(hex) && !s.contains(b64) && !s.contains(b64url), "\(s)")
      #expect(s.contains(inv.id), "\(s)")
    }
  }

  @Test func validCasesAccepted() throws {
    for c in try loadCases().valid {
      let parsed = try SetupLink.parse(c.link)
      let cfg = parsed.config
      #expect(cfg.name == c.expect.name, "\(c.name)")
      #expect(cfg.addr == c.expect.addr, "\(c.name)")
      #expect(cfg.enrollAddr == c.expect.enroll, "\(c.name)")
      if c.expect.version == 3 {
        let inv = try #require(parsed.invite, "\(c.name)")
        #expect(inv.person == c.expect.person, "\(c.name)")
        #expect(inv.id == c.expect.inviteId, "\(c.name)")
        #expect(inv.code.map { String(format: "%02x", $0) }.joined() == c.expect.inviteCode, "\(c.name)")
      } else {
        #expect(parsed.invite == nil, "\(c.name)")
        #expect(cfg.issuer.absoluteString == c.expect.issuer, "\(c.name)")
        #expect(cfg.clientID == c.expect.client, "\(c.name)")
      }
      let sha = parsed.caSHA256.map { String(format: "%02x", $0) }.joined()
      #expect(sha == c.expect.caSHA256, "\(c.name)")
      // v1 bringt die CA mit, v2 und v3 nur ihren Fingerabdruck (CA wird erst beim Einrichten geholt).
      #expect(cfg.serverCADER.isEmpty == (c.expect.version != 1), "\(c.name)")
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
    let cfg = try SetupLink.parse(try #require(URL(string: c.link))).config
    #expect(cfg.name == c.expect.name)
  }

  @Test func configRoundTripsThroughCodable() throws {
    let c = try #require(try loadCases().valid.first)
    let cfg = try SetupLink.parse(c.link).config
    let back = try JSONDecoder().decode(ClusterConfig.self, from: JSONEncoder().encode(cfg))
    #expect(back.id == cfg.id)
    #expect(back.serverCADER == cfg.serverCADER)
  }

  /// Foundation darf rohe Leerzeichen/Nicht-ASCII in URL(string:) normalisieren;
  /// parse(URL) sieht dann einen kanonischen Link. Strikt ist nur parse(String).
  @Test func urlOverloadMayNormalizeRawCharacters() throws {
    let c = try #require(try loadCases().valid.first)
    let raw = c.link.replacingOccurrences(of: "Prod%20Cluster", with: "Prod Cluster")
    #expect(throws: SetupLinkError.self) { try SetupLink.parse(raw) }
    // Über URL ist das Ergebnis entweder ein Fehler oder genau der gemeinte Inhalt,
    // nie etwas Drittes (Foundation darf normalisieren, siehe Doku an parse(URL)).
    if let url = URL(string: raw), let cfg = try? SetupLink.parse(url).config {
      #expect(cfg.name == "Prod Cluster")
    }
  }

  @Test func graphemeClusterTricksAreRejectedByBytes() throws {
    let base = try #require(try loadCases().valid.first).link
    let zone = base.replacingOccurrences(of: "addr=kp.example.com%3A9090", with: "addr=%5Bfe80%3A%3A1%25%CC%81eth0%5D%3A9090")
    do { _ = try SetupLink.parse(zone); Issue.record("angenommen") } catch let e as SetupLinkError { #expect(e.keyword == "addr") }
    let nul = base.replacingOccurrences(of: "Prod%20Cluster", with: "a%00b")
    do { _ = try SetupLink.parse(nul); Issue.record("angenommen") } catch let e as SetupLinkError { #expect(e.keyword == "name") }
    // Kelvin-Zeichen U+212A ist kanonisch äquivalent zu "K", aber nicht dasselbe Byte-Muster.
    let kelvin = base.replacingOccurrences(of: "client=kube-pulse-ios", with: "client=%E2%84%AA")
    do { _ = try SetupLink.parse(kelvin); Issue.record("angenommen") } catch let e as SetupLinkError { #expect(e.keyword == "client") }
  }
}
