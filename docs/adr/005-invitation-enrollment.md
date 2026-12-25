# ADR-005: Enrollment by invitation (without an OIDC provider)

**English** · [Deutsch](005-invitation-enrollment.de.md)

Status: accepted · Date: 2026-12-11 · Decided by: Marco

## Context

Until now, everyone who wants to see a cluster in the app needs an OIDC provider (Keycloak, Zitadel) with a configured client ([ADR-003](003-device-enrollment.md)). People trying kube-pulse on their own clusters usually have only a kubeconfig. Setting up the provider is the hurdle.

Goal: whoever has a kubeconfig invites people by link or QR code. Each person gets their own name and their own rights (Kubernetes RBAC), and access can be revoked per person and per device. OIDC stays unchanged and runs alongside in the same cluster.

## Decision

- **The invitation is an object in the cluster.** Its own CRD `invitations.kubepulse.io` (namespaced, in the agent's namespace, version `v1alpha1`). The object holds only the SHA-256 of the code; the code (256 random bits) is in the link and nowhere else. The CLI `kubepulse invite` creates the invitation and (without `--no-binding`) the ClusterRoleBinding for the user `invite:<person>`. The invitation works exactly once and is valid for 15 minutes by default, 24 hours at most.
- **The agent gets exactly one narrow write right:** `update` on `invitations/status`, in its own namespace, otherwise only `get`/`list`/`watch` on `invitations`. It may not create, delete or patch invitations. This is a **deliberate, bounded exception** to [ADR-001](001-project-context.md), which says that the app is read-only monitoring, that the agent does nothing that may happen only once, and that it therefore needs no write access. Reasons: redemption stays one-time even with two replicas, because of two simultaneous status changes with the same `resourceVersion` Kubernetes accepts only one (no `Patch`, no retry on conflict). And the redeemed invitation remains as the entry for exactly this device.
- **Certificate and entry instead of a token.** On redemption (`RedeemInvitation` on the enrollment port, without a client certificate) the agent checks the rate limit, invitation, expiry, code (constant time) and RBAC for `invite:<person>`. It signs the certificate, writes the status first (fingerprint, device ID) and only then hands out the certificate. The certificate (30 days at most, never beyond the end of the enrollment CA) carries the URI `kubepulse-invite://invite/<person>/<device id>`; for this the enrollment CA must permit the URI host `invite` (`hack/issue-enrollment-ca.sh`), and `invite` is reserved and cannot be used as an OIDC issuer name. Calls from invited devices come **without a token**. On every call the agent checks: certificate valid, the device's entry present and redeemed (from the local watch, no API call), the entry names exactly this certificate, RBAC for `invite:<person>` (60-second cache). A call with an invitation certificate **and** a token is rejected.
- **Renewal in two steps.** `RenewDevice` (mTLS port) issues a new certificate when less than 20 days of validity remain, only with a new key, at most once every 10 minutes per device and replica. The agent records it as "pending". On the first call with it, it becomes the current one and the old one is no longer valid. If the response is lost, the old one stays valid; nobody is locked out.
- **Revocation by deleting the entry.** `kubepulse invite revoke <person> [--device ID | --id INVITATION]` deletes entries; without `--device`/`--id` it also deletes the binding, but only if the CLI created it (label). The agent ends the device's open streams as soon as its watch sees the deletion, and rejects every further call.
- **Blocking individual certificates for any device.** `kubepulse device revoke <serial>` creates a `revocations.kubepulse.io` object (it expires after `--valid`: 30 days by default, 90 at most, independent of the certificate; a short `--valid` lifts the block on a certificate that is still valid). The agent only reads it. This also applies to OIDC devices; the CRD and the read right are always part of the chart, regardless of `invite.enabled`.
- **Agent without OIDC.** With `--invites` (chart: `invite.enabled`) the issuer list may be empty. The agent starts only if its enrollment CA permits the host `invite`.

## Rejected

- **ServiceAccount token in the QR code (B):** real cluster access in the QR code.
- **Agent as its own token issuer (C):** too much attack surface.
- **Agent strictly read-only, the CLI binds the device with a confirmation code:** inviting someone remotely would become cumbersome.
- **Secrets or ConfigMaps instead of a CRD:** the write right could not be limited to invitations; it would apply to all objects of that kind in the namespace.
- **The agent may delete invitations** (first agreement): the entry would then disappear after redemption, and neither "redeemed when" nor blocking a single device after a renewal would be possible. `update` on the status is just as narrow and does both.

## Consequences and risks

- **Until it is redeemed, the QR code is a key.** Whoever redeems the link before the person does is that person; the real person fails ("invalid or already used"). Countermeasures: short validity, one-time use, `kubepulse invite list` shows the redemption, the operator revokes. Send the link only over a channel you trust.
- **Whoever may create invitations hands out identities.** For a name that already has a binding, `create` on `invitations` in the agent's namespace is enough. Grant this right sparingly.
- **`update` on `invitations/status` is equivalent to granting access.** Whoever has it can enter the fingerprint of a certificate they built themselves (provided it is signed by the enrollment CA) or mark an invitation as redeemed. The chart gives it only to the agent. Admins and other services do not get it.
- **A compromised agent** can mark invitations as redeemed (a nuisance) and issue certificates. It could do the latter before: it holds the enrollment CA. What is new: a certificate it issues no longer needs a token if it writes the certificate's fingerprint into the status of an existing invitation object. It still cannot create invitations, so it cannot invent new names either, and RBAC for `invite:<person>` decides on the rights (a person without a binding sees nothing).
- **First CRDs in the chart.** Helm installs CRDs only on the first installation and never updates them. Before `helm upgrade`, apply the two files from `crds/` by hand ([deploy.md](../deploy.md#crds-on-install-and-upgrade)). If the revocation CRD is missing, the agent checks no revocations (warning in the log); if the invitation CRD is missing, invitations are "unavailable".
- **Clocks.** The signer sets `NotBefore` back by one minute. If a replica's clock is more than one minute slow, it rejects a fresh certificate as not yet valid. Use NTP on the nodes.
- **Two replicas.** Each replica has its own watch. For a moment after redemption or renewal (the window is closed about 2 minutes after issuance) the other replica may not see the entry yet and answers "unavailable"; the app then shows "No connection" (detail view: "The agent cannot be reached right now.") and tries again.
- **Revocation takes effect immediately on a replica with a current watch,** and on a replica cut off from the API at the latest 5 minutes after it has noticed the loss of its connection to the Kubernetes API (a silently hanging watch is only noticed when the client aborts it; after that the replica answers "unavailable", never "access").
- **Not protected:** there is no second factor (no MFA) on the invitation. A device that is not opened for more than 30 days needs a new invitation (renewal only happens while the app is open). A copied device key (the key lives in the Secure Enclave or Keystore and cannot be exported) could be used to renew; the real device then loses access. The audit log then shows `device renewal` and `promote` entries of the same device from an unfamiliar address; `replaced_pending=true` appears only if a certificate that was already pending was overwritten in the process. `device revoke` blocks a certificate, not a person. Invited people have no groups; rights are tied to the name. A cluster admin can bypass all of this; that is outside this model.

## Addition: hardening in the same release

The ID token's `at_hash` is checked during OIDC enrollment if the ID token carries an `at_hash`, and only on the path where the ID token is used at all (access token without `auth_time`); multiple `authorization` headers on the enrollment port are rejected with their own audit reason; the Android app explicitly forbids plaintext (Network Security Config; the trust path through the server CA from the link is unaffected). Details: [security-grpc.md](../security-grpc.md).
