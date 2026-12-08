# kube-pulse

kube-pulse is the agent component of KubeMobAdmin. It periodically collects a
"pulse" of the Kubernetes cluster (pods, nodes, events) and will expose it for
mobile admin clients in later milestones.

## Milestones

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
- M9+: Helm chart / Deployment-Manifest, informer cache, iOS app (see [App](#app)).

## App

**Deutsch:** Die iOS-App (`apps/ios/`, Swift/SwiftUI) zeigt auf dem iPhone eine
Ampel für mehrere Cluster, rein lesend. Einrichtung per Link/QR-Code aus
`kubepulse setup-link`, Verlauf der Farbwechsel (CLI: `kubepulse events`), Anmeldung per OIDC mit DPoP-gebundenen Tokens,
Geräteschlüssel in der Secure Enclave, mTLS mit CA-Pinning je Cluster. Bauen,
Installieren und Sicherheitsmodell: [docs/app-ios.md](docs/app-ios.md). Native
Apps statt gemeinsamer KMP-Schicht: [ADR-004](docs/adr/004-native-apps.md).

**English:** The iOS app (`apps/ios/`, Swift/SwiftUI) shows a read-only traffic
light for several clusters on the iPhone. Set up via link/QR code from
`kubepulse setup-link`, history of colour changes (CLI: `kubepulse events`), OIDC sign-in with DPoP-bound tokens, device key in the
Secure Enclave, mTLS with per-cluster CA pinning. Build, install and security
model: [docs/app-ios.md](docs/app-ios.md#english). Native apps instead of a shared
KMP layer: [ADR-004](docs/adr/004-native-apps.md).

## Branching & Protection

- `main` ist der geschützte Default-Branch: Merges nur per Pull Request
  (ohne Pflicht-Review, Admins eingeschlossen), Pflicht-Status-Checks `build-test` (CI) und `analyze` (CodeQL),
  Force-Push und Löschen verboten, Branches müssen up to date sein
- Entwicklung auf Feature-Branches, Merge in `main` per PR

## Build & run

```sh
go build ./cmd/agent
hack/dev-certs.sh ~/kube-pulse-dev            # local certificates (never inside the repo)
./agent --log-level debug --pulse-interval 10s \
  --tls-cert ~/kube-pulse-dev/tls.crt --tls-key ~/kube-pulse-dev/tls.key \
  --client-ca ~/kube-pulse-dev/ca.crt --oidc-config ./issuers.yaml
```

Configuration (env overrides flags):

| Flag              | Env var               | Default | Description                          |
|-------------------|-----------------------|---------|--------------------------------------|
| `--log-level`     | `KUBE_PULSE_LOG_LEVEL`| `info`  | debug, info, warn, error             |
| `--pulse-interval`| `KUBE_PULSE_INTERVAL` | `30s`   | interval between pulse rounds        |
| `--kubeconfig`    | `KUBECONFIG`          | (empty) | kubeconfig path; empty = in-cluster  |
| `--grpc-addr`     | `KUBE_PULSE_GRPC_ADDR`| `:9090` | listen address of the gRPC API       |
| `--lang`          | `KUBE_PULSE_LANG`     | `en`    | message language (en, de)            |
| `--tls-cert`      | `KUBE_PULSE_TLS_CERT` | `/etc/kube-pulse/tls/tls.crt` | server certificate (PEM) |
| `--tls-key`       | `KUBE_PULSE_TLS_KEY`  | `/etc/kube-pulse/tls/tls.key` | server key (PEM) |
| `--client-ca`     | `KUBE_PULSE_CLIENT_CA`| `/etc/kube-pulse/client-ca/ca.crt` | CA of device certificates (mTLS) |
| `--oidc-config`   | `KUBE_PULSE_OIDC_CONFIG` | `/etc/kube-pulse/oidc/issuers.yaml` | trusted OIDC issuers |
| `--max-conns-per-ip` | `KUBE_PULSE_MAX_CONNS_PER_IP` | `64` | concurrent connections per source IP (IPv6 /64) |
| `--enroll-addr`   | `KUBE_PULSE_ENROLL_ADDR` | `:9443` | device enrollment API (server TLS only) |
| `--enroll-ca-cert`/`--enroll-ca-key` | `KUBE_PULSE_ENROLL_CA_CERT`/`_KEY` | (empty) | intermediate enrollment CA; empty = no enrollment listener |
| `--enroll-rate-per-ip` | `KUBE_PULSE_ENROLL_RATE_PER_IP` | `30` | enrollment calls per IP and minute |
| `--oidc-ca`       | `KUBE_PULSE_OIDC_CA`  | (empty) | PEM bundle for the OIDC issuers (dev); empty = system CAs |

The gRPC API requires **mTLS + OIDC token + RBAC** on every call; there is no
plaintext mode. See `docs/security-grpc.md` (operations) and ADR-002.

## Deploy

Container image `ghcr.io/marcobockelbrink/kube-pulse` (distroless, nonroot,
cosign-signed, SBOM attested) and Helm chart `deploy/helm/kube-pulse`. The chart
never creates keys; you create the secrets first. Steps, values and signature
verification: `docs/deploy.md`. Local cluster: `hack/dev/docker-lab.sh`.
