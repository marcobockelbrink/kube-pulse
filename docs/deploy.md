# Betrieb: Image und Helm-Chart

Der Agent läuft als Deployment im Cluster, den er überwacht. Er liest nur
(Pods, Nodes, Rollouts, Messwerte der Nodes und Ablaufdaten der Kern-Zertifikate, keine Secrets; einzige Ausnahme: mit Einladungen schreibt er den Status von
`invitations`, siehe [Einladungen](#einladungen-anmeldung-ohne-oidc)) und prüft für jeden Aufruf per SubjectAccessReview, ob die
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

Die Build-Version (`VERSION`, aus `docker/metadata-action`: `X.Y.Z` bzw.
`sha-…`) landet per `-ldflags` im Binary; der Agent meldet sie im Puls
(`agent_version`), die App zeigt sie je Cluster.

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
# tls.crt = Server-Zertifikat, dahinter die Server-CA (für v2-Einrichtungs-Links)
cat server.crt server-ca.crt > tls.crt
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
helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
  --version 1.6.0 -n kube-pulse -f my-values.yaml
```

Der Chart liegt ab 0.8.0 als OCI-Paket in der GitHub-Registry
([Paketseite](https://github.com/marcobockelbrink/kube-pulse/pkgs/container/charts%2Fkube-pulse)),
ein Klonen des Repos ist nicht nötig. Er ist wie die Images per cosign keyless signiert:

```sh
cosign verify ghcr.io/marcobockelbrink/charts/kube-pulse:1.6.0 \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/\.github/workflows/release\.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Die CLI `kubepulse` hängt als fertiges Programm an jedem
[Release](https://github.com/marcobockelbrink/kube-pulse/releases/latest) (macOS, Linux,
Windows; amd64 und arm64), dazu `kubepulse_<version>_SHA256SUMS`. Herkunft prüfen und
entpacken, zum Beispiel für macOS auf Apple-Chips:

```sh
gh attestation verify kubepulse_1.6.0_darwin_arm64.tar.gz --repo marcobockelbrink/kube-pulse
tar -xzf kubepulse_1.6.0_darwin_arm64.tar.gz
sudo install kubepulse_1.6.0_darwin_arm64/kubepulse /usr/local/bin/
```

`kubepulse --version` zeigt die Version des Programms (ab 1.1.0; selbst gebaut: `dev`).

Die Programme sind nicht von Apple notarisiert: Wer das Archiv im Browser lädt, gibt es
unter macOS vor dem Entpacken einmal frei
(`xattr -d com.apple.quarantine kubepulse_1.6.0_darwin_arm64.tar.gz`); mit `curl` oder
`gh release download` geladen entfällt das. Aus dem Quelltext (im geklonten Repo):
`go install ./cmd/kubepulse`.

*English:* Since v0.8.0 the chart is an OCI package in the GitHub registry (no clone needed),
signed with cosign keyless like the images (verify as above). The `kubepulse` CLI is attached
to every [release](https://github.com/marcobockelbrink/kube-pulse/releases/latest) for macOS,
Linux and Windows (amd64, arm64) with a `SHA256SUMS` file; check it with
`gh attestation verify <archive> --repo marcobockelbrink/kube-pulse`. The binaries are not
notarized by Apple: for an archive downloaded in a browser run
`xattr -d com.apple.quarantine <archive>` before unpacking. `kubepulse --version` prints the
version (from 1.1.0; `dev` for own builds). From source (in a clone):
`go install ./cmd/kubepulse`.

| Value | Default | Bedeutung |
|---|---|---|
| `replicaCount` | `2` | Replikas; PDB hält `podDisruptionBudget.minAvailable` (1) |
| `image.repository` / `tag` / `digest` | GHCR / appVersion / leer | Digest hat Vorrang |
| `tls.secretName` | – (Pflicht) | Server-Zertifikat |
| `clientCA.secretName` | – (Pflicht) | Root-CA der Geräte |
| `enrollCA.secretName` | leer | Zwischen-CA; leer = Port 9443 zu |
| `invite.enabled` | `false` | Anmeldung per Einladung (braucht `enrollCA.secretName`), siehe [Einladungen](#einladungen-anmeldung-ohne-oidc) |
| `oidcCA.secretName` | leer | private CA der Issuer |
| `issuers` | – (Pflicht, außer mit `invite.enabled`) | wie `deploy/examples/issuers.yaml` |
| `maxConnsPerIP` | `64` | Verbindungen je Quell-IP |
| `enrollRatePerIP` | `30` | Anmeldungen je IP und Minute, **je Replika** |
| `proxyProtocol.trustedCIDRs` | `[]` | Netze des Reverse-Proxys vor dem Agenten, siehe [Hinter einem Reverse-Proxy](#hinter-einem-reverse-proxy-proxy-protokoll) |
| `service.type` | `ClusterIP` | bei `LoadBalancer`/`NodePort` gilt `externalTrafficPolicy` (Default `Local`, sonst sehen die Limits je IP nur die Knoten-IP) |
| `networkPolicy.enabled` | `true` | Default-Deny, eingehend 9090/9443 |
| `networkPolicy.apiServerCIDRs` | – (Pflicht, wenn an) | `kubectl get endpointslices -n default -l kubernetes.io/service-name=kubernetes` |
| `networkPolicy.apiServerPort` | `6443` | Port des API-Servers |
| `networkPolicy.dnsPorts` | `[53]` | Zielports von CoreDNS (Gardener: `[53, 8053]`) |
| `networkPolicy.idpCIDRs` / `idpPorts` | leer / `[443]` | Ziele der OIDC-Issuer; leer = kein Zugriff auf Issuer |
| `networkPolicy.ingressFrom` | leer (= überall) | NetworkPolicyPeer-Liste |
| `certificates.kubelet` | `true` | Kubelet-Zertifikate lesen (nur TLS-Verbindung, nichts wird gesendet), siehe [Ablaufende Kern-Zertifikate](#ablaufende-kern-zertifikate); `false` wählt nie einen Kubelet an |
| `networkPolicy.nodeCIDRs` | leer | Adressen der Nodes für die Kubelet-Prüfung; leer = keine Egress-Regel, die App zeigt „Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs setzen“ |
| `networkPolicy.kubeletPort` | `10250` | Port der Kubelets für diese Egress-Regel |
| `logLevel` / `pulseInterval` / `lang` | `info` / `30s` / `en` | Log-Stufe, Abstand der Messungen, Sprache der Meldungen |
| `image.pullPolicy`, `imagePullSecrets`, `resources`, `nodeSelector`, `tolerations`, `affinity` | siehe [`values.yaml`](../deploy/helm/kube-pulse/values.yaml) | wie in Kubernetes üblich |

Weitere Werte in ihren Abschnitten: `push.*` und `networkPolicy.relayCIDRs` ([Push](#push-benachrichtigungen)),
`metrics.enabled` und `podDetails.images` ([Pod-Details](#pod-details-und-auslastung-ab-v060)).

**Anlaufzeit und Wartungsfrist** sind keine Chart-Werte. Geräte mit Login (OIDC) stellen sie in der App ein: wie
lange ein neuer Node (2–60 min, Standard 10) oder ein gesperrter Node (5–240 min, Standard 30) nicht bereit sein
darf, ohne die Ampel rot zu färben. Mit Push liegen die Werte verschlüsselt beim Relay und gelten für alle Replikas;
ohne Push nur für die angesprochene Replika bis zu ihrem Neustart.

Die Replikas finden einander über die Pod-Liste im eigenen Namespace
(Selector aus den Chart-Labels, `POD_NAMESPACE` per Downward API); dafür ist
keine zusätzliche RBAC-Berechtigung nötig, und so meldet der Verlauf ehrlich,
seit wann die Replikas zusammen aufzeichnen. Ohne `POD_NAMESPACE` startet der
Agent nicht: dort liest er auch die Gerätesperren (`revocations.kubepulse.io`).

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

### Gardener

Auf Gardener-Shoots (geprüft mit Kubernetes 1.36 und Cilium) braucht die
NetworkPolicy zwei Anpassungen, sonst erreicht der Agent den API-Server
nicht – bleibt aber Ready (die TCP-Probe prüft nur den Port):

- **DNS:** CoreDNS lauscht auf Port 8053 (Service 53 → targetPort 8053),
  und NetworkPolicy prüft den Zielport nach der Umsetzung.
  `networkPolicy.dnsPorts: [53, 8053]` setzen.
- **API-Server:** Gardener setzt in Pods `KUBERNETES_SERVICE_HOST` auf den
  Namen `api.<shoot>.<projekt>.internal.<domain>`; der zeigt auf den
  Loadbalancer, nicht auf die Adresse aus der Endpointslice. Die Adresse,
  zu der der Name aus einem Pod heraus auflöst, gehört in
  `networkPolicy.apiServerCIDRs`, Port `443`
  (`networkPolicy.apiServerPort: 443`).
- Cilium läuft dort bereits mit `policy-cidr-match-mode: nodes`.

```yaml
networkPolicy:
  dnsPorts: [53, 8053]
  apiServerCIDRs: ["203.0.113.10/32"]   # Auflösung von api.<shoot>… aus einem Pod
  apiServerPort: 443
```

Ändert sich die Loadbalancer-Adresse (z. B. nach Neuanlage des Shoots),
muss der Wert nachgezogen werden.

### DPoP-gebundene Tokens (Umstellung)

Der Agent verlangt je Issuer `dpop: required` (Standard): Tokens müssen per DPoP an den Geräteschlüssel gebunden sein (`cnf.jkt`). **Bruch:** Tokens ohne `cnf` werden nach dem Upgrade abgelehnt. Reihenfolge:

1. App und CLI aktualisieren. Sie senden immer DPoP-Nachweise, und Keycloak (≥ 26.4, Dev: 26.8.2) bindet Tokens schon dann, wenn ein gültiger Nachweis kommt, auch ohne Client-Einstellung.
2. Keycloak: im Client `kube-pulse` „Require DPoP bound tokens“ einschalten (`dpop.bound.access.tokens`). Früher darf das nicht sein, sonst sperrt es alte App-/CLI-Versionen aus (kein Nachweis).
3. Agent aktualisieren. Er lehnt danach ungebundene Tokens ab.

Während Schritt 1 und 2 sind die Tokens aktualisierter Clients bereits gebunden, alte Agenten akzeptieren sie weiterhin.

```yaml
issuers:
  - name: keycloak
    url: https://sso.example.org/realms/ops
    audience: kube-pulse
    dpop: required   # Standard
  - name: zitadel
    url: https://zitadel.example.org
    audience: "123456789012345678"
    dpop: optional   # Zitadel kann noch kein DPoP
```

Älteres Keycloak oder Zitadel: `dpop: optional` ([zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)). Restrisiko: ein abgegriffenes Token lässt sich zum Anmelden eines Geräts wiederverwenden; die App warnt, die CLI verlangt `--allow-unbound-token` und warnt bei jeder Nutzung. Helm lehnt `dpop: ""` ab. Hintergrund: [ADR-003](adr/003-device-enrollment.md).

*English:* Each issuer defaults to `dpop: required` (tokens must carry `cnf.jkt`). Breaking: tokens without `cnf` are rejected after upgrade. Order: (1) update app/CLI (they always send DPoP proofs, and Keycloak >= 26.4 binds tokens whenever a valid proof is sent, even without the client setting); (2) enable "Require DPoP bound tokens" on the Keycloak client (`dpop.bound.access.tokens`; doing it earlier locks out old app/CLI versions); (3) update the agent, which then rejects unbound tokens. During steps 1-2 tokens of updated clients are already bound and old agents still accept them. For older Keycloak or Zitadel (no DPoP yet, see link above) use `dpop: optional`; a leaked token can then be replayed to enroll a device (app warns, CLI needs `--allow-unbound-token`).

Wer den Puls lesen darf, regelt RBAC (`deploy/examples/rbac.yaml`):
Verb `get` auf `pulses` in der API-Gruppe `kubepulse.io`.

Health: Liveness/Readiness sind TCP-Proben auf 9090. Es gibt bewusst keinen
unauthentifizierten Health-Endpunkt.

## Einladungen (Anmeldung ohne OIDC)

Ab v0.5.0 kann ein Cluster ohne OIDC-Anbieter betrieben werden: Wer eine kubeconfig hat, lädt Personen per Link oder QR-Code ein. Das Telefon löst die Einladung einmal ein und bekommt ein Gerätezertifikat für den Nutzer `invite:<person>`; danach laufen alle Aufrufe ohne Token. OIDC und Einladungen laufen im selben Cluster nebeneinander. Begründung, Rechte und Risiken: [ADR-005](adr/005-invitation-enrollment.md); Prüfungen im Detail: [security-grpc.md](security-grpc.md#anmeldung-per-einladung-ohne-oidc).

### Einschalten

```yaml
# my-values.yaml
enrollCA:
  secretName: kube-pulse-enroll-ca   # Pflicht: die Zwischen-CA signiert die Gerätezertifikate
invite:
  enabled: true
issuers: []                          # darf leer sein, wenn nur Einladungen gelten
```

`invite.enabled` ohne `enrollCA.secretName` bricht den Chart-Render ab. Der Chart legt dann zusätzlich an: den Agent-Start mit `--invites`, eine Role mit `get`/`list`/`watch` auf `invitations` und `update` auf `invitations/status` (nur für den Agenten, im eigenen Namespace; kein `create`, kein `delete`) und die ClusterRole `kube-pulse-viewer` (`get` auf `pulses`). Gibt es `kube-pulse-viewer` schon (z. B. von Hand aus `deploy/examples/rbac.yaml`), bricht Helm ab: Entweder die ClusterRole vorher löschen oder sie für Helm übernehmen (Label `app.kubernetes.io/managed-by=Helm`, Annotationen `meta.helm.sh/release-name` und `meta.helm.sh/release-namespace`). Der Name `invite` ist als Issuer-Name gesperrt; der Agent startet nicht, wenn ein Issuer so heißt.

**Enrollment-CA vorher neu ausstellen.** Gerätezertifikate von Eingeladenen tragen die URI `kubepulse-invite://invite/<person>/<geräte-kennung>`. Die Name-Constraints der Zwischen-CA müssen den Host `invite` erlauben; ältere Zwischen-CAs tun das nicht. Mit `--invites` startet der Agent nur, wenn seine CA `invite` erlaubt, und nennt sonst den Grund. Neu ausstellen und das Secret ersetzen:

```sh
hack/issue-enrollment-ca.sh root.crt root.key ./out keycloak zitadel   # Issuer-Namen wie bisher
openssl x509 -in out/enroll-ca.crt -noout -text | grep -A3 'Name Constraints'   # muss URI:invite zeigen
```

Das Skript verlangt mindestens einen Issuer-Namen. Wer gar keinen OIDC-Anbieter hat, gibt einen unbenutzten Namen an (er erlaubt nur zusätzlich Identitäten `kubepulse://<name>/…`, die der Agent ohne Issuer nie ausstellt). Bestehende OIDC-Geräte bleiben gültig, wie bei jeder Erneuerung der Zwischen-CA.

**`POD_NAMESPACE`.** Der Agent liest Einladungen und Sperren im eigenen Namespace und startet ohne `POD_NAMESPACE` nicht. Der Chart setzt die Variable (Downward API); wer das Deployment selbst baut, muss sie setzen.

### CRDs bei Installation und Upgrade

Der Chart bringt zwei CRDs mit: `deploy/helm/kube-pulse/crds/invitations.kubepulse.io.yaml` und `crds/revocations.kubepulse.io.yaml`. **Helm installiert CRDs nur bei der Erstinstallation und aktualisiert sie bei `helm upgrade` nie** (`--skip-crds` überspringt sie auch bei der Installation). Bei einem bestehenden Release also beide Dateien **vor** dem Upgrade des Agenten anwenden:

```sh
base=https://raw.githubusercontent.com/marcobockelbrink/kube-pulse/v1.6.0/deploy/helm/kube-pulse/crds
kubectl apply -f "$base/invitations.kubepulse.io.yaml" -f "$base/revocations.kubepulse.io.yaml"
helm upgrade kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
  --version 1.6.0 -n kube-pulse -f my-values.yaml
```

**Reihenfolge für eine bestehende Installation:** (1) die beiden CRD-Dateien anwenden (siehe oben), (2) die Enrollment-CA mit `hack/issue-enrollment-ca.sh` neu ausstellen, sodass sie `invite` erlaubt, und das Secret `enrollCA.secretName` aktualisieren, (3) Chart und Agent aktualisieren, (4) erst danach `invite.enabled: true` setzen und erneut `helm upgrade` ausführen. Der Agent liest die Zwischen-CA nur beim Start: Pods nach dem Austausch des Secrets neu starten (`kubectl -n kube-pulse rollout restart deployment/kube-pulse`, falls Schritt 3 sie nicht ohnehin neu startet).

Was der Agent tut, wenn eine CRD fehlt:

- **Revocation-CRD fehlt:** Der Agent bedient weiter (sonst sperrte das Upgrade von v0.4.0 alle aus), prüft aber keine Gerätesperren. Er warnt im Log: `device revocations not enforced: the Revocation CRD is not installed (helm upgrade does not install CRDs; apply the chart's crds/)`. Mit der CRD gelten Sperren ab dann. Jeder andere Zustand, in dem die Sperren nicht lesbar sind (Rolle fehlt, API-Fehler, Zeitüberschreitung), beantwortet alle Aufrufe mit „nicht verfügbar“.
- **Invitation-CRD fehlt (mit `invite.enabled`):** Einladungen sind „nicht verfügbar“, Einlösen und Aufrufe eingeladener Geräte scheitern. Warnung im Log: `invitations unavailable: Invitation resources cannot be read (is the Invitation CRD installed and the agent's Role present?)`. OIDC-Geräte sind nicht betroffen.

### Betrieb

- **Rate-Grenze am Anmelde-Port.** Das Einlösen hat ein eigenes Budget (gleicher Wert wie die Geräte-Anmeldung, `enrollRatePerIP`, 30 je Minute, je Replika) je **TCP-Gegenstelle**. Hinter einem Load Balancer, der die Quelladresse umschreibt (SNAT, `externalTrafficPolicy: Cluster`), sehen alle Telefone dieselbe Adresse (IPv6 je /48) und teilen ein Budget; dann meldet die App „Zu viele Versuche“. Die Client-IP erhalten, z. B. mit `service.externalTrafficPolicy: Local` (Standard im Chart für `LoadBalancer`/`NodePort`).
- **Uhren.** Der Signierer setzt den Beginn der Gültigkeit eine Minute zurück. Geht die Uhr einer Replika mehr als eine Minute nach, lehnt sie ein frisches Zertifikat als noch nicht gültig ab. Uhren der Knoten per NTP abgleichen. Die CLI gleicht kleine Abweichungen ihrer eigenen Uhr gegen den API-Server aus und zeigt das gespeicherte Ablaufdatum.
- **Zwei Replikas.** Jede Replika hat ihren eigenen Watch auf die Einträge. Kurz nach dem Einlösen oder Verlängern (etwa 2 Minuten nach der Ausstellung ist das Fenster zu, meist reichen Sekunden) sieht eine andere Replika den Eintrag vielleicht noch nicht und antwortet „nicht verfügbar“; die App zeigt in der Liste „Keine Verbindung“ (Detailansicht: „Der Agent ist gerade nicht erreichbar.“) und versucht es erneut. Eine Replika, die die Verbindung zur Kubernetes-API verloren hat, antwortet spätestens 5 Minuten, nachdem sie den Verlust bemerkt hat, „nicht verfügbar“, nie „Zugriff“ (ein still hängender Watch fällt erst auf, wenn der Client ihn abbricht).

### Person einladen

Mit der kubeconfig eines Admins (Rechte siehe unten), der Server-CA als PEM-Datei (die CA hinter dem Server-Zertifikat, wie bei `setup-link`) und den Adressen, unter denen das Telefon den Agenten erreicht:

```sh
kubepulse invite anna --name Prod \
  --addr pulse.example.org:9090 --enroll-addr pulse.example.org:9443 \
  --server-ca server-ca.pem --context my-admin-context --qr
```

Ausgabe (Platzhalter in `<…>`; der Code ist ein Geheimnis):

```
Einladung inv-k7m2xqeabc für anna angelegt, gültig 15m0s bis 2026-12-12 14:30.
Bindung kube-pulse-invite-anna → ClusterRole kube-pulse-viewer angelegt.

kubepulse://add?v=3&name=Prod&as=anna&addr=pulse.example.org%3A9090&enroll=pulse.example.org%3A9443&caf=<Fingerabdruck der Server-CA>&inv=inv-k7m2xqeabc.<Code>

<QR-Code>

Hinweis: Der Link ist ein Geheimnis: einmal einlösbar, nur bis 2026-12-12 14:30 gültig. Nur an anna geben.
```

- **Der Link (und der QR-Code) ist ein Einmal-Geheimnis.** Wer ihn zuerst einlöst, ist `anna`. Gültig sind standardmäßig 15 Minuten, mit `--valid` höchstens 24 Stunden (`--valid 2h`). Über einen vertrauenswürdigen Weg übermitteln, nicht in Tickets oder Chats mit vielen Mitlesern ablegen.
- **Person:** Kleinbuchstaben, Ziffern und Bindestrich, 1 bis 40 Zeichen (`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`). `list` und `revoke` sind als Name nicht möglich. Mehrere Einladungen für denselben Namen sind erlaubt: Jede ist ein weiteres Gerät.
- **Bindung:** Ohne `--no-binding` legt die CLI die ClusterRoleBinding `kube-pulse-invite-<person>` an (Rolle `kube-pulse-viewer`, Nutzer `invite:<person>`) mit dem Label `app.kubernetes.io/managed-by=kubepulse-cli`. Eine schon vorhandene Bindung mit anderem Inhalt überschreibt sie nicht, sondern bricht ab.
- **`--no-binding` (GitOps):** Die CLI legt nur die Einladung an. Die Bindung kommt aus dem Repository, gleichwertig zu dem, was die CLI sonst anlegt:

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

  Ohne Bindung meldet die App beim Einlösen, die Einladung sei in Ordnung, der Zugang aber „noch nicht freigegeben“; nach dem Anlegen der Bindung klappt derselbe Link noch einmal (solange er gültig ist). Vorlage: `deploy/examples/rbac.yaml`.
- **Wer Einladungen anlegen darf, vergibt Identitäten:** Hat der Name `anna` schon eine Bindung, reicht `create` auf `invitations` im Namespace des Agenten, um ein weiteres Gerät als `anna` einzurichten. Ebenso gleicht `update` auf `invitations/status` einem Zugang (der Chart gibt es nur dem Agenten). Beides nur Personen geben, die auch RBAC-Bindungen vergeben dürften.
- **App-Version:** Die App muss Einladungen kennen: iOS ab Build 11 (TestFlight), Android ab der Version mit Einladungen. Ältere Apps lehnen einen Link mit `v=3` als ungültig ab („Das ist kein gültiger kube-pulse-Einrichtungs-Link.“). Der Agent muss v0.5.0 oder neuer sein und mit `invite.enabled` laufen, sonst meldet die App, der Agent könne keine Einladungen einlösen („zu alt oder Einladungen ausgeschaltet“).

### Einladungen ansehen und entziehen

```sh
kubepulse invite list [--context C] [--namespace kube-pulse]
```

```
PERSON  EINLADUNG       STATUS
anna    inv-k7m2xqeabc  eingelöst 2026-12-12 14:21, Gerät 3f9a1c07, Zertifikat bis 2027-01-11 14:21
ben     inv-p3d5wzhjt2  offen bis 2026-12-12 15:05
```

`list` löscht abgelaufene, nie eingelöste Einladungen und meldet die Zahl; erst 2 Minuten nach dem Ablauf (Uhren-Toleranz), davor steht „gerade abgelaufen“. Eingelöste Einträge löscht es **nie**, auch nicht mit abgelaufenem Zertifikat: Sie sind der Zugangs-Nachweis des Geräts.

```sh
kubepulse invite revoke anna                      # alle Geräte von anna, dazu die Bindung (nur wenn die CLI sie angelegt hat)
kubepulse invite revoke anna --device 3f9a1c07    # nur dieses Gerät (ganze Kennung oder eindeutiger Anfang, mindestens 8 Zeichen)
kubepulse invite revoke anna --id inv-k7m2xqeabc  # nur diese Einladung
```

`--device` und `--id` lassen die Bindung stehen; eine Bindung ohne das Label der CLI (z. B. aus GitOps) löscht `revoke` nie und weist darauf hin. Offene Streams des Geräts enden sofort und neue Aufrufe werden abgelehnt (auf einer Replika mit aktuellem Watch; sonst spätestens 5 Minuten nach dem bemerkten Verlust der API-Verbindung); ein schon laufender Einzelaufruf wird noch fertig. Das Telefon zeigt „Zugang entzogen“ und braucht eine neue Einladung.

**Einzelne Zertifikate sperren** (jedes Gerät, auch OIDC):

```sh
kubepulse device revoke <seriennummer> [--valid 30d]
```

Die Seriennummer steht im Audit-Log (Feld `cert_serial`, Hex) und (für OIDC-Geräte) in den Cluster-Einstellungen der App. Das Kommando legt ein Objekt `revocations.kubepulse.io` an, das nach `--valid` abläuft (Standard 30 Tage, höchstens 90 Tage; Einheiten `d`, `h`, `m`). **Es sperrt dieses eine Zertifikat, nicht das Gerät und nicht die Person:** Ein OIDC-Nutzer kann sich mit gültiger Anmeldung neu registrieren (dann beim Anmeldedienst sperren oder die RBAC-Bindung entfernen). Ein eingeladenes Gerät entfernt man mit `invite revoke --device`; eine Sperre der Seriennummer stoppt dort kein schon ausgestelltes, noch nicht benutztes neues Zertifikat einer Verlängerung. Die Sperre läuft nach `--valid` ab, unabhängig vom Zertifikat; mit kurzer `--valid` wird ein noch gültiges Zertifikat wieder angenommen. Offene Streams des Zertifikats enden sofort, neue Aufrufe werden abgelehnt, ein schon laufender Einzelaufruf wird noch fertig.

### Rechte der Admins

| Kommando | Rechte der kubeconfig |
|---|---|
| `invite <person>` | `invitations.kubepulse.io` (im Namespace des Agenten): `create`, `delete` (zum Aufräumen bei Fehlern); `clusterroles` `get` auf `kube-pulse-viewer`; `clusterrolebindings`: `get`, `create` (und `delete` für das Aufräumen); `bind` auf die ClusterRole `kube-pulse-viewer` (oder deren Regeln selbst halten: `get` auf `pulses.kubepulse.io`); mit `--no-binding` entfallen die letzten drei |
| `invite list` | `invitations`: `list`, `delete` (Aufräumen) |
| `invite revoke` | `invitations`: `list`, `delete`; `clusterrolebindings`: `get`, `delete` (nur ohne `--device`/`--id`) |
| `device revoke` | `revocations.kubepulse.io` (im Namespace): `create`, `get` |

Ohne `bind` verweigert Kubernetes das Anlegen der Bindung. Beispiel-Rollen: `deploy/examples/rbac.yaml`. Die CLI spricht nur mit dem Kubernetes-API-Server, nie mit dem Agenten.

*English:* Invitations (v0.5.0) need `invite.enabled: true` and `enrollCA.secretName`; `issuers` may then be empty. Re-issue the enrollment CA with `hack/issue-enrollment-ca.sh` first (it must permit the URI host `invite`; the agent refuses `--invites` otherwise; the script needs at least one issuer name, use an unused one if you have no OIDC provider). The agent needs `POD_NAMESPACE`. **Helm does not install or update CRDs on `helm upgrade`**: apply `crds/invitations.kubepulse.io.yaml` and `crds/revocations.kubepulse.io.yaml` before upgrading the agent. Without the Revocation CRD the agent keeps serving but enforces no revocations and logs a warning; without the Invitation CRD invitations are unavailable. The redemption limit (30 per minute per replica) is keyed on the TCP peer: behind a load balancer that rewrites source addresses all phones share one bucket, so preserve client IPs (e.g. `externalTrafficPolicy: Local`). Keep replica clocks in sync (NTP). Right after a redemption or renewal a device may briefly see "No connection" on another replica. Invite with `kubepulse invite <person> --name N --addr H:9090 --enroll-addr H:9443 --server-ca FILE [--valid 15m] [--no-binding] [--qr]`; the link is a one-time secret, valid 15 minutes by default and 24 hours at most; `--no-binding` skips the ClusterRoleBinding for the user `invite:<person>` (GitOps). `kubepulse invite list`, `invite revoke <person> [--device ID | --id INVITATION]` and `kubepulse device revoke <serial>` (blocks one certificate, not a person). Whoever may create `Invitation` objects (or update their status) grants identities and access. Apps before iOS build 11 reject a `v=3` link as invalid ("This is not a valid kube-pulse setup link."). Admin rights per command: see the table above and `deploy/examples/rbac.yaml`.

## Hinter einem Reverse-Proxy (PROXY-Protokoll)

Reicht ein Reverse-Proxy die TLS-Verbindung nur durch (z. B. Traefik mit `IngressRouteTCP` und `tls.passthrough`), sieht der Agent als Absender nur den Proxy. Dann gelten `maxConnsPerIP` und `enrollRatePerIP` für alle Geräte gemeinsam, und im Audit-Log steht die Adresse des Proxys. Ab v0.7.0 kann der Agent die echte Adresse aus dem PROXY-Protokoll lesen (v1 und v2, beide Ports):

```yaml
proxyProtocol:
  trustedCIDRs: ["10.244.0.0/16"]   # nur die Netze des Proxys, z. B. das Pod-Netz
```

Am Proxy muss das Senden dazu eingeschaltet sein. Bei Traefik ab v3.5.2 über einen `ServersTransportTCP` im Namespace des Agenten, auf den der Service der Route verweist:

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
# in der IngressRouteTCP, je Route:
services:
  - name: kube-pulse
    port: 9090
    serversTransport: kube-pulse-proxy
```

Ältere Traefik-Versionen setzen es direkt am Service der Route (`proxyProtocol: {version: 2}`, seit v3.5.2 abgekündigt). Der Agent nimmt Version 1 und 2 an; welche Form der Proxy nutzt, ist ihm gleich. TLS-Passthrough bleibt an der Route (`tls.passthrough: true`), der `ServersTransportTCP` bekommt keinen `tls`-Block.

Was gilt:

- **Absender aus der Liste:** Die PROXY-Zeile ist Pflicht. Fehlt sie, ist sie kaputt, kommt sie nicht binnen 5 s oder nennt sie keine Client-Adresse, schließt der Agent die Verbindung. Beides also gemeinsam einschalten: erst die Liste setzen und danach den Proxy umstellen heißt, dass dazwischen keine Verbindung durchkommt (und umgekehrt).
- **Jeder andere Absender:** Es wird keine Zeile gelesen, es zählt seine echte Adresse.
- **Prüfungen des Kubelets:** funktionieren in beiden Fällen weiter. Sie sind TCP-Prüfungen und brauchen nur den Verbindungsaufbau. Steht der Knoten in der Liste, schließt der Agent die Verbindung danach still: Eine Verbindung, die ohne ein Byte wieder endet, gilt nicht als Ablehnung und steht nicht im Log.
- **Im Log:** Lehnt der Agent Verbindungen eines Absenders aus der Liste ab, schreibt er höchstens einmal je Minute `connection from a trusted proxy refused` mit Grund und Anzahl. Steht das im Log, sendet der Proxy die Zeile nicht.
- **Leer (Standard):** aus, es wird nie eine Zeile gelesen.

Wer in der Liste steht, kann eine beliebige Client-Adresse nennen: Er kann damit das Audit-Log täuschen, die Grenzen je Adresse umgehen oder das Budget einer fremden Adresse aufbrauchen. Deshalb das engste Netz eintragen, das den Proxy abdeckt, und eingehend per NetworkPolicy nur den Proxy zulassen (`networkPolicy.ingressFrom`). Steht das ganze Pod-Netz in der Liste, ist diese Policy die eigentliche Grenze, und bei vielen CNIs (Cilium, Flannel, Calico mit IPIP) liegen auch die Adressen der Knoten darin: Was über einen Knoten hereinkommt (hostNetwork-Pods, ein NodePort oder ein Load Balancer mit `externalTrafficPolicy: Cluster`), gilt dann ebenfalls als vertraut. Den Agenten deshalb nicht zusätzlich über NodePort oder Load Balancer veröffentlichen. Der Agent startet nicht mit einem Eintrag, der kein Netz in CIDR-Form ist, und nicht mit `0.0.0.0/0` oder `::/0`.

*English:* Behind a reverse proxy that passes TLS through, set `proxyProtocol.trustedCIDRs` to the proxy's networks and make the proxy send the PROXY protocol (Traefik from v3.5.2: a `ServersTransportTCP` with `proxyProtocol: {version: 2}`, referenced by `serversTransport` on the route's service; older versions: `proxyProtocol` on the service itself). Connections from those networks must then start with a PROXY line, and the client address named there counts for the limits per address and the audit log; all other senders are treated as before. Switch both sides together. Only list the proxy's networks: a listed sender can name any client address.

## Push-Benachrichtigungen

Push ist im Chart aus (`push.enabled: false`). Eingeschaltet meldet der Agent jeden Wechsel der Ampel an das Relay; das Relay gibt ihn über Apple (APNs) bzw. Google (FCM) an die Telefone weiter. Der Auslöser sitzt deshalb im Cluster: Nur der Agent bemerkt einen Wechsel, während die App geschlossen ist. Ablauf und Datenschutz: [architecture.md → Push](architecture.md#push), Relay: [relay.md](relay.md).

**Wer schaltet ein?** Der Betreiber des Clusters, nicht die App. Die App liest nur; zum Einschalten gehören ein Secret, eine geänderte Agent-Konfiguration und eine ausgehende Verbindung ins Internet. Die Schalter in der App (Rot, Gelb, Wieder grün, Nicht erreichbar, Sicherheitslücken, Zertifikate, verschwundene Nodes, Support-Ende) legen nur fest, welche Mitteilungen eine Person sehen will, und wirken erst, wenn Push am Agenten läuft.

### Einschalten

Am einfachsten mit dem Skript. Es prüft, ob das Relay antwortet, legt das Secret an (falls es fehlt; der Schlüssel wird nie angezeigt) und gibt die Zeilen für die Values-Datei aus. `helm upgrade` führt es nicht aus:

```sh
hack/enable-push.sh --context my-admin-context        # optional: --kubeconfig, --namespace, --secret, --relay-url (nur https://<host>; anderer Port: von Hand mit networkPolicy.relayPort)
```

Von Hand sind es dieselben drei Schritte:

```sh
# 1. Push-Schlüssel (64 Hex-Zeichen) als Secret, einmal je Cluster.
#    Über stdin, damit der Schlüssel nicht in der Prozessliste steht.
openssl rand -hex 32 | tr -d '\n' | kubectl -n kube-pulse create secret generic kube-pulse-push \
  --from-file=push_key=/dev/stdin
```

```yaml
# 2. my-values.yaml
push:
  enabled: true
  secretName: kube-pulse-push
  relayURL: https://api.kube-puls.bockelbrink.net   # Standard; eigenes Relay: dessen Adresse
networkPolicy:
  relayCIDRs: ["203.0.113.20/32"]                    # dig +short <Host von push.relayURL>
```

```sh
# 3. ausrollen
helm upgrade kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
  --version 1.6.0 -n kube-pulse -f my-values.yaml
```

| Value | Default | Bedeutung |
|---|---|---|
| `push.enabled` | `false` | Agent meldet Status-Wechsel an das Relay |
| `push.secretName` | – (Pflicht, wenn an) | Secret mit Key `push_key` |
| `push.relayURL` | `https://api.kube-puls.bockelbrink.net` | Adresse des Relays |
| `networkPolicy.relayCIDRs` / `relayPort` | leer / `443` | Adressen des Relays; Pflicht, wenn Push und NetworkPolicy an sind (sonst bricht der Chart-Render ab) |

### Prüfen

- **Agent-Log:** `kubectl -n kube-pulse logs -l app.kubernetes.io/name=kube-pulse --tail=-1 | grep -i "push relay"` (ohne `--tail=-1` zeigt kubectl mit Label-Auswahl nur die letzten 10 Zeilen je Pod, und die Warnung steht nur einmal je Störung im Log). `push relay not reachable, reports are retried` ohne spätere Zeile `push relay reachable again` heißt: Der Agent erreicht das Relay nicht (`error_class=timeout`: meist die NetworkPolicy oder eine Firewall; `error_class=network` oder `request`: das Relay selbst, mit `curl https://<relay>/healthz` prüfen; `status_code=…`: das Relay lehnt ab). Der Agent versucht es weiter (Pause 5 Sekunden bis 5 Minuten). **Keine Zeile beweist nichts:** Der Agent loggt nicht, dass Push läuft; so sieht das Log auch aus, wenn Push aus ist.
- **App:** Der sichere Test. Auf der Seite des Clusters holt die App die Push-Einstellung vom Agenten (`GetPushConfig`); beim Hinzufügen eines Clusters nur, wenn in der App ein Schalter für neue Cluster an ist. Läuft Push, lassen sich dort die Schalter setzen. Ist Push am Agenten aus, zeigt die App „Push ist beim Agenten dieses Clusters ausgeschaltet. Zum Einschalten im Helm-Chart push.enabled=true und push.secretName setzen.“, und im Audit-Log des Agenten steht für `method=/kubepulse.v1.PulseService/GetPushConfig` das Ergebnis `result=FailedPrecondition`.
- **Mitteilungen** müssen auf dem Telefon für die App erlaubt sein.

### Betrieb

- **Schlüssel behalten.** Aus `push_key` leitet der Agent die Cluster-Kennung und die Schlüssel für das Relay ab. Ein neuer Schlüssel ist für das Relay ein neuer Cluster: Alle Telefone müssen sich neu für Push anmelden. Das Secret deshalb mitsichern und nicht ohne Grund ersetzen.
- **Adresse des Relays.** Ändert sich die Adresse hinter `push.relayURL`, muss `networkPolicy.relayCIDRs` nachgezogen werden; sonst meldet der Agent `push relay not reachable` mit `error_class=timeout`.
- **Was den Cluster verlässt:** Cluster-Kennung, Status und verschlüsselte Details, je Hinweis (CVE, Zertifikat, Node, Support-Ende) ein Kennzeichen, die Stufe und ein verschlüsselter Kurztext, die verschlüsselten Cluster-Einstellungen, dazu technische Angaben (Replika, Zeit, beim ersten Kontakt zwei abgeleitete Schlüssel); vollständig in [architecture.md → Push](architecture.md#push). Clusternamen und Klartext-Details sehen weder Relay noch Apple oder Google.
- **Ausschalten:** `push.enabled: false` und `helm upgrade`. Der Agent baut dann keine Verbindung zum Relay mehr auf, und die NetworkPolicy gibt keinen Ausgang dorthin frei. Schon angemeldete Telefone bleiben beim Relay eingetragen, bekommen aber nichts mehr.

## Schlafende und nicht erreichbare Cluster (ab v0.8.0)

Ab v0.8.0 meldet sich der Agent beim Herunterfahren beim Push-Relay ab, und der Relay bemerkt
Cluster, die sich 20 Minuten nicht melden. Die Apps bekommen dafür den Schalter „Nicht
erreichbar“ und Schlafzeiten je Cluster. Verhalten und Einstellungen des Relays stehen in
[relay.md](relay.md).

- **Reihenfolge beim Upgrade: erst der Relay, dann Agenten und Apps.** Ein älterer Relay lehnt
  den neuen Schalter ab; die Apps melden sich dann ohne ihn an und blenden Schalter und
  Schlafzeiten für diesen Cluster aus.
- **Agent an einem älteren Relay:** arbeitet wie bisher, seine Abmeldung bleibt ohne Wirkung.
- **Am Agenten ist nichts einzustellen:** keine neuen Chart-Werte, keine neuen Rechte, keine
  neue Netzwerkfreigabe. Voraussetzung ist wie bisher `push.enabled: true`.
- **Eigener Relay:** `RELAY_PUBLIC_URL` setzen und nach dem Start im Log die Zeile
  `selfcheck: relay reaches its own public address` prüfen ([relay.md](relay.md)).
- **Schlafmodus des Clusters (z. B. Gardener-Hibernation):** Die Schlafzeiten stellt man in der
  App ein; der Agent liest den Zeitplan des Clusters nicht aus.

*English:* Since v0.8.0 the agent signs off from the push relay on shutdown, and the relay notices
clusters that have not reported for 20 minutes; the apps add the switch "Unreachable" and sleep
times per cluster. Upgrade the relay first, then agents and apps: an older relay rejects the new
switch, and the apps then hide it and the sleep times for that cluster. Nothing to configure on the
agent (no new chart values, permissions or network access; `push.enabled: true` as before). When you
run your own relay, set `RELAY_PUBLIC_URL` and check the log for
`selfcheck: relay reaches its own public address`. Sleep times are set in the app; the agent does
not read the cluster's hibernation schedule. Details: [relay.md](relay.md).

## Pod-Details und Auslastung (ab v0.6.0)

Ab v0.6.0 zeigt die App zu Pods mit Problemen Grund, Exit-Code, Container und Image, meldet
Pods, die seit fünf Minuten nicht starten, und zeigt die Auslastung von CPU, RAM und Pod-Plätzen
je Node und für den Cluster. Was der Agent dafür liest und schickt, steht in
[architecture.md](architecture.md#ampel).

| Wert | Standard | Wirkung |
|---|---|---|
| `metrics.enabled` | `true` | Der Agent liest den aktuellen Verbrauch je Node vom Metrics-Server. Dafür bekommt seine ClusterRole `list` auf `nodes` in `metrics.k8s.io`. `false` nimmt das Recht weg; die App zeigt dann nur die Reservierung. |
| `podDetails.images` | `true` | Image-Namen der Pods mit Problemen gehen an die App. `false` lässt sie weg (sie verraten Versionen und Registry-Adressen). |

- **Beim Upgrade:** Mit dem Chart 0.6.0 bekommt der Agent das Leserecht auf die Messwerte von selbst.
  Wer das nicht will, setzt vor dem Upgrade `metrics.enabled: false`.
- **Ohne Metrics-Server** fehlt nur der Verbrauch. Der Agent meldet das einmal im Log
  („Messwerte der Nodes nicht lesbar“, mit `lang: en` „node metrics not readable“) und einmal, wenn sie wieder da sind.
- **Keine neue Netzwerkfreigabe:** Die Messwerte kommen über den API-Server.
- **Beide Schalter** nehmen nur `true` oder `false` ohne Anführungszeichen; alles andere bricht
  `helm upgrade` mit einer Meldung ab, statt das Recht oder die Namen stillschweigend zu lassen.
- **Neue Ampel-Regel:** Ein Pod, der seit fünf Minuten nicht startet, macht den Cluster gelb und
  löst wie ein abstürzender Pod eine Benachrichtigung aus. Ältere Apps zeigen dafür keinen Grund an.

*English:* Since v0.6.0 the app shows reason, exit code, container and image of problem pods,
reports pods that have not been able to start for five minutes, and shows CPU, memory and pod-slot
usage per node and for the cluster. `metrics.enabled` (default `true`) grants the agent `list` on
`nodes` in `metrics.k8s.io` to read current usage; `false` removes the permission and the app shows
requests only. `podDetails.images` (default `true`) controls whether image names are sent. Both
switches accept real booleans only. No new network access is needed. Older apps show no reason for a
yellow caused by a stuck pod.

## Ablaufende Kern-Zertifikate

Der Agent liest das Ablaufdatum der Zertifikate, an denen der Cluster hängt, und meldet sie in
der App (Cluster-Detail, Mitteilungen 30 Tage, 7 Tage, 1 Tag vorher und „abgelaufen“). Die Ampel
ändert sich nie dadurch. Gelesen werden: die Cluster-CA, das Zertifikat jedes API-Servers (Adressen
aus den EndpointSlices von `default/kubernetes`), die Client- und Front-Proxy-CA der ConfigMap
`kube-system/extension-apiserver-authentication`, die `caBundle`-Felder der Webhooks und
APIServices und das Serving-Zertifikat jedes Kubelets (TLS-Handshake auf Port 10250, ohne
Client-Zertifikat, nichts wird gesendet). Der Agent prüft die Kette gegen eine leere CA-Liste und bricht den Handshake
nach dem Server-Zertifikat ab; Kubelet und API-Server vermerken das evtl. als `TLS handshake error … bad
certificate` (wenige Zeilen alle 6 Stunden, kein Fehler). Das Client-Zertifikat des Kubelets ist von außen nicht
sichtbar. Alle 6 Stunden, neue Nodes beim nächsten Puls. **Keine Secrets**: der Agent bekommt kein
Leserecht darauf.

Neue Rechte (rein lesend, alle vom Chart):

| Wo | Recht |
|---|---|
| ClusterRole | `list` auf `validatingwebhookconfigurations` und `mutatingwebhookconfigurations` (`admissionregistration.k8s.io`), `list` auf `apiservices` (`apiregistration.k8s.io`) |
| Role in `default` (`templates/role-certs.yaml`) | `list` auf `endpointslices` (`discovery.k8s.io`) |
| Role in `kube-system` (`templates/role-certs.yaml`) | `get` auf die ConfigMap `extension-apiserver-authentication` (per `resourceNames`) |

Wer den Agenten ohne das Chart aktualisiert, bekommt die übrigen Zertifikate weiter; was das
Recht nicht deckt, meldet der Agent einmal im Log und hält den letzten Stand bis zu 24 Stunden.

**Kubelets und NetworkPolicy.** `certificates.kubelet` ist standardmäßig `true`. Mit eingeschalteter
NetworkPolicy darf der Agent die Nodes nur erreichen, wenn `networkPolicy.nodeCIDRs` gesetzt ist
(Port `networkPolicy.kubeletPort`, Standard `10250`). Ohne `nodeCIDRs` rendert das Chart ohne Fehler,
ohne Egress-Regel, und der Agent wählt keinen Kubelet an (kein Warten auf Zeitüberschreitungen).

**Bestandsinstallationen mit NetworkPolicy:** Nach dem Upgrade ist `nodeCIDRs` leer, und die App
zeigt „Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs setzen“, bis es gesetzt ist.
Das ist gewollt, weil der Schalter standardmäßig an ist; die übrigen Zertifikate erscheinen sofort.
Wer die Kubelets nicht prüfen will, setzt `certificates.kubelet: false` (dann zeigt die App
„Kubelet-Prüfung im Chart ausgeschaltet“).

Die Adressen der Nodes finden (die InternalIPs, die der Agent anwählt):

```sh
kubectl get nodes -o jsonpath='{range .items[*]}{.status.addresses[?(@.type=="InternalIP")].address}{"\n"}{end}'
```

Daraus ein oder mehrere CIDRs bilden, die alle Nodes abdecken (z. B. das Node-Subnetz
`10.0.0.0/24`, oder je Node `/32`), und eintragen:

```yaml
networkPolicy:
  nodeCIDRs: ["10.0.0.0/24"]
  kubeletPort: 10250        # nur ändern, wenn die Kubelets anders lauschen
```

Das Netz der Nodes muss den Port erreichbar machen (Firewall der Nodes, bei Cilium
`policy-cidr-match-mode: nodes`, siehe oben). Teilweise erreichbar zeigt die App als „N Kubelets
nicht erreichbar“.

*English:* The agent reads the expiry of the certificates the cluster depends on and shows them in
the app (cluster detail; notifications 30 days, 7 days, 1 day before and on "expired"). The light
never changes because of them. Read: the cluster CA, the certificate of every API server (addresses
from the EndpointSlices of `default/kubernetes`), the client and front-proxy CA from the ConfigMap
`kube-system/extension-apiserver-authentication`, the `caBundle` fields of webhooks and APIServices
and each kubelet's serving certificate (TLS handshake on port 10250, no client certificate, nothing
is sent). The agent verifies the chain against an empty CA list and aborts the handshake after the
server certificate; kubelets and API servers may log this as `TLS handshake error … bad certificate`
(a few lines every 6 hours, not an error). The kubelet's client certificate is not visible from outside. Every 6 hours, new nodes at
the next pulse. **No Secrets**: the agent gets no read access to them. New rights (read-only, all
from the chart): ClusterRole `list` on `validatingwebhookconfigurations`, `mutatingwebhookconfigurations`
and `apiservices`; Role in `default` `list` on `endpointslices`; Role in `kube-system` `get` on the
ConfigMap `extension-apiserver-authentication` (by `resourceNames`). With a new agent and an old chart
the other certificates keep working; what a missing right does not cover is logged once and the last
state is kept for up to 24 hours. `certificates.kubelet` defaults to `true`. With the NetworkPolicy on,
the agent can reach the nodes only if `networkPolicy.nodeCIDRs` is set (port `networkPolicy.kubeletPort`,
default `10250`); with it empty the chart renders without error and without an egress rule, and the
agent does not dial any kubelet. **Existing installs with a NetworkPolicy:** after the upgrade
`nodeCIDRs` is empty and the app shows "Kubelet certificates not reachable – set
networkPolicy.nodeCIDRs" until it is set; this is intended because the switch is on by default.
Set `certificates.kubelet: false` to skip kubelets. Find the node addresses with
`kubectl get nodes -o jsonpath='{range .items[*]}{.status.addresses[?(@.type=="InternalIP")].address}{"\n"}{end}'`
and enter a CIDR that covers all nodes (the node subnet, or one `/32` per node). The nodes' firewall
must allow the port (Cilium: `policy-cidr-match-mode: nodes`).

## Updates und Renovate

Agent und App entwickeln sich getrennt. Damit ein Cluster-Admin nicht raten muss, ob beide
noch zusammenpassen, tragen sie eine **Protokollstufe** (eine ganze Zahl; heute 1).

- Die App nennt dem Agenten ihre Stufe bei jedem Aufruf. Ist sie unter der Untergrenze des
  Agenten (`MinAppLevel`), lehnt der Agent ab (`app_too_old`), noch vor der Anmeldeprüfung, und
  liefert keine Daten.
- Der Agent nennt seine Stufe und die Untergrenze im Puls. Ist der Agent für die App zu alt,
  zeigt die App das an.
- Fehlt eine Angabe (ältere App oder älterer Agent), gilt Stufe 1. Nichts wird gesperrt, solange
  niemand die Stufe anhebt.

Was Nutzer in der Android- und der iOS-App sehen: „App-Update nötig“ (App zu alt für den
Agenten, mit Knopf zum Store) oder „Agent zu alt“ (bitte den Cluster-Admin fragen).

Renovate-Tipp:

- Die Stufe steigt nur bei einem Bruch im Protokoll, nicht bei jeder Version. Vor einem
  Minor-/Major-Update des Agenten die Release-Hinweise nach „Protokollstufe“ durchsuchen.
- Agent-Image und Chart zusammen in einer Gruppe aktualisieren; Minor-Versionen festhalten
  (z. B. `rangeStrategy: pin`), und Updates mit gestiegener Stufe erst ausrollen, wenn die
  Apps der Nutzer aktuell sind.
- Reihenfolge bei gestiegener Stufe: erst App-Update im Store abwarten, dann den Agenten.

*English:* Agent and app carry a **protocol level** (an integer, currently 1). The app sends its
level on every call; if it is below the agent's minimum (`MinAppLevel`) the agent refuses with
`app_too_old` before authentication and returns no data. The agent reports its level and minimum
in the pulse, so the app can tell when the agent is too old. A missing value means level 1, so
nothing is locked out until someone raises the level. In the Android and iOS apps users see
"App update needed" (with a button to the store) or "Agent too old" (ask the cluster admin). Renovate: the level only rises on a protocol break, so search the release notes for
"Protokollstufe" before a minor/major agent update, group image and chart together, pin minor
versions, and with a raised level wait until users' apps are updated before rolling out the agent.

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

## iPhone im Heimnetz / iPhone on the home network

**Nur für Entwicklung. / Development only.**

### Deutsch

Die iOS-App erreicht Dev-Keycloak und Agent über das WLAN. Dazu braucht der Mac eine
LAN-IP, die Zertifikate tragen diese IP, und die Anmeldeseite muss dem iPhone
vertrauen. Alles hier ist offen für das Heimnetz, solange du testest; danach
aufräumen. Echte Cluster nutzen einen Anmeldedienst mit öffentlichem Zertifikat.

1. LAN-IP des Macs ermitteln (WLAN), z. B. `ipconfig getifaddr en0`; im Folgenden
   `<lan>`. Ändert sich die IP, die Schritte 2 bis 5 wiederholen.
2. Zertifikate mit der IP als zusätzlichem SAN erzeugen:
   `hack/dev-certs.sh ~/kube-pulse-dev keycloak IP:<lan>` (weitere SANs wie
   `DNS:mac.local` sind möglich). Danach `tls.crt` und `tls.key` neu nach
   `hack/dev/keycloak/certs/` kopieren.
3. Keycloak mit dieser Adresse starten, gebunden an genau diese IP (nie `0.0.0.0`):
   `KC_HOSTNAME=https://<lan>:8443 KC_BIND=<lan> docker compose up -d` in
   `hack/dev/keycloak`. Der Realm erlaubt den App-Redirect
   `io.github.marcobockelbrink.kubepulse:/oauth/callback` und `offline_access`
   (Erneuerungs-Token mit Rotation, 14 Tage ohne Nutzung, höchstens 30 Tage).
   Mit `KC_BIND=<lan>` erreicht `127.0.0.1` Keycloak nicht mehr: Auch auf dem Mac
   (CLI `--issuer`) die LAN-Issuer-URL `https://<lan>:8443/realms/kube-pulse`
   verwenden, nicht `host.docker.internal`.
   **Achtung:** Mit `KC_BIND=<lan>` läuft Keycloak im Dev-Modus und ist aus dem
   ganzen WLAN erreichbar. Das Admin-Passwort in `.env` muss stark sein, und
   Keycloak sollte nur so lange im LAN lauschen, wie getestet wird.
4. Agent mit dem neuen Issuer und der IP in der NetworkPolicy installieren:
   `KP_ISSUER_URL=https://<lan>:8443/realms/kube-pulse KP_IDP_CIDR=<lan>/32 hack/dev/docker-lab.sh install ~/docker-lab.kubeconfig ~/kube-pulse-dev ghcr.io/marcobockelbrink/kube-pulse:sha-<7>`
   (ohne diese Variablen bleiben die Werte aus `docker-lab-values.yaml`).
5. Port-Forward auf der LAN-IP statt nur auf `127.0.0.1`:
   `hack/dev/docker-lab.sh forward ~/docker-lab.kubeconfig --address <lan>`.
   Ohne `--address` lauscht er weiter nur auf `127.0.0.1`; `0.0.0.0` wird
   abgelehnt. Offen bleibt der Port nur, solange das Kommando läuft; der Zugriff
   ist weiter durch mTLS und Anmeldung geschützt.
6. Setup-Link erzeugen und als QR-Code auf dem iPhone scannen:
   `kubepulse setup-link --name dev --addr <lan>:19090 --enroll-addr <lan>:19443 --issuer https://<lan>:8443/realms/kube-pulse --client-id kube-pulse --server-ca ~/kube-pulse-dev/server-ca.crt --qr`
7. Dev-CA auf dem iPhone installieren (die Anmeldeseite im Browser nutzt die
   Systemprüfung): `~/kube-pulse-dev/server-ca.crt` aufs iPhone bringen (AirDrop),
   dann Einstellungen, Allgemein, VPN & Geräteverwaltung, Profil laden und
   installieren; danach Einstellungen, Allgemein, Info, Zertifikatsvertrauenseinstellungen,
   Vollvertrauen für die „kube-pulse dev server CA“ aktivieren.
8. **Danach wieder aufräumen:** das Profil unter Einstellungen, Allgemein,
   VPN & Geräteverwaltung entfernen, Port-Forward beenden, Keycloak wieder ohne
   `KC_BIND` starten, `install` erneut ohne `KP_ISSUER_URL`/`KP_IDP_CIDR` laufen
   lassen (oder `uninstall`) und das Verzeichnis `~/kube-pulse-dev` löschen,
   sobald das Profil entfernt ist (`dev-certs.sh` löscht den Schlüssel der
   Server-CA schon nach dem Signieren). Die
   Dev-CA ist auf die Dev-Namen und die LAN-IP begrenzt, gilt 30 Tage und ist
   nur für Tests gedacht.

Keine echten Passwörter oder Tokens in Befehle, Notizen oder Tickets schreiben;
die Dev-Passwörter stehen nur in der git-ignorierten `.env`.

### English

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
