# Architecture

**English** · [Deutsch](architecture.de.md)

As of 2026-12-25 (1.6.0; Wear OS in closed testing)

Every statement links to code or docs in this repo; when in doubt, the code wins.

**The whole system**

```mermaid
flowchart LR
  IdP["OIDC identity provider<br/>not needed with invitations"]
  subgraph Clients["Devices"]
    CLI["kubepulse (CLI)"]
    Apps["Apps: iOS, iPadOS, Android<br/>hardware key"]
    Widgets["Widgets"]
    Watch["Apple Watch, Wear OS<br/>(Wear OS: testing)"]
  end
  subgraph Cluster["Kubernetes cluster"]
    Agent["kube-pulse agent (2 replicas)<br/>:9090 pulse<br/>:9443 enrollment"]
    K8s["Kubernetes API"]
    Kubelets["Kubelets"]
  end
  subgraph Outside["Optional, outside"]
    Relay["Relay (SQLite)"]
    PushSvc["APNs / FCM"]
    CVE["OSV, Kubernetes CVE feed, Kubernetes release schedule"]
  end
  IdP <-- "login" --> CLI & Apps
  CLI & Apps -- "gRPC, TLS 1.3" --> Agent
  Agent -- "read" --> K8s
  Agent -- "certificate" --> Kubelets
  Agent -- "colour" --> Relay
  Apps & Widgets --> Relay
  Apps -- "names, faults, read key" --> Watch
  Watch -- "read colour" --> Relay
  Relay -- "push" --> PushSvc
  Relay --> CVE
```

Not drawn: the agent fetches the verification keys (JWKS) from the identity provider and the CVE
and Kubernetes release lists from the relay; APNs and FCM deliver to the devices.

**A colour change, from cluster to phone**

```mermaid
sequenceDiagram
  participant K as Kubernetes API
  participant A as Agent
  participant P as App
  participant R as Relay
  participant S as APNs / FCM
  loop every 30 s
    A->>K: pods, nodes, rollouts
    A->>A: compute colour
  end
  P->>A: WatchPulse (app in foreground)
  A-->>P: pulse
  opt push enabled
    A->>R: colour, encrypted details
    R->>R: worst replica
    R->>S: push without cluster name
    S->>P: notification
    P->>P: fill in name and details
  end
```

**Two ways to enroll a device**

```mermaid
sequenceDiagram
  participant O as operator
  participant P as App
  participant I as OIDC
  participant A as Agent :9443
  participant K as Kubernetes API
  alt with identity provider
    O->>P: setup link
    P->>I: Login (PKCE, DPoP)
    I-->>P: token
    P->>A: EnrollDevice (CSR, token)
    A-->>P: certificate, 30 days
  else with invitation
    O->>K: kubepulse invite (only the code's SHA-256)
    O->>P: one-time link or QR code
    P->>A: RedeemInvitation (CSR, code)
    A->>K: update invitations/status
    A-->>P: certificate, 30 days, no token
  end
```

---

## Overview

- **Purpose.** Kube Pulse shows the state of Kubernetes clusters on the phone as a traffic light. It
  monitors; it is not a tool for making changes.
- **The agent is the source.** It runs in every cluster, only reads and computes the colour. Apps and
  CLI ask it directly; there is no central database and no kube-pulse account.
- **Every device proves who it is:** a certificate whose key lives in the device hardware, plus either
  a token from an OIDC provider or a redeemed invitation. The cluster's RBAC decides what a person
  may see.
- **The relay is optional.** It is only needed for push, widget colours in the background, sleep
  times, the CVE list, the Kubernetes release list and feedback. It knows no cluster names and cannot reach into the cluster.
- **One contract.** The interface is defined in Protobuf; iOS and Android are separate native apps.

| Fails | Effect |
|---|---|
| One agent replica | The other keeps answering; the history of the failed one is gone. |
| All replicas | The app shows grey, never green. With push, the relay reports "unreachable" after 20 min to devices that switched it on. |
| Identity provider | No new logins or refreshes; current tokens stay valid until they expire. Invited devices notice nothing. |
| Relay | No push, no new CVE or release list, widgets turn grey after an hour. The apps still show the live state. |

## Components

| Part | Responsibility | Code |
|---|---|---|
| **Agent** (Go) | Runs as a Deployment in the cluster it monitors, collects the pulse (pods, nodes) at a fixed interval, computes the traffic-light colour and serves two gRPC ports. | `cmd/agent/`, `internal/agent/agent.go`, `internal/pulse/`, `internal/server/`, `internal/auth/`, `internal/enroll/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events` and `setup-link` (setup link/QR code for the app). With the operator's kubeconfig: `invite` (invitations) and `device revoke` (block a certificate). | `cmd/kubepulse/`, `internal/cli/`, `internal/setuplink/`, `internal/invite/` |
| **iOS app "Kube Pulse"** (Swift/SwiftUI) | Traffic light for several clusters, history, sign-in, device key. UI-free logic lives in the Swift package `KubePulseKit`. | `apps/ios/KubePulseKit/Sources/KubePulseKit/`, `apps/ios/KubePulse/`, [app-ios.md](app-ios.md) |
| **iOS extensions** | Widgets for the home and lock screen; the Notification Service Extension fills cluster name and details into notifications. | `apps/ios/Widgets/`, `apps/ios/NotificationService/` |
| **Apple Watch** (from 1.6) | Watch app and watch face, part of the iOS app; shows colour and short faults, without access to the cluster ([Apple Watch](#apple-watch)). | `apps/ios/Watch/`, `apps/ios/WatchWidgets/`, `apps/ios/KubePulse/Support/Watch*.swift` |
| **Android app "Kube Pulse"** (Kotlin/Compose) | Same features as iOS, including widgets. UI-free logic lives in the `core` module, shared storage and traffic-light icons in the `shared` module. | `apps/android/core/`, `apps/android/shared/`, `apps/android/app/`, [app-android.md](app-android.md) |
| **Wear OS** (closed testing) | Watch app and watch face as a bundle of its own with the Android app's app ID; shows colour and short faults, without access to the cluster ([Wear OS](#wear-os)). | `apps/android/wear/`, `apps/android/core/…/core/watch/`, `apps/android/app/…/kubepulse/watch/`, [app-android.md](app-android.md#watch-wear-os) |
| **Identity provider** (external) | OIDC issuer such as Keycloak or Zitadel. Issues the tokens; kube-pulse does not run it. Not needed when only invitations are used. | [security-grpc.md](security-grpc.md), `deploy/examples/issuers.yaml` |
| **Contract** | Protobuf is the only interface: `PulseService` and `EnrollService`. Each app generates its client code from it. | `proto/kubepulse/v1/pulse.proto`, `proto/kubepulse/v1/enroll.proto`, [ADR-004](adr/004-native-apps.md) |
| **Helm chart** | Deployment, Service, NetworkPolicy, PDB, ClusterRole, Roles and two CRDs (`invitations`, `revocations`). Never creates keys. | `deploy/helm/kube-pulse/`, [deploy.md](deploy.md) |
| **Relay** (Go, optional) | Small separate service outside the clusters: forwards push notifications through APNs and FCM, gives widgets the light's colour, keeps sleep times and sealed cluster settings, serves the CVE list and the Kubernetes release list and accepts feedback (SQLite). Never needed for monitoring, sign-in or history; without internet all of that works without it. | `cmd/relay/`, `internal/relay/`, `deploy/relay/`, [relay.md](relay.md) |
| **Website** | Static pages of kube-pulse.app (introduction, help, privacy). Not part of operation. | `site/`, [site/README.md](../site/README.md) |

Rules Go and the apps must interpret identically have shared test vectors instead of shared
code: `testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json` ([ADR-004](adr/004-native-apps.md)).

## Traffic light

The agent computes the colour, one rule for app and CLI (`internal/pulse/pulse.go`):

- **Red:** the cluster has no nodes, or at least one node is not ready and neither "joining" nor "in maintenance" (see [Nodes come and go](#nodes-come-and-go)).
- **Yellow:** otherwise, if at least one pod is crashing, has not been able to start for
  five minutes, or a rollout is stuck (definition in [app-ios.md](app-ios.md)).
- **Green:** otherwise.

Each pulse names at most 20 not-ready nodes, 20 crashing pods, 20 stuck pods and 20 node
notices, plus the full counts (`MaxListed` in `internal/pulse/pulse.go`).

**Details per problem pod.** For a crashing pod the agent names reason (e.g. `OOMKilled`),
exit code, container and image of the first crashing container; for a stuck pod the reason
(`Unschedulable` or the container's waiting reason, e.g. `ImagePullBackOff`), container,
image and since when. Nothing else leaves the cluster: no environment variables, commands,
labels, annotations or logs, and never a container's free-text termination message, where
applications tend to write secrets. Image names can be switched off (`podDetails.images:
false` in the chart, `--hide-images`, `KUBE_PULSE_HIDE_IMAGES`). The history carries names and
reason only.

**Node notices.** Nodes under memory, disk or PID pressure and cordoned nodes are listed as
notices. They never change the colour.

### Nodes come and go

A cluster with an autoscaler or node-pool upgrades loses and gains nodes all the time, so the
agent tells planned from unplanned (`internal/pulse/nodes.go`, design
[2026-12-19-node-lifecycle-design.md](superpowers/specs/2026-12-19-node-lifecycle-design.md)):

- **Observed through a watch.** A node informer (the `get/list/watch` right on `nodes` already
  exists, no new RBAC) feeds a `NodeTracker`. It remembers each node's last seen state; on
  deletion that state counts. Whatever happens between two 30-second rounds is not lost. Before
  the first full sync the tracker says nothing.
- **Planned** (no notice, no colour, only a log entry "removed (autoscaler)" or "removed
  (maintenance)"): last state with the taint `ToBeDeletedByClusterAutoscaler`,
  `karpenter.sh/disrupted` or `karpenter.sh/disruption`, or `spec.unschedulable: true`.
  `DeletionCandidateOfClusterAutoscaler` alone does not count.
- **Unplanned** (everything else, including a node deleted by hand without cordoning first): a
  `lost` log entry and a notice of kind `node` (level `lost`) on the shared notice path: the
  same tag from both replicas yields one notification, open for 24 hours, then silently
  withdrawn. No "resolved", not even when a replacement node arrives. The light is untouched. A
  new node is a `joined` log entry. `ListEvents` returns node entries only when the app sets `include_node_events`; older apps see the history as before, without empty colour changes.
- **Light.** A node that is not ready does not turn red while it is *joining* (younger than the
  join grace, default 10 min) or *in maintenance* (cordoned or autoscaler-tainted, not ready for
  less than the maintenance grace, default 30 min, counted from the start of the outage).
  The agent remembers the cordon until the node is ready again, because Talos lifts it seconds
  earlier during an upgrade. This memory lives in the process, an agent restart loses it.
  After that it counts as before. `NotReadyNode.state` and `Pulse.nodes_joining`/
  `nodes_maintenance` carry this to the apps; `NodesReady/NodesTotal` is unchanged.
- **Platform update.** When nodes are restarted or replaced one after the other, the agent
  reports this as `Pulse.platform_update` (start, done, total) next to the light; it never
  changes the colour (`internal/pulse/update.go`, design
  [2026-12-22-platform-update-design.md](superpowers/specs/2026-12-22-platform-update-design.md)).
  - *Start.* A cordoned node that stops being ready or vanishes is only noted. It becomes an
    update when that node or its replacement has a different version (OS image, kernel, kubelet,
    container runtime) or when a second node follows. It counts from the outage of the first
    node, for a replacement from its cordon or from a replacement node created up to 15 min
    earlier. Of an older cordon at most the maintenance grace before the node vanished counts.
    Nodes removed by the autoscaler do not count.
  - *Done* is a node that is ready and not cordoned and became ready or was added since the start.
    It is counted from the node list in every round.
  - *End:* all nodes are done and removed ones replaced, or there was no planned change for 15 min. The 15 min pause while
    a node is down as planned or being drained, per node at most for the maintenance grace. Per
    cordon only the first outage counts, so a broken node that stays cordoned neither starts an
    update nor keeps one going.
  - *Agent restart.* Draining moves the agent as well. It then derives the update once from the
    times at which the nodes last became ready.
- **Settings per cluster.** The app sets the join grace (2 to 60 min) and the maintenance
  grace (5 to 240 min) (RPCs `GetClusterSettings`/`SetClusterSettings`,
  `internal/server/settings.go`). Only a device with an OIDC certificate may change them;
  invitation devices only see the values (`editable = false`, `PermissionDenied`). Because the
  agent does not write into the cluster, the value lives at the relay: sealed with AES-GCM
  under its own key derived from `push_key` (HKDF-SHA256, info `kube-pulse/v1/settings`; neither the relay nor devices can derive it), version inside the blob, `PUT`/`GET /v1/clusters/{c}/settings`
  ([relay.md](relay.md)). Each replica fetches it at start and with every report; before the first round the agent waits up to 3 s for that fetch, so a node in a long maintenance does not turn red briefly after a restart.
  Without a relay (push off) it only holds in the memory of the replica that was asked, until
  restart.

**Limits.**

- The tracker's memory lives in the process. What vanishes during an agent restart is not
  reported. If the agent runs on the lost host, the second replica reports; with a single
  replica this case can be lost.
- The events are in the history (`ListEvents`) of the iOS and Android apps and in the CLI.
- Node entries take at most 100 of the 200 history slots, so a pool rotation does not push
  out the history of colour changes.
- If both replicas fetch the settings in the same second, the `GET` request carries the same
  signature; the relay accepts each signature once, one replica gets `replayed` and asks
  once more right away with a new timestamp. If that fails too, it catches up at its next report.
- Changing the settings is limited to **10 per minute** per replica (`ResourceExhausted`);
  storing at the relay has its own quota (60 per cluster and hour).
- A node that is created and deleted before the watch sees it stays invisible.
- A platform update only shows once the first node is back with a new version, without a new
  version only at the second node; until then a yellow notification is possible. Two nodes
  restarted as planned shortly after each other look like an update even without a new version.
- If only some of the nodes are updated, the update ends after 15 quiet minutes without all being
  done. Karpenter replaces nodes with the same taint it uses for removal; that does not count.
- After an agent restart an update can be missing until the next planned node, e.g. when nodes are
  replaced. Conversely the agent may take two unplanned restarts shortly before for an update, or
  a single one next to a permanently cordoned node. This never hides red.

**Five-minute grace.** It counts from the latest of creation, scheduling, the end of the init
phase and the last termination of the affected container, so a long init container never
makes a pod stuck. An image pull or volume attach that takes longer than five minutes turns
the light yellow until the container runs. The app adds **grey** for "no fresh data": a pulse
is stale when it was received more than 2 × interval + 10 s ago
(`apps/ios/KubePulseKit/Sources/KubePulseKit/Light.swift`). Without fresh data the app never shows green.

## Data flows

**Collection.** On every tick (`--pulse-interval`, default 30 s) the agent lists all pods and
nodes through the Kubernetes API (`internal/agent/agent.go` `pulseLoop`, `internal/pulse/pulse.go`
`Collect`) and stores the result in its process-local store (`internal/pulse/store.go`).

**GetPulse / WatchPulse** (port 9090). `GetPulse` returns the latest pulse, `Unavailable` before
the first one. `WatchPulse` sends the latest pulse right away and then once per interval
(`internal/server/server.go`). Every pulse carries `interval_seconds` so the client can compute
staleness (`proto/kubepulse/v1/pulse.proto`). It also names the agent's
build version (`agent_version`, set from the Git tag via `-ldflags` at image build, `dev` locally). The app only watches in the foreground ([app-ios.md](app-ios.md)).

**CVE findings.** The agent matches the Kubernetes versions (API server, kubelets) against the
relay's CVE list and puts the result in the pulse (`cve`, field 24: `CveState`, list time,
`Vulnerability` findings). Withdrawn findings are not sent to the app; texts are sanitised and
shortened, links only with `https`. It never changes the light. If `cve` is unset or the state
is unspecified the agent is too old (`internal/server/server.go` `cveToProto`).

**Versions.** The pulse tells what runs in the cluster (`cluster_info`, field 31: `ClusterInfo`): the API server's version
(read through `/version` at most every 10 min, without a permission of its own), kubelet versions and operating systems of the
nodes with their number (at most 10 each, most nodes first, plus the full number). With push the agent fetches the list of
Kubernetes releases from the relay every 6 hours ([relay.md](relay.md#kubernetes-releases)) and adds a newer patch and the end of
support. The relay does not learn the cluster's version. For versions of a provider (`managed`, e.g. GKE) the patch hint is
left out. The light never changes. Code: `internal/agent/releases.go`, `internal/k8srelease/`.
60 and 14 days before the end of support and after the last day, each from 08:00 UTC, the agent reports a notice of kind
`support` (`internal/push/support.go`). The point in time is only in the tag and the encrypted short text, not in the level,
because it would give the minor version away ([relay.md](relay.md)). Provider versions get no notice. Without a list, or for a
version the list does not have, the agent makes no statement. Gardener cannot be told from the version and counts like the
Kubernetes project.

**Stuck rollouts.** A Deployment, StatefulSet or DaemonSet whose rollout does not finish is in
the pulse (`stuck_rollouts`, field 26: at most 20, longest stuck first; `rollouts_stuck`,
field 27: full number). Each entry has the kind (`Deployment`, `StatefulSet`, `DaemonSet`),
the reason (`crashing`, `not_ready`, `deadline`), ready, new and desired pods, restarts of the
new pods and since when. The apps show unknown values as they are. A stuck rollout turns the
light yellow. A crashing pod of a stuck rollout names it in `CrashingPod.rollout` (field 9) and
still counts in `pods_crashing`. The server sanitises and shortens the texts and clamps the
numbers to ≥ 0 (`internal/server/server.go` `rolloutsToProto`). The history (`ListEvents`)
carries no rollouts.

**Core certificates.** At start and then about every 6 hours the agent reads the cluster's certificates (`internal/agent/certs.go`,
`internal/certs/sources.go`): API server and kubelets through a TLS handshake, plus CA bundles from the Kubernetes API, never Secrets. It puts them in the pulse
(`certs`, field 25: `CertCheck`). Each `Certificate` has its places (`CertSource` with kind and
name, at most 10, the first is the main location), subject, expiry, fingerprint (SHA-256, hex)
and read time. `CertCheck` has the time of the last full check, at most 50 certificates (soonest
to expire first), the full number, the kubelet state (`KubeletCertState`) and the number of
kubelets not reached. If `certs` is unset the agent is too old or nothing was checked yet. It
never changes the light. Node names and withdrawn entries stay in the agent
(`internal/server/server.go` `certsToProto`). The CLI shows certificates from 30 days before
expiry.

**ListEvents** (port 9090). Returns this replica's colour-change history, newest first,
optionally from `since`, plus `recording_since`. The history is in memory only, at most 200
entries and 7 days (`MaxEvents`, `MaxEventAge` in `internal/pulse/events.go`); it starts empty
after a restart. Protected like `GetPulse` ([security-grpc.md](security-grpc.md#history-listevents)).

**Sign-in with DPoP.** App and CLI use the OIDC authorization code flow with PKCE (S256) and send
`dpop_jkt`; code exchange and refresh carry a DPoP proof signed with the device key (RFC 9449).
If the identity provider supports DPoP, the token is thereby bound to that key (`cnf.jkt`). App:
`ASWebAuthenticationSession`, redirect `io.github.marcobockelbrink.kubepulse:/oauth/callback`
(`OIDC.swift`, `DPoP.swift`); CLI: system browser and a loopback listener on `127.0.0.1`
(`internal/cli/login.go`, `internal/cli/dpop.go`). The agent verifies the token itself with
go-oidc (signature, issuer, audience, expiry, `nbf`; `internal/auth/oidc.go`), not via
TokenReview ([ADR-002](adr/002-grpc-security.md)).

**Device enrollment (port 9443).** The device creates an EC P-256 key and sends a CSR with its
token to `EnrollDevice` (`proto/kubepulse/v1/enroll.proto`). This port uses server TLS only. The
agent checks, in this order (`internal/enroll/service.go`):

1. per-IP limit (default 30 per minute, `--enroll-rate-per-ip`),
2. valid token,
3. fresh login: `auth_time` at most 5 minutes old (`internal/auth/fresh.go`),
4. optional MFA (`enrollAcr` per issuer),
5. DPoP: `cnf.jkt` equals the thumbprint of the CSR key (with `required`; with `optional` only if a `cnf` is present; `internal/auth/jwk.go` `CheckDPoP`),
6. RBAC `get` on `kubepulse.io/pulses`,
7. per-person limit: 10 per hour (per replica).

The enrollment CA then signs a device certificate: 30 days, `clientAuth` only, identity taken
only from the token, everything else in the CSR ignored (`internal/enroll/signer.go`). Every
issuance is audit-logged.

**Device enrollment by invitation (port 9443), without an identity provider.** Only with `invite.enabled`
([ADR-005](adr/005-invitation-enrollment.md)). `kubepulse invite` uses the operator's kubeconfig to create an
`invitations.kubepulse.io` object; it holds only the SHA-256 of the code, the code itself is in the link. The link works
once, for 15 minutes by default and 24 hours at most. `RedeemInvitation` checks limit, expiry, code and RBAC for
`invite:<person>`, writes the fingerprint to `invitations/status` and only then hands out the certificate
(`internal/enroll/redeem.go`, `internal/invite/`). With less than 20 days left the app renews it through
`RenewDevice` (port 9090, `internal/server/renew.go`); the old one stays valid until the new one is first used. When the entry is deleted
(`kubepulse invite revoke`), open streams end and every further call is refused.

**Pulse call (port 9090).** Every call from an OIDC device must pass these checks (`internal/server/tls.go`,
`internal/server/interceptors.go`, `internal/auth/authenticator.go`):

1. mTLS with TLS 1.3 and a device certificate chaining device → enrollment CA → root,
2. valid OIDC token,
3. binding: the person in the certificate (`kubepulse://<issuer>/<sub>`) is the person in the token,
4. DPoP: `cnf.jkt` equals the thumbprint of the client-certificate key (with `required`; with `optional` only if a `cnf` is present),
5. RBAC via `SubjectAccessReview`: `get` on `pulses.kubepulse.io` (`internal/auth/rbac.go`).

Invited devices call without a token. Instead of 2 to 4 the agent checks that the device's entry exists and names exactly
this certificate; a call with an invitation certificate and a token is refused. Blocked certificates
(`revocations.kubepulse.io`, `kubepulse device revoke`) are refused for both kinds.

Open streams are re-checked every 5 minutes and end when the token expires, after 1 hour at
most ([security-grpc.md](security-grpc.md)).

**Setup link.** `kubepulse setup-link` builds
`kubepulse://add?v=1&name=&addr=&enroll=&issuer=&client=&ca=` (`internal/setuplink/setuplink.go`).
It holds the name, pulse and enroll addresses, issuer, client ID and the public server CA, no
secrets; at most 4096 bytes. Before saving anything the app shows all values and the SHA-256
fingerprint of the server CA ([app-ios.md](app-ios.md)).

## Push

Optional and off by default in the chart (`push.enabled: false`); without push the agent
opens no outbound connection ([deploy/helm/kube-pulse/README.md](../deploy/helm/kube-pulse/README.md#push)).

```text
Agent ──(1) status report──▶ Relay ──(3) push──▶ APNs ──▶ iPhone, iPad
                               │                 FCM ───▶ Android
                               ▲
App ──(2) subscription─────────┘
App ──GetPushConfig (gRPC, mTLS)──▶ Agent
```

- **Keys.** The operator creates a Secret with `push_key` (32 bytes) in the cluster. Agent
  and app derive `report_key`, `subscribe_key` and `detail_key` from it with HKDF;
  `cluster_id` = first 16 bytes of SHA-256(`report_key` ‖ `subscribe_key`)
  (`internal/pushproto`). Through `GetPushConfig` the app only gets `relay_url`,
  `cluster_id`, `subscribe_key` and `detail_key` – never `push_key` or `report_key`.
- **(1) Status report.** On every color change and when a platform update begins or ends (`updating`, never on red)
  right away, otherwise every 15 min, the agent
  reports `green|yellow|red`, a replica tag (hash of the pod name) and optional details
  encrypted with `detail_key` (AES-256-GCM: number of nodes not ready, crashing pods, at most
  three names; on yellow stuck rollouts first, on red nodes and pods first). Signed with `report_key`. On first contact it also sends `report_key` and
  `subscribe_key`; the relay checks that they yield the `cluster_id`.
- **Holding back yellow.** If the light is yellow during a platform update, the agent keeps
  reporting green without details if the relay last acknowledged green or nothing yet; after the
  update yellow goes out with the next round. If the last report the relay acknowledged was yellow
  or red, it reports yellow. After that green only counts again once the relay has acknowledged it
  continuously for 6 min, which is how long the relay may wait with "green again" (2 min of
  green, 5 min since the last push). If the answer
  to yellow or red gets lost (502/504 included), the report counts as possibly delivered. A yellow first report waits
  at most 2 min for the node watch. Red always goes out right away. If the agent has moved and the
  cluster was yellow before, "green again" can still arrive while pods hang.
- **(2) Subscription.** Per cluster the app registers the device's push token, a random
  `device_id` and the switches (red/yellow/green/details), signed with `subscribe_key`.
- **(3) Decision and push.** The relay takes the worst status of all replicas from the last
  20 min; red/yellow right away, "green again" after 2 min of continuous green, at most one
  push per device and cluster every 5 min. The payload carries `cluster_id`, the status and –
  if enabled – the encrypted details blob. Cluster name and details are only filled in on the
  device: on iOS by the Notification Service Extension, on Android by the app itself.
- **Widgets.** The relay returns the light's colour to subscribed devices (worst replica of the last
  20 min, in memory only). It learns nothing new from this.
- **Notices.** New vulnerabilities, expiring certificates, nodes lost without a plan and the approaching end of support for
  the Kubernetes version go out the same way as notifications of their own, without changing the light
  (`internal/push/notices.go`, `internal/push/support.go`).
- **What the relay sees:** `cluster_id`, `report_key`, `subscribe_key`, status, whether an update is running, replica tag,
  timestamps, push tokens, `device_id`, switches and request IP addresses (memory only, for
  limits). **Not:** cluster names, addresses, pod or node names (encrypted only), `push_key`,
  `detail_key`, people or sign-in tokens.
- Anyone who knows `subscribe_key` (every person allowed to call `GetPushConfig`) can add and
  remove devices but cannot fake a status; that needs `report_key`, which never leaves the
  cluster.

Endpoints, limits and operation: [relay.md](relay.md#push).

## Apple Watch

Status: part of the iPhone app from 1.6. Checked on a real watch through TestFlight (25 Dec 2026): transfer from the iPhone, loading
when opened, "Show on iPhone" and the symbol on the watch face. Open: Handoff, the number on the watch face when there is a problem,
and how often it really reloads.

- **Colour from the relay.** Watch app and watch face read `GET /v1/clusters/{cluster_id}/state/{device_id}` themselves, signed with the
  read key `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`, also without the iPhone nearby. The
  widget rules apply; without push only the iPhone's last reading counts.
- **Names and fault texts from the iPhone** (WatchConnectivity, application context): per selected cluster the name, last colour with time, short
  faults, update progress and the read access (relay address, `cluster_id`, `device_id`, read key). Never included:
  `subscribe_key`, `detail_key`, certificates, tokens. The iPhone only sends while its app is running.
- **Storage.** Watch: payload and relay answers in its keychain (this device only), shared by app and watch face. iPhone: what was
  last sent, in the keychain, while the watch app is installed. Once the watch confirms, the iPhone empties the transfer;
  copies held by the system are possible.
- **Show on iPhone:** the watch only sends the cluster's local ID; the iPhone posts a notification, a tap opens the page behind the
  app lock. Handoff carries the same ID and nothing else.
- **The read key cannot be revoked on its own.** It is valid until the agent gets a new `push_key`; then all devices register
  again ([relay.md](relay.md#push), [deploy.md](deploy.md)).
- **Limits.** At most 5 faults per cluster, 80 characters per text, visible for 1 h at most; grey after 1 h without a fresh state. One request per
  cluster and minute, 1 h pause after a `401`. The watch face asks for a reload every 20 min, watchOS decides. No push subscription of its
  own and no choice of notification kinds for the watch.

## Wear OS

Status: built and checked on the emulator only, without a paired phone; in closed testing. The test on a real watch is outstanding; the transfer
between two devices, "Show on phone" and the watch face on a real watch are unverified. Details:
[app-android.md](app-android.md#watch-wear-os).

- **Same rules as on Apple Watch.** Colour from the relay with the read key, names and fault texts from the phone, the same limits
  (at most 5 faults per cluster, 80 characters per text, visible for 1 h at most, grey after that; one request per cluster and minute, 1 h
  pause after a `401`). The logic lives in `apps/android/core/…/core/watch/`, modelled on `apps/ios/Watch`.
- **A bundle of its own, the same app.** The watch app (`apps/android/wear`) has the phone app's app ID and signature, otherwise Play
  services deliver nothing between the two. It has no Firebase, no push subscription of its own and only the `INTERNET` permission.
- **Names and fault texts from the phone** (Data Layer of Play services): per selected cluster the name, last colour with time, short faults,
  update progress and the read access (relay address, `cluster_id`, `device_id`, read key). Never included: `subscribe_key`, `detail_key`,
  certificates, tokens. While the phone app sleeps, it sends the current state after every status notification (red, yellow, green,
  unreachable, did not wake up, reachable again); for red, yellow and green with the relay's fresh colour, fault texts only with
  "Include details". After every packet the watch also
  asks the relay itself.
- **Transfer path.** Bluetooth; without a Bluetooth connection through Google's servers, end-to-end encrypted according to Google
  ([Data Layer](https://developer.android.com/training/wearables/data/overview)). Play services keep a copy of the packet until every
  watch with our watch app has confirmed it; then the phone deletes it there.
- **Storage.** Watch: packet and relay answers in an encrypted file (key in the Keystore, not in backups), shared by app and watch face.
  Phone: what was last sent, in an encrypted file, while a watch app is present.
- **Watch face.** The symbol of the worst state and the number of clusters with a problem, never names, never demo examples. The system
  reloads it about every 20 min and when the app asks; Wear OS decides. In the app's always-on display (Wear OS 6 and later) names and
  fault texts are hidden and an old status turns grey; Wear OS 3 to 5 first show a blurred picture of the app there.
- **Show on phone:** the watch only sends the cluster's local ID as the link `kubepulse://cluster/<uuid>`; the phone opens the page of a
  known cluster behind the app lock.
- **Unlike on Apple Watch:** notification kinds can be deselected for the watch (page "Watch" on the phone).
- **The read key cannot be revoked on its own**, as on Apple Watch ([relay.md](relay.md#push), [deploy.md](deploy.md)).

## Trust boundaries and keys

| Key / CA | Where | Purpose |
|---|---|---|
| **Server CA** | with the operator; the cluster only holds the server certificate (secret `kube-pulse-tls`) | TLS on both ports. The app trusts only the server CA from the setup link (pinning). |
| **Client root CA** | key offline; the cluster only holds `ca.crt` (`--client-ca`) | signs intermediate CAs only, separate from the server CA |
| **Enrollment CA** (intermediate) | secret in the cluster (`--enroll-ca-cert`/`--enroll-ca-key`) | 90 days, pathlen 0, `clientAuth` only, name constraints on the issuers; signs device certificates (30 days). Without it port 9443 stays closed. |
| **Device key** | iOS: Secure Enclave; Android: StrongBox, else TEE; one per issuer or invitation, non-exportable. CLI: `device.key`, file mode 0600 | both the mTLS client key and the DPoP key |
| **OIDC tokens** | iOS: Keychain (this device only); Android: encrypted file, key in the Keystore, excluded from backup. CLI: its store directory | the person's identity; DPoP-bound to the device key if the identity provider supports it (`dpop: required`) |
| **`push_key`** (only with push) | secret in the cluster; never leaves it | root of the keys derived for relay and devices ([Push](#push)) |
| **Read key** (Apple Watch, Wear OS) | Apple: the watch's keychain and a copy in the iPhone's keychain. Wear OS: an encrypted file on the watch and on the phone, key in the Keystore. The relay recomputes it | only reads one cluster's state for one `device_id` ([Apple Watch](#apple-watch), [Wear OS](#wear-os)) |

Sources: [security-grpc.md](security-grpc.md#2-client-pki-root-ca-and-intermediate-ca),
[ADR-003](adr/003-device-enrollment.md), [app-ios.md](app-ios.md),
`internal/cli/store.go`, `apps/ios/KubePulseKit/Sources/KubePulseKit/DeviceKey.swift`.

**DPoP rules** (`internal/auth/issuers.go`, `internal/auth/jwk.go`, [ADR-003](adr/003-device-enrollment.md#addition-2026-12-07-dpop)):
per issuer `dpop: required` (default) or `optional`. With `required`, `cnf.jkt` must match the CSR
key at enrollment (else `PermissionDenied`) and the mTLS certificate key on the pulse API (else
`Unauthenticated`). Any `cnf` present must be valid, also with `optional`. The agent does not
verify DPoP proof JWTs; possession of the key is proven by the CSR signature or mTLS. `optional`
is meant for identity providers without DPoP (Zitadel, Keycloak < 26.4); the app then warns and
the CLI requires `--allow-unbound-token`.

**App side** (`AgentConnection.swift`, `apps/ios/KubePulse/Support/Production.swift`,
[app-ios.md](app-ios.md)): the connection is aborted unless TLS 1.3 was negotiated, before
any token is sent. The overview is locked behind Face ID or the device passcode (on by default).

**Residual risk** ([ADR-003](adr/003-device-enrollment.md)): whoever compromises the cluster can
issue certificates with the enrollment CA. They are only useful together with a valid token of
exactly that person; with invitations a changed entry in `invitations/status` takes the place of the
token ([ADR-005](adr/005-invitation-enrollment.md)).

## Kubernetes RBAC of the agent

Cluster-wide (`deploy/helm/kube-pulse/templates/clusterrole.yaml`, complete):

| API group | Resources | Verbs |
|---|---|---|
| `""` (core) | `pods`, `nodes` | `get`, `list`, `watch` |
| `apps` | `deployments`, `replicasets`, `statefulsets`, `daemonsets` | `list`, `watch` |
| `admissionregistration.k8s.io` | `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` | `list` |
| `apiregistration.k8s.io` | `apiservices` | `list` |
| `metrics.k8s.io` | `nodes` | `list` (only with `metrics.enabled`, on by default) |
| `authorization.k8s.io` | `subjectaccessreviews` | `create` |

In single namespaces (`role-certs.yaml`, `role-invite.yaml`):

| Namespace | Resource | Verbs |
|---|---|---|
| `default` | `endpointslices` | `list` |
| `kube-system` | only the ConfigMap `extension-apiserver-authentication` | `get` |
| its own | `revocations` (device blocks) | `get`, `list`, `watch` |
| its own, only with `invite.enabled` | `invitations` | `get`, `list`, `watch` |
| its own, only with `invite.enabled` | `invitations/status` | `update` |

The agent reads webhooks, APIServices, EndpointSlices and that one ConfigMap only to check when the core
certificates expire: CA bundles and the addresses of the API server.

The permission on `metrics.k8s.io` yields numbers only: the current CPU and memory usage per
node from the metrics server, requested through the API server (no additional network access).
From this and from the pods' requests the agent computes capacity, requests, usage and used pod
slots per node and for the whole cluster (`internal/pulse/resources.go`, `metrics.go`); a pulse
carries at most 20 nodes, most loaded first. Without a metrics server or without the permission
only the usage is missing; the agent logs that once. The agent reports cluster-wide usage only when every ready node delivers metrics. The names of
healthy nodes now leave the cluster too (before, only those of nodes with problems). The figures
never change the light.

The agent needs the permission on `apps` to detect stuck rollouts (a Deployment past its
progress deadline, a StatefulSet or DaemonSet without progress for 10 minutes; `internal/pulse/rollouts.go`).
It uses only status, names and revisions. Without the permission (older chart) only the rollouts
are missing; the agent logs that once.

The agent needs `create` on `subjectaccessreviews` to check the caller's permissions on every
call ([ADR-002](adr/002-grpc-security.md)); it changes nothing in the cluster. No leases, no
secrets, no write access to workloads; the only write right is `invitations/status` ([ADR-005](adr/005-invitation-enrollment.md)). Users only need `get` on the virtual resource `pulses` in
`kubepulse.io` (`deploy/examples/rbac.yaml`), which grants no real read access to the cluster
([security-grpc.md](security-grpc.md#5-rbac)).

The chart also sets `runAsNonRoot`, `readOnlyRootFilesystem`, no privilege escalation, all
capabilities dropped and a seccomp profile (`deploy/helm/kube-pulse/templates/deployment.yaml`).
The NetworkPolicy is on by default (`networkPolicy.enabled`) and then requires
`networkPolicy.apiServerCIDRs`: default deny, inbound only 9090, plus 9443 only when an
enrollment CA is set; outbound only DNS and the API server, plus, depending on the settings, the OIDC
issuers (`idpCIDRs`), the kubelets (`nodeCIDRs`, for their certificates) and with push the relay (`relayCIDRs`)
(`deploy/helm/kube-pulse/templates/networkpolicy.yaml`, [deploy.md](deploy.md)).

## High availability

No leader election ([ADR-001](adr/001-project-context.md#ha-design)): every replica collects into
its own store and serves gRPC from it. The agent does nothing that must happen exactly once, so it
needs no leases. The default is 2 replicas with a PDB `minAvailable: 1` ([deploy.md](deploy.md)).
Trade-offs:

- Every replica lists pods and nodes itself, so the API server sees more load.
- Behind a Service, consecutive answers may come from different replicas; each carries its own timestamp.
- History and the per-person enrollment limit are per replica. The app merges the histories of
  several replicas ([app-ios.md](app-ios.md)).
- Every replica keeps its own rollout clock. After a replica restart the replicas may disagree
  for up to 10 minutes about whether a StatefulSet or DaemonSet is stuck; for pushes the relay
  uses the worst status of all replicas.

## Limits

| What | Value | Source |
|---|---|---|
| Incoming message, pulse port | 4 KiB | `internal/server/server.go` `maxRecvMsgSize` |
| Incoming message, enroll port | 13 KiB (CSR plus the optional ID token) | `internal/server/enroll.go` `enrollMaxRecvMsgSize` |
| Response, pulse port | 8 MiB (largest legitimate response `ListEvents`, about 5 MB worst case; the history therefore carries neither container nor image) | `maxSendMsgSize` |
| Response, enroll port | 64 KiB | `enrollMaxSendMsgSize` |
| Headers | 16 KiB | `maxHeaderListSize` |
| Connections (each port) | 1024 in total, 64 per source IP or IPv6 /64 (`--max-conns-per-ip`) | `maxConnections`, `internal/server/limit.go` |
| Streams per connection (pulse port) | 16 | `maxConcurrentStreams` |
| Handshake | 5 s | `connectionTimeout` |
| Connection lifetime, pulse port | 1 h (+5 min grace), idle 5 min, keepalive at most every 30 s | `Serve` |
| Connection lifetime, enroll port | 5 min (+30 s grace), idle 1 min, 4 streams per connection | `internal/server/enroll.go` |
| Stream | re-checked every 5 min, 1 h at most | `internal/server/interceptors.go` |
| Failed attempts | 10 per device certificate per minute, then `ResourceExhausted` | `internal/auth/authenticator.go` |
| Enrollment | 30 per IP and minute, 10 per person and hour (per replica) | `internal/enroll/service.go` |
| Pulse content | 20 named nodes/pods each | `internal/pulse/pulse.go` |
| History | 200 entries, 7 days, memory only | `internal/pulse/events.go` |
| Renewing an invited device's certificate | once per device every 10 minutes, then `ResourceExhausted` | `internal/server/renew.go` `renewEvery` |
| Changing node settings | 10 per minute and replica, then `ResourceExhausted`; ranges 2 to 60 min (join grace), 5 to 240 min (maintenance grace) | `internal/server/settings.go` |
| Setup link | 4096 bytes | `internal/setuplink/setuplink.go` |
| Issuers | discovery retry at most every 30 s, JWKS reload at most every 30 s | `internal/auth/oidc.go`, `internal/auth/keyset.go` |

Per-IP limits only work if the agent sees the real client IP (`externalTrafficPolicy`, see
[security-grpc.md](security-grpc.md#limits) and [deploy.md](deploy.md)).

## What the system deliberately does not do

- **No writes:** no changes to the cluster, no write permissions except `SubjectAccessReview`
  ([ADR-001](adr/001-project-context.md)); the one exception, only with invitations: `update` on
  `invitations/status` in its own namespace ([ADR-005](adr/005-invitation-enrollment.md)).
- **No plaintext and no unauthenticated mode**, not even for development; without certificate,
  client CA and issuer list the agent does not start (with `--invites` the issuer list may be empty)
  ([ADR-002](adr/002-grpc-security.md)).
- **No unauthenticated health endpoint:** liveness/readiness are TCP probes on 9090 ([deploy.md](deploy.md)).
- **No second API** (no REST/HTTP/Connect) ([ADR-004](adr/004-native-apps.md)).
- **No leader election, no cluster-wide state** ([ADR-001](adr/001-project-context.md)).
- **No persistent history** in the agent, memory only.
- **Block list for single device certificates:** `kubepulse device revoke <serial>` blocks one
  certificate, not the person ([ADR-005](adr/005-invitation-enrollment.md)). To block the person,
  use the IdP or RBAC.
- **Not yet in the apps:** they fetch the live state only in the foreground; in the background there are
  notifications and widgets through the relay. No manual entry, only a setup link or an invitation
  ([app-ios.md](app-ios.md)).
- **Planned:** an informer cache for pods as well (nodes already have a watch) against
  the load of several replicas ([ADR-001](adr/001-project-context.md#ha-design)).
- **No analytics, no tracking** in the app ([app-ios.md](app-ios.md)).

## Protocol level

The level tells whether app and agent fit together (background: [spec](superpowers/specs/2026-12-10-protocol-level-design.md)).
The constants `ProtocolLevel` and `MinAppLevel` live in `internal/version/version.go`.

- **When to raise:** `ProtocolLevel` for every break an older app cannot handle (field removed or
  repurposed, meaning changed). `MinAppLevel` to the same value when old apps can no longer use the
  agent; otherwise it may stay lower. New optional fields need no raise.
- **How it works:** gRPC metadata `kp-protocol` from the app (missing = 1, malformed =
  `INVALID_ARGUMENT` `bad_protocol`, too low = `FAILED_PRECONDITION` `app_too_old` with trailer
  `kp-min-app-level`), checked before authentication on the pulse and enrollment servers. `Pulse`
  carries `protocol_level` (16) and `min_app_level` (17).
- **CI guard:** job `proto-compat` (`scripts/proto-compat.sh`, locally `make proto-compat`) runs
  `buf breaking` (rules `WIRE_JSON`, `RPC_NO_DELETE`, `SERVICE_NO_DELETE`) against the target branch (PR) or the pre-push state. A break passes only if
  `ProtocolLevel` was raised and `MinAppLevel == ProtocolLevel`. The PR description names the break.
- **Known gaps:** `buf` cannot see semantic breaks (e.g. the agent stops filling a field): raise the
  level by hand. `buf` does not flag deleting a whole, unused message (removed RPCs and services are flagged). CI checks only SHA-256,
  not the minisig signature of buf's checksum file.
- **Bumping `buf`:** pick a release at least 14 days old; in `scripts/install-buf.sh` set `BUF_VERSION`
  and the SHA-256 of the binaries from the release's `sha256.txt`. First verify `sha256.txt` against
  `sha256.txt.minisig` with buf's public minisign key.

## Decisions (ADRs)

- [ADR-001: project context, HA without a leader](adr/001-project-context.md)
- [ADR-002: gRPC security, mTLS + OIDC + binding + RBAC](adr/002-grpc-security.md)
- [ADR-003: device enrollment via an intermediate CA, DPoP](adr/003-device-enrollment.md)
- [ADR-004: native apps, only Protobuf shared](adr/004-native-apps.md)
- [ADR-005: enrollment by invitation, one narrow write right](adr/005-invitation-enrollment.md)

Operations: [security-grpc.md](security-grpc.md), [deploy.md](deploy.md), [relay.md](relay.md); apps: [app-ios.md](app-ios.md), [app-android.md](app-android.md).
