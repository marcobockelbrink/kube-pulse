# Android app

**English** · [Deutsch](app-android.de.md)

The app shows on an Android phone at a glance whether all configured clusters are
green. It is read-only monitoring: it never changes anything in a cluster, and the
agent only has read access (ADR-001). Code: [`apps/android/`](../apps/android/);
decision for native apps: [ADR-004](adr/004-native-apps.md). Traffic-light rules, setup
link and security model follow the iOS app ([docs/app-ios.md](app-ios.md)); this page
covers only what is specific to Android.

## What the app shows

<p align="center">
  <img src="../apps/android/play/screenshots/en-US/02-uebersicht.png" alt="Overview" width="200">
  <img src="../apps/android/play/screenshots/en-US/03-detail-staging.png" alt="Cluster detail" width="200">
  <img src="../apps/android/play/screenshots/en-US/05-einstellungen.png" alt="Settings" width="200">
</p>

- **Overview:** a large circle with the worst state across all clusters, below it one row
  per cluster; tap for details.
- **Detail:** nodes and pods with their state, nodes that are not ready, node notices
  ("memory pressure", "disk pressure", "PID pressure", "cordoned"; several on one node are
  joined with a comma: "memory pressure, disk pressure"; they never change the light), and
  problem pods grouped by namespace (the namespace with the most first): "crashing" with
  reason, exit code and restarts, "stuck" with a plain-language reason and the clock time
  ("since 12:31 PM", on another day with the date: "since Dec 12, 12:31 PM", in another year
  with the year: "since Dec 12, 2025, 12:31 PM"; in the device's time zone and 12/24-hour
  format). A time in the future (agent clock ahead) is shown like any other. Without a reason
  it just says "stuck". Tapping a row shows container and image, for crashing pods also the
  time of the last crash; expanded rows stay expanded when the device is rotated. When both
  kinds occur, the reason below the name and the overview name both: "25 pods crashing, 2 pods
  stuck"; the header tile shows the sum ("with problems"). If an agent sends a list but a
  smaller number, the app counts the listed pods. A node notice of a kind the app does not know
  is neither shown nor counted. Below that: last pulse, signed in as, device valid until, "Sign
  in again", "Remove cluster". Agents that do not send these details yet show name and restarts
  only.
- **Rollouts** (in the detail, only when one is stuck), worded as on iOS
  ([docs/app-ios.md](app-ios.md#what-the-app-shows)): Deployments, StatefulSets and DaemonSets
  whose rollout does not finish, longest stuck first (at most 20, the rest as "+N more"), per
  entry name, kind and reason, below it namespace and since when: "Rollout of web is stuck: new
  pods do not become ready (0 of 3)", "… new pods crash (4 restarts)" or "… progress deadline
  exceeded"; unknown reasons as "Rollout of web is stuck". A crashing pod of a stuck rollout
  carries "part of rollout web". Yellow names the rollouts in the header and the overview
  ("Yellow · 1 rollout stuck", "2 pods crashing, 1 rollout stuck"); the "with problems" tile
  counts pods only. Agents without these fields or without read access to `apps` (older chart):
  no section.
- **Resource usage** (in the detail, above the problem lists): three gauges for the whole
  cluster – CPU, RAM, pods. The big number is the usage in percent of capacity ("used"), with
  "requested N%" below; for pods the slots in use ("used", below it e.g. "212 / 550"). If the
  cluster reports no usage (no metrics server, or switched off in the agent), the gauge shows the
  requested share with "requested" and "no metrics". Green below 80%, yellow from 80%, red from
  90%; the number is always shown. Without capacity it says "–". Below the problem lists follows
  "Usage per node": a CPU and a RAM bar per node (at most 20 nodes, most loaded first; if there
  are more, it says e.g. "The 20 most loaded of 37 nodes" below). TalkBack reads each gauge and
  each node row as one announcement, for gauges with the absolute values ("4.2 of 8 cores",
  "12.4 of 32 GiB"). Usage never changes the light; with older agents the section is missing. At
  large font sizes the number in a gauge grows only as far as it fits inside the arc (at most a
  fifth of the gauge's width); the lines below wrap.
- **Untrusted data:** everything the agent sends is untrusted. Names, reasons, images and the
  agent version are cleaned: control and format characters (bidi, zero-width, tag characters),
  lone surrogates, private-use and unassigned code points become a space, whitespace of any kind
  is collapsed, and lengths are capped (names 253, reasons 64, images 253, version 64
  characters). If nothing is left of a name, "–" is shown. Counts (pods, nodes, restarts) are
  accepted only between 0 and 1,000,000, lists up to 20 entries. Times before
  1970-01-01T00:00:01Z or after the year 9999 count as unknown; the row then shows no "since …".
- **Cluster** (in the detail, above the vulnerabilities): Kubernetes version with "New patch" and "Supported until …", node
  versions and operating systems, as on iOS ([docs/app-ios.md](app-ios.md#what-the-app-shows)).
- **Vulnerabilities** (in the detail): the CVEs in the Kubernetes core the agent found for the
  cluster's versions, as on iOS ([docs/app-ios.md](app-ios.md#what-the-app-shows)): CVE number,
  level, component, affected versions, fix, "Details" link (`https` only), at most 50 and "+N
  more", above it "As of …" (older than 24 h in yellow), otherwise a hint ("The CVE list is still
  loading", "The CVE check needs notifications to be set up", "The agent does not know the CVE
  check yet"). In the overview a shield with the count. They never change the light.
- **Certificates** (in the detail): the expiry dates of the core certificates, shortest remaining
  time first, as on iOS ([docs/app-ios.md](app-ios.md#what-the-app-shows)): kind, name, subject,
  "expires in 5 days" (yellow from 30, red from 7 days and when expired), "checked …" and "last
  read …", plus the kubelet hints ("Kubelet certificates not reachable – set
  networkPolicy.nodeCIDRs", "N kubelets not reachable", "Kubelet check switched off in the
  chart", see [deploy.md](deploy.md#expiring-core-certificates)). In the overview an icon with a
  count as soon as one certificate expires within 30 days. They never change the light.
- **Settings** (gear): app lock; clusters with a page each (name with a pencil to rename and
  "Restore original name", access, certificate expiry, agent version with a hint when the agent
  is older than the app, nodes, notifications, sleep times, remove); defaults for new clusters;
  demo; about (read-only, privacy, legal notice, source code).
- **Notifications** per cluster: red, yellow, green again, unreachable, vulnerabilities (off /
  medium and up / high and up / critical only), certificates (off / all stages / only 7 days and
  less), disappeared nodes, end of support, include details (see [Push](#push)).
- **Demo** without a cluster: "Try the demo" on the welcome screen. Three made-up clusters whose
  state changes about every 75 s; the banner "Demo · made-up data" with "Exit" stays visible. The
  demo connects to nothing and never mixes with real clusters.
- Phone portrait and landscape, tablet: with little height (phone in landscape) the light is small
  next to the headline; on wide screens overview, detail and history sit in a centred column (at
  most 640 dp, `ui/Layout.kt`, as on iOS). The cluster name takes precedence in the list; the
  reason on the right is shortened first.
- German and English by system language, light and dark by system setting.
- Traffic-light rules (red/yellow/green/grey, "never green without fresh data") as on iOS:
  [docs/app-ios.md#traffic-light-rules](app-ios.md#traffic-light-rules). The app watches the
  clusters only in the foreground.
- **Platform update (blue):** while the nodes are restarted or replaced one after the other, the
  cluster is blue and shows the progress ("Updating · 3 of 14"), in the detail a card with the start
  time and a bar. Blue takes the place of green or yellow, red always wins. An older agent reports no
  update, so the normal light stays.
- **End of support** (switch per cluster, default on; silent migration for clusters with notifications): notifies 60 and
  14 days before support for the Kubernetes version ends, and the day after; never for provider versions (GKE, EKS,
  k3s …), never "resolved". Version and date only with "include details"; the phone counts the days. If the relay lacks the
  kind, only this switch is locked and retried silently once a day. Texts as in
  [app-ios.md](app-ios.md).
- **Nodes come and go:** joining and cordoned nodes show grey as "joining" or "in maintenance" in
  the detail, the header counts "4/5 nodes · 1 joining · 1 in maintenance"; they do not turn red
  while the join grace (default 10 min) or the maintenance grace (30 min) runs (rule:
  [app-ios.md](app-ios.md#traffic-light-rules)). A state of 0 (older agent) counts as "not ready". Per cluster
  the **Disappeared nodes** switch (off / on, default on; silent migration for existing clusters; if
  the relay lacks the kind, fallback end of support, node, certificate, CVE, with a daily retry). The notification
  names the node only with "include details" and is never a "resolved". In the cluster settings
  the **Nodes** section sets the join grace (2 to 60 min, step 1) and the maintenance grace (5 to
  240 min, step 5) through `GetClusterSettings`/`SetClusterSettings`: changeable only with an
  OIDC sign-in, invitation devices see them locked; without push they hold only until the agent
  restarts. At most 10 changes per minute and replica.

Not yet in the Android app (comes with updates during the test): feedback. Node events
("disappeared", "removed", "joined") are in the [history](#history). Further limits of this
feature (agent restart, single replica, simultaneous settings fetch):
[app-ios.md](app-ios.md#known-limits).

## Build and test

Requirements: JDK 17, Android SDK with platform 36 (`ANDROID_HOME` or
`apps/android/local.properties` with `sdk.dir=…`). Gradle comes with the wrapper. The app runs on
Android 10 (API 29) and later.

| Command (from the repository root) | What it does |
|---|---|
| `make -C apps/android test` | Unit tests: `:core:test` (plain Kotlin, shared vectors from `testdata/`), `:shared:testDebugUnitTest` (storage), `:app:testDebugUnitTest` and `:wear:testDebugUnitTest` (Robolectric) |
| `make -C apps/android check` | Everything the CI job `android-check` checks: tests, lint, manifest permission check, debug APKs, release bundles of phone and watch |
| `make -C apps/android ui-test` | UI flows with the real app and invented data on an emulator that Gradle manages; the same flows as on the iPhone (`testdata/uiflows/flows.txt`). CI job `ui-flows` |
| `make -C apps/android bundle` | Release bundle `apps/android/app/build/outputs/bundle/release/app-release.aab` |
| `make -C apps/android bundle-wear` | Release bundle of the watch app `apps/android/wear/build/outputs/bundle/release/wear-release.aab` |

**Instrumented tests** (emulator or device, not in CI): Keystore keys, TLS 1.3 with a client
certificate, gRPC, encrypted storage.

```sh
cd apps/android
ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest \
  -Pandroid.testInstrumentationRunnerArguments.notPackage=io.github.marcobockelbrink.kubepulse.ui
```

`PushProbeTest` runs only with its own arguments against a local relay (see
[apps/android/README.md](../apps/android/README.md)); `R8SmokeTest` checks the minified release
build (`-Pkp.r8Smoke`).

### Firebase (push) when building

`google-services.json` is **never** in the repository. The build reads it from
`$KP_GOOGLE_SERVICES_JSON`, otherwise from `~/.config/kube-puls/google-services.json`. Without it
(CI) the app builds without push (`BuildConfig.PUSH_ENABLED = false`); if
`KP_GOOGLE_SERVICES_JSON` points to a missing file, the build fails.

### Release signing (Play upload key)

Play App Signing manages the app key; locally there is only the **upload key**. It lives outside
the repository, its password only in the macOS keychain:

- Keystore: `~/.config/kube-puls/upload-keystore.p12` (PKCS12, RSA 4096, alias `upload`), another
  location via `KP_UPLOAD_KEYSTORE`.
- Password: keychain item `kube-puls-upload-key`, account `upload`.

```sh
export KP_UPLOAD_KEY_PASSWORD="$(security find-generic-password -s kube-puls-upload-key -a upload -w)"
make -C apps/android bundle
jarsigner -verify apps/android/app/build/outputs/bundle/release/app-release.aab   # "jar verified."
unset KP_UPLOAD_KEY_PASSWORD
```

Without `KP_UPLOAD_KEY_PASSWORD` the bundle stays unsigned (this is how CI builds). If the password
or `KP_UPLOAD_KEYSTORE` is set but the keystore is missing, the build fails instead of silently
producing an unsigned bundle. If the upload key is lost, it can be reset in the Play Console; the
app key at Google stays.

## Install

- **Closed test on Google Play:** join the Google group
  [kube-puls-tester](https://groups.google.com/g/kube-puls-tester), then install via the invite
  link (see the website, section "Android beta").
- **Development:** `make -C apps/android check`, then
  `adb install -r apps/android/app/build/outputs/apk/debug/app-debug.apk`.

## Add a cluster

<p align="center">
  <img src="../apps/android/play/screenshots/en-US/06-hinzufuegen.png" alt="Add a cluster" width="200">
</p>

As on iOS: open the setup link `kubepulse://add?…`, scan the QR code in the app ("Scan QR code"
uses the Google Play services code scanner, without the camera permission) or paste the link. The
app shows all values and the SHA-256 fingerprint of the server CA; only "Continue to sign-in" makes
contact. You sign in in the browser (Custom Tab, PKCE, `prompt=login`), then the phone enrolls with
its own certificate. The app requests the scopes `openid profile offline_access`; `profile` provides
the name for "Signed in as" (as on iOS; the client must allow all three, see "Scopes" in
[app-ios.md](app-ios.md#identity-provider-setup)). Creating a link and warnings:
[docs/app-ios.md#add-a-cluster-setup-link](app-ios.md#add-a-cluster-setup-link).

By invitation (v3 link from `kubepulse invite`) as on iOS: confirmation "Access as <person>
(invitation)" without network traffic, then "Redeem invitation" (check the server, redeem the
one-time code), no sign-in window and no token. The device renews its certificate itself in the
foreground once less than 20 days are left. One key per cluster in two Keystore slots
(`kp.invite.<id>.a|b`); the stored chain record says which one is valid, and switching is a single
write. Test steps on the device:
[docs/app-ios.md#testflight-checklist-invitation](app-ios.md#testflight-checklist-invitation) (the
same, with "Scan QR code" instead of the Camera app). Operator side:
[deploy.md](deploy.md#invitations-sign-in-without-oidc).

After redeeming, the cluster settings show "By invitation as <person>", the device ID (first 8
characters, as in `kubepulse invite list`) and the certificate's expiry date; OIDC clusters show the
certificate serial number instead (for `kubepulse device revoke`). Renewal runs only while the app
is open: a device not opened for 30 days needs a new invitation ("Certificate expired – new
invitation needed"). Messages (same strings as iOS) and what to do:

| Message | Meaning and what to do |
|---|---|
| "This invitation is not valid: it is unknown, expired or has already been used." | wrong link, too late or already redeemed: get a new invitation from the admin |
| "This invitation is no longer valid. It was probably used up by the interrupted attempt just now. Ask your admin for a new invitation." | the connection broke while redeeming: get a new invitation |
| "The invitation is fine, but your access has not been granted yet. Ask your admin to grant it, then try the same link again." | no rights granted yet: the admin has to grant them, then open the same link again |
| "The agent cannot be reached or cannot check the invitation right now. Try again in a moment." | while redeeming: agent or Kubernetes API unreachable; no revocation, try again |
| "No connection" in the list (detail view: "The agent cannot be reached right now. The app keeps trying while it is open.") | not a revocation: agent or Kubernetes API unreachable, with two replicas also briefly right after redeeming or renewing; the app keeps trying |
| "Access revoked – new invitation needed" | the admin removed the device; "Scan new invitation" replaces the old entry |
| "This agent cannot redeem invitations (too old or invitations switched off). Ask your admin for help." | agent before v0.5.0 or without `invite.enabled`: ask the admin |
| "Too many attempts. Wait a few minutes, then try again." | rate limit on the enrollment port: wait |

## Security model

As strict as iOS ([docs/app-ios.md#security-model](app-ios.md#security-model)):

- **Device key:** one P-256 key per identity provider in the Android Keystore, StrongBox if present,
  otherwise TEE; never exportable, never a software key. Without secure hardware the app shows a
  clear message instead of falling back. The same key binds the tokens (DPoP), signs the CSR and
  serves as the mTLS client key.
- **Connection:** gRPC over TLS 1.3, trusting only the server CA from the setup link, host name
  check, client certificate from the Keystore.
- **Network security config** (`res/xml/network_security_config.xml`): no cleartext, and for
  everything with default trust (identity provider, push relay, Firebase) only the system anchors, no
  user CAs. The connection to the agent checks its server CA itself (own TrustManager with exactly
  the CA from the link); the file does not change that.
- **Storage:** cluster list, tokens, certificate chains and push keys in one file, encrypted with an
  AES-GCM key from the Keystore, in the no-backup directory; `allowBackup=false`, data extraction
  excluded. After a reinstall the app deletes old Keystore keys.
- **App lock:** on as soon as the device has a screen lock; asks when the app is opened and after 5
  minutes or more in the background (biometrics or screen lock). The app preview in the task
  switcher is covered.
- **Permissions:** only `INTERNET`, `POST_NOTIFICATIONS` (only after push has been confirmed for a
  cluster) and the normal permissions of biometrics and FCM; the build checks the merged manifest
  against an allow-list.
- **Logs** only in debug builds, never tokens, keys or cluster names.

## History

Same as on iOS: the same entries, rules and limits, described in the
[iOS app's history](app-ios.md#history). Both apps test merging against the same cases in
[`testdata/eventlog/`](../testdata/eventlog/).

- **Content:** agent colour changes with reasons, node events (disappeared, removed by the
  autoscaler or after maintenance, removed, joined), app events (cluster added/removed, device
  enrolled/renewed, sign-in required, not authorized, connection lost/restored) and the markers
  "Agent history since", "Gap in agent history" and "Older entries no longer available".
- **Where:** the "History" button in the overview (all clusters, by day, newest
  first); in a cluster's detail the last 5 entries plus "Show all". TalkBack
  reads each row as one item.
- **Fetching:** `ListEvents` with node events, at most once per minute and only in the
  foreground. The first fetch after each opening fetches everything, later ones only from the
  newest stored change (2 min overlap). Pull to refresh fetches everything. Errors stay silent.
  Invitation devices ask without a token.
- **Storage:** only on this phone, encrypted with a Keystore key (`files/event_log.bin`),
  excluded from backup and device transfer. Per cluster at most 200 colour changes, 100 app
  events and 100 node entries, 7 days. If the file is corrupt or the key is gone, the history
  starts empty; if the Keystore is only unavailable for a moment, the file is left untouched. "Reset storage" also clears the history
  (like a fresh install).
- **Removing:** the cluster's history is deleted except "Cluster removed"
  (no name, 7 days). Anything left behind is cleaned up at the next start or opening.
- **Demo:** shows its own sample history and leaves the real one untouched.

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
  The calculation lives in `SleepSchedule` (`:core`) and is checked against relay and iOS through
  `testdata/push/vectors.json`. An older relay that rejects the new subscription field gets the
  subscription without it; switch and sleep times are then missing for that cluster. After the
  update every cluster with a switch on subscribes once more, now with "Unreachable".
- Delivery via Firebase Cloud Messaging (`firebase-messaging` only; analytics and advertising ID are
  off in the manifest). Push only after the user confirms it: while adding a cluster with the switch
  "Notify me when the cluster turns red" (preset from the default; on = the whole default set, or the
  factory default if that is all off) and "Continue to sign-in", or later with a switch on the
  cluster page. Only then does the app ask for the permission (Android 13 and later), fetch the FCM
  token and register with the relay; before that it talks neither to Google Firebase nor to the
  relay (the QR scanner is a Google Play services module). Switch off: no push, no FCM, no relay. If
  `GetPushConfig` fails while adding, the choice is stored and retried on the next foreground or
  cluster-page open (without an FCM token, e.g. without Play services, at most 3 attempts, then
  dropped with a notice). In the demo and in builds without push the switch is missing.
- The cluster's agent must have push enabled (`push.enabled=true`, `push.secretName`). The app
  fetches relay address, cluster ID and keys with `GetPushConfig` and registers the phone with the
  relay (`platform: "android"`, FCM token, switches), signed with `subscribe_key`.
- The relay sends data-only messages (`cid`, `st`, optional `d`; for notices
  `st = notice_new|notice_resolved`, also `k` = kind, `n` = count as text, `lvl` = highest level, `d`
  only for a single finding). The collapse key is `<cid>`, or `<cid>-<kind>` for notices; the phone
  shows notices under the tag `<cid>-<kind>` too, so they never replace a status notification. The
  phone fills in the cluster name from its own storage and decrypts the details; neither Google nor
  the relay sees names or plain text. The phone drops messages for removed clusters or switches that
  are off; if a cluster cannot be matched, it shows "A cluster changed its status". The decrypted
  details list the reasons, stuck rollouts last, then the names (on yellow rollouts first, on red
  nodes and pods first, rollouts last): "1 pod crash-looping, 1 rollout stuck: shop/web,
  shop/web-7d4f9-x2k8p", as on iOS. Stuck rollouts trigger no notification of their own; they come
  with the yellow one.
- **Vulnerabilities:** the choice ("High and up" by default, for new clusters and, once and silently,
  for existing ones with a switch on) goes to the relay as `notice_min`. One notification for a new
  CVE at or above the level and one when it is fixed; with "Include details" with CVE number,
  component and fix version, otherwise count and highest level. Threshold off: the phone drops
  notices. If the relay does not know notices yet, the choice is locked ("Your relay does not support
  security notices yet"). Removing a cluster also clears its notice notifications.
- **Certificates:** a choice per cluster, "Off", "All stages (30 days and less)" (default), "Only 7
  days and less"; it goes to the relay as `notice_min` (`{"cert":"d30"}` or `{"cert":"d7"}`). One
  notification for every stage reached (30 days, 7 days, 1 day, expired) and one when the certificate
  is renewed; with "Include details" with kind, name and expiry date. If the relay does not know
  certificate notices, the choice is locked ("Your relay does not support certificate notices yet").
- Default for new clusters (changeable): red, unreachable, vulnerabilities high and up, certificates
  (all stages), disappeared nodes and end of support on; yellow, green again and details off. It
  presets the switch while adding a cluster. Turning all switches off or removing the cluster
  unregisters it at the relay; removing also clears the cluster's notification. A new FCM token → all
  clusters with push are registered again.
- Relay: [docs/relay.md](relay.md). Privacy:
  [website, section Notifications](https://kube-pulse.app/en/privacy/#push).

## Widgets

<p align="center">
  <img src="../apps/android/play/screenshots/en-US/07-widgets.png" alt="Home screen widgets" width="200">
</p>

- **Content:** the light of the chosen clusters (set per widget; none chosen means all), worst first, with "As of
  14:32". If they do not all fit, it says "+3 more". Two widgets: "Cluster status" (list, resizable) and "Traffic light
  without names".
- **Source:** the newer of two sources counts: what the app last saw itself, and the relay's colour (`status` in
  `GET …/state/…`). A status notification makes the widgets ask the relay at once. They ask it only for clusters with a
  notification switch on; the others show only what the app saw.
- **Age:** Android reloads widgets every 30 min; an inexact alarm turns them grey, up to 10 min after expiry. A state is
  valid for one hour after the cluster's last report, then it turns grey ("Out of date"); an old green never stays. If a
  cluster fails without a notification arriving, its widget can show the old colour for up to 70 min. "Unreachable"
  appears only if the relay said so when it was read. Sleeping clusters look calm.
- **Platform update:** blue, even while the app is closed: the relay's state says `updating`, green and yellow then show
  as blue, red stays red. If the agent or the relay does not send the field (older version), blue shows only if the app
  saw it itself.
- **Privacy:** "Cluster status" names clusters and is excluded from the lock screen (`not_keyguard`, Android 16 and
  later); only the widget without names is available there. Tapping opens the cluster page behind the app lock.
- **Storage:** colours, times, sleep times and the selection in SharedPreferences `kp.widgets`, names and keys only in the
  encrypted store. Rules: `core/widget/WidgetStatus.kt`. Built without Glance and WorkManager, so no new permissions are
  needed. The demo never writes to the widgets.

## Watch (Wear OS)

<p align="center">
  <img src="../apps/android/play/screenshots/wear/en-US/01-cluster.png" alt="Cluster list on the watch" width="160">
  <img src="../apps/android/play/screenshots/wear/en-US/02-staging.png" alt="Faults of one cluster" width="160">
  <img src="../apps/android/play/screenshots/wear/en-US/03-zifferblatt.png" alt="Watch face complication" width="160">
</p>

Status: the phone side and the watch app are built, the watch app is in closed testing. It has only been checked on the emulator and
without a paired phone; the transfer between two devices, "Show on phone" and the watch face on a real watch are unverified. Without the
watch app nothing of this is visible on the phone. Design: [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

**On the phone**

- **"Watch" page** (settings): only with a watch that has our watch app, and outside the demo. All clusters are selected at first,
  including ones added later; each can be deselected. For clusters without notifications the watch only knows the phone's last status.
- **Notifications:** the watch shows those of the phone. With the watch app, only status (red, yellow, resolved, unreachable) reaches the
  watch at first; vulnerabilities, certificates, nodes and end of support can be added. Without the watch app nothing changes.
- **What the watch gets:** name, colour with time, at most five short faults and, where a notification switch is on, relay address, identifiers and
  a derived read key; never `subscribe_key`, `detail_key`, certificates or tokens. The read key cannot be revoked on its own ([relay.md](relay.md)).
- **When:** on every change while the app runs, otherwise at most every 5 min and when it goes to the background. While the app sleeps, every
  status notification for a selected cluster sends one packet, even unchanged: the watch then asks the relay itself (at most once a minute). If the relay,
  when asked by the phone, names the same colour as the notification, the packet already carries it; the reason only with "Include details".
- **Transfer:** Data Layer of Play services, phone to watch `/kp/state`, watch to phone `/kp/ack` and `/kp/need`. Once every watch has
  confirmed, the app deletes the packet there. Without Play services or Wear support everything stays silent.
- **Storage:** `watch_link.bin`, encrypted (keystore `kp.watch`), with what was last sent; it is emptied when the watch app is gone. The
  selection is in SharedPreferences `kp.settings`.
- **Link** `kubepulse://cluster/<uuid>`: opens the page of a known cluster behind the app lock, otherwise nothing happens.

**On the watch** (module `apps/android/wear`, Wear OS 3 and later)

- **Watch app:** a list of the selected clusters with symbol, colour and number of faults. A cluster's page shows colour, time of the status,
  at most five short faults ("+N more" for the rest), the progress during a platform update and the button "Show on phone". Setup happens on
  the phone only; without a packet from the phone it says "Open Kube Pulse on your phone", and "Update Kube Pulse on your phone" when a phone is
  connected but none has a version of the app that talks to the watch. The watch app has no Firebase, shows no
  notifications of its own and needs only the `INTERNET` permission.
- **Colour from the relay:** for clusters with notifications the watch asks the relay itself (`GET /v1/clusters/{cluster_id}/state/{device_id}`
  with the read key), also without the phone nearby: while the app is open, when the watch face reloads and after every packet from the phone (so also after every
  status notification, with the watch app closed), at most once per cluster and minute; 1 h pause after a `401`, 10 min after a `429`. So that
  a new colour does not get stuck in that pause, the phone's packet already carries it after a notification. Otherwise the phone's last reading counts. The widget rules apply: a status is valid for one hour, then it turns grey.
- **Fault texts:** only for red or yellow, only for the colour the phone sent them with, and for one hour at most. If the relay reports
  green or blue after that, they disappear. Otherwise it says "Details on your phone".
- **Watch face** (complication; short text, long text, small image, icon): the symbol of the worst state and the number of clusters with a
  problem (red or yellow), otherwise a short word ("ok", "Update", "old", "offline", "asleep"). Never names. The symbol is only coloured
  where the watch face allows colours; the preinstalled watch faces in the emulator draw it in one colour. A tap opens the watch app.
- **The watch face does not update instantly:** the system asks again about every 20 min, and the app asks for a reload when something else
  would be shown after a packet or an answer from the relay. While the watch face has nothing to show yet, the watch asks the phone at most
  once an hour. Wear OS limits this; how often it really reloads only a real watch can show. An old status turns grey even without a
  reload. The notification is the fastest way.
- **Demo:** while the demo runs on the phone and the app is in the foreground there, the watch app shows the same examples with the badge
  "Demo" and does not ask the relay. In the background the phone sends only the user's own clusters again. The watch face never shows
  examples; it then shows only the neutral symbol.
- **Always-on display** (Wear OS 6 and later; before that the system shows a blurred picture of the app): names and fault texts are hidden
  ("•••"), symbol, colour, number and time of the status stay; an old status turns grey there too. The app does not ask relay or phone there.
- **Show on phone:** the watch only sends the cluster's local ID as the link `kubepulse://cluster/<uuid>` to a reachable phone that has our
  app and waits 15 s at most. If none is reachable, the button says so.
- **Storage on the watch:** the file `watch.bin`, encrypted (keystore `kp.watch`), with the phone's last packet (names, colour with time,
  short faults, update progress, relay address, identifiers, read key) and the relay's last answers. Not in backups and not in device
  transfers. Only what the watch face last got is stored unencrypted: colour, number and time, without names (SharedPreferences `face`).
  After a restart the store is readable only once the watch has been unlocked ("Unlock your watch first").
- **Transfer path:** the Data Layer uses Bluetooth. Without a Bluetooth connection it goes through Google's servers, end-to-end encrypted
  according to Google ([Data Layer](https://developer.android.com/training/wearables/data/overview)). Play services only deliver
  between apps with the same app ID and signature. They keep a copy of the packet until every watch with our watch app has confirmed it;
  then the phone deletes it there. The watch's confirmation and request stay; they only contain an ID of the installation, a counter
  or a random number.
- **Deletion:** a deselected or removed cluster disappears from the watch with the next packet, that is only once it reaches the phone
  again. Uninstalling the watch app deletes its data.
- **Build and versions:** its own bundle with the same app ID and signature as the phone app, version codes from 1000001
  ([README](../apps/android/README.md)). Store pictures and upload: [`apps/android/play/`](../apps/android/play/README.md).

**Checklist for the first real watch** (closed test; until then none of this has been seen on a device)

1. First delivery: phone app and watch app both closed, then set up a cluster on the phone or open the app. Do the clusters arrive on the watch?
2. Wear OS 6: no crash when opening, in the always-on display and when a packet arrives while the watch app is closed.
3. Watch face on watches from two manufacturers: the complication "Kube Pulse" can be chosen, symbol and number are right, coloured or in one colour, a tap opens the app. How fast does it follow a change?
4. One hour of flight mode on watch and phone: app and watch face turn grey ("Out of date" or "old"), no old green stays.
5. A notification while the phone app sleeps, once with and once without "Include details": the watch shows the new colour, the faults only with details, otherwise "Details on your phone". Then green shortly after red: colour and fault texts disappear.
6. "Show on phone" with the phone locked and with the app lock: the page appears only after unlocking; without a reachable phone the button says so.
7. Deselect, remove and rename a cluster on the phone: the watch follows as soon as it reaches the phone.
8. Demo on the phone: the watch app shows the examples with "Demo", the watch face does not; after the demo they are gone.
9. Delete and reinstall the watch app: the clusters come back by themselves. Reinstall the phone app: the watch takes over the new state.
10. Two watches on one phone: both get everything, even if one is off for a while.
11. Restart the watch and leave it locked, trigger a notification meanwhile: after unlocking and opening, the new state is there ("Unlock your watch first" before that).
12. Deselect one kind on the "Watch" page (for example certificates): the notification stays on the phone and does not appear on the watch.
13. A phone without Play services (for example Huawei): the phone app works normally, no "Watch" page, no error message.
14. The watch's battery over a day with the complication on the watch face, compared with a day without.

## Google Play

Store texts, graphics, screenshots, Data safety answers and reviewer notes live in
[`apps/android/play/`](../apps/android/play/). Google reviews without a cluster: the demo is the way
to do that (`review_notes.txt`). Uploads go through the Play Developer API by hand, not from CI.

## Known limits

- No feedback (comes later).
- No manual entry: only the setup link brings the server CA's fingerprint safely.
- Push needs internet (relay and Google); without internet everything else keeps working.
- Phones without StrongBox/TEE for P-256 are not supported.
