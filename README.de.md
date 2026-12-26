# Kube Pulse

[English](README.md) · **Deutsch** · Webseite: [kube-pulse.app](https://kube-pulse.app/?lang=de)

<p align="center">
  <img src="apps/ios/AppStore/screenshots/de-DE/01-overview.png" alt="Übersicht: eine Ampel für alle Cluster" width="200">
  <img src="apps/ios/AppStore/screenshots/de-DE/02-detail.png" alt="Cluster-Detail: Pods mit Problemen, Auslastung, Rollouts" width="200">
  <img src="apps/ios/AppStore/screenshots/de-DE/03-history.png" alt="Verlauf der Farbwechsel" width="200">
  <img src="apps/ios/AppStore/screenshots/de-DE/05-widgets.png" alt="Widgets auf dem Home-Bildschirm" width="200">
</p>

## Was ist das?

**kube-pulse** zeigt, ob deine Kubernetes-Cluster gesund sind: eine Ampel je Cluster,
**rein lesend**. Ein kleiner Agent im Cluster sammelt den „Puls“ (Pods, Nodes, Rollouts) und rechnet
die Farbe. Die iOS-App **Kube Pulse** und die CLI `kubepulse` zeigen sie an.

- **Grün:** alle Nodes bereit, kein Pod crasht oder hängt.
- **Gelb:** mindestens ein Pod crasht oder startet seit fünf Minuten nicht, oder ein Rollout
  hängt (Deployment über seiner Fortschrittsfrist, StatefulSet oder DaemonSet seit zehn
  Minuten ohne Fortschritt). Die Apps nennen den Grund: crasht, nicht bereit oder Frist
  überschritten.
- **Rot:** mindestens ein Node ist nicht bereit, oder der Cluster hat keine Nodes. Ausgenommen sind
  Nodes, die gerade **beitreten** (jünger als die Anlaufzeit, Standard 10 min) oder **in Wartung**
  sind (gesperrt oder vom Autoscaler markiert, Standard 30 min): Sie bleiben grau, nicht rot.
- **Blau** (nur App): ein **Plattform-Update** läuft, die Nodes werden nacheinander neu gestartet
  oder ersetzt. Die App zeigt, wie viele Nodes fertig sind („3 von 14“). Blau steht anstelle von
  Grün oder Gelb, Rot geht immer vor. Es braucht einen Agenten, der das Update meldet; mit einem
  älteren bleibt es bei der normalen Ampel.
- **Grau** (nur App): keine frischen Daten. Die App zeigt nie Grün, ohne den Cluster
  wirklich gesehen zu haben.

Mit Push gleicht der Agent außerdem die Kubernetes-Versionen (API-Server, Kubelets) mit einer
CVE-Liste ab, die der Relay aus OSV und dem offiziellen Kubernetes-CVE-Feed baut. Die Apps
zeigen die **Sicherheitslücken** im Cluster-Detail und melden neue und behobene CVEs ab einer
wählbaren Stufe als Mitteilung. Die Ampel ändern sie nicht. Details:
[docs/relay.de.md](docs/relay.de.md#cve-liste).

Der Agent merkt sich außerdem, welche **Nodes kommen und gehen**. Verschwindet ein Node, ohne
dass ein Autoscaler ihn entfernt oder er vorher gesperrt wurde (abgestürzte VM, von Hand gelöscht),
kommt mit Push eine Mitteilung „Node … ist verschwunden“ und ein Eintrag im Verlauf; geplantes
Verkleinern und Wartung bleiben still (nur Verlaufseintrag). Anlaufzeit und Wartungsfrist stellen
Geräte mit Login (OIDC) ein, nicht Einladungs-Geräte. Die Ampel
ändert die Mitteilung nie. Grenzen: Ein Agent-Neustart vergisst, was währenddessen verschwand. Details:
[docs/architecture.de.md](docs/architecture.de.md#nodes-kommen-und-gehen).

Der Agent liest außerdem das Ablaufdatum der **Kern-Zertifikate** des Clusters: Cluster-CA,
API-Server (jede Adresse), Client- und Front-Proxy-CA, die CA-Bündel der Webhooks und
APIServices und die Serving-Zertifikate der Kubelets. Er braucht dafür kein Leserecht auf
Secrets. Die Apps zeigen sie im Cluster-Detail, kürzeste Restlaufzeit zuerst, und melden
30 Tage, 7 Tage, 1 Tag vorher und „abgelaufen“ als Mitteilung (Schwelle je Cluster
einstellbar). Die Ampel ändern sie nicht. Die Kubelet-Prüfung ist ein Chart-Schalter
(`certificates.kubelet`) und braucht bei NetworkPolicy `networkPolicy.nodeCIDRs`, siehe
[docs/deploy.de.md](docs/deploy.de.md#ablaufende-kern-zertifikate).

Webseite: [kube-pulse.app](https://kube-pulse.app/?lang=de) ·
[Datenschutz](https://kube-pulse.app/datenschutz/) ·
[Support](https://kube-pulse.app/support/)

## Bestandteile

| Teil | Was es tut | Wo |
|---|---|---|
| **Agent** (Go) | läuft im Cluster, liest Pods und Nodes, bedient die gRPC-API (`:9090`) und die Geräte-Anmeldung (`:9443`) | `cmd/agent/`, `internal/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events`, `setup-link`, `invite`, `device` | `cmd/kubepulse/` |
| **iOS-App „Kube Pulse“** (Swift/SwiftUI) | Ampel für mehrere Cluster, Verlauf, Push je Cluster, Widgets, Face-ID-Sperre; im [App Store](https://apps.apple.com/app/kube-puls/id6844105474) | `apps/ios/` |
| **Android-App „Kube Pulse“** (Kotlin/Compose) | Ampel für mehrere Cluster, Verlauf, Push je Cluster, Widgets, App-Sperre; geschlossener Test bei Google Play | `apps/android/` |
| **Schnittstelle** | Protobuf, einzige Quelle der Wahrheit | `proto/kubepulse/v1/` |
| **Helm-Chart** | Installation im Cluster | `deploy/helm/kube-pulse/` |
| **Relay** (Go, optional) | Feedback aus der App, Push über APNs und FCM, CVE-Liste für die Agents; läuft außerhalb der Cluster | `cmd/relay/`, [docs/relay.de.md](docs/relay.de.md) |

## Architektur

```mermaid
flowchart LR
  IdP["OIDC-Anmeldedienst<br/>entfällt mit Einladung"]
  subgraph Clients["Geräte"]
    CLI["kubepulse (CLI)"]
    Apps["Apps: iOS, iPadOS, Android<br/>Schlüssel in Hardware"]
    Widgets["Widgets"]
    Watch["Apple Watch, Wear OS<br/>(Wear OS: Test)"]
  end
  subgraph Cluster["Kubernetes-Cluster"]
    Agent["kube-pulse Agent (2 Replikas)<br/>:9090 Puls<br/>:9443 Anmeldung"]
    K8s["Kubernetes-API"]
    Kubelets["Kubelets"]
  end
  subgraph Outside["Optional, außerhalb"]
    Relay["Relay (SQLite)"]
    PushSvc["APNs / FCM"]
    CVE["OSV, Kubernetes-CVE-Feed, Kubernetes-Versionsplan"]
  end
  IdP <-- "Login" --> CLI & Apps
  CLI & Apps -- "gRPC, TLS 1.3" --> Agent
  Agent -- "lesen" --> K8s
  Agent -- "Zertifikat" --> Kubelets
  Agent -- "Farbe" --> Relay
  Apps & Widgets --> Relay
  Apps -- "Namen, Fehler, Leseschlüssel" --> Watch
  Watch -- "Farbe lesen" --> Relay
  Relay -- "Push" --> PushSvc
  Relay --> CVE
```

Apps und CLI sprechen direkt mit dem Agenten in jedem Cluster. Der Relay ist optional und nur für Push, Widgets,
Uhren und die CVE-Liste nötig; Clusternamen sieht er nie im Klartext.

Alles Weitere steht in [docs/architecture.de.md](docs/architecture.de.md): Datenflüsse, Schlüssel und Vertrauensgrenzen,
RBAC, Hochverfügbarkeit, Grenzen und die Entscheidungen dahinter.

## Schnellstart (Helm)

Vollständige Anleitung mit allen Values, Signaturprüfung und NetworkPolicy-Hinweisen:
[docs/deploy.de.md](docs/deploy.de.md). Das Image kommt von
`ghcr.io/marcobockelbrink/kube-pulse`, das Chart von `oci://ghcr.io/marcobockelbrink/charts/kube-pulse`.

1. Secrets anlegen (der Chart erzeugt **keine** Schlüssel):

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

2. Installieren (Issuer wie in `deploy/examples/issuers.yaml`):

   ```sh
   helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
     --version 1.6.0 -n kube-pulse -f my-values.yaml
   ```

3. Wer den Puls sehen darf, regelt RBAC: Verb `get` auf `pulses` in der API-Gruppe
   `kubepulse.io` (`deploy/examples/rbac.yaml`).

4. Einrichtungs-Link für die App erzeugen ([docs/app-ios.de.md](docs/app-ios.de.md)). Die CLI
   `kubepulse` gibt es fertig für macOS, Linux und Windows am
   [aktuellen Release](https://github.com/marcobockelbrink/kube-pulse/releases/latest)
   ([Prüfen und Installieren](docs/deploy.de.md#installieren)):

   ```sh
   kubepulse setup-link --name prod --addr pulse.example.org:9090 \
     --enroll-addr pulse.example.org:9443 \
     --issuer https://sso.example.org/realms/ops --client-id kube-pulse \
     --server-ca server-ca.pem --qr
   ```

   Der Link enthält nur den Fingerabdruck der Server-CA; die App holt die CA beim
   Einrichten vom Agenten. Dafür muss `tls.crt` das Server-Zertifikat **und** dahinter die
   Server-CA enthalten ([docs/deploy.de.md](docs/deploy.de.md)). `--embed-ca` erzeugt den
   älteren, längeren Link mit eingebetteter CA.

5. Optional Push-Benachrichtigungen (standardmäßig aus; ohne sie baut der Agent keine
   Verbindung nach außen auf):

   ```sh
   openssl rand -hex 32 | tr -d '\n' | kubectl -n kube-pulse create secret generic kube-pulse-push \
     --from-file=push_key=/dev/stdin
   helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
     --version 1.6.0 -n kube-pulse -f my-values.yaml \
     --set push.enabled=true --set push.secretName=kube-pulse-push \
     --set 'networkPolicy.relayCIDRs={<Relay-Adresse>/32}'
   ```

   Details: [Chart-README → Push](deploy/helm/kube-pulse/README.de.md#push),
   [docs/architecture.de.md → Push](docs/architecture.de.md#push).

## Die App

Die iOS-App (`apps/ios/`, Swift/SwiftUI) zeigt auf dem iPhone eine Ampel für mehrere
Cluster, rein lesend. Einrichtung per Link/QR-Code aus `kubepulse setup-link` (mit OIDC)
oder `kubepulse invite` (ohne OIDC-Anbieter); vor dem
Speichern zeigt sie alle Werte und den Fingerabdruck der Server-CA. Dazu ein Verlauf der
Farbwechsel (CLI: `kubepulse events`). Bauen, Installieren und Sicherheitsmodell:
[docs/app-ios.de.md](docs/app-ios.de.md). Native Apps statt gemeinsamer KMP-Schicht:
[ADR-004](docs/adr/004-native-apps.de.md).

Die Android-App (`apps/android/`, Kotlin/Jetpack Compose) zeigt dieselbe Ampel, mit
Benachrichtigungen je Cluster (Rot, Gelb, Wieder grün, Nicht erreichbar, Sicherheitslücken, Zertifikate, verschwundene Nodes, Support-Ende) über den Relay und Firebase Cloud
Messaging; Clusternamen und Details sieht dabei nur das Telefon. Bauen (`make -C apps/android check`),
Signieren und Sicherheitsmodell: [docs/app-android.de.md](docs/app-android.de.md).

## Sicherheit in Kürze

- **Rein lesend:** Der Agent darf nur `get`/`list`/`watch` auf Pods und Nodes, `list`/`watch`
  auf Deployments, ReplicaSets, StatefulSets und DaemonSets (hängende Rollouts), `list`
  auf die Messwerte der Nodes (`metrics.k8s.io`, abschaltbar mit `metrics.enabled: false`) und
  `create` auf `subjectaccessreviews` (Rechteprüfung), für die Zertifikate `list` auf
  `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` und `apiservices` (nur die
  CA-Bündel), `list` auf `endpointslices` in `default` und `get` auf genau eine ConfigMap
  (`extension-apiserver-authentication`) in `kube-system`. Kein Recht auf Secrets. Keine Schreibrechte. Einzige Ausnahme,
  nur mit eingeschalteten Einladungen (`invite.enabled`): `update` auf `invitations/status` im
  eigenen Namespace ([ADR-005](docs/adr/005-invitation-enrollment.de.md)). Eine Role im eigenen
  Namespace gibt dem Agenten immer `get`/`list`/`watch` auf `revocations` (Gerätesperren), mit
  Einladungen zusätzlich `get`/`list`/`watch` auf `invitations`.
- **Jeder Aufruf (OIDC-Geräte):** mTLS (TLS 1.3) mit Gerätezertifikat, OIDC-Token, Bindung
  Zertifikat ↔ Person und RBAC per SubjectAccessReview. Kein Klartext-Modus.
- **Geräte-Anmeldung:** nur mit frischem Login (höchstens 5 Minuten alt); der Agent stellt
  ein Gerätezertifikat (höchstens 30 Tage, nie über das Ende der Zwischen-CA hinaus) über eine
  Zwischen-CA aus, die Root-CA bleibt offline.
- **DPoP (RFC 9449):** Wenn der Anmeldedienst DPoP unterstützt, sind Tokens an den
  Geräteschlüssel gebunden. Je Issuer `dpop: required` (Standard) oder `optional`, falls der
  Anmeldedienst kein DPoP kann; dann sind Tokens nicht gebunden, und die App warnt.
- **Einladung statt OIDC (ab v0.5.0):** Ohne Anmeldedienst lädt `kubepulse invite <person>`
  per Link oder QR-Code ein (einmalig, standardmäßig 15 Minuten gültig, höchstens 24 Stunden).
  Das Telefon bekommt ein Gerätezertifikat für `invite:<person>` (ohne Token; der Agent prüft den
  Eintrag des Geräts und RBAC bei jedem Aufruf), Rechte regelt weiter RBAC;
  Entziehen je Person oder Gerät mit `kubepulse invite revoke`, einzelne Zertifikate mit
  `kubepulse device revoke`. Anleitung: [docs/deploy.de.md](docs/deploy.de.md#einladungen-anmeldung-ohne-oidc).
- **App:** Geräteschlüssel in der Secure Enclave (iOS) bzw. in StrongBox oder TEE (Android), TLS 1.3 nur
  mit der Server-CA des Clusters (Pinning), App-Sperre (z. B. Face ID), keine Analyse, kein Tracking.
- **Image:** distroless, nonroot, mit cosign signiert, SBOM angehängt.

Details: [docs/architecture.de.md](docs/architecture.de.md), [docs/security-grpc.de.md](docs/security-grpc.de.md),
[ADR-002](docs/adr/002-grpc-security.de.md), [ADR-003](docs/adr/003-device-enrollment.de.md).

## Dokumentation

- [docs/architecture.de.md](docs/architecture.de.md): Architektur, Datenflüsse, Schlüssel, Grenzen
- [docs/deploy.de.md](docs/deploy.de.md): Image, Secrets, Helm, NetworkPolicy, DPoP-Umstellung, Einladungen
- [docs/relay.de.md](docs/relay.de.md): Relay-Server (Push, CVE-Liste, Feedback), Betrieb und Grenzen
- [docs/security-grpc.de.md](docs/security-grpc.de.md): Absicherung der gRPC-API im Betrieb
- [docs/app-ios.de.md](docs/app-ios.de.md): iOS-App bauen, installieren, Sicherheitsmodell
- [docs/app-android.de.md](docs/app-android.de.md): Android-App bauen, signieren, Sicherheitsmodell, Push
- [docs/security-and-runners.de.md](docs/security-and-runners.de.md): GitHub-Security, CI-Runner, SonarQube
- [docs/milestones.md](docs/milestones.md): Meilensteine
- Entscheidungen: [ADR-001](docs/adr/001-project-context.de.md), [ADR-002](docs/adr/002-grpc-security.de.md),
  [ADR-003](docs/adr/003-device-enrollment.de.md), [ADR-004](docs/adr/004-native-apps.de.md),
  [ADR-005](docs/adr/005-invitation-enrollment.de.md)

## Status

Meilensteine M0 bis M8 sind umgesetzt: Agent, Puls, Protobuf-API, i18n, HA ohne Leader,
gRPC-Absicherung und Geräte-Anmeldung. Aktuelle Version: v1.6.0; Server, Chart und CLI tragen seit 1.1.0 dieselbe Haupt- und
Nebennummer wie die Apps. Seit v0.8.0 melden die Apps
auch Cluster, die sich 20 Minuten nicht melden, und kennen Schlafzeiten je Cluster
([docs/relay.de.md](docs/relay.de.md)). Die iOS-App gibt es im [App Store](https://apps.apple.com/app/kube-puls/id6844105474), neue Stände
vorab per TestFlight; die Android-App läuft im geschlossenen Test bei Google Play. Mehr zur App auf der
Webseite [kube-pulse.app](https://kube-pulse.app/?lang=de).
Liste aller Meilensteine: [docs/milestones.md](docs/milestones.md).

## Entwicklung

Agent, CLI und Tests laufen lokal; die iOS-App baut man mit `make -C apps/ios …`
([docs/app-ios.de.md](docs/app-ios.de.md)), die Android-App mit `make -C apps/android …`
([docs/app-android.de.md](docs/app-android.de.md)). Lokaler Test-Cluster: `hack/dev/docker-lab.sh`
([docs/deploy.de.md](docs/deploy.de.md)).

## Build & run

```sh
go build ./cmd/agent
hack/dev-certs.sh ~/kube-pulse-dev            # local certificates (never inside the repo)
POD_NAMESPACE=kube-pulse ./agent --log-level debug --pulse-interval 10s \
  --tls-cert ~/kube-pulse-dev/tls.crt --tls-key ~/kube-pulse-dev/tls.key \
  --client-ca ~/kube-pulse-dev/ca.crt --oidc-config ./issuers.yaml
```

Configuration (env overrides flags):

| Flag              | Env var               | Default | Description                          |
|-------------------|-----------------------|---------|--------------------------------------|
| `--log-level`     | `KUBE_PULSE_LOG_LEVEL`| `info`  | debug, info, warn, error             |
| `--pulse-interval`| `KUBE_PULSE_INTERVAL` | `30s`   | interval between pulse rounds        |
| `--hide-images`   | `KUBE_PULSE_HIDE_IMAGES` | `false` | leave container images of problem pods out of the pulse |
| `--node-metrics`  | `KUBE_PULSE_NODE_METRICS` | `true` | read CPU and memory usage per node from the metrics API |
| `--kubeconfig`    | `KUBECONFIG`          | (empty) | kubeconfig path; empty = in-cluster  |
| `--grpc-addr`     | `KUBE_PULSE_GRPC_ADDR`| `:9090` | listen address of the gRPC API       |
| `--lang`          | `KUBE_PULSE_LANG`     | `en`    | message language (en, de)            |
| `--tls-cert`      | `KUBE_PULSE_TLS_CERT` | `/etc/kube-pulse/tls/tls.crt` | server certificate (PEM) |
| `--tls-key`       | `KUBE_PULSE_TLS_KEY`  | `/etc/kube-pulse/tls/tls.key` | server key (PEM) |
| `--client-ca`     | `KUBE_PULSE_CLIENT_CA`| `/etc/kube-pulse/client-ca/ca.crt` | CA of device certificates (mTLS) |
| `--oidc-config`   | `KUBE_PULSE_OIDC_CONFIG` | `/etc/kube-pulse/oidc/issuers.yaml` | trusted OIDC issuers |
| `--max-conns-per-ip` | `KUBE_PULSE_MAX_CONNS_PER_IP` | `64` | concurrent connections per source IP (IPv6 /64) |
| `--enroll-addr`   | `KUBE_PULSE_ENROLL_ADDR` | `:9443` | device enrollment API (server TLS only) |
| `--enroll-ca-cert`/`--enroll-ca-key` | `KUBE_PULSE_ENROLL_CA_CERT`/`_KEY` | (empty) | intermediate enrollment CA; empty = no enrollment listener |
| `--enroll-rate-per-ip` | `KUBE_PULSE_ENROLL_RATE_PER_IP` | `30` | enrollment calls per IP and minute |
| `--proxy-protocol-from` | `KUBE_PULSE_PROXY_PROTOCOL_FROM` | (empty) | networks (CIDR, comma-separated) of the reverse proxies in front of the agent: their connections must start with a PROXY protocol line (v1 or v2), and the client address named there counts for the limits and the audit log; empty = off |
| `--push-key-file`/`--relay-url` | `KUBE_PULSE_PUSH_KEY_FILE`/`KUBE_PULSE_RELAY_URL` | (empty) | push notifications: file with the push key and `https://` URL of the relay; both or neither, empty = push off |
| `--invites`       | –                     | `false` | sign-in by invitation (needs the enrollment CA) |
| `--peer-selector` | `KUBE_PULSE_PEER_SELECTOR` | (empty) | label selector of the sibling replicas |
| –                 | `POD_NAMESPACE`       | (empty, required) | namespace of the agent (set by the chart) |
| –                 | `KUBE_PULSE_KUBELET_CERTS` | `on` | kubelet certificate check: `on`, `no-egress`, `off` |
| `--oidc-ca`       | `KUBE_PULSE_OIDC_CA`  | (empty) | PEM bundle for the OIDC issuers (dev); empty = system CAs |

The gRPC API requires **mTLS + OIDC token + RBAC** on every call; there is no
plaintext mode. See `docs/security-grpc.md` (operations) and ADR-002.

## Branches und Schutz

- `main` ist der geschützte Default-Branch: Merges nur per Pull Request
  (ohne Pflicht-Review, Admins eingeschlossen), Pflicht-Status-Checks `build-test` (CI) und `analyze` (CodeQL),
  Force-Push und Löschen verboten, Branches müssen auf dem Stand von `main` sein
- Entwicklung auf Feature-Branches, Merge in `main` per Pull Request
- Issues, Pull Requests, Commits und Release Notes sind auf Englisch; die Release Notes gibt es
  zusätzlich auf Deutsch

## Lizenz

Apache License 2.0, siehe [LICENSE](LICENSE).
