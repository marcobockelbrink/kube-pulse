# Operations: image and Helm chart

**English** · [Deutsch](deploy.de.md)

The agent runs as a Deployment in the cluster it monitors. It only reads
(pods, nodes, rollouts, node metrics and expiry dates of the core certificates, no Secrets; the only exception: with invitations it writes the status of
`invitations`, see [Invitations](#invitations-sign-in-without-oidc)) and checks on every call, with a SubjectAccessReview, whether the
person may see the pulse. Layers of protection: see `docs/security-grpc.md`.

## Image

`ghcr.io/marcobockelbrink/kube-pulse`, built by `.github/workflows/image.yml`:

| Event | Tags |
|---|---|
| Push to `main` | `sha-<7 characters>`, `main` |
| Tag `vX.Y.Z` | `X.Y.Z` |
| Pull request | build and test only, no push |

Base `gcr.io/distroless/static-debian13:nonroot` (by digest), static
binary, `linux/amd64` + `linux/arm64`, runs as UID 65532, no shell.

The build version (`VERSION`, from `docker/metadata-action`: `X.Y.Z` or
`sha-…`) goes into the binary through `-ldflags`; the agent reports it in the pulse
(`agent_version`), and the app shows it per cluster.

Verify the signature and SBOM before use:

```sh
cosign verify ghcr.io/marcobockelbrink/kube-pulse@sha256:<digest> \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/.github/workflows/image.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify-attestation --type spdxjson … (same identity options)
```

The identity is restricted to `main` and version tags, so images from
other refs are rejected.

In the chart, set the image by digest (`image.digest`), not by tag.

## Create the secrets

The chart creates **no** keys. Create them in the namespace first:

```sh
kubectl create namespace kube-pulse
kubectl label namespace kube-pulse pod-security.kubernetes.io/enforce=restricted
# tls.crt = server certificate, followed by the server CA (for v2 setup links)
cat server.crt server-ca.crt > tls.crt
kubectl -n kube-pulse create secret tls kube-pulse-tls --cert=tls.crt --key=tls.key
kubectl -n kube-pulse create secret generic kube-pulse-client-ca --from-file=ca.crt=client-root-ca.crt
# optional: device enrollment (intermediate CA, see hack/issue-enrollment-ca.sh)
kubectl -n kube-pulse create secret tls kube-pulse-enroll-ca --cert=enroll-ca.crt --key=enroll-ca.key
# optional: private CA of the OIDC issuers
kubectl -n kube-pulse create secret generic kube-pulse-oidc-ca --from-file=ca.crt=idp-ca.crt
```

The root CA for devices stays offline; only the intermediate CA is in the cluster
(90 days, renew every ~60 days).

## Install

```sh
helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
  --version 1.6.1 -n kube-pulse -f my-values.yaml
```

Since 0.8.0 the chart is an OCI package in the GitHub registry
([package page](https://github.com/marcobockelbrink/kube-pulse/pkgs/container/charts%2Fkube-pulse)),
so there is no need to clone the repo. Like the images, it is signed with cosign keyless:

```sh
cosign verify ghcr.io/marcobockelbrink/charts/kube-pulse:1.6.1 \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/\.github/workflows/release\.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The `kubepulse` CLI is attached as a ready-made binary to every
[release](https://github.com/marcobockelbrink/kube-pulse/releases/latest) (macOS, Linux,
Windows; amd64 and arm64), along with `kubepulse_<version>_SHA256SUMS`. Verify its origin and
unpack it, for example on macOS with Apple silicon:

```sh
gh attestation verify kubepulse_1.6.1_darwin_arm64.tar.gz --repo marcobockelbrink/kube-pulse
tar -xzf kubepulse_1.6.1_darwin_arm64.tar.gz
sudo install kubepulse_1.6.1_darwin_arm64/kubepulse /usr/local/bin/
```

`kubepulse --version` prints the version of the binary (from 1.1.0; own builds: `dev`).

The binaries are not notarized by Apple: if you download the archive in a browser on
macOS, clear it once before unpacking
(`xattr -d com.apple.quarantine kubepulse_1.6.1_darwin_arm64.tar.gz`); this is not needed when you
download with `curl` or `gh release download`. From source (in a clone of the repo):
`go install ./cmd/kubepulse`.

| Value | Default | Meaning |
|---|---|---|
| `replicaCount` | `2` | Replicas; the PDB keeps `podDisruptionBudget.minAvailable` (1) |
| `image.repository` / `tag` / `digest` | GHCR / appVersion / empty | The digest takes precedence |
| `tls.secretName` | – (required) | Server certificate |
| `clientCA.secretName` | – (required) | Root CA for devices |
| `enrollCA.secretName` | empty | Intermediate CA; empty = port 9443 closed |
| `invite.enabled` | `false` | Sign-in by invitation (needs `enrollCA.secretName`), see [Invitations](#invitations-sign-in-without-oidc) |
| `oidcCA.secretName` | empty | Private CA of the issuers |
| `issuers` | – (required, except with `invite.enabled`) | Like `deploy/examples/issuers.yaml` |
| `maxConnsPerIP` | `64` | Connections per source IP |
| `enrollRatePerIP` | `30` | Enrollments per IP and minute, **per replica** |
| `proxyProtocol.trustedCIDRs` | `[]` | Networks of the reverse proxy in front of the agent, see [Behind a reverse proxy](#behind-a-reverse-proxy-proxy-protocol) |
| `service.type` | `ClusterIP` | With `LoadBalancer`/`NodePort`, `externalTrafficPolicy` applies (default `Local`, otherwise the per-IP limits only see the node IP) |
| `networkPolicy.enabled` | `true` | Default deny, ingress 9090/9443 |
| `networkPolicy.apiServerCIDRs` | – (required when on) | `kubectl get endpointslices -n default -l kubernetes.io/service-name=kubernetes` |
| `networkPolicy.apiServerPort` | `6443` | Port of the API server |
| `networkPolicy.dnsPorts` | `[53]` | Target ports of CoreDNS (Gardener: `[53, 8053]`) |
| `networkPolicy.idpCIDRs` / `idpPorts` | empty / `[443]` | Destinations of the OIDC issuers; empty = no access to issuers |
| `networkPolicy.ingressFrom` | empty (= anywhere) | List of NetworkPolicyPeer |
| `certificates.kubelet` | `true` | Read kubelet certificates (TLS connection only, nothing is sent), see [Expiring core certificates](#expiring-core-certificates); `false` never dials a kubelet |
| `networkPolicy.nodeCIDRs` | empty | Node addresses for the kubelet check; empty = no egress rule, the app shows "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs" |
| `networkPolicy.kubeletPort` | `10250` | Kubelet port for this egress rule |
| `logLevel` / `pulseInterval` / `lang` | `info` / `30s` / `en` | Log level, interval between measurements, language of the messages |
| `image.pullPolicy`, `imagePullSecrets`, `resources`, `nodeSelector`, `tolerations`, `affinity` | see [`values.yaml`](../deploy/helm/kube-pulse/values.yaml) | As usual in Kubernetes |

Further values are described in their own sections: `push.*` and `networkPolicy.relayCIDRs` ([Push](#push-notifications)),
`metrics.enabled` and `podDetails.images` ([Pod details](#pod-details-and-usage-from-v060)).

**Join grace and maintenance grace** are not chart values. Devices signed in with OIDC set them in the app: how
long a new node (2–60 min, default 10) or a cordoned node (5–240 min, default 30) may be not ready
without turning the traffic light red. With push, the values are stored encrypted at the relay and apply to all replicas;
without push, only to the replica that was addressed, until it restarts.

The replicas find each other through the pod list in their own namespace
(selector from the chart labels, `POD_NAMESPACE` through the Downward API). This needs
no extra RBAC permission, and it lets the history state honestly
since when the replicas have been recording together. Without `POD_NAMESPACE` the
agent does not start: it also reads the device revocations there (`revocations.kubepulse.io`).

The NetworkPolicy only takes effect with a CNI that enforces it (Cilium,
Calico …), not with Flannel. Check before use:

- **Cilium:** by default, `ipBlock` rules do not match nodes and the
  API server (identities `kube-apiserver`, `remote-node`). Either set
  `policy-cidr-match-mode: nodes`, or set `networkPolicy.enabled=false`
  and create a CiliumNetworkPolicy with `toEntities: [kube-apiserver]`.
  Otherwise the agent is cut off from the API server but stays Ready
  (the TCP probe only checks the port).
- **DNS:** the rule allows pods with `k8s-app: kube-dns` in `kube-system`.
  NodeLocal DNSCache (169.254.20.10) or DNS with other labels needs
  its own rule.
- **Issuers:** without `idpCIDRs` the agent cannot reach the OIDC issuers; the
  installation still succeeds, and only login/enrollment fail.

### Gardener

On Gardener shoots (tested with Kubernetes 1.36 and Cilium) the
NetworkPolicy needs two adjustments, otherwise the agent cannot reach the API server
but stays Ready (the TCP probe only checks the port):

- **DNS:** CoreDNS listens on port 8053 (Service 53 → targetPort 8053),
  and NetworkPolicy checks the target port after translation.
  Set `networkPolicy.dnsPorts: [53, 8053]`.
- **API server:** in pods, Gardener sets `KUBERNETES_SERVICE_HOST` to the
  name `api.<shoot>.<project>.internal.<domain>`, which points to the
  load balancer, not to the address from the EndpointSlice. Put the address
  that this name resolves to from inside a pod into
  `networkPolicy.apiServerCIDRs`, with port `443`
  (`networkPolicy.apiServerPort: 443`).
- Cilium already runs there with `policy-cidr-match-mode: nodes`.

```yaml
networkPolicy:
  dnsPorts: [53, 8053]
  apiServerCIDRs: ["203.0.113.10/32"]   # what api.<shoot>… resolves to from inside a pod
  apiServerPort: 443
```

If the load balancer address changes (e.g. after recreating the shoot),
the value must be updated.

### DPoP-bound tokens (migration)

For each issuer the agent requires `dpop: required` (default): tokens must be bound to the device key with DPoP (`cnf.jkt`). **Breaking:** tokens without `cnf` are rejected after the upgrade. Order:

1. Update the app and CLI. They always send DPoP proofs, and Keycloak (≥ 26.4, dev: 26.8.2) binds tokens as soon as a valid proof arrives, even without the client setting.
2. Keycloak: turn on "Require DPoP bound tokens" in the `kube-pulse` client (`dpop.bound.access.tokens`). Do not do this earlier, or it locks out old app/CLI versions (no proof).
3. Update the agent. From then on it rejects unbound tokens.

During steps 1 and 2 the tokens of updated clients are already bound, and old agents still accept them.

```yaml
issuers:
  - name: keycloak
    url: https://sso.example.org/realms/ops
    audience: kube-pulse
    dpop: required   # default
  - name: zitadel
    url: https://zitadel.example.org
    audience: "123456789012345678"
    dpop: optional   # Zitadel does not support DPoP yet
```

Older Keycloak or Zitadel: `dpop: optional` ([zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)). Residual risk: a stolen token can be replayed to enroll a device; the app warns, and the CLI requires `--allow-unbound-token` and warns on every use. Helm rejects `dpop: ""`. Background: [ADR-003](adr/003-device-enrollment.md).

RBAC decides who may read the pulse (`deploy/examples/rbac.yaml`):
verb `get` on `pulses` in the API group `kubepulse.io`.

Health: liveness and readiness are TCP probes on 9090. There is deliberately no
unauthenticated health endpoint.

## Invitations (sign-in without OIDC)

From v0.5.0 a cluster can run without an OIDC provider: whoever has a kubeconfig invites people by link or QR code. The phone redeems the invitation once and receives a device certificate for the user `invite:<person>`; after that, all calls run without a token. OIDC and invitations work side by side in the same cluster. Rationale, permissions and risks: [ADR-005](adr/005-invitation-enrollment.md); checks in detail: [security-grpc.md](security-grpc.md#enrollment-by-invitation-without-oidc).

### Turn on

```yaml
# my-values.yaml
enrollCA:
  secretName: kube-pulse-enroll-ca   # required: the intermediate CA signs the device certificates
invite:
  enabled: true
issuers: []                          # may be empty if only invitations are used
```

`invite.enabled` without `enrollCA.secretName` aborts the chart render. When it is on, the chart also creates: the agent start with `--invites`, a Role with `get`/`list`/`watch` on `invitations` and `update` on `invitations/status` (for the agent only, in its own namespace; no `create`, no `delete`) and the ClusterRole `kube-pulse-viewer` (`get` on `pulses`). If `kube-pulse-viewer` already exists (e.g. created by hand from `deploy/examples/rbac.yaml`), Helm aborts: either delete the ClusterRole first or let Helm adopt it (label `app.kubernetes.io/managed-by=Helm`, annotations `meta.helm.sh/release-name` and `meta.helm.sh/release-namespace`). The name `invite` is reserved and cannot be used for an issuer; the agent does not start if an issuer has that name.

**Re-issue the enrollment CA first.** Device certificates of invited people carry the URI `kubepulse-invite://invite/<person>/<device-id>`. The name constraints of the intermediate CA must permit the host `invite`; older intermediate CAs do not. With `--invites` the agent only starts if its CA permits `invite`, and otherwise states the reason. Re-issue it and replace the Secret:

```sh
hack/issue-enrollment-ca.sh root.crt root.key ./out keycloak zitadel   # issuer names as before
openssl x509 -in out/enroll-ca.crt -noout -text | grep -A3 'Name Constraints'   # must show URI:invite
```

The script requires at least one issuer name. If you have no OIDC provider at all, pass an unused name (it only additionally permits identities `kubepulse://<name>/…`, which the agent never issues without an issuer). Existing OIDC devices stay valid, as with every renewal of the intermediate CA.

**`POD_NAMESPACE`.** The agent reads invitations and revocations in its own namespace and does not start without `POD_NAMESPACE`. The chart sets the variable (Downward API); if you build the Deployment yourself, you must set it.

### CRDs on install and upgrade

The chart ships two CRDs: `deploy/helm/kube-pulse/crds/invitations.kubepulse.io.yaml` and `crds/revocations.kubepulse.io.yaml`. **Helm installs CRDs only on the first install and never updates them on `helm upgrade`** (`--skip-crds` skips them on install too). For an existing release, therefore apply both files **before** upgrading the agent:

If your values pin the image with `image.digest`, first change the digest in your values file to the one of the new version (it is in the release notes). The digest takes precedence: otherwise only the chart is updated and the old agent keeps running.

```sh
base=https://raw.githubusercontent.com/marcobockelbrink/kube-pulse/v1.6.1/deploy/helm/kube-pulse/crds
kubectl apply -f "$base/invitations.kubepulse.io.yaml" -f "$base/revocations.kubepulse.io.yaml"
helm upgrade kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
  --version 1.6.1 -n kube-pulse -f my-values.yaml
```

**Order for an existing installation:** (1) apply the two CRD files (see above), (2) re-issue the enrollment CA with `hack/issue-enrollment-ca.sh` so that it permits `invite`, and update the Secret `enrollCA.secretName`, (3) upgrade the chart and agent, (4) only then set `invite.enabled: true` and run `helm upgrade` again. The agent reads the intermediate CA only at startup: restart the pods after replacing the Secret (`kubectl -n kube-pulse rollout restart deployment/kube-pulse`, unless step 3 restarts them anyway).

What the agent does when a CRD is missing:

- **Revocation CRD missing:** the agent keeps serving (otherwise the upgrade from v0.4.0 would lock everyone out) but checks no device revocations. It warns in the log: `device revocations not enforced: the Revocation CRD is not installed (helm upgrade does not install CRDs; apply the chart's crds/)`. Once the CRD is there, revocations apply from then on. Any other state in which the revocations cannot be read (missing role, API error, timeout) answers all calls with "unavailable".
- **Invitation CRD missing (with `invite.enabled`):** invitations are "unavailable"; redeeming and calls from invited devices fail. Warning in the log: `invitations unavailable: Invitation resources cannot be read (is the Invitation CRD installed and the agent's Role present?)`. OIDC devices are not affected.

### Operation

- **Rate limit on the enrollment port.** Redeeming has its own budget (same value as device enrollment, `enrollRatePerIP`, 30 per minute, per replica) per **TCP peer**. Behind a load balancer that rewrites the source address (SNAT, `externalTrafficPolicy: Cluster`), all phones appear with the same address (IPv6 per /48) and share one budget; the app then reports "Too many attempts". Preserve the client IP, e.g. with `service.externalTrafficPolicy: Local` (chart default for `LoadBalancer`/`NodePort`).
- **Clocks.** The signer backdates the start of validity by one minute. If a replica's clock is more than one minute behind, it rejects a fresh certificate as not yet valid. Keep the node clocks in sync with NTP. The CLI corrects small deviations of its own clock against the API server and shows the stored expiry date.
- **Two replicas.** Each replica has its own watch on the entries. Shortly after redeeming or renewing (the window closes about 2 minutes after issuance; usually seconds are enough), another replica may not see the entry yet and answers "unavailable"; the app shows "No connection" in the list (detail view: "The agent cannot be reached right now.") and tries again. A replica that has lost its connection to the Kubernetes API answers "unavailable" at the latest 5 minutes after it noticed the loss, never "access" (a watch that hangs silently is only noticed when the client aborts it).

### Invite a person

You need an admin's kubeconfig (permissions: see below), the server CA as a PEM file (the CA behind the server certificate, as with `setup-link`) and the addresses at which the phone reaches the agent:

```sh
kubepulse invite anna --name Prod \
  --addr pulse.example.org:9090 --enroll-addr pulse.example.org:9443 \
  --server-ca server-ca.pem --context my-admin-context --qr
```

Output (placeholders in `<…>`; the code is a secret):

```
Invitation inv-k7m2xqeabc for anna created, valid for 15m0s until 2026-12-12 14:30.
Binding kube-pulse-invite-anna → ClusterRole kube-pulse-viewer created.

kubepulse://add?v=3&name=Prod&as=anna&addr=pulse.example.org%3A9090&enroll=pulse.example.org%3A9443&caf=<server CA fingerprint>&inv=inv-k7m2xqeabc.<code>

<QR code>

Note: the link is a secret: it can be redeemed once and only until 2026-12-12 14:30. Give it to anna only.
```

- **The link (and the QR code) is a one-time secret.** Whoever redeems it first is `anna`. It is valid for 15 minutes by default and for 24 hours at most with `--valid` (`--valid 2h`). Send it over a trusted channel; do not leave it in tickets or in chats that many people read.
- **Person:** lower-case letters, digits and hyphen, 1 to 40 characters (`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`). `list` and `revoke` cannot be used as names. Several invitations for the same name are allowed: each one is another device.
- **Binding:** without `--no-binding` the CLI creates the ClusterRoleBinding `kube-pulse-invite-<person>` (role `kube-pulse-viewer`, user `invite:<person>`) with the label `app.kubernetes.io/managed-by=kubepulse-cli`. It does not overwrite an existing binding with different content but aborts.
- **`--no-binding` (GitOps):** the CLI only creates the invitation. The binding comes from the repository, equivalent to what the CLI would otherwise create:

  ```yaml
  apiVersion: rbac.authorization.k8s.io/v1
  kind: ClusterRoleBinding
  metadata:
    name: kube-pulse-invite-anna
  roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: kube-pulse-viewer}
  subjects:
    - kind: User
      apiGroup: rbac.authorization.k8s.io
      name: "invite:anna"
  ```

  Without a binding, the app reports on redeeming that the invitation is fine but that access "has not been granted yet"; once the binding exists, the same link works again (as long as it is valid). Template: `deploy/examples/rbac.yaml`.
- **Whoever may create invitations grants identities:** if the name `anna` already has a binding, `create` on `invitations` in the agent's namespace is enough to set up another device as `anna`. Likewise, `update` on `invitations/status` amounts to access (the chart grants it to the agent only). Give both only to people who would also be allowed to grant RBAC bindings.
- **App version:** the app must know invitations: iOS from build 11 (TestFlight), Android from the version with invitations. Older apps reject a link with `v=3` as invalid ("This is not a valid kube-pulse setup link."). The agent must be v0.5.0 or newer and run with `invite.enabled`, otherwise the app reports that the agent cannot redeem invitations ("too old or invitations switched off").

### List and revoke invitations

```sh
kubepulse invite list [--context C] [--namespace kube-pulse]
```

```
PERSON  INVITATION      STATUS
anna    inv-k7m2xqeabc  redeemed 2026-12-12 14:21, device 3f9a1c07, certificate until 2027-01-11 14:21
ben     inv-p3d5wzhjt2  open until 2026-12-12 15:05
```

`list` deletes expired invitations that were never redeemed and reports how many; it does so only 2 minutes after expiry (clock tolerance), before that it shows `just expired`. It **never** deletes redeemed entries, not even with an expired certificate: they are the device's proof of access.

```sh
kubepulse invite revoke anna                      # all of anna's devices, plus the binding (only if the CLI created it)
kubepulse invite revoke anna --device 3f9a1c07    # only this device (full ID or a unique prefix, at least 8 characters)
kubepulse invite revoke anna --id inv-k7m2xqeabc  # only this invitation
```

`--device` and `--id` leave the binding in place; `revoke` never deletes a binding without the CLI's label (e.g. from GitOps) and points this out. Open streams of the device end immediately and new calls are rejected (on a replica with a current watch; otherwise at the latest 5 minutes after the loss of the API connection was noticed); a unary call that is already running still completes. The phone shows "Access revoked" and needs a new invitation.

**Revoke individual certificates** (any device, including OIDC):

```sh
kubepulse device revoke <serial-number> [--valid 30d]
```

The serial number is in the audit log (field `cert_serial`, hex) and (for OIDC devices) in the app's cluster settings. The command creates a `revocations.kubepulse.io` object that expires after `--valid` (default 30 days, at most 90 days; units `d`, `h`, `m`). **It blocks this one certificate, not the device and not the person:** an OIDC user with a valid login can enroll again (in that case block them at the identity provider or remove the RBAC binding). Remove an invited device with `invite revoke --device`; there, revoking the serial number does not stop a new certificate from a renewal that has already been issued but not yet used. The revocation expires after `--valid`, regardless of the certificate; with a short `--valid`, a certificate that is still valid is accepted again. Open streams of the certificate end immediately, new calls are rejected, and a unary call that is already running still completes.

### Admin permissions

| Command | Permissions of the kubeconfig |
|---|---|
| `invite <person>` | `invitations.kubepulse.io` (in the agent's namespace): `create`, `delete` (to clean up after errors); `clusterroles` `get` on `kube-pulse-viewer`; `clusterrolebindings`: `get`, `create` (and `delete` for the cleanup); `bind` on the ClusterRole `kube-pulse-viewer` (or hold its rules yourself: `get` on `pulses.kubepulse.io`); with `--no-binding` the last three are not needed |
| `invite list` | `invitations`: `list`, `delete` (cleanup) |
| `invite revoke` | `invitations`: `list`, `delete`; `clusterrolebindings`: `get`, `delete` (only without `--device`/`--id`) |
| `device revoke` | `revocations.kubepulse.io` (in the namespace): `create`, `get` |

Without `bind`, Kubernetes refuses to create the binding. Example roles: `deploy/examples/rbac.yaml`. The CLI only talks to the Kubernetes API server, never to the agent.

## Behind a reverse proxy (PROXY protocol)

If a reverse proxy only passes the TLS connection through (e.g. Traefik with `IngressRouteTCP` and `tls.passthrough`), the agent sees only the proxy as the sender. `maxConnsPerIP` and `enrollRatePerIP` then apply to all devices together, and the audit log contains the proxy's address. From v0.7.0 the agent can read the real address from the PROXY protocol (v1 and v2, both ports):

```yaml
proxyProtocol:
  trustedCIDRs: ["10.244.0.0/16"]   # only the proxy's networks, e.g. the pod network
```

Sending must be turned on at the proxy as well. With Traefik from v3.5.2, use a `ServersTransportTCP` in the agent's namespace, referenced by the route's service:

```yaml
apiVersion: traefik.io/v1alpha1
kind: ServersTransportTCP
metadata:
  name: kube-pulse-proxy
  namespace: kube-pulse
spec:
  proxyProtocol:
    version: 2
---
# in the IngressRouteTCP, per route:
services:
  - name: kube-pulse
    port: 9090
    serversTransport: kube-pulse-proxy
```

Older Traefik versions set it directly on the route's service (`proxyProtocol: {version: 2}`, deprecated since v3.5.2). The agent accepts versions 1 and 2; it does not matter which form the proxy uses. TLS passthrough stays on the route (`tls.passthrough: true`); the `ServersTransportTCP` gets no `tls` block.

What applies:

- **Sender on the list:** the PROXY line is mandatory. If it is missing or malformed, does not arrive within 5 s or names no client address, the agent closes the connection. So turn both on together: setting the list first and switching the proxy afterwards means that no connection gets through in between (and vice versa).
- **Any other sender:** no line is read; its real address counts.
- **Kubelet probes:** keep working in both cases. They are TCP probes and only need the connection to be established. If the node is on the list, the agent then closes the connection silently: a connection that ends without a single byte does not count as a rejection and is not logged.
- **In the log:** if the agent rejects connections from a sender on the list, it writes `connection from a trusted proxy refused` with reason and count, at most once per minute. If this is in the log, the proxy is not sending the line.
- **Empty (default):** off, no line is ever read.

Whoever is on the list can name any client address: they can use it to deceive the audit log, bypass the per-address limits or use up the budget of someone else's address. Therefore enter the narrowest network that covers the proxy, and allow ingress only from the proxy with a NetworkPolicy (`networkPolicy.ingressFrom`). If the whole pod network is on the list, this policy is the actual boundary, and with many CNIs (Cilium, Flannel, Calico with IPIP) the node addresses are in that network too: whatever comes in through a node (hostNetwork pods, a NodePort or a load balancer with `externalTrafficPolicy: Cluster`) is then trusted as well. So do not additionally expose the agent through a NodePort or load balancer. The agent does not start with an entry that is not a network in CIDR notation, nor with `0.0.0.0/0` or `::/0`.

## Push notifications

Push is off in the chart (`push.enabled: false`). When it is on, the agent reports every change of the traffic light to the relay, and the relay passes it on to the phones through Apple (APNs) or Google (FCM). The trigger therefore sits in the cluster: only the agent notices a change while the app is closed. Flow and privacy: [architecture.md → Push](architecture.md#push), relay: [relay.md](relay.md).

**Who turns it on?** The operator of the cluster, not the app. The app only reads; turning push on takes a Secret, a changed agent configuration and an outbound connection to the internet. The switches in the app (Red, Yellow, Green again, Unreachable, Vulnerabilities, Certificates, Disappeared nodes, End of support) only define which notifications a person wants to see, and only take effect once push is running on the agent.

### Turn on

The easiest way is the script. It checks whether the relay responds, creates the Secret (if it is missing; the key is never shown) and prints the lines for the values file. It does not run `helm upgrade`:

```sh
hack/enable-push.sh --context my-admin-context        # optional: --kubeconfig, --namespace, --secret, --relay-url (only https://<host>; other port: by hand with networkPolicy.relayPort)
```

By hand it is the same three steps:

```sh
# 1. Push key (64 hex characters) as a Secret, once per cluster.
#    Through stdin, so that the key does not show up in the process list.
openssl rand -hex 32 | tr -d '\n' | kubectl -n kube-pulse create secret generic kube-pulse-push \
  --from-file=push_key=/dev/stdin
```

```yaml
# 2. my-values.yaml
push:
  enabled: true
  secretName: kube-pulse-push
  relayURL: https://api.kube-puls.bockelbrink.net   # default; own relay: its address
networkPolicy:
  relayCIDRs: ["203.0.113.20/32"]                    # dig +short <host of push.relayURL>
```

```sh
# 3. roll out
helm upgrade kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
  --version 1.6.1 -n kube-pulse -f my-values.yaml
```

| Value | Default | Meaning |
|---|---|---|
| `push.enabled` | `false` | The agent reports status changes to the relay |
| `push.secretName` | – (required when on) | Secret with the key `push_key` |
| `push.relayURL` | `https://api.kube-puls.bockelbrink.net` | Address of the relay |
| `networkPolicy.relayCIDRs` / `relayPort` | empty / `443` | Addresses of the relay; required when push and the NetworkPolicy are on (otherwise the chart render aborts) |

### Check

- **Agent log:** `kubectl -n kube-pulse logs -l app.kubernetes.io/name=kube-pulse --tail=-1 | grep -i "push relay"` (without `--tail=-1`, kubectl with a label selector shows only the last 10 lines per pod, and the warning is logged only once per outage). `push relay not reachable, reports are retried` without a later line `push relay reachable again` means: the agent cannot reach the relay (`error_class=timeout`: usually the NetworkPolicy or a firewall; `error_class=network` or `request`: the relay itself, check with `curl https://<relay>/healthz`; `status_code=…`: the relay rejects the report). The agent keeps trying (pause of 5 seconds to 5 minutes). **No line proves nothing:** the agent does not log that push is running; the log looks the same when push is off.
- **App:** the reliable test. On the cluster's page the app fetches the push settings from the agent (`GetPushConfig`); when adding a cluster, only if a switch for new clusters is on in the app. If push is running, the switches can be set there. If push is off at the agent, the app shows "Push is switched off at this cluster’s agent. To switch it on, set push.enabled=true and push.secretName in the Helm chart.", and the agent's audit log shows `result=FailedPrecondition` for `method=/kubepulse.v1.PulseService/GetPushConfig`.
- **Notifications** must be allowed for the app on the phone.

### Operation

- **Keep the key.** The agent derives the cluster ID and the keys for the relay from `push_key`. To the relay, a new key is a new cluster: all phones have to register for push again. So include the Secret in your backups and do not replace it without a reason.
- **Address of the relay.** If the address behind `push.relayURL` changes, `networkPolicy.relayCIDRs` must be updated; otherwise the agent reports `push relay not reachable` with `error_class=timeout`.
- **What leaves the cluster:** cluster ID, status and encrypted details; for each notice (CVE, certificate, node, end of support) an identifier, the level and an encrypted short text; the encrypted cluster settings; plus technical data (replica, time, two derived keys on first contact); in full in [architecture.md → Push](architecture.md#push). Neither the relay nor Apple or Google see cluster names or plain-text details.
- **Turn off:** `push.enabled: false` and `helm upgrade`. The agent then no longer connects to the relay, and the NetworkPolicy no longer allows egress to it. Phones that are already registered stay registered at the relay but receive nothing more.

## Sleeping and unreachable clusters (from v0.8.0)

From v0.8.0 the agent signs off from the push relay when it shuts down, and the relay notices
clusters that have not reported for 20 minutes. For this, the apps get the switch
"Unreachable" and sleep times per cluster. The relay's behaviour and settings are described in
[relay.md](relay.md).

- **Upgrade order: relay first, then agents and apps.** An older relay rejects
  the new switch; the apps then register without it and hide the switch and
  sleep times for this cluster.
- **Agent with an older relay:** works as before; its sign-off has no effect.
- **Nothing to configure on the agent:** no new chart values, no new permissions, no
  new network access. As before, `push.enabled: true` is required.
- **Own relay:** set `RELAY_PUBLIC_URL` and, after the start, check the log for the line
  `selfcheck: relay reaches its own public address` ([relay.md](relay.md)).
- **Cluster hibernation (e.g. Gardener hibernation):** sleep times are set in the
  app; the agent does not read the cluster's schedule.

## Pod details and usage (from v0.6.0)

From v0.6.0 the app shows reason, exit code, container and image for pods with problems, reports
pods that have not been able to start for five minutes, and shows the usage of CPU, RAM and pod slots
per node and for the cluster. What the agent reads and sends for this is described in
[architecture.md](architecture.md#traffic-light).

| Value | Default | Effect |
|---|---|---|
| `metrics.enabled` | `true` | The agent reads the current usage per node from the metrics server. For this its ClusterRole gets `list` on `nodes` in `metrics.k8s.io`. `false` removes the permission; the app then shows requests only. |
| `podDetails.images` | `true` | Image names of pods with problems are sent to the app. `false` leaves them out (they reveal versions and registry addresses). |

- **On upgrade:** with chart 0.6.0 the agent automatically gets read access to the metrics.
  If you do not want that, set `metrics.enabled: false` before the upgrade.
- **Without a metrics server** only the usage is missing. The agent logs this once
  ("node metrics not readable", with `lang: de` "Messwerte der Nodes nicht lesbar") and once more when the metrics are back.
- **No new network access:** the metrics come through the API server.
- **Both switches** accept only `true` or `false` without quotes; anything else aborts
  `helm upgrade` with a message instead of silently keeping the permission or the names.
- **New traffic light rule:** a pod that has not started for five minutes turns the cluster yellow and
  triggers a notification, like a crashing pod. Older apps show no reason for it.

## Expiring core certificates

The agent reads the expiry dates of the certificates the cluster depends on and reports them in
the app (cluster detail, notifications 30 days, 7 days and 1 day before, and "expired"). They never
change the traffic light. It reads: the cluster CA, the certificate of every API server (addresses
from the EndpointSlices of `default/kubernetes`), the client and front-proxy CA from the ConfigMap
`kube-system/extension-apiserver-authentication`, the `caBundle` fields of the webhooks and
APIServices, and the serving certificate of every kubelet (TLS handshake on port 10250, without a
client certificate, nothing is sent). The agent verifies the chain against an empty CA list and aborts the handshake
after the server certificate; kubelets and API servers may log this as `TLS handshake error … bad
certificate` (a few lines every 6 hours, not an error). The kubelet's client certificate is not visible from
outside. Every 6 hours, new nodes at the next pulse. **No Secrets**: the agent gets no
read access to them.

New permissions (read-only, all from the chart):

| Where | Permission |
|---|---|
| ClusterRole | `list` on `validatingwebhookconfigurations` and `mutatingwebhookconfigurations` (`admissionregistration.k8s.io`), `list` on `apiservices` (`apiregistration.k8s.io`) |
| Role in `default` (`templates/role-certs.yaml`) | `list` on `endpointslices` (`discovery.k8s.io`) |
| Role in `kube-system` (`templates/role-certs.yaml`) | `get` on the ConfigMap `extension-apiserver-authentication` (by `resourceNames`) |

If you update the agent without the chart, you still get the other certificates; whatever the
permissions do not cover is logged once by the agent, which keeps the last state for up to 24 hours.

**Kubelets and NetworkPolicy.** `certificates.kubelet` defaults to `true`. With the
NetworkPolicy on, the agent can reach the nodes only if `networkPolicy.nodeCIDRs` is set
(port `networkPolicy.kubeletPort`, default `10250`). Without `nodeCIDRs` the chart renders without an error
and without an egress rule, and the agent does not dial any kubelet (no waiting for timeouts).

**Existing installations with a NetworkPolicy:** after the upgrade `nodeCIDRs` is empty, and the app
shows "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs" until it is set.
This is intended, because the switch is on by default; the other certificates appear immediately.
If you do not want to check the kubelets, set `certificates.kubelet: false` (the app then shows
"Kubelet check switched off in the chart").

Find the node addresses (the InternalIPs that the agent dials):

```sh
kubectl get nodes -o jsonpath='{range .items[*]}{.status.addresses[?(@.type=="InternalIP")].address}{"\n"}{end}'
```

From these, form one or more CIDRs that cover all nodes (e.g. the node subnet
`10.0.0.0/24`, or one `/32` per node) and enter them:

```yaml
networkPolicy:
  nodeCIDRs: ["10.0.0.0/24"]
  kubeletPort: 10250        # change only if the kubelets listen elsewhere
```

The node network must allow access to the port (node firewall; with Cilium
`policy-cidr-match-mode: nodes`, see above). If only some are reachable, the app shows "N kubelets
not reachable".

## Updates and Renovate

Agent and app evolve separately. So that a cluster admin does not have to guess whether the two
still fit together, they carry a **protocol level** (an integer; currently 1).

- The app tells the agent its level on every call. If it is below the agent's minimum
  (`MinAppLevel`), the agent refuses (`app_too_old`), even before the authentication check, and
  returns no data.
- The agent states its level and the minimum in the pulse. If the agent is too old for the app,
  the app shows this.
- If a value is missing (older app or older agent), level 1 applies. Nothing is locked out until
  someone raises the level.

What users see in the Android and iOS apps: "App update needed" (app too old for the
agent, with a button to the store) or "Agent too old" (ask the cluster admin).

Renovate tips:

- The level only rises on a break in the protocol, not with every version. Before a
  minor/major update of the agent, search the release notes for "Protokollstufe" (German for protocol level).
- Update the agent image and chart together in one group; pin minor versions
  (e.g. `rangeStrategy: pin`), and roll out updates with a raised level only when the
  users' apps are up to date.
- Order with a raised level: first wait for the app update in the store, then update the agent.

## Local: docker-lab

Prerequisites: docker-lab is running, the dev Keycloak (`hack/dev/keycloak`) is running, and
`/etc/hosts` contains `127.0.0.1 host.docker.internal`.

```sh
hack/dev-certs.sh ~/kube-pulse-dev keycloak
hack/dev/docker-lab.sh install ~/docker-lab.kubeconfig ~/kube-pulse-dev ghcr.io/marcobockelbrink/kube-pulse:sha-<7>
hack/dev/docker-lab.sh forward ~/docker-lab.kubeconfig      # 127.0.0.1:19090 / :19443
kubepulse login  --issuer https://host.docker.internal:8443/realms/kube-pulse --oidc-ca ~/kube-pulse-dev/server-ca.crt
kubepulse enroll --addr 127.0.0.1:19443 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
kubepulse get    --addr 127.0.0.1:19090 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
```

The script only works with the context `admin@docker-lab` and aborts otherwise.
Clean up: `hack/dev/docker-lab.sh uninstall ~/docker-lab.kubeconfig`.

## iPhone on the home network

**Development only.**

The iOS app reaches the dev Keycloak and the agent over Wi-Fi. The Mac needs a
LAN IP, the certificates must carry it, and the iPhone must trust the login
page. Everything here is open to the home network while you test; clean up
afterwards. Real clusters use an identity provider with a public certificate.

1. Find the Mac's LAN IP (Wi-Fi), e.g. `ipconfig getifaddr en0`; called `<lan>`
   below. If the IP changes, repeat steps 2 to 5.
2. Create certificates with the IP as an extra SAN:
   `hack/dev-certs.sh ~/kube-pulse-dev keycloak IP:<lan>` (more SANs such as
   `DNS:mac.local` are allowed). Copy `tls.crt` and `tls.key` to
   `hack/dev/keycloak/certs/` again.
3. Start Keycloak with that address, bound to exactly that IP (never `0.0.0.0`):
   `KC_HOSTNAME=https://<lan>:8443 KC_BIND=<lan> docker compose up -d` in
   `hack/dev/keycloak`. The realm allows the app redirect
   `io.github.marcobockelbrink.kubepulse:/oauth/callback` and `offline_access`
   (rotating refresh token, 14 days idle, 30 days at most).
   With `KC_BIND=<lan>`, `127.0.0.1` no longer reaches Keycloak: on the Mac too
   (CLI `--issuer`) use the LAN issuer URL `https://<lan>:8443/realms/kube-pulse`,
   not `host.docker.internal`.
   **Warning:** with `KC_BIND=<lan>` Keycloak runs in dev mode and is reachable
   from the whole Wi-Fi. The admin password in `.env` must be strong, and
   Keycloak should only listen on the LAN while you are testing.
4. Install the agent with the new issuer and the IP in the network policy:
   `KP_ISSUER_URL=https://<lan>:8443/realms/kube-pulse KP_IDP_CIDR=<lan>/32 hack/dev/docker-lab.sh install ~/docker-lab.kubeconfig ~/kube-pulse-dev ghcr.io/marcobockelbrink/kube-pulse:sha-<7>`
   (without these variables the values from `docker-lab-values.yaml` stay).
5. Port-forward on the LAN IP instead of `127.0.0.1` only:
   `hack/dev/docker-lab.sh forward ~/docker-lab.kubeconfig --address <lan>`.
   Without `--address` it still listens on `127.0.0.1` only; `0.0.0.0` is
   rejected. The port is open only while the command runs and stays protected
   by mTLS and sign-in.
6. Create the setup link and scan it as a QR code on the iPhone:
   `kubepulse setup-link --name dev --addr <lan>:19090 --enroll-addr <lan>:19443 --issuer https://<lan>:8443/realms/kube-pulse --client-id kube-pulse --server-ca ~/kube-pulse-dev/server-ca.crt --qr`
7. Install the dev CA on the iPhone (the browser login page uses the system
   trust store): get `~/kube-pulse-dev/server-ca.crt` onto the phone (AirDrop),
   then Settings, General, VPN & Device Management, load and install the
   profile; then Settings, General, About, Certificate Trust Settings, enable
   full trust for "kube-pulse dev server CA".
8. **Clean up afterwards:** remove the profile under Settings, General,
   VPN & Device Management, stop the port-forward, restart Keycloak without
   `KC_BIND`, re-run `install` without `KP_ISSUER_URL`/`KP_IDP_CIDR` (or
   `uninstall`), and delete the `~/kube-pulse-dev` directory once the profile
   is removed (`dev-certs.sh` already deletes the server CA key after signing). The dev CA is limited to the dev
   names and the LAN IP, lives 30 days and is for testing only.

Never put real passwords or tokens into commands, notes or tickets; the dev
passwords live only in the git-ignored `.env`.
