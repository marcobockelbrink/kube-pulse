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
      #expect(parsed.name == c.expect.name, "\(c.name)")
      #expect(parsed.addr == c.expect.addr, "\(c.name)")
      #expect(parsed.enrollAddr == c.expect.enroll, "\(c.name)")
      if c.expect.version == 3 {
        let inv = try #require(parsed.invite, "\(c.name)")
        #expect(inv.person == c.expect.person, "\(c.name)")
        #expect(inv.id == c.expect.inviteId, "\(c.name)")
        #expect(inv.code.map { String(format: "%02x", $0) }.joined() == c.expect.inviteCode, "\(c.name)")
        #expect(parsed.config == nil, "\(c.name): v3 hat keine OIDC-Konfiguration")
      } else {
        #expect(parsed.invite == nil, "\(c.name)")
        let cfg = try #require(parsed.config, "\(c.name)")
        #expect(cfg.name == c.expect.name && cfg.addr == c.expect.addr && cfg.enrollAddr == c.expect.enroll, "\(c.name)")
        #expect(cfg.oidc?.issuer.absoluteString == c.expect.issuer, "\(c.name)")
        #expect(cfg.oidc?.clientID == c.expect.client, "\(c.name)")
        #expect(cfg.serverCADER == parsed.serverCADER, "\(c.name)")
      }
      let sha = parsed.caSHA256.map { String(format: "%02x", $0) }.joined()
      #expect(sha == c.expect.caSHA256, "\(c.name)")
      // v1 bringt die CA mit, v2 und v3 nur ihren Fingerabdruck (CA wird erst beim Einrichten geholt).
      #expect(parsed.serverCADER.isEmpty == (c.expect.version != 1), "\(c.name)")
    }
  }

  /// v3 (Einladung) liefert nur die Einladung und die Adressen: keine OIDC-Konfiguration,
  /// kein Platzhalter-Aussteller, nirgends.
  @Test func v3LinkHasNoOidcConfig() throws {
    for c in try loadCases().valid where c.expect.version == 3 {
      let parsed = try SetupLink.parse(c.link)
      #expect(parsed.config == nil, "\(c.name)")
      #expect(parsed.oidc == nil, "\(c.name)")
      #expect(parsed.invite != nil, "\(c.name)")
      for s in [String(describing: parsed), String(reflecting: parsed)] {
        #expect(!s.contains("invitation.invalid") && !s.contains("issuer"), "\(c.name): \(s)")
      }
    }
  }

  /// Gespeicherte Cluster-Liste bis Build 10 (Format vor der Einladung): liest sich als OIDC-Cluster.
  @Test func storedOidcConfigStillDecodes() throws {
    let stored = #"""
      {"id":"6F1E0C55-8E0B-4D52-9C1A-2B7F5B0E9A11","name":"Produktion","addr":"pulse.example.org:9090",
       "enrollAddr":"pulse.example.org:9443","issuer":"https:\/\/login.example.org\/realms\/a",
       "clientID":"kube-pulse","serverCADER":"AQID"}
      """#
    let cfg = try JSONDecoder().decode(ClusterConfig.self, from: Data(stored.utf8))
    #expect(cfg.id == UUID(uuidString: "6F1E0C55-8E0B-4D52-9C1A-2B7F5B0E9A11"))
    #expect(cfg.name == "Produktion")
    #expect(cfg.addr == "pulse.example.org:9090")
    #expect(cfg.enrollAddr == "pulse.example.org:9443")
    #expect(cfg.access == .oidc(issuer: URL(string: "https://login.example.org/realms/a")!, clientID: "kube-pulse"))
    #expect(cfg.serverCADER == Data([1, 2, 3]))
    #expect(cfg.originalName == "Produktion") // ohne gespeicherten Originalnamen gilt der Anzeigename
    // Und zurück im selben Format plus originalName (ältere Builds ignorieren den unbekannten Schlüssel).
    let back = try JSONSerialization.jsonObject(with: JSONEncoder().encode(cfg)) as? [String: Any]
    #expect(Set(back?.keys.map { $0 } ?? []) == ["id", "name", "originalName", "addr", "enrollAddr", "issuer", "clientID", "serverCADER"])
  }

  @Test func inviteConfigRoundTrips() throws {
    let cfg = ClusterConfig(
      name: "Lab", addr: "kp.example.com:9090", enrollAddr: "kp.example.com:9443",
      access: .invite(person: "anna", deviceID: "0123456789abcdef0123456789abcdef"), serverCADER: Data([9, 8]))
    let data = try JSONEncoder().encode(cfg)
    let back = try JSONDecoder().decode(ClusterConfig.self, from: data)
    #expect(back.id == cfg.id && back.name == cfg.name && back.addr == cfg.addr && back.enrollAddr == cfg.enrollAddr)
    #expect(back.access == .invite(person: "anna", deviceID: "0123456789abcdef0123456789abcdef"))
    #expect(back.serverCADER == cfg.serverCADER)
    #expect(back.oidc == nil)
    #expect(!String(decoding: data, as: UTF8.self).contains("issuer"), "kein Aussteller im gespeicherten Eintrag")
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
    let url = try #require(URL(string: c.link))
    let cfg = try #require(try SetupLink.parse(url).config)
    #expect(cfg.name == c.expect.name)
  }

  @Test func configRoundTripsThroughCodable() throws {
    let c = try #require(try loadCases().valid.first)
    let cfg = try #require(try SetupLink.parse(c.link).config)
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
