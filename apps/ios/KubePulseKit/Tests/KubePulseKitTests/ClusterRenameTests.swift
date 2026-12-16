import Foundation
import Testing
@testable import KubePulseKit

private func renameCluster(name: String, addr: String = "pulse.example.org:9090") -> ClusterConfig {
  ClusterConfig(name: name, addr: addr, enrollAddr: "pulse.example.org:9443",
                issuer: URL(string: "https://sso.example.org/realms/ops")!,
                clientID: "kube-pulse", serverCADER: Data([0x30, 0x00]))
}

@Suite struct ClusterRenameTests {

  @Test func validNameIsTrimmedAndAccepted() throws {
    let clusters = [renameCluster(name: "prod", addr: "a:9090"), renameCluster(name: "stage", addr: "b:9090")]
    let name = try ClusterRename.validate(newName: "  prod-eu  ", clusters: clusters, id: clusters[0].id)
    #expect(name == "prod-eu")
  }

  @Test func emptyNameIsRejected() {
    let c = renameCluster(name: "prod")
    for bad in ["", "   ", "\t\n"] {
      #expect(throws: ClusterRenameError.empty) {
        try ClusterRename.validate(newName: bad, clusters: [c], id: c.id)
      }
    }
  }

  @Test func duplicateNameIsRejectedAndNamesTheOtherCluster() {
    let a = renameCluster(name: "prod", addr: "a:9090")
    let b = renameCluster(name: "stage", addr: "b:9090")
    do {
      _ = try ClusterRename.validate(newName: "stage", clusters: [a, b], id: a.id)
      Issue.record("duplicate name was accepted")
    } catch let error as ClusterRenameError {
      guard case .duplicate(let other) = error else {
        Issue.record("wrong error: \(error)")
        return
      }
      // Der Hinweis soll Adresse/ID des kollidierenden Clusters nennen.
      #expect(other.id == b.id)
      #expect(other.addr == "b:9090")
    } catch {
      Issue.record("unexpected error: \(error)")
    }
  }

  @Test func keepingOwnNameIsAllowed() throws {
    let a = renameCluster(name: "prod")
    let name = try ClusterRename.validate(newName: "prod", clusters: [a], id: a.id)
    #expect(name == "prod")
  }

  @Test func originalNameSurvivesRenameAndCoding() throws {
    var c = renameCluster(name: "prod")
    c.name = "prod-eu" // vom Nutzer umbenannt
    let data = try JSONEncoder().encode([c])
    let back = try JSONDecoder().decode([ClusterConfig].self, from: data)
    #expect(back[0].name == "prod-eu")
    #expect(back[0].originalName == "prod") // für „Originalname wiederherstellen“
  }
}
