import Foundation
import Testing

/// Abbau des Test-Agenten: Verbindungen, die beim Stopp gerade angenommen,
/// aber noch nicht abgearbeitet sind, dürfen den Testprozess nicht abstürzen
/// lassen (NIO: „Deinited NIOAsyncWriter without calling finish()“, CI-Lauf
/// 48057955257). Ein harter Abbruch von `serve()` verwirft solche Verbindungen.
@Suite(.timeLimit(.minutes(1)))
struct TestAgentTeardownTests {
  @Test func stopWithJustAcceptedConnectionsDoesNotCrash() async throws {
    let serverCA = try TestCA(name: "test server CA")
    let enrollCA = try TestCA(name: "test enrollment CA")
    let cert = try serverCA.issueServer(ips: [loopbackV4])
    // Nebeneinander: Die rohen Verbindungen werden nie fertig, jeder Stopp braucht also die ganze Frist.
    try await withThrowingTaskGroup(of: Void.self) { group in
      for _ in 0..<15 {
        group.addTask {
          let agent = try await TestAgent(serverCert: cert, serverCA: serverCA, enrollCA: enrollCA)
          // Rohe TCP-Verbindungen (ohne TLS): der Server nimmt sie an und reiht sie ein.
          let sockets = (0..<16).compactMap { _ in rawConnect(port: agent.port) }
          #expect(sockets.count == 16, "ohne Verbindungen prüft der Test nichts")
          await agent.stop()
          sockets.forEach { close($0) }
        }
      }
      try await group.waitForAll()
    }
    // Zeit für das Aufräumen verworfener Kanäle (dort schlug die Vorbedingung zu).
    try await Task.sleep(for: .milliseconds(300))
  }
}

/// Blockierendes `connect` auf 127.0.0.1; `nil` bei Fehler.
private func rawConnect(port: Int) -> Int32? {
  let fd = socket(AF_INET, SOCK_STREAM, 0)
  guard fd >= 0 else { return nil }
  var addr = sockaddr_in()
  addr.sin_family = sa_family_t(AF_INET)
  addr.sin_port = in_port_t(UInt16(port).bigEndian)
  addr.sin_addr.s_addr = inet_addr("127.0.0.1")
  let rc = withUnsafePointer(to: &addr) {
    $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) }
  }
  guard rc == 0 else { close(fd); return nil }
  return fd
}
