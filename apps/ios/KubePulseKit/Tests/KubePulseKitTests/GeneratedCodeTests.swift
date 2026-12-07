import Foundation
import GRPCCore
import XCTest

@testable import KubePulseKit

final class GeneratedCodeTests: XCTestCase {
  // Der Puls aus proto/ kommt als Swift-Typ an: das neue Ampel-Feld (Nr. 10)
  // übersteht Serialisieren und Lesen.
  func testPulseHasStatusField() throws {
    var pulse = Kubepulse_V1_Pulse()
    pulse.status = .yellow

    let bytes: [UInt8] = try pulse.serializedBytes()
    let decoded = try Kubepulse_V1_Pulse(serializedBytes: bytes)

    XCTAssertEqual(decoded.status, .yellow)
  }
}

// Nur Compile-Prüfung: die Clients beider Dienste sind generiert.
private func clientTypesExist<Transport: ClientTransport>(_: Transport.Type) {
  _ = Kubepulse_V1_PulseService.Client<Transport>.self
  _ = Kubepulse_V1_EnrollService.Client<Transport>.self
}
