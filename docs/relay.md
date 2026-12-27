# Relay server

**English** · [Deutsch](relay.de.md)

The relay is a small, optional Go service outside the clusters. It accepts **feedback** from
the app and forwards **push notifications** through Apple (APNs) and Google (Firebase Cloud
Messaging, FCM)
([spec](superpowers/specs/2026-12-09-push-feedback-design.md)).

It is never needed for monitoring, sign-in or history. The apps only talk to it when push
is on for a cluster (subscription, sleep schedule, state, also for the widgets), and the iOS app when someone sends
feedback; without internet it then shows "Not possible without internet – write to
app@bockelbrink.net" and keeps the input.

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/feedback` | Feedback (multipart): `text`, `email` (optional), `app_version`, `os_version`, `install_id`, up to 3 × `image` |
| `PUT /v1/subscriptions/{cluster_id}/{device_id}` | Push subscription of a device (JSON, signed with `subscribe_key`) |
| `DELETE /v1/subscriptions/{cluster_id}/{device_id}` | Unsubscribe (signed with `subscribe_key`; `200` even if already gone) |
| `POST /v1/clusters/{cluster_id}/status` | Status report from the agent, on shutdown its sign-off (JSON, signed with `report_key`) |
| `PUT /v1/clusters/{cluster_id}/sleep/{device_id}` | Set the cluster's sleep schedule (JSON, signed with `subscribe_key`) |
| `DELETE /v1/clusters/{cluster_id}/sleep/{device_id}` | Remove the sleep schedule (signed with `subscribe_key`; `200` even if already gone) |
| `GET /v1/clusters/{cluster_id}/state/{device_id}` | Read sleep schedule, last report, status colour (`status`, worst replica of the last 20 min; absent without a report, after the sign-off and until the first report after a relay start), running update (`updating`) and sign-off (signed with `subscribe_key` or the device's read key) |
| `PUT /v1/clusters/{cluster_id}/settings` | Store the agent's encrypted cluster settings (JSON, signed with `report_key`) |
| `GET /v1/clusters/{cluster_id}/settings` | Fetch them (signed with `report_key`, empty body, `ETag`) |
| `GET /v1/cve/kubernetes` | Public CVE list for the Kubernetes core, fetched by agents (JSON, with `ETag`) |
| `GET /v1/kubernetes/releases` | Public list of Kubernetes releases, fetched by agents (JSON, with `ETag`) |
| `GET /healthz` | Liveness, returns `ok` |

Everything else returns `404 not_found`; a wrong method on `/v1/feedback`, `/v1/cve/kubernetes` and `/v1/kubernetes/releases` returns `405 method_not_allowed`. The machine-readable description is
[relay-openapi.yaml](relay-openapi.yaml) (OpenAPI 3.1); a test keeps it in line with the
server's routes.

**Errors** are RFC 9457 problem documents (`application/problem+json`), for example
`{"type":"about:blank","title":"Not Found","status":404,"error":"unknown_cluster"}`. The
`error` member carries the code from the tables below. `429` and `503 busy` responses give the
seconds until a retry makes sense in `Retry-After` (daily limits: until midnight UTC; status
reports: until the oldest report leaves the one-hour window).

**Headers on every response:** `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` (except the CVE list),
`Strict-Transport-Security: max-age=31536000`,
`Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`,
`Referrer-Policy: no-referrer`.

**Without the relay:** push is off in the chart (`push.enabled: false`). The agent then opens
no outbound connection and the network policy allows no egress – air-gapped clusters work
without restriction. Only push, the CVE check (the list comes from the relay) and in-app
feedback need the relay.

## CVE list

Every 6 hours (`--cve-every`) the relay loads the known vulnerabilities in the Kubernetes core
and serves them as one list at `GET /v1/cve/kubernetes`. Agents fetch it and match it against
their cluster's versions; the relay learns nothing about the clusters.

- **Sources:** [OSV](https://osv.dev) (package `k8s.io/kubernetes`, `--cve-osv-url`) and the
  [official Kubernetes CVE feed](https://kubernetes.io/docs/reference/issues-security/official-cve-feed/)
  (`--cve-feed-url`), merged by CVE number. If OSV has the CVE, OSV wins; the feed only adds
  missing ones (OSV often lags behind new CVEs).
- **Core only:** kube-apiserver, kubelet and kube-proxy. The component comes, in this order,
  from the feed's version lines, from the Go import paths in OSV (`pkg/kubelet`, `pkg/volume`
  → kubelet; `pkg/proxy` → kube-proxy; `pkg/registry`, `plugin/pkg/admission` etc. →
  kube-apiserver; `pkg/controller` → not core) or from keywords in the text (such as
  "admission", "NodeRestriction" → kube-apiserver; "volume", "gitRepo", "Windows nodes" →
  kubelet). A CVE affecting several of them gets the component `kubernetes`. Everything else
  (add-ons, client libraries, ingress-nginx) is dropped; each dropped CVE is logged at info
  level.
- **Severity** from the CVSS 3 vector, else the GHSA rating, else "medium". **Versions** from
  the OSV ranges or the feed's "Affected Versions"/"Fixed Versions" lines; if nothing is
  readable the CVE is listed without ranges and never matches. Withdrawn advisories keep
  `"withdrawn": true`.
- **Last good list:** if either source fails or returns nothing, the previous list stays as it
  is (error line in the log). The list is also stored in the database and is available again
  right after a restart; if it is younger than `--cve-every`, the next fetch waits accordingly.
- **Response:** `200` with `ETag` and `Cache-Control: public, max-age=3600`; a matching
  `If-None-Match` gets `304` without a body. Before the first successful fetch
  `503 cve_list_unavailable`. At most 500 requests per address and day (`429 rate_limited`).
  Each source may return at most 16 MiB per fetch (for OSV across all pages); the relay only
  follows redirects over https to the same host.
- **Outbound connections:** with the list on, the relay calls, every `--cve-every` (default
  6 h; at start right away unless a younger list is stored), over HTTPS
  `POST https://api.osv.dev/v1/query` (possibly several pages) and
  `GET https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json`.
  If you restrict the relay's egress, allow `api.osv.dev` and `kubernetes.io` on port 443 (or
  the hosts from `--cve-osv-url`/`--cve-feed-url`); otherwise the route stays at
  `503 cve_list_unavailable` or at the last good list. Both addresses must use `https`; the
  relay accepts `http` only for the local machine (`localhost`, `127.0.0.1`, `::1`).
- **Turning it off:** `--cve-every 0`; the route then answers `404 not_found` and the relay
  makes no connection to OSV or kubernetes.io. Agents then find no list; the app keeps showing
  "The CVE list is still loading" and there are no notifications.

## Kubernetes releases

`GET /v1/kubernetes/releases` lists the newest patch and the end of support of every Kubernetes version. The agents fetch the
list and compare on their own; the relay does not learn which version a cluster runs.

- **Source:** `schedule.yaml` and `eol.yaml` of the Kubernetes project
  ([`kubernetes/website`](https://github.com/kubernetes/website/tree/main/data/releases)), every 6 hours
  (`--releases-every`). Patches and versions dated in the future do not count. If an entry is unreadable or a file cannot be
  reached, the last good list stays, also across restarts.
- **Response, limits and redirects** as for the CVE list (`ETag`, 500 requests per address and day); before the first fetch
  `503 release_list_unavailable`. Each file may be at most 1 MiB.
- **Outbound connection:** `raw.githubusercontent.com` on port 443. `--releases-every 0` turns the list off (`404`); the app
  then only shows the cluster's versions, without the assessment.

## Push

Flow and privacy: [architecture.md → Push](architecture.md#push). In short: the agent only
reports `green`/`yellow`/`red` plus encrypted details; the relay knows no cluster names and
cannot read the details.

- **Signature:** headers `KP-Timestamp` (Unix seconds) and `KP-Signature` =
  hex(HMAC-SHA256(key, `METHOD\nPATH\nTIMESTAMP\nhex(SHA-256(body))`)), valid ±300 s. The
  path contains `cluster_id` and `device_id`, so a signature only covers that one device.
  Each signed request takes effect once: sending the very same request again (for example a
  captured one) yields `409 replayed`. A rejected request may be retried unchanged. The relay
  keeps signatures in memory only (10 min each). While the first request is still running, the
  same one gets `503 busy` with `Retry-After: 1`. Each cluster has its own quota (200
  remembered requests); a cluster that exceeds it gets `503 busy` instead of unprotected
  execution – other clusters are unaffected. When the overall limit (200,000) is reached, a new
  request evicts the oldest completed entry instead of being rejected. Subscribe,
  unsubscribe and sleep schedule changes share a limit of 120 per cluster and hour (`429` with
  `Retry-After`; counted only after the signature verified). Reading the state
  has its own quota; there, too, each signature counts once (`409 replayed`, without using up
  the quota), so an app asks at most once per second and device. Errors produced by the Go
  HTTP server itself before relay code runs (malformed request, oversized headers) are plain
  `400`/`431` without a problem document.
- **Cluster settings (agent):** `PUT /v1/clusters/{cluster_id}/settings` with
  `{"version": <integer from 1 to 2^53>, "blob": "<canonical base64, 1-512 characters>"}`, signed with the cluster's
  `report_key` like the status report (method, path, time and body are part of the signature;
  the body of `GET` is empty). The blob is opaque to the relay (AES-GCM sealed by the agent with its own key, derived from `push_key` with HKDF-SHA256, info `kube-pulse/v1/settings`; the relay does not know `push_key` and can neither read nor forge the blob, and neither can devices; the relay never decrypts it): only base64 and length are checked. The relay keeps exactly
  one state per cluster and accepts only a **higher** `version`; an equal or lower one yields
  `409 conflict` with the stored `version` in the problem document. `GET` returns
  `200 {"version","blob"}` with `ETag: "<version>"`; a matching `If-None-Match` gets `304`.
  Nothing stored or unknown cluster: `404 not_found` (an older relay without these routes
  answers the same). Devices (`subscribe_key`) can neither write nor read here
  (`401 bad_signature`). Body over 1 KB: `413 too_large`. Storing has its own quota (60 per
  cluster and hour, `429`); fetching counts with the state reads (1200). The settings go away
  with the cluster (`ON DELETE CASCADE`). If both replicas fetch in the same second, their
  `GET` requests carry the same signature (no body, same path): the second gets
  `409 replayed` and asks once more right away with a new timestamp, failing that at its next
  report (agent up to 1.5.0: always only then). This is intended, not an error.
- **Read key for the state (watch):** `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`,
  32 bytes. The phone derives it and hands it to the watch; the `subscribe_key` stays on the phone. The
  relay recomputes it and stores nothing for it. It is only valid for
  `GET /v1/clusters/{cluster_id}/state/{device_id}` with exactly that device id; subscribing,
  unsubscribing, the sleep schedule, other devices and other clusters answer `401 bad_signature`. Whoever holds it sees the
  status colour, last report, sign-off, sleep schedule and whether an update is running, nothing else. **It cannot be revoked on its
  own**, not even by unsubscribing the device: it is valid until the agent gets a new `push_key` (after that it
  only shows the last state of the old `cluster_id` until the relay deletes it after 90 days). Reads with it
  count towards the state quota (1200). Test vector: `state_read_key` in `testdata/push/vectors.json`.
- **First contact:** for an unknown `cluster_id` the relay answers `404 unknown_cluster`; the
  agent then sends the report once more with `keys` (`report_key`, `subscribe_key`). The relay
  only creates the cluster if SHA-256(`report_key` ‖ `subscribe_key`) yields the `cluster_id`
  and the signature verifies with that `report_key`. For known clusters `keys` are ignored –
  stored keys are never replaced.
- **Subscription:** `platform` = `ios` (`token` hex, 64–200 characters) or `android` (FCM token, 100–1024 characters), `environment` only
  `production` (TestFlight and App Store; otherwise `400 unsupported_environment`), switches
  `red`, `yellow`, `green`, `details`, optional `unreachable` and `notice_min` (per notice kind the lowest level,
  e.g. `{"cve":"high"}`, `{"cert":"d7"}`, `{"node":"lost"}` or `{"support":"due"}`; absent means no notices). Subscribing to a cluster that is already red sends the
  push right away instead of waiting for the next report – provided the relay has received a
  report from that cluster since it started (replica state is kept in memory only). Otherwise
  the push comes with the agent's next heartbeat (at most 15 min).
- **"Green again"** only goes to devices that were actually pushed red or yellow before; a
  silently recorded state (switch off) does not count.
- **Status report:** `replica` (16 hex), `status` (`green|yellow|red`), `time` (RFC 3339),
  `details` (optional, base64, ≤ 2048 characters), `notices` (optional, per kind `cve`, `cert`, `node` or `support` a list
  of `tag` (32 hex), `level`, `d` (base64, ≤ 256 characters), `withdrawn`, `renewed` (tag only, level and `d` empty; not together with `withdrawn`); at most 64 per kind,
  tags unique per kind, not allowed with `bye`; an absent kind stays unchanged, an empty list
  means none open). Kinds the relay does not know (newer agent) are dropped unchecked and the
  report still counts; known kinds are validated strictly. Body size: 4 KiB base budget plus,
  per known notice kind and once more as an allowance for unknown kinds, 64 × (256 + 128) bytes
  (currently 124 KiB); larger reports are rejected with `413 too_large`. If the relay
  rejects a report carrying notices with 400 or 413, the agent re-sends it once right away
  without `notices` and leaves notices out for one hour.
- **Update running (`updating`):** optional boolean of the status report while a platform update is
  running. The state says `updating: true` as long as at least one replica that reported within the last 20 min
  says so; otherwise the field is absent. The `status` colour is unaffected, and it neither triggers nor
  changes a notification. It is kept in memory only; a replica's sign-off clears it. The relay thus learns that
  an update is running, not which one. Older relays reject the field with 400; the agent then reports without it
  and tries it again after an hour.
- **Sign-off:** on shutdown (SIGTERM) the agent, from v0.8.0, sends one report with
  `status: bye`, without `details` and `keys` (one attempt, at most 5 s). It does not count as
  a report. The cluster only counts as signed off once the last replica known to the relay has
  signed off; any status report lifts the sign-off. A rollout (new pods report, old ones sign
  off) therefore goes unnoticed. During the first 20 minutes after a relay start, the sign-off
  of a cluster it has not heard from since does not count yet.
- **Unreachable:** when a cluster has not reported for 20 minutes (since its last report or
  its sign-off), devices with the `unreachable` switch get one `unreachable` notification. If
  it then reports green, `reachable` follows; if it reports red or yellow, only the usual
  notification. The switch is optional and off when absent, so older apps never get these
  notifications. The check works from the database and survives a restart.
- **Notices (kind `cve`):** the relay takes the union of the findings of all replicas that
  reported the kind within the replica window (20 min) and stores only tag, level and the
  encrypted short text per finding. A device with `notice_min` gets `notice_new` as soon as a
  finding reaches its threshold; a higher level for a finding already notified is recorded
  silently. When a notified finding disappears because it is fixed, `notice_resolved`
  follows; a withdrawn CVE (`withdrawn`) is removed silently, without a notification. Up to 3 new findings are sent one by one (with the short text if `details` is on),
  more at once as one summary without text (`n` = count, `lvl` = highest level). At most one
  notice notification per device every 5 minutes, independent of status notifications; sleep
  schedule, mass-silence protection and self-check do not apply to notices. During the first
  20 minutes after a relay start notices are only added, never reported as resolved, because
  not all replicas have reported yet.
- **Notices (kind `cert`, expiring core certificates):** same rules as `cve`, with different
  levels: `d30` (30 days or less), `d7`, `d1`, `expired` (low to high). `tag` is derived from the certificate
  fingerprint as for `cve` (32 hex; the relay never sees the fingerprint), `d` is the short text (kind, name, subject CN, expiry date).
  The difference is `pushEveryRise`: for `cve` a rise above a device's threshold is recorded
  silently, for `cert` **every** rise (`d30` → `d7` → `d1` → `expired`) is notified again as long
  as it reaches or exceeds the device's threshold, so every level arrives once. A device with
  `notice_min` `{"cert":"d7"}` does not get `d30` but gets `d7`, `d1` and `expired`. "Renewed" is
  explicit (`explicitResolve`): only an entry with `renewed: true` (tag, everything else empty)
  triggers one `notice_resolved` ("renewed") for devices that were notified; the agent reports it
  for 24 h. A tag that is missing for any other reason (cap, agent restart, kubelet mode switch,
  unreachable, unreadable) stays silent and the device's record is kept; if it returns at the same
  level there is no new message. `renewed` is only allowed for kinds with `explicitResolve` (`cert`, `node`, `support`; 400 otherwise). A removed
  location (`withdrawn`, e.g. node deleted) is dropped silently; the device's record is kept here too. The light is untouched. Up to 3
  new findings are sent one by one, more as one summary; throttling and start window as for
  `cve`.
- **Notices (kind `node`, nodes that vanished unplanned):** one level: `lost`. `tag` is derived
  from node name and `creationTimestamp` (32 hex; a replaced node of the same name is a new
  finding, both replicas report the same tag and yield one message), `d` is the short text
  (name, time, last state `ready`/`notready`, minutes NotReady, without prior cordon).
  Resolution as for `cert` (`explicitResolve`), but the agent never sends `renewed`: there is no
  "resolved" message, not even when a replacement node arrives. A finding stays open for 24 h,
  then goes out as `withdrawn` for 24 h (silent, the device's record is kept), then it is
  forgotten. The agent only reports the kind once it knows the node list through a watch
  (otherwise it is absent from the report and the state stays unchanged). There is no rise
  (only `lost`). Up to 3 new findings are sent one by one, more as one summary; throttling and
  start window as for `cve`. The light is untouched.
- **Notices (kind `support`, end of support for the Kubernetes version):** one level: `due`. The agent reports one notice
  60 days before, 14 days before and after the last day, always only the current one, each with its own `tag` derived from
  the minor version and the point in time (32 hex). `d` is the short text (minor version, last day with support). The point
  in time is deliberately not the level: the level reaches the relay, Apple and Google in plain text, and "60 days left"
  would give the version away. Resolution as for `node`: a missing tag (upgrade, next point in time) stays silent, the
  device's record is kept, and the same tag does not notify again (unless the device was unsubscribed in between). For provider versions (GKE, EKS, k3s …) the agent reports
  an empty list. What remains: the relay (and Apple and Google from the push) sees **when** such a notice first arrives; if that is exactly 60 days before a
  known end of support, the minor version can be guessed. The light is untouched.
- **Sleep schedule:** time zone (IANA name) and 1 to 14 weekly windows (`day` 1 = Monday to
  7 = Sunday, `time` `HH:MM`; start inclusive, end exclusive; may cross midnight and the
  weekend). It belongs to the cluster and applies to all devices; any device holding the
  `subscribe_key` may change it. During the sleep schedule there is no `unreachable`, even if
  the 20 minutes only run out inside it. If the cluster has not reported 20 minutes after the
  wake time, `not_awake` is sent (not on top of an earlier `unreachable`). A sleep schedule
  never suppresses red, yellow or green. The relay uses embedded time zone data, daylight
  saving time included: times stay local times. A time that does not exist on the day of the
  change moves forward by the length of the gap (02:30 becomes 03:30); a time that exists
  twice means its first occurrence. The shared test vectors (`testdata/push/vectors.json`,
  `sleep` and `sleep_dst`) pin this for relay and apps.
- **Grace period and mass guard:** during the first 20 minutes after its start the relay sends
  none of these notifications; the agents report their state anew in that time. When at least
  three clusters fall silent within 20 minutes and they outnumber those still reporting, the
  relay holds their notifications and logs, at most once a minute, the error line "notify:
  many clusters went silent together, unreachable notices are held": the relay itself is then
  the likelier culprit. Signed-off and sleeping clusters do not count. When the state ends, the
  grace period applies once more. A notification is held for at most 40 minutes past its due
  time, so nobody can suppress other clusters' notifications with own clusters that fall
  silent together. **Limit of the guard:** agents
  report at staggered times, so in a relay-side outage clusters become due one after another.
  The guard only acts once the condition holds; until then about half of the clusters can get
  a notification (followed by `reachable` once they report again). The self-check closes
  that gap.
- **Self-check (`RELAY_PUBLIC_URL`):** with the relay's public address configured, it calls
  its own `/healthz` through that address every 30 seconds, i.e. through DNS, TLS and the
  reverse proxy like an agent. After two failures in a row it stops sending notifications
  about silent clusters (error line "selfcheck: relay cannot reach its own public address,
  unreachable notices are held", repeated every 10 minutes) until the address answers again
  and another 10 minutes have passed; that is the longest an agent takes to report back.
  After that the held notifications of clusters that are still silent go out. Every check
  opens a new connection. Red, yellow and green keep going out. The check recognises its own answer by a random value
  (`KP-Probe` out, `KP-Probe-Reply` back as an HMAC): when the address points to another
  relay after a move, it counts as not reached and the old relay sends no false
  notifications. **Limits:** a check that has never succeeded since start is ignored (error
  line naming `RELAY_PUBLIC_URL`), because a misconfigured address must not hide an outage.
  The check runs from the relay; it does not prove that every agent reaches the relay, and an
  outage in which the relay still reaches its own address internally (say through the local
  proxy during an uplink failure, as long as the name still resolves) goes unnoticed. The
  mass guard remains the fallback there.
- Body ≤ 4 KiB per request (status report with notices up to 124 KiB, settings 1 KiB), `Content-Type: application/json`, exactly one object without
  unknown fields; `cluster_id` and `device_id` 32 lowercase hex characters each.

| Error | Meaning |
|---|---|
| `400 invalid_field` | path, content type or field invalid |
| `400 unsupported_environment` | `environment` is not `production` |
| `401 bad_signature` | signature missing, wrong, older/newer than 300 s, or `keys` do not match the `cluster_id` |
| `404 unknown_cluster` | cluster unknown (subscription; status report without `keys`) |
| `409 too_many_devices` | already 50 devices for this cluster |
| `404 not_found` | settings: cluster unknown or nothing stored |
| `409 conflict` | settings: `version` not higher than the stored one (which is in the body) |
| `409 replayed` | this exact signed request has already taken effect |
| `413 too_large` | body over the route's limit |
| `429 rate_limited` | limit reached (see below) |
| `500 internal` | relay error (e.g. database); the agent retries later |
| `503 push_unavailable` | no push provider configured; for subscriptions: the provider of that platform (APNs for `ios`, FCM for `android`) is missing; or 100,000 clusters reached |
| `503 busy` | same request still running, or quota of remembered requests full; retry after `Retry-After` |

| Limit | Value |
|---|---|
| Status reports and sign-offs per cluster | 60 per rolling hour (excess counted, summary log at most once a minute) |
| Subscribe, unsubscribe, set/remove sleep schedule per cluster | 120 per rolling hour in total |
| Store settings per cluster | 60 per rolling hour |
| State reads per cluster | 1200 per rolling hour |
| New clusters per IP address (IPv6: per /56) | 10 per day |
| Clusters in total | 100,000 |
| Devices per cluster | 50 |

Limits only count after a valid signature, so strangers cannot use up a cluster's quota.

- **Who can create clusters:** anyone. A cluster is created on first contact with self-made
  keys; the relay only checks that the keys match the `cluster_id`. The limits guard against
  abuse: 10 new clusters per IP address (IPv6: per /56) per day, 100,000 in total. When the
  table is full, **new** clusters get `503 push_unavailable` until the cleanup removes clusters
  without a report for 90 days; existing clusters keep reporting and pushing. The relay logs
  this at Error ("push: cluster limit reached", at most once a minute).
- **Many clusters behind one NAT:** the 10 new clusters per address and day apply to all
  clusters behind the same public address. The 11th registers the next day; until then its
  agent keeps retrying with backoff (up to 5 min) and otherwise runs normally.
- **Rejected requests** (bad signature, invalid fields …) never block an address – otherwise
  strangers behind the same NAT could lock out valid requests. Single rejections only go to the
  debug log; the info log gets at most one summary line per error code per minute ("push
  rejected", `code`, `count`). Operators who want extra throttling can add a rate limit at the
  reverse proxy (e.g. Caddy).
- **Configuration errors** at APNs (`BadTopic`, `TopicDisallowed`, `MissingTopic`, certificate,
  any other `403`) and FCM (any `403`, including `SENDER_ID_MISMATCH`, refusal at the token
  endpoint) do not consume an alert: the relay keeps retrying and logs an error line at
  most once a minute, without the token.

- Stored per cluster: `cluster_id`, `report_key`, `subscribe_key`, time of the last report,
  time of the sign-off, sleep schedule.
  Per device: `device_id`, push token, switches, last reported and last pushed status, time
  of the last push. Also per cluster encrypted settings with version and open notices (kind, tag, level,
  encrypted short text), per device platform, threshold per notice kind and notices already sent; plus one
  copy of the CVE list. Replica state is kept in memory only.
- Cleanup: clusters and their subscriptions after 90 days without a report (daily run);
  tokens that Apple (`400 BadDeviceToken`/`DeviceTokenNotForTopic`, `410`) or Google (`404 UNREGISTERED`,
  `400 INVALID_ARGUMENT`) reports as invalid immediately.
- Logs never contain tokens, keys, signatures, bodies, details, sleep schedules or device
  IDs; the `cluster_id` at most with its first 8 characters.

## Feedback checks

In this order, stopping at the first failure:

| What | Limit | Error |
|---|---|---|
| Whole request | ≤ 8 MiB, enforced while reading | `413 too_large` |
| Required fields | `install_id` is a UUID, versions 1–64 characters, no unknown or duplicate fields | `400 invalid_field` |
| Text | 1–4000 characters, valid UTF-8 | `400 invalid_text` |
| Email | optional, ≤ 254 characters, simple shape check | `400 invalid_email` |
| Images | ≤ 3 | `400 too_many_images` |
| Images | each ≤ 2 MB, JPEG or PNG (detected by content), ≤ 4096 × 4096 pixels | `400 invalid_image` |
| Rate | 20 per IP address (IPv6: per /56) per day, then 5 per installation per day | `429 rate_limited` |

- Images are decoded and stored again as JPEG; metadata (location, device, time) is dropped.
  File names are random; the files are not reachable over HTTP.
- Stored: text, email, app and iOS version, time, images. **Not** stored: IP address and
  installation ID (both only in memory for the rate limits).
- Logs never contain the text, email, installation ID or IP.
- Feedback is deleted automatically after 12 months (at start and then daily).
- An address that has used up its daily quota is rejected before the body is read; an
  exhausted installation does not spend IP quota.
- At most 16 requests are read at the same time (2 per address, 60 s read deadline) and 2 are
  decoded; beyond that `503 busy`, on a read timeout `408 timeout`.
- The daily cleanup also empties `/data/export/` and removes image files without an entry that
  are older than one hour. `feedback delete` also removes the entry's export.
- `feedback list` and `show` strip control characters from submitted text so it cannot drive
  the terminal.
- `X-Forwarded-For` only counts when the request comes from a network in
  `RELAY_TRUSTED_PROXIES` (the reverse proxy). Otherwise the socket address applies.

## Operation

Image: `ghcr.io/marcobockelbrink/kube-pulse-relay` (distroless, non-root UID 65532, no shell,
signed with cosign like the agent image).

```bash
cosign verify ghcr.io/marcobockelbrink/kube-pulse-relay:<version> \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/.github/workflows/image.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

| Setting | Environment | Default |
|---|---|---|
| `--listen` | `RELAY_LISTEN` | `:8080` |
| `--data` | `RELAY_DATA` | `/data` (must exist and be owned by UID 65532) |
| `--trusted-proxies` | `RELAY_TRUSTED_PROXIES` | empty (no proxy trusted) |
| – | `RELAY_APNS_KEY_FILE` | path of the APNs key (`.p8`) inside the container |
| – | `RELAY_APNS_KEY_ID` | key ID of that key (Apple Developer) |
| – | `RELAY_APNS_TEAM_ID` | team ID (Apple Developer) |
| – | `RELAY_APNS_TOPIC` | the app's bundle ID, `io.github.marcobockelbrink.kubepulse` |
| – | `RELAY_FCM_CREDENTIALS_FILE` | path of the Google service-account JSON key (Android push) inside the container |
| `--public-url` | `RELAY_PUBLIC_URL` | empty (no self-check); otherwise the public address, `https://<relay-host>` without a path |
| `--cve-every` | `RELAY_CVE_EVERY` | `6h`; interval of CVE fetches, `0` turns the CVE list off |
| `--cve-osv-url` | `RELAY_CVE_OSV_URL` | `https://api.osv.dev` |
| `--cve-feed-url` | `RELAY_CVE_FEED_URL` | `https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json` |
| `--releases-every` | `RELAY_RELEASES_EVERY` | `6h`; interval of Kubernetes release fetches, `0` turns the list off |
| `--releases-schedule-url`, `--releases-eol-url` | `RELAY_RELEASES_SCHEDULE_URL`, `RELAY_RELEASES_EOL_URL` | `schedule.yaml` and `eol.yaml` of the Kubernetes project |

**Enabling push:** for iPhones set all four `RELAY_APNS_*`, for Android set
`RELAY_FCM_CREDENTIALS_FILE`; either or both. With neither the relay runs without push (one
info line "push disabled: neither APNs nor FCM configured" at start; the push endpoints answer
`503 push_unavailable`, feedback keeps working). With only some set the relay refuses to start
and names the missing variables. The relay only talks to the APNs production environment
(`api.push.apple.com`); builds run from Xcode (sandbox tokens) are not supported. With only
one platform configured, subscriptions for the other get `503 push_unavailable`.

**FCM:** the relay sends data-only messages (`cid`, `st`, the encrypted `d` if requested; for
notices also `k` = kind, `n` = count as a string, `lvl` = highest level) with collapse key
`<cluster_id>`, or `<cluster_id>-<kind>` for notices so a notice never replaces a status
message; the phone builds the visible text, so Google sees the same as Apple. Give the service account
**only** the role "Firebase Cloud Messaging API Admin" in the Firebase project – not the Admin
SDK key from the Firebase settings, which may change the whole project. Treat the JSON file like
the `.p8` key (see below); if it leaks, delete the key in the Google Cloud Console and create a
new one.

**The `.p8` key** belongs in a file readable only by the container user (UID 65532, mode
`0400`), mounted read-only into the container (Compose `secrets` or a `:ro` volume) – never in
the image, the repository or an environment variable. It is not part of the data directory
and does not belong in its backup; if it leaks, revoke it in Apple Developer and create a new
one.

> **Warning:** Never expose the relay port to the internet directly. The relay speaks plain
> HTTP without TLS and belongs behind a reverse proxy that terminates TLS. Set
> `--trusted-proxies` only to that proxy's address: whoever is trusted there can dictate the
> client address used for rate limits.

Examples with placeholders: [`deploy/relay/compose.example.yaml`](../deploy/relay/compose.example.yaml),
[`deploy/relay/Caddyfile.example`](../deploy/relay/Caddyfile.example). The reverse proxy
terminates TLS; the relay itself only speaks HTTP on the internal network. The relay must be
served at the root path and the proxy must pass the path through unchanged (no prefix, no
stripping, no rewriting): the signature covers the escaped path, so a changed path yields
`401 bad_signature`. Forward `/v1/feedback`, `/healthz`, `/v1/subscriptions/*`,
`/v1/clusters/*`, `/v1/cve/kubernetes` and `/v1/kubernetes/releases` (lists for the agents). For `/v1/clusters/*`
the proxy must allow bodies up to 124 KiB (status reports with notices; the examples set 128 KiB).

**Rolling out behind a shared Caddy:** [`deploy/relay/deploy.sh`](../deploy/relay/deploy.sh)
rolls the relay out to a server whose Caddy also serves other sites (this is how
`api.kube-puls.bockelbrink.net` runs). Target and key paths live in the local file
`deploy/relay/deploy.env`, which is not checked in (template: `deploy.env.example`). The shared
Caddyfile must define the named route `geosperre`, which our block invokes (country and scanner block).

```sh
deploy/relay/deploy.sh             # dry run: shows what would happen, changes nothing
deploy/relay/deploy.sh --apply     # roll out (asks first)
deploy/relay/deploy.sh --check     # check the state: container, network, Caddy block, /healthz, CVE list, push
```

The script creates its own directory (`compose.yaml`, `data/`, `secrets/`), copies the APNs and
FCM keys there over ssh (owner 65532, `0400`, never shown), starts the container without a
published port in its own Docker network, attaches Caddy to that network with
`docker network connect` and writes only its own file `sites/kube-puls-relay.caddy`; then
`caddy validate` and `caddy reload`, no restart. It compares the answers of all other sites
before and after the reload and removes the block again on any difference. **Limit:** Caddy's
connection to the relay network is lost when the Caddy container is recreated; `--check` reports
that, `--apply` restores it. It becomes permanent once the network is listed in Caddy's Compose file.

- **Replacing a key:** enter the new file in `deploy.env` and run `--apply`. The script detects
  the changed key and recreates the container (a running container would otherwise keep the old
  file and the key in memory).
- **Exit codes:** `0` fine; `1` aborted (nothing changed, or rolled back); `3` the relay does not
  answer as expected after the rollout (e.g. Caddy blocks `/v1/cve/kubernetes` with 404) or push
  is off, the other sites are unchanged and the configuration stays; `4` rollback incomplete.
- **Rolling back by hand** (on `3` or `4`): on the server delete `sites/kube-puls-relay.caddy`
  (or copy the backup `kube-puls-relay.caddy.vor-<stamp>` back), then run
  `docker exec <caddy> caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile` and
  `… caddy reload …`. If the relay is to go away completely, then run
  `docker network disconnect <relay-network> <caddy>` and, in the relay directory,
  `docker compose down`. `data/` holds the push subscriptions and the feedback and is kept.
- `--render` shows the Compose file and the Caddy block without contacting the server; `--yes`
  skips the question on `--apply`.

Reading feedback (the image has no shell, the command runs directly):

```bash
docker exec <container> /relay feedback list
docker exec <container> /relay feedback show 12      # images to /data/export/12/ (emptied daily)
docker cp <container>:/data/export/12 ./feedback-12
docker exec <container> /relay feedback delete 12
```

Backup: back up `/data/relay.db` (SQLite, WAL; also holds push subscriptions and cluster keys) and `/data/images/` encrypted and off-site;
for a consistent copy stop the container briefly or use `sqlite3 .backup` on the host.

## Self-hosting

Self-hosters use the same image. Whoever runs a relay is responsible for what it stores.
