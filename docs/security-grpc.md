# Securing the gRPC API (operations)

**English** · [Deutsch](security-grpc.de.md)

Original design (2026-12-06): `docs/superpowers/specs/2026-12-06-grpc-security-design.md` · ADR-002

Every call to the `PulseService` API must pass four checks, in this order:

1. **mTLS:** TLS 1.3. The device presents a certificate from the **client CA**, issued for `clientAuth`. Without a valid certificate the handshake itself fails. Validity is also checked on every call, because connections can outlive the certificate.
2. **OIDC token:** `authorization: Bearer <token>` from a configured issuer (Keycloak or Zitadel). The agent checks the signature (RS256/ES256), issuer, audience, expiry and `nbf`. If the token has several audiences, `azp` must be the kube-pulse client ID (tokens of other apps are rejected).
3. **Binding:** The person in the certificate (`kubepulse://<issuer>/<sub>`) must be the person in the token.
4. **RBAC:** Checked with a `SubjectAccessReview`, the person needs `get` on `pulses.kubepulse.io`.

Before step 2 (for OIDC and invited devices) the agent also checks whether the serial number of the certificate is revoked (`kubepulse device revoke`); if the revocation list cannot be read (as opposed to the CRD merely being absent), it answers every call with `Unavailable`.

There is no plaintext mode and no mode without authentication. Without a certificate, client CA and issuer list the agent does not start (with `--invites` the issuer list may be empty). This applies to OIDC devices; devices with an invitation go through different checks, see [Enrollment by invitation](#enrollment-by-invitation-without-oidc).

## Responses to the app

| Code | Meaning | What the app should do |
|---|---|---|
| `Unauthenticated` | token missing, expired or invalid | renew the token (OIDC refresh) or log in again |
| `PermissionDenied` | certificate and token do not match, RBAC denies, or the serial number is revoked (`revoked`) | show a message, do **not** retry in a loop |
| `Unavailable` | IdP or Kubernetes API unreachable, device revocations not readable, or maximum stream duration reached | try again later, **keep** the credentials |
| `ResourceExhausted` | a limit was reached: more than 10 failed attempts per device per minute, more than 10 settings changes per minute (per replica), an invited device renewed its certificate less than 10 minutes ago, or too many calls on the enrollment port ([limits](#limits)) | wait, then try again: 1 minute, after a renewal 10 minutes, after too many enrollments of one person up to 1 hour |
| `FailedPrecondition` (`app_too_old`) | app below the agent's minimum level, checked even before authentication ([protocol level](architecture.md#protocol-level)) | offer an app update |

Running streams are re-checked every 5 minutes. They end when the token expires and after 1 hour at the latest.

## Setup

### 1. Server certificate

Preferably with cert-manager as the secret `kube-pulse-tls` (`tls.crt`, `tls.key`), mounted at `/etc/kube-pulse/tls/`. The agent picks up changes without a restart (checked every 30 s).

### 2. Client PKI: root CA and intermediate CA

- **Root CA** (for devices only, separate from the server CA): The key stays **offline**. The root CA signs intermediate CAs only. The cluster only holds `ca.crt` (→ `--client-ca`).
- **Intermediate CA ("enrollment CA")**: Valid for 90 days, has pathlen 0, is meant for `clientAuth` only and, through name constraints, may only issue identities of the configured issuers. It is stored as a secret in the cluster (→ `--enroll-ca-cert`/`--enroll-ca-key`).
  ```sh
  hack/issue-enrollment-ca.sh root.crt root.key ./out keycloak zitadel
  ```
  **Renew it about every 60 days.** Device certificates end with their intermediate CA at the latest.
  The script always also permits the host `invite` (`kubepulse-invite://invite/…`), which invitations need; `invite` is reserved and cannot be used as an issuer name. With `--invites` the agent only starts if its intermediate CA permits `invite`: reissue older intermediate CAs with the script first.
- The pulse API only accepts chains **device → intermediate CA → root**. Certificates signed directly by the root are rejected.
- **Upgrading from v0.1.0:** Device certificates from v0.1.0 (signed directly by the client CA) are rejected **immediately** after the upgrade. The devices must enroll again with `kubepulse enroll` or the app. There is deliberately no grace period, because an exception for two-certificate chains would undermine the intermediate CA requirement.

### 3. Device enrollment (automatic, `EnrollService` on `:9443`)

The app or `kubepulse enroll` generates a key (EC P-256; on the phone in the Secure Enclave or the Android Keystore) and sends a CSR with its OIDC token to `--enroll-addr` (default `:9443`). Only server TLS applies there, no client certificate is needed. The pulse API on `:9090` stays on strict mTLS.

The agent only issues a certificate if all conditions are met:
- **Fresh login:** `auth_time` is at most 5 minutes ago. Tokens renewed by refresh are not enough. Otherwise the answer is `Unauthenticated` "fresh login required"; the app then starts the login with `prompt=login`. If the access token has no `auth_time` (Zitadel, RFC 9068), the app also sends the ID token of its fresh login in the field `id_token` (at most 8 KiB). The agent checks it like an access token (signature, issuer, audience) and takes `auth_time` and `acr` from it only if issuer and `sub` match the access token. It is bound to the person; if it carries an `at_hash`, that must match the access token of the call (hash according to the `alg` of the ID token, left half), otherwise the ID token does not count and the login is treated as not fresh. Without an `at_hash` in the ID token, the binding to the person is all there is. An `at_hash` that is present but unusable (`null`, not a string, empty) is not treated as missing but as not bound. If the access token itself has `auth_time`, only that one counts.
- **Optional MFA:** If `enrollAcr` is set for the issuer, the `acr` claim must match. Otherwise `PermissionDenied`.
- **RBAC:** `get` on `kubepulse.io/pulses`, as for the pulse API.
- **Limits:** at most 10 enrollments per person and hour (per replica) and 30 calls per IP and minute (`--enroll-rate-per-ip`).
- **Certificate contents:** SAN **from the token only**, valid for 30 days, `clientAuth` only. Anything else the CSR asks for is ignored.

Every issued certificate is recorded in the audit log with person, serial number, fingerprint and validity period.

**Residual risk (ADR-003):** Whoever captures the intermediate CA in the cluster can issue certificates. Each of them is only useful together with a valid token of exactly that person, though.

Without `--enroll-ca-cert`/`--enroll-ca-key` the enrollment port does not start. In an emergency, or by hand:
```sh
hack/sign-client-csr.sh device.csr keycloak <sub> enroll-ca.crt enroll-ca.key device.crt
```
With `dpop: required`, a hand-signed device certificate only works on the pulse API if the person's token is DPoP-bound to exactly this key. The CSR must therefore come from the same key the device's login is bound to (CLI: `<store>/device.key`). The `device.crt` from `hack/dev-certs.sh` (separate key) only works with `dpop: optional`.

The script only accepts an intermediate CA. `<sub>` is the person's **`sub` claim** in the IdP, not the user name. To lock out a person, disable them in the IdP or remove them from the RBAC group. Since v0.5.0, `kubepulse device revoke <serial>` revokes individual certificates (serial numbers are in the audit log, field `cert_serial`); this affects only that certificate, not the person: an OIDC user with a valid login can enroll again.

**Check before the rollout:** The limit per IP (`--enroll-rate-per-ip`) is only effective if the agent sees the real client IP. Behind a load balancer that does not preserve the client IP (`externalTrafficPolicy: Cluster`), all devices share one budget. A single client can then block enrollment for everyone. In that case preserve the client IP or limit per client at the load balancer. Behind a reverse proxy that passes TLS through, the agent reads the client IP from the PROXY protocol as of v0.7.0 (`--proxy-protocol-from`, [deploy.md](deploy.md#behind-a-reverse-proxy-proxy-protocol)).

### 4. OIDC issuers

Example: `deploy/examples/issuers.yaml` → `/etc/kube-pulse/oidc/issuers.yaml`. Private CA of the IdP (dev only): `--oidc-ca`.

- **`auth_time` in the access token or in the ID token sent along.** If it is missing from both, every device enrollment fails. In Keycloak, the access token needs a "User Session Note" mapper `AUTH_TIME` → claim `auth_time` (long, access token). Template: `hack/dev/keycloak/kube-pulse-realm.json`. Zitadel only writes it to the ID token; the app and the CLI therefore send that token along when enrolling.
- **Several audiences:** The token must then have been issued for kube-pulse: `azp` equals `audience`; without `azp`, `client_id` counts (RFC 9068, Zitadel).

- **Keycloak:** Create the client `kube-pulse` (public, PKCE). Create an audience mapper so that `kube-pulse` is in `aud`, and a group mapper (`groups`) **with the full path** ("Full group path" on). The agent takes groups over unchanged (`/kube-pulse-viewers`). This way a subgroup of the same name (`/team-x/kube-pulse-viewers`) cannot inherit any permissions.
- **Zitadel:** Create a native app in the project, **access token type JWT** (the default "Bearer" is opaque, the agent rejects it). Turn on "Assert Roles on Authentication". `audience` is the app's client ID, `groupsClaim` is `urn:zitadel:iam:org:project:roles`. Use a separate project: Zitadel writes the client IDs of all apps of a project into `aud`.

### 4a. DPoP binding of tokens

Per issuer, `dpop: required` (default) or `optional` in `issuers.yaml`. With `required`, the token must carry `cnf.jkt`: at enrollment it must equal the RFC 7638 thumbprint of the CSR key (`PermissionDenied`, "token not bound to device key"), on the pulse API the thumbprint of the key in the client certificate (`Unauthenticated`, same message). A `cnf` that is present must have a valid `jkt` even with `optional`. The check runs after the token and CSR checks, before RBAC. The agent does not verify DPoP proof JWTs; possession is proven by the CSR signature or mTLS. Keycloak ≥ 26.4 is required; Zitadel does not support DPoP yet, use `optional` there (residual risk: an intercepted token can be reused to enroll a device). Rationale and migration: [ADR-003](adr/003-device-enrollment.md), [deploy.md](deploy.md).

#### DPoP rollout order

When moving to `dpop: required`, the order matters, otherwise you lock devices out. Procedure and rationale: [deploy.md, section on DPoP-bound tokens](deploy.md#dpop-bound-tokens-migration).

1. Update the app and the CLI (they send DPoP proofs).
2. Keycloak: turn on "Require DPoP bound tokens" in the client `kube-pulse`.
3. Update the agent (`dpop: required`).

### 5. RBAC

Example: `deploy/examples/rbac.yaml`. The agent may only read and create `subjectaccessreviews` (with invitations also update the status of `invitations`, see below). App users get `kube-pulse-viewer`, for example through the group `keycloak:/kube-pulse-viewers` (Keycloak, full path) or `zitadel:kube-pulse-viewers` (Zitadel project role). This does **not** grant any real read permissions in the cluster.

## Enrollment by invitation (without OIDC)

As of v0.5.0 there is, besides the OIDC path, the invitation path (`--invites`, chart: `invite.enabled`; [ADR-005](adr/005-invitation-enrollment.md), operations: [deploy.md](deploy.md#invitations-sign-in-without-oidc)). The device has no OIDC token there; the identity is `invite:<person>`. The certificate decides the path: `kubepulse://<issuer>/<sub>` is OIDC, `kubepulse-invite://invite/<person>/<device-id>` is an invitation. The enrollment CA may only issue the URI for the configured issuer names and for the host `invite`; `kubepulse://invite/…` is rejected, and `invite` is reserved and cannot be used as an issuer name.

### Redemption (`RedeemInvitation`, port 9443, without a client certificate)

Order of the checks:

1. **Rate limit** per TCP peer (separate budget, same value as device enrollment, per replica).
2. **Store ready:** The watch on the invitations is loaded and has not been disconnected for more than 5 minutes (counted from the moment the replica notices the loss of the connection).
3. **Invitation:** ID well-formed, object exists, not expired, not redeemed, lifetime of at most 24 hours, valid person name.
4. **Code** (SHA-256 compared, constant time). The agent always computes the hash, even without a usable invitation (against a dummy), so that an unknown invitation, an unusable one and a wrong code take the same amount of work.
5. **RBAC:** `invite:<person>` needs `get` on `pulses.kubepulse.io` (SubjectAccessReview, without groups).
6. **Sign, then write the status, then hand out:** The certificate (at most 30 days, never beyond the end of the enrollment CA) is signed; the agent writes the status by `Update` with the `resourceVersion` it read (`redeemedAt`, device ID, fingerprint, expiry), without a retry on conflict. Only if that succeeds does the certificate go to the phone. If the agent loses out when two redemptions happen at the same time, its certificate is discarded. If the response is lost, the invitation is used up (fail-closed).

What the phone learns: every rejection caused by the invitation (invalid ID, unknown, expired, already used, wrong code, lost parallel redemption) is `PermissionDenied` with the text `invite_invalid`, nothing else. Missing permissions: `PermissionDenied` `access_denied`. Kubernetes API or store not ready: `Unavailable`. Too many attempts: `ResourceExhausted`. Errors in the CSR or when signing: `InvalidArgument` or `Internal`. Without `--invites` the port answers `Unimplemented`. The exact reason is only in the audit log (`invitation redemption`: invitation, person, the first 8 characters of the device ID, reason; never the code, the code hash or the full ID).

### Every call from an invited device (port 9090)

In this order, without an `authorization` header (a call with an invitation certificate **and** the header is rejected):

1. mTLS with a chain through the enrollment CA, validity checked per call.
2. **Device revocation:** serial number not revoked (before any cache).
3. **Store ready** (watch loaded, disconnected for at most 5 minutes), otherwise `Unavailable`.
4. **Entry:** The device's entry exists (from the local watch, no API call per call), is redeemed, belongs to the same person and names exactly this certificate (fingerprint) as current or as pending.
5. **RBAC** for `invite:<person>` (cached for 60 s, by fingerprint).

The device sees errors like this: `PermissionDenied` with `revoked` (no entry, not redeemed, different person, different certificate, serial number revoked), `PermissionDenied` with `access_denied` (RBAC denies), `Unavailable` (store not ready; also for a certificate that was issued less than about 2 minutes ago (3-minute window from a `NotBefore` backdated by 1 minute) and whose entry this replica does not see yet, without counting as a failed attempt), `ResourceExhausted` (more than 10 failed attempts per certificate and minute). The device does not learn whether the entry, the certificate or the revocation was the reason (the answer is `revoked` in all cases).

### Renewal (`RenewDevice`, port 9090)

Only for invited devices, only with less than 20 days of validity left, only with a new key, at most once every 10 minutes per device (per replica) and not with the "pending" certificate. The agent signs for the person and device ID of the entry (never from the request) and records the fingerprint as `pendingCertSHA256` before it hands out the certificate. On the first call with the new certificate, that one becomes the current one and the old one is no longer valid. If the response is lost, nobody is locked out. If someone renews with a copied key, the real device loses access; the audit log then contains `device renewal` and `promote` entries of the same device from an unfamiliar address (`replaced_pending=true` only if an already pending certificate was overwritten). OIDC devices do not renew (they enroll again).

### Revocation and timing

- **Deleting the entry** (`kubepulse invite revoke`): Every replica ends the device's open streams (`PermissionDenied` `revoked`) as soon as its watch shows the deletion, and rejects every further call. This is **immediate on every replica with an up-to-date watch**. If a watch is disconnected from the API, the last known state applies for **at most 5 minutes after the replica has noticed the loss of its connection to the Kubernetes API** (a silently stalled watch is only noticed when the client breaks it off); after that the replica answers `Unavailable`, never access.
- **Revoking the serial number** (`kubepulse device revoke`, for all devices): same behaviour through the watch on `revocations` (running streams of the certificate end immediately, new calls are rejected, a unary call already in progress is still completed). The revocation expires after `--valid` (default 30 days, at most 90), independently of the certificate. If the CRD is missing, no revocations apply (warning in the log, see [deploy.md](deploy.md#crds-on-install-and-upgrade)).
- **Removing RBAC:** as with OIDC, up to 60 s (cache), on open streams up to 5 minutes (re-check).

### Who may do what (trust statement)

- **`create` on `invitations`** in the agent's namespace grants identities: for a name with an existing binding (or a name that someone later gives a binding) it sets up another device.
- **`update` on `invitations/status`** is equivalent to granting access (it allows entering a certificate or marking an invitation as redeemed). The chart gives this permission only to the agent, and only on `invitations/status`; the agent may neither create nor delete. Admin roles should not get it.
- Whoever may create RBAC bindings for `invite:<person>` decides what the person sees (`get` on `pulses`, nothing more).

## Local development

Dev Keycloak with a test realm: `hack/dev/keycloak/README.md`. End-to-end test against Keycloak and a throwaway cluster:
```sh
KUBE_PULSE_E2E_KUBECONFIG=… KUBE_PULSE_E2E_CERTS=~/kube-pulse-dev \
KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… go test -tags e2e ./test/e2e/
```
Invitations (enrollment without OIDC) against the agent deployed on docker-lab, without passwords (`test/e2e/invite_test.go`):
```sh
hack/dev-certs.sh <certs-dir>    # regenerate certificates from before v0.5.0: the intermediate CA must permit "invite"
KP_INVITES=1 hack/dev/docker-lab.sh install <kubeconfig> <certs-dir> <image-ref>   # CRDs + invite.enabled=true
hack/dev/docker-lab.sh forward <kubeconfig>                                        # separate terminal, keeps running
KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig> KUBE_PULSE_E2E_CERTS=<certs-dir> \
KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
go test -tags e2e -run 'TestInvitationEndToEnd|TestSerialRevocationEndToEnd' -v ./test/e2e/
```
The tests only write to the context `admin@docker-lab`, use a new person `e2e-<random>` per run and clean up invitations, binding and revocations themselves. The port-forward reaches only one of the agent replicas.

CLI:
```sh
kubepulse login  --issuer https://host.docker.internal:8443/realms/kube-pulse --oidc-ca ~/kube-pulse-dev/server-ca.crt
kubepulse enroll --addr localhost:9443 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
# (enroll starts the fresh login itself; without a previous login, also pass --issuer)
kubepulse watch  --addr localhost:9090 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
```

```sh
hack/dev-certs.sh ~/kube-pulse-dev keycloak <sub>
POD_NAMESPACE=kube-pulse kube-pulse-agent --kubeconfig ~/.kube/docker-lab \
  --tls-cert ~/kube-pulse-dev/tls.crt --tls-key ~/kube-pulse-dev/tls.key \
  --client-ca ~/kube-pulse-dev/ca.crt --oidc-config ./issuers.yaml \
  --enroll-ca-cert ~/kube-pulse-dev/enroll-ca.crt --enroll-ca-key ~/kube-pulse-dev/enroll-ca.key \
  --oidc-ca ~/kube-pulse-dev/server-ca.crt
```

Note: The `device.crt` from `hack/dev-certs.sh` has its own key and only works with `dpop: optional`; with `required` the CSR must come from the key of the login token (CLI: `<store>/device.key`).

Against test clusters, always work with a dedicated kubeconfig or an explicit context, never with whichever one is currently active.

## History (`ListEvents`)

`ListEvents` on the pulse port returns the history of this replica's colour changes (newest first, at most 200 entries and 7 days, optionally from `since`; with `include_node_events` also nodes that come and go). Protected like `GetPulse`: mTLS, DPoP binding, RBAC `get pulses` and one audit line per call. Read-only, no new permissions. The data corresponds to the reasons in the pulse (nodes not ready, crashing pods). Before the first pulse the agent answers with `Unavailable`.

## Push settings (`GetPushConfig`)

`GetPushConfig` on the pulse port returns what the app needs to subscribe to push at the relay: `relay_url`, `cluster_id`, `subscribe_key` (signs subscribe and unsubscribe requests) and `detail_key` (decrypts the details in the push). **Never** `push_key` or `report_key` – with these a status could be forged; they do not leave the agent. Protected like `GetPulse`: mTLS, DPoP binding, RBAC `get pulses` and one audit line per call; no new permissions. Push off → `FailedPrecondition`; agents older than 0.5 → `Unimplemented`. Flow: [architecture.md → Push](architecture.md#push).

## Cluster settings (`GetClusterSettings`, `SetClusterSettings`)

Join grace and maintenance grace of the nodes. Every admitted device may read them, only an OIDC device may change them (otherwise `PermissionDenied`), at most 10 times per minute and replica. The agent writes nothing to the cluster; with push, the values are stored sealed at the relay ([architecture.md](architecture.md#nodes-come-and-go)).

## Audit log

One line per call (`audit=true`, `method`, `peer`, `cert_serial`, `issuer`, `sub`, `username`, `result`, `duration_ms`, `dpop`). `dpop=bound|unbound|unchecked`: `bound`: token bound to the key; `unbound`: token without a valid binding (admitted without `cnf` under `optional`, otherwise together with the rejection); `unchecked` if the check was not reached (on the pulse API also if RBAC denies after the check has passed). Rejections additionally carry `reason` (only in the log, never sent to the client) and `cert_issuer`/`cert_sub` from the device certificate. Tokens and claims are never logged.

## Limits

The values apply to the pulse port (`:9090`); the enrollment port (`:9443`) differs as listed below.

Message max. 4 KiB, headers max. 16 KiB, max. 1024 concurrent connections in total and 64 per source IP or IPv6 /64 network (`--max-conns-per-ip`; a single source cannot take all slots), 16 streams per connection, keepalive every 30 s at the earliest, connection max. 1 h (+5 min grace), handshake max. 5 s. **Behind a layer 4 load balancer that does not preserve the client IP**, all clients share one source IP: then preserve the client IP (e.g. `externalTrafficPolicy: Local`), or raise `--max-conns-per-ip` and set connection limits per client at the load balancer. Behind a reverse proxy with TLS passthrough: `--proxy-protocol-from` (as of v0.7.0), then the address from the PROXY line counts; the line is mandatory for the listed networks, is waited for at most 5 s (at most 256 connections in this state at the same time) and is not read from any other sender. Rate limit: 10 failed attempts per device certificate (fingerprint) per minute, also with parallel calls. Discovery of a failed issuer at most every 30 s, JWKS reload at most every 30 s.

**Enrollment port:** message max. 13 KiB (CSR plus the optional ID token), 4 streams per connection, unary calls only, connection max. 5 min (+30 s grace), closed after 1 min idle. Headers, handshake, keepalive and connection counts are the same as on the pulse port, counted separately. Rate limit: 30 calls per IP and minute (`--enroll-rate-per-ip`) and 10 enrollments per person and hour, both per replica; redeeming invitations has its own budget per IP. All values with their source: [architecture.md](architecture.md#limits).
