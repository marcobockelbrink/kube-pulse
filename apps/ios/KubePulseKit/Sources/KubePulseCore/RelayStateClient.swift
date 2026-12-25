import Foundation

/// Liest den Stand eines Clusters beim Relay, unterschrieben mit `subscribe_key`. Braucht nur Adresse, Kennungen
/// und Schlüssel, damit es ohne `PushClusterConfig` (gRPC) geht.
public struct RelayStateClient: Sendable {
  private let transport: RelayTransport
  private let now: @Sendable () -> Date
  private let pause: @Sendable (Duration) async -> Void

  public init(
    session: URLSession = .shared, now: @escaping @Sendable () -> Date = { Date() },
    pause: @escaping @Sendable (Duration) async -> Void = { try? await Task.sleep(for: $0) }
  ) {
    transport = RelayTransport(session: session, now: now)
    self.now = now
    self.pause = pause
  }

  /// Liest Schlafzeit, letzte Meldung und Abmeldung, umgerechnet in die Uhr des Geräts. Jede Unterschrift gilt
  /// dabei einmal (Sekundenraster): Bei `409 replayed` fragt die App eine Sekunde später einmal neu.
  /// Ohne `https`, mit falscher Kennung oder ohne 32-Byte-Schlüssel geht nichts ins Netz (`.invalidConfig`).
  public func state(relayURL: URL, clusterID: String, deviceID: String, key: Data) async throws(PushError) -> ClusterRelayState {
    guard RelayID.isValid(clusterID), key.count == 32, relayURL.scheme?.lowercased() == "https" else { throw .invalidConfig }
    let path = "/v1/clusters/\(clusterID)/state/\(deviceID)"
    func get() async throws(PushError) -> RelayTransport.Answer {
      try await transport.call(relayURL, key: key, deviceID: deviceID, method: "GET", path: path, body: nil, replayIsSuccess: false)
    }
    var answer: RelayTransport.Answer
    do {
      answer = try await get()
    } catch .replayed {
      await pause(.seconds(1))
      do {
        answer = try await get()
      } catch .replayed {
        throw .server
      }
    }
    guard let state = ClusterRelayState(json: answer.body) else { throw .server }
    return state.inPhoneTime(server: answer.date, phone: now())
  }
}
