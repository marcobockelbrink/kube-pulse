# Ablaufende Zertifikate des Clusters melden

Stand: 18.12.2026 · von Marco freigegeben (19.12.2026)

## Warum

Läuft ein Zertifikat ab, an dem der Cluster selbst hängt, fällt er ganz oder teilweise aus:
Nodes werden NotReady, Webhooks blockieren jedes Deployment, `kubectl` geht nicht mehr. Bei
Talos, kubeadm und k3s laufen solche Zertifikate typischerweise nach einem Jahr ab, wenn sie
nicht erneuert werden. Marco will das rechtzeitig wissen, und zwar für „alle wichtigen für den
Core-Betrieb“ (18.12.2026).

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziele:
  1. Der Agent kennt das Ablaufdatum aller Kern-Zertifikate, die er ohne Zugriff auf Secrets
     sehen kann (Liste unten).
  2. Die App zeigt im Cluster-Detail alle gefundenen Zertifikate mit Restlaufzeit, kürzeste
     zuerst, auch wenn alles in Ordnung ist.
  3. Mitteilungen 30 Tage, 7 Tage, 1 Tag vorher und „abgelaufen“, jede Stufe einmal; nach dem
     Erneuern „erneuert“.
  4. Gleicher Funktionsumfang auf iOS und Android.
- Nicht-Ziele:
  - Zertifikate der Anwendungen (Ingress, cert-manager-`Certificate`s). Eigener Entwurf, falls
    gewünscht.
  - etcd-Zertifikate und Schlüssel der Control Plane: liegen nur auf den Control-Plane-Hosts.
  - **Kubelet-Client-Zertifikate** (mit denen sich der Kubelet am API-Server anmeldet): Sie
    sind von außen nicht sichtbar. Sichtbar ist nur das **Serving-Zertifikat** auf Port 10250.
    Bei aktivierter Rotation (`rotateCertificates`, `serverTLSBootstrap`) laufen beide im selben
    Takt; ohne Rotation kann das Client-Zertifikat unbemerkt ablaufen. Die App sagt das im
    Abschnitt dazu.
  - Erneuern oder sonst etwas ändern. Rein lesend.
- Anti-Ziele:
  - Der Agent bekommt Leserecht auf Secrets.
  - Ein Chart-Upgrade bricht bestehende Installationen (z. B. weil ein neues Pflichtfeld fehlt).
  - Die Ampel ändert sich durch ein bald ablaufendes Zertifikat.
  - Der Agent sendet bei der Kubelet-Prüfung etwas an den Kubelet außer dem TLS-Handshake.

## Ansätze

1. **Nur, was ohne neue Rechte sichtbar ist** (Cluster-CA, API-Server). Verworfen: deckt die
   häufigsten Ausfälle (Kubelet, Webhooks) nicht ab.
2. **Alles Lesbare plus Kubelets per Handshake, Kubelets als Chart-Schalter (gewählt,
   Marco: „Ja, mit Kubelets als Schalter im Chart“).**
3. **Leserecht auf Secrets** und alle TLS-Secrets auswerten. Verworfen: Der Agent sähe private
   Schlüssel und jedes andere Secret.

Ampel: unberührt, eigener Hinweis (Marco: „passt so“). Mitteilungen über den gemeinsamen
Hinweis-Weg (`2026-12-18-notices-design.md`), Art `cert`.

## Was geprüft wird

| `kind` | Quelle | Rechte |
|---|---|---|
| `cluster-ca` | CA der Agent-Verbindung (`ca.crt` des Dienstkontos) | keine neuen |
| `apiserver` | Zertifikatskette beim TLS-Aufbau zu jedem API-Server (siehe unten) | Role in `default`: `list` auf `endpointslices` |
| `client-ca`, `front-proxy-ca` | ConfigMap `kube-system/extension-apiserver-authentication` (`client-ca-file`, `requestheader-client-ca-file`) | Role in `kube-system`: `get` auf genau diese ConfigMap (`resourceNames`) |
| `webhook-ca` | `caBundle` in `ValidatingWebhookConfiguration`, `MutatingWebhookConfiguration` | ClusterRole: `list` |
| `apiservice-ca` | `caBundle` in `APIService` (`apiregistration.k8s.io`) | ClusterRole: `list` |
| `kubelet` | TLS-Handshake zu `InternalIP:status.daemonEndpoints.kubeletEndpoint.Port` je Node | Chart-Schalter + NetworkPolicy |

- Ein `caBundle` oder eine PEM-Datei kann mehrere Zertifikate enthalten: jedes zählt einzeln.
- Gleiche Zertifikate (gleicher Fingerabdruck) aus mehreren Quellen erscheinen einmal, mit allen
  Fundorten.
- Name je Eintrag: Node-Name, Webhook-/APIService-Name bzw. fester Name; dazu Subject-CN und
  Ablaufzeit.
- **Mehrere API-Server** (HA-Control-Plane): Jeder hat ein eigenes Zertifikat. Der Agent liest
  die Adressen aus `EndpointSlice`s des Service `default/kubernetes` und baut zu jeder Adresse
  einen eigenen TLS-Aufbau auf (SNI wie die normale Verbindung). Neues Recht: Role im Namespace
  `default`, `list` auf `endpointslices` (`discovery.k8s.io`). Die NetworkPolicy erlaubt diese
  Adressen schon (`apiServerCIDRs`). Name je Eintrag: die Adresse. *(mein Vorschlag nach
  Builder-Prüfung)*

### Fund verschwindet: nur „erneuert“ ist ausdrücklich *(geändert 20.12.2026, Marco: Variante 1)*

Der Agent merkt sich je **Fundort** (Art + Name, z. B. `kubelet/node-3`) das zuletzt gelesene
Zertifikat. „Erneuert“ wird **nicht** mehr aus dem Fehlen eines Tags geschlossen, denn Tags
fehlen auch bei Kappung, Neustart, Wechsel des Kubelet-Modus, Unerreichbarkeit über 24 Stunden
oder nicht lesbaren Bündeln. Stattdessen meldet der Agent Erneuerungen ausdrücklich.

- **Gleicher Fundort, anderer Fingerabdruck, alter Fingerabdruck sonst nirgends mehr**
  (erfolgreiche Lesung) → `renewed`: Der Agent meldet den alten Tag 24 Stunden lang als
  `renewed` (nur Tag). Nur das löst für benachrichtigte Geräte einmal `notice_resolved`
  („erneuert“) aus.
- **Alles andere ist still:** Ein Tag, der ohne `renewed` fehlt, löst keine Nachricht aus; der
  Vermerk beim Gerät bleibt unverändert, kehrt der Tag auf derselben Stufe zurück, gibt es keine
  neue Nachricht.
- **Fundort nicht erreichbar** (Timeout, 403, Fehler, nicht lesbar, leere Lesung): Der letzte
  bekannte Stand bleibt bis zu 24 Stunden gültig und wird weiter gemeldet; die App zeigt beim
  Eintrag „zuletzt gelesen vor …“. Danach fällt er weg wie „entfernt“: `withdrawn`, still.
- **Fundort entfernt** (Node gelöscht, Webhook/APIService gelöscht): Der Tag wird 24 Stunden lang
  mit `withdrawn` gemeldet → still entfernt, kein „erneuert“. Nie beides für einen
  Fingerabdruck; kommt er aus einer Lesung, gilt `renewed`.
- Die Hinweisliste des Berichts wird bei 64 glatt gekürzt (offene zuerst, dann `renewed`, dann
  `withdrawn`); ein abgeschnittener Eintrag ist harmlos, weil das bloße Fehlen still bleibt.
- Der Speicher ist im Agenten-Prozess; nach einem Neustart gilt bis zur ersten vollständigen
  Prüfung die Regel „keine Aussage“: `notices.cert` fehlt im Bericht, der Relay behält seinen
  Stand. Eine Erneuerung vor einem Neustart geht dabei verloren; das ist still, nie falsch.
- Mehrere Lesungen desselben Fundorts in einer Runde (validierende und mutierende
  Webhook-Konfiguration gleichen Namens) gelten zusammen.
- Bekannte Grenze: Verteilt eine einzige API-Server-Adresse auf mehrere API-Server (Lastverteiler),
  kann während einer laufenden Zertifikatsrotation „erneuert“ und danach erneut „läuft ab“ kommen,
  bis alle API-Server das neue Zertifikat haben.

### Kubelet-Prüfung

- Chart: `certificates.kubelet: true` (Standard). Bei `networkPolicy.enabled` gibt es neu
  `networkPolicy.nodeCIDRs: []` und `networkPolicy.kubeletPort: 10250`; die Egress-Regel
  entsteht nur, wenn `nodeCIDRs` gesetzt ist. **Kein Render-Fehler bei leerem `nodeCIDRs`**,
  damit bestehende Installationen das Upgrade überstehen. Das Chart gibt dem Agenten
  `--kubelet-certs=on|no-egress|off`: `no-egress`, wenn der Schalter an, die NetworkPolicy an
  und `nodeCIDRs` leer ist. Dann versucht der Agent keine Verbindung (kein Warten auf 5-s-
  Timeouts), meldet `NO_ACCESS`, und die App zeigt „Kubelet-Zertifikate nicht erreichbar –
  `networkPolicy.nodeCIDRs` setzen“. Bestehende Installationen mit NetworkPolicy sehen diesen
  Hinweis nach dem Upgrade, bis `nodeCIDRs` gesetzt ist; so gewollt, weil der Schalter
  standardmäßig an ist. `PARTIAL` = Zugang konfiguriert, aber einzelne Kubelets antworten
  nicht. *(mein Vorschlag nach Builder-Prüfung)*
- Ablauf: TLS-Handshake ohne Client-Zertifikat, Zertifikat lesen, sofort schließen. Keine
  HTTP-Anfrage. Server-Zertifikat wird dabei nicht geprüft (es wird nur gelesen, nichts
  vertraut oder gesendet). Zeitlimit 5 s, höchstens 10 gleichzeitig.
- Takt: alle 6 Stunden und für neue Nodes beim nächsten Puls. Übrige Quellen: alle 6 Stunden.
  *(mein Vorschlag; Zertifikate ändern sich selten)*

## Stufen und Anzeige

- Stufen nach Restlaufzeit: über 30 Tage ok, sonst `d30`, `d7`, `d1`, `expired`.
- An den Relay gehen nur Zertifikate ab `d30` (Tag aus dem Fingerabdruck, Stufe, Kurztext mit
  Art, Name, Subject-CN, Ablaufdatum).
- Erneuert = alter Fingerabdruck verschwindet → `notice_resolved` → Text „erneuert“.
- Schalter je Cluster in der App: aus / alle Stufen (`d30`) / nur 7 Tage und kürzer (`d7`).
  Standard: alle Stufen.

```
Detail ▸ Zertifikate            geprüft vor 2 h
  ● kubelet  node-3          läuft ab in 5 Tagen      (rot)
  ● apiserver                läuft ab in 24 Tagen     (gelb)
  ● cluster-ca               läuft ab in 9 Jahren
  ● webhook-ca  cert-manager-webhook   in 2 Jahren
  ⓘ Kubelet: nur Serving-Zertifikat sichtbar
```

Gelb ab 30 Tagen, Rot ab 7 Tagen und bei abgelaufenen. Kachel: Symbol mit Anzahl, sobald
mindestens ein Zertifikat ab `d30` ist.

## Protokoll Agent → App

`Pulse` bekommt `CertCheck certs = 25`: `checked_time`, `repeated Certificate certificates`
(`repeated CertSource sources` mit `kind` + `name` – erster Eintrag ist der Hauptfundort für
Anzeige und Kurztext, Reihenfolge wie in der Tabelle oben –, `subject`, `not_after`,
`fingerprint`, `google.protobuf.Timestamp last_read`), `KubeletCertState kubelet_state`
(`OFF`, `NO_ACCESS`, `PARTIAL`, `OK`), `int32 kubelets_unreachable`. Höchstens 50 Einträge,
kürzeste Restlaufzeit zuerst. Additiv, Protokoll-Stufe bleibt.

## Reihenfolge

Erst CVE-Plan auf den gemeinsamen Hinweis-Weg umstellen und bauen (dort entsteht der Weg), dann
Zertifikate darauf, dann Rollouts (unabhängig). Noch ist nichts davon gebaut; keine Migration alter
Namen nötig.

## Tests (Auszug)

- Zertifikat mit Ablauf in 31/30/7/1/0 Tagen → ok/`d30`/`d7`/`d1`/`expired`.
- `caBundle` mit zwei Zertifikaten → zwei Einträge; gleicher Fingerabdruck aus zwei Quellen →
  ein Eintrag.
- Kubelet-Handshake: httptest-TLS-Server liefert Zertifikat; Timeout → `kubelets_unreachable`.
- Ohne Recht auf die ConfigMap (403) → übrige Quellen laufen weiter, Hinweis im Log einmal.
- Chart: `certificates.kubelet=false` → keine Egress-Regel, keine Prüfung; `nodeCIDRs` leer →
  rendert ohne Fehler, ohne Regel.
- Kubelet `node-3` einmal nicht erreichbar → alter Stand bleibt, kein „erneuert“; nach 24 h →
  entfällt still. Node gelöscht → `withdrawn`. Neues Zertifikat am selben Fundort → „erneuert“.
- Zwei API-Server-Adressen mit verschiedenen Zertifikaten → zwei Einträge.
- Relay: Stufe `d30 → d7` → genau eine neue Mitteilung an Geräte mit `d7`-Schwelle oder
  niedriger.
- Ende-zu-Ende im docker-lab (Talos): Kubelet- und API-Server-Zertifikat erscheinen.
