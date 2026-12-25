# ADR-003: Automatic device enrollment through an intermediate CA

**English** · [Deutsch](003-device-enrollment.de.md)

Status: accepted · Date: 2026-12-06 · Decided by: Marco

## Context

Since ADR-002 every call needs a device certificate and an OIDC token of the same person. Until now Marco issued every certificate by script with the offline CA, every 30 days. For apps this is not workable in everyday use.

## Decision

- **Option B:** after the login the agent issues device certificates itself (`EnrollService`, its own port `:9443` with server TLS). It uses an **intermediate CA** for this (90 days, pathlen 0, only `clientAuth`, name constraints on the issuers). The **root CA stays offline** and signs only intermediate CAs.
- A device can only be enrolled with a **fresh interactive login** (`auth_time` ≤ 5 min). An **MFA requirement** (`acr`) can be turned on per issuer.
- The identity in the certificate comes only from the token. The pulse API requires a chain through the intermediate CA.
- The limit of 10 enrollments per person and hour applies per replica. For a cluster-wide counter the agent would need write access, and it is meant to only read.

## Rejected

- A: Marco signs every enrollment by hand. The most secure option, but not workable in everyday use.
- C: an app without a device certificate. Contradicts "security first".
- Root CA in the cluster. A break-in there would not be contained (no limits on lifetime or names).

## Consequences

- Whoever compromises the cluster can issue certificates. But these are only useful together with a valid token of exactly that person.
- A stolen token is useful for enrolling a device only within 5 minutes after a real login, and with `enrollAcr` only with MFA as well.
- Users sign in again about once a month to renew their certificate.
- The intermediate CA must be renewed about every 60 days (`hack/issue-enrollment-ca.sh`).
- Device certificates from v0.1.0 become invalid immediately with the upgrade; the devices enroll again.
- If the enrollment port fails, the whole agent stops with an error, as with the pulse API.
- Possible later: a revocation list for individual device serial numbers. Until then, access is blocked through the person (IdP or RBAC). *Added:* since v0.5.0 there is `kubepulse device revoke <serial>` ([ADR-005](005-invitation-enrollment.md)); it blocks a certificate, not the person.

## Addition 2026-12-07: DPoP

### Attack

A token alone did not bind the enrollment to a device. Anyone who captured a token within the 5 minutes after a real login (log, proxy, malicious server the app sends the token to) could submit their own CSR with it and obtain a valid device certificate for that person's identity.

### Decision

- Tokens are bound to a **device key** (`cnf.jkt`) by DPoP (RFC 9449). The agent requires this per issuer with `dpop: required` (default).
- **Enrollment:** `cnf.jkt` must equal the RFC 7638 thumbprint of the CSR key. The CSR signature proves possession. Otherwise `PermissionDenied` ("token not bound to device key").
- **Pulse API:** `cnf.jkt` must equal the thumbprint of the key in the mTLS client certificate. Otherwise `Unauthenticated` ("token not bound to device key").
- Any `cnf` present must always carry a valid `jkt`, also with `optional`. The check runs after token and CSR validation and before RBAC. The audit log records `dpop=bound|unbound|unchecked` (`bound`: token bound to the key; `unbound`: no valid binding, allowed with `optional` and no `cnf`, otherwise logged together with the denial; `unchecked`: check not reached, on the pulse API also when RBAC denies after a passed check).
- The agent does not verify DPoP proof JWTs. Possession follows from the CSR signature or mTLS.
- App: one Secure Enclave key per issuer, shared by that issuer's clusters. CLI: one device key per store (0600), created before the login and reused. The CLI never sends a stored token to another issuer.

### Residual risk

- **`dpop: optional`** (Keycloak < 26.4, Zitadel without DPoP, see [zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)): a captured token can be replayed to enroll someone else's device. The app warns; the CLI requires `--allow-unbound-token` and warns on every use.
- A malicious server can forward a user's bound token and CSR to real agents. This only yields a certificate for the user's own key (worthless to the attacker), but consumes enrollment limits and creates audit entries.
- **Breaking change:** tokens without `cnf` are rejected after the upgrade. Order: (1) update app/CLI (they always send DPoP proofs; Keycloak ≥ 26.4 then binds even without the client setting), (2) switch the Keycloak client to "Require DPoP bound tokens" (doing this earlier locks out old app/CLI versions), (3) update the agent. During steps 1–2 tokens of updated clients are already bound and old agents accept them (see `docs/deploy.md`).
