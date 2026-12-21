# Nodes kommen und gehen: verlorene Hosts melden, Skalieren ohne Fehlalarm

Stand: 19.12.2026 · von Marco freigegeben (19.12.2026)

## Warum

Marco (19.12.2026): „Was passiert mit Autoscalern … ist dann auf einmal ein Host weg?“ Heute
zählt der Agent nur die Nodes, die gerade in der API stehen (`internal/pulse/pulse.go:338`), und
färbt rot, sobald einer davon nicht bereit ist (`pulse.go:431`). Daraus folgen zwei Lücken:

1. **Verlorene Hosts bleiben unbemerkt.** Stürzt eine VM ab und löscht der Cloud-Controller den
   Node, sinkt die Zahl von 5/5 auf 4/4, die Ampel bleibt grün. Marco: „verlorene Hosts sind
   wichtiger“.
2. **Fehlalarme beim Skalieren und bei Wartung.** Ein neuer Node ist beim Beitreten kurz nicht
   bereit; ein gesperrter Node wird beim Abbau oder beim Upgrade-Neustart NotReady. Beides färbt
   heute rot. Marco: „Autoscaling ist ja bewusst reduziert. Kein Ausfall. Also auf keinen Fall
   rot. Auch nicht gelb.“

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziele:
  1. Verschwindet ein Node **ungeplant**, kommt eine Mitteilung „node-3 ist verschwunden, ohne
     dass ein Autoscaler ihn entfernt hat“, dazu ein Eintrag im Ereignis-Log. Die Ampel bleibt
     unberührt (Marco: „A passt“).
  2. Verschwindet ein Node **geplant**, gibt es keine Mitteilung und keine Farbe, nur einen
     Eintrag im Ereignis-Log („node-3 entfernt (Autoscaler)“).
  3. Neue Nodes bekommen eine **Anlaufzeit** (Standard 10 min), gesperrte/markierte Nodes eine
     **Wartungsfrist** (Standard 30 min), in der sie die Ampel nicht rot färben.
  4. Beide Zeiten sind **je Cluster in der App einstellbar**; ändern darf nur, wer den Cluster
     eingerichtet hat (Marco: „nur das einrichtende Gerät darf ändern“).
  5. iOS und Android gleich.
- Nicht-Ziele:
  - Eine Mindestzahl an Nodes überwachen („unter 3 Nodes → Alarm“). Kann später kommen.
  - Autoscaler-Konfiguration oder Cloud-APIs auslesen. Der Agent sieht nur die Kubernetes-API.
  - Node-Gruppen/Pools getrennt auswerten.
- Anti-Ziele:
  - Ein bewusstes Verkleinern durch Cluster Autoscaler oder Karpenter löst eine Mitteilung oder
    Farbe aus.
  - Ein Node-Pool-Upgrade (sperren, leeren, ersetzen) löst je Node eine Mitteilung aus.
  - Ein Gerät aus einer Einladung ändert Zeiten, die für alle gelten.
  - Der Agent schreibt dafür in den Cluster.

## Geplant oder ungeplant

Der Agent beobachtet Nodes per Watch (Recht besteht schon: `get/list/watch` auf `nodes`) und
merkt sich je Node den zuletzt gesehenen Zustand. Beim Löschen zählt dieser letzte Zustand
(Marco: gesperrt gilt als geplant, „A passt“):

| Letzter Zustand vor dem Verschwinden | Einordnung |
|---|---|
| Taint `ToBeDeletedByClusterAutoscaler` (Cluster Autoscaler) | geplant (Autoscaler) |
| Taint `karpenter.sh/disrupted` oder `karpenter.sh/disruption` (Karpenter) | geplant (Autoscaler) |
| `spec.unschedulable: true` (cordon/drain, Node-Pool- und Talos-Upgrades) | geplant (Wartung) |
| sonst (auch: vorher NotReady, dann vom Cloud-Controller gelöscht) | **ungeplant** |

- `DeletionCandidateOfClusterAutoscaler` (nur „Kandidat“, weicher Taint) zählt **nicht** als
  geplant. *(mein Vorschlag: der Autoscaler setzt ihn auch, wenn er am Ende nicht löscht)*
- Ein von Hand per `kubectl delete node` gelöschter Node ohne vorheriges Sperren gilt als
  ungeplant. *(mein Vorschlag; in der Mitteilung steht „ohne vorheriges Sperren“, damit der
  Fall erkennbar ist)*
- **Grenzen:** Der Speicher liegt im Agenten-Prozess. Was während eines Agent-Neustarts
  verschwindet, wird nicht gemeldet. Läuft der Agent auf dem verlorenen Host, meldet die zweite
  Replika (Chart-Standard `replicaCount: 2`, ohne Leader Election); bei nur einer Replika kann
  dieser Fall verloren gehen. Die App sagt das in der Hilfe zum Abschnitt. Nach einem Neustart kann ein Relay-Betreiber einen älteren, echten Stand ausliefern (er kann ihn nicht fälschen, aber zurückspielen).
- **Einstellungen, zwei Replikas:** Fragen beide Replikas den Relay in derselben Sekunde ab,
  tragen die GET-Anfragen dieselbe Unterschrift (kein Rumpf, gleicher Pfad); der Relay nimmt jede
  Unterschrift nur einmal, eine Replika bekommt „replayed“ und holt den Stand beim nächsten
  Abgleich nach. Bei gleicher Version nach einem verlorenen PUT gilt der Wert des Relays.
  Änderungen sind je Replika auf 10 pro Minute begrenzt (`ResourceExhausted`).

## Mitteilung: über den gemeinsamen Hinweis-Weg

Neue Art `node` auf dem Hinweis-Weg (`2026-12-18-notices-design.md`), eine Stufe `lost`.
*(mein Vorschlag: so gelten Replika-Vereinigung, Sperrzeit, Sammelmitteilung und Blindheit des
Relays ohne neuen Mechanismus)*

- Tag: HMAC(`detail_key`, `"node:" + Name + ":" + creationTimestamp`). Beide Replikas erzeugen
  denselben Tag, die Vereinigung im Relay macht daraus eine Mitteilung.
- Kurztext (verschlüsselt): Node-Name, Zeitpunkt, letzter Zustand („war bereit“ / „seit 12 min
  NotReady“), ggf. „ohne vorheriges Sperren“.
- Der Fund bleibt 24 Stunden offen und wird dann mit `withdrawn` still entfernt. Kein
  „behoben“, auch wenn ein Ersatz-Node kommt. *(mein Vorschlag)*
- Schalter je Cluster in der App neben CVE/Zertifikaten: an/aus, Standard **an**
  (`notice_min.node = "lost"`).
- Mitteilungstext: „Kube Pulse · prod: Node node-3 ist verschwunden (nicht vom Autoscaler
  entfernt)“. Mehr als 3 auf einmal → „4 Nodes verschwunden“.

## Ampel: Anlaufzeit und Wartungsfrist

Ein nicht bereiter Node färbt **nicht** rot, wenn:

- **tritt bei:** `creationTimestamp` jünger als die Anlaufzeit (Standard 10 min), oder
- **in Wartung:** gesperrt (`unschedulable`) oder mit Autoscaler-Taint (Tabelle oben), und
  NotReady seit weniger als der Wartungsfrist (Standard 30 min, gemessen ab
  `Ready.lastTransitionTime`).

Danach zählt er wie heute: rot. Regel in `pulse.go` statt `NodesReady < NodesTotal`: rot, wenn
mindestens ein NotReady-Node weder „tritt bei“ noch „in Wartung“ ist, oder `NodesTotal == 0`.

- `NotReadyNode` bekommt `State`: `NOT_READY`, `JOINING`, `MAINTENANCE`. Die App zeigt JOINING
  als „tritt bei“, MAINTENANCE als „in Wartung“ (grau), nur NOT_READY rot.
- `NodesReady/NodesTotal` bleibt unverändert (Anzeige „4/5 bereit, 1 tritt bei“).
- Ältere Apps sehen diese Nodes weiter in der NotReady-Liste, aber eine grüne Ampel.
  Hinnehmbar, weil Apps und Agent zusammen erscheinen. *(mein Vorschlag)*

## Einstellung je Cluster in der App

Marco: einstellbar in der App, „A passt, nur das einrichtende Gerät darf ändern“.

- **Wer darf ändern:** Geräte mit OIDC-Zertifikat (`auth.KindOIDC`, also wer den Cluster per
  Login eingerichtet hat). Geräte aus einer Einladung (`auth.KindInvite`) sehen die Werte, dürfen
  aber nicht ändern; die App zeigt die Felder gesperrt mit „nur die Einrichtung kann das ändern“.
  *(meine Auslegung von „einrichtendes Gerät“: Der Agent kennt kein einzelnes Einrichtungs-Gerät,
  wohl aber den Weg, über den ein Gerät dazukam. Mehrere Geräte derselben OIDC-Anmeldung dürfen
  also ändern.)*
- **Weg:** App → Agent per neuem RPC `SetClusterSettings` (`PulseService`, mTLS wie bisher,
  dazu die gewohnte RBAC-Prüfung). Der Agent prüft die Zertifikatsart, die Wertebereiche
  (Anlaufzeit 2–60 min, Wartungsfrist 5–240 min) und wendet sie sofort an.
- **Ablage:** Der Agent darf nicht in den Cluster schreiben. Er legt die Werte deshalb
  verschlüsselt beim Relay ab: `PUT /v1/clusters/{c}/settings`, signiert mit dem Report-Schlüssel
  des Agenten (wie der Statusbericht), Inhalt AES-GCM mit einem eigenen, aus `push_key` abgeleiteten Schlüssel (HKDF-SHA256, Info `kube-pulse/v1/settings`; nicht aus `report_key`, den auch der Relay kennt, und nicht `detail_key`, den Geräte kennen), Zusatzdaten
  `clusterID + "/settings"`, mit fortlaufender Version (höchstens 2^53). Die Version steht
  auch im versiegelten Inhalt (`{"v","j","m"}`); passt sie nicht zur Version beim Relay, wird der
  Blob verworfen. So kann der Relay keinen älteren Stand unter neuer Nummer wieder einspielen.
  Der Relay speichert nur den Blob und
  nimmt nur höhere Versionen an. Geräte können dort nicht schreiben, also auch keine
  Einladungs-Geräte am Agenten vorbei.
- **Abgleich:** Jede Replika holt den Blob beim Start und danach mit jedem Statusbericht per
  `GET /v1/clusters/{c}/settings` (ETag, signiert). So gilt eine Änderung spätestens nach einem
  Bericht auf beiden Replikas.
- **Ohne Relay** (Push aus): Werte gelten nur im Speicher der angesprochenen Replika bis zum
  Neustart; die App sagt das beim Speichern. *(mein Vorschlag; Push ist der Normalfall)*
- Lesen: `GetClusterSettings` liefert Werte, Version und `editable` für das anfragende Gerät.

## Ereignis-Log

`pulse.Event` bekommt neben Ampelwechseln Node-Ereignisse: `node_lost` (ungeplant),
`node_removed` (geplant, mit Grund „Autoscaler“ / „Wartung“), `node_joined`. Gleiche Grenzen wie
heute (200 Einträge, 7 Tage, je Replika).

## Protokoll (additiv)

- `NotReadyNode.state` (neues Feld), `Pulse`: `int32 nodes_joining = 28`,
  `int32 nodes_maintenance = 29`.
- `Event`: `NodeEvent node_event` (Art, Name, Grund).
- RPCs `GetClusterSettings`, `SetClusterSettings`; Nachricht `ClusterSettings` (`join_grace`,
  `maintenance_grace` als `google.protobuf.Duration`, `version`, `editable`).
- Status-Bericht: `notices.node`. Relay: Routen `PUT`/`GET /v1/clusters/{c}/settings`, Tabelle
  `cluster_settings(cluster_id, version, blob)`.
- Protokoll-Stufe bleibt.

## Reihenfolge

Nach CVE (dort entsteht der Hinweis-Weg). Die Ampel-Regeln (Anlaufzeit, Wartung) hängen nicht
am Hinweis-Weg und können auch früher kommen; ohne Einstellungs-RPC dann mit festen 10/30 min.

## Tests (Auszug)

- Node mit `ToBeDeletedByClusterAutoscaler` verschwindet → kein Hinweis, Log „entfernt
  (Autoscaler)“. Gleiches mit `karpenter.sh/disrupted` und mit `unschedulable`.
- Node ohne Markierung verschwindet → Hinweis `node/lost`, beide Replikas → eine Mitteilung.
- Node nur mit `DeletionCandidateOfClusterAutoscaler` verschwindet → ungeplant.
- Neuer Node NotReady 9 min → grün, „tritt bei“; 11 min → rot.
- Gesperrter Node NotReady 29 min → grün, „in Wartung“; 31 min → rot.
- Ungesperrter Node NotReady → rot wie heute.
- `SetClusterSettings` mit Einladungs-Zertifikat → `PermissionDenied`; mit OIDC → gilt sofort,
  zweite Replika übernimmt nach dem nächsten Bericht; Werte außerhalb des Bereichs →
  `InvalidArgument`.
- Relay: niedrigere Version → abgelehnt; Gerät ohne Report-Schlüssel kann nicht schreiben.
- Ende-zu-Ende im docker-lab: Talos-Node sperren und neu starten → grün/„in Wartung“; Node ohne
  Sperren löschen → Mitteilung.
