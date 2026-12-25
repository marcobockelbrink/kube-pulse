import CryptoKit
import Foundation

/// Fehler beim Relay, grob nach dem, was die App daraus macht.
public enum PushError: Error, Equatable, Sendable {
  case offline, unauthorized, tooManyDevices, unavailable, server, invalidConfig, unknownCluster
  /// `429`; `retryAfter`: Sekunden aus dem Kopf `Retry-After`, falls genannt.
  case rateLimited(retryAfter: TimeInterval? = nil)
  /// `400 invalid_field`: bei der Anmeldung meist ein älterer Relay, der ein neues Feld nicht kennt.
  case invalidField
  /// `409 replayed` beim Lesen: Diese Unterschrift galt schon einmal.
  case replayed
}

/// Kennungen beim Relay (`cluster_id`, `device_id`): 32 Klein-Hex.
public enum RelayID {
  public static func isValid(_ s: String) -> Bool {
    s.utf8.count == 32 && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
  }
}

/// Unterschrift wie `docs/relay.md`: Hex(HMAC-SHA256(key, METHOD\nPATH\nTS\nHex(SHA-256(body)))).
package enum RelaySignature {
  package static func sign(key: Data, method: String, path: String, timestamp: Int64, body: Data) -> String {
    let bodyHash = hex(Data(SHA256.hash(data: body)))
    let msg = Data("\(method)\n\(path)\n\(timestamp)\n\(bodyHash)".utf8)
    return hex(Data(HMAC<SHA256>.authenticationCode(for: msg, using: SymmetricKey(data: key))))
  }

  private static func hex(_ d: Data) -> String { d.map { String(format: "%02x", $0) }.joined() }
}

/// Der eine Weg zum Relay: unterschreibt, begrenzt die Antwort und folgt keiner Weiterleitung. Genutzt von
/// `RelayStateClient` und `RelayClient` (Kit).
package struct RelayTransport: Sendable {
  private static let maxResponse = 64 * 1024

  private let session: URLSession
  private let now: @Sendable () -> Date

  package init(session: URLSession, now: @escaping @Sendable () -> Date) {
    self.session = session
    self.now = now
  }

  package struct Answer {
    package let body: Data
    /// Uhr des Relays (`Date`-Kopf), falls genannt.
    package let date: Date?
  }

  private static func httpDate(_ s: String?) -> Date? {
    guard let s else { return nil }
    let f = DateFormatter()
    f.locale = Locale(identifier: "en_US_POSIX")
    f.timeZone = TimeZone(identifier: "GMT")
    f.dateFormat = "EEE, dd MMM yyyy HH:mm:ss 'GMT'"
    return f.date(from: s)
  }

  /// Der Relay nennt ganze Sekunden; alles andere zählt wie nicht genannt.
  private static func seconds(_ s: String?) -> TimeInterval? {
    guard let s, let n = Int(s.trimmingCharacters(in: .whitespaces)), n >= 0 else { return nil }
    return TimeInterval(n)
  }

  /// Schickt eine unterschriebene Anfrage und liefert den Körper der Antwort. `body: nil` heißt: kein Körper
  /// (unterschrieben wird dann der leere).
  @discardableResult
  package func call(
    _ relayURL: URL, key: Data, deviceID: String, method: String, path: String, body: Data?, replayIsSuccess: Bool = true
  ) async throws(PushError) -> Answer {
    guard RelayID.isValid(deviceID) else { throw .invalidConfig }
    var comps = URLComponents(url: relayURL, resolvingAgainstBaseURL: false)
    comps?.path += path
    guard let comps, let url = comps.url else { throw .invalidConfig }
    let ts = Int64(now().timeIntervalSince1970)
    var req = URLRequest(url: url)
    req.httpMethod = method
    req.timeoutInterval = 20
    if let body {
      req.httpBody = body
      req.setValue("application/json", forHTTPHeaderField: "Content-Type")
    }
    req.setValue(String(ts), forHTTPHeaderField: "KP-Timestamp")
    req.setValue(
      RelaySignature.sign(key: key, method: method, path: comps.percentEncodedPath, timestamp: ts, body: body ?? Data()),
      forHTTPHeaderField: "KP-Signature")

    let status: Int
    let text: Data
    let date: Date?
    let retryAfter: TimeInterval?
    do {
      let (bytes, resp) = try await session.bytes(for: req, delegate: NoRedirect.shared)
      guard let http = resp as? HTTPURLResponse else { throw PushError.server }
      status = http.statusCode
      date = Self.httpDate(http.value(forHTTPHeaderField: "Date"))
      retryAfter = Self.seconds(http.value(forHTTPHeaderField: "Retry-After"))
      var buf = Data()
      for try await b in bytes {
        buf.append(b)
        if buf.count > Self.maxResponse { break }
      }
      text = (buf.count > Self.maxResponse || (300...399).contains(status)) ? Data() : buf
    } catch let e as PushError {
      throw e
    } catch {
      throw .offline
    }
    try Self.map(status: status, body: text, replayIsSuccess: replayIsSuccess, retryAfter: retryAfter)
    return Answer(body: text, date: date)
  }

  private static func map(status: Int, body: Data, replayIsSuccess: Bool, retryAfter: TimeInterval?) throws(PushError) {
    let code = ((try? JSONSerialization.jsonObject(with: body)) as? [String: Any])?["error"] as? String
    switch (status, code) {
    case (200, _): return
    // Eine Änderung, die schon gewirkt hat, ist erledigt; eine Abfrage braucht eine neue Unterschrift.
    case (409, "replayed"): if replayIsSuccess { return } else { throw .replayed }
    case (400, "invalid_field"): throw .invalidField
    case (409, "too_many_devices"): throw .tooManyDevices
    case (401, _): throw .unauthorized
    case (429, _): throw .rateLimited(retryAfter: retryAfter)
    // Relay kennt den Cluster nicht (noch nie gemeldet oder vergessen): beim Abmelden heißt das „schon weg“.
    case (404, "unknown_cluster"): throw .unknownCluster
    case (502, _), (503, _), (504, _): throw .unavailable
    default: throw .server
    }
  }
}

/// Unterschriebene Anfragen nie an eine andere Adresse weitergeben.
private final class NoRedirect: NSObject, URLSessionTaskDelegate, Sendable {
  static let shared = NoRedirect()

  func urlSession(
    _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest
  ) async -> URLRequest? { nil }
}
