import Foundation
import GRPCCore
import KubePulseKit
import Testing

// Ende zu Ende gegen docker-lab und den Dev-Keycloak (opt-in, nie in der CI):
//
//   KUBE_PULSE_E2E_ISSUER=https://host.docker.internal:8443/realms/kube-pulse \
//   KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
//   KUBE_PULSE_E2E_SERVER_CA=$HOME/kube-pulse-dev/server-ca.crt \
//   KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… \
//   make -C apps/ios e2e
//
// Voraussetzungen: Agent per `hack/dev/docker-lab.sh install` + `forward`, Dev-Keycloak,
// alice in einer Gruppe mit Recht `get` auf `kubepulse.io/pulses` (z. B.
// `keycloak:/kube-pulse-viewers` gebunden an `kube-pulse-viewer`), bob nicht.
// Der Cluster muss grün sein (kein crashender Pod, alle Nodes bereit).
//
// Ohne alle Variablen wird die Suite mit Hinweis übersprungen.
@Suite(
  .enabled(
    if: E2EEnvironment.isConfigured,
    "end-to-end test skipped: set KUBE_PULSE_E2E_ISSUER, KUBE_PULSE_E2E_PULSE_ADDR, KUBE_PULSE_E2E_ENROLL_ADDR, KUBE_PULSE_E2E_SERVER_CA, KUBE_PULSE_E2E_ALICE_PASSWORD and KUBE_PULSE_E2E_BOB_PASSWORD (see apps/ios/Makefile, target e2e)"
  ),
  .serialized,
  .timeLimit(.minutes(5))
)
struct DockerLabE2ETests {
  /// alice: frische Anmeldung (PKCE, `dpop_jkt`, DPoP beim Code-Tausch) →
  /// gebundenes Token → Gerät registrieren → Watch → `.live` mit grüner Ampel.
  @Test func aliceEnrollsAndSeesGreenPulse() async throws {
    let env = try E2EEnvironment.load()
    let trust = try PinnedCATrust(caDER: env.serverCADER)
    let config = env.cluster()
    let keys = EphemeralKeys()
    let store = MemoryStorage()
    let enrollment = DeviceEnrollment(keys: keys, store: store)

    // Schlüssel des Issuers vor der Anmeldung (bindet Code und Tokens daran).
    let signer = try await enrollment.signer(for: config.oidc!.issuer)
    let oidc = OIDCClient(
      issuer: config.oidc!.issuer, clientID: config.oidc!.clientID, session: trust.oidcSession(), dpop: signer)
    let tokens = try await formLogin(
      client: oidc, browser: trust.browserSession(), user: "alice", password: env.alicePassword)
    #expect(tokens.isBound, "Keycloak must issue a DPoP-bound token (token_type DPoP)")
    #expect(tokens.refreshToken != nil, "offline_access must yield a refresh token")

    // Registrieren (Port enrollAddr, Server-TLS gegen die gepinnte CA, TLS 1.3).
    let notAfter = try await enrollment.enrollDevice(config: config, accessToken: tokens.accessToken, idToken: tokens.idToken)
    #expect(notAfter > Date().addingTimeInterval(86_400), "device certificate should be valid for days")

    // Direkt einen Puls lesen: zeigt bei Fehlern die eigentliche Ursache.
    let identity = try await enrollment.identity(for: config)
    let accessToken = tokens.accessToken
    let first = try await within(.seconds(30), "first pulse") {
      for try await pulse in AgentConnection(config: config, device: identity).watch(accessToken: { accessToken }) {
        return pulse
      }
      throw E2EError.watch("stream ended without a pulse")
    }
    #expect(first.nodesTotal > 0, "pulse must come from the real cluster")

    // Wie die App: TokenManager + PulseWatcher bis `.live`.
    let tokenManager = TokenManager(storage: store, signer: { _ in signer }, client: { _ in oidc })
    try await tokenManager.store(tokens, issuer: config.oidc!.issuer)
    let watcher = PulseWatcher(
      connect: { AgentConnection(config: config, device: try await enrollment.identity(for: config)) },
      accessToken: { force in try await tokenManager.accessToken(issuer: config.oidc!.issuer, forceRefresh: force) })
    await watcher.start()
    let live = try await within(.seconds(60), "watcher .live") {
      for await state in await watcher.states() {
        switch state {
        case .live(let pulse, let receivedAt): return (pulse, receivedAt)
        case .noConnection: continue
        case .loginRequired: throw E2EError.watch("state loginRequired")
        case .deviceExpired: throw E2EError.watch("state deviceExpired")
        case .notAuthorized: throw E2EError.watch("state notAuthorized")
        case .updateRequired(let level): throw E2EError.watch("state updateRequired(\(level))")
        case .agentTooOld: throw E2EError.watch("state agentTooOld")
        case .accessRevoked: throw E2EError.watch("state accessRevoked")
        }
      }
      throw E2EError.watch("state stream ended")
    }
    await watcher.stop()

    #expect(live.0.status == .green, "docker-lab must be green (status \(live.0.status), crashing \(live.0.podsCrashing))")
    #expect(light(of: .live(live.0, receivedAt: live.1), now: Date()) == .green)
  }

  /// bob (nicht in der Gruppe): gebundenes Token, aber der Agent lehnt die
  /// Registrierung per RBAC ab → PermissionDenied („access denied“); die App
  /// zeigt dafür „keine Berechtigung“ (`.notAuthorized`).
  @Test func bobIsNotAuthorizedToEnroll() async throws {
    let env = try E2EEnvironment.load()
    let trust = try PinnedCATrust(caDER: env.serverCADER)
    let config = env.cluster()
    let enrollment = DeviceEnrollment(keys: EphemeralKeys(), store: MemoryStorage())

    let signer = try await enrollment.signer(for: config.oidc!.issuer)
    let oidc = OIDCClient(
      issuer: config.oidc!.issuer, clientID: config.oidc!.clientID, session: trust.oidcSession(), dpop: signer)
    let tokens = try await formLogin(
      client: oidc, browser: trust.browserSession(), user: "bob", password: env.bobPassword)
    #expect(tokens.isBound)

    do {
      try await enrollment.enrollDevice(config: config, accessToken: tokens.accessToken, idToken: tokens.idToken)
      Issue.record("bob enrolled a device, expected PermissionDenied")
    } catch let e as RPCError {
      #expect(e.code == .permissionDenied, "expected PermissionDenied, got \(e.code)")
      // Nicht die DPoP-Bindung (die passt), sondern fehlende Berechtigung.
      #expect(e.message == "access denied", "agent message: \(e.message)")
    }
  }
}
