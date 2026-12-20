# Helm-Chart kube-pulse

Installiert den kube-pulse-Agenten: rein lesender Puls des Clusters über gRPC
mit mTLS, OIDC und Kubernetes-RBAC.

Der Chart legt **keine Schlüssel** an. Vorher anlegen (Namen frei wählbar):

| Value | Secret | Pflicht |
|---|---|---|
| `tls.secretName` | Typ `kubernetes.io/tls`, Server-Zertifikat | ja |
| `clientCA.secretName` | Key `ca.crt`, Root-CA der Geräte | ja |
| `enrollCA.secretName` | Typ `kubernetes.io/tls`, Zwischen-CA für die Geräte-Anmeldung | nein (sonst kein Port 9443) |
| `oidcCA.secretName` | Key `ca.crt`, private CA der OIDC-Issuer | nein |
| `push.secretName` | Key `push_key` (64 Hex-Zeichen), nur mit `push.enabled` | nein (siehe „Push“) |

Außerdem Pflicht: `issuers` (wie `deploy/examples/issuers.yaml`; mit `invite.enabled` darf die
Liste leer sein) und, solange `networkPolicy.enabled`, `networkPolicy.apiServerCIDRs`.

Je Issuer gilt `dpop: required` (Standard; Tokens müssen DPoP-gebunden sein,
Keycloak ≥ 26.4). Für Zitadel oder älteres Keycloak `dpop: optional`. `dpop: ""`
lehnt der Chart ab. Umstellung: Abschnitt „DPoP-gebundene Tokens“ in
[docs/deploy.md](../../../docs/deploy.md).

Ablauf, Signaturprüfung und alle Werte: [docs/deploy.md](../../../docs/deploy.md).

## Rechte des Agenten

Die ClusterRole des Agenten erlaubt nur Lesen: `get`/`list`/`watch` auf `pods` und `nodes`,
`list`/`watch` auf `deployments`, `replicasets`, `statefulsets` und `daemonsets` (Gruppe `apps`,
für hängende Rollouts), mit `metrics.enabled` `list` auf `nodes` in `metrics.k8s.io`, dazu `create`
auf `subjectaccessreviews` (Rechteprüfung der Geräte). Für die Zertifikate (kein Secret): `list` auf
`validatingwebhookconfigurations`, `mutatingwebhookconfigurations` und `apiservices` (nur CA-Bündel),
dazu zwei kleine Roles aus `templates/role-certs.yaml`: `list` auf `endpointslices` in `default` und
`get` auf die ConfigMap `extension-apiserver-authentication` in `kube-system`. Wer den Agenten aktualisiert, aber das
Chart nicht, bekommt den Puls wie bisher, nur ohne Rollouts; der Agent meldet das einmal im Log.
Der Test `test/e2e/rollout_test.go` lässt einen Agenten mit genau diesen Rechten gegen einen
echten Cluster laufen.

*English:* The agent's ClusterRole is read-only: `get`/`list`/`watch` on pods and nodes,
`list`/`watch` on deployments, replicasets, statefulsets and daemonsets (`apps`, for stuck
rollouts), `list` on node metrics with `metrics.enabled`, and `create` on `subjectaccessreviews`;
for certificate expiry (no Secrets) `list` on `validatingwebhookconfigurations`,
`mutatingwebhookconfigurations` and `apiservices`, plus two small Roles (`templates/role-certs.yaml`):
`list` on `endpointslices` in `default` and `get` on the ConfigMap `extension-apiserver-authentication`
in `kube-system`.
A new agent with an older chart keeps working without rollouts and logs this once.

## Ablaufende Kern-Zertifikate

`certificates.kubelet` (Standard `true`) liest auch die Serving-Zertifikate der Kubelets (nur TLS-Verbindung,
nichts wird gesendet). Mit `networkPolicy.enabled` braucht das `networkPolicy.nodeCIDRs` (Adressen der
Nodes; `kubectl get nodes -o wide`, Spalte INTERNAL-IP) und `networkPolicy.kubeletPort` (Standard `10250`).
**Bestandsinstallationen:** ist `nodeCIDRs` leer, rendert das Chart ohne Fehler ohne Egress-Regel, und die
App zeigt „Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs setzen“, bis es gesetzt ist.
Mit `certificates.kubelet: false` wird nie ein Kubelet angewählt. Einzelheiten und Rechte:
[docs/deploy.md](../../../docs/deploy.md#ablaufende-kern-zertifikate).

*English:* `certificates.kubelet` (default `true`) also reads the kubelets' serving certificates (TLS
connection only, nothing is sent). With `networkPolicy.enabled` it needs `networkPolicy.nodeCIDRs` (node
addresses; `kubectl get nodes -o wide`, column INTERNAL-IP) and `networkPolicy.kubeletPort` (default
`10250`). **Existing installs:** with `nodeCIDRs` empty the chart renders without error and without an
egress rule, and the app shows "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs" until
it is set. `certificates.kubelet: false` never dials a kubelet.

## Einladungen (`invite.enabled`)

Standard `false`. Eingeschaltet können Personen per Link oder QR-Code ohne OIDC-Anbieter eingeladen
werden (`kubepulse invite`); `issuers` darf dann leer sein. Braucht `enrollCA.secretName` (sonst
bricht der Chart ab) und eine Zwischen-CA, die den URI-Host `invite` erlaubt: ältere vorher mit
`hack/issue-enrollment-ca.sh` neu ausstellen, sonst startet der Agent nicht. Der Chart legt dann
folgende Rechte an:

- eine Role im Release-Namespace für den Agenten: `get`/`list`/`watch` auf `invitations` und
  **`update` auf `invitations/status`**. Nur der Agent bekommt dieses Recht (es gleicht dem
  Gewähren von Zugang); kein `create`, kein `delete`. Das ist die einzige Ausnahme von „der Agent
  liest nur“ ([ADR-005](../../../docs/adr/005-invitation-enrollment.md));
- die ClusterRole `kube-pulse-viewer` (`get` auf `pulses`; eine von Hand angelegte gleichnamige
  Rolle vorher löschen oder für Helm übernehmen).

Die Role gibt dem Agenten außerdem immer `get`/`list`/`watch` auf `revocations` (Gerätesperren,
unabhängig von `invite.enabled`). Der Agent startet nur mit `POD_NAMESPACE` (setzt der Chart).
Betrieb, Rate-Grenze hinter Load Balancern, Uhren: [docs/deploy.md](../../../docs/deploy.md#einladungen-anmeldung-ohne-oidc).

## CRDs

Der Chart bringt zwei CRDs mit (`crds/invitations.kubepulse.io.yaml` und
`crds/revocations.kubepulse.io.yaml`). Helm installiert sie nur bei der
**Erstinstallation**; bei `helm upgrade` eines bestehenden Release legt Helm sie
nicht an und aktualisiert sie nicht (auch spätere Änderungen an den Dateien nicht). Beide
Dateien **vor** dem Upgrade des Agenten von Hand anwenden, auch ohne `invite.enabled`:
`kubectl apply -f crds/invitations.kubepulse.io.yaml -f crds/revocations.kubepulse.io.yaml`.
Fehlt die Revocation-CRD, prüft der Agent keine Gerätesperren und warnt im Log; fehlt die
Invitation-CRD, sind Einladungen „nicht verfügbar“ (siehe docs/deploy.md).

## Push

Optional meldet der Agent Status-Wechsel an das Relay. Gesendet werden die
Cluster-ID, der Status und verschlüsselte Details; der Schlüssel dazu liegt nur
im Secret des Betreibers. Standard ist **aus**: ohne `push.enabled` baut der
Agent keine ausgehende Verbindung auf (air-gapped tauglich).

| Value | Standard | Bedeutung |
|---|---|---|
| `push.enabled` | `false` | Push einschalten |
| `push.secretName` | `""` | Secret mit Key `push_key`; Pflicht, wenn `push.enabled` |
| `push.relayURL` | `https://api.kube-puls.bockelbrink.net` | Relay (nur https) |
| `networkPolicy.relayCIDRs` | `[]` | Adressen des Relays; Pflicht bei Push mit `networkPolicy.enabled` |
| `networkPolicy.relayPort` | `443` | Zielport des Relays (TCP) |

Einschalten:

```sh
kubectl create secret generic kube-pulse-push --from-literal=push_key=$(openssl rand -hex 32)
dig +short <Host aus push.relayURL>   # Adressen als relayCIDRs eintragen
helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse --version 1.2.0 \
  --set push.enabled=true --set push.secretName=kube-pulse-push \
  --set 'networkPolicy.relayCIDRs={<Adresse>/32}'
```

Das Secret wird nur gelesen (Key `push_key` als Datei unter
`/etc/kube-pulse/push`); der Chart legt es nie an. Wer `push_key` kennt, kann Statusmeldungen
für diesen Cluster fälschen – das Secret wie die anderen Schlüssel schützen. Was der Relay
sieht und speichert: [docs/architecture.md → Push](../../../docs/architecture.md#push),
[docs/relay.md](../../../docs/relay.md#push).

**Viele Cluster hinter einem NAT:** Der Relay nimmt je öffentlicher IP-Adresse (IPv6: je /56)
höchstens 10 neue Cluster am Tag an. Der 11. Cluster hinter derselben Adresse meldet sich erst
am nächsten Tag an; sein Agent wiederholt die Meldung bis dahin mit Wartezeit und läuft sonst
normal.

**Proxy:** Der Agent beachtet `HTTPS_PROXY` und `NO_PROXY` (Go-Standard). Der Chart hat dafür
keinen Wert; die Variablen am Agent-Container selbst ergänzen (etwa per Kustomize oder
Post-Renderer). Mit Proxy muss die NetworkPolicy den Proxy erlauben statt des Relays:
`networkPolicy.relayCIDRs` = Adressen des Proxys, `networkPolicy.relayPort` = sein Port.
