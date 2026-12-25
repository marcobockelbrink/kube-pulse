# kube-pulse · Kube Pulse

[Deutsch](#deutsch) · [English](#english) · Webseite / website: https://kube-pulse.app

## Deutsch

### Was ist das?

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
[docs/relay.md](docs/relay.md#cve-liste).

Der Agent merkt sich außerdem, welche **Nodes kommen und gehen**. Verschwindet ein Node, ohne
dass ein Autoscaler ihn entfernt oder er vorher gesperrt wurde (abgestürzte VM, von Hand gelöscht),
kommt mit Push eine Mitteilung „Node … ist verschwunden“ und ein Eintrag im Verlauf; geplantes
Verkleinern und Wartung bleiben still (nur Verlaufseintrag). Anlaufzeit und Wartungsfrist stellen
Geräte mit Login (OIDC) ein, nicht Einladungs-Geräte. Die Ampel
ändert die Mitteilung nie. Grenzen: Ein Agent-Neustart vergisst, was währenddessen verschwand. Details:
[docs/architecture.md](docs/architecture.md#nodes-kommen-und-gehen).

Der Agent liest außerdem das Ablaufdatum der **Kern-Zertifikate** des Clusters: Cluster-CA,
API-Server (jede Adresse), Client- und Front-Proxy-CA, die CA-Bündel der Webhooks und
APIServices und die Serving-Zertifikate der Kubelets. Er braucht dafür kein Leserecht auf
Secrets. Die Apps zeigen sie im Cluster-Detail, kürzeste Restlaufzeit zuerst, und melden
30 Tage, 7 Tage, 1 Tag vorher und „abgelaufen“ als Mitteilung (Schwelle je Cluster
einstellbar). Die Ampel ändern sie nicht. Die Kubelet-Prüfung ist ein Chart-Schalter
(`certificates.kubelet`) und braucht bei NetworkPolicy `networkPolicy.nodeCIDRs`, siehe
[docs/deploy.md](docs/deploy.md#ablaufende-kern-zertifikate).

<img src="site/public/assets/screens/overview-de.png" alt="Kube Pulse: Übersicht mit mehreren Clustern" width="280">

Webseite: [kube-pulse.app](https://kube-pulse.app) ·
[Datenschutz](https://kube-pulse.app/datenschutz/) ·
[Support](https://kube-pulse.app/support/)

### Bestandteile

| Teil | Was es tut | Wo |
|---|---|---|
| **Agent** (Go) | läuft im Cluster, liest Pods und Nodes, bedient die gRPC-API (`:9090`) und die Geräte-Anmeldung (`:9443`) | `cmd/agent/`, `internal/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events`, `setup-link`, `invite`, `device` | `cmd/kubepulse/` |
| **iOS-App „Kube Pulse“** (Swift/SwiftUI) | Ampel für mehrere Cluster, Verlauf, Push je Cluster, Widgets, Face-ID-Sperre; im [App Store](https://apps.apple.com/app/kube-puls/id6844105474) | `apps/ios/` |
| **Android-App „Kube Pulse“** (Kotlin/Compose) | Ampel für mehrere Cluster, Verlauf, Push je Cluster, Widgets, App-Sperre; geschlossener Test bei Google Play | `apps/android/` |
| **Schnittstelle** | Protobuf, einzige Quelle der Wahrheit | `proto/kubepulse/v1/` |
| **Helm-Chart** | Installation im Cluster | `deploy/helm/kube-pulse/` |
| **Relay** (Go, optional) | Feedback aus der App, Push über APNs und FCM, CVE-Liste für die Agents; läuft außerhalb der Cluster | `cmd/relay/`, [docs/relay.md](docs/relay.md) |

Zusammenspiel, Datenflüsse und Schlüssel: [docs/architecture.md](docs/architecture.md).

### Schnellstart (Helm)

Vollständige Anleitung mit allen Values, Signaturprüfung und NetworkPolicy-Hinweisen:
[docs/deploy.md](docs/deploy.md). Das Image kommt von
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

4. Einrichtungs-Link für die App erzeugen ([docs/app-ios.md](docs/app-ios.md)). Die CLI
   `kubepulse` gibt es fertig für macOS, Linux und Windows am
   [aktuellen Release](https://github.com/marcobockelbrink/kube-pulse/releases/latest)
   ([Prüfen und Installieren](docs/deploy.md#installieren)):

   ```sh
   kubepulse setup-link --name prod --addr pulse.example.org:9090 \
     --enroll-addr pulse.example.org:9443 \
     --issuer https://sso.example.org/realms/ops --client-id kube-pulse \
     --server-ca server-ca.pem --qr
   ```

   Der Link enthält nur den Fingerabdruck der Server-CA; die App holt die CA beim
   Einrichten vom Agenten. Dafür muss `tls.crt` das Server-Zertifikat **und** dahinter die
   Server-CA enthalten ([docs/deploy.md](docs/deploy.md)). `--embed-ca` erzeugt den
   älteren, längeren Link mit eingebetteter CA.

5. Optional Push-Benachrichtigungen (standardmäßig aus; ohne sie baut der Agent keine
   Verbindung nach außen auf):

   ```sh
   kubectl -n kube-pulse create secret generic kube-pulse-push \
     --from-literal=push_key=$(openssl rand -hex 32)
   helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
     --version 1.6.0 -n kube-pulse -f my-values.yaml \
     --set push.enabled=true --set push.secretName=kube-pulse-push \
     --set 'networkPolicy.relayCIDRs={<Relay-Adresse>/32}'
   ```

   Details: [Chart-README → Push](deploy/helm/kube-pulse/README.md#push),
   [docs/architecture.md → Push](docs/architecture.md#push).

### Die App

Die iOS-App (`apps/ios/`, Swift/SwiftUI) zeigt auf dem iPhone eine Ampel für mehrere
Cluster, rein lesend. Einrichtung per Link/QR-Code aus `kubepulse setup-link` (mit OIDC)
oder `kubepulse invite` (ohne OIDC-Anbieter); vor dem
Speichern zeigt sie alle Werte und den Fingerabdruck der Server-CA. Dazu ein Verlauf der
Farbwechsel (CLI: `kubepulse events`). Bauen, Installieren und Sicherheitsmodell:
[docs/app-ios.md](docs/app-ios.md). Native Apps statt gemeinsamer KMP-Schicht:
[ADR-004](docs/adr/004-native-apps.md).

Die Android-App (`apps/android/`, Kotlin/Jetpack Compose) zeigt dieselbe Ampel, mit
Benachrichtigungen je Cluster (Rot, Gelb, Wieder grün, Nicht erreichbar, Sicherheitslücken, Zertifikate, verschwundene Nodes, Support-Ende) über den Relay und Firebase Cloud
Messaging; Clusternamen und Details sieht dabei nur das Telefon. Bauen (`make -C apps/android check`),
Signieren und Sicherheitsmodell: [docs/app-android.md](docs/app-android.md).

### Sicherheit in Kürze

- **Rein lesend:** Der Agent darf nur `get`/`list`/`watch` auf Pods und Nodes, `list`/`watch`
  auf Deployments, ReplicaSets, StatefulSets und DaemonSets (hängende Rollouts), `list`
  auf die Messwerte der Nodes (`metrics.k8s.io`, abschaltbar mit `metrics.enabled: false`) und
  `create` auf `subjectaccessreviews` (Rechteprüfung), für die Zertifikate `list` auf
  `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` und `apiservices` (nur die
  CA-Bündel), `list` auf `endpointslices` in `default` und `get` auf genau eine ConfigMap
  (`extension-apiserver-authentication`) in `kube-system`. Kein Recht auf Secrets. Keine Schreibrechte. Einzige Ausnahme,
  nur mit eingeschalteten Einladungen (`invite.enabled`): `update` auf `invitations/status` im
  eigenen Namespace ([ADR-005](docs/adr/005-invitation-enrollment.md)). Eine Role im eigenen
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
  `kubepulse device revoke`. Anleitung: [docs/deploy.md](docs/deploy.md#einladungen-anmeldung-ohne-oidc).
- **App:** Geräteschlüssel in der Secure Enclave (iOS) bzw. in StrongBox oder TEE (Android), TLS 1.3 nur
  mit der Server-CA des Clusters (Pinning), App-Sperre (z. B. Face ID), keine Analyse, kein Tracking.
- **Image:** distroless, nonroot, mit cosign signiert, SBOM angehängt.

Details: [docs/architecture.md](docs/architecture.md), [docs/security-grpc.md](docs/security-grpc.md),
[ADR-002](docs/adr/002-grpc-security.md), [ADR-003](docs/adr/003-device-enrollment.md).

### Dokumentation

- [docs/architecture.md](docs/architecture.md): Architektur, Datenflüsse, Schlüssel, Grenzen
- [docs/deploy.md](docs/deploy.md): Image, Secrets, Helm, NetworkPolicy, DPoP-Umstellung, Einladungen
- [docs/relay.md](docs/relay.md): Relay-Server (Push, CVE-Liste, Feedback), Betrieb und Grenzen
- [docs/security-grpc.md](docs/security-grpc.md): Absicherung der gRPC-API im Betrieb
- [docs/app-ios.md](docs/app-ios.md): iOS-App bauen, installieren, Sicherheitsmodell
- [docs/app-android.md](docs/app-android.md): Android-App bauen, signieren, Sicherheitsmodell, Push
- [docs/security-and-runners.md](docs/security-and-runners.md): GitHub-Security, CI-Runner, SonarQube
- [docs/milestones.md](docs/milestones.md): Meilensteine
- Entscheidungen: [ADR-001](docs/adr/001-project-context.md), [ADR-002](docs/adr/002-grpc-security.md),
  [ADR-003](docs/adr/003-device-enrollment.md), [ADR-004](docs/adr/004-native-apps.md),
  [ADR-005](docs/adr/005-invitation-enrollment.md)

### Status

Meilensteine M0 bis M8 sind umgesetzt: Agent, Puls, Protobuf-API, i18n, HA ohne Leader,
gRPC-Absicherung und Geräte-Anmeldung. Aktuelle Version: v1.6.0; Server, Chart und CLI tragen seit 1.1.0 dieselbe Haupt- und
Nebennummer wie die Apps. Seit v0.8.0 melden die Apps
auch Cluster, die sich 20 Minuten nicht melden, und kennen Schlafzeiten je Cluster
([docs/relay.md](docs/relay.md)). Die iOS-App gibt es im [App Store](https://apps.apple.com/app/kube-puls/id6844105474), neue Stände
vorab per TestFlight; die Android-App läuft im geschlossenen Test bei Google Play. Mehr zur App auf der
Webseite [kube-pulse.app](https://kube-pulse.app).
Liste aller Meilensteine: [docs/milestones.md](docs/milestones.md).

## English

### What is it?

**kube-pulse** shows whether your Kubernetes clusters are healthy: one traffic light per
cluster, **strictly read-only**. A small agent in the cluster collects the "pulse" (pods,
nodes, rollouts) and computes the colour. The iOS app **Kube Pulse** and the CLI `kubepulse` display it.

- **Green:** all nodes ready, no pod crashing or stuck.
- **Yellow:** at least one pod is crashing or has not been able to start for five minutes, or a
  rollout is stuck (a Deployment past its progress deadline, a StatefulSet or DaemonSet
  without progress for ten minutes). The apps name the reason: crashing, not ready or deadline exceeded.
- **Red:** at least one node is not ready, or the cluster has no nodes. Nodes that are currently
  **joining** (younger than the join grace, default 10 min) or **in maintenance** (cordoned or
  marked by an autoscaler, default 30 min) are exempt: they show grey, not red.
- **Blue** (app only): a **platform update** is running, the nodes are restarted or replaced one
  after the other. The app shows how many nodes are done ("3 of 14"). Blue takes the place of
  green or yellow, red always wins. It needs an agent that reports the update; with an older one
  the normal light stays.
- **Grey** (app only): no fresh data. The app never shows green unless it actually saw the cluster.

With push, the agent also matches the Kubernetes versions (API server, kubelets) against a CVE
list the relay builds from OSV and the official Kubernetes CVE feed. The apps show the
**vulnerabilities** in the cluster detail and notify about new and fixed CVEs from a chosen
level up. They never change the light. Details: [docs/relay.md](docs/relay.md#cve-list).

The agent also tracks which **nodes come and go**. If a node vanishes without an autoscaler
removing it or it having been cordoned first (crashed VM, deleted by hand), push sends a
notification "node ... has vanished" and the history gets an entry; planned scale-down and
maintenance stay silent (history entry only). Devices with login (OIDC), not invitation devices, set
the join grace and the maintenance grace. The notice never changes
the light. Limits: an agent restart forgets what vanished meanwhile. Details:
[docs/architecture.md](docs/architecture.md#nodes-come-and-go).

The agent also reads the expiry of the cluster's **core certificates**: cluster CA, API server
(every address), client and front-proxy CA, the CA bundles of webhooks and APIServices, and the
kubelets' serving certificates. It needs no read access to Secrets. The apps list them in the
cluster detail, shortest remaining time first, and notify 30 days, 7 days and 1 day before and
on "expired" (threshold per cluster). They never change the light. The kubelet check is a chart
switch (`certificates.kubelet`) and needs `networkPolicy.nodeCIDRs` with a NetworkPolicy, see
[docs/deploy.md](docs/deploy.md#ablaufende-kern-zertifikate).

<img src="site/public/assets/screens/overview-en.png" alt="Kube Pulse: overview with several clusters" width="280">

Website: [kube-pulse.app](https://kube-pulse.app/en/) ·
[Privacy](https://kube-pulse.app/en/privacy/) ·
[Support](https://kube-pulse.app/en/support/)

### Components

| Part | What it does | Where |
|---|---|---|
| **Agent** (Go) | runs in the cluster, reads pods and nodes, serves the gRPC API (`:9090`) and device enrollment (`:9443`) | `cmd/agent/`, `internal/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events`, `setup-link`, `invite`, `device` | `cmd/kubepulse/` |
| **iOS app "Kube Pulse"** (Swift/SwiftUI) | traffic light for several clusters, history, push per cluster, widgets, Face ID lock; on the [App Store](https://apps.apple.com/app/kube-puls/id6844105474) | `apps/ios/` |
| **Android app "Kube Pulse"** (Kotlin/Compose) | traffic light for several clusters, history, push per cluster, widgets, app lock; closed test on Google Play | `apps/android/` |
| **Interface** | Protobuf, single source of truth | `proto/kubepulse/v1/` |
| **Helm chart** | installation in the cluster | `deploy/helm/kube-pulse/` |
| **Relay** (Go, optional) | feedback from the app, push through APNs and FCM, CVE list for the agents; runs outside the clusters | `cmd/relay/`, [docs/relay.md](docs/relay.md#english) |

How it fits together, data flows and keys: [docs/architecture.md](docs/architecture.md#english).

### Quick start (Helm)

Full guide with all values, signature verification and NetworkPolicy notes:
[docs/deploy.md](docs/deploy.md) (German, with English notes). The image comes from
`ghcr.io/marcobockelbrink/kube-pulse`, the chart from `oci://ghcr.io/marcobockelbrink/charts/kube-pulse`.

1. Create the secrets (the chart never creates keys):

   ```sh
   kubectl create namespace kube-pulse
   kubectl label namespace kube-pulse pod-security.kubernetes.io/enforce=restricted
   kubectl -n kube-pulse create secret tls kube-pulse-tls --cert=tls.crt --key=tls.key
   kubectl -n kube-pulse create secret generic kube-pulse-client-ca --from-file=ca.crt=client-root-ca.crt
   # optional: device enrollment (intermediate CA, see hack/issue-enrollment-ca.sh)
   kubectl -n kube-pulse create secret tls kube-pulse-enroll-ca --cert=enroll-ca.crt --key=enroll-ca.key
   # optional: private CA of the OIDC issuers
   kubectl -n kube-pulse create secret generic kube-pulse-oidc-ca --from-file=ca.crt=idp-ca.crt
   ```

   The optional secrets are the enrollment (intermediate) CA, see `hack/issue-enrollment-ca.sh`,
   and a private CA of the OIDC issuers.

2. Install (issuers as in `deploy/examples/issuers.yaml`):

   ```sh
   helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
     --version 1.6.0 -n kube-pulse -f my-values.yaml
   ```

3. RBAC decides who may see the pulse: verb `get` on `pulses` in the API group
   `kubepulse.io` (`deploy/examples/rbac.yaml`).

4. Create a setup link for the app ([docs/app-ios.md](docs/app-ios.md#english)). Ready-made
   `kubepulse` CLI builds for macOS, Linux and Windows are attached to the
   [latest release](https://github.com/marcobockelbrink/kube-pulse/releases/latest)
   ([verify and install](docs/deploy.md#installieren)):

   ```sh
   kubepulse setup-link --name prod --addr pulse.example.org:9090 \
     --enroll-addr pulse.example.org:9443 \
     --issuer https://sso.example.org/realms/ops --client-id kube-pulse \
     --server-ca server-ca.pem --qr
   ```

   The link carries only the server CA's fingerprint; the app fetches the CA from the
   agent during setup. For that, `tls.crt` must hold the server certificate **followed by**
   the server CA ([docs/deploy.md](docs/deploy.md)). `--embed-ca` writes the older, longer
   link with the CA embedded.

5. Optional push notifications (off by default; without them the agent opens no outbound
   connection):

   ```sh
   kubectl -n kube-pulse create secret generic kube-pulse-push \
     --from-literal=push_key=$(openssl rand -hex 32)
   helm upgrade --install kube-pulse oci://ghcr.io/marcobockelbrink/charts/kube-pulse \
     --version 1.6.0 -n kube-pulse -f my-values.yaml \
     --set push.enabled=true --set push.secretName=kube-pulse-push \
     --set 'networkPolicy.relayCIDRs={<relay-address>/32}'
   ```

   Details: [chart README → Push](deploy/helm/kube-pulse/README.md#push),
   [docs/architecture.md → Push](docs/architecture.md#push-1).

### The app

The iOS app (`apps/ios/`, Swift/SwiftUI) shows a read-only traffic light for several
clusters on the iPhone. Set up via link/QR code from `kubepulse setup-link` (with OIDC)
or `kubepulse invite` (no identity provider needed); before saving
it shows all values and the fingerprint of the server CA. Plus a history of colour changes
(CLI: `kubepulse events`). Build, install and security model:
[docs/app-ios.md](docs/app-ios.md#english). Native apps instead of a shared KMP layer:
[ADR-004](docs/adr/004-native-apps.md).

The Android app (`apps/android/`, Kotlin/Jetpack Compose) shows the same traffic light with
notifications per cluster (red, yellow, green again, unreachable, vulnerabilities, certificates, vanished nodes, end of support) via the relay and Firebase Cloud
Messaging; only the phone sees cluster names and details. Build (`make -C apps/android check`),
signing and security model: [docs/app-android.md](docs/app-android.md#english).

### Security in brief

- **Read-only:** the agent may only `get`/`list`/`watch` pods and nodes, `list`/`watch`
  deployments, replicasets, statefulsets and daemonsets (stuck rollouts), `list` the node
  metrics (`metrics.k8s.io`, can be switched off with `metrics.enabled: false`) and `create`
  `subjectaccessreviews` (permission checks); for the certificates `list` on
  `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` and `apiservices` (only the
  CA bundles), `list` on `endpointslices` in `default` and `get` on exactly one ConfigMap
  (`extension-apiserver-authentication`) in `kube-system`. No access to Secrets. No write access. The one exception, only with
  invitations enabled (`invite.enabled`): `update` on `invitations/status` in its own namespace
  ([ADR-005](docs/adr/005-invitation-enrollment.md)). A Role in its own namespace always grants
  `get`/`list`/`watch` on `revocations` (device blocks), with invitations also on `invitations`.
- **Every call (OIDC devices):** mTLS (TLS 1.3) with a device certificate, OIDC token, binding
  certificate ↔ person, and RBAC via SubjectAccessReview. No plaintext mode.
- **Device enrollment:** only with a fresh login (at most 5 minutes old); the agent issues a
  device certificate (30 days at most, never beyond the end of the intermediate CA) through an
  intermediate CA, the root CA stays offline.
- **DPoP (RFC 9449):** if the identity provider supports DPoP, tokens are bound to the
  device key. Per issuer `dpop: required` (default) or `optional` if the identity provider
  cannot do DPoP; tokens are then unbound and the app warns.
- **Invitation instead of OIDC (since v0.5.0):** without an identity provider,
  `kubepulse invite <person>` invites by link or QR code (one-time, valid 15 minutes by
  default, 24 hours at most). The phone gets a device certificate for `invite:<person>` (no token; the agent checks
  the device's entry and RBAC on every call), RBAC still decides access; revoke a person or device with `kubepulse invite revoke`, a single
  certificate with `kubepulse device revoke`. Guide: [docs/deploy.md](docs/deploy.md#einladungen-anmeldung-ohne-oidc).
- **App:** device key in the Secure Enclave (iOS) or in StrongBox or the TEE (Android), TLS 1.3 trusting
  only the cluster's server CA (pinning), app lock (e.g. Face ID), no analytics, no tracking.
- **Image:** distroless, nonroot, cosign-signed, SBOM attested.

Details: [docs/architecture.md](docs/architecture.md#english), [docs/security-grpc.md](docs/security-grpc.md),
[ADR-002](docs/adr/002-grpc-security.md), [ADR-003](docs/adr/003-device-enrollment.md).

### Documentation

- [docs/architecture.md](docs/architecture.md#english): architecture, data flows, keys, limits
- [docs/deploy.md](docs/deploy.md): image, secrets, Helm, NetworkPolicy, DPoP rollout, invitations
- [docs/relay.md](docs/relay.md#english): relay server (push, CVE list, feedback), operation and limits
- [docs/security-grpc.md](docs/security-grpc.md): operating the gRPC security
- [docs/app-ios.md](docs/app-ios.md#english): build, install and security model of the iOS app
- [docs/app-android.md](docs/app-android.md#english): build, signing, security model and push of the Android app
- [docs/security-and-runners.md](docs/security-and-runners.md): GitHub security, CI runners, SonarQube
- [docs/milestones.md](docs/milestones.md): milestones
- Decisions: [ADR-001](docs/adr/001-project-context.md), [ADR-002](docs/adr/002-grpc-security.md),
  [ADR-003](docs/adr/003-device-enrollment.md), [ADR-004](docs/adr/004-native-apps.md),
  [ADR-005](docs/adr/005-invitation-enrollment.md)

### Status

Milestones M0 to M8 are implemented: agent, pulse, Protobuf API, i18n, HA without a leader,
gRPC security and device enrollment. Current version: v1.6.0; since 1.1.0 server, chart and CLI share the major and minor
number with the apps. Since v0.8.0 the apps also
report clusters that have been silent for 20 minutes and know sleep times per cluster
([docs/relay.md](docs/relay.md)). The iOS app is on the [App Store](https://apps.apple.com/app/kube-puls/id6844105474), new builds come
first via TestFlight; the Android app is in a closed test on Google Play. More about the app on the
website [kube-pulse.app](https://kube-pulse.app/en/).
Full milestone list: [docs/milestones.md](docs/milestones.md).

## Entwicklung / Development

Agent, CLI und Tests lokal; die iOS-App baut man mit `make -C apps/ios …`
([docs/app-ios.md](docs/app-ios.md)), die Android-App mit `make -C apps/android …`
([docs/app-android.md](docs/app-android.md)). Lokaler Test-Cluster: `hack/dev/docker-lab.sh`
([docs/deploy.md](docs/deploy.md)).
*English:* agent, CLI and tests locally; the iOS app is built with `make -C apps/ios …`
([docs/app-ios.md](docs/app-ios.md#english)), the Android app with `make -C apps/android …`
([docs/app-android.md](docs/app-android.md#english)). Local test cluster: `hack/dev/docker-lab.sh`.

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

## Branching & Protection

- `main` ist der geschützte Default-Branch: Merges nur per Pull Request
  (ohne Pflicht-Review, Admins eingeschlossen), Pflicht-Status-Checks `build-test` (CI) und `analyze` (CodeQL),
  Force-Push und Löschen verboten, Branches müssen up to date sein
- Entwicklung auf Feature-Branches, Merge in `main` per PR

*English:* `main` is the protected default branch: merges only via pull request (no required
review, admins included), required status checks `build-test` (CI) and `analyze` (CodeQL),
force-push and deletion forbidden, branches must be up to date. Development happens on
feature branches, merged into `main` via PR.

## Lizenz / License

Apache License 2.0, siehe / see [LICENSE](LICENSE).
