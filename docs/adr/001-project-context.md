# ADR-001: kube-pulse project context (fixed decisions)

**English** · [Deutsch](001-project-context.de.md)

Status: accepted
Date: 2026-12-05

## Architecture

- ~~**Clients:** SwiftUI (iOS), Compose (Android), KMP (Kotlin Multiplatform shared layer)~~
- **Changed 2026-12-07 (Marco), [ADR-004](004-native-apps.md):** native **clients**: SwiftUI (iOS, `apps/ios/`), later Compose (Android). The KMP layer is dropped; only the Protobuf contract is shared.
- **Added 2026-12-23:** the Android app exists by now (`apps/android/`).
- **Agent:** Go (runs in the cluster, collects the cluster pulse)
- **Public API contract:** Protobuf (service definition as the single source of truth)

## HA design

- ~~Leader election in the agent, only the leader actively collects the pulse~~
- **Changed 2026-12-06 (Marco):** the app is read-only monitoring. The agent
  does nothing that may happen only once. Hence **no leader election**:
  every replica (`replicaCount` > 1) collects into its own store and
  serves gRPC from it. Before, followers always answered `Unavailable`, because the
  store is local to the process. Side effect: the agent needs no write access
  (no leases), RBAC only `get/list/watch`.
- **Added 2026-12-11 (Marco), [ADR-005](005-invitation-enrollment.md):** with invitations turned on (`invite.enabled`) the agent has a single, narrow write right: `update` on `invitations/status` in its own namespace. "Nothing has to happen exactly once" then no longer holds without exception (redeeming an invitation happens exactly once, enforced through the `resourceVersion`). Without invitations the agent stays read-only.
- Trade-off: every replica lists pods and nodes itself, so 3 replicas put 3× the
  load on the API server (to be eased by a later informer cache). Behind
  a Service, consecutive answers can come from different replicas
  and differ slightly (timestamp/count); every answer carries
  its own timestamp.

## i18n

- Languages: en + de, one file per language

## CI/security/quality

- GitHub security setup (Dependabot, secret scanning, CodeQL or similar)
- Self-hosted runner on the maintainer's Mac
- SonarQube, local

## Milestones

- **M0/1 — agent skeleton:** done (config, logging, graceful shutdown, pulse loop placeholder)
- M2+: client-go integration, real pulse collection, Protobuf API (done, see [milestones](../milestones.md))

## Open decisions

- added as they come up
