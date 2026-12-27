# Helm chart kube-pulse

**English** · [Deutsch](README.de.md)

Installs the kube-pulse agent: a read-only pulse of the cluster over gRPC
with mTLS, OIDC and Kubernetes RBAC.

The chart does **not create any keys**. Create these first (names are up to you):

| Value | Secret | Required |
|---|---|---|
| `tls.secretName` | type `kubernetes.io/tls`, server certificate | yes |
| `clientCA.secretName` | key `ca.crt`, root CA of the devices | yes |
| `enrollCA.secretName` | type `kubernetes.io/tls`, intermediate CA for device enrollment | no (without it, no port 9443) |
| `oidcCA.secretName` | key `ca.crt`, private CA of the OIDC issuers | no |
| `push.secretName` | key `push_key` (64 hex characters), only with `push.enabled` | no (see [Push](#push)) |

Also required: `issuers` (as in `deploy/examples/issuers.yaml`; with `invite.enabled` the
list may be empty) and, as long as `networkPolicy.enabled` is set, `networkPolicy.apiServerCIDRs`.

Each issuer defaults to `dpop: required` (tokens must be DPoP-bound,
Keycloak ≥ 26.4). For Zitadel or older Keycloak use `dpop: optional`. The chart rejects
`dpop: ""`. Migration: section on DPoP-bound tokens in
[docs/deploy.md](../../../docs/deploy.md).

Procedure, signature verification and all values: [docs/deploy.md](../../../docs/deploy.md).

## Permissions of the agent

The agent's ClusterRole only allows reading: `get`/`list`/`watch` on `pods` and `nodes`,
`list`/`watch` on `deployments`, `replicasets`, `statefulsets` and `daemonsets` (group `apps`,
for stuck rollouts), with `metrics.enabled` `list` on `nodes` in `metrics.k8s.io`, plus `create`
on `subjectaccessreviews` (permission check for the devices). For the certificates (no Secrets): `list` on
`validatingwebhookconfigurations`, `mutatingwebhookconfigurations` and `apiservices` (CA bundles only),
plus two small Roles from `templates/role-certs.yaml`: `list` on `endpointslices` in `default` and
`get` on the ConfigMap `extension-apiserver-authentication` in `kube-system`. If you update the agent but not
the chart, you get the pulse as before, only without rollouts; the agent logs this once.
The test `test/e2e/rollout_test.go` runs an agent with exactly these permissions against a
real cluster.

## Expiring core certificates

`certificates.kubelet` (default `true`) also reads the serving certificates of the kubelets (TLS connection
only, nothing is sent). With `networkPolicy.enabled` this needs `networkPolicy.nodeCIDRs` (addresses of the
nodes; `kubectl get nodes -o wide`, column INTERNAL-IP) and `networkPolicy.kubeletPort` (default `10250`).
**Existing installations:** if `nodeCIDRs` is empty, the chart renders without an error and without an egress
rule, and the app shows "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs" until it is set.
With `certificates.kubelet: false` no kubelet is ever dialled. Details and permissions:
[docs/deploy.md](../../../docs/deploy.md#expiring-core-certificates).

## Invitations (`invite.enabled`)

Default `false`. When turned on, people can be invited by link or QR code without an OIDC provider
(`kubepulse invite`); `issuers` may then be empty. Needs `enrollCA.secretName` (otherwise
the chart aborts) and an intermediate CA that permits the URI host `invite`: reissue older ones first with
`hack/issue-enrollment-ca.sh`, otherwise the agent does not start. The chart then creates
the following permissions:

- a Role in the release namespace for the agent: `get`/`list`/`watch` on `invitations` and
  **`update` on `invitations/status`**. Only the agent gets this permission (it is equivalent to
  granting access); no `create`, no `delete`. This is the only exception to "the agent
  only reads" ([ADR-005](../../../docs/adr/005-invitation-enrollment.md));
- the ClusterRole `kube-pulse-viewer` (`get` on `pulses`; if you created a role of the same name
  by hand, delete it first or let Helm adopt it).

The Role also always gives the agent `get`/`list`/`watch` on `revocations` (device revocations,
independent of `invite.enabled`). The agent only starts with `POD_NAMESPACE` (set by the chart).
Operations, rate limit behind load balancers, clocks: [docs/deploy.md](../../../docs/deploy.md#invitations-sign-in-without-oidc).

## CRDs

The chart ships two CRDs (`crds/invitations.kubepulse.io.yaml` and
`crds/revocations.kubepulse.io.yaml`). Helm only installs them on the
**first installation**; on `helm upgrade` of an existing release Helm neither creates
nor updates them (including later changes to the files). Apply both
files by hand **before** upgrading the agent, even without `invite.enabled`:
`kubectl apply -f crds/invitations.kubepulse.io.yaml -f crds/revocations.kubepulse.io.yaml`.
If the revocation CRD is missing, the agent does not check device revocations and warns in the log; if the
invitation CRD is missing, invitations are "not available" (see docs/deploy.md).

## Push

Optionally the agent reports status changes to the relay. It sends the
cluster ID, the status and encrypted details; the key for them exists only
in the operator's secret. The default is **off**: without `push.enabled` the
agent opens no outbound connection (suitable for air-gapped clusters).

| Value | Default | Meaning |
|---|---|---|
| `push.enabled` | `false` | turn on push |
| `push.secretName` | `""` | secret with key `push_key`; required if `push.enabled` |
| `push.relayURL` | `https://api.kube-puls.bockelbrink.net` | relay (https only) |
| `networkPolicy.relayCIDRs` | `[]` | addresses of the relay; required for push with `networkPolicy.enabled` |
| `networkPolicy.relayPort` | `443` | destination port of the relay (TCP) |

Turning it on:

```sh
openssl rand -hex 32 | tr -d '\n' | kubectl -n kube-pulse create secret generic kube-pulse-push --from-file=push_key=/dev/stdin
dig +short <host from push.relayURL>   # enter the addresses as relayCIDRs
helm upgrade --install -n kube-pulse kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse --version 1.6.1 \
  -f my-values.yaml --set push.enabled=true --set push.secretName=kube-pulse-push \
  --set 'networkPolicy.relayCIDRs={<address>/32}'
```

The secret is only read (key `push_key` as a file under
`/etc/kube-pulse/push`); the chart never creates it. Anyone who knows `push_key` can forge status reports
for this cluster – protect the secret like the other keys. What the relay
sees and stores: [docs/architecture.md → Push](../../../docs/architecture.md#push),
[docs/relay.md](../../../docs/relay.md#push).

**Many clusters behind one NAT:** The relay accepts at most 10 new clusters per day per public IP
address (IPv6: per /56). The 11th cluster behind the same address only registers
the next day; until then its agent retries the report with a backoff and otherwise runs
normally.

**Proxy:** The agent honours `HTTPS_PROXY` and `NO_PROXY` (Go default). The chart has no
value for this; add the variables to the agent container yourself (for example with Kustomize or
a post-renderer). With a proxy, the NetworkPolicy must allow the proxy instead of the relay:
`networkPolicy.relayCIDRs` = addresses of the proxy, `networkPolicy.relayPort` = its port.
