# iOS app

**English** · [Deutsch](app-ios.de.md)

The app shows on iPhone and iPad at a glance whether all configured clusters are
green. It is read-only monitoring: it never changes anything in a cluster, and
the agent only has read permissions (ADR-001; the only exception, with invitations: its right on the
status of invitations, [ADR-005](adr/005-invitation-enrollment.md)). Code: [`apps/ios/`](../apps/ios/);
decision for native apps: [ADR-004](adr/004-native-apps.md).

## What the app shows

<p align="center">
  <img src="../apps/ios/AppStore/screenshots/en-US/01-overview.png" alt="Overview" width="200">
  <img src="../apps/ios/AppStore/screenshots/en-US/02-detail.png" alt="Cluster detail" width="200">
  <img src="../apps/ios/AppStore/screenshots/en-US/04-all-green.png" alt="All clusters green" width="200">
</p>

- **Overview:** a large circle with the worst state across all clusters, below
  it one row per cluster (colour, short text, age of the last pulse), worst
  first. Tap for details.
- **Detail:** numbers (nodes ready, pods), the not-ready nodes, node notices
  (memory pressure, disk pressure, PID pressure, cordoned – they never change
  the colour) and the pods with problems grouped by namespace (most problems
  first; at most 20 per kind, the rest as "+N more"), last pulse, signed in as,
  device valid until. Per pod: name, "crashing" or "stuck", below it reason,
  exit code and restarts (e.g. "OOMKilled · Exit 137 · 4 restarts") or why it
  does not start and since when (e.g. "image cannot be pulled · since 12:24").
  Tapping a row shows what else the agent sends: container, "since …" and
  image (the operator can hide images). Agents without these fields: restarts
  and time only, no stuck pods, no notices.
- **Rollouts** (in the detail, only when one is stuck): Deployments, StatefulSets and DaemonSets
  whose rollout does not finish, longest stuck first (at most 20, the rest as "+N more"). Per
  entry name, kind and reason, below it namespace and since when: "Rollout of web is stuck: new
  pods do not become ready (0 of 3)", "… new pods crash (4 restarts)" or "… progress deadline
  exceeded"; unknown reasons of future agents as "Rollout of web is stuck". A crashing pod of a
  stuck rollout carries "part of rollout web" in the pod list. In the detail header and in the
  overview, yellow names the rollouts too ("Yellow · 1 rollout stuck", "2 pods crashing, 1
  rollout stuck"); they do not count in the pods tile. Agents without these fields or without
  the read permission on `apps` (older chart): no section.
- **Cluster** (in the detail, above the vulnerabilities): Kubernetes version, node versions and operating systems with their
  number (at most 5 lines, then "+N more"). With notifications set up also "New patch: …" or "Latest patch" and "Supported
  until …" (yellow from 60 days before, then red "Support ended on …"), following the
  [Kubernetes project's calendar](relay.md#kubernetes-releases). For versions of a provider (GKE, EKS, k3s) without the patch hint
  and without a warning colour, because they have periods of their own. If the list is older than 14 days, "Latest patch" is left
  out. Never changes the light. Older agents: the section is missing.
- **Vulnerabilities** (in the detail, below the problem lists): the CVEs in the Kubernetes
  core the agent found for the cluster's versions (API server, kubelets), with CVE number,
  level (low to critical), component, affected versions ("1.36.2 · 3 nodes"), fix ("fixed in
  1.36.3" or "no fix yet") and a "Details" link (`https` only, opens the browser); at most 50,
  the rest as "+N more". Above it "As of …" (age of the relay's list, older than 24 h in
  yellow). Instead of the list it may say "No known vulnerabilities", "The CVE list is still
  loading", "The CVE check needs notifications to be set up" (push off at the agent) or "The
  agent does not know the CVE check yet". For managed clusters (vendor tag in the version,
  e.g. gke, eks, k3s) a hint to check the provider's bulletin. In the overview a shield with the count
  shows open findings. Vulnerabilities never change the light.
- **Certificates** (in the detail): the expiry dates of the cluster's core certificates,
  shortest remaining time first, even when everything is fine: cluster CA, API server (per
  address), client and front-proxy CA, CA bundles of webhooks and APIServices, kubelet serving
  certificates. Per entry kind, name, subject and "expires in 5 days"; yellow from 30 days, red
  from 7 days and when expired. Above it "checked 2 h ago"; if a location could not be read
  last time it says "last read …" (the agent keeps the last state for up to 24 hours). A
  certificate found in several places shows once ("+N more locations"). Hints below the list:
  "Kubelet: only the serving certificate is visible" (the kubelet's client certificate cannot
  be read from outside), "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs",
  "N kubelets not reachable" and "Kubelet check switched off in the chart" (see
  [deploy.md](deploy.md#expiring-core-certificates)). The overview tile shows an icon with a
  count as soon as at least one certificate expires within 30 days. An older agent without the
  certificate field: no section. Certificates never change the light.
- **The agent is not trusted blindly.** Everything it sends is cleaned before
  it is shown (`EventLog.clean`): control characters (line breaks and tabs
  included), format characters (bidi overrides, zero-width characters, soft
  hyphen, tag characters), private-use and unassigned characters are dropped;
  whitespace (also no-break space, em space) collapses to one space per run and
  is trimmed. Names and images are limited to 253, reasons to 64 Unicode
  scalars (not graphemes); at most four times that is read. If nothing is left
  of a namespace, pod or node name, "–" is shown. Numbers: the larger of the
  counter and the length of the list counts, never negative, at most 1,000,000
  per counter (also in the overview's sum). Yellow without a known reason shows
  only the colour, never "0 pods crashing". A node notice with none of the four
  known flags (a future kind) is neither shown nor counted. All of this is
  derived once per pulse (`PulseDetails` in `AppModel.swift`), not on every
  redraw.
- **Resource usage** (in the detail, directly below the numbers): three gauges
  for CPU, RAM and pods. CPU and RAM show the usage in percent of capacity
  ("used"), below it "requested N%" (what the scheduler has reserved). If the
  cluster reports no usage (no metrics server, or switched off in the agent),
  the gauge shows the requested share ("requested", "no metrics"). Pods: pod
  slots in use ("used", "212 / 550"). Without capacity "–" and "no data". With
  large text the line below a gauge wraps; at accessibility sizes the three
  gauges are stacked, with the text to the right. Below
  the pods with problems follows **Usage per node**: one bar each for CPU and
  RAM per node, most loaded first, at most 20 ("The 20 most loaded of 37
  nodes"). Colour by the shown number only: below 80% green, from 80% yellow,
  from 90% red, grey without a number; the number is always shown. Resource
  usage never changes the traffic light. Absolute values ("3.4 of 8 cores",
  "12.4 of 32 GiB") are spoken by VoiceOver only. Stale data is dimmed. Agents
  without these fields: both sections are missing. Numbers and validation:
  `KubePulseKit/Load.swift`, text: `Support/ResourceText.swift`, view:
  `Views/ResourceViews.swift`.
- **Disappeared nodes** (per cluster, notifications): switch on/off, default on. A notification
  "Node node-3 disappeared (not removed by an autoscaler)", more than three at once as one
  summary; never a "resolved" notification. If the relay lacks the kind, the app falls back
  step by step (end of support, node, certificate, CVE). The **history** shows nodes as "disappeared", "removed
  (autoscaler)", "removed (maintenance)" and "joined".
- **End of support** (per cluster, notifications): switch on/off, default on. A notification 60 and 14 days before support
  for the Kubernetes version ends, and the day after ("Kubernetes 1.35: support ends in 60 days (Feb 28, 2027)"); the
  iPhone counts the days. Without "Include details" it says "End of support for the Kubernetes version: see the app",
  because a point in time would give the version away. Never for provider versions (GKE, EKS, k3s …), never "resolved".
  Existing clusters with notifications get the switch silently with the update. If the relay lacks the kind, only this one
  is dropped; the switch is locked and retried silently once a day.
- **Join grace and maintenance grace** (cluster settings, "Nodes" section): join grace 2 to
  60 min (step 1), maintenance grace 5 to 240 min (step 5), per cluster, not per device. Only a
  device that set the cluster up by login (OIDC) may change them; an invitation device sees the
  values locked with "Only the setup via sign-in can change this". The agent stores them encrypted at the
  relay; without push they hold only until the agent restarts (the app says so). If the value
  was changed elsewhere meanwhile, the app reloads and says so. At most 10 changes per minute
  and replica.
- **Settings** (gear): security (app lock); notification defaults for new clusters; clusters with a page each
  (name with a pencil to rename and "Restore original name", access, certificate expiry, agent version with a hint
  when the agent is older than the app, nodes, notifications, sleep times, remove); watch (with a paired Apple Watch); feedback; demo; about (read-only, privacy, legal
  notice, source code on GitHub – links in German or English by device
  language); at the very bottom the app version with build, long-press to copy.
  Older agents without a version show "unknown".
- **Demo** without a cluster: "Try the demo" on the welcome screen or in Settings. Three sample clusters change state
  about every 75 s; a banner with "Exit" stays visible. It connects to no cluster.
- Language follows the system (German or English); light and dark mode follow the system.

### Traffic-light rules

The **agent** computes the colour (one rule for app and CLI):

| Colour | Condition |
|---|---|
| **Red** | the cluster has no nodes, or at least one node is not ready and neither "joining" nor "in maintenance" (see below) |
| **Yellow** | otherwise, if at least one pod is crashing (a container, init containers included, waiting in `CrashLoopBackOff` or currently terminated with a non-zero exit code after at least one restart; only pods in Running/Pending whose `restartPolicy` is not `Never`) – or if a pod has not been able to start for five minutes (it fits on no node, or a container waits with `ImagePullBackOff`, `ErrImagePull`, `ErrImageNeverPull`, `InvalidImageName`, `CreateContainerConfigError`, `CreateContainerError`, `RunContainerError` or – only while the pod has never run – `ContainerCreating`; pods being deleted, finished pods and pods with scheduling gates do not count) – or if a rollout is stuck (a Deployment past its progress deadline `progressDeadlineSeconds`, not paused; a StatefulSet or DaemonSet with `RollingUpdate` without progress on the same revision for 10 minutes, a deliberately staged StatefulSet with `partition` does not count) |
| **Green** | otherwise |

Old terminated pods (Failed/Succeeded) do not count.

**Nodes come and go.** A node that is not ready does not turn red while it is *joining*
(`creationTimestamp` younger than the join grace, default 10 min) or *in maintenance* (cordoned
or autoscaler-tainted, not ready for less than the maintenance grace, default 30 min). The list
shows them grey as "joining · 3 min" or "in maintenance · 3 min"; the header counts "4/5 nodes
· 1 joining · 1 in maintenance". After that the node counts as before: red. An agent
without these fields (state unknown) is read as "not ready". More in
[architecture.md](architecture.md#nodes-come-and-go).

The app adds:

- **Blue** means "platform update in progress": the nodes are restarted or replaced one after
  the other. Overview and detail give the progress ("Updating · 3 of 14"), the detail adds a card
  with the start time and a bar. Blue takes the place of green or yellow; red stays red (the card is
  there then too), stale data stays grey. An older agent reports no update, so the normal light
  stays.
- **Grey** means "no fresh data": no connection, sign-in required, device
  expired, not authorized, unknown status – **never green without fresh data**.
- A pulse is **stale** (grey) if it was received more than 2 × interval + 10 s
  ago (the agent reports its interval; if missing: 30 s, i.e. 70 s; interval
  capped at 300 s). The local receive time counts, not the timestamp in the
  pulse. A receive time more than 5 s in the future (clock set back) also counts as stale.
- **Overall result:** the worst state wins, order red > yellow > grey > blue >
  green; grey without clusters.
- **App update needed / Agent too old** (grey): app and agent carry a protocol
  level (see [operations](deploy.md)). If the agent needs a newer app, the app shows
  "App update needed", a notice at the top of the overview and an "Open in the
  App Store" button (installed from TestFlight: TestFlight). If the agent is too old
  for the app, it shows "Agent too old" – the cluster admin has to update the agent.
  In both cases the app only tries again the next time it is opened or on
  pull-to-refresh (no loop) and writes nothing to the history.

The app watches clusters only in the foreground (`WatchPulse`). On any error it
shows "no connection" at once and reconnects (1 s to 30 s, ±20 %). If the agent
stays silent for longer than 2 × interval + 10 s, the connection counts as lost.
The app watches nothing in the background; only the widgets (state from the relay) and the
notification extension work then.

**Pull to refresh** (overview: all clusters, detail: that cluster) reconnects
grey clusters at once instead of waiting for the backoff; live connections stay.
It also fetches the full agent history (even within the one-minute limit, but
never in parallel with a running fetch). The spinner ends once the reconnected
clusters have a pulse again, after 5 s at the latest.

## Build

Requirements: a Mac with Xcode 27.3 (iOS 27.3 simulator),
[XcodeGen](https://github.com/yonaskolb/XcodeGen) and – for `proto` only –
`protoc` 36.2 (`brew install protobuf`). The app runs on iOS 26 and later on
iPhone (including iPhone Duo) and iPad. On iPad and wide screens the overview, detail and history
sit in a centred column (at most 640 pt); with little height (iPhone in landscape) the light is
small next to the headline (`Support/Layout.swift`). In debug builds
`-KPDemoOrientation portrait|landscape` turns the overview (the simulator runs headless).

All targets from the repository root:

| Command | What it does |
|---|---|
| `make -C apps/ios proto` | Generate Swift code from `proto/` (generators built from the pinned packages into `apps/ios/.tools/`). The result is committed; CI checks that it matches `proto/`. |
| `make -C apps/ios project` | Generate the Xcode project `apps/ios/KubePulse.xcodeproj` from `project.yml` (git-ignored). With `WATCH=NO` without the watch app, see [Apple Watch](#build-with-and-without-the-watch). |
| `make -C apps/ios test` | `KubePulseKit` via `swift test` (without the end-to-end test) and the app tests on the "iPhone 17 Pro" simulator (iOS 27.3; created if missing, ad-hoc signed). |
| `make -C apps/ios test-watch` | Watch app tests on their own watch simulator (newest installed watchOS runtime, name via `WATCH_SIM_NAME`; created if missing). |
| `make -C apps/ios ui-test` | UI tour on the simulator (`KubePulseUITests`): starts the app with demo data (`-KPDemo mixed -KPDemoPush`, for ending the demo `-KPDemo empty`; debug builds only, no network, no keychain) and opens overview, detail, history, app and cluster settings; renames a cluster via the pencil and restores the original name; rotates, ends the demo on a cluster page, checks long history titles and both languages. Android has the same flows (`testdata/uiflows/flows.txt`). Runs as its own CI step. |
| `make -C apps/ios ui-test-duo` | The same tour on the iPhone Duo simulator, plus `FoldTests`: folding and unfolding keeps the open page. Not in CI. |
| `make -C apps/ios check` | `test`, `test-watch`, `ui-test`, the check that only debug builds log, and the check that the device build contains neither the software key nor the demo start (`-KPDemo`). CI also checks that the generated code matches `proto/`. |
| `make -C apps/ios e2e` | End-to-end test on the simulator against docker-lab (only with environment variables, see below). |

The logic without UI lives in the Swift package `apps/ios/KubePulseKit`
(connection, sign-in, keys, traffic light); the UI lives in `apps/ios/KubePulse`. The target
`KubePulseCore` in the same package holds the part without gRPC (widget colours, relay state, keychain) and
also builds for watchOS.

## Install on an iPhone

1. `make -C apps/ios project`, then open `apps/ios/KubePulse.xcodeproj` in Xcode.
2. Pick the `KubePulse` scheme and the connected iPhone, then **Run**. Signing is
   automatic (`CODE_SIGN_STYLE: Automatic`) with the team ID from
   `apps/ios/project.yml` (`DEVELOPMENT_TEAM`). To build with another team, put
   your team ID there and regenerate the project.
3. The first time, enable Developer Mode on the iPhone and trust the developer
   certificate (Settings, General, VPN & Device Management).

CI tests on the simulator and also makes an unsigned device build (check for software keys). Distribution is via the
[App Store](https://apps.apple.com/app/kube-puls/id6844105474); new builds go to TestFlight first.

## Add a cluster: setup link

The operator creates a link with the CLI (no login, no cluster needed):

```sh
kubepulse setup-link --name prod --addr pulse.example.org:9090 \
  --enroll-addr pulse.example.org:9443 \
  --issuer https://sso.example.org/realms/ops --client-id kube-pulse \
  --server-ca server-ca.pem --qr
```

The link `kubepulse://add?…` carries name, pulse address, enrollment address,
issuer, client ID and the SHA-256 fingerprint of the server CA – **no secrets**. After confirmation the app fetches
the CA from the agent and compares it (`--embed-ca` embeds the whole CA instead). `--qr` also prints
it as a QR code in the terminal. On the iPhone: open the link, scan the QR code
in the app ("Scan QR code", Apple's VisionKit scanner; iOS asks for the camera once, a
denial shows a hint with a way to Settings; devices without a scanner and the simulator hide
the button), scan it with the Camera app, or paste the link. A scanned code goes through the
same checks as a pasted link; the app only gets the code's text, no camera images.

The app validates the link strictly (at most 4096 bytes, same rules and test
cases as the CLI) and then shows a **confirmation** with all values and the
SHA-256 fingerprint of the server CA. Compare the fingerprint, e.g. with
`openssl x509 -in server-ca.pem -outform der | shasum -a 256`. Only "Continue to
sign-in" stores anything or makes contact; then the browser sign-in and the
automatic device enrollment follow. A card shows the steps: "Signing in…" →
"Signed in" → "Registering device…" → "Done"; VoiceOver announces each change.
If a step fails, the card shows a clear message with "Try again" and "Cancel".
"Sign in again" in the detail view shows the same steps.

The confirmation shows a clear **warning** if

- the link uses an identity provider that is already configured: your sign-in
  there then goes to a new server, so only confirm links from your own operator;
- enrollment uses a different host than the pulse.

It **blocks** if the same identity provider is already configured with a
different client ID (tokens are per identity provider). A cluster with the same
address and issuer is not added twice. There is no manual entry, because only
the link brings the server CA's fingerprint safely.

## Add a cluster: invitation

If the cluster has no identity provider, the operator invites you with `kubepulse invite <person>`
(guide: [deploy.md](deploy.md#invitations-sign-in-without-oidc)). Open or scan the link or QR code
(`kubepulse://add?v=3&…`) like a setup link. **The link is a one-time secret**, valid 15 minutes by
default; whoever redeems it first is the invited person. It needs an app with invitations (build 11
and later); older builds reject such a link with "This is not a valid kube-pulse setup link."

Flow: confirmation "Access as anna (invitation)" with cluster name, addresses and the server CA
fingerprint (no network traffic yet) → "Redeem invitation" → "Checking server …", "Redeeming
invitation…", "Done". There is **no sign-in window and no token**; the iPhone gets its own
certificate (key in the Secure Enclave). An invitation works only once.

Cluster settings then show "By invitation as anna", the **device ID** (first 8 characters, as in
`kubepulse invite list`) and "Certificate valid until". OIDC clusters show the **certificate serial
number** instead, with which an admin can block exactly that device (`kubepulse device revoke`).

**Renewal:** the certificate lasts 30 days at most (never beyond the end of the enrollment CA). As
long as the app is opened in the foreground, it renews itself once less than 20 days are left (at
most once a day). A device not opened for 30 days shows "Certificate expired – new invitation
needed" and needs a new invitation.

Messages and what to do:

| Message | Meaning | What to do |
|---|---|---|
| "This invitation is not valid: it is unknown, expired or has already been used." | wrong link, too late or already redeemed | get a new invitation from the admin |
| "This invitation is no longer valid. It was probably used up by the interrupted attempt just now. Ask your admin for a new invitation." | the connection broke while redeeming | new invitation |
| "The invitation is fine, but your access has not been granted yet. Ask your admin to grant it, then try the same link again." | valid invitation, no rights granted | ask the admin to grant them; open the same link again |
| While redeeming: "The agent cannot be reached or cannot check the invitation right now. Try again in a moment."; later "No connection" in the list, and in the detail view "The agent cannot be reached right now. The app keeps trying while it is open." | agent or Kubernetes API unreachable; with several replicas also briefly right after redeeming or renewing | wait a moment, the app keeps trying; this is not a revocation |
| "Access revoked – new invitation needed" | the admin removed the device | "Scan new invitation" replaces the entry |
| "This agent cannot redeem invitations (too old or invitations switched off). Ask your admin for help." | agent before v0.5.0 or without `invite.enabled` | ask the admin |
| "Too many attempts. Wait a few minutes, then try again." | rate limit on the enrollment port | wait |

## Security model

- **Secure Enclave device key, one per identity provider (issuer):** EC P-256,
  not exportable, this device only, usable after first unlock, not in backups or
  iCloud. All clusters of the same issuer share that key; each cluster issues its
  **own device certificate** for it (`EnrollDevice`, 30 days). The key is created
  before the first sign-in at the issuer and is never silently replaced; it is
  deleted with the last cluster of its issuer. Invited clusters have no identity provider and therefore
  one key per cluster. Software keys exist only in the
  simulator; CI checks that the device build does not contain that code path.
- **DPoP binding (RFC 9449):** the authorization request carries `dpop_jkt`; code
  exchange, refresh and revocation send a DPoP proof signed with that key, so
  tokens are bound to it (`cnf.jkt`). The agent (`dpop: required`) requires
  `cnf.jkt` to equal the thumbprint of the CSR key at enrollment and of the
  client-certificate key on the pulse API (mTLS). A leaked token is useless
  without the iPhone's key. The app accepts unbound tokens only after explicit
  consent (see Zitadel); a bound session never becomes unbound.
- **Sign-in:** OIDC authorization code with PKCE (S256) and `state` via
  `ASWebAuthenticationSession`; the browser returns via the app's own redirect URI
  `io.github.marcobockelbrink.kubepulse:/oauth/callback`. Every enrollment needs a
  **fresh sign-in** (`prompt=login`, `max_age=0`), as the agent requires (ADR-003).
  Token requests never follow redirects and use an ephemeral session without
  cache or cookies.
- **CA pinning per cluster and TLS 1.3:** the connection to the agent trusts
  **only** the server CA from the setup link (no system CAs, verification never
  disabled), checks the host name against the address and aborts unless TLS 1.3
  was negotiated – before any token is sent. The pulse API uses mTLS with the
  device certificate, enrollment uses server TLS.
- **Name for "Signed in as":** the app requests `profile` and shows
  `preferred_username`, else `email`, else `name` from the ID token (display
  only, unverified). The app does not pass the name on. The ID token goes to
  the agent at device enrollment (only to check the sign-in, not stored). The
  agent writes `preferred_username` from the access token to its audit log, on
  every call and never for decisions; whether the name is in there depends on
  the identity provider. If the identity provider puts no name into the ID
  token, the app shows only the provider. The name appears after the next
  sign-in.
- **Sessions of up to 30 days:** the app requests `offline_access`. The refresh
  token rotates on every use and ends after 30 days at most (earlier when unused,
  14 days in the dev realm). Tokens are per identity provider. From day 20 of the
  certificate lifetime the app asks for a new sign-in; afterwards it shows "sign-in
  required" or "device expired" (grey). If the agent rejects a token, the app
  refreshes it at most twice per 60 s.
- **Storage:** tokens, certificate chains and consents live in the Keychain (this
  device only, after first unlock, not synchronised, shared access group for
  notifications and widgets). The cluster list (nothing secret) lives in Application Support,
  excluded from backups.
- **Face ID lock, on by default:** the overview is locked on cold start and after
  5 minutes or more in the background until Face ID or the device passcode
  confirms (briefly locking the iPhone or switching apps does not ask again; a
  clock moved backwards locks immediately).
  Turning it off in Settings also requires Face ID or the passcode.
- **Fresh install wipes the Keychain:** the Keychain survives deleting the app,
  the cluster list does not. If the list is missing at launch, the app first
  deletes all of its Keychain items (keys, chains, tokens, consents); old items
  are never silently reused.
- **Setup links only after confirmation**, with warnings (see above).
- **Removing** a cluster deletes its chain. For the last cluster of an issuer the
  app also revokes the refresh token at the identity provider (with a DPoP proof)
  and deletes tokens, consent and key.
- **Replaced sessions are revoked:** when a new sign-in replaces an issuer's
  session (another cluster, renewal), the app then revokes the old refresh token;
  likewise a sign-in that was not used (adding failed). This happens only when the
  token belongs to a different session at the identity provider (`sid` in the ID
  token): Keycloak revokes per session, and with browser SSO the old and new
  sign-in often share one.
- **Unreadable cluster list:** if the list cannot be read at launch (e.g. before
  the first unlock), the app blocks adding, renewing and removing and reads it
  again the next time it is opened; the stored list is never overwritten.
- No tokens, certificates or pod names in logs; no analytics or tracking SDKs.

## Identity provider setup

**Keycloak** (>= 26.4): public client `kube-pulse` with PKCE S256, redirect URI
`io.github.marcobockelbrink.kubepulse:/oauth/callback`, `offline_access` as an
optional scope, "Require DPoP bound tokens"; in the realm, refresh token rotation
("Revoke Refresh Token", no reuse), offline session 14 days idle, 30 days at most.
Template: `hack/dev/keycloak/kube-pulse-realm.json`.

**Scopes:** the apps request `openid profile offline_access` (up to 0.6.0
without `profile`). The client must allow all three; in Keycloak `profile` is a
default client scope, in Zitadel only "User Info inside ID Token" puts the name
into the ID token. If the identity provider rejects a scope, the app only says
"The sign-in service rejected the sign-in.": check the client's allowed
scopes first.

**Zitadel:** native app with PKCE, redirect URI as above, enable refresh tokens
and set the refresh token lifetimes accordingly (e.g. 14 days idle, 30 days at
most). Zitadel does not support DPoP yet
([zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)): the
agent needs `dpop: optional` for this issuer ([deploy.md](deploy.md)). For the
first cluster of this issuer the app shows a clear warning ("Tokens not bound to
your device") and continues only after explicit consent; "Cancel" revokes the
token and stores nothing. Consent is per issuer and ends as soon as the issuer
returns a bound token or the last cluster of the issuer is removed. Residual
risk: a leaked token can be replayed there to enroll someone else's device (ADR-003).

## Development setup for the iPhone

Against docker-lab and the dev Keycloak over the home network: see
[deploy.md, "iPhone on the home network"](deploy.md#iphone-on-the-home-network)
(LAN IP as SAN, Keycloak bound to the LAN IP, `forward --address`, setup link as
QR code, dev CA as a profile only for the sign-in page – and clean up afterwards).

### End-to-end test on the simulator

`make -C apps/ios e2e` runs on the simulator against the agent from
`hack/dev/docker-lab.sh` (with `forward`) and the dev Keycloak: alice signs in
freshly (the login form is submitted over HTTP instead of a browser, otherwise
like the app: PKCE, `dpop_jkt`, DPoP on code exchange), enrolls the device and
sees `.live` with a green light; bob is refused at enrollment (PermissionDenied).
The test trusts the dev CA only in its own connections. It runs only when all
variables are set and is skipped with a message otherwise; CI never runs it.

```sh
KUBE_PULSE_E2E_ISSUER=https://host.docker.internal:8443/realms/kube-pulse \
KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
KUBE_PULSE_E2E_SERVER_CA=$HOME/kube-pulse-dev/server-ca.crt \
KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… \
make -C apps/ios e2e
```

Prerequisites: alice is authorized via RBAC (group `keycloak:/kube-pulse-viewers`
bound to `kube-pulse-viewer`, see `deploy/examples/rbac.yaml`), bob is not, and
the cluster is green. Passwords only from the dev Keycloak's git-ignored `.env`,
never in notes or tickets.

### Timing (debug builds only)

Debug builds measure the steps of adding and renewing: `auth.session` (browser
sign-in, including typing), `auth.exchange` (code exchange), `dpop.key`,
`enroll.keyCSR`, `enroll.rpc`, `enroll.saveChain`, `save`. Only the step name and
duration are logged, never tokens, URLs, names or certificates. To read them:
Console.app → choose the iPhone or simulator → filter
`subsystem:io.github.marcobockelbrink.kubepulse category:timing`, and enable
Action → "Include Info Messages" and "Include Debug Messages"; intervals also show
in Instruments (os_signpost). Release builds contain no logger
(`make -C apps/ios check-debug-only-logging`, runs in CI).

## History

<p align="center">
  <img src="../apps/ios/AppStore/screenshots/en-US/03-history.png" alt="History of colour changes" width="200">
</p>

The history shows when each cluster changed colour and what else happened:

- **Agent colour changes** with the reasons (not-ready nodes, crashing pods as
  `namespace/pod (N×)`, stuck pods as `namespace/pod (reason)`, e.g.
  "shop/cart-0 (image cannot be pulled)").
- **Node events:** disappeared, removed (autoscaler/maintenance), joined.
- **App events:** cluster added/removed, device enrolled/renewed, sign-in
  required, not authorized, connection lost/restored (state changes, not every retry).

Where: the "History" button in the overview (all clusters, newest
first); in a cluster's detail the last 5 entries plus "Show all".

How it is built:

- The **agent** keeps colour changes per replica in memory only (at most 200
  entries, 7 days, not persisted); a restart starts empty. The app fetches them
  via `ListEvents` ([security](security-grpc.md)).
- If the agent history starts after the last fetch (all replicas restarted), the
  app adds "Gap in agent history (agent restarted)"; changes in between are
  missing, and "agent history since" moves forward to the restart.
- The **app** merges the replicas' answers by content (same cluster, same
  colours, at most 120 s apart). The earlier entry stays and also names what
  only the other replica saw: at most 60 names (what one event names: 20 nodes,
  20 crashing, 20 stuck pods), further pods as "+N". Merging the same answer
  again changes nothing (nothing is written again). Only names containing `/`
  (`namespace/pod`) count as pods. It never merges across flaps.
- Stored only on this iPhone: per cluster at most 200 agent changes, 100 app
  events and 100 node entries, 7 days, excluded from backup. When a cluster is removed its history is
  deleted except the "Cluster removed" entry, which has no
  name and is kept for 7 days; a fresh install deletes everything.
- Fetched while connected, at most once per minute and only in the foreground;
  after the first fetch only changes since the newest stored one (2 min overlap).
  Pull to refresh fetches the full history.

## Push

- **Unreachable and sleep times:** the switch "Unreachable" (on by default) covers the relay's
  notifications `unreachable`, `not_awake` and `reachable` (no details). While a switch is on for
  a cluster the app reads that cluster's state from the relay (sleep schedule, last report,
  sign-off): at most once a minute in the foreground, at once when the connection is lost and
  when the cluster page opens. It keeps the last answer. A cluster without a connection then
  shows "sleeps until Mon 07:00", "signed off since 14:32", "unreachable since 14:32" or "should
  be awake since 07:00" instead of "No connection"; a sleeping cluster has a calm colour of its
  own, sorts behind the green ones and does not count towards the big light. Sleep times
  (templates "Never", "Evenings and weekends", "Weekends only", "Custom") sit on the cluster
  page below the notifications, apply to all devices and are saved with the phone's time zone.
  The calculation lives in `SleepSchedule` (`KubePulseCore`) and is checked against relay and Android through
  `testdata/push/vectors.json`. An older relay that rejects the new subscription field gets the
  subscription without it; switch and sleep times are then missing for that cluster. After the
  update every cluster with a switch on subscribes once more, now with "Unreachable".
- Delivery via APNs (production only, like the relay). Push only after the user confirms it: while
  adding a cluster with the switch "Notify me when the cluster turns red" (preset from the default)
  and "Continue to sign-in", or later in Settings on the cluster's page (red, yellow, green again,
  unreachable, vulnerabilities, certificates, disappeared nodes, end of support, include details).
  Only then does iOS ask for the permission, and the app fetches the APNs token and registers with the
  relay. If declined, the switches stay off and there is no relay call. If registration fails, the
  choice is stored and retried on the next foreground or cluster-page open (at most 3 attempts, then
  dropped with a notice).
- The agent must have push enabled (`push.enabled=true`); the app fetches relay address, cluster ID
  and keys with `GetPushConfig` and registers the phone (`platform: "ios"`, APNs token, switches),
  signed with `subscribe_key`. Push off → a note that push is switched off at the agent; old agent →
  a note that the agent needs an update.
- The relay sends `aps.alert.loc-key = "push.generic"`, `mutable-content: 1`, `cid`, `st` and
  optional `d`. Notices (`st = notice_new|notice_resolved`) come with `loc-key = "push.notice"` plus
  `k` (kind), `n` (count, a number), `lvl` (highest level) and `d` only for a single finding; the
  collapse ID is `<cluster_id>-<kind>`, so they never replace status notifications (Android: the same
  keys as strings, `n` as text). The **Notification Service Extension** (`NotificationService`, same
  keychain group, no network) fills in the name, the status and, with "Include details", the decrypted
  text (`PushRewrite` in the kit). The text lists the reasons, stuck rollouts last, then the names (on
  yellow rollouts first, on red nodes and pods first, rollouts last): "1 pod crash-looping, 1 rollout
  stuck: shop/web, shop/web-7d4f9-x2k8p". Stuck rollouts trigger no notification of their own; they
  come with the yellow one. Unknown cluster, switch off, invalid data or timeout → generic text.
  Grouped per cluster.
- **Vulnerabilities:** the choice "Off", "Medium and up", "High and up" (default, for new clusters and,
  once and silently, for existing ones with a switch on), "Critical only"; the app sends it to the
  relay as `notice_min` (`{"cve":"high"}`). One notification for a new CVE at or above the level and
  one when it is fixed; with "Include details" it names CVE number, component and fix version,
  otherwise it carries a generic text. More than 3 new ones at once come as one summary with the
  count. If the relay does not know notices (older), the choice is locked with "Your relay does not
  support security notices yet"; the app asks again daily.
- **Certificates:** a choice per cluster, "Off", "All stages (30 days and less)" (default) and "Only 7
  days and less"; the app sends it to the relay as `notice_min` (`{"cert":"d30"}` or
  `{"cert":"d7"}`). One notification for every stage a certificate reaches (30 days, 7 days, 1 day,
  expired; each stage once) and one when it is renewed; with "Include details" it names kind, name and
  expiry date. If the relay does not know certificate notices (older), the choice is locked with "Your
  relay does not support certificate notices yet".
- In the foreground the notification still shows as a banner. Tapping it opens the cluster page (a
  running demo ends).
- Default for new clusters (changeable): red, unreachable, vulnerabilities high and up, certificates
  (all stages), disappeared nodes and end of support on; yellow, green again and details off. Turning
  all switches off or removing the cluster unregisters it at the relay; removing also clears its
  notifications. A new APNs token → all clusters with push are registered again.
- Keys, device ID and token live only in the keychain (this device); a reinstall deletes them.
  Switches, cluster ID and the last state from the relay (not secret) live in UserDefaults.
- Only release builds have push (`aps-environment: production`, `KP_PUSH_ENABLED=YES`); debug builds
  and the demo show neither switches nor a note.
- Simulator: `xcrun simctl push` delivers straight to the notification centre and skips the extension,
  so the text rewrite is checked by tests (`PushRewriteTests`) and on a device.
- App privacy in App Store Connect: [`AppStore/privacy.md`](../apps/ios/AppStore/privacy.md).
- Privacy policy: [website](https://kube-pulse.app/en/privacy/#push-ios).

### Widgets

<p align="center">
  <img src="../apps/ios/AppStore/screenshots/en-US/05-widgets.png" alt="Home screen widgets" width="200">
  <img src="../apps/ios/AppStore/screenshots/en-US/06-lockscreen.png" alt="Lock screen widget without cluster names" width="200">
</p>

- **Content:** the light of the chosen clusters (set per widget; none chosen means all), worst first, with "As of
  14:32". If they do not all fit, it says "+3 more". Sizes: small, medium, large; on the lock screen circular,
  rectangular and inline, on the iPad also small.
- **Source:** the newer of two sources counts: what the app last saw itself, and the relay's colour (`status` in
  `GET …/state/…`). A status notification makes the widgets ask the relay at once. They ask it only for clusters with a
  notification switch on; the others show only what the app saw.
- **Age:** the system reloads widgets at its own discretion (requested every 20 min). A state is valid for one hour
  after the cluster's last report, then it turns grey ("Out of date"); an old green never stays. If a cluster fails
  without a notification arriving, its widget can show the old colour for up to an hour. "Unreachable" appears only if
  the relay said so when it was read. Sleeping clusters look calm.
- **Platform update:** blue, even while the app is closed: the relay's state says `updating`, green and yellow then show
  as blue, red stays red. If the agent or the relay does not send the field (older version), blue shows only if the app
  saw it itself.
- **Privacy:** lock screen widgets never name clusters, only colour and count; this also applies to the small widget on
  the iPad lock screen. Elsewhere (small widget on the home screen and in StandBy, medium, large) names are marked as
  private (`privacySensitive`); whether iOS hides them in StandBy and the Today view on a locked device depends on the
  iPhone's settings. Tapping opens the cluster page (`kubepulse://cluster/<id>`) behind the app lock.
- **Storage:** shared keychain (`WidgetVault`), written by the app and the Notification Service Extension. Rules:
  `WidgetStatus` (`KubePulseCore`). Create the App ID `io.github.marcobockelbrink.kubepulse.Widgets` before the first
  build with widgets. The demo never writes to the widgets.

### TestFlight checklist (push)

1. Add a cluster with a push agent, switch on → iOS asks for permission; allow it.
2. Stop a node → "<name> is red"; with the app in the foreground → the banner shows anyway.
3. Yellow on, crash a pod → "is yellow"; node back, "Green again" on → "is green again".
4. "Include details" on → text with nodes/pods; off → title only.
5. Tap the notification → the cluster page opens.
6. Revoke the permission in iOS Settings → a note on the cluster page.
7. Remove the cluster → no more notifications, old ones disappear.
8. Delete and reinstall the app → no notifications, switches off.

### TestFlight checklist (QR scanner)

1. Fresh install, "Scan QR code" → iOS asks for the camera; allow it → the scanner starts.
2. Scan a setup QR code → confirmation with all values.
3. Scan an unrelated QR code (e.g. a website) → after about 1 s a message that the link is not valid.
4. Deny the camera → a note with "Open Settings"; allow it there and come back → the button is there.
5. Scan a sheet with an unrelated QR code and a setup QR code side by side → the setup QR code wins.
6. With the scanner open, open the app switcher → lock image instead of the camera image.

### TestFlight checklist (invitation)

1. Scan `kubepulse invite anna --qr` (agent with invitations) → confirmation "Access as anna (invitation)" with cluster name, agent and registration address and fingerprint; no network traffic yet.
2. "Redeem invitation" → "Checking server …", "Redeeming invitation…", "Done"; no sign-in window; the cluster is in the overview and turns green.
3. Cluster settings → "By invitation as anna", device ID (8 characters, as in `kubepulse invite list`), "Certificate valid until".
4. Scan the same QR code again → a message that the cluster already exists; on a second device → a message that the invitation is not valid or has already been used.
5. Invitation with `--no-binding` → a message that access has not been granted yet; create the binding, open the same link again → works.
6. `kubepulse invite revoke anna --device <device-id>` → cluster grey, "Access revoked – new invitation needed", in the detail "Scan new invitation" and "Remove cluster"; scan a new invitation → replaces the old entry.
7. Briefly cut the agent off from the Kubernetes API (or restart all replicas) → "No connection", never "Access revoked".
8. Renewal (test agent with a short lifetime, or move the device clock forward, less than 20 days left) → app in the foreground: the expiry in the settings jumps by 30 days, the cluster stays green; `invite list` shows the new expiry date.
9. OIDC cluster → the settings show the serial number; `kubepulse device revoke <serial>` blocks exactly that device.
10. Switch on push for the invited cluster → notifications arrive as with OIDC.
11. Do not open the device for longer than the certificate lifetime (test agent with a short lifetime, or move the device clock forward) → "Certificate expired – new invitation needed", "Scan new invitation" replaces the entry.

## Apple Watch

Status: part of the iPhone app from 1.6. Checked on a real watch through TestFlight (25 Dec 2026): transfer from the iPhone, loading
when opened, "Show on iPhone" and the symbol on the watch face. What is still open is listed below.
Design (German): [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

- **Watch app:** the selected clusters, worst first, with the time of the state. A cluster's page shows colour, time and at most
  five problems, then "+N more". If the problems are more than 60 s older than the colour, they carry their own time
  ("8 problems, seen at 12:31 AM"). Without known details: "Red. Details on your iPhone".
- **Watch face:** the symbol of the worst colour and the number of red and yellow clusters, never names. It does not update
  immediately because watchOS limits this. The notification is the fastest way.
- **Empty watch:** if nothing ever arrived from the iPhone it says "Open Kube Pulse on your iPhone". If the iPhone sends no
  clusters (all deselected) it says "No clusters selected for the watch. Choose them on your iPhone in Settings → Watch."
- **"Watch" page** (settings on the iPhone): only with a paired watch, outside the demo, and only if the iPhone app was built with
  the watch app. All clusters are selected at first, including ones added later; each can be deselected. For clusters without
  notifications the watch only knows the iPhone's last reading. The page changes no notification switches.
- **Show on iPhone:** the iPhone posts the notification "View prod-1"; tapping it opens the page behind the app lock. The watch then
  says "Notification sent" and names no place, because iOS may forward it to the watch while the iPhone is locked. If notifications are
  not allowed the watch says so; the app never asks for permission here. The notification disappears when the cluster is removed
  or the demo ends. Handoff carries only the cluster's local ID.
- **Source:** like the widgets, the iPhone and the relay, whichever is newer. The watch asks the relay itself, with its own read key and
  at most once a minute per cluster. After `401` it pauses for an hour, after `429` for as long as `Retry-After` says (at least 60 s,
  at most one hour, 10 min if not given). It has no push subscription of its own.
- **Demo:** the watch app shows the samples marked "Demo", the watch face never does. When the iPhone app goes to the background during
  the demo, the watch gets the real clusters, so that a real red is not hidden.
- **Security:** the watch gets name, colour, short problem texts and, for clusters with notifications, the relay address, IDs and a
  derived read key; never `subscribe_key`, `detail_key`, certificates or tokens. The read key cannot be revoked on its own
  ([relay.md](relay.md)).
- **Storage:** keychain only (this device): account `watch.link` on the iPhone, group `….watch.shared` on the watch. Both are wiped after
  a reinstall. The watch deletes removed and deselected clusters with the next payload. The watch face's account can keep ID,
  colour, sleep schedule, times and a hash of the access until the face loads the next time; if it is no longer set up, until no cluster is left.
  It never holds names, problem texts or keys.

### Build with and without the watch

- watchOS 26 or later. The watch targets are in `apps/ios/watch.yml` and included by default; CI tests them.
- The App IDs `io.github.marcobockelbrink.kubepulse.watchkitapp` and
  `io.github.marcobockelbrink.kubepulse.watchkitapp.widgets` with their profiles have existed since 25 December 2026.
- **Whether there is a watch app is stated in the Info.plist** (`KPWatchApp`, `YES` only from `watch.yml`). Looking inside the package is
  not enough: TestFlight and the App Store deliver the watch app separately to the watch, so the iPhone has no `Watch` folder.
- **Build the iPhone app without the watch app (for experiments only; releasing it would take the watch app away from users):** `make -C apps/ios project WATCH=NO`, then archive as usual. The iPhone app
  then has no `Watch` folder, does not need the two App IDs, shows no "Watch" page and sends nothing to a watch. Check with
  `make -C apps/ios check-no-software-key WATCH=NO`. Run `make -C apps/ios project` afterwards, otherwise the watch app stays out
  of the project.

### Open, needs real devices

1. Can notifications on the watch be held back per kind? So far only the switch for the whole app in Apple's Watch app.
2. Does "View prod-1" appear on the iPhone or on the watch, and what does a tap do there?
3. How often does the watch face really reload?
4. Does the decrypted text of a notification reach the watch, or only the general one?
5. Does Handoff work, and how does the face look with real tinting and the always-on display?

### TestFlight checklist (watch)

1. Crash a pod → cluster yellow, the problem is on the watch; the face follows.
2. Replay a platform update → blue, with progress if the iPhone app saw it.
3. iPhone in flight mode → the watch fetches the colour itself; "Show on iPhone" says "iPhone not reachable".
4. Relay access gone (new push keys) → only the iPhone's reading counts, grey after an hour.
5. "Show on iPhone" with the iPhone locked and the app lock on → notification; a tap leads to the lock first, then to the page.
6. Deselect a cluster → gone from the watch; deselect all → hint about the selection.
7. Open the demo, send the iPhone app to the background → the watch shows the real clusters again.

## Feedback

Settings → "Send feedback": text (required, at most 4000 characters), an email for follow-up
questions (optional) and up to 3 images from the photo library (`PhotosPicker`, no photo
permission needed). The app shrinks each image to at most 2000 px on its longest side and
re-encodes it as JPEG without metadata (`Support/FeedbackImages.swift`). It adds the app and
iOS version and a random installation ID (only for the rate limit), no cluster data.

The target is the relay server at `https://api.kube-puls.bockelbrink.net`
(`RelayLinks.base`, server: [relay.md](relay.md)). The app only contacts it when
sending. Without internet it shows "Not possible without internet – write to
app@bockelbrink.net" and keeps text, email and images. Simulator preview:
`-KPDemo green -KPDemoSettings feedback`.

Privacy details for App Store Connect: [`AppStore/privacy.md`](../apps/ios/AppStore/privacy.md).

## Known limits

- **Nodes come and go:** an agent restart forgets what vanished meanwhile; with a single
  replica a loss is missed if the agent ran on the lost host. A node created and deleted between
  two observations stays invisible. If both replicas fetch the settings in the same second, the
  second asks once more right away, failing that at its next report (the relay accepts each
  signature once). The history
  shows node entries for at most half (100 of 200).
- **Apple Watch:** the watch face does not update immediately, notification kinds cannot be chosen there, and
  Handoff has not been tested on a real watch yet.
- No background refresh of the app (only notifications and widgets).
- No manual entry, setup link only.
- No "reset device": a new key means removing all clusters of the issuer and adding them again.
- No dedicated iPad layout (a centred column instead of two columns), no Mac app.
