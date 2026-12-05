# kube-pulse

kube-pulse is the agent component of KubeMobAdmin. It periodically collects a
"pulse" of the Kubernetes cluster (pods, nodes, events) and will expose it for
mobile admin clients in later milestones.

## Milestones

- **M0/1 — Agent skeleton** (current): runnable agent binary with config
  loading, structured logging, graceful shutdown, and a placeholder pulse loop.
- M2+: Kubernetes client (client-go), real pulse collection, API surface.

## Branching & Protection

- `main` ist der geschützte Default-Branch: Merges nur per Pull Request
  (1 Review), Pflicht-Status-Checks `build-test` (CI) und `analyze` (CodeQL),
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
