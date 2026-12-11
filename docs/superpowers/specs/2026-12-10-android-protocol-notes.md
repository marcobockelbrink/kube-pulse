# Android client: protocol reference

Extracted on 10.12.2026 from the iOS app and the Go agent so the Android
client can be built without reading Swift. `K/` = `apps/ios/KubePulseKit/Sources/KubePulseKit/`.
When this file and the source disagree, the source wins.

## 1. Setup link `kubepulse://add?...`

Built by `internal/setuplink/setuplink.go` (`kubepulse setup-link --qr`), parsed by `K/SetupLink.swift:34-73`. Carries no secret.

`kubepulse://add?v=1&name=<pct>&addr=<host:port>&enroll=<host:port>&issuer=<https URL>&client=<id>&ca=<base64url(DER)>`

**Canonical:** accepted only if re-building from decoded fields yields identical bytes (compare bytes, not strings – U+212A trap).
- Parameter order exactly `v,name,addr,enroll,issuer,client,ca`.
- Values UTF-8; every byte outside `A-Za-z0-9-_.~` as uppercase `%XX`.
- Raw `+`, space, non-ASCII, lowercase hex, `#`, `?`, duplicate/unknown params, base64 padding → error `param`.

| Field | Rule |
|---|---|
| whole link | ≤ 4096 bytes (`length`) |
| `v` | `"1"` |
| `name` | 1–64 Unicode scalars, no control/format/line/paragraph separators, ≥ 1 non-whitespace |
| `addr`, `enroll` | `host:port`; IPv6 bracketed `[::1]:port`; no zones, no IPv4-mapped IPv6; port 1–65535, no leading zero; DNS labels 1–63 of `[A-Za-z0-9-]`, not starting/ending `-`, total ≤ 253, last label not all digits |
| `issuer` | `https://` only, no query/fragment/userinfo, path = unreserved + `/`, no trailing `:`, host like `addr` |
| `client` | 1–128 of `[A-Za-z0-9._-]` |
| `ca` | unpadded base64url of one DER cert, X.509, BasicConstraints CA:true |

Error keywords `v, name, addr, enroll, issuer, client, ca, param, length`; message `setuplink: <kw>: <detail>`.
Fixtures: `testdata/setuplink/cases.json` (12 valid, 63 invalid; `expect` with `caSHA256` or `error` keyword) – port as JVM tests.
QR: same string. Android: intent filter scheme `kubepulse`, host `add`, plus in-app QR scanner.

## 2. OIDC login and DPoP (`K/OIDC.swift`, `K/TokenManager.swift`, `K/DPoP.swift`)

- **Discovery:** GET `<issuer without trailing />/.well-known/openid-configuration`; `issuer` must equal configured string exactly; if `code_challenge_methods_supported` present it must contain `S256`; authorization, token, revocation endpoints https.
- **Authorize:** `response_type=code`, `client_id`, `redirect_uri`, `scope=openid offline_access`, `state`, `code_challenge`, `code_challenge_method=S256`, `dpop_jkt=<jkt>`; new device login adds `prompt=login&max_age=0` (always, `Production.swift:140-175`). `state`, verifier: 32 random bytes base64url; challenge = b64u(SHA256(verifier)).
- **Redirect URI:** `io.github.marcobockelbrink.kubepulse:/oauth/callback` (one slash, no host). Match scheme, empty host, exact path; constant-time `state` compare; `error=` surfaced; `code` required. Same string must be registered at the IdP – reuse it on Android.
- **Code exchange:** POST form to token endpoint: `grant_type=authorization_code`, `code`, `code_verifier`, `redirect_uri`, `client_id` (public client). Form encoding leaves only `A-Za-z0-9-._~` unescaped.
- **Refresh:** `grant_type=refresh_token`, `refresh_token`, `client_id`; keep old refresh token if none returned.
- **Revoke (RFC 7009):** `token`, `token_type_hint=refresh_token`, `client_id`, with DPoP proof; no revocation endpoint → local logout only.
- **Token response:** `access_token` required; `expires_in` > 0, capped 86400. `token_type` `DPoP` = bound; `Bearer`/missing = unbound (rejected unless user consented per issuer, `notSenderConstrained`); anything else invalid. A bound session never silently becomes unbound.
- **HTTP hardening:** never follow redirects; no cookies/cache; https only; errors never contain tokens.
- **Token handling:** stored per issuer (`token.<issuer>`, consent `unbound.<issuer>`); refresh when < 60 s left; one refresh in flight per issuer; forced refresh ≤ 2 per 60 s per issuer; `invalid_grant`, issuer mismatch, non-https, `invalid_client`, `unauthorized_client` end the session; network errors keep tokens. gRPC uses the **access token**; ID token for a display name (unverified in the app) and, on enroll, as the fresh-login proof the agent verifies.
- **DPoP proofs only for token-endpoint POSTs** (code exchange, refresh, revoke) – not discovery, not gRPC.
  - Header `{"alg":"ES256","typ":"dpop+jwt","jwk":{"crv":"P-256","kty":"EC","x":b64u,"y":b64u}}`.
  - Claims `{"htm":"POST","htu":"<token URL without query/fragment>","iat":<floor seconds>,"jti":b64u(16 random bytes)}`, `nonce` only on retry.
  - JSON sorted keys, no slash escaping; input `b64u(header).b64u(claims)`.
  - Signature ECDSA P-256 SHA-256, **DER → raw r‖s (64 bytes, each left-padded to 32)**.
  - 400/401 with `error=use_dpop_nonce` + `DPoP-Nonce` header → retry exactly once with `nonce` (1–512 visible ASCII, no `"` or `\`).
  - `jkt` = RFC 7638: b64u(SHA256(`{"crv":"P-256","kty":"EC","x":..,"y":..}`)), x/y 32 bytes left-padded. Vector: `testdata/dpop/thumbprint.json`.
- **Agent side:** never verifies DPoP proofs; compares token `cnf.jkt` with the thumbprint of the CSR key (enrollment) or the mTLS client-cert key (pulse API). ⇒ **one non-exportable P-256 key per issuer** serves `dpop_jkt`, CSR and mTLS (iOS: `DeviceIdentity.swift:84-96`).
- **Fresh login for enrollment:** `auth_time` within 5 min (+30 s skew); refresh keeps the old `auth_time` ⇒ enroll with the token from the interactive login. Optional `acr` per issuer.
- RBAC: SubjectAccessReview `get` on `pulses.kubepulse.io`.

## 3. Enrollment – gRPC `kubepulse.v1.EnrollService/EnrollDevice` on `enroll`

- TLS 1.3, server auth only, ALPN h2; unary; client timeout 30 s, `waitForReady=false`.
- Request `csr_der` ≤ 4 KiB, optional `id_token` (ID token of the same interactive login, ≤ 8 KiB; fresh-login proof when the access token has no `auth_time`, RFC 9068/Zitadel); metadata exactly one `authorization: Bearer <access token>`.
- CSR: EC P-256, `ecdsa-with-SHA256`, self-signed, empty subject, no attributes (`K/CSR.swift`).
- Response `certificate_chain_der = [leaf, enrollment CA]`, `not_after`; both required.
- Leaf: CN `kube-pulse device`, URI SAN `kubepulse://<issuer short>/<sub>`, EKU clientAuth, 30 days (capped by CA). Check leaf public key == device key, else `invalidChain`.
- Store `{chainDER, notAfter}` per cluster (not secret). No renewal RPC: re-enroll with fresh login and same key; prompt at day 20; ≥ notAfter → `deviceExpired`.
- Errors: `ResourceExhausted` (rate), `Unauthenticated` (stale login/bad token), `PermissionDenied` (not bound, acr, RBAC), `InvalidArgument` (CSR), `Unavailable` (IdP/CA).

## 4. gRPC `kubepulse.v1.PulseService` on `addr`

- TLS 1.3 minimum (drop if lower), ALPN h2, mTLS. **Client must send `[leaf, enrollment CA]`** (server requires chain length ≥ 3).
- Trust anchors: only the setup-link `ca`, no system CAs, full verification including hostname (SAN DNS or IP against the `addr` host, not the resolved IP). Authority/SNI = host from `addr` (IPv6 bracketed in authority).
- Metadata: only `authorization: Bearer <access token>` (one header). No DPoP header.
- Errors: `Unauthenticated` (token missing/expired/not bound), `PermissionDenied` (mismatch/RBAC), `Unavailable` (IdP/kube down, no pulse yet), `ResourceExhausted` (> 10 failed attempts/min/cert).
- Server limits: streams re-authenticated every 5 min; end at token expiry (`Unauthenticated` "token expired") or after 1 h (`Unavailable`); keepalive ≥ 30 s, `PermitWithoutStream=false` ⇒ client keepalive must not be shorter.

**Watch loop (`K/PulseWatcher.swift`):**
- Per attempt: fetch token, new channel, `WatchPulse`, `waitForReady=false`, no deadline.
- Backoff 1 s doubling to 30 s, ±20 % jitter; reset only after ≥ 1 pulse and no pending forced-refresh attempts.
- Any error → `noConnection` immediately (never keep last green).
- Stall: no pulse for `2*interval + 10 s` (interval from pulse, fallback 30 if ≤ 0, cap 300) → cancel, reconnect.
- Classification: token refresh fails → `loginRequired`; no/expired chain or key mismatch → `deviceExpired`; RPC `Unauthenticated` → forced refresh then retry; `PermissionDenied` → `notAuthorized`, stop until user restarts; else `noConnection` with backoff.
- Forced-refresh budget: 2 per 60 s of stable stream (refills after ≥ 60 s stream from first pulse, monotonic clock). No pulse yet: first rejection retries immediately with refreshed token; rejected again or budget gone → `loginRequired`.
- Generation counter: stale loops never set state after stop/restart.

**GetPushConfig:** returns `relay_url`, `cluster_id`, `subscribe_key` (32 B), `detail_key` (32 B). `FailedPrecondition` = push off, `Unimplemented` = agent too old. (iOS does not call it yet.)

**Pulse fields:** `timestamp`, pod and node counts, `status` (GREEN/YELLOW/RED), `not_ready_nodes` (≤ 20), `crashing_pods` (≤ 20), `pods_crashing`, `interval_seconds`, `agent_version`.

## 5. Traffic light (`K/Light.swift`)

- Severity `red > yellow > grey > green`; overall = worst of all clusters, `grey` if none.
- Stale: `age = now - receivedAt` (local receive time); stale if `age > 2*interval + 10 s` or `age < -5 s`.
- `live` + stale → grey; GREEN/YELLOW/RED → green/yellow/red; UNSPECIFIED → grey; `noConnection`, `loginRequired`, `deviceExpired`, `notAuthorized` → grey.

## 6. Demo mode (`apps/ios/KubePulse/Support/DemoScenario.swift`, `DemoDriver.swift`, `Views/DemoBanner.swift`)

- In memory only: no network, no keystore, no device keys; separate settings, reset on start.
- Clusters `Produktion`, `Staging`, `docker-lab`; addresses `<lower name>.example.org:9090`/`:9443`; issuer `https://login.example.org/realms/kube-pulse`, client `kube-pulse`, signed in as `alice`; enrolled 3/4/8 days ago, cert 30 days.
- Pulse base: `interval_seconds=15`, `agent_version="0.4.0"`, `pods_total = pods_running`.
- Start: Produktion RED (5/6 nodes, 487 pods, `worker-4` KubeletNotReady since now-180 s, received 6 s ago); Staging YELLOW (3/3 nodes, 212 pods, `pods_crashing=25`, pod 0 `payments/api-7f9c4d8b6-x2kqp` 14 restarts, rest `monitoring/metrics-exporter-5b7d9-<n>` with `max(1,14-n)` restarts, crash time `now-60*(22-n)` s, received 4 s ago); docker-lab GREEN (4/4 nodes, 96 pods, received 8 s ago).
- Script every **75 s**, cycle of 6: Staging → green; Produktion → green; docker-lab lost (grey); docker-lab back (green); Staging → yellow; Produktion → red. Every 5 s refresh `receivedAt` of live pulses.
- Banner always on top: „Demo · erfundene Daten“ / “Demo · made-up data”, actions „Eigenen Cluster hinzufügen“ (ends demo, opens add cluster) and „Beenden“.
- Demo guards: key creation fails, login cancelled, enroll not connected.

## 7. Persisted data

- Cluster (not secret): `id` (UUID), `name`, `addr`, `enrollAddr`, `issuer`, `clientID`, `serverCADER`, `enrolledAt`, `deviceNotAfter`, `signedInAs` (display).
- Secret/protected: device private key (one per issuer, alias from first 16 bytes of SHA-256(issuer) hex), tokens per issuer + unbound consent, chain per cluster. Fresh install (no cluster file) wipes key material first. Excluded from backup.

## 8. Android replacements for iOS-only parts

- Secure Enclave → Android Keystore `EC secp256r1`, `PURPOSE_SIGN`, `SHA-256`, StrongBox if available; `SHA256withECDSA` returns DER (convert for DPoP).
- Network.framework identity → custom `X509ExtendedKeyManager` returning `[leaf, enrollmentCA]` and the Keystore `PrivateKey`; verify early that Conscrypt does TLS 1.3 client auth with a Keystore EC key (API 29+).
- Agent accepts only P-256 (CSR and `cnf.jkt`); DPoP alg ES256 only.
- grpc-swift → grpc-okhttp with own `SSLSocketFactory`/`TrustManager`, authority = address host.
- `ASWebAuthenticationSession` → Custom Tabs (AppAuth or manual flow).

## 9. Vectors and helpers

- `testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json`, `testdata/push/vectors.json` (HKDF keys, cluster_id, status + subscription signatures, details blob).
- Relay signing: `hex(HMAC-SHA256(key, METHOD\nPATH\nTIMESTAMP\nhex(SHA256(body))))`, headers `KP-Timestamp`, `KP-Signature`, ±300 s (`internal/pushproto/pushproto.go:102`). API: `docs/relay-openapi.yaml`.
- Go helpers usable as a harness for emulator tests: `internal/auth/authtest/provider.go` (HTTPS ES256 OIDC provider verifying DPoP), `internal/auth/authtest/certs.go` (PKI), `test/e2e/enroll_test.go`.

## Risks

1. One key for DPoP, CSR and mTLS; Keystore invalidation ⇒ re-enroll.
2. Enrollment CA must go in the TLS handshake; Conscrypt TLS 1.3 client auth with Keystore EC keys must be proven early (spike).
3. Enroll with the interactive-login token (fresh `auth_time`), never a refreshed one.
4. IdP must accept the redirect URI and DPoP.
5. Private CA trust with mandatory hostname check, not an SPKI pin.
6. Streams end at 1 h or token expiry; forced-refresh budget.
7. Client keepalive ≥ 30 s.
8. Push client side is new work on both platforms (iOS push app side is still open).
