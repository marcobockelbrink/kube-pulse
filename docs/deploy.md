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
| `networkPolicy.dnsPorts` | `[53]` | Zielports von CoreDNS (Gardener: `[53, 8053]`) |
| `networkPolicy.idpCIDRs` / `idpPorts` | leer / `[443]` | Ziele der OIDC-Issuer; leer = kein Zugriff auf Issuer |
| `networkPolicy.ingressFrom` | leer (= überall) | NetworkPolicyPeer-Liste |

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
