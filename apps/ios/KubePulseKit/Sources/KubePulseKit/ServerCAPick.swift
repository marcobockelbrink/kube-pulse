import CryptoKit
import Foundation
import Network
import Security
import X509

/// Warum die Server-CA eines v2-Links nicht übernommen wurde.
public enum ServerCAFetchError: Error, Equatable, Sendable {
  /// Der Agent schickt keine CA in seiner Kette mit.
  case notSent
  /// Eine CA ist da, passt aber nicht zum Fingerabdruck (oder das Zertifikat des Agenten nicht zu ihr).
  case mismatch
  /// Agent nicht erreichbar.
  case unreachable
}

/// Wählt aus der vom Agenten gesendeten Kette die CA mit dem Fingerabdruck aus dem Link.
/// Verglichen wird der SHA-256 über die kompletten DER-Bytes; das gefundene Zertifikat muss
/// eine CA sein (BasicConstraints CA:true). Ob das Zertifikat des Agenten von ihr stammt,
/// prüft der Aufrufer danach mit ihr als einzigem Anker.
public enum ServerCAPick {
  public static func pick(chainDER: [Data], expectedSHA256: Data) throws(ServerCAFetchError) -> Data {
    var sawCA = false
    for der in chainDER {
      guard isCA(der) else { continue }
      sawCA = true
      if Data(SHA256.hash(data: der)) == expectedSHA256 { return der }
    }
    throw sawCA ? .mismatch : .notSent
  }

  private static func isCA(_ der: Data) -> Bool {
    guard let cert = try? Certificate(derEncoded: Array(der)),
          let bc = try? cert.extensions.basicConstraints, case .isCertificateAuthority = bc
    else { return false }
    return true
  }
}

/// Holt die Server-CA eines v2-Links vom Agenten (nur bei der Einrichtung).
public protocol ServerCAFetcher: Sendable {
  func fetchCA(enrollAddr: String, expectedSHA256: Data) async throws(ServerCAFetchError) -> Data
}

/// TLS-1.3-Handshake zur Enroll-Adresse ohne Client-Zertifikat und ohne Nutzdaten.
///
/// Sicherheit: Im Verify-Block wird die vom Agenten gesendete Kette gelesen, die CA per
/// Fingerabdruck gewählt (`ServerCAPick`) und das Leaf mit genau dieser CA als einzigem
/// Anker samt Hostname der Enroll-Adresse geprüft. Nur dann gilt der Handshake; vorher
/// geht kein Byte Nutzdaten über die Verbindung, danach wird sie geschlossen.
public struct TLSServerCAFetcher: ServerCAFetcher {
  let timeout: Duration

  public init(timeout: Duration = .seconds(15)) { self.timeout = timeout }

  public func fetchCA(enrollAddr: String, expectedSHA256: Data) async throws(ServerCAFetchError) -> Data {
    guard let ep = try? AgentEndpoint(enrollAddr), let port = NWEndpoint.Port(rawValue: UInt16(ep.port)) else {
      throw .unreachable
    }
    let verdict = Verdict()
    let queue = DispatchQueue(label: "kubepulse.ca-fetch")
    let tls = NWProtocolTLS.Options()
    let sec = tls.securityProtocolOptions
    sec_protocol_options_set_min_tls_protocol_version(sec, .TLSv13)
    sec_protocol_options_add_tls_application_protocol(sec, "h2")
    sec_protocol_options_set_verify_block(sec, { metadata, _, complete in
      // Die vom Agenten gesendete Kette (nicht der vom System gebaute Pfad).
      var sent: [SecCertificate] = []
      _ = sec_protocol_metadata_access_peer_certificate_chain(metadata) { cert in
        sent.append(sec_certificate_copy_ref(cert).takeRetainedValue())
      }
      let result = Self.verify(sentChain: sent, host: ep.host, expectedSHA256: expectedSHA256)
      verdict.set(result)
      if case .success = result { complete(true) } else { complete(false) }
    }, queue)
    let conn = NWConnection(host: NWEndpoint.Host(ep.host), port: port, using: NWParameters(tls: tls, tcp: .init()))
    let result: Result<Data, ServerCAFetchError> = await withCheckedContinuation { cont in
      let once = Once(cont)
      conn.stateUpdateHandler = { state in
        switch state {
        case .ready:
          once.resume(verdict.get() ?? .failure(.unreachable))
        case .failed, .waiting:
          // Abgelehnte Prüfung: deren Ergebnis; sonst Netzfehler.
          once.resume(verdict.get().flatMap { r in if case .failure = r { r } else { nil } } ?? .failure(.unreachable))
        case .cancelled:
          once.resume(.failure(.unreachable))
        default: break
        }
      }
      conn.start(queue: queue)
      queue.asyncAfter(deadline: .now() + .milliseconds(Int(timeout.components.seconds * 1000))) {
        once.resume(.failure(.unreachable))
      }
    }
    conn.cancel()
    return try result.get()
  }

  /// CA per Fingerabdruck aus der Kette, dann Leaf gegen genau diese CA (einziger Anker, Hostname).
  static func verify(sentChain chain: [SecCertificate], host: String, expectedSHA256: Data) -> Result<Data, ServerCAFetchError> {
    guard !chain.isEmpty else { return .failure(.notSent) }
    let ca: Data
    do { ca = try ServerCAPick.pick(chainDER: chain.map { SecCertificateCopyData($0) as Data }, expectedSHA256: expectedSHA256) }
    catch { return .failure(error) }
    guard let anchor = SecCertificateCreateWithData(nil, ca as CFData) else { return .failure(.mismatch) }
    var check: SecTrust?
    guard SecTrustCreateWithCertificates(chain as CFArray, SecPolicyCreateSSL(true, host as CFString), &check) == errSecSuccess,
          let check,
          SecTrustSetAnchorCertificates(check, [anchor] as CFArray) == errSecSuccess,
          SecTrustSetAnchorCertificatesOnly(check, true) == errSecSuccess,
          SecTrustSetNetworkFetchAllowed(check, false) == errSecSuccess,
          SecTrustEvaluateWithError(check, nil)
    else { return .failure(.mismatch) }
    return .success(ca)
  }
}

/// Ergebnis der Prüfung im Verify-Block (läuft auf der Verbindungs-Queue).
private final class Verdict: @unchecked Sendable {
  private let lock = NSLock()
  private var value: Result<Data, ServerCAFetchError>?
  func set(_ r: Result<Data, ServerCAFetchError>) { lock.withLock { value = r } }
  func get() -> Result<Data, ServerCAFetchError>? { lock.withLock { value } }
}

/// Setzt die Fortsetzung genau einmal fort (Status, Zeitlimit).
private final class Once: @unchecked Sendable {
  private let lock = NSLock()
  private var cont: CheckedContinuation<Result<Data, ServerCAFetchError>, Never>?
  init(_ c: CheckedContinuation<Result<Data, ServerCAFetchError>, Never>) { cont = c }
  func resume(_ r: Result<Data, ServerCAFetchError>) {
    let c: CheckedContinuation<Result<Data, ServerCAFetchError>, Never>? = lock.withLock {
      defer { cont = nil }
      return cont
    }
    c?.resume(returning: r)
  }
}
