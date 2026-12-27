# Milestones

Milestone history. Current status: [README](../README.md).

- **M0/1 — Agent skeleton:** done — runnable agent binary with config loading,
  structured logging, graceful shutdown.
- **M2 — Pulse collection:** done — client-go wired in, pods counted by phase
  and ready nodes across all namespaces; unit-tested with a fake clientset.
- **M3 — Protobuf API:** done — public contract in `proto/kubepulse/v1/pulse.proto`
  (`PulseService` with `GetPulse` + `WatchPulse` streaming), generated Go code in
  `gen/kubepulse/v1`, served by the agent via gRPC (default `:9090`).
  Regenerate with `make proto`.
- **M4 — i18n (en/de):** done — one message file per language in
  `internal/i18n/messages/` (embedded via go:embed), `--lang` / `KUBE_PULSE_LANG`,
  fallback to English.
- **M5 — HA:** done — every replica collects into its own store and serves gRPC
  from it. Leader election was removed again (2026-12-06, ADR-001): the agent only
  reads, so nothing has to happen exactly once.
- **M6 — SonarQube in CI:** done.
- **M7 — gRPC security:** mTLS + OIDC (Keycloak/Zitadel) + binding + RBAC, audit log, limits (ADR-002).
- **M8 — device enrollment:** fresh OIDC login → device certificate via an
  intermediate CA (`EnrollService` on `:9443`), CLI `kubepulse`
  (`login`/`enroll`/`get`/`watch`), dev Keycloak, e2e test (ADR-003).
- **v0.5.0 — invitations:** login without an OIDC provider. `kubepulse invite` creates a
  one-time link or QR code backed by an `Invitation` custom resource; the agent redeems it
  (one narrow write right, `update` on `invitations/status`), issues a certificate for
  `invite:<person>`, renews it in two steps and ends streams when the entry is deleted. Also:
  single-certificate revocation (`kubepulse device revoke`), `at_hash` check at enrollment (when the ID token carries one, and only where the ID token is used at all),
  Android network security config; iOS and Android apps (ADR-005).
- **v0.6.0 — more to see:** crashing pods carry reason, exit code, container and image; pods
  that have not been able to start for five minutes count as stuck and turn the light yellow;
  node notices (memory, disk, PID pressure, cordoned); CPU, memory and pod slots per node and
  for the cluster (requests always, usage with a metrics server; one new read permission, `list`
  on `nodes.metrics.k8s.io`). Both apps show problem pods grouped by namespace and three gauges.
- **v0.7.0 — behind a reverse proxy:** the agent reads the client address from the PROXY
  protocol (v1 and v2, both ports) for connections from a list of trusted proxy networks
  (`--proxy-protocol-from`, chart `proxyProtocol.trustedCIDRs`, off by default), so the limits
  per address and the audit log see the phone and not the proxy. Apps: "signed in as" shows the
  name (scope `profile`); iOS no longer crashes when a notification is tapped.
- **v0.8.0 — sleeping and unreachable clusters (relay, agent and both apps):** the agent
  signs off from the push relay on shutdown; the relay notices a cluster that has not reported
  for 20 minutes and can notify devices that opted in (`unreachable`, `not_awake`,
  `reachable`); a sleep schedule per cluster, stored at the relay and shared by all devices,
  keeps planned downtime quiet (design:
  [specs/2026-12-15-sleep-and-silence-design.md](superpowers/specs/2026-12-15-sleep-and-silence-design.md)).
  No new agent permissions. With `RELAY_PUBLIC_URL` set the relay checks its own public
  address and holds these notifications while it cannot reach itself. The apps add the switch
  "Unreachable", sleep times per cluster and the lines "sleeps until …", "signed off since …",
  "unreachable since …" and "should be awake since …" for clusters without a connection.
- **v1.1.0 — one version for everything:** the chart comes as a signed OCI package, CLI builds are attached to every
  release, `kubepulse --version`; server, chart, CLI and apps share major and minor number.
- **v1.2.0 — names and versions:** rename a cluster per device, a hint when the agent is older than the app.
- **v1.3.0 — more reasons to look:** notices for vulnerabilities in the Kubernetes core, expiring core
  certificates and vanished nodes, stuck rollouts turn the light yellow, nodes that come and go with adjustable
  grace periods, history on Android.
- **v1.4.0 — platform updates and widgets:** a running platform update is shown in blue, status widgets on iOS and
  Android, a planned node restart no longer turns the light red.
- **v1.5.0 — versions and end of support:** the cluster detail shows the Kubernetes version, newer patches, the end of
  support and the node versions; a notice 60 and 14 days before support ends and the day after.
- **v1.6.0 — Apple Watch:** a watch app and a complication: worst colour and number of clusters with a problem on the face,
  clusters and short faults in the app, "Show on iPhone". Relay and agent gained a read key for a cluster's state and the flag
  `updating`; widgets show a platform update in blue while the app is closed (design:
  [specs/2026-12-24-watch-apps-design.md](superpowers/specs/2026-12-24-watch-apps-design.md)).
- **v1.6.1 — English first:** CLI, relay and scripts print English messages, the chart hints name the namespace and pass the push key
  through stdin, the demo cluster is called "Production" in English; App Store preview video and iPhone Duo screenshots.
- **In closed testing — Wear OS:** a watch app and a watch face complication for Android with the same rules as on Apple Watch: the
  symbol of the worst state and the number of clusters with a problem on the face, clusters and short faults in the app, "Show on phone".
  The phone app gained the page "Watch" (clusters and notification kinds for the watch). Built and checked on the emulator only, without a
  paired phone; the test on a real watch is outstanding ([app-android.md](app-android.md#watch-wear-os)).
- Open: an informer cache for pods.

