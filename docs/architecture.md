# Architektur / Architecture

Stand: 2026-12-25 (1.6.0; Wear OS im geschlossenen Test / in closed testing) · [Deutsch](#deutsch) · [English](#english)

Jede Aussage hier verweist auf Code oder Doku im Repo. Im Zweifel gilt der Code.
*Every statement links to code or docs in this repo; when in doubt, the code wins.*

**Das ganze System / the whole system**

```mermaid
flowchart LR
  IdP["OIDC-Anmeldedienst / identity provider<br/>entfällt mit Einladung / not needed with invitations"]
  subgraph Clients["Geräte / devices"]
    CLI["kubepulse (CLI)"]
    Apps["Apps: iOS, iPadOS, Android<br/>Schlüssel in Hardware / hardware key"]
    Widgets["Widgets"]
    Watch["Apple Watch, Wear OS<br/>(Wear OS: Test / testing)"]
  end
  subgraph Cluster["Kubernetes-Cluster"]
    Agent["kube-pulse Agent (2 Replikas / replicas)<br/>:9090 Puls / pulse<br/>:9443 Anmeldung / enrollment"]
    K8s["Kubernetes-API"]
    Kubelets["Kubelets"]
  end
  subgraph Outside["Optional, außerhalb / outside"]
    Relay["Relay (SQLite)"]
    PushSvc["APNs / FCM"]
    CVE["OSV, Kubernetes-CVE-Feed, Kubernetes-Versionsplan"]
  end
  IdP <-- "Login" --> CLI & Apps
  CLI & Apps -- "gRPC, TLS 1.3" --> Agent
  Agent -- "lesen / read" --> K8s
  Agent -- "Zertifikat / certificate" --> Kubelets
  Agent -- "Farbe / colour" --> Relay
  Apps & Widgets --> Relay
  Apps -- "Namen, Fehler, Leseschlüssel / names, faults, read key" --> Watch
  Watch -- "Farbe lesen / read colour" --> Relay
  Relay -- "Push" --> PushSvc
  Relay --> CVE
```

Nicht eingezeichnet / not drawn: Der Agent holt beim Anmeldedienst die Prüfschlüssel (JWKS) und beim Relay die Listen der CVEs und der Kubernetes-Versionen;
APNs und FCM liefern an die Geräte. / *The agent fetches the verification keys (JWKS) from the identity provider and the CVE
and Kubernetes release lists from the relay; APNs and FCM deliver to the devices.*

**Ein Farbwechsel, vom Cluster bis aufs Handy / a colour change, from cluster to phone**

```mermaid
sequenceDiagram
  participant K as Kubernetes-API
  participant A as Agent
  participant P as App
  participant R as Relay
  participant S as APNs / FCM
  loop alle 30 s / every 30 s
    A->>K: Pods, Nodes, Rollouts
    A->>A: Farbe rechnen / compute colour
  end
  P->>A: WatchPulse (App im Vordergrund / in foreground)
  A-->>P: Puls / pulse
  opt Push eingeschaltet / push enabled
    A->>R: Farbe, Details verschlüsselt / colour, encrypted details
    R->>R: schlechteste Replika / worst replica
    R->>S: Push ohne Clusternamen / without cluster name
    S->>P: Mitteilung / notification
    P->>P: Name und Details einsetzen / fill in name and details
  end
```

**Zwei Wege aufs Gerät / two ways to enroll a device**

```mermaid
sequenceDiagram
  participant O as Betreiber / operator
  participant P as App
  participant I as OIDC
  participant A as Agent :9443
  participant K as Kubernetes-API
  alt Mit Anmeldedienst / with identity provider
    O->>P: Einrichtungs-Link / setup link
    P->>I: Login (PKCE, DPoP)
    I-->>P: Token
    P->>A: EnrollDevice (CSR, Token)
    A-->>P: Zertifikat 30 Tage / certificate, 30 days
  else Mit Einladung / with invitation
    O->>K: kubepulse invite (nur SHA-256 des Codes / only its SHA-256)
    O->>P: Link oder QR-Code, einmalig / one-time link or QR code
    P->>A: RedeemInvitation (CSR, Code)
    A->>K: update invitations/status
    A-->>P: Zertifikat 30 Tage, kein Token / certificate, no token
  end
```

---

## Deutsch

### Überblick

- **Zweck.** Kube Pulse zeigt auf dem Handy als Ampel, wie es Kubernetes-Clustern geht. Es ist
  Überwachung, kein Werkzeug zum Eingreifen.
- **Der Agent ist die Quelle.** Er läuft in jedem Cluster, liest nur und rechnet die Farbe. Apps und
  CLI fragen ihn direkt; es gibt keine zentrale Datenbank und kein Konto bei kube-pulse.
- **Jedes Gerät weist sich aus:** Zertifikat mit Schlüssel in der Geräte-Hardware, dazu entweder das
  Token eines OIDC-Anmeldedienstes oder eine eingelöste Einladung. Was eine Person darf, entscheidet
  das RBAC des Clusters.
- **Der Relay ist optional.** Er wird nur für Push, Widget-Farben im Hintergrund, Schlafzeiten, die
  CVE-Liste, die Liste der Kubernetes-Versionen und Feedback gebraucht. Er kennt keine Clusternamen und kann nicht in den Cluster.
- **Ein Vertrag.** Die Schnittstelle steht in Protobuf; iOS und Android sind getrennte native Apps.

| Fällt aus | Folge |
|---|---|
| Eine Agent-Replika | Die andere antwortet weiter; der Verlauf der ausgefallenen ist weg. |
| Alle Replikas | Die App zeigt Grau, nie Grün. Mit Push meldet der Relay nach 20 min „Nicht erreichbar“ an Geräte, die das eingeschaltet haben. |
| Anmeldedienst | Neue Logins und Erneuerungen gehen nicht; laufende Tokens gelten bis zum Ablauf. Eingeladene Geräte merken nichts. |
| Relay | Kein Push, keine neue CVE- und Versionsliste, Widgets werden nach einer Stunde grau. Die Apps zeigen weiter den Live-Stand. |

### Bestandteile

| Teil | Aufgabe | Code |
|---|---|---|
| **Agent** (Go) | Läuft als Deployment im überwachten Cluster, sammelt in festen Abständen den Puls (Pods, Nodes), rechnet die Ampelfarbe und bedient zwei gRPC-Ports. | `cmd/agent/`, `internal/agent/agent.go`, `internal/pulse/`, `internal/server/`, `internal/auth/`, `internal/enroll/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events` und `setup-link` (Einrichtungs-Link/QR-Code für die App). Mit der kubeconfig des Betreibers: `invite` (Einladungen) und `device revoke` (Zertifikat sperren). | `cmd/kubepulse/`, `internal/cli/`, `internal/setuplink/`, `internal/invite/` |
| **iOS-App „Kube Pulse“** (Swift/SwiftUI) | Ampel für mehrere Cluster, Verlauf, Anmeldung, Geräteschlüssel. Logik ohne Oberfläche im Swift-Package `KubePulseKit`. | `apps/ios/KubePulseKit/Sources/KubePulseKit/`, `apps/ios/KubePulse/`, [app-ios.md](app-ios.md) |
| **iOS-Erweiterungen** | Widgets für Home- und Sperrbildschirm; die Notification Service Extension setzt Clustername und Details in Mitteilungen ein. | `apps/ios/Widgets/`, `apps/ios/NotificationService/` |
| **Apple Watch** (ab 1.6) | Uhr-App und Zifferblatt, Teil der iOS-App; zeigt Farbe und Kurzfehler, ohne Zugang zum Cluster ([Apple Watch](#apple-watch)). | `apps/ios/Watch/`, `apps/ios/WatchWidgets/`, `apps/ios/KubePulse/Support/Watch*.swift` |
| **Android-App „Kube Pulse“** (Kotlin/Compose) | Gleicher Funktionsumfang wie iOS, mit Widgets. Logik ohne Oberfläche im Modul `core`, geteilte Ablage und Ampel-Symbole im Modul `shared`. | `apps/android/core/`, `apps/android/shared/`, `apps/android/app/`, [app-android.md](app-android.md) |
| **Wear OS** (geschlossener Test) | Uhr-App und Zifferblatt als eigenes Bundle mit der App-ID der Android-App; zeigt Farbe und Kurzfehler, ohne Zugang zum Cluster ([Wear OS](#wear-os)). | `apps/android/wear/`, `apps/android/core/…/core/watch/`, `apps/android/app/…/kubepulse/watch/`, [app-android.md](app-android.md#uhr-wear-os) |
| **Anmeldedienst** (fremd) | OIDC-Issuer, z. B. Keycloak oder Zitadel. Stellt die Tokens aus; kube-pulse betreibt ihn nicht. Nicht nötig, wenn nur mit Einladungen gearbeitet wird. | [security-grpc.md](security-grpc.md), `deploy/examples/issuers.yaml` |
| **Vertrag** | Protobuf ist die einzige Schnittstelle: `PulseService` und `EnrollService`. Jede App erzeugt ihren Client-Code daraus. | `proto/kubepulse/v1/pulse.proto`, `proto/kubepulse/v1/enroll.proto`, [ADR-004](adr/004-native-apps.md) |
| **Helm-Chart** | Deployment, Service, NetworkPolicy, PDB, ClusterRole, Rollen und zwei CRDs (`invitations`, `revocations`). Erzeugt keine Schlüssel. | `deploy/helm/kube-pulse/`, [deploy.md](deploy.md) |
| **Relay** (Go, optional) | Eigener kleiner Dienst außerhalb der Cluster: reicht Push-Mitteilungen über APNs und FCM weiter, gibt Widgets die Ampelfarbe, hält Schlafzeiten und versiegelte Cluster-Einstellungen vor, liefert die CVE-Liste und die Liste der Kubernetes-Versionen und nimmt Feedback an (SQLite). Für Überwachung, Anmeldung und Verlauf nie nötig; ohne Internet läuft all das ohne ihn. | `cmd/relay/`, `internal/relay/`, `deploy/relay/`, [relay.md](relay.md) |
| **Website** | Statische Seiten von kube-pulse.app (Vorstellung, Hilfe, Datenschutz). Kein Teil des Betriebs. | `site/`, [site/README.md](../site/README.md) |

Regeln, die Go und die Apps gleich auslegen müssen, haben geteilte Testfälle statt geteilten
Code: `testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json` ([ADR-004](adr/004-native-apps.md)).

### Ampel

Die Farbe rechnet der Agent, eine Regel für App und CLI (`internal/pulse/pulse.go`):

- **Rot:** Der Cluster hat keine Nodes, oder mindestens ein Node ist nicht bereit und weder „tritt bei“ noch „in Wartung“ (siehe [Nodes kommen und gehen](#nodes-kommen-und-gehen)).
- **Gelb:** sonst, wenn mindestens ein Pod crasht, seit fünf Minuten nicht startet oder ein Rollout hängt
  (Definition in [app-ios.md](app-ios.md#ampel-regeln)).
- **Grün:** sonst.

Je Puls werden höchstens 20 nicht bereite Nodes, 20 crashende Pods, 20 hängende Pods und
20 Node-Hinweise namentlich mitgeschickt, dazu die volle Anzahl (`MaxListed` in
`internal/pulse/pulse.go`).

**Angaben je Problem-Pod.** Zu einem crashenden Pod nennt der Agent Grund (z. B.
`OOMKilled`), Exit-Code, Container und Image des ersten crashenden Containers, zu einem
hängenden Pod den Grund (`Unschedulable` oder den Wartegrund des Containers, z. B.
`ImagePullBackOff`), Container, Image und seit wann. Mehr verlässt den Cluster nicht:
keine Umgebungsvariablen, Befehle, Labels, Annotationen oder Logs, und nie die freie
„Termination Message“ eines Containers, in die Anwendungen gern Geheimnisse schreiben.
Image-Namen lassen sich abschalten (`podDetails.images: false` im Chart, `--hide-images`,
`KUBE_PULSE_HIDE_IMAGES`). Der Verlauf nennt nur Namen und Grund.

**Node-Hinweise.** Nodes mit Speicher-, Platten- oder PID-Druck und gesperrte Nodes
(cordoned) stehen als Hinweis im Puls. Sie ändern die Farbe nicht.

#### Nodes kommen und gehen

Ein Cluster mit Autoscaler oder Node-Pool-Upgrades verliert und gewinnt laufend Nodes. Der Agent
unterscheidet deshalb geplantes von ungeplantem (`internal/pulse/nodes.go`, Entwurf
[2026-12-19-node-lifecycle-design.md](superpowers/specs/2026-12-19-node-lifecycle-design.md)):

- **Beobachtung per Watch.** Ein Node-Informer (Recht `get/list/watch` auf `nodes` besteht
  schon, kein neues RBAC) füttert einen `NodeTracker`. Er merkt sich je Node den zuletzt
  gesehenen Zustand; beim Löschen zählt dieser. Was zwischen zwei 30-Sekunden-Runden passiert,
  geht so nicht verloren. Vor dem ersten vollständigen Abgleich sagt der Tracker nichts.
- **Geplant** (kein Hinweis, keine Farbe, nur ein Verlaufseintrag „entfernt (Autoscaler)“ oder
  „entfernt (Wartung)“): letzter Zustand mit Taint `ToBeDeletedByClusterAutoscaler`,
  `karpenter.sh/disrupted` oder `karpenter.sh/disruption`, oder `spec.unschedulable: true`.
  `DeletionCandidateOfClusterAutoscaler` allein zählt nicht.
- **Ungeplant** (alles andere, auch ein von Hand gelöschter, nicht vorher gesperrter Node):
  Verlaufseintrag `lost` und ein Hinweis der Art `node` (Stufe `lost`) über den gemeinsamen
  Hinweis-Weg: derselbe Tag auf beiden Replikas ergibt eine Mitteilung, 24 Stunden offen, dann
  still zurückgezogen. Kein „behoben“, auch wenn ein Ersatz-Node kommt. Die Ampel bleibt
  unberührt. Ein neuer Node ist ein Verlaufseintrag `joined`. Knoten-Einträge liefert
  `ListEvents` nur, wenn die App `include_node_events` setzt; ältere Apps sehen den Verlauf wie
  bisher, ohne leere Farbwechsel.
- **Ampel.** Ein nicht bereiter Node färbt nicht rot, solange er *tritt bei* (jünger als die
  Anlaufzeit, Standard 10 min) oder *in Wartung* ist (gesperrt oder Autoscaler-Taint, NotReady
  kürzer als die Wartungsfrist, Standard 30 min, gemessen ab Beginn des Ausfalls). Die
  Sperre merkt sich der Agent, bis der Node wieder bereit ist: Talos hebt sie beim Upgrade schon
  Sekunden vorher auf. Das Gedächtnis liegt im Prozess, ein Agent-Neustart verliert es. Nach der Frist
  zählt er wie bisher. `NotReadyNode.state` und `Pulse.nodes_joining`/`nodes_maintenance` tragen
  das zu den Apps; `NodesReady/NodesTotal` bleibt unverändert.
- **Plattform-Update.** Werden Nodes nacheinander neu gestartet oder ersetzt, meldet der Agent das
  als `Pulse.platform_update` (Beginn, fertig, gesamt) neben der Ampel; deren Farbe ändert es nie
  (`internal/pulse/update.go`, Entwurf
  [2026-12-22-platform-update-design.md](superpowers/specs/2026-12-22-platform-update-design.md)).
  - *Beginn.* Ein gesperrter Node, der nicht bereit wird oder verschwindet, ist nur vorgemerkt.
    Ein Update wird daraus, wenn er oder sein Ersatz eine andere Version hat (OS-Image, Kernel,
    Kubelet, Container-Runtime) oder ein zweiter Node folgt. Es zählt ab dem Ausfall des ersten
    Nodes, beim Ersatz ab seiner Sperre oder einem bis zu 15 min vorher erstellten Ersatz-Node.
    Von einer älteren Sperre zählt höchstens die Wartungsfrist vor dem Verschwinden. Nodes, die
    der Autoscaler abbaut, zählen nicht.
  - *Fertig* ist ein Node, der bereit und nicht gesperrt ist und seit dem Beginn bereit wurde oder
    neu dazukam. Gezählt wird je Runde aus der Node-Liste.
  - *Ende:* alle Nodes sind fertig und entfernte ersetzt, oder 15 min lang ist kein geplanter Wechsel passiert. Die 15 min
    ruhen, solange ein Node geplant ausgefallen ist oder leergeräumt wird, je Node höchstens für
    die Wartungsfrist. Je Sperre zählt nur der erste Ausfall; ein dauerhaft gesperrter, defekter
    Node löst so kein Update aus und hält keines fest.
  - *Neustart des Agenten.* Beim Leerräumen zieht auch er um. Er leitet das Update dann einmal aus
    den Zeiten ab, zu denen die Nodes zuletzt bereit wurden.
- **Einstellungen je Cluster.** Anlaufzeit (2 bis 60 min) und Wartungsfrist (5 bis 240 min)
  stellt die App ein (RPC `GetClusterSettings`/`SetClusterSettings`, `internal/server/settings.go`).
  Ändern darf nur ein Gerät mit OIDC-Zertifikat; Einladungs-Geräte sehen die Werte nur
  (`editable = false`, `PermissionDenied`). Weil der Agent nicht in den Cluster schreibt, liegt
  der Wert beim Relay: AES-GCM-versiegelt mit einem eigenen, aus `push_key` abgeleiteten Schlüssel (HKDF-SHA256, Info `kube-pulse/v1/settings`; weder Relay noch Geräte können ihn ableiten), Version im Blob, `PUT`/`GET
  /v1/clusters/{c}/settings` ([relay.md](relay.md)). Jede Replika holt ihn beim Start und mit
  jedem Bericht; vor der ersten Runde wartet der Agent bis zu 3 s auf diesen Abruf, damit ein
  Node in langer Wartung nach einem Neustart nicht kurz rot wird. Ohne Relay (Push aus) gilt er nur im Speicher der angesprochenen Replika bis zum
  Neustart.

**Grenzen.**

- Der Speicher des Trackers liegt im Prozess. Was während eines Agent-Neustarts verschwindet,
  wird nicht gemeldet. Läuft der Agent auf dem verlorenen Host, meldet die zweite Replika; mit
  nur einer Replika kann dieser Fall verloren gehen.
- Die Ereignisse stehen im Verlauf (`ListEvents`) der iOS- und der Android-App und in der CLI.
- Node-Einträge belegen höchstens 100 der 200 Verlaufsplätze, damit eine Pool-Rotation den
  Verlauf der Ampelwechsel nicht verdrängt.
- Fragen beide Replikas die Einstellungen in derselben Sekunde ab, trägt die `GET`-Anfrage
  dieselbe Unterschrift; der Relay nimmt jede Unterschrift nur einmal, eine Replika bekommt
  `replayed` und fragt sofort einmal mit neuem Zeitstempel nach. Scheitert auch das, holt sie
  den Stand beim nächsten Bericht nach.
- Änderungen der Einstellungen sind je Replika auf **10 pro Minute** begrenzt
  (`ResourceExhausted`); das Ablegen beim Relay hat sein eigenes Kontingent (60 je Cluster
  und Stunde).
- Ein Node, der angelegt und gelöscht wird, bevor der Watch ihn sieht, bleibt unsichtbar.
- Ein Plattform-Update erscheint erst, wenn der erste Node mit neuer Version zurück ist, ohne neue
  Version erst beim zweiten Node; bis dahin kann eine gelbe Mitteilung kommen. Zwei kurz
  nacheinander geplant neu gestartete Nodes sehen auch ohne neue Version wie ein Update aus.
- Wird nur ein Teil der Nodes aktualisiert, endet die Anzeige nach 15 min Ruhe, ohne dass alle
  fertig sind. Karpenter ersetzt Nodes mit demselben Taint wie beim Abbau; das zählt nicht.
- Nach einem Neustart des Agenten kann ein Update bis zum nächsten geplanten Node fehlen, etwa wenn
  Nodes ersetzt werden. Umgekehrt kann er zwei ungeplante Neustarts kurz davor für ein Update
  halten, ebenso einen einzelnen neben einem dauerhaft gesperrten Node. Rot verdeckt das nie.

**Fünf-Minuten-Frist.** Sie zählt ab dem spätesten Zeitpunkt aus Anlegen, Einplanen, Ende
der Init-Phase und letztem Ende des betroffenen Containers. Ein langer Init-Container macht
einen Pod also nicht hängend. Dauert ein Image-Download oder das Einhängen eines Volumes
länger als fünf Minuten, wird die Ampel gelb, bis der Container läuft.

Die App ergänzt **Grau** für „keine frischen Daten“: Ein Puls gilt als veraltet, wenn
er vor mehr als 2 × Intervall + 10 s empfangen wurde (`apps/ios/KubePulseKit/Sources/KubePulseKit/Light.swift`).
Ohne frische Daten zeigt die App nie Grün.

### Datenflüsse

**Sammeln.** Der Agent listet bei jedem Takt (`--pulse-interval`, Standard 30 s) alle
Pods und Nodes über die Kubernetes-API (`internal/agent/agent.go` `pulseLoop`,
`internal/pulse/pulse.go` `Collect`) und legt das Ergebnis in seinen prozesslokalen Store
(`internal/pulse/store.go`).

**GetPulse / WatchPulse** (Port 9090). `GetPulse` liefert den letzten Puls, vor dem ersten
Puls `Unavailable`. `WatchPulse` schickt den letzten Puls sofort und dann in jedem
Intervall erneut (`internal/server/server.go`). Jeder Puls trägt `interval_seconds`, damit
der Client „veraltet“ berechnen kann (`proto/kubepulse/v1/pulse.proto`). Außerdem nennt er die
Build-Version des Agenten (`agent_version`, beim Image-Build aus dem Git-Tag per
`-ldflags` gesetzt, lokal `dev`). Die App beobachtet
nur im Vordergrund ([app-ios.md](app-ios.md)).

**CVE-Funde.** Der Agent gleicht die Kubernetes-Versionen (API-Server, Kubelets) mit der
CVE-Liste des Relays ab und legt das Ergebnis in den Puls (`cve`, Feld 24:
`CveState`, Zeitstempel der Liste, `Vulnerability`-Funde). Zurückgezogene Funde gibt er nicht
an die App; Texte werden bereinigt und gekürzt, Links nur mit `https`. Der Wert ändert
die Ampel nicht. Fehlt `cve` oder ist der Zustand unbestimmt, ist der Agent zu alt
(`internal/server/server.go` `cveToProto`).

**Versionen.** Der Puls nennt, was im Cluster läuft (`cluster_info`, Feld 31: `ClusterInfo`): Version des API-Servers
(höchstens alle 10 min über `/version` gelesen, ohne eigenes Recht), Kubelet-Versionen und Betriebssysteme der Nodes mit Anzahl
(je höchstens 10, häufigste zuerst, dazu die volle Zahl). Mit Push holt der Agent alle 6 Stunden die Liste der
Kubernetes-Versionen vom Relay ([relay.md](relay.md#kubernetes-versionen)) und ergänzt einen neueren Patch und das Ende
des Supports. Der Relay erfährt die Version des Clusters nicht. Bei Versionen eines Anbieters (`managed`, z. B. GKE) fehlt der
Patch-Hinweis. Die Ampel ändert sich nie. Code: `internal/agent/releases.go`, `internal/k8srelease/`.
60 und 14 Tage vor dem Support-Ende und nach dem letzten Tag, jeweils ab 08:00 UTC, meldet der Agent einen Hinweis der Art
`support` (`internal/push/support.go`). Der Zeitpunkt steckt nur im Tag und im verschlüsselten Kurztext, nicht in der Stufe,
weil er die Nebenversion verriete ([relay.md](relay.md)). Für Anbieter-Versionen gibt es keinen Hinweis. Ohne Liste oder für eine
Version, die nicht in der Liste steht, macht der Agent keine Aussage. Gardener ist an der Version nicht zu erkennen und zählt
wie das Kubernetes-Projekt.

**Hängende Rollouts.** Ein Deployment, StatefulSet oder DaemonSet, dessen Rollout nicht fertig
wird, steht im Puls (`stuck_rollouts`, Feld 26: höchstens 20, am längsten hängende zuerst;
`rollouts_stuck`, Feld 27: volle Zahl). Je Eintrag Art (`Deployment`, `StatefulSet`,
`DaemonSet`), Grund (`crashing`, `not_ready`, `deadline`), bereite, neue und gewünschte Pods,
Neustarts der neuen Pods und seit wann. Unbekannte Werte zeigen die Apps unverändert. Ein
hängender Rollout färbt die Ampel gelb. Ein crashender Pod eines hängenden Rollouts nennt ihn
in `CrashingPod.rollout` (Feld 9) und zählt weiter in `pods_crashing`. Der Server säubert und
kürzt die Texte, klemmt die Zahlen auf ≥ 0 (`internal/server/server.go` `rolloutsToProto`).
Der Verlauf (`ListEvents`) enthält keine Rollouts.

**Kern-Zertifikate.** Der Agent liest beim Start und dann etwa alle 6 Stunden die Zertifikate des Clusters (`internal/agent/certs.go`,
`internal/certs/sources.go`): API-Server und Kubelets per TLS-Handshake, dazu CA-Bündel aus der Kubernetes-API, nie Secrets. Er legt sie in den Puls
(`certs`, Feld 25: `CertCheck`). Je `Certificate`: Fundorte (`CertSource` mit Art und Name,
höchstens 10, der erste ist der Hauptort), Subject, Ablauf, Fingerabdruck (SHA-256, Hex) und
Lesezeit. `CertCheck` hat den Zeitpunkt der letzten vollen Prüfung, höchstens 50 Zertifikate (das
nächste Ablaufende zuerst), die volle Zahl, den Kubelet-Zustand (`KubeletCertState`) und die Zahl
nicht erreichter Kubelets. Fehlt `certs`, ist der Agent zu alt oder noch nichts geprüft. Der Wert
ändert die Ampel nicht. Namen der Nodes und Zurückgezogenes bleiben im Agenten
(`internal/server/server.go` `certsToProto`). Die CLI zeigt Zertifikate ab 30 Tagen vor Ablauf.

**ListEvents** (Port 9090). Liefert den Verlauf der Farbwechsel dieser Replika, neueste
zuerst, optional ab `since`, dazu `recording_since`. Der Verlauf liegt nur im Speicher,
höchstens 200 Einträge und 7 Tage (`MaxEvents`, `MaxEventAge` in `internal/pulse/events.go`);
nach einem Neustart beginnt er leer. Absicherung wie `GetPulse` ([security-grpc.md](security-grpc.md#verlauf-listevents)).

**Login mit DPoP.** App und CLI melden sich per OIDC Authorization Code mit PKCE (S256) an
und schicken `dpop_jkt`; Code-Tausch und Erneuerung tragen einen DPoP-Nachweis mit dem
Geräteschlüssel (RFC 9449). Unterstützt der Anmeldedienst DPoP, ist das Token so an
diesen Schlüssel gebunden (`cnf.jkt`). App: `ASWebAuthenticationSession`, Redirect
`io.github.marcobockelbrink.kubepulse:/oauth/callback` (`OIDC.swift`, `DPoP.swift`);
CLI: System-Browser und Loopback auf `127.0.0.1` (`internal/cli/login.go`, `internal/cli/dpop.go`).
Der Agent prüft das Token selbst mit go-oidc (Signatur, Issuer, Audience, Ablauf, `nbf`;
`internal/auth/oidc.go`), nicht per TokenReview ([ADR-002](adr/002-grpc-security.md)).

**Geräte-Anmeldung (Enroll, Port 9443).** Das Gerät erzeugt einen EC-P-256-Schlüssel und
schickt eine CSR mit dem Token an `EnrollDevice` (`proto/kubepulse/v1/enroll.proto`). Dort
gilt nur Server-TLS. Der Agent prüft in dieser Reihenfolge (`internal/enroll/service.go`):

1. Limit je IP (Standard 30 pro Minute, `--enroll-rate-per-ip`),
2. Token gültig,
3. frischer Login: `auth_time` höchstens 5 Minuten alt (`internal/auth/fresh.go`),
4. optional MFA (`enrollAcr` je Issuer),
5. DPoP: `cnf.jkt` = Fingerabdruck des CSR-Schlüssels (bei `required`; bei `optional` nur, wenn ein `cnf` vorhanden ist; `internal/auth/jwk.go` `CheckDPoP`),
6. RBAC `get` auf `kubepulse.io/pulses`,
7. Limit je Person: 10 pro Stunde (je Replika).

Dann signiert die Enrollment-CA ein Gerätezertifikat: 30 Tage, nur `clientAuth`, Identität
nur aus dem Token, Rest der CSR wird ignoriert (`internal/enroll/signer.go`). Jede
Ausstellung landet im Audit-Log.

**Geräte-Anmeldung per Einladung (Port 9443), ohne Anmeldedienst.** Nur mit `invite.enabled`
([ADR-005](adr/005-invitation-enrollment.md)). `kubepulse invite` legt mit der kubeconfig des Betreibers ein
Objekt `invitations.kubepulse.io` an; darin steht nur der SHA-256 des Codes, der Code steckt im Link. Der Link gilt
einmal, standardmäßig 15 Minuten, höchstens 24 Stunden. `RedeemInvitation` prüft Limit, Ablauf, Code und RBAC für
`invite:<person>`, schreibt den Fingerabdruck in `invitations/status` und gibt erst dann das Zertifikat heraus
(`internal/enroll/redeem.go`, `internal/invite/`). Mit weniger als 20 Tagen Restlaufzeit verlängert die App
es über `RenewDevice` (Port 9090, `internal/server/renew.go`); das alte gilt, bis das neue zum ersten Mal benutzt wird. Wird der Eintrag
gelöscht (`kubepulse invite revoke`), enden offene Streams, und jeder weitere Aufruf wird abgelehnt.

**Puls-Aufruf (Port 9090).** Jeder Aufruf eines OIDC-Geräts besteht diese Prüfungen
(`internal/server/tls.go`, `internal/server/interceptors.go`, `internal/auth/authenticator.go`):

1. mTLS mit TLS 1.3 und Gerätezertifikat der Kette Gerät → Enrollment-CA → Root,
2. OIDC-Token gültig,
3. Bindung: Person im Zertifikat (`kubepulse://<issuer>/<sub>`) = Person im Token,
4. DPoP: `cnf.jkt` = Fingerabdruck des Schlüssels im Client-Zertifikat (bei `required`; bei `optional` nur, wenn ein `cnf` vorhanden ist),
5. RBAC per `SubjectAccessReview`: `get` auf `pulses.kubepulse.io` (`internal/auth/rbac.go`).

Eingeladene Geräte rufen ohne Token auf. Statt 2 bis 4 prüft der Agent, dass der Eintrag des Geräts besteht und genau
dieses Zertifikat nennt; ein Aufruf mit Einladungs-Zertifikat und Token wird abgelehnt. Gesperrte Zertifikate
(`revocations.kubepulse.io`, `kubepulse device revoke`) lehnt er für beide Arten ab.

Offene Streams werden alle 5 Minuten neu geprüft und enden mit dem Token, spätestens nach
1 Stunde ([security-grpc.md](security-grpc.md)).

**Einrichtungs-Link.** `kubepulse setup-link` baut
`kubepulse://add?v=1&name=&addr=&enroll=&issuer=&client=&ca=` (`internal/setuplink/setuplink.go`).
Er enthält Name, Puls- und Enroll-Adresse, Issuer, Client-ID und die öffentliche Server-CA,
keine Geheimnisse; höchstens 4096 Bytes. Die App zeigt vor dem Speichern alle Werte und
den SHA-256-Fingerabdruck der Server-CA ([app-ios.md](app-ios.md)).

### Push

Optional, im Chart standardmäßig aus (`push.enabled: false`); ohne Push baut der Agent keine
Verbindung nach außen auf ([deploy/helm/kube-pulse/README.md](../deploy/helm/kube-pulse/README.md#push)).

```text
Agent ──(1) Statusmeldung──▶ Relay ──(3) Push──▶ APNs ──▶ iPhone, iPad
                               │                 FCM ───▶ Android
                               ▲
App ──(2) Anmeldung────────────┘
App ──GetPushConfig (gRPC, mTLS)──▶ Agent
```

- **Schlüssel.** Der Betreiber legt im Cluster ein Secret mit `push_key` (32 Byte) an. Daraus
  leiten Agent und App per HKDF `report_key`, `subscribe_key` und `detail_key` ab;
  `cluster_id` = erste 16 Byte von SHA-256(`report_key` ‖ `subscribe_key`)
  (`internal/pushproto`). Die App holt über `GetPushConfig` nur `relay_url`, `cluster_id`,
  `subscribe_key` und `detail_key` – nie `push_key` oder `report_key`.
- **(1) Statusmeldung.** Der Agent meldet bei jedem Farbwechsel sowie zu Beginn und Ende eines Plattform-Updates
  (`updating`, nie bei Rot) sofort, sonst alle 15 min
  `green|yellow|red`, eine Replika-Kennung (Hash des Pod-Namens) und optional mit `detail_key`
  verschlüsselte Details (AES-256-GCM: Zahl nicht bereiter Nodes, abstürzender Pods, höchstens
  drei Namen; bei Gelb hängende Rollouts zuerst, bei Rot Nodes und Pods zuerst). Unterschrieben mit `report_key`. Beim ersten Kontakt schickt er `report_key`
  und `subscribe_key` mit; der Relay prüft, dass sie die `cluster_id` ergeben.
- **Gelb zurückhalten.** Ist die Ampel während eines Plattform-Updates gelb, meldet der Agent weiter
  Grün ohne Details, wenn der Relay zuletzt Grün oder noch nichts bestätigt hat; nach dem Update
  geht Gelb mit der nächsten Runde raus. War die letzte bestätigte Meldung gelb oder rot, meldet er
  Gelb. Grün zählt danach erst wieder, wenn der Relay es 6 min durchgehend bestätigt hat; so lange
  kann der Relay mit „wieder grün“ warten (2 min Grün, 5 min Abstand zur letzten Mitteilung). Geht die Antwort auf Gelb oder Rot verloren (auch 502/504), gilt die
  Meldung als möglicherweise zugestellt. Eine gelbe erste Meldung wartet höchstens 2 min auf den
  Node-Watch. Rot geht immer sofort raus. Ist der Agent umgezogen und war der Cluster schon vorher
  gelb, kann trotzdem „wieder grün“ kommen, obwohl noch Pods hängen.
- **(2) Anmeldung.** Die App meldet je Cluster das Push-Token des Geräts, eine zufällige
  `device_id` und die Schalter (rot/gelb/grün/Details) an, unterschrieben mit `subscribe_key`.
- **(3) Entscheidung und Push.** Der Relay nimmt den schlechtesten Status aller Replikas der
  letzten 20 min; Rot/Gelb sofort, „wieder grün“ nach 2 min durchgehend Grün, höchstens ein
  Push je Gerät und Cluster alle 5 min. Die Nutzlast enthält `cluster_id`, Status und – wenn
  eingeschaltet – den verschlüsselten Detail-Blob. Clustername und Details kommen erst auf dem
  Gerät dazu: auf iOS durch die Notification Service Extension, auf Android durch die App selbst.
- **Widgets.** Der Relay gibt angemeldeten Geräten die Ampelfarbe zurück (schlechteste Replika der letzten
  20 min, nur im Speicher). Er erfährt dadurch nichts Neues.
- **Hinweise.** Neue Sicherheitslücken, ablaufende Zertifikate, ungeplant verschwundene Nodes und das nahende
  Support-Ende der Kubernetes-Version gehen auf demselben Weg als eigene Mitteilung hinaus, ohne die Ampel zu ändern
  (`internal/push/notices.go`, `internal/push/support.go`).
- **Was der Relay sieht:** `cluster_id`, `report_key`, `subscribe_key`, Status, ob ein Update läuft, Replika-
  Kennung, Zeitpunkte, Push-Tokens, `device_id`, Schalter und die IP-Adressen der Anfragen
  (nur im Speicher für Grenzen). **Nicht:** Clusternamen, Adressen, Pod- oder Node-Namen
  (nur verschlüsselt), `push_key`, `detail_key`, Personen oder Tokens der Anmeldung.
- Wer `subscribe_key` kennt (jede Person mit `GetPushConfig`-Recht), kann Geräte an- und
  abmelden, aber keinen Status fälschen; das braucht `report_key`, der den Cluster nie
  verlässt.

Endpunkte, Grenzen und Betrieb: [relay.md](relay.md#push).

### Apple Watch

Stand: Teil der iPhone-App ab 1.6. An einer echten Uhr über TestFlight geprüft (25.12.2026): Übertragung vom iPhone, Laden beim
Öffnen, „Auf dem iPhone zeigen“ und das Symbol auf dem Zifferblatt. Offen: Handoff, die Zahl auf dem Zifferblatt bei einem Problem
und wie oft es wirklich neu lädt.

- **Farbe vom Relay.** Uhr-App und Zifferblatt lesen `GET /v1/clusters/{cluster_id}/state/{device_id}` selbst, unterschrieben mit dem
  Leseschlüssel `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`, auch ohne iPhone in der Nähe. Es
  gelten die Regeln der Widgets; ohne Push zählt nur die letzte Ablesung des iPhones.
- **Namen und Fehlertexte vom iPhone** (WatchConnectivity, Application Context): je gewähltem Cluster Name, letzte Farbe mit Zeit, Kurzfehler,
  Update-Fortschritt und der Lesezugang (Relay-Adresse, `cluster_id`, `device_id`, Leseschlüssel). Nie dabei:
  `subscribe_key`, `detail_key`, Zertifikate, Tokens. Gesendet wird nur, solange die iPhone-App läuft.
- **Ablage.** Uhr: Paket und Relay-Antworten in ihrer Keychain (nur dieses Gerät), geteilt zwischen App und Zifferblatt. iPhone: das
  zuletzt Gesendete in der Keychain, solange die Uhr-App installiert ist. Nach der Bestätigung der Uhr leert das iPhone die
  Übertragung; Kopien des Systems sind möglich.
- **Auf dem iPhone zeigen:** Die Uhr schickt nur die lokale Kennung des Clusters; das iPhone stellt eine Mitteilung
  ein, ein Tipp öffnet die Seite hinter der App-Sperre. Handoff trägt ebenfalls nur diese Kennung.
- **Leseschlüssel nicht einzeln sperrbar.** Er gilt, bis der Agent einen neuen `push_key` bekommt; dann melden sich alle Geräte neu
  an ([relay.md](relay.md#push), [deploy.md](deploy.md)).
- **Grenzen.** Höchstens 5 Fehler je Cluster, Texte je 80 Zeichen, sichtbar höchstens 1 h; ohne frischen Stand nach 1 h Grau. Eine Abfrage je
  Cluster und Minute, nach `401` 1 h Pause. Das Zifferblatt bittet alle 20 min um Neuladen, watchOS entscheidet. Keine eigene Push-Anmeldung und
  keine Auswahl der Mitteilungen je Art für die Uhr.

### Wear OS

Stand: gebaut und nur am Emulator geprüft, ohne gekoppeltes Handy; im geschlossenen Test. Der Test an einer echten Uhr steht aus; Übertragung
zwischen zwei Geräten, „Auf dem Handy zeigen“ und das Zifferblatt auf einer echten Uhr sind ungeprüft. Einzelheiten:
[app-android.md](app-android.md#uhr-wear-os).

- **Gleiche Regeln wie auf der Apple Watch.** Farbe vom Relay mit dem Leseschlüssel, Namen und Fehlertexte vom Handy, dieselben Grenzen
  (höchstens 5 Fehler je Cluster, Texte je 80 Zeichen, sichtbar höchstens 1 h, danach Grau; eine Abfrage je Cluster und Minute, nach `401` 1 h
  Pause). Gerechnet wird in `apps/android/core/…/core/watch/`, nach dem Vorbild von `apps/ios/Watch`.
- **Eigenes Bundle, gleiche App.** Die Uhr-App (`apps/android/wear`) hat die App-ID und Signatur der Handy-App, sonst stellen die
  Play-Dienste zwischen beiden nichts zu. Sie hat kein Firebase, keine eigene Push-Anmeldung und nur die Berechtigung `INTERNET`.
- **Namen und Fehlertexte vom Handy** (Data Layer der Play-Dienste): je gewähltem Cluster Name, letzte Farbe mit Zeit, Kurzfehler,
  Update-Fortschritt und der Lesezugang (Relay-Adresse, `cluster_id`, `device_id`, Leseschlüssel). Nie dabei: `subscribe_key`, `detail_key`,
  Zertifikate, Tokens. Schläft die Handy-App, schickt sie nach jeder Statusmitteilung (rot, gelb, grün, nicht erreichbar, nicht aufgewacht, wieder
  erreichbar) den aktuellen Stand; bei Rot, Gelb und Grün mit der frischen Farbe des Relays, Fehlertexte nur mit „Details mitsenden“. Die Uhr fragt nach jedem Paket auch selbst
  den Relay.
- **Weg der Übertragung.** Bluetooth; ohne Bluetooth-Verbindung über Googles Server, laut Google Ende-zu-Ende verschlüsselt
  ([Data Layer](https://developer.android.com/training/wearables/data/overview)). Die Play-Dienste halten eine Kopie des Pakets, bis alle
  Uhren mit unserer Uhr-App es bestätigt haben; dann löscht das Handy es dort.
- **Ablage.** Uhr: Paket und Relay-Antworten in einer verschlüsselten Datei (Schlüssel im Keystore, nicht im Backup), geteilt zwischen App
  und Zifferblatt. Handy: das zuletzt Gesendete in einer verschlüsselten Datei, solange eine Uhr-App da ist.
- **Zifferblatt.** Symbol des schlimmsten Zustands und Zahl der Cluster mit Problem, nie Namen, nie Beispiele der Demo. Das System lädt es
  etwa alle 20 min neu und wenn die App darum bittet; Wear OS entscheidet. Im Dauerdisplay der App (ab Wear OS 6) sind Namen und
  Fehlertexte verborgen, ein alter Stand wird grau; Wear OS 3 bis 5 zeigen dort zuerst ein unscharfes Bild der App.
- **Auf dem Handy zeigen:** Die Uhr schickt nur die lokale Kennung des Clusters als Link `kubepulse://cluster/<uuid>`; das Handy öffnet die
  Seite eines bekannten Clusters hinter der App-Sperre.
- **Anders als auf der Apple Watch:** Mitteilungen lassen sich je Art für die Uhr abwählen (Seite „Uhr“ am Handy).
- **Leseschlüssel nicht einzeln sperrbar**, wie bei der Apple Watch ([relay.md](relay.md#push), [deploy.md](deploy.md)).

### Vertrauensgrenzen und Schlüssel

| Schlüssel / CA | Wo | Zweck |
|---|---|---|
| **Server-CA** | beim Betreiber; im Cluster nur das Server-Zertifikat (Secret `kube-pulse-tls`) | TLS beider Ports. Die App vertraut nur der Server-CA aus dem Einrichtungs-Link (Pinning). |
| **Client-Root-CA** | Schlüssel offline; im Cluster nur `ca.crt` (`--client-ca`) | signiert nur Zwischen-CAs, getrennt von der Server-CA |
| **Enrollment-CA** (Zwischen-CA) | Secret im Cluster (`--enroll-ca-cert`/`--enroll-ca-key`) | 90 Tage, pathlen 0, nur `clientAuth`, Name-Constraints auf die Issuer; signiert Gerätezertifikate (30 Tage). Ohne sie bleibt Port 9443 zu. |
| **Geräteschlüssel** | iOS: Secure Enclave; Android: StrongBox, sonst TEE; je Issuer bzw. Einladung einer, nicht exportierbar. CLI: `device.key`, Datei 0600 | mTLS-Client-Schlüssel und DPoP-Schlüssel zugleich |
| **OIDC-Tokens** | iOS: Keychain (nur dieses Gerät); Android: verschlüsselte Datei, Schlüssel im Keystore, nicht im Backup. CLI: Speicherverzeichnis | Identität der Person; per DPoP an den Geräteschlüssel gebunden, wenn der Anmeldedienst es unterstützt (`dpop: required`) |
| **`push_key`** (nur mit Push) | Secret im Cluster; verlässt ihn nie | Wurzel der abgeleiteten Schlüssel für Relay und Geräte ([Push](#push)) |
| **Leseschlüssel** (Apple Watch, Wear OS) | Apple: Keychain der Uhr und Kopie in der Keychain des iPhones. Wear OS: verschlüsselte Datei der Uhr und des Handys, Schlüssel im Keystore. Der Relay rechnet ihn nach | liest nur den Stand eines Clusters für eine `device_id` ([Apple Watch](#apple-watch), [Wear OS](#wear-os)) |

Belege: [security-grpc.md](security-grpc.md#2-client-pki-root-ca-und-zwischen-ca),
[ADR-003](adr/003-device-enrollment.md), [app-ios.md](app-ios.md#sicherheitsmodell),
`internal/cli/store.go`, `apps/ios/KubePulseKit/Sources/KubePulseKit/DeviceKey.swift`.

**DPoP-Regeln** (`internal/auth/issuers.go`, `internal/auth/jwk.go`, [ADR-003](adr/003-device-enrollment.md#ergänzung-2026-12-07-dpop)):
Je Issuer `dpop: required` (Standard) oder `optional`. Bei `required` muss `cnf.jkt` beim
Enroll zum CSR-Schlüssel passen (sonst `PermissionDenied`) und an der Puls-API zum Schlüssel
im mTLS-Zertifikat (sonst `Unauthenticated`). Ein vorhandenes `cnf` muss auch bei `optional`
gültig sein. Der Agent prüft keine DPoP-Nachweis-JWTs; den Besitz des Schlüssels beweisen
CSR-Signatur bzw. mTLS. `optional` ist für Anmeldedienste ohne DPoP gedacht (Zitadel,
Keycloak < 26.4); dann warnt die App, und die CLI verlangt `--allow-unbound-token`.

**App-Seite** (`AgentConnection.swift`, `apps/ios/KubePulse/Support/Production.swift`,
[app-ios.md](app-ios.md#sicherheitsmodell)): Die Verbindung bricht ab, wenn nicht TLS 1.3
ausgehandelt wurde, bevor ein Token hinausgeht. Die Übersicht ist per Face ID bzw.
Gerätecode gesperrt (standardmäßig an).

**Restrisiko** ([ADR-003](adr/003-device-enrollment.md)): Wer den Cluster kompromittiert,
kann mit der Enrollment-CA Zertifikate ausstellen. Diese nützen nur zusammen mit einem
gültigen Token genau dieser Person; mit Einladungen genügt statt des Tokens ein geänderter Eintrag
in `invitations/status` ([ADR-005](adr/005-invitation-enrollment.md)).

### Kubernetes-RBAC des Agenten

Clusterweit (`deploy/helm/kube-pulse/templates/clusterrole.yaml`, vollständig):

| API-Gruppe | Ressourcen | Verben |
|---|---|---|
| `""` (core) | `pods`, `nodes` | `get`, `list`, `watch` |
| `apps` | `deployments`, `replicasets`, `statefulsets`, `daemonsets` | `list`, `watch` |
| `admissionregistration.k8s.io` | `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` | `list` |
| `apiregistration.k8s.io` | `apiservices` | `list` |
| `metrics.k8s.io` | `nodes` | `list` (nur mit `metrics.enabled`, Standard an) |
| `authorization.k8s.io` | `subjectaccessreviews` | `create` |

In einzelnen Namespaces (`role-certs.yaml`, `role-invite.yaml`):

| Namespace | Ressource | Verben |
|---|---|---|
| `default` | `endpointslices` | `list` |
| `kube-system` | nur die ConfigMap `extension-apiserver-authentication` | `get` |
| eigener | `revocations` (Gerätesperren) | `get`, `list`, `watch` |
| eigener, nur mit `invite.enabled` | `invitations` | `get`, `list`, `watch` |
| eigener, nur mit `invite.enabled` | `invitations/status` | `update` |

Webhooks, APIServices, EndpointSlices und die eine ConfigMap liest der Agent nur, um den Ablauf der
Kern-Zertifikate zu prüfen: CA-Bündel und die Adressen des API-Servers.

Das Recht auf `metrics.k8s.io` liefert nur Zahlen: den aktuellen CPU- und RAM-Verbrauch je
Node vom Metrics-Server, abgefragt über den API-Server (keine zusätzliche Netzwerkfreigabe).
Daraus und aus den Anforderungen der Pods rechnet der Agent je Node und für den ganzen
Cluster Kapazität, Reservierung, Verbrauch und belegte Pod-Plätze (`internal/pulse/resources.go`,
`metrics.go`); im Puls stehen höchstens 20 Nodes, die am stärksten ausgelasteten zuerst. Fehlt
der Metrics-Server oder das Recht, fehlt nur der Verbrauch; der Agent meldet das einmal im Log.
Für den ganzen Cluster nennt der Agent den Verbrauch nur, wenn alle bereiten Nodes Messwerte liefern.
Damit verlassen auch die Namen gesunder Nodes den Cluster (bisher nur die von Nodes mit Problemen).
Die Werte ändern die Ampel nicht.

Das Recht auf `apps` braucht der Agent, um hängende Rollouts zu erkennen (Deployment über der
Fortschrittsfrist, StatefulSet oder DaemonSet seit 10 Minuten ohne Fortschritt; `internal/pulse/rollouts.go`).
Er verwendet nur Status, Namen und Revisionen. Fehlt das Recht (älteres Chart),
fehlen nur die Rollouts; der Agent meldet das einmal im Log.

`create` auf `subjectaccessreviews` braucht der Agent, um bei jedem Aufruf die Rechte der
Person zu prüfen ([ADR-002](adr/002-grpc-security.md)); das ändert nichts im Cluster.
Keine Leases, keine Secrets, keine Schreibrechte auf Workloads; das einzige Schreibrecht ist `invitations/status`
([ADR-005](adr/005-invitation-enrollment.md)). Nutzer brauchen nur `get`
auf die virtuelle Ressource `pulses` in `kubepulse.io` (`deploy/examples/rbac.yaml`); das gibt
ihnen keine echten Leserechte im Cluster ([security-grpc.md](security-grpc.md#5-rbac)).

Das Chart setzt außerdem `runAsNonRoot`, `readOnlyRootFilesystem`, keine
Privilegien-Eskalation, alle Capabilities entfernt, Seccomp
(`deploy/helm/kube-pulse/templates/deployment.yaml`). Die NetworkPolicy ist standardmäßig an
(`networkPolicy.enabled`) und verlangt dann `networkPolicy.apiServerCIDRs`: Default-Deny,
eingehend nur 9090, dazu 9443, wenn eine Enrollment-CA gesetzt ist; ausgehend nur DNS und
API-Server, dazu je nach Einstellung die OIDC-Issuer (`idpCIDRs`), die Kubelets (`nodeCIDRs`, für deren Zertifikate) und
mit Push der Relay (`relayCIDRs`) (`deploy/helm/kube-pulse/templates/networkpolicy.yaml`,
[deploy.md](deploy.md)).

### Hochverfügbarkeit

Keine Leader Election ([ADR-001](adr/001-project-context.md#ha-design)): Jede Replika sammelt
selbst in ihren eigenen Store und bedient gRPC daraus. Der Agent tut nichts, was nur einmal
passieren darf, und braucht so keine Leases. Standard sind 2 Replikas mit PDB
`minAvailable: 1` ([deploy.md](deploy.md)). Abwägungen:

- Jede Replika listet Pods und Nodes selbst, also mehr Last auf dem API-Server.
- Hinter einem Service können aufeinanderfolgende Antworten von verschiedenen Replikas kommen;
  jede trägt ihren eigenen Zeitstempel.
- Verlauf und Anmelde-Limit je Person gelten je Replika. Die App führt die Verläufe mehrerer
  Replikas zusammen ([app-ios.md](app-ios.md#verlauf)).
- Jede Replika führt ihre eigene Rollout-Uhr. Nach dem Neustart einer Replika können die
  Replikas bis zu 10 Minuten uneins sein, ob ein StatefulSet oder DaemonSet hängt; für Pushes
  nimmt der Relay den schlechtesten Status aller Replikas.

### Grenzen und Limits

| Was | Wert | Beleg |
|---|---|---|
| Eingehende Nachricht | 4 KiB | `internal/server/server.go` `maxRecvMsgSize` |
| Antwort Puls-Port | 8 MiB (größte legitime Antwort `ListEvents`, ca. 5 MB im schlimmsten Fall; der Verlauf trägt deshalb weder Container noch Image) | `maxSendMsgSize` |
| Antwort Enroll-Port | 64 KiB | `enrollMaxSendMsgSize` |
| Header | 16 KiB | `maxHeaderListSize` |
| Verbindungen (je Port) | 1024 gesamt, 64 je Quell-IP bzw. IPv6-/64 (`--max-conns-per-ip`) | `maxConnections`, `internal/server/limit.go` |
| Streams je Verbindung (Puls-Port) | 16 | `maxConcurrentStreams` |
| Handshake | 5 s | `connectionTimeout` |
| Verbindungsdauer Puls-Port | 1 h (+5 min Übergang), Leerlauf 5 min, Keepalive frühestens alle 30 s | `Serve` |
| Verbindungsdauer Enroll-Port | 5 min (+30 s Übergang), Leerlauf 1 min, 4 Streams je Verbindung | `internal/server/enroll.go` |
| Stream | neu geprüft alle 5 min, höchstens 1 h | `internal/server/interceptors.go` |
| Fehlversuche | 10 je Gerätezertifikat pro Minute, dann `ResourceExhausted` | `internal/auth/authenticator.go` |
| Enroll | 30 je IP und Minute, 10 je Person und Stunde (je Replika) | `internal/enroll/service.go` |
| Puls-Inhalt | je 20 Nodes/Pods namentlich | `internal/pulse/pulse.go` |
| Verlauf | 200 Einträge, 7 Tage, nur im Speicher | `internal/pulse/events.go` |
| Node-Einstellungen ändern | 10 je Minute und Replika, dann `ResourceExhausted`; Bereiche 2 bis 60 min (Anlaufzeit), 5 bis 240 min (Wartungsfrist) | `internal/server/settings.go` |
| Einrichtungs-Link | 4096 Bytes | `internal/setuplink/setuplink.go` |
| Issuer | Discovery-Wiederholung frühestens nach 30 s, JWKS-Neuladen höchstens alle 30 s | `internal/auth/oidc.go`, `internal/auth/keyset.go` |

Die Limits je IP wirken nur, wenn der Agent die echte Client-IP sieht (`externalTrafficPolicy`,
siehe [security-grpc.md](security-grpc.md#grenzen) und [deploy.md](deploy.md)).

### Was das System bewusst nicht tut

- **Nichts schreiben:** keine Änderungen am Cluster, keine Schreibrechte außer
  `SubjectAccessReview` ([ADR-001](adr/001-project-context.md)); einzige Ausnahme, nur mit
  Einladungen: `update` auf `invitations/status` im eigenen Namespace
  ([ADR-005](adr/005-invitation-enrollment.md)).
- **Kein Klartext und kein Modus ohne Anmeldung**, auch nicht für Entwicklung; ohne
  Zertifikat, Client-CA und Issuer-Liste startet der Agent nicht (mit `--invites` darf die Issuer-Liste
  leer sein) ([ADR-002](adr/002-grpc-security.md)).
- **Kein unauthentifizierter Health-Endpunkt:** Liveness/Readiness sind TCP-Proben auf 9090 ([deploy.md](deploy.md)).
- **Keine zweite Schnittstelle** (kein REST/HTTP/Connect) ([ADR-004](adr/004-native-apps.md)).
- **Keine Leader Election, kein clusterweiter Zustand** ([ADR-001](adr/001-project-context.md)).
- **Kein dauerhafter Verlauf** im Agenten, nur im Speicher.
- **Sperre einzelner Gerätezertifikate:** `kubepulse device revoke <seriennummer>` sperrt ein
  Zertifikat, nicht die Person ([ADR-005](adr/005-invitation-enrollment.md)). Die Person selbst sperrt
  man über den IdP oder RBAC.
- **In den Apps noch nicht:** Den Live-Stand holen sie nur im Vordergrund; im Hintergrund gibt es
  Mitteilungen und Widgets über den Relay. Keine Eingabe von Hand, nur Einrichtungs-Link oder
  Einladung ([app-ios.md](app-ios.md#bekannte-grenzen)).
- **Geplant:** Informer-Cache auch für Pods (Nodes beobachtet schon ein Watch)
  gegen die Last mehrerer Replikas ([ADR-001](adr/001-project-context.md#ha-design)).
- **Keine Analyse, kein Tracking** in der App ([app-ios.md](app-ios.md#sicherheitsmodell)).

### Protokollstufe

Die Stufe zeigt, ob App und Agent zusammenpassen (Hintergrund: [Spec](superpowers/specs/2026-12-10-protocol-level-design.md)).
Die Konstanten `ProtocolLevel` und `MinAppLevel` stehen in `internal/version/version.go`.

- **Wann erhöhen:** `ProtocolLevel` bei jedem Bruch, den eine ältere App nicht versteht (Feld entfernt oder
  umgenutzt, Bedeutung geändert). `MinAppLevel` auf denselben Wert, wenn alte Apps den Agenten nicht mehr
  nutzen können; sonst darf sie niedriger bleiben. Neue, optionale Felder brauchen keine Erhöhung.
- **Wie es läuft:** gRPC-Metadatum `kp-protocol` der App (fehlt = 1, unlesbar = `INVALID_ARGUMENT`
  `bad_protocol`, zu klein = `FAILED_PRECONDITION` `app_too_old` mit Trailer `kp-min-app-level`),
  geprüft vor der Anmeldung auf Pulse- und Enrollment-Server. Im `Pulse` stehen `protocol_level` (16) und
  `min_app_level` (17).
- **CI-Sperre:** Job `proto-compat` (`scripts/proto-compat.sh`, lokal `make proto-compat`) lässt `buf breaking`
  (Regeln `WIRE_JSON`, `RPC_NO_DELETE`, `SERVICE_NO_DELETE`) gegen den Ziel-Branch (PR) bzw. den Stand vor dem Push laufen. Ein Bruch geht nur durch, wenn `ProtocolLevel`
  erhöht wurde und `MinAppLevel == ProtocolLevel` ist. Die PR-Beschreibung nennt den Bruch.
- **Bekannte Lücken:** `buf` sieht keine inhaltlichen Brüche (z. B. der Agent füllt ein Feld nicht mehr):
  dann Stufe von Hand erhöhen. Das Löschen einer ganzen, ungenutzten Nachricht meldet `buf` nicht (entfernte RPCs und Dienste schon).
  Die Signatur der `buf`-Prüfsummen-Datei (minisig) wird in CI nicht geprüft, nur SHA-256.
- **`buf` anheben:** neue Version wählen, die mindestens 14 Tage alt ist; in `scripts/install-buf.sh`
  `BUF_VERSION` und die SHA-256 der Binärdateien aus `sha256.txt` des Release eintragen. Vorher
  `sha256.txt` gegen `sha256.txt.minisig` mit dem öffentlichen minisign-Schlüssel von buf prüfen.

### Entscheidungen (ADRs)

- [ADR-001: Projektkontext, HA ohne Leader](adr/001-project-context.md)
- [ADR-002: gRPC-Absicherung, mTLS + OIDC + Bindung + RBAC](adr/002-grpc-security.md)
- [ADR-003: Geräte-Anmeldung über eine Zwischen-CA, DPoP](adr/003-device-enrollment.md)
- [ADR-004: Native Apps, gemeinsam nur Protobuf](adr/004-native-apps.md)
- [ADR-005: Anmeldung per Einladung, ein enges Schreibrecht](adr/005-invitation-enrollment.md)

Betrieb: [security-grpc.md](security-grpc.md), [deploy.md](deploy.md), [relay.md](relay.md); Apps: [app-ios.md](app-ios.md), [app-android.md](app-android.md).

---

## English

### Overview

- **Purpose.** Kube Pulse shows the state of Kubernetes clusters on the phone as a traffic light. It
  monitors; it is not a tool for making changes.
- **The agent is the source.** It runs in every cluster, only reads and computes the colour. Apps and
  CLI ask it directly; there is no central database and no kube-pulse account.
- **Every device proves who it is:** a certificate whose key lives in the device hardware, plus either
  a token from an OIDC provider or a redeemed invitation. The cluster's RBAC decides what a person
  may see.
- **The relay is optional.** It is only needed for push, widget colours in the background, sleep
  times, the CVE list, the Kubernetes release list and feedback. It knows no cluster names and cannot reach into the cluster.
- **One contract.** The interface is defined in Protobuf; iOS and Android are separate native apps.

| Fails | Effect |
|---|---|
| One agent replica | The other keeps answering; the history of the failed one is gone. |
| All replicas | The app shows grey, never green. With push, the relay reports "unreachable" after 20 min to devices that switched it on. |
| Identity provider | No new logins or refreshes; current tokens stay valid until they expire. Invited devices notice nothing. |
| Relay | No push, no new CVE or release list, widgets turn grey after an hour. The apps still show the live state. |

### Components

| Part | Responsibility | Code |
|---|---|---|
| **Agent** (Go) | Runs as a Deployment in the cluster it monitors, collects the pulse (pods, nodes) at a fixed interval, computes the traffic-light colour and serves two gRPC ports. | `cmd/agent/`, `internal/agent/agent.go`, `internal/pulse/`, `internal/server/`, `internal/auth/`, `internal/enroll/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events` and `setup-link` (setup link/QR code for the app). With the operator's kubeconfig: `invite` (invitations) and `device revoke` (block a certificate). | `cmd/kubepulse/`, `internal/cli/`, `internal/setuplink/`, `internal/invite/` |
| **iOS app "Kube Pulse"** (Swift/SwiftUI) | Traffic light for several clusters, history, sign-in, device key. UI-free logic lives in the Swift package `KubePulseKit`. | `apps/ios/KubePulseKit/Sources/KubePulseKit/`, `apps/ios/KubePulse/`, [app-ios.md](app-ios.md#english) |
| **iOS extensions** | Widgets for the home and lock screen; the Notification Service Extension fills cluster name and details into notifications. | `apps/ios/Widgets/`, `apps/ios/NotificationService/` |
| **Apple Watch** (from 1.6) | Watch app and watch face, part of the iOS app; shows colour and short faults, without access to the cluster ([Apple Watch](#apple-watch-1)). | `apps/ios/Watch/`, `apps/ios/WatchWidgets/`, `apps/ios/KubePulse/Support/Watch*.swift` |
| **Android app "Kube Pulse"** (Kotlin/Compose) | Same features as iOS, including widgets. UI-free logic lives in the `core` module, shared storage and traffic-light icons in the `shared` module. | `apps/android/core/`, `apps/android/shared/`, `apps/android/app/`, [app-android.md](app-android.md#english) |
| **Wear OS** (closed testing) | Watch app and watch face as a bundle of its own with the Android app's app ID; shows colour and short faults, without access to the cluster ([Wear OS](#wear-os-1)). | `apps/android/wear/`, `apps/android/core/…/core/watch/`, `apps/android/app/…/kubepulse/watch/`, [app-android.md](app-android.md#watch-wear-os) |
| **Identity provider** (external) | OIDC issuer such as Keycloak or Zitadel. Issues the tokens; kube-pulse does not run it. Not needed when only invitations are used. | [security-grpc.md](security-grpc.md), `deploy/examples/issuers.yaml` |
| **Contract** | Protobuf is the only interface: `PulseService` and `EnrollService`. Each app generates its client code from it. | `proto/kubepulse/v1/pulse.proto`, `proto/kubepulse/v1/enroll.proto`, [ADR-004](adr/004-native-apps.md) |
| **Helm chart** | Deployment, Service, NetworkPolicy, PDB, ClusterRole, Roles and two CRDs (`invitations`, `revocations`). Never creates keys. | `deploy/helm/kube-pulse/`, [deploy.md](deploy.md) |
| **Relay** (Go, optional) | Small separate service outside the clusters: forwards push notifications through APNs and FCM, gives widgets the light's colour, keeps sleep times and sealed cluster settings, serves the CVE list and the Kubernetes release list and accepts feedback (SQLite). Never needed for monitoring, sign-in or history; without internet all of that works without it. | `cmd/relay/`, `internal/relay/`, `deploy/relay/`, [relay.md](relay.md#english) |
| **Website** | Static pages of kube-pulse.app (introduction, help, privacy). Not part of operation. | `site/`, [site/README.md](../site/README.md) |

Rules Go and the apps must interpret identically have shared test vectors instead of shared
code: `testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json` ([ADR-004](adr/004-native-apps.md)).

### Traffic light

The agent computes the colour, one rule for app and CLI (`internal/pulse/pulse.go`):

- **Red:** the cluster has no nodes, or at least one node is not ready and neither "joining" nor "in maintenance" (see [Nodes come and go](#nodes-come-and-go)).
- **Yellow:** otherwise, if at least one pod is crashing, has not been able to start for
  five minutes, or a rollout is stuck (definition in [app-ios.md](app-ios.md#english)).
- **Green:** otherwise.

Each pulse names at most 20 not-ready nodes, 20 crashing pods, 20 stuck pods and 20 node
notices, plus the full counts (`MaxListed` in `internal/pulse/pulse.go`).

**Details per problem pod.** For a crashing pod the agent names reason (e.g. `OOMKilled`),
exit code, container and image of the first crashing container; for a stuck pod the reason
(`Unschedulable` or the container's waiting reason, e.g. `ImagePullBackOff`), container,
image and since when. Nothing else leaves the cluster: no environment variables, commands,
labels, annotations or logs, and never a container's free-text termination message, where
applications tend to write secrets. Image names can be switched off (`podDetails.images:
false` in the chart, `--hide-images`, `KUBE_PULSE_HIDE_IMAGES`). The history carries names and
reason only.

**Node notices.** Nodes under memory, disk or PID pressure and cordoned nodes are listed as
notices. They never change the colour.

#### Nodes come and go

A cluster with an autoscaler or node-pool upgrades loses and gains nodes all the time, so the
agent tells planned from unplanned (`internal/pulse/nodes.go`, design
[2026-12-19-node-lifecycle-design.md](superpowers/specs/2026-12-19-node-lifecycle-design.md)):

- **Observed through a watch.** A node informer (the `get/list/watch` right on `nodes` already
  exists, no new RBAC) feeds a `NodeTracker`. It remembers each node's last seen state; on
  deletion that state counts. Whatever happens between two 30-second rounds is not lost. Before
  the first full sync the tracker says nothing.
- **Planned** (no notice, no colour, only a log entry "removed (autoscaler)" or "removed
  (maintenance)"): last state with the taint `ToBeDeletedByClusterAutoscaler`,
  `karpenter.sh/disrupted` or `karpenter.sh/disruption`, or `spec.unschedulable: true`.
  `DeletionCandidateOfClusterAutoscaler` alone does not count.
- **Unplanned** (everything else, including a node deleted by hand without cordoning first): a
  `lost` log entry and a notice of kind `node` (level `lost`) on the shared notice path: the
  same tag from both replicas yields one notification, open for 24 hours, then silently
  withdrawn. No "resolved", not even when a replacement node arrives. The light is untouched. A
  new node is a `joined` log entry. `ListEvents` returns node entries only when the app sets `include_node_events`; older apps see the history as before, without empty colour changes.
- **Light.** A node that is not ready does not turn red while it is *joining* (younger than the
  join grace, default 10 min) or *in maintenance* (cordoned or autoscaler-tainted, not ready for
  less than the maintenance grace, default 30 min, counted from the start of the outage).
  The agent remembers the cordon until the node is ready again, because Talos lifts it seconds
  earlier during an upgrade. This memory lives in the process, an agent restart loses it.
  After that it counts as before. `NotReadyNode.state` and `Pulse.nodes_joining`/
  `nodes_maintenance` carry this to the apps; `NodesReady/NodesTotal` is unchanged.
- **Platform update.** When nodes are restarted or replaced one after the other, the agent
  reports this as `Pulse.platform_update` (start, done, total) next to the light; it never
  changes the colour (`internal/pulse/update.go`, design
  [2026-12-22-platform-update-design.md](superpowers/specs/2026-12-22-platform-update-design.md)).
  - *Start.* A cordoned node that stops being ready or vanishes is only noted. It becomes an
    update when that node or its replacement has a different version (OS image, kernel, kubelet,
    container runtime) or when a second node follows. It counts from the outage of the first
    node, for a replacement from its cordon or from a replacement node created up to 15 min
    earlier. Of an older cordon at most the maintenance grace before the node vanished counts.
    Nodes removed by the autoscaler do not count.
  - *Done* is a node that is ready and not cordoned and became ready or was added since the start.
    It is counted from the node list in every round.
  - *End:* all nodes are done and removed ones replaced, or there was no planned change for 15 min. The 15 min pause while
    a node is down as planned or being drained, per node at most for the maintenance grace. Per
    cordon only the first outage counts, so a broken node that stays cordoned neither starts an
    update nor keeps one going.
  - *Agent restart.* Draining moves the agent as well. It then derives the update once from the
    times at which the nodes last became ready.
- **Settings per cluster.** The app sets the join grace (2 to 60 min) and the maintenance
  grace (5 to 240 min) (RPCs `GetClusterSettings`/`SetClusterSettings`,
  `internal/server/settings.go`). Only a device with an OIDC certificate may change them;
  invitation devices only see the values (`editable = false`, `PermissionDenied`). Because the
  agent does not write into the cluster, the value lives at the relay: sealed with AES-GCM
  under its own key derived from `push_key` (HKDF-SHA256, info `kube-pulse/v1/settings`; neither the relay nor devices can derive it), version inside the blob, `PUT`/`GET /v1/clusters/{c}/settings`
  ([relay.md](relay.md#english)). Each replica fetches it at start and with every report; before the first round the agent waits up to 3 s for that fetch, so a node in a long maintenance does not turn red briefly after a restart.
  Without a relay (push off) it only holds in the memory of the replica that was asked, until
  restart.

**Limits.**

- The tracker's memory lives in the process. What vanishes during an agent restart is not
  reported. If the agent runs on the lost host, the second replica reports; with a single
  replica this case can be lost.
- The events are in the history (`ListEvents`) of the iOS and Android apps and in the CLI.
- Node entries take at most 100 of the 200 history slots, so a pool rotation does not push
  out the history of colour changes.
- If both replicas fetch the settings in the same second, the `GET` request carries the same
  signature; the relay accepts each signature once, one replica gets `replayed` and asks
  once more right away with a new timestamp. If that fails too, it catches up at its next report.
- Changing the settings is limited to **10 per minute** per replica (`ResourceExhausted`);
  storing at the relay has its own quota (60 per cluster and hour).
- A node that is created and deleted before the watch sees it stays invisible.
- A platform update only shows once the first node is back with a new version, without a new
  version only at the second node; until then a yellow notification is possible. Two nodes
  restarted as planned shortly after each other look like an update even without a new version.
- If only some of the nodes are updated, the update ends after 15 quiet minutes without all being
  done. Karpenter replaces nodes with the same taint it uses for removal; that does not count.
- After an agent restart an update can be missing until the next planned node, e.g. when nodes are
  replaced. Conversely the agent may take two unplanned restarts shortly before for an update, or
  a single one next to a permanently cordoned node. This never hides red.

**Five-minute grace.** It counts from the latest of creation, scheduling, the end of the init
phase and the last termination of the affected container, so a long init container never
makes a pod stuck. An image pull or volume attach that takes longer than five minutes turns
the light yellow until the container runs. The app adds **grey** for "no fresh data": a pulse
is stale when it was received more than 2 × interval + 10 s ago
(`apps/ios/KubePulseKit/Sources/KubePulseKit/Light.swift`). Without fresh data the app never shows green.

### Data flows

**Collection.** On every tick (`--pulse-interval`, default 30 s) the agent lists all pods and
nodes through the Kubernetes API (`internal/agent/agent.go` `pulseLoop`, `internal/pulse/pulse.go`
`Collect`) and stores the result in its process-local store (`internal/pulse/store.go`).

**GetPulse / WatchPulse** (port 9090). `GetPulse` returns the latest pulse, `Unavailable` before
the first one. `WatchPulse` sends the latest pulse right away and then once per interval
(`internal/server/server.go`). Every pulse carries `interval_seconds` so the client can compute
staleness (`proto/kubepulse/v1/pulse.proto`). It also names the agent's
build version (`agent_version`, set from the Git tag via `-ldflags` at image build, `dev` locally). The app only watches in the foreground ([app-ios.md](app-ios.md#english)).

**CVE findings.** The agent matches the Kubernetes versions (API server, kubelets) against the
relay's CVE list and puts the result in the pulse (`cve`, field 24: `CveState`, list time,
`Vulnerability` findings). Withdrawn findings are not sent to the app; texts are sanitised and
shortened, links only with `https`. It never changes the light. If `cve` is unset or the state
is unspecified the agent is too old (`internal/server/server.go` `cveToProto`).

**Versions.** The pulse tells what runs in the cluster (`cluster_info`, field 31: `ClusterInfo`): the API server's version
(read through `/version` at most every 10 min, without a permission of its own), kubelet versions and operating systems of the
nodes with their number (at most 10 each, most nodes first, plus the full number). With push the agent fetches the list of
Kubernetes releases from the relay every 6 hours ([relay.md](relay.md#kubernetes-releases)) and adds a newer patch and the end of
support. The relay does not learn the cluster's version. For versions of a provider (`managed`, e.g. GKE) the patch hint is
left out. The light never changes. Code: `internal/agent/releases.go`, `internal/k8srelease/`.
60 and 14 days before the end of support and after the last day, each from 08:00 UTC, the agent reports a notice of kind
`support` (`internal/push/support.go`). The point in time is only in the tag and the encrypted short text, not in the level,
because it would give the minor version away ([relay.md](relay.md)). Provider versions get no notice. Without a list, or for a
version the list does not have, the agent makes no statement. Gardener cannot be told from the version and counts like the
Kubernetes project.

**Stuck rollouts.** A Deployment, StatefulSet or DaemonSet whose rollout does not finish is in
the pulse (`stuck_rollouts`, field 26: at most 20, longest stuck first; `rollouts_stuck`,
field 27: full number). Each entry has the kind (`Deployment`, `StatefulSet`, `DaemonSet`),
the reason (`crashing`, `not_ready`, `deadline`), ready, new and desired pods, restarts of the
new pods and since when. The apps show unknown values as they are. A stuck rollout turns the
light yellow. A crashing pod of a stuck rollout names it in `CrashingPod.rollout` (field 9) and
still counts in `pods_crashing`. The server sanitises and shortens the texts and clamps the
numbers to ≥ 0 (`internal/server/server.go` `rolloutsToProto`). The history (`ListEvents`)
carries no rollouts.

**Core certificates.** At start and then about every 6 hours the agent reads the cluster's certificates (`internal/agent/certs.go`,
`internal/certs/sources.go`): API server and kubelets through a TLS handshake, plus CA bundles from the Kubernetes API, never Secrets. It puts them in the pulse
(`certs`, field 25: `CertCheck`). Each `Certificate` has its places (`CertSource` with kind and
name, at most 10, the first is the main location), subject, expiry, fingerprint (SHA-256, hex)
and read time. `CertCheck` has the time of the last full check, at most 50 certificates (soonest
to expire first), the full number, the kubelet state (`KubeletCertState`) and the number of
kubelets not reached. If `certs` is unset the agent is too old or nothing was checked yet. It
never changes the light. Node names and withdrawn entries stay in the agent
(`internal/server/server.go` `certsToProto`). The CLI shows certificates from 30 days before
expiry.

**ListEvents** (port 9090). Returns this replica's colour-change history, newest first,
optionally from `since`, plus `recording_since`. The history is in memory only, at most 200
entries and 7 days (`MaxEvents`, `MaxEventAge` in `internal/pulse/events.go`); it starts empty
after a restart. Protected like `GetPulse` ([security-grpc.md](security-grpc.md#verlauf-listevents)).

**Sign-in with DPoP.** App and CLI use the OIDC authorization code flow with PKCE (S256) and send
`dpop_jkt`; code exchange and refresh carry a DPoP proof signed with the device key (RFC 9449).
If the identity provider supports DPoP, the token is thereby bound to that key (`cnf.jkt`). App:
`ASWebAuthenticationSession`, redirect `io.github.marcobockelbrink.kubepulse:/oauth/callback`
(`OIDC.swift`, `DPoP.swift`); CLI: system browser and a loopback listener on `127.0.0.1`
(`internal/cli/login.go`, `internal/cli/dpop.go`). The agent verifies the token itself with
go-oidc (signature, issuer, audience, expiry, `nbf`; `internal/auth/oidc.go`), not via
TokenReview ([ADR-002](adr/002-grpc-security.md)).

**Device enrollment (port 9443).** The device creates an EC P-256 key and sends a CSR with its
token to `EnrollDevice` (`proto/kubepulse/v1/enroll.proto`). This port uses server TLS only. The
agent checks, in this order (`internal/enroll/service.go`):

1. per-IP limit (default 30 per minute, `--enroll-rate-per-ip`),
2. valid token,
3. fresh login: `auth_time` at most 5 minutes old (`internal/auth/fresh.go`),
4. optional MFA (`enrollAcr` per issuer),
5. DPoP: `cnf.jkt` equals the thumbprint of the CSR key (with `required`; with `optional` only if a `cnf` is present; `internal/auth/jwk.go` `CheckDPoP`),
6. RBAC `get` on `kubepulse.io/pulses`,
7. per-person limit: 10 per hour (per replica).

The enrollment CA then signs a device certificate: 30 days, `clientAuth` only, identity taken
only from the token, everything else in the CSR ignored (`internal/enroll/signer.go`). Every
issuance is audit-logged.

**Device enrollment by invitation (port 9443), without an identity provider.** Only with `invite.enabled`
([ADR-005](adr/005-invitation-enrollment.md)). `kubepulse invite` uses the operator's kubeconfig to create an
`invitations.kubepulse.io` object; it holds only the SHA-256 of the code, the code itself is in the link. The link works
once, for 15 minutes by default and 24 hours at most. `RedeemInvitation` checks limit, expiry, code and RBAC for
`invite:<person>`, writes the fingerprint to `invitations/status` and only then hands out the certificate
(`internal/enroll/redeem.go`, `internal/invite/`). With less than 20 days left the app renews it through
`RenewDevice` (port 9090, `internal/server/renew.go`); the old one stays valid until the new one is first used. When the entry is deleted
(`kubepulse invite revoke`), open streams end and every further call is refused.

**Pulse call (port 9090).** Every call from an OIDC device must pass these checks (`internal/server/tls.go`,
`internal/server/interceptors.go`, `internal/auth/authenticator.go`):

1. mTLS with TLS 1.3 and a device certificate chaining device → enrollment CA → root,
2. valid OIDC token,
3. binding: the person in the certificate (`kubepulse://<issuer>/<sub>`) is the person in the token,
4. DPoP: `cnf.jkt` equals the thumbprint of the client-certificate key (with `required`; with `optional` only if a `cnf` is present),
5. RBAC via `SubjectAccessReview`: `get` on `pulses.kubepulse.io` (`internal/auth/rbac.go`).

Invited devices call without a token. Instead of 2 to 4 the agent checks that the device's entry exists and names exactly
this certificate; a call with an invitation certificate and a token is refused. Blocked certificates
(`revocations.kubepulse.io`, `kubepulse device revoke`) are refused for both kinds.

Open streams are re-checked every 5 minutes and end when the token expires, after 1 hour at
most ([security-grpc.md](security-grpc.md)).

**Setup link.** `kubepulse setup-link` builds
`kubepulse://add?v=1&name=&addr=&enroll=&issuer=&client=&ca=` (`internal/setuplink/setuplink.go`).
It holds the name, pulse and enroll addresses, issuer, client ID and the public server CA, no
secrets; at most 4096 bytes. Before saving anything the app shows all values and the SHA-256
fingerprint of the server CA ([app-ios.md](app-ios.md#english)).

### Push

Optional and off by default in the chart (`push.enabled: false`); without push the agent
opens no outbound connection ([deploy/helm/kube-pulse/README.md](../deploy/helm/kube-pulse/README.md#push)).

```text
Agent ──(1) status report──▶ Relay ──(3) push──▶ APNs ──▶ iPhone, iPad
                               │                 FCM ───▶ Android
                               ▲
App ──(2) subscription─────────┘
App ──GetPushConfig (gRPC, mTLS)──▶ Agent
```

- **Keys.** The operator creates a Secret with `push_key` (32 bytes) in the cluster. Agent
  and app derive `report_key`, `subscribe_key` and `detail_key` from it with HKDF;
  `cluster_id` = first 16 bytes of SHA-256(`report_key` ‖ `subscribe_key`)
  (`internal/pushproto`). Through `GetPushConfig` the app only gets `relay_url`,
  `cluster_id`, `subscribe_key` and `detail_key` – never `push_key` or `report_key`.
- **(1) Status report.** On every color change and when a platform update begins or ends (`updating`, never on red)
  right away, otherwise every 15 min, the agent
  reports `green|yellow|red`, a replica tag (hash of the pod name) and optional details
  encrypted with `detail_key` (AES-256-GCM: number of nodes not ready, crashing pods, at most
  three names; on yellow stuck rollouts first, on red nodes and pods first). Signed with `report_key`. On first contact it also sends `report_key` and
  `subscribe_key`; the relay checks that they yield the `cluster_id`.
- **Holding back yellow.** If the light is yellow during a platform update, the agent keeps
  reporting green without details if the relay last acknowledged green or nothing yet; after the
  update yellow goes out with the next round. If the last report the relay acknowledged was yellow
  or red, it reports yellow. After that green only counts again once the relay has acknowledged it
  continuously for 6 min, which is how long the relay may wait with "green again" (2 min of
  green, 5 min since the last push). If the answer
  to yellow or red gets lost (502/504 included), the report counts as possibly delivered. A yellow first report waits
  at most 2 min for the node watch. Red always goes out right away. If the agent has moved and the
  cluster was yellow before, "green again" can still arrive while pods hang.
- **(2) Subscription.** Per cluster the app registers the device's push token, a random
  `device_id` and the switches (red/yellow/green/details), signed with `subscribe_key`.
- **(3) Decision and push.** The relay takes the worst status of all replicas from the last
  20 min; red/yellow right away, "green again" after 2 min of continuous green, at most one
  push per device and cluster every 5 min. The payload carries `cluster_id`, the status and –
  if enabled – the encrypted details blob. Cluster name and details are only filled in on the
  device: on iOS by the Notification Service Extension, on Android by the app itself.
- **Widgets.** The relay returns the light's colour to subscribed devices (worst replica of the last
  20 min, in memory only). It learns nothing new from this.
- **Notices.** New vulnerabilities, expiring certificates, nodes lost without a plan and the approaching end of support for
  the Kubernetes version go out the same way as notifications of their own, without changing the light
  (`internal/push/notices.go`, `internal/push/support.go`).
- **What the relay sees:** `cluster_id`, `report_key`, `subscribe_key`, status, whether an update is running, replica tag,
  timestamps, push tokens, `device_id`, switches and request IP addresses (memory only, for
  limits). **Not:** cluster names, addresses, pod or node names (encrypted only), `push_key`,
  `detail_key`, people or sign-in tokens.
- Anyone who knows `subscribe_key` (every person allowed to call `GetPushConfig`) can add and
  remove devices but cannot fake a status; that needs `report_key`, which never leaves the
  cluster.

Endpoints, limits and operation: [relay.md](relay.md#push-1).

### Apple Watch

Status: part of the iPhone app from 1.6. Checked on a real watch through TestFlight (25 Dec 2026): transfer from the iPhone, loading
when opened, "Show on iPhone" and the symbol on the watch face. Open: Handoff, the number on the watch face when there is a problem,
and how often it really reloads.

- **Colour from the relay.** Watch app and watch face read `GET /v1/clusters/{cluster_id}/state/{device_id}` themselves, signed with the
  read key `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`, also without the iPhone nearby. The
  widget rules apply; without push only the iPhone's last reading counts.
- **Names and fault texts from the iPhone** (WatchConnectivity, application context): per selected cluster the name, last colour with time, short
  faults, update progress and the read access (relay address, `cluster_id`, `device_id`, read key). Never included:
  `subscribe_key`, `detail_key`, certificates, tokens. The iPhone only sends while its app is running.
- **Storage.** Watch: payload and relay answers in its keychain (this device only), shared by app and watch face. iPhone: what was
  last sent, in the keychain, while the watch app is installed. Once the watch confirms, the iPhone empties the transfer;
  copies held by the system are possible.
- **Show on iPhone:** the watch only sends the cluster's local ID; the iPhone posts a notification, a tap opens the page behind the
  app lock. Handoff carries the same ID and nothing else.
- **The read key cannot be revoked on its own.** It is valid until the agent gets a new `push_key`; then all devices register
  again ([relay.md](relay.md#push-1), [deploy.md](deploy.md)).
- **Limits.** At most 5 faults per cluster, 80 characters per text, visible for 1 h at most; grey after 1 h without a fresh state. One request per
  cluster and minute, 1 h pause after a `401`. The watch face asks for a reload every 20 min, watchOS decides. No push subscription of its
  own and no choice of notification kinds for the watch.

### Wear OS

Status: built and checked on the emulator only, without a paired phone; in closed testing. The test on a real watch is outstanding; the transfer
between two devices, "Show on phone" and the watch face on a real watch are unverified. Details:
[app-android.md](app-android.md#watch-wear-os).

- **Same rules as on Apple Watch.** Colour from the relay with the read key, names and fault texts from the phone, the same limits
  (at most 5 faults per cluster, 80 characters per text, visible for 1 h at most, grey after that; one request per cluster and minute, 1 h
  pause after a `401`). The logic lives in `apps/android/core/…/core/watch/`, modelled on `apps/ios/Watch`.
- **A bundle of its own, the same app.** The watch app (`apps/android/wear`) has the phone app's app ID and signature, otherwise Play
  services deliver nothing between the two. It has no Firebase, no push subscription of its own and only the `INTERNET` permission.
- **Names and fault texts from the phone** (Data Layer of Play services): per selected cluster the name, last colour with time, short faults,
  update progress and the read access (relay address, `cluster_id`, `device_id`, read key). Never included: `subscribe_key`, `detail_key`,
  certificates, tokens. While the phone app sleeps, it sends the current state after every status notification (red, yellow, green,
  unreachable, did not wake up, reachable again); for red, yellow and green with the relay's fresh colour, fault texts only with
  "Include details". After every packet the watch also
  asks the relay itself.
- **Transfer path.** Bluetooth; without a Bluetooth connection through Google's servers, end-to-end encrypted according to Google
  ([Data Layer](https://developer.android.com/training/wearables/data/overview)). Play services keep a copy of the packet until every
  watch with our watch app has confirmed it; then the phone deletes it there.
- **Storage.** Watch: packet and relay answers in an encrypted file (key in the Keystore, not in backups), shared by app and watch face.
  Phone: what was last sent, in an encrypted file, while a watch app is present.
- **Watch face.** The symbol of the worst state and the number of clusters with a problem, never names, never demo examples. The system
  reloads it about every 20 min and when the app asks; Wear OS decides. In the app's always-on display (Wear OS 6 and later) names and
  fault texts are hidden and an old status turns grey; Wear OS 3 to 5 first show a blurred picture of the app there.
- **Show on phone:** the watch only sends the cluster's local ID as the link `kubepulse://cluster/<uuid>`; the phone opens the page of a
  known cluster behind the app lock.
- **Unlike on Apple Watch:** notification kinds can be deselected for the watch (page "Watch" on the phone).
- **The read key cannot be revoked on its own**, as on Apple Watch ([relay.md](relay.md#push-1), [deploy.md](deploy.md)).

### Trust boundaries and keys

| Key / CA | Where | Purpose |
|---|---|---|
| **Server CA** | with the operator; the cluster only holds the server certificate (secret `kube-pulse-tls`) | TLS on both ports. The app trusts only the server CA from the setup link (pinning). |
| **Client root CA** | key offline; the cluster only holds `ca.crt` (`--client-ca`) | signs intermediate CAs only, separate from the server CA |
| **Enrollment CA** (intermediate) | secret in the cluster (`--enroll-ca-cert`/`--enroll-ca-key`) | 90 days, pathlen 0, `clientAuth` only, name constraints on the issuers; signs device certificates (30 days). Without it port 9443 stays closed. |
| **Device key** | iOS: Secure Enclave; Android: StrongBox, else TEE; one per issuer or invitation, non-exportable. CLI: `device.key`, file mode 0600 | both the mTLS client key and the DPoP key |
| **OIDC tokens** | iOS: Keychain (this device only); Android: encrypted file, key in the Keystore, excluded from backup. CLI: its store directory | the person's identity; DPoP-bound to the device key if the identity provider supports it (`dpop: required`) |
| **`push_key`** (only with push) | secret in the cluster; never leaves it | root of the keys derived for relay and devices ([Push](#push-1)) |
| **Read key** (Apple Watch, Wear OS) | Apple: the watch's keychain and a copy in the iPhone's keychain. Wear OS: an encrypted file on the watch and on the phone, key in the Keystore. The relay recomputes it | only reads one cluster's state for one `device_id` ([Apple Watch](#apple-watch-1), [Wear OS](#wear-os-1)) |

Sources: [security-grpc.md](security-grpc.md#2-client-pki-root-ca-und-zwischen-ca),
[ADR-003](adr/003-device-enrollment.md), [app-ios.md](app-ios.md#english),
`internal/cli/store.go`, `apps/ios/KubePulseKit/Sources/KubePulseKit/DeviceKey.swift`.

**DPoP rules** (`internal/auth/issuers.go`, `internal/auth/jwk.go`, [ADR-003](adr/003-device-enrollment.md#english)):
per issuer `dpop: required` (default) or `optional`. With `required`, `cnf.jkt` must match the CSR
key at enrollment (else `PermissionDenied`) and the mTLS certificate key on the pulse API (else
`Unauthenticated`). Any `cnf` present must be valid, also with `optional`. The agent does not
verify DPoP proof JWTs; possession of the key is proven by the CSR signature or mTLS. `optional`
is meant for identity providers without DPoP (Zitadel, Keycloak < 26.4); the app then warns and
the CLI requires `--allow-unbound-token`.

**App side** (`AgentConnection.swift`, `apps/ios/KubePulse/Support/Production.swift`,
[app-ios.md](app-ios.md#english)): the connection is aborted unless TLS 1.3 was negotiated, before
any token is sent. The overview is locked behind Face ID or the device passcode (on by default).

**Residual risk** ([ADR-003](adr/003-device-enrollment.md)): whoever compromises the cluster can
issue certificates with the enrollment CA. They are only useful together with a valid token of
exactly that person; with invitations a changed entry in `invitations/status` takes the place of the
token ([ADR-005](adr/005-invitation-enrollment.md)).

### Kubernetes RBAC of the agent

Cluster-wide (`deploy/helm/kube-pulse/templates/clusterrole.yaml`, complete):

| API group | Resources | Verbs |
|---|---|---|
| `""` (core) | `pods`, `nodes` | `get`, `list`, `watch` |
| `apps` | `deployments`, `replicasets`, `statefulsets`, `daemonsets` | `list`, `watch` |
| `admissionregistration.k8s.io` | `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` | `list` |
| `apiregistration.k8s.io` | `apiservices` | `list` |
| `metrics.k8s.io` | `nodes` | `list` (only with `metrics.enabled`, on by default) |
| `authorization.k8s.io` | `subjectaccessreviews` | `create` |

In single namespaces (`role-certs.yaml`, `role-invite.yaml`):

| Namespace | Resource | Verbs |
|---|---|---|
| `default` | `endpointslices` | `list` |
| `kube-system` | only the ConfigMap `extension-apiserver-authentication` | `get` |
| its own | `revocations` (device blocks) | `get`, `list`, `watch` |
| its own, only with `invite.enabled` | `invitations` | `get`, `list`, `watch` |
| its own, only with `invite.enabled` | `invitations/status` | `update` |

The agent reads webhooks, APIServices, EndpointSlices and that one ConfigMap only to check when the core
certificates expire: CA bundles and the addresses of the API server.

The permission on `metrics.k8s.io` yields numbers only: the current CPU and memory usage per
node from the metrics server, requested through the API server (no additional network access).
From this and from the pods' requests the agent computes capacity, requests, usage and used pod
slots per node and for the whole cluster (`internal/pulse/resources.go`, `metrics.go`); a pulse
carries at most 20 nodes, most loaded first. Without a metrics server or without the permission
only the usage is missing; the agent logs that once. The agent reports cluster-wide usage only when every ready node delivers metrics. The names of
healthy nodes now leave the cluster too (before, only those of nodes with problems). The figures
never change the light.

The agent needs the permission on `apps` to detect stuck rollouts (a Deployment past its
progress deadline, a StatefulSet or DaemonSet without progress for 10 minutes; `internal/pulse/rollouts.go`).
It uses only status, names and revisions. Without the permission (older chart) only the rollouts
are missing; the agent logs that once.

The agent needs `create` on `subjectaccessreviews` to check the caller's permissions on every
call ([ADR-002](adr/002-grpc-security.md)); it changes nothing in the cluster. No leases, no
secrets, no write access to workloads; the only write right is `invitations/status` ([ADR-005](adr/005-invitation-enrollment.md)). Users only need `get` on the virtual resource `pulses` in
`kubepulse.io` (`deploy/examples/rbac.yaml`), which grants no real read access to the cluster
([security-grpc.md](security-grpc.md#5-rbac)).

The chart also sets `runAsNonRoot`, `readOnlyRootFilesystem`, no privilege escalation, all
capabilities dropped and a seccomp profile (`deploy/helm/kube-pulse/templates/deployment.yaml`).
The NetworkPolicy is on by default (`networkPolicy.enabled`) and then requires
`networkPolicy.apiServerCIDRs`: default deny, inbound only 9090, plus 9443 only when an
enrollment CA is set; outbound only DNS and the API server, plus, depending on the settings, the OIDC
issuers (`idpCIDRs`), the kubelets (`nodeCIDRs`, for their certificates) and with push the relay (`relayCIDRs`)
(`deploy/helm/kube-pulse/templates/networkpolicy.yaml`, [deploy.md](deploy.md)).

### High availability

No leader election ([ADR-001](adr/001-project-context.md#ha-design)): every replica collects into
its own store and serves gRPC from it. The agent does nothing that must happen exactly once, so it
needs no leases. The default is 2 replicas with a PDB `minAvailable: 1` ([deploy.md](deploy.md)).
Trade-offs:

- Every replica lists pods and nodes itself, so the API server sees more load.
- Behind a Service, consecutive answers may come from different replicas; each carries its own timestamp.
- History and the per-person enrollment limit are per replica. The app merges the histories of
  several replicas ([app-ios.md](app-ios.md#english)).
- Every replica keeps its own rollout clock. After a replica restart the replicas may disagree
  for up to 10 minutes about whether a StatefulSet or DaemonSet is stuck; for pushes the relay
  uses the worst status of all replicas.

### Limits

| What | Value | Source |
|---|---|---|
| Incoming message | 4 KiB | `internal/server/server.go` `maxRecvMsgSize` |
| Response, pulse port | 8 MiB (largest legitimate response `ListEvents`, about 5 MB worst case; the history therefore carries neither container nor image) | `maxSendMsgSize` |
| Response, enroll port | 64 KiB | `enrollMaxSendMsgSize` |
| Headers | 16 KiB | `maxHeaderListSize` |
| Connections (each port) | 1024 in total, 64 per source IP or IPv6 /64 (`--max-conns-per-ip`) | `maxConnections`, `internal/server/limit.go` |
| Streams per connection (pulse port) | 16 | `maxConcurrentStreams` |
| Handshake | 5 s | `connectionTimeout` |
| Connection lifetime, pulse port | 1 h (+5 min grace), idle 5 min, keepalive at most every 30 s | `Serve` |
| Connection lifetime, enroll port | 5 min (+30 s grace), idle 1 min, 4 streams per connection | `internal/server/enroll.go` |
| Stream | re-checked every 5 min, 1 h at most | `internal/server/interceptors.go` |
| Failed attempts | 10 per device certificate per minute, then `ResourceExhausted` | `internal/auth/authenticator.go` |
| Enrollment | 30 per IP and minute, 10 per person and hour (per replica) | `internal/enroll/service.go` |
| Pulse content | 20 named nodes/pods each | `internal/pulse/pulse.go` |
| History | 200 entries, 7 days, memory only | `internal/pulse/events.go` |
| Changing node settings | 10 per minute and replica, then `ResourceExhausted`; ranges 2 to 60 min (join grace), 5 to 240 min (maintenance grace) | `internal/server/settings.go` |
| Setup link | 4096 bytes | `internal/setuplink/setuplink.go` |
| Issuers | discovery retry at most every 30 s, JWKS reload at most every 30 s | `internal/auth/oidc.go`, `internal/auth/keyset.go` |

Per-IP limits only work if the agent sees the real client IP (`externalTrafficPolicy`, see
[security-grpc.md](security-grpc.md#grenzen) and [deploy.md](deploy.md)).

### What the system deliberately does not do

- **No writes:** no changes to the cluster, no write permissions except `SubjectAccessReview`
  ([ADR-001](adr/001-project-context.md)); the one exception, only with invitations: `update` on
  `invitations/status` in its own namespace ([ADR-005](adr/005-invitation-enrollment.md)).
- **No plaintext and no unauthenticated mode**, not even for development; without certificate,
  client CA and issuer list the agent does not start (with `--invites` the issuer list may be empty)
  ([ADR-002](adr/002-grpc-security.md)).
- **No unauthenticated health endpoint:** liveness/readiness are TCP probes on 9090 ([deploy.md](deploy.md)).
- **No second API** (no REST/HTTP/Connect) ([ADR-004](adr/004-native-apps.md)).
- **No leader election, no cluster-wide state** ([ADR-001](adr/001-project-context.md)).
- **No persistent history** in the agent, memory only.
- **Block list for single device certificates:** `kubepulse device revoke <serial>` blocks one
  certificate, not the person ([ADR-005](adr/005-invitation-enrollment.md)). To block the person,
  use the IdP or RBAC.
- **Not yet in the apps:** they fetch the live state only in the foreground; in the background there are
  notifications and widgets through the relay. No manual entry, only a setup link or an invitation
  ([app-ios.md](app-ios.md#english)).
- **Planned:** an informer cache for pods as well (nodes already have a watch) against
  the load of several replicas ([ADR-001](adr/001-project-context.md#ha-design)).
- **No analytics, no tracking** in the app ([app-ios.md](app-ios.md#english)).

### Protocol level

The level tells whether app and agent fit together (background: [spec](superpowers/specs/2026-12-10-protocol-level-design.md)).
The constants `ProtocolLevel` and `MinAppLevel` live in `internal/version/version.go`.

- **When to raise:** `ProtocolLevel` for every break an older app cannot handle (field removed or
  repurposed, meaning changed). `MinAppLevel` to the same value when old apps can no longer use the
  agent; otherwise it may stay lower. New optional fields need no raise.
- **How it works:** gRPC metadata `kp-protocol` from the app (missing = 1, malformed =
  `INVALID_ARGUMENT` `bad_protocol`, too low = `FAILED_PRECONDITION` `app_too_old` with trailer
  `kp-min-app-level`), checked before authentication on the pulse and enrollment servers. `Pulse`
  carries `protocol_level` (16) and `min_app_level` (17).
- **CI guard:** job `proto-compat` (`scripts/proto-compat.sh`, locally `make proto-compat`) runs
  `buf breaking` (rules `WIRE_JSON`, `RPC_NO_DELETE`, `SERVICE_NO_DELETE`) against the target branch (PR) or the pre-push state. A break passes only if
  `ProtocolLevel` was raised and `MinAppLevel == ProtocolLevel`. The PR description names the break.
- **Known gaps:** `buf` cannot see semantic breaks (e.g. the agent stops filling a field): raise the
  level by hand. `buf` does not flag deleting a whole, unused message (removed RPCs and services are flagged). CI checks only SHA-256,
  not the minisig signature of buf's checksum file.
- **Bumping `buf`:** pick a release at least 14 days old; in `scripts/install-buf.sh` set `BUF_VERSION`
  and the SHA-256 of the binaries from the release's `sha256.txt`. First verify `sha256.txt` against
  `sha256.txt.minisig` with buf's public minisign key.

### Decisions (ADRs)

- [ADR-001: project context, HA without a leader](adr/001-project-context.md)
- [ADR-002: gRPC security, mTLS + OIDC + binding + RBAC](adr/002-grpc-security.md)
- [ADR-003: device enrollment via an intermediate CA, DPoP](adr/003-device-enrollment.md)
- [ADR-004: native apps, only Protobuf shared](adr/004-native-apps.md)
- [ADR-005: enrollment by invitation, one narrow write right](adr/005-invitation-enrollment.md)

Operations: [security-grpc.md](security-grpc.md), [deploy.md](deploy.md), [relay.md](relay.md#english); apps: [app-ios.md](app-ios.md#english), [app-android.md](app-android.md#english).
