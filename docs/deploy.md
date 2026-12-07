# Betrieb: Image und Helm-Chart

Der Agent läuft als Deployment im Cluster, den er überwacht. Er liest nur
(Pods, Nodes) und prüft für jeden Aufruf per SubjectAccessReview, ob die
Person den Puls sehen darf. Schutzschichten: siehe `docs/security-grpc.md`.

## Image

`ghcr.io/marcobockelbrink/kube-pulse`, gebaut von `.github/workflows/image.yml`:

| Ereignis | Tags |
|---|---|
| Push auf `main` | `sha-<7 Zeichen>`, `main` |
| Tag `vX.Y.Z` | `X.Y.Z` |
| Pull Request | nur Build und Test, kein Push |

Basis `gcr.io/distroless/static-debian13:nonroot` (per Digest), statisches
Binary, `linux/amd64` + `linux/arm64`, läuft als UID 65532, keine Shell.

Signatur und SBOM vor dem Einsatz prüfen:

```sh
cosign verify ghcr.io/marcobockelbrink/kube-pulse@sha256:<digest> \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/.github/workflows/image.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify-attestation --type spdxjson … (gleiche Identitäts-Optionen)
```

Die Identität ist auf `main` und Versions-Tags eingeschränkt; Images aus
anderen Refs werden so abgelehnt.

Im Chart das Image per Digest setzen (`image.digest`), nicht per Tag.

## Secrets anlegen

Der Chart erzeugt **keine** Schlüssel. Vorher im Namespace anlegen:

```sh
kubectl create namespace kube-pulse
kubectl label namespace kube-pulse pod-security.kubernetes.io/enforce=restricted
kubectl -n kube-pulse create secret tls kube-pulse-tls --cert=tls.crt --key=tls.key
kubectl -n kube-pulse create secret generic kube-pulse-client-ca --from-file=ca.crt=client-root-ca.crt
# optional: Geräte-Anmeldung (Zwischen-CA, siehe hack/issue-enrollment-ca.sh)
kubectl -n kube-pulse create secret tls kube-pulse-enroll-ca --cert=enroll-ca.crt --key=enroll-ca.key
# optional: private CA der OIDC-Issuer
kubectl -n kube-pulse create secret generic kube-pulse-oidc-ca --from-file=ca.crt=idp-ca.crt
```

Die Root-CA der Geräte bleibt offline; im Cluster liegt nur die Zwischen-CA
(90 Tage, alle ~60 Tage erneuern).

## Installieren

```sh
helm upgrade --install kube-pulse deploy/helm/kube-pulse -n kube-pulse -f my-values.yaml
```

| Value | Default | Bedeutung |
|---|---|---|
| `replicaCount` | `2` | Replikas; PDB hält `podDisruptionBudget.minAvailable` (1) |
| `image.repository` / `tag` / `digest` | GHCR / appVersion / leer | Digest hat Vorrang |
| `tls.secretName` | – (Pflicht) | Server-Zertifikat |
| `clientCA.secretName` | – (Pflicht) | Root-CA der Geräte |
| `enrollCA.secretName` | leer | Zwischen-CA; leer = Port 9443 zu |
| `oidcCA.secretName` | leer | private CA der Issuer |
| `issuers` | – (Pflicht) | wie `deploy/examples/issuers.yaml` |
| `maxConnsPerIP` | `64` | Verbindungen je Quell-IP |
| `enrollRatePerIP` | `30` | Anmeldungen je IP und Minute, **je Replika** |
| `service.type` | `ClusterIP` | bei `LoadBalancer`/`NodePort` gilt `externalTrafficPolicy` (Default `Local`, sonst sehen die Limits je IP nur die Knoten-IP) |
| `networkPolicy.enabled` | `true` | Default-Deny, eingehend 9090/9443 |
| `networkPolicy.apiServerCIDRs` | – (Pflicht, wenn an) | `kubectl get endpointslices -n default -l kubernetes.io/service-name=kubernetes` |
| `networkPolicy.idpCIDRs` / `idpPorts` | leer / `[443]` | Ziele der OIDC-Issuer; leer = kein Zugriff auf Issuer |
| `networkPolicy.ingressFrom` | leer (= überall) | NetworkPolicyPeer-Liste |

Die NetworkPolicy wirkt nur mit einem CNI, das sie durchsetzt (Cilium,
Calico …), nicht mit Flannel. Vor dem Einsatz prüfen:

- **Cilium:** `ipBlock`-Regeln greifen standardmäßig nicht für Knoten und den
  API-Server (Identitäten `kube-apiserver`, `remote-node`). Entweder
  `policy-cidr-match-mode: nodes` setzen oder `networkPolicy.enabled=false`
  und eine CiliumNetworkPolicy mit `toEntities: [kube-apiserver]` anlegen.
  Sonst ist der Agent vom API-Server abgeschnitten, bleibt aber Ready
  (die TCP-Probe prüft nur den Port).
- **DNS:** Die Regel erlaubt Pods mit `k8s-app: kube-dns` in `kube-system`.
  NodeLocal DNSCache (169.254.20.10) oder anders beschriftetes DNS braucht
  eine eigene Regel.
- **Issuer:** Ohne `idpCIDRs` erreicht der Agent die OIDC-Issuer nicht; die
  Installation gelingt trotzdem, erst Login/Anmeldung schlagen fehl.

Wer den Puls lesen darf, regelt RBAC (`deploy/examples/rbac.yaml`):
Verb `get` auf `pulses` in der API-Gruppe `kubepulse.io`.

Health: Liveness/Readiness sind TCP-Proben auf 9090. Es gibt bewusst keinen
unauthentifizierten Health-Endpunkt.

## Lokal: docker-lab

Voraussetzungen: docker-lab läuft, Dev-Keycloak (`hack/dev/keycloak`) läuft,
`/etc/hosts` enthält `127.0.0.1 host.docker.internal`.

```sh
hack/dev-certs.sh ~/kube-pulse-dev keycloak
hack/dev/docker-lab.sh install ~/docker-lab.kubeconfig ~/kube-pulse-dev ghcr.io/marcobockelbrink/kube-pulse:sha-<7>
hack/dev/docker-lab.sh forward ~/docker-lab.kubeconfig      # 127.0.0.1:19090 / :19443
kubepulse login  --issuer https://host.docker.internal:8443/realms/kube-pulse --oidc-ca ~/kube-pulse-dev/server-ca.crt
kubepulse enroll --addr 127.0.0.1:19443 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
kubepulse get    --addr 127.0.0.1:19090 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
```

Das Skript arbeitet nur mit dem Kontext `admin@docker-lab` und bricht sonst ab.
Aufräumen: `hack/dev/docker-lab.sh uninstall ~/docker-lab.kubeconfig`.
