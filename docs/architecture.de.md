# Architektur

[English](architecture.md) · **Deutsch**

Stand: 2026-12-25 (1.6.0; Wear OS im geschlossenen Test)

Jede Aussage hier verweist auf Code oder Doku im Repo. Im Zweifel gilt der Code.

**Das ganze System**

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

Nicht eingezeichnet: Der Agent holt beim Anmeldedienst die Prüfschlüssel (JWKS) und beim Relay die
Listen der CVEs und der Kubernetes-Versionen; APNs und FCM liefern an die Geräte.

**Ein Farbwechsel, vom Cluster bis aufs Handy**

```mermaid
sequenceDiagram
  participant K as Kubernetes-API
  participant A as Agent
  participant P as App
  participant R as Relay
  participant S as APNs / FCM
  loop alle 30 s
    A->>K: Pods, Nodes, Rollouts
    A->>A: Farbe rechnen
  end
  P->>A: WatchPulse (App im Vordergrund)
  A-->>P: Puls
  opt Push eingeschaltet
    A->>R: Farbe, Details verschlüsselt
    R->>R: schlechteste Replika
    R->>S: Push ohne Clusternamen
    S->>P: Mitteilung
    P->>P: Name und Details einsetzen
  end
```

**Zwei Wege aufs Gerät**

```mermaid
sequenceDiagram
  participant O as Betreiber
  participant P as App
  participant I as OIDC
  participant A as Agent :9443
  participant K as Kubernetes-API
  alt Mit Anmeldedienst
    O->>P: Einrichtungs-Link
    P->>I: Login (PKCE, DPoP)
    I-->>P: Token
    P->>A: EnrollDevice (CSR, Token)
    A-->>P: Zertifikat 30 Tage
  else Mit Einladung
    O->>K: kubepulse invite (nur SHA-256 des Codes)
    O->>P: Link oder QR-Code, einmalig
    P->>A: RedeemInvitation (CSR, Code)
    A->>K: update invitations/status
    A-->>P: Zertifikat 30 Tage, kein Token
  end
```

---

## Überblick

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

## Bestandteile

| Teil | Aufgabe | Code |
|---|---|---|
| **Agent** (Go) | Läuft als Deployment im überwachten Cluster, sammelt in festen Abständen den Puls (Pods, Nodes), rechnet die Ampelfarbe und bedient zwei gRPC-Ports. | `cmd/agent/`, `internal/agent/agent.go`, `internal/pulse/`, `internal/server/`, `internal/auth/`, `internal/enroll/` |
| **CLI `kubepulse`** (Go) | `login`, `enroll`, `get`, `watch`, `events` und `setup-link` (Einrichtungs-Link/QR-Code für die App). Mit der kubeconfig des Betreibers: `invite` (Einladungen) und `device revoke` (Zertifikat sperren). | `cmd/kubepulse/`, `internal/cli/`, `internal/setuplink/`, `internal/invite/` |
| **iOS-App „Kube Pulse“** (Swift/SwiftUI) | Ampel für mehrere Cluster, Verlauf, Anmeldung, Geräteschlüssel. Logik ohne Oberfläche im Swift-Package `KubePulseKit`. | `apps/ios/KubePulseKit/Sources/KubePulseKit/`, `apps/ios/KubePulse/`, [app-ios.de.md](app-ios.de.md) |
| **iOS-Erweiterungen** | Widgets für Home- und Sperrbildschirm; die Notification Service Extension setzt Clustername und Details in Mitteilungen ein. | `apps/ios/Widgets/`, `apps/ios/NotificationService/` |
| **Apple Watch** (ab 1.6) | Uhr-App und Zifferblatt, Teil der iOS-App; zeigt Farbe und Kurzfehler, ohne Zugang zum Cluster ([Apple Watch](#apple-watch)). | `apps/ios/Watch/`, `apps/ios/WatchWidgets/`, `apps/ios/KubePulse/Support/Watch*.swift` |
| **Android-App „Kube Pulse“** (Kotlin/Compose) | Gleicher Funktionsumfang wie iOS, mit Widgets. Logik ohne Oberfläche im Modul `core`, geteilte Ablage und Ampel-Symbole im Modul `shared`. | `apps/android/core/`, `apps/android/shared/`, `apps/android/app/`, [app-android.de.md](app-android.de.md) |
| **Wear OS** (geschlossener Test) | Uhr-App und Zifferblatt als eigenes Bundle mit der App-ID der Android-App; zeigt Farbe und Kurzfehler, ohne Zugang zum Cluster ([Wear OS](#wear-os)). | `apps/android/wear/`, `apps/android/core/…/core/watch/`, `apps/android/app/…/kubepulse/watch/`, [app-android.de.md](app-android.de.md#uhr-wear-os) |
| **Anmeldedienst** (fremd) | OIDC-Issuer, z. B. Keycloak oder Zitadel. Stellt die Tokens aus; kube-pulse betreibt ihn nicht. Nicht nötig, wenn nur mit Einladungen gearbeitet wird. | [security-grpc.de.md](security-grpc.de.md), `deploy/examples/issuers.yaml` |
| **Vertrag** | Protobuf ist die einzige Schnittstelle: `PulseService` und `EnrollService`. Jede App erzeugt ihren Client-Code daraus. | `proto/kubepulse/v1/pulse.proto`, `proto/kubepulse/v1/enroll.proto`, [ADR-004](adr/004-native-apps.de.md) |
| **Helm-Chart** | Deployment, Service, NetworkPolicy, PDB, ClusterRole, Rollen und zwei CRDs (`invitations`, `revocations`). Erzeugt keine Schlüssel. | `deploy/helm/kube-pulse/`, [deploy.de.md](deploy.de.md) |
| **Relay** (Go, optional) | Eigener kleiner Dienst außerhalb der Cluster: reicht Push-Mitteilungen über APNs und FCM weiter, gibt Widgets die Ampelfarbe, hält Schlafzeiten und versiegelte Cluster-Einstellungen vor, liefert die CVE-Liste und die Liste der Kubernetes-Versionen und nimmt Feedback an (SQLite). Für Überwachung, Anmeldung und Verlauf nie nötig; ohne Internet läuft all das ohne ihn. | `cmd/relay/`, `internal/relay/`, `deploy/relay/`, [relay.de.md](relay.de.md) |
| **Website** | Statische Seiten von kube-pulse.app (Vorstellung, Hilfe, Datenschutz). Kein Teil des Betriebs. | `site/`, [site/README.de.md](../site/README.de.md) |

Regeln, die Go und die Apps gleich auslegen müssen, haben geteilte Testfälle statt geteilten
Code: `testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json` ([ADR-004](adr/004-native-apps.de.md)).

## Ampel

Die Farbe rechnet der Agent, eine Regel für App und CLI (`internal/pulse/pulse.go`):

- **Rot:** Der Cluster hat keine Nodes, oder mindestens ein Node ist nicht bereit und weder „tritt bei“ noch „in Wartung“ (siehe [Nodes kommen und gehen](#nodes-kommen-und-gehen)).
- **Gelb:** sonst, wenn mindestens ein Pod crasht, seit fünf Minuten nicht startet oder ein Rollout hängt
  (Definition in [app-ios.de.md](app-ios.de.md#ampel-regeln)).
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

### Nodes kommen und gehen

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
  /v1/clusters/{c}/settings` ([relay.de.md](relay.de.md)). Jede Replika holt ihn beim Start und mit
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

## Datenflüsse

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
nur im Vordergrund ([app-ios.de.md](app-ios.de.md)).

**CVE-Funde.** Der Agent gleicht die Kubernetes-Versionen (API-Server, Kubelets) mit der
CVE-Liste des Relays ab und legt das Ergebnis in den Puls (`cve`, Feld 24:
`CveState`, Zeitstempel der Liste, `Vulnerability`-Funde). Zurückgezogene Funde gibt er nicht
an die App; Texte werden bereinigt und gekürzt, Links nur mit `https`. Der Wert ändert
die Ampel nicht. Fehlt `cve` oder ist der Zustand unbestimmt, ist der Agent zu alt
(`internal/server/server.go` `cveToProto`).

**Versionen.** Der Puls nennt, was im Cluster läuft (`cluster_info`, Feld 31: `ClusterInfo`): Version des API-Servers
(höchstens alle 10 min über `/version` gelesen, ohne eigenes Recht), Kubelet-Versionen und Betriebssysteme der Nodes mit Anzahl
(je höchstens 10, häufigste zuerst, dazu die volle Zahl). Mit Push holt der Agent alle 6 Stunden die Liste der
Kubernetes-Versionen vom Relay ([relay.de.md](relay.de.md#kubernetes-versionen)) und ergänzt einen neueren Patch und das Ende
des Supports. Der Relay erfährt die Version des Clusters nicht. Bei Versionen eines Anbieters (`managed`, z. B. GKE) fehlt der
Patch-Hinweis. Die Ampel ändert sich nie. Code: `internal/agent/releases.go`, `internal/k8srelease/`.
60 und 14 Tage vor dem Support-Ende und nach dem letzten Tag, jeweils ab 08:00 UTC, meldet der Agent einen Hinweis der Art
`support` (`internal/push/support.go`). Der Zeitpunkt steckt nur im Tag und im verschlüsselten Kurztext, nicht in der Stufe,
weil er die Nebenversion verriete ([relay.de.md](relay.de.md)). Für Anbieter-Versionen gibt es keinen Hinweis. Ohne Liste oder für eine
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
nach einem Neustart beginnt er leer. Absicherung wie `GetPulse` ([security-grpc.de.md](security-grpc.de.md#verlauf-listevents)).

**Login mit DPoP.** App und CLI melden sich per OIDC Authorization Code mit PKCE (S256) an
und schicken `dpop_jkt`; Code-Tausch und Erneuerung tragen einen DPoP-Nachweis mit dem
Geräteschlüssel (RFC 9449). Unterstützt der Anmeldedienst DPoP, ist das Token so an
diesen Schlüssel gebunden (`cnf.jkt`). App: `ASWebAuthenticationSession`, Redirect
`io.github.marcobockelbrink.kubepulse:/oauth/callback` (`OIDC.swift`, `DPoP.swift`);
CLI: System-Browser und Loopback auf `127.0.0.1` (`internal/cli/login.go`, `internal/cli/dpop.go`).
Der Agent prüft das Token selbst mit go-oidc (Signatur, Issuer, Audience, Ablauf, `nbf`;
`internal/auth/oidc.go`), nicht per TokenReview ([ADR-002](adr/002-grpc-security.de.md)).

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
([ADR-005](adr/005-invitation-enrollment.de.md)). `kubepulse invite` legt mit der kubeconfig des Betreibers ein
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
1 Stunde ([security-grpc.de.md](security-grpc.de.md)).

**Einrichtungs-Link.** `kubepulse setup-link` baut
`kubepulse://add?v=1&name=&addr=&enroll=&issuer=&client=&ca=` (`internal/setuplink/setuplink.go`).
Er enthält Name, Puls- und Enroll-Adresse, Issuer, Client-ID und die öffentliche Server-CA,
keine Geheimnisse; höchstens 4096 Bytes. Die App zeigt vor dem Speichern alle Werte und
den SHA-256-Fingerabdruck der Server-CA ([app-ios.de.md](app-ios.de.md)).

## Push

Optional, im Chart standardmäßig aus (`push.enabled: false`); ohne Push baut der Agent keine
Verbindung nach außen auf ([deploy/helm/kube-pulse/README.de.md](../deploy/helm/kube-pulse/README.de.md#push)).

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

Endpunkte, Grenzen und Betrieb: [relay.de.md](relay.de.md#push).

## Apple Watch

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
  an ([relay.de.md](relay.de.md#push), [deploy.de.md](deploy.de.md)).
- **Grenzen.** Höchstens 5 Fehler je Cluster, Texte je 80 Zeichen, sichtbar höchstens 1 h; ohne frischen Stand nach 1 h Grau. Eine Abfrage je
  Cluster und Minute, nach `401` 1 h Pause. Das Zifferblatt bittet alle 20 min um Neuladen, watchOS entscheidet. Keine eigene Push-Anmeldung und
  keine Auswahl der Mitteilungen je Art für die Uhr.

## Wear OS

Stand: gebaut und nur am Emulator geprüft, ohne gekoppeltes Handy; im geschlossenen Test. Der Test an einer echten Uhr steht aus; Übertragung
zwischen zwei Geräten, „Auf dem Handy zeigen“ und das Zifferblatt auf einer echten Uhr sind ungeprüft. Einzelheiten:
[app-android.de.md](app-android.de.md#uhr-wear-os).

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
- **Leseschlüssel nicht einzeln sperrbar**, wie bei der Apple Watch ([relay.de.md](relay.de.md#push), [deploy.de.md](deploy.de.md)).

## Vertrauensgrenzen und Schlüssel

| Schlüssel / CA | Wo | Zweck |
|---|---|---|
| **Server-CA** | beim Betreiber; im Cluster nur das Server-Zertifikat (Secret `kube-pulse-tls`) | TLS beider Ports. Die App vertraut nur der Server-CA aus dem Einrichtungs-Link (Pinning). |
| **Client-Root-CA** | Schlüssel offline; im Cluster nur `ca.crt` (`--client-ca`) | signiert nur Zwischen-CAs, getrennt von der Server-CA |
| **Enrollment-CA** (Zwischen-CA) | Secret im Cluster (`--enroll-ca-cert`/`--enroll-ca-key`) | 90 Tage, pathlen 0, nur `clientAuth`, Name-Constraints auf die Issuer; signiert Gerätezertifikate (30 Tage). Ohne sie bleibt Port 9443 zu. |
| **Geräteschlüssel** | iOS: Secure Enclave; Android: StrongBox, sonst TEE; je Issuer bzw. Einladung einer, nicht exportierbar. CLI: `device.key`, Datei 0600 | mTLS-Client-Schlüssel und DPoP-Schlüssel zugleich |
| **OIDC-Tokens** | iOS: Keychain (nur dieses Gerät); Android: verschlüsselte Datei, Schlüssel im Keystore, nicht im Backup. CLI: Speicherverzeichnis | Identität der Person; per DPoP an den Geräteschlüssel gebunden, wenn der Anmeldedienst es unterstützt (`dpop: required`) |
| **`push_key`** (nur mit Push) | Secret im Cluster; verlässt ihn nie | Wurzel der abgeleiteten Schlüssel für Relay und Geräte ([Push](#push)) |
| **Leseschlüssel** (Apple Watch, Wear OS) | Apple: Keychain der Uhr und Kopie in der Keychain des iPhones. Wear OS: verschlüsselte Datei der Uhr und des Handys, Schlüssel im Keystore. Der Relay rechnet ihn nach | liest nur den Stand eines Clusters für eine `device_id` ([Apple Watch](#apple-watch), [Wear OS](#wear-os)) |

Belege: [security-grpc.de.md](security-grpc.de.md#2-client-pki-root-ca-und-zwischen-ca),
[ADR-003](adr/003-device-enrollment.de.md), [app-ios.de.md](app-ios.de.md#sicherheitsmodell),
`internal/cli/store.go`, `apps/ios/KubePulseKit/Sources/KubePulseKit/DeviceKey.swift`.

**DPoP-Regeln** (`internal/auth/issuers.go`, `internal/auth/jwk.go`, [ADR-003](adr/003-device-enrollment.de.md#ergänzung-2026-12-07-dpop)):
Je Issuer `dpop: required` (Standard) oder `optional`. Bei `required` muss `cnf.jkt` beim
Enroll zum CSR-Schlüssel passen (sonst `PermissionDenied`) und an der Puls-API zum Schlüssel
im mTLS-Zertifikat (sonst `Unauthenticated`). Ein vorhandenes `cnf` muss auch bei `optional`
gültig sein. Der Agent prüft keine DPoP-Nachweis-JWTs; den Besitz des Schlüssels beweisen
CSR-Signatur bzw. mTLS. `optional` ist für Anmeldedienste ohne DPoP gedacht (Zitadel,
Keycloak < 26.4); dann warnt die App, und die CLI verlangt `--allow-unbound-token`.

**App-Seite** (`AgentConnection.swift`, `apps/ios/KubePulse/Support/Production.swift`,
[app-ios.de.md](app-ios.de.md#sicherheitsmodell)): Die Verbindung bricht ab, wenn nicht TLS 1.3
ausgehandelt wurde, bevor ein Token hinausgeht. Die Übersicht ist per Face ID bzw.
Gerätecode gesperrt (standardmäßig an).

**Restrisiko** ([ADR-003](adr/003-device-enrollment.de.md)): Wer den Cluster kompromittiert,
kann mit der Enrollment-CA Zertifikate ausstellen. Diese nützen nur zusammen mit einem
gültigen Token genau dieser Person; mit Einladungen genügt statt des Tokens ein geänderter Eintrag
in `invitations/status` ([ADR-005](adr/005-invitation-enrollment.de.md)).

## Kubernetes-RBAC des Agenten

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
Person zu prüfen ([ADR-002](adr/002-grpc-security.de.md)); das ändert nichts im Cluster.
Keine Leases, keine Secrets, keine Schreibrechte auf Workloads; das einzige Schreibrecht ist `invitations/status`
([ADR-005](adr/005-invitation-enrollment.de.md)). Nutzer brauchen nur `get`
auf die virtuelle Ressource `pulses` in `kubepulse.io` (`deploy/examples/rbac.yaml`); das gibt
ihnen keine echten Leserechte im Cluster ([security-grpc.de.md](security-grpc.de.md#5-rbac)).

Das Chart setzt außerdem `runAsNonRoot`, `readOnlyRootFilesystem`, keine
Privilegien-Eskalation, alle Capabilities entfernt, Seccomp
(`deploy/helm/kube-pulse/templates/deployment.yaml`). Die NetworkPolicy ist standardmäßig an
(`networkPolicy.enabled`) und verlangt dann `networkPolicy.apiServerCIDRs`: Default-Deny,
eingehend nur 9090, dazu 9443, wenn eine Enrollment-CA gesetzt ist; ausgehend nur DNS und
API-Server, dazu je nach Einstellung die OIDC-Issuer (`idpCIDRs`), die Kubelets (`nodeCIDRs`, für deren Zertifikate) und
mit Push der Relay (`relayCIDRs`) (`deploy/helm/kube-pulse/templates/networkpolicy.yaml`,
[deploy.de.md](deploy.de.md)).

## Hochverfügbarkeit

Keine Leader Election ([ADR-001](adr/001-project-context.de.md#ha-design)): Jede Replika sammelt
selbst in ihren eigenen Store und bedient gRPC daraus. Der Agent tut nichts, was nur einmal
passieren darf, und braucht so keine Leases. Standard sind 2 Replikas mit PDB
`minAvailable: 1` ([deploy.de.md](deploy.de.md)). Abwägungen:

- Jede Replika listet Pods und Nodes selbst, also mehr Last auf dem API-Server.
- Hinter einem Service können aufeinanderfolgende Antworten von verschiedenen Replikas kommen;
  jede trägt ihren eigenen Zeitstempel.
- Verlauf und Anmelde-Limit je Person gelten je Replika. Die App führt die Verläufe mehrerer
  Replikas zusammen ([app-ios.de.md](app-ios.de.md#verlauf)).
- Jede Replika führt ihre eigene Rollout-Uhr. Nach dem Neustart einer Replika können die
  Replikas bis zu 10 Minuten uneins sein, ob ein StatefulSet oder DaemonSet hängt; für Pushes
  nimmt der Relay den schlechtesten Status aller Replikas.

## Grenzen und Limits

| Was | Wert | Beleg |
|---|---|---|
| Eingehende Nachricht, Puls-Port | 4 KiB | `internal/server/server.go` `maxRecvMsgSize` |
| Eingehende Nachricht, Anmelde-Port | 13 KiB (CSR und das optionale ID-Token) | `internal/server/enroll.go` `enrollMaxRecvMsgSize` |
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
| Zertifikat eines eingeladenen Geräts erneuern | einmal je Gerät alle 10 Minuten, dann `ResourceExhausted` | `internal/server/renew.go` `renewEvery` |
| Node-Einstellungen ändern | 10 je Minute und Replika, dann `ResourceExhausted`; Bereiche 2 bis 60 min (Anlaufzeit), 5 bis 240 min (Wartungsfrist) | `internal/server/settings.go` |
| Einrichtungs-Link | 4096 Bytes | `internal/setuplink/setuplink.go` |
| Issuer | Discovery-Wiederholung frühestens nach 30 s, JWKS-Neuladen höchstens alle 30 s | `internal/auth/oidc.go`, `internal/auth/keyset.go` |

Die Limits je IP wirken nur, wenn der Agent die echte Client-IP sieht (`externalTrafficPolicy`,
siehe [security-grpc.de.md](security-grpc.de.md#grenzen) und [deploy.de.md](deploy.de.md)).

## Was das System bewusst nicht tut

- **Nichts schreiben:** keine Änderungen am Cluster, keine Schreibrechte außer
  `SubjectAccessReview` ([ADR-001](adr/001-project-context.de.md)); einzige Ausnahme, nur mit
  Einladungen: `update` auf `invitations/status` im eigenen Namespace
  ([ADR-005](adr/005-invitation-enrollment.de.md)).
- **Kein Klartext und kein Modus ohne Anmeldung**, auch nicht für Entwicklung; ohne
  Zertifikat, Client-CA und Issuer-Liste startet der Agent nicht (mit `--invites` darf die Issuer-Liste
  leer sein) ([ADR-002](adr/002-grpc-security.de.md)).
- **Kein unauthentifizierter Health-Endpunkt:** Liveness/Readiness sind TCP-Proben auf 9090 ([deploy.de.md](deploy.de.md)).
- **Keine zweite Schnittstelle** (kein REST/HTTP/Connect) ([ADR-004](adr/004-native-apps.de.md)).
- **Keine Leader Election, kein clusterweiter Zustand** ([ADR-001](adr/001-project-context.de.md)).
- **Kein dauerhafter Verlauf** im Agenten, nur im Speicher.
- **Sperre einzelner Gerätezertifikate:** `kubepulse device revoke <seriennummer>` sperrt ein
  Zertifikat, nicht die Person ([ADR-005](adr/005-invitation-enrollment.de.md)). Die Person selbst sperrt
  man über den IdP oder RBAC.
- **In den Apps noch nicht:** Den Live-Stand holen sie nur im Vordergrund; im Hintergrund gibt es
  Mitteilungen und Widgets über den Relay. Keine Eingabe von Hand, nur Einrichtungs-Link oder
  Einladung ([app-ios.de.md](app-ios.de.md#bekannte-grenzen)).
- **Geplant:** Informer-Cache auch für Pods (Nodes beobachtet schon ein Watch)
  gegen die Last mehrerer Replikas ([ADR-001](adr/001-project-context.de.md#ha-design)).
- **Keine Analyse, kein Tracking** in der App ([app-ios.de.md](app-ios.de.md#sicherheitsmodell)).

## Protokollstufe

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

## Entscheidungen (ADRs)

- [ADR-001: Projektkontext, HA ohne Leader](adr/001-project-context.de.md)
- [ADR-002: gRPC-Absicherung, mTLS + OIDC + Bindung + RBAC](adr/002-grpc-security.de.md)
- [ADR-003: Geräte-Anmeldung über eine Zwischen-CA, DPoP](adr/003-device-enrollment.de.md)
- [ADR-004: Native Apps, gemeinsam nur Protobuf](adr/004-native-apps.de.md)
- [ADR-005: Anmeldung per Einladung, ein enges Schreibrecht](adr/005-invitation-enrollment.de.md)

Betrieb: [security-grpc.de.md](security-grpc.de.md), [deploy.de.md](deploy.de.md), [relay.de.md](relay.de.md); Apps: [app-ios.de.md](app-ios.de.md), [app-android.de.md](app-android.de.md).

---
