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
- M6+: SonarQube in CI, Helm chart / Deployment-Manifest.

## Branching & Protection

- `main` ist der geschützte Default-Branch: Merges nur per Pull Request
  (ohne Pflicht-Review, Admins eingeschlossen), Pflicht-Status-Checks `build-test` (CI) und `analyze` (CodeQL),
  Force-Push und Löschen verboten, Branches müssen up to date sein
- Entwicklung auf Feature-Branches, Merge in `main` per PR

## Build & run

```sh
go build ./cmd/agent
./agent --log-level debug --pulse-interval 10s
```

Configuration (env overrides flags):

| Flag              | Env var               | Default | Description                          |
|-------------------|-----------------------|---------|--------------------------------------|
| `--log-level`     | `KUBE_PULSE_LOG_LEVEL`| `info`  | debug, info, warn, error             |
| `--pulse-interval`| `KUBE_PULSE_INTERVAL` | `30s`   | interval between pulse rounds        |
| `--kubeconfig`    | `KUBECONFIG`          | (empty) | kubeconfig path; empty = in-cluster  |
| `--grpc-addr`     | `KUBE_PULSE_GRPC_ADDR`| `:9090` | listen address of the gRPC API       |
| `--lang`          | `KUBE_PULSE_LANG`     | `en`    | message language (en, de)            |
