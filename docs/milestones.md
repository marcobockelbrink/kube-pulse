# Meilensteine / Milestones

Verlauf der Meilensteine, unverändert aus der früheren README übernommen (Englisch).
Aktueller Stand: [README](../README.md).

*English:* milestone history, moved verbatim from the former README. Current status: [README](../README.md).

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
- M9+: Helm chart / Deployment-Manifest, informer cache, iOS app (see [App](app-ios.md)).

