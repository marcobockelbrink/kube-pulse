# Relay-Server / Relay server

[Deutsch](#deutsch) · [English](#english)

## Deutsch

Der Relay ist ein kleiner, optionaler Go-Dienst außerhalb der Cluster. Er nimmt
**Feedback** aus der App an und reicht **Push-Benachrichtigungen** über Apple (APNs) und
Google (Firebase Cloud Messaging, FCM) weiter
(Entwurf: [Spec](superpowers/specs/2026-12-09-push-feedback-design.md)).

Für Überwachung, Anmeldung und Verlauf ist er nie nötig. Die Apps sprechen ihn nur an,
wenn Push für einen Cluster an ist (Anmeldung, Schlafzeit, Stand, auch für die Widgets), und die iOS-App, wenn
jemand Feedback absendet; ohne Internet zeigt sie dann „Ohne Internet nicht möglich – schreib an
app@bockelbrink.net“ und behält die Eingaben.

### Endpunkte

| Endpunkt | Zweck |
|---|---|
| `POST /v1/feedback` | Feedback (multipart): `text`, `email` (optional), `app_version`, `os_version`, `install_id`, bis zu 3 × `image` |
| `PUT /v1/subscriptions/{cluster_id}/{device_id}` | Push-Anmeldung eines Geräts (JSON, unterschrieben mit `subscribe_key`) |
| `DELETE /v1/subscriptions/{cluster_id}/{device_id}` | Abmeldung (unterschrieben mit `subscribe_key`; fehlt sie schon, trotzdem `200`) |
| `POST /v1/clusters/{cluster_id}/status` | Statusmeldung des Agents, beim Beenden seine Abmeldung (JSON, unterschrieben mit `report_key`) |
| `PUT /v1/clusters/{cluster_id}/sleep/{device_id}` | Schlafzeit des Clusters setzen (JSON, unterschrieben mit `subscribe_key`) |
| `DELETE /v1/clusters/{cluster_id}/sleep/{device_id}` | Schlafzeit entfernen (unterschrieben mit `subscribe_key`; fehlt sie schon, trotzdem `200`) |
| `GET /v1/clusters/{cluster_id}/state/{device_id}` | Schlafzeit, letzte Meldung, Ampelfarbe (`status`, schlechteste Replika der letzten 20 min; fehlt ohne Meldung, nach der Abmeldung und bis zur ersten Meldung nach einem Relay-Start), laufendes Update (`updating`) und Abmeldung lesen (unterschrieben mit `subscribe_key` oder dem Leseschlüssel des Geräts) |
| `PUT /v1/clusters/{cluster_id}/settings` | Verschlüsselte Cluster-Einstellungen des Agents ablegen (JSON, unterschrieben mit `report_key`) |
| `GET /v1/clusters/{cluster_id}/settings` | Sie abholen (unterschrieben mit `report_key`, leerer Body, `ETag`) |
| `GET /v1/cve/kubernetes` | Öffentliche CVE-Liste zum Kubernetes-Kern für die Agents (JSON, mit `ETag`) |
| `GET /v1/kubernetes/releases` | Öffentliche Liste der Kubernetes-Versionen für die Agents (JSON, mit `ETag`) |
| `GET /healthz` | Lebenszeichen, liefert `ok` |

Alles andere antwortet `404 not_found`; eine falsche Methode auf `/v1/feedback`, `/v1/cve/kubernetes` und `/v1/kubernetes/releases` `405 method_not_allowed`. Die maschinenlesbare Beschreibung steht in
[relay-openapi.yaml](relay-openapi.yaml) (OpenAPI 3.1); ein Test hält sie mit den Routen
des Servers gleich.

**Fehler** sind Problem-Dokumente nach RFC 9457 (`application/problem+json`), zum Beispiel
`{"type":"about:blank","title":"Not Found","status":404,"error":"unknown_cluster"}`. Das Feld
`error` trägt den Code aus den Tabellen unten. Antworten `429` und `503 busy` nennen in
`Retry-After` die Sekunden bis zum nächsten sinnvollen Versuch (Tageslimits: bis Mitternacht
UTC; Statusmeldungen: bis die älteste Meldung aus dem Stundenfenster fällt).

**Header auf jeder Antwort:** `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` (Ausnahme: CVE-Liste),
`Strict-Transport-Security: max-age=31536000`,
`Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`,
`Referrer-Policy: no-referrer`.

**Ohne Relay:** Push ist im Chart aus (`push.enabled: false`). Dann baut der Agent keine
Verbindung nach außen auf, und die Netzwerk-Policy gibt keinen Ausgang frei – Cluster ohne
Internet (air-gapped) laufen ohne Einschränkung. Nur Push, der CVE-Abgleich (die Liste kommt
vom Relay) und das Feedback aus der App brauchen den Relay.

### CVE-Liste

Der Relay lädt alle 6 Stunden (`--cve-every`) die bekannten Sicherheitslücken im
Kubernetes-Kern und liefert sie unter `GET /v1/cve/kubernetes` als eine Liste aus. Die Agents
holen sie und gleichen sie mit den Versionen ihres Clusters ab; der Relay erfährt dabei nichts
über die Cluster.

- **Quellen:** [OSV](https://osv.dev) (Paket `k8s.io/kubernetes`, `--cve-osv-url`) und der
  [offizielle Kubernetes-CVE-Feed](https://kubernetes.io/docs/reference/issues-security/official-cve-feed/)
  (`--cve-feed-url`). Zusammengeführt wird über die CVE-Nummer; hat OSV die CVE, gilt OSV,
  der Feed ergänzt nur fehlende (OSV hinkt neuen CVEs oft hinterher).
- **Nur der Kern:** kube-apiserver, kubelet und kube-proxy. Die Komponente kommt, in dieser
  Reihenfolge, aus den Versionszeilen des Feeds, aus den Go-Importpfaden in OSV
  (`pkg/kubelet`, `pkg/volume` → kubelet; `pkg/proxy` → kube-proxy; `pkg/registry`,
  `plugin/pkg/admission` u. a. → kube-apiserver; `pkg/controller` → kein Kern) oder aus
  Stichworten im Text (etwa „admission“, „NodeRestriction“ → kube-apiserver; „volume“,
  „gitRepo“, „Windows nodes“ → kubelet). Betrifft eine CVE mehrere davon, steht
  `kubernetes` als Komponente. Alles andere (Add-ons, Client-Bibliotheken, ingress-nginx)
  fällt weg; jede verworfene CVE steht als Info-Zeile im Log.
- **Schweregrad** aus dem CVSS-3-Vektor, sonst aus der GHSA-Stufe, sonst „medium“.
  **Versionen** aus den OSV-Bereichen bzw. den Zeilen „Affected Versions“/„Fixed Versions“
  im Feed; ist dort nichts lesbar, steht die CVE ohne Bereiche in der Liste und trifft nie.
  Zurückgezogene Meldungen behalten `"withdrawn": true`.
- **Letzte gute Liste:** Schlägt eine der beiden Quellen fehl oder kommt nichts zurück,
  bleibt die bisherige Liste unverändert stehen (Error-Zeile im Log). Die Liste liegt auch in
  der Datenbank und steht nach einem Neustart sofort wieder bereit; ist sie jünger als
  `--cve-every`, wartet der nächste Abruf entsprechend.
- **Antwort:** `200` mit `ETag` und `Cache-Control: public, max-age=3600`; passt
  `If-None-Match`, `304` ohne Inhalt. Vor dem ersten erfolgreichen Abruf `503
  cve_list_unavailable`. Höchstens 500 Abrufe je Adresse und Tag (`429 rate_limited`).
  Jede Quelle darf je Abruf höchstens 16 MiB liefern (bei OSV über alle Seiten zusammen);
  Weiterleitungen folgt der Relay nur über https zum selben Host.
- **Ausgehende Verbindungen:** Mit eingeschalteter Liste ruft der Relay alle `--cve-every`
  (Vorgabe 6 h, beim Start sofort, wenn keine jüngere Liste gespeichert ist) per HTTPS
  `POST https://api.osv.dev/v1/query` (ggf. mehrere Seiten) und
  `GET https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json` auf.
  Wer den Ausgang des Relays beschränkt, gibt `api.osv.dev` und `kubernetes.io` auf Port 443
  frei (bzw. die Hosts aus `--cve-osv-url`/`--cve-feed-url`); sonst bleibt die Route bei
  `503 cve_list_unavailable` bzw. bei der letzten guten Liste. Beide Adressen müssen `https`
  sein; `http` nimmt der Relay nur für die eigene Maschine (`localhost`, `127.0.0.1`, `::1`).
- **Abschalten:** `--cve-every 0`; die Route antwortet dann `404 not_found`, und der Relay
  baut keine Verbindung zu OSV oder kubernetes.io auf. Die Agents finden dann keine Liste;
  die App zeigt dauerhaft „Die CVE-Liste wird noch geladen“, Mitteilungen gibt es keine.

### Kubernetes-Versionen

`GET /v1/kubernetes/releases` nennt je Kubernetes-Version den neuesten Patch und das Ende des Supports. Die Agents holen die
Liste und vergleichen selbst; der Relay erfährt nicht, welche Version ein Cluster hat.

- **Quelle:** `schedule.yaml` und `eol.yaml` des Kubernetes-Projekts
  ([`kubernetes/website`](https://github.com/kubernetes/website/tree/main/data/releases)), alle 6 Stunden
  (`--releases-every`). Patches und Versionen mit Datum in der Zukunft zählen nicht. Ist ein Eintrag unlesbar oder eine
  Datei nicht erreichbar, bleibt die letzte gute Liste stehen, auch über Neustarts.
- **Antwort, Grenzen und Weiterleitungen** wie bei der CVE-Liste (`ETag`, 500 Abrufe je Adresse und Tag); vor dem ersten Abruf
  `503 release_list_unavailable`. Jede Datei darf höchstens 1 MiB groß sein.
- **Ausgehende Verbindung:** `raw.githubusercontent.com` auf Port 443. `--releases-every 0` schaltet die Liste ab (`404`);
  die App zeigt dann nur die Versionen des Clusters, ohne Einordnung.

### Push

Ablauf und Datenschutz: [architecture.md → Push](architecture.md#push). Kurz: Der Agent
meldet nur `green`/`yellow`/`red` und verschlüsselte Details; der Relay kennt keine
Clusternamen und kann die Details nicht lesen.

- **Unterschrift:** Header `KP-Timestamp` (Unix-Sekunden) und `KP-Signature` =
  Hex(HMAC-SHA256(Schlüssel, `METHODE\nPFAD\nZEITSTEMPEL\nHex(SHA-256(Body))`)), gültig ±300 s.
  Der Pfad enthält `cluster_id` und `device_id` – eine Unterschrift gilt nur für genau dieses
  Gerät. Jede unterschriebene Anfrage wirkt nur einmal: Wer genau dieselbe Anfrage noch einmal
  schickt (etwa mitgeschnitten), bekommt `409 replayed`. Eine abgelehnte Anfrage darf
  unverändert wiederholt werden. Der Relay merkt sich die Unterschriften nur im Speicher
  (je 10 min). Läuft die erste noch, bekommt die gleiche `503 busy` mit `Retry-After: 1`.
  Jeder Cluster hat eine eigene Quote (200 gemerkte Anfragen); wer sie überschreitet, bekommt
  `503 busy` statt ungeschützter Ausführung – andere Cluster bleiben unberührt. Ist die
  Gesamtgrenze (200 000) erreicht, verdrängt eine neue Anfrage den ältesten abgeschlossenen
  Eintrag, statt abgewiesen zu werden. An- und Abmeldungen und Änderungen der Schlafzeit sind zusammen auf 120 je Cluster und Stunde
  begrenzt (`429` mit `Retry-After`; gezählt erst nach geprüfter Unterschrift). Das Lesen des
  Stands hat ein eigenes Kontingent; auch dort gilt jede Unterschrift einmal (`409 replayed`, ohne das Kontingent zu belasten), eine App fragt also höchstens einmal je Sekunde und Gerät. Fehler, die der Go-HTTP-Server selbst vor dem Relay-Code erzeugt (kaputte
  Anfrage, zu große Header), sind schlichte `400`/`431` ohne Problem-Dokument.
- **Cluster-Einstellungen (Agent):** `PUT /v1/clusters/{cluster_id}/settings` mit
  `{"version": <ganze Zahl von 1 bis 2^53>, "blob": "<kanonisches Base64, 1–512 Zeichen>"}`, unterschrieben mit dem
  `report_key` des Clusters wie die Statusmeldung (Methode, Pfad, Zeit und Body gehen in die
  Unterschrift ein; beim `GET` ist der Body leer). Der Blob ist für den Relay undurchsichtig
  (AES-GCM des Agents mit einem eigenen Schlüssel, per HKDF-SHA256 aus `push_key` abgeleitet, Info `kube-pulse/v1/settings`; der Relay kennt `push_key` nicht und kann den Blob weder lesen noch fälschen, Geräte ebenso wenig; der Relay entschlüsselt nie): geprüft werden nur Base64 und Länge. Der
  Relay speichert je Cluster genau einen Stand und nimmt nur eine **höhere** `version` an;
  eine gleiche oder niedrigere ergibt `409 conflict` mit der gespeicherten `version` im
  Problem-Dokument. `GET` liefert `200 {"version","blob"}` mit `ETag: "<version>"`; passt
  `If-None-Match`, antwortet er `304`. Ist nichts gespeichert oder der Cluster unbekannt:
  `404 not_found` (ein älterer Relay ohne diese Routen antwortet ebenso). Geräte
  (`subscribe_key`) können hier weder schreiben noch lesen (`401 bad_signature`). Body über
  1 KB: `413 too_large`. Das Ablegen hat ein eigenes Kontingent (60 je Cluster und Stunde, `429`),
  das Abholen zählt bei den Abfragen des Stands (1200). Mit dem Cluster verschwinden auch die
  Einstellungen (`ON DELETE CASCADE`). Fragen beide Replikas in derselben Sekunde ab, tragen die
  `GET`-Anfragen dieselbe Unterschrift (kein Body, gleicher Pfad): die zweite bekommt
  `409 replayed` und fragt sofort einmal mit neuem Zeitstempel nach, notfalls beim nächsten
  Bericht (Agent bis 1.5.0: immer erst dann). Das ist gewollt und kein Fehler.
- **Leseschlüssel für den Stand (Uhr):** `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`,
  32 Byte. Das Handy leitet ihn ab und gibt ihn der Uhr; der `subscribe_key` bleibt auf dem Handy. Der
  Relay rechnet ihn nach und speichert nichts dazu. Er gilt nur für
  `GET /v1/clusters/{cluster_id}/state/{device_id}` mit genau dieser Geräte-ID; An- und Abmelden,
  Schlafzeit, andere Geräte und andere Cluster ergeben `401 bad_signature`. Wer ihn hat, sieht Ampelfarbe,
  letzte Meldung, Abmeldung, Schlafzeit und ob ein Update läuft, sonst nichts. **Er lässt sich nicht einzeln sperren**, auch
  nicht durch Abmelden des Geräts: Er gilt, bis der Agent einen neuen `push_key` bekommt (danach
  zeigt er nur noch den letzten Stand der alten `cluster_id`, bis der Relay sie nach 90 Tagen löscht). Abfragen damit
  zählen zum Kontingent des Stands (1200). Testvektor: `state_read_key` in `testdata/push/vectors.json`.
- **Erstkontakt:** Kennt der Relay die `cluster_id` nicht, antwortet er `404 unknown_cluster`;
  der Agent schickt die Meldung dann einmal mit `keys` (`report_key`, `subscribe_key`). Der
  Relay legt den Cluster nur an, wenn SHA-256(`report_key` ‖ `subscribe_key`) die
  `cluster_id` ergibt und die Unterschrift mit diesem `report_key` stimmt. Bei bekannten
  Clustern werden `keys` ignoriert – gespeicherte Schlüssel werden nie ersetzt.
- **Anmeldung:** `platform` = `ios` (`token` Hex, 64–200 Zeichen) oder `android` (FCM-Token, 100–1024 Zeichen), `environment` nur
  `production` (TestFlight und App Store; sonst `400 unsupported_environment`), Schalter
  `red`, `yellow`, `green`, `details`, optional `unreachable` und `notice_min` (je Hinweisart die niedrigste
  Stufe, z. B. `{"cve":"high"}`, `{"cert":"d7"}`, `{"node":"lost"}` oder `{"support":"due"}`; fehlt das Feld, gibt es keine Hinweise). Nach einer Anmeldung bei einem schon roten Cluster geht
  der Push sofort raus, ohne auf die nächste Meldung zu warten – sofern der Relay seit seinem
  Start schon eine Meldung dieses Clusters bekommen hat (der Replika-Stand liegt nur im
  Speicher). Sonst kommt der Push mit dem nächsten Herzschlag des Agents (spätestens 15 min).
- **„Wieder grün“** geht nur an Geräte, denen vorher Rot oder Gelb tatsächlich gepusht wurde;
  ein still vermerkter Stand (Schalter aus) zählt nicht.
- **Statusmeldung:** `replica` (16 Hex), `status` (`green|yellow|red`), `time` (RFC 3339),
  `details` (optional, Base64, ≤ 2048 Zeichen), `notices` (optional, je Art `cve`, `cert`, `node` oder `support` eine Liste
  mit `tag` (32 Hex), `level`, `d` (Base64, ≤ 256 Zeichen), `withdrawn`, `renewed` (nur Tag, Stufe und `d` leer; nicht zugleich mit `withdrawn`); höchstens 64 je Art,
  Tags je Art eindeutig, bei `bye` nicht erlaubt; fehlt eine Art, bleibt sie unverändert, eine
  leere Liste heißt „keine offen“). Arten, die der Relay nicht kennt (neuerer Agent), werden
  ungeprüft verworfen, der Bericht gilt trotzdem; bekannte Arten werden streng geprüft. Größe des
  Bodys: 4 KiB Grundbudget plus je bekannter Hinweisart und einmal als Zuschlag für unbekannte
  Arten 64 × (256 + 128) Byte (derzeit 124 KiB); größere Berichte werden mit
  `413 too_large` abgelehnt. Lehnt der Relay einen Bericht mit Hinweisen mit 400 oder 413 ab,
  schickt der Agent ihn sofort einmal ohne `notices` und lässt die Hinweise eine Stunde weg.
- **Update läuft (`updating`):** Optionales Feld der Statusmeldung (Wahrheitswert), solange ein Plattform-Update
  läuft. Der Stand nennt `updating: true`, solange mindestens eine Replika mit Meldung in den letzten 20 min es
  meldet; sonst fehlt das Feld. Die Farbe `status` bleibt davon unberührt, Mitteilungen löst es weder aus noch
  ändert es sie. Es liegt nur im Speicher; die Abmeldung einer Replika löscht es. Der Relay erfährt so, dass ein
  Update läuft, nicht welches. Ältere Relays lehnen das Feld mit 400 ab; der Agent meldet dann ohne es weiter und
  versucht es nach einer Stunde wieder.
- **Abmeldung:** Beim Beenden (SIGTERM) schickt der Agent ab v0.8.0 einmal eine Meldung mit
  `status: bye`, ohne `details` und `keys` (ein Versuch, höchstens 5 s). Sie zählt nicht als
  Meldung. Der Cluster gilt erst als abgemeldet, wenn sich die letzte dem Relay bekannte
  Replika abgemeldet hat; jede Statusmeldung hebt die Abmeldung auf. Ein Rollout (neue Pods
  melden, alte melden sich ab) bleibt so unauffällig. In den ersten 20 Minuten nach einem
  Start des Relays zählt die Abmeldung eines Clusters, von dem er seither keine Meldung hat,
  noch nicht.
- **Nicht erreichbar:** Meldet sich ein Cluster 20 Minuten nicht (ab der letzten Meldung oder
  der Abmeldung), bekommen Geräte mit dem Schalter `unreachable` einmal die Mitteilung
  `unreachable`. Meldet er danach grün, folgt `reachable`; meldet er rot oder gelb, nur die
  übliche Mitteilung. Der Schalter ist optional und ohne Angabe aus, ältere Apps bekommen diese
  Mitteilungen also nie. Die Prüfung arbeitet aus der Datenbank und übersteht einen Neustart.
- **Hinweise (Art `cve`):** Der Relay vereinigt die Funde aller Replikas, die die Art im
  Replika-Fenster (20 min) gemeldet haben, und speichert je Fund nur Tag, Stufe und den
  verschlüsselten Kurztext. Ein Gerät mit `notice_min` bekommt `notice_new`, sobald ein Fund
  seine Schwelle erreicht; steigt die Stufe eines schon gemeldeten Funds, wird das still
  vermerkt. Verschwindet ein gemeldeter Fund, weil er behoben ist, kommt `notice_resolved`;
  eine zurückgezogene CVE (`withdrawn`) wird still entfernt, ohne Mitteilung. Bis zu 3 neue Funde gehen einzeln raus (mit Kurztext, falls `details`
  an ist), mehr auf einmal als Sammelmitteilung ohne Text (`n` = Anzahl, `lvl` = höchste
  Stufe). Je Gerät höchstens eine Hinweis-Mitteilung alle 5 Minuten, unabhängig von den
  Statusmitteilungen; Schlafzeit, Massenschutz und Selbstprüfung gelten für Hinweise nicht.
  In den ersten 20 Minuten nach einem Start des Relays kommen Hinweise nur hinzu und werden
  nie als behoben gemeldet, weil sich noch nicht alle Replikas gemeldet haben.
- **Hinweise (Art `cert`, ablaufende Kern-Zertifikate):** Gleiche Regeln wie bei `cve`, mit
  anderen Stufen: `d30` (30 Tage oder weniger), `d7`, `d1`, `expired` (Reihenfolge niedrig zu
  hoch). `tag` wird wie bei `cve` aus dem Fingerabdruck des Zertifikats gebildet (32 Hex; der Relay sieht den Fingerabdruck nicht), `d` ist der Kurztext
  (Art, Name, Subject-CN, Ablaufdatum). Der Unterschied ist `pushEveryRise`: Bei `cve` wird ein
  Aufstieg oberhalb der Geräteschwelle still vermerkt, bei `cert` meldet **jeder** Aufstieg
  (`d30` → `d7` → `d1` → `expired`) neu, solange er die Schwelle des Geräts erreicht oder
  übersteigt; so kommt jede Stufe einmal. Ein Gerät mit `notice_min` `{"cert":"d7"}` bekommt
  `d30` nicht, aber `d7`, `d1` und `expired`. „Erneuert“ ist ausdrücklich (`explicitResolve`):
  Nur ein Eintrag mit `renewed: true` (Tag, sonst leer) löst für Geräte, denen der Hinweis gemeldet
  wurde, einmal `notice_resolved` („erneuert“) aus; der Agent meldet ihn 24 h lang. Ein Tag, der aus
  anderem Grund fehlt (Kappung, Neustart des Agents, Moduswechsel Kubelet, unerreichbar, nicht lesbar),
  bleibt still, und der Vermerk beim Gerät bleibt; kehrt er auf derselben Stufe zurück, kommt keine neue
  Nachricht. `renewed` ist nur bei Arten mit `explicitResolve` (`cert`, `node`, `support`) erlaubt (sonst 400). Ein entfernter Fundort (`withdrawn`,
  z. B. Node gelöscht) wird still entfernt; der Vermerk beim Gerät bleibt auch dann. Die Ampel bleibt unberührt. Bis zu 3 neue Funde gehen einzeln
  raus, mehr als Sammelmitteilung; Sperre und Startfenster wie bei `cve`.
- **Hinweise (Art `node`, ungeplant verschwundene Nodes):** Eine Stufe: `lost`. `tag` wird aus
  Node-Name und `creationTimestamp` gebildet (32 Hex; ein ersetzter Node gleichen Namens ist ein
  neuer Fund, beide Replikas melden denselben Tag und ergeben eine Mitteilung), `d` ist der
  Kurztext (Name, Zeitpunkt, letzter Zustand `ready`/`notready`, Minuten NotReady, ohne
  vorheriges Sperren). Auflösung wie bei `cert` (`explicitResolve`), aber der Agent sendet nie
  `renewed`: Es gibt keine „behoben“-Mitteilung, auch nicht, wenn ein Ersatz-Node kommt. Der
  Fund bleibt 24 h offen und geht danach 24 h lang als `withdrawn` (still, Vermerk beim Gerät
  bleibt), dann wird er vergessen. Der Agent meldet die Art erst, wenn er die Node-Liste per
  Watch kennt (sonst fehlt sie im Bericht und der Stand bleibt unverändert). Es gibt keinen
  Aufstieg (nur `lost`). Bis zu 3 neue Funde gehen einzeln raus, mehr als Sammelmitteilung;
  Sperre und Startfenster wie bei `cve`. Die Ampel bleibt unberührt.
- **Hinweise (Art `support`, Support-Ende der Kubernetes-Version):** Eine Stufe: `due`. Der Agent meldet 60 Tage
  vorher, 14 Tage vorher und nach dem letzten Tag je einen Hinweis, immer nur den aktuellen und mit eigenem `tag` aus
  Nebenversion und Zeitpunkt (32 Hex). `d` ist der Kurztext (Nebenversion, letzter Tag mit Support). Der Zeitpunkt steht
  bewusst nicht in der Stufe: Sie geht im Klartext an Relay, Apple und Google, und „noch 60 Tage“ verriete die Version.
  Auflösung wie bei `node`: Fehlt der Tag (Update, nächster Zeitpunkt), bleibt es still, der Vermerk beim Gerät bleibt,
  und derselbe Tag meldet nicht erneut (außer das Gerät war zwischendurch ganz abgemeldet). Für Anbieter-Versionen (GKE, EKS, k3s …) meldet der Agent eine leere Liste. Was
  bleibt: Der Relay sieht (ebenso Apple und Google am Push), **wann** ein solcher Hinweis zum ersten Mal kommt; fällt das genau auf 60 Tage vor einem
  bekannten Support-Ende, lässt sich die Nebenversion vermuten. Die Ampel bleibt unberührt.
- **Schlafzeit:** Zeitzone (IANA-Name) und 1 bis 14 Wochenfenster (`day` 1 = Montag bis 7 =
  Sonntag, `time` `HH:MM`; Beginn eingeschlossen, Ende nicht; über Mitternacht und über das
  Wochenende erlaubt). Sie gehört zum Cluster und gilt für alle Geräte; jedes Gerät mit dem
  `subscribe_key` darf sie ändern. In der Schlafzeit gibt es kein `unreachable`, auch wenn die
  20 Minuten erst in ihr ablaufen. Hat sich der Cluster 20 Minuten nach der Weckzeit nicht
  gemeldet, kommt `not_awake` (nicht zusätzlich zu einem früheren `unreachable`). Eine
  Schlafzeit unterdrückt nie Rot, Gelb oder Grün. Der Relay rechnet mit eingebetteten
  Zeitzonen-Daten, Sommerzeit eingeschlossen: Die Uhrzeit bleibt Ortszeit. Gibt es eine Uhrzeit
  am Tag der Umstellung nicht, rückt sie um die Länge der Lücke vor (02:30 wird 03:30); gibt es
  sie zweimal, gilt das erste Vorkommen. Die gemeinsamen Testvektoren
  (`testdata/push/vectors.json`, `sleep` und `sleep_dst`) legen das für Relay und Apps fest.
- **Schonfrist und Massenschutz:** In den ersten 20 Minuten nach seinem Start verschickt der
  Relay keine dieser Mitteilungen; die Agenten melden in dieser Zeit ihren Stand neu.
  Verstummen innerhalb von 20 Minuten mindestens drei Cluster und mehr, als noch melden, hält
  der Relay ihre Mitteilungen zurück und loggt höchstens einmal je Minute die Error-Zeile
  „notify: many clusters went silent together, unreachable notices are held“: Dann ist eher der
  Relay selbst nicht erreichbar. Abgemeldete und schlafende Cluster zählen nicht mit. Endet der
  Zustand, gilt noch einmal die Schonfrist. Zurückgehalten wird eine Mitteilung höchstens 40
  Minuten über ihre Fälligkeit hinaus, damit niemand mit eigenen, gemeinsam verstummten
  Clustern fremde Mitteilungen unterdrücken kann. **Grenze des Schutzes:**
  Die Agenten melden versetzt, darum werden die Cluster bei einem Ausfall auf der Seite des
  Relays nacheinander fällig. Der Schutz greift erst, wenn die Bedingung erfüllt ist; bis dahin
  kann etwa die Hälfte der Cluster eine Mitteilung bekommen (gefolgt von `reachable`, sobald
  sie wieder melden). Die Selbstprüfung schließt diese Lücke.
- **Selbstprüfung (`RELAY_PUBLIC_URL`):** Ist die öffentliche Adresse des Relays eingestellt,
  ruft er alle 30 Sekunden sein eigenes `/healthz` über diese Adresse auf, also über DNS, TLS
  und den Reverse-Proxy wie ein Agent. Scheitert das zweimal in Folge, verschickt er keine
  Mitteilungen über stille Cluster mehr (Error-Zeile „selfcheck: relay cannot reach its own
  public address, unreachable notices are held“, wiederholt alle 10 Minuten), bis die Adresse
  wieder antwortet und weitere 10 Minuten vergangen sind; so lange brauchen die Agenten
  höchstens, um sich zurückzumelden. Danach gehen die liegen gebliebenen Mitteilungen der
  Cluster raus, die weiter still sind. Jede Prüfung baut eine neue Verbindung auf. Rot, Gelb
  und Grün gehen weiter raus. Die Prüfung erkennt
  die eigene Antwort an einem Zufallswert (`KP-Probe` hin, `KP-Probe-Reply` als HMAC zurück):
  Zeigt die Adresse nach einem Umzug auf einen anderen Relay, gilt sie als nicht erreicht, und
  der alte Relay verschickt keine falschen Mitteilungen. **Grenzen:** Eine Prüfung, die seit
  dem Start nie gelang, wird nicht beachtet (Error-Zeile mit `RELAY_PUBLIC_URL`), denn eine
  falsch eingestellte Adresse soll keinen Ausfall verschweigen. Die Prüfung läuft vom Relay
  aus; sie beweist nicht, dass jeder Agent den Relay erreicht, und ein Ausfall, bei dem der
  Relay seine eigene Adresse intern noch erreicht (etwa über den lokalen Proxy bei einer
  Störung der Zuleitung, solange der Name noch auflösbar ist), bleibt unentdeckt. Dort hilft
  weiter der Massenschutz.
- Body je Anfrage ≤ 4 KiB (Statusmeldung mit Hinweisen bis 124 KiB, Einstellungen 1 KiB), `Content-Type: application/json`, genau ein Objekt ohne unbekannte
  Felder; `cluster_id` und `device_id` je 32 Hex-Zeichen (klein).

| Fehler | Bedeutung |
|---|---|
| `400 invalid_field` | Pfad, Content-Type oder Feld ungültig |
| `400 unsupported_environment` | `environment` ist nicht `production` |
| `401 bad_signature` | Unterschrift fehlt, falsch, älter/neuer als 300 s, oder `keys` passen nicht zur `cluster_id` |
| `404 unknown_cluster` | Cluster unbekannt (Anmeldung; Statusmeldung ohne `keys`) |
| `409 too_many_devices` | schon 50 Geräte für diesen Cluster |
| `404 not_found` | Einstellungen: Cluster unbekannt oder nichts gespeichert |
| `409 conflict` | Einstellungen: `version` nicht höher als die gespeicherte (diese steht im Body) |
| `409 replayed` | genau diese unterschriebene Anfrage hat schon gewirkt |
| `413 too_large` | Body über der Grenze der Route |
| `429 rate_limited` | Grenze erreicht (siehe unten) |
| `500 internal` | Fehler im Relay (etwa Datenbank); der Agent versucht es später erneut |
| `503 push_unavailable` | kein Push-Dienst eingerichtet, für Anmeldungen: der Dienst dieser Plattform (APNs für `ios`, FCM für `android`) fehlt, oder 100 000 Cluster erreicht |
| `503 busy` | gleiche Anfrage läuft noch, oder Quote gemerkter Anfragen voll; nach `Retry-After` erneut |

| Grenze | Wert |
|---|---|
| Statusmeldungen und Abmeldungen je Cluster | 60 je rollierende Stunde (Überschuss gezählt, Sammel-Log höchstens einmal je Minute) |
| An- und Abmeldungen, Schlafzeit setzen/entfernen je Cluster | zusammen 120 je rollierende Stunde |
| Einstellungen ablegen je Cluster | 60 je rollierende Stunde |
| Stand lesen je Cluster | 1200 je rollierende Stunde |
| Neue Cluster je IP-Adresse (IPv6: je /56) | 10 je Tag |
| Cluster insgesamt | 100 000 |
| Geräte je Cluster | 50 |

Grenzen zählen erst nach gültiger Unterschrift: Fremde können das Kontingent eines Clusters
nicht verbrauchen.

- **Wer Cluster anlegen kann:** jeder. Ein Cluster entsteht beim Erstkontakt mit selbst
  erzeugten Schlüsseln; der Relay prüft nur, dass Schlüssel und `cluster_id` zusammenpassen.
  Dagegen schützen die Grenzen: 10 neue Cluster je IP-Adresse (IPv6: je /56) und Tag, 100 000
  insgesamt. Ist die Tabelle voll, bekommen **neue** Cluster `503 push_unavailable`, bis der
  Aufräumlauf Cluster ohne Meldung seit 90 Tagen entfernt; bestehende Cluster melden und pushen
  weiter. Der Relay loggt das als Error („push: cluster limit reached“, höchstens einmal je
  Minute).
- **Viele Cluster hinter einem NAT:** Die 10 neuen Cluster je Adresse und Tag gelten für alle
  Cluster hinter derselben öffentlichen Adresse. Der 11. meldet sich erst am nächsten Tag an;
  sein Agent wiederholt die Meldung bis dahin mit Wartezeit (bis 5 min) und läuft sonst normal.
- **Abgewiesene Anfragen** (falsche Unterschrift, ungültige Felder …) sperren keine Adresse –
  sonst könnten Fremde hinter demselben NAT gültige Anfragen aussperren. Einzelne Abweisungen
  stehen nur im Debug-Log; im Info-Log erscheint höchstens einmal je Minute eine Sammelzeile je
  Fehlercode („push rejected“, `code`, `count`). Wer zusätzlich drosseln will, kann am
  Reverse-Proxy (z. B. Caddy) eine Rate-Grenze ergänzen.
- **Einrichtungsfehler** bei APNs (`BadTopic`, `TopicDisallowed`, `MissingTopic`, Zertifikat,
  sonstige `403`) und FCM (jede `403`, auch `SENDER_ID_MISMATCH`, Ablehnung am Token-Endpunkt)
  verbrauchen keinen Alarm: Der Relay versucht es weiter und loggt höchstens
  einmal je Minute eine Error-Zeile, ohne Token.

- Gespeichert je Cluster: `cluster_id`, `report_key`, `subscribe_key`, Zeit der letzten
  Meldung, Zeit der Abmeldung, Schlafzeit. Je Gerät: `device_id`, Push-Token, Schalter, zuletzt gemeldeter und zuletzt
  gepushter Status, Zeit des letzten Pushes. Außerdem je Cluster verschlüsselte Einstellungen mit Version und
  offene Hinweise (Art, Kennzeichen, Stufe, verschlüsselter Kurztext), je Gerät Plattform, Schwelle je
  Hinweisart und schon gemeldete Hinweise; dazu einmal die CVE-Liste. Der Replika-Stand liegt nur im Speicher.
- Aufräumen: Cluster samt Anmeldungen nach 90 Tagen ohne Meldung (täglicher Lauf); Tokens, die
  Apple (`400 BadDeviceToken`/`DeviceTokenNotForTopic`, `410`) oder Google (`404 UNREGISTERED`,
  `400 INVALID_ARGUMENT`) als ungültig meldet, sofort.
- Logs enthalten nie Token, Schlüssel, Unterschriften, Bodys, Details, Schlafzeiten oder
  Geräte-IDs; die `cluster_id` höchstens mit den ersten 8 Zeichen.

### Prüfungen beim Feedback

In dieser Reihenfolge, Abbruch beim ersten Fehler:

| Was | Grenze | Fehler |
|---|---|---|
| Ganze Anfrage | ≤ 8 MiB, beim Einlesen begrenzt | `413 too_large` |
| Pflichtfelder | `install_id` als UUID, Versionen 1–64 Zeichen, keine unbekannten oder doppelten Felder | `400 invalid_field` |
| Text | 1–4000 Zeichen, gültiges UTF-8 | `400 invalid_text` |
| E-Mail | optional, ≤ 254 Zeichen, einfache Formprüfung | `400 invalid_email` |
| Bilder | ≤ 3 | `400 too_many_images` |
| Bilder | je ≤ 2 MB, JPEG oder PNG (am Inhalt erkannt), ≤ 4096 × 4096 Pixel | `400 invalid_image` |
| Rate | 20 je IP-Adresse (IPv6: je /56) und Tag, dann 5 je Installation und Tag | `429 rate_limited` |

- Bilder werden dekodiert und neu als JPEG gespeichert; Metadaten (Ort, Gerät, Zeit) fallen
  weg. Dateinamen sind zufällig, die Dateien sind nicht über HTTP erreichbar.
- Gespeichert: Text, E-Mail, App- und iOS-Version, Zeitpunkt, Bilder. **Nicht** gespeichert:
  IP-Adresse und Installations-ID (beide nur im Speicher für die Rate-Grenzen).
- Logs enthalten nie Text, E-Mail, Installations-ID oder IP.
- Feedback wird nach 12 Monaten automatisch gelöscht (beim Start und dann täglich).
- Eine Adresse, die ihr Tageskontingent ausgeschöpft hat, wird abgewiesen, bevor der Körper
  gelesen wird; eine ausgeschöpfte Installation verbraucht kein IP-Kontingent.
- Gleichzeitig höchstens 16 Anfragen beim Einlesen (2 je Adresse, Lesefrist 60 s) und 2 beim
  Dekodieren der Bilder; darüber `503 busy`, bei überschrittener Lesefrist `408 timeout`.
- Der tägliche Aufräumlauf leert auch `/data/export/` und entfernt Bilddateien ohne Eintrag,
  die älter als eine Stunde sind. `feedback delete` löscht auch den Export des Eintrags.
- `feedback list` und `show` filtern Steuerzeichen aus eingesandtem Text, damit er das Terminal
  nicht steuern kann.
- `X-Forwarded-For` zählt nur, wenn die Anfrage aus einem Netz in `RELAY_TRUSTED_PROXIES`
  kommt (dem Reverse-Proxy). Sonst gilt die Socket-Adresse.

### Betrieb

Image: `ghcr.io/marcobockelbrink/kube-pulse-relay` (distroless, nicht-root UID 65532, ohne
Shell, mit cosign signiert wie das Agent-Image).

```bash
cosign verify ghcr.io/marcobockelbrink/kube-pulse-relay:<version> \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/.github/workflows/image.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

| Einstellung | Umgebung | Standard |
|---|---|---|
| `--listen` | `RELAY_LISTEN` | `:8080` |
| `--data` | `RELAY_DATA` | `/data` (muss existieren und UID 65532 gehören) |
| `--trusted-proxies` | `RELAY_TRUSTED_PROXIES` | leer (kein Proxy vertrauenswürdig) |
| – | `RELAY_APNS_KEY_FILE` | Pfad zum APNs-Schlüssel (`.p8`) im Container |
| – | `RELAY_APNS_KEY_ID` | Key ID des Schlüssels (Apple Developer) |
| – | `RELAY_APNS_TEAM_ID` | Team ID (Apple Developer) |
| – | `RELAY_APNS_TOPIC` | Bundle-ID der App, `io.github.marcobockelbrink.kubepulse` |
| – | `RELAY_FCM_CREDENTIALS_FILE` | Pfad zum JSON-Schlüssel des Google-Dienstkontos (Android-Push) im Container |
| `--public-url` | `RELAY_PUBLIC_URL` | leer (keine Selbstprüfung); sonst die öffentliche Adresse, `https://<relay-host>` ohne Pfad |
| `--cve-every` | `RELAY_CVE_EVERY` | `6h`; Abstand der CVE-Abrufe, `0` schaltet die CVE-Liste ab |
| `--cve-osv-url` | `RELAY_CVE_OSV_URL` | `https://api.osv.dev` |
| `--cve-feed-url` | `RELAY_CVE_FEED_URL` | `https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json` |
| `--releases-every` | `RELAY_RELEASES_EVERY` | `6h`; Abstand der Abrufe der Kubernetes-Versionen, `0` schaltet die Liste ab |
| `--releases-schedule-url`, `--releases-eol-url` | `RELAY_RELEASES_SCHEDULE_URL`, `RELAY_RELEASES_EOL_URL` | `schedule.yaml` und `eol.yaml` des Kubernetes-Projekts |

**Push einschalten:** Für iPhones alle vier `RELAY_APNS_*` setzen, für Android
`RELAY_FCM_CREDENTIALS_FILE`; jedes für sich oder beides. Fehlt beides, läuft der Relay ohne Push
(eine Info-Zeile „push disabled: neither APNs nor FCM configured“ beim Start; die Push-Endpunkte antworten
`503 push_unavailable`, Feedback läuft weiter). Sind nur einige gesetzt, startet der Relay
nicht und nennt die fehlenden Variablen. Der Relay spricht nur mit der Production-Umgebung
von APNs (`api.push.apple.com`); Builds aus Xcode (Sandbox-Token) werden nicht unterstützt.
Fehlt nur eine Plattform, lehnt der Relay deren Anmeldungen mit `503 push_unavailable` ab.

**FCM:** Der Relay schickt reine Datennachrichten (`cid`, `st`, ggf. das verschlüsselte `d`;
bei Hinweisen zusätzlich `k` = Art, `n` = Anzahl als Text, `lvl` = höchste Stufe) mit dem
Collapse-Key `<cluster_id>` bzw. `<cluster_id>-<kind>` bei Hinweisen, damit ein Hinweis nie
eine Statusmitteilung ersetzt; den sichtbaren Text baut das Telefon. Google sieht damit dasselbe wie Apple. Das Dienstkonto
bekommt im Firebase-Projekt **nur** die Rolle „Firebase Cloud Messaging API Admin“ – nicht den
Admin-SDK-Schlüssel aus den Firebase-Einstellungen, der das ganze Projekt ändern darf. Die
JSON-Datei wird wie der `.p8`-Schlüssel behandelt (siehe unten); bei Verlust den Schlüssel in
der Google Cloud Console löschen und neu erzeugen.

**Der `.p8`-Schlüssel** gehört in eine Datei, die nur der Container-Benutzer (UID 65532)
lesen kann (`0400`), und wird schreibgeschützt in den Container eingehängt (Compose-`secrets`
oder ein `:ro`-Volume) – nie ins Image, ins Repo oder in eine Umgebungsvariable. Er liegt
nicht im Datenverzeichnis und gehört nicht in dessen Sicherung; bei Verlust in Apple
Developer widerrufen und neu erzeugen.

> **Achtung:** Den Relay-Port nie direkt ins Internet stellen. Der Relay spricht nur HTTP
> ohne TLS und gehört hinter einen Reverse-Proxy, der TLS beendet. `--trusted-proxies` nur auf
> die Adresse dieses Proxys setzen: Wer dort als vertrauenswürdig gilt, kann die
> Absender-Adresse für die Rate-Grenzen vorgeben.

Beispiele mit Platzhaltern: [`deploy/relay/compose.example.yaml`](../deploy/relay/compose.example.yaml),
[`deploy/relay/Caddyfile.example`](../deploy/relay/Caddyfile.example). TLS übernimmt der
Reverse-Proxy; der Relay selbst spricht nur HTTP im internen Netz. Der Relay muss unter dem
Wurzelpfad erreichbar sein, und der Proxy reicht den Pfad unverändert durch (kein Präfix, kein
Abschneiden, kein Umschreiben): Die Unterschrift deckt den kodierten Pfad ab, ein veränderter
Pfad ergibt `401 bad_signature`. Durchzureichen sind `/v1/feedback`, `/healthz`,
`/v1/subscriptions/*`, `/v1/clusters/*`, `/v1/cve/kubernetes` und `/v1/kubernetes/releases` (Listen für die Agenten).
Für `/v1/clusters/*` muss der Proxy Bodys bis 124 KiB durchlassen (Statusmeldungen mit Hinweisen; die Beispiele setzen 128 KiB).

**Ausrollen hinter einem geteilten Caddy:** [`deploy/relay/deploy.sh`](../deploy/relay/deploy.sh)
rollt den Relay auf einen Server aus, dessen Caddy auch andere Seiten bedient (so läuft
`api.kube-puls.bockelbrink.net`). Ziel und Schlüssel-Pfade stehen in der lokalen, nicht
eingecheckten Datei `deploy/relay/deploy.env` (Vorlage: `deploy.env.example`).

```bash
deploy/relay/deploy.sh             # Probelauf: zeigt, was passieren würde, ändert nichts
deploy/relay/deploy.sh --apply     # ausrollen (fragt nach)
deploy/relay/deploy.sh --check     # Zustand prüfen: Container, Netz, Caddy-Block, /healthz, CVE-Liste, Push
```

Das Skript legt ein eigenes Verzeichnis an (`compose.yaml`, `data/`, `secrets/`), kopiert den
APNs- und den FCM-Schlüssel über ssh dorthin (Besitzer 65532, `0400`, nie angezeigt), startet
den Container ohne veröffentlichten Port in einem eigenen Docker-Netz, hängt den Caddy per
`docker network connect` an dieses Netz und schreibt nur die eigene Datei
`sites/kube-puls-relay.caddy`; danach `caddy validate` und `caddy reload`, kein Neustart. Vor
und nach dem Reload vergleicht es die Antworten aller anderen Seiten und nimmt den Block bei
einer Abweichung zurück. **Grenze:** Die Anbindung des Caddy an das Relay-Netz geht verloren,
wenn der Caddy-Container neu erzeugt wird; `--check` meldet das, `--apply` stellt sie wieder
her. Dauerhaft wird sie, wenn das Netz in der Compose-Datei des Caddy steht.

- **Schlüssel tauschen:** neue Datei in `deploy.env` eintragen und `--apply` ausführen. Das
  Skript erkennt den geänderten Schlüssel und erzeugt den Container neu (ein laufender
  Container behält sonst die alte Datei und den Schlüssel im Speicher).
- **Exit-Codes:** `0` in Ordnung; `1` abgebrochen (nichts geändert oder zurückgenommen); `3`
  Relay antwortet nach dem Ausrollen nicht wie erwartet (z. B. Caddy sperrt `/v1/cve/kubernetes`
  mit 404) oder Push ist aus, die anderen Seiten
  sind unverändert, die Konfiguration bleibt; `4` Rücknahme unvollständig.
- **Von Hand zurücknehmen** (bei `3` oder `4`): auf dem Server `sites/kube-puls-relay.caddy`
  löschen (oder die Sicherung `kube-puls-relay.caddy.vor-<stamp>` zurückkopieren), dann
  `docker exec <caddy> caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile` und
  `… caddy reload …`. Danach, wenn der Relay ganz weg soll: `docker network disconnect
  <relay-netz> <caddy>` und im Relay-Verzeichnis `docker compose down`. `data/` enthält die
  Push-Anmeldungen und das Feedback und bleibt dabei erhalten.
- `--render` zeigt Compose-Datei und Caddy-Block ohne Kontakt zum Server; `--yes` überspringt
  die Rückfrage bei `--apply`.

Feedback lesen (das Image hat keine Shell, der Befehl läuft direkt):

```bash
docker exec <container> /relay feedback list
docker exec <container> /relay feedback show 12      # Bilder nach /data/export/12/ (täglich geleert)
docker cp <container>:/data/export/12 ./feedback-12
docker exec <container> /relay feedback delete 12
```

Sicherung: `/data/relay.db` (SQLite, WAL; enthält auch Push-Anmeldungen und Cluster-Schlüssel) und `/data/images/` verschlüsselt außer Haus
sichern; für eine konsistente Kopie den Container kurz anhalten oder `sqlite3 .backup` auf
dem Host verwenden.

### Selbst betreiben

Wer den Relay selbst betreibt, verwendet dasselbe Image. Was dort gespeichert wird, verantwortet
der jeweilige Betreiber.

## English

The relay is a small, optional Go service outside the clusters. It accepts **feedback** from
the app and forwards **push notifications** through Apple (APNs) and Google (Firebase Cloud
Messaging, FCM)
([spec](superpowers/specs/2026-12-09-push-feedback-design.md), German).

It is never needed for monitoring, sign-in or history. The apps only talk to it when push
is on for a cluster (subscription, sleep schedule, state, also for the widgets), and the iOS app when someone sends
feedback; without internet it then shows "Not possible without internet – write to
app@bockelbrink.net" and keeps the input.

### Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/feedback` | Feedback (multipart): `text`, `email` (optional), `app_version`, `os_version`, `install_id`, up to 3 × `image` |
| `PUT /v1/subscriptions/{cluster_id}/{device_id}` | Push subscription of a device (JSON, signed with `subscribe_key`) |
| `DELETE /v1/subscriptions/{cluster_id}/{device_id}` | Unsubscribe (signed with `subscribe_key`; `200` even if already gone) |
| `POST /v1/clusters/{cluster_id}/status` | Status report from the agent, on shutdown its sign-off (JSON, signed with `report_key`) |
| `PUT /v1/clusters/{cluster_id}/sleep/{device_id}` | Set the cluster's sleep schedule (JSON, signed with `subscribe_key`) |
| `DELETE /v1/clusters/{cluster_id}/sleep/{device_id}` | Remove the sleep schedule (signed with `subscribe_key`; `200` even if already gone) |
| `GET /v1/clusters/{cluster_id}/state/{device_id}` | Read sleep schedule, last report, status colour (`status`, worst replica of the last 20 min; absent without a report, after the sign-off and until the first report after a relay start), running update (`updating`) and sign-off (signed with `subscribe_key` or the device's read key) |
| `PUT /v1/clusters/{cluster_id}/settings` | Store the agent's encrypted cluster settings (JSON, signed with `report_key`) |
| `GET /v1/clusters/{cluster_id}/settings` | Fetch them (signed with `report_key`, empty body, `ETag`) |
| `GET /v1/cve/kubernetes` | Public CVE list for the Kubernetes core, fetched by agents (JSON, with `ETag`) |
| `GET /v1/kubernetes/releases` | Public list of Kubernetes releases, fetched by agents (JSON, with `ETag`) |
| `GET /healthz` | Liveness, returns `ok` |

Everything else returns `404 not_found`; a wrong method on `/v1/feedback`, `/v1/cve/kubernetes` and `/v1/kubernetes/releases` returns `405 method_not_allowed`. The machine-readable description is
[relay-openapi.yaml](relay-openapi.yaml) (OpenAPI 3.1); a test keeps it in line with the
server's routes.

**Errors** are RFC 9457 problem documents (`application/problem+json`), for example
`{"type":"about:blank","title":"Not Found","status":404,"error":"unknown_cluster"}`. The
`error` member carries the code from the tables below. `429` and `503 busy` responses give the
seconds until a retry makes sense in `Retry-After` (daily limits: until midnight UTC; status
reports: until the oldest report leaves the one-hour window).

**Headers on every response:** `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` (except the CVE list),
`Strict-Transport-Security: max-age=31536000`,
`Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`,
`Referrer-Policy: no-referrer`.

**Without the relay:** push is off in the chart (`push.enabled: false`). The agent then opens
no outbound connection and the network policy allows no egress – air-gapped clusters work
without restriction. Only push, the CVE check (the list comes from the relay) and in-app
feedback need the relay.

### CVE list

Every 6 hours (`--cve-every`) the relay loads the known vulnerabilities in the Kubernetes core
and serves them as one list at `GET /v1/cve/kubernetes`. Agents fetch it and match it against
their cluster's versions; the relay learns nothing about the clusters.

- **Sources:** [OSV](https://osv.dev) (package `k8s.io/kubernetes`, `--cve-osv-url`) and the
  [official Kubernetes CVE feed](https://kubernetes.io/docs/reference/issues-security/official-cve-feed/)
  (`--cve-feed-url`), merged by CVE number. If OSV has the CVE, OSV wins; the feed only adds
  missing ones (OSV often lags behind new CVEs).
- **Core only:** kube-apiserver, kubelet and kube-proxy. The component comes, in this order,
  from the feed's version lines, from the Go import paths in OSV (`pkg/kubelet`, `pkg/volume`
  → kubelet; `pkg/proxy` → kube-proxy; `pkg/registry`, `plugin/pkg/admission` etc. →
  kube-apiserver; `pkg/controller` → not core) or from keywords in the text (such as
  "admission", "NodeRestriction" → kube-apiserver; "volume", "gitRepo", "Windows nodes" →
  kubelet). A CVE affecting several of them gets the component `kubernetes`. Everything else
  (add-ons, client libraries, ingress-nginx) is dropped; each dropped CVE is logged at info
  level.
- **Severity** from the CVSS 3 vector, else the GHSA rating, else "medium". **Versions** from
  the OSV ranges or the feed's "Affected Versions"/"Fixed Versions" lines; if nothing is
  readable the CVE is listed without ranges and never matches. Withdrawn advisories keep
  `"withdrawn": true`.
- **Last good list:** if either source fails or returns nothing, the previous list stays as it
  is (error line in the log). The list is also stored in the database and is available again
  right after a restart; if it is younger than `--cve-every`, the next fetch waits accordingly.
- **Response:** `200` with `ETag` and `Cache-Control: public, max-age=3600`; a matching
  `If-None-Match` gets `304` without a body. Before the first successful fetch
  `503 cve_list_unavailable`. At most 500 requests per address and day (`429 rate_limited`).
  Each source may return at most 16 MiB per fetch (for OSV across all pages); the relay only
  follows redirects over https to the same host.
- **Outbound connections:** with the list on, the relay calls, every `--cve-every` (default
  6 h; at start right away unless a younger list is stored), over HTTPS
  `POST https://api.osv.dev/v1/query` (possibly several pages) and
  `GET https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json`.
  If you restrict the relay's egress, allow `api.osv.dev` and `kubernetes.io` on port 443 (or
  the hosts from `--cve-osv-url`/`--cve-feed-url`); otherwise the route stays at
  `503 cve_list_unavailable` or at the last good list. Both addresses must use `https`; the
  relay accepts `http` only for the local machine (`localhost`, `127.0.0.1`, `::1`).
- **Turning it off:** `--cve-every 0`; the route then answers `404 not_found` and the relay
  makes no connection to OSV or kubernetes.io. Agents then find no list; the app keeps showing
  "The CVE list is still loading" and there are no notifications.

### Kubernetes releases

`GET /v1/kubernetes/releases` lists the newest patch and the end of support of every Kubernetes version. The agents fetch the
list and compare on their own; the relay does not learn which version a cluster runs.

- **Source:** `schedule.yaml` and `eol.yaml` of the Kubernetes project
  ([`kubernetes/website`](https://github.com/kubernetes/website/tree/main/data/releases)), every 6 hours
  (`--releases-every`). Patches and versions dated in the future do not count. If an entry is unreadable or a file cannot be
  reached, the last good list stays, also across restarts.
- **Response, limits and redirects** as for the CVE list (`ETag`, 500 requests per address and day); before the first fetch
  `503 release_list_unavailable`. Each file may be at most 1 MiB.
- **Outbound connection:** `raw.githubusercontent.com` on port 443. `--releases-every 0` turns the list off (`404`); the app
  then only shows the cluster's versions, without the assessment.

### Push

Flow and privacy: [architecture.md → Push](architecture.md#push-1). In short: the agent only
reports `green`/`yellow`/`red` plus encrypted details; the relay knows no cluster names and
cannot read the details.

- **Signature:** headers `KP-Timestamp` (Unix seconds) and `KP-Signature` =
  hex(HMAC-SHA256(key, `METHOD\nPATH\nTIMESTAMP\nhex(SHA-256(body))`)), valid ±300 s. The
  path contains `cluster_id` and `device_id`, so a signature only covers that one device.
  Each signed request takes effect once: sending the very same request again (for example a
  captured one) yields `409 replayed`. A rejected request may be retried unchanged. The relay
  keeps signatures in memory only (10 min each). While the first request is still running, the
  same one gets `503 busy` with `Retry-After: 1`. Each cluster has its own quota (200
  remembered requests); a cluster that exceeds it gets `503 busy` instead of unprotected
  execution – other clusters are unaffected. When the overall limit (200,000) is reached, a new
  request evicts the oldest completed entry instead of being rejected. Subscribe,
  unsubscribe and sleep schedule changes share a limit of 120 per cluster and hour (`429` with
  `Retry-After`; counted only after the signature verified). Reading the state
  has its own quota; there, too, each signature counts once (`409 replayed`, without using up
  the quota), so an app asks at most once per second and device. Errors produced by the Go
  HTTP server itself before relay code runs (malformed request, oversized headers) are plain
  `400`/`431` without a problem document.
- **Cluster settings (agent):** `PUT /v1/clusters/{cluster_id}/settings` with
  `{"version": <integer from 1 to 2^53>, "blob": "<canonical base64, 1-512 characters>"}`, signed with the cluster's
  `report_key` like the status report (method, path, time and body are part of the signature;
  the body of `GET` is empty). The blob is opaque to the relay (AES-GCM sealed by the agent with its own key, derived from `push_key` with HKDF-SHA256, info `kube-pulse/v1/settings`; the relay does not know `push_key` and can neither read nor forge the blob, and neither can devices; the relay never decrypts it): only base64 and length are checked. The relay keeps exactly
  one state per cluster and accepts only a **higher** `version`; an equal or lower one yields
  `409 conflict` with the stored `version` in the problem document. `GET` returns
  `200 {"version","blob"}` with `ETag: "<version>"`; a matching `If-None-Match` gets `304`.
  Nothing stored or unknown cluster: `404 not_found` (an older relay without these routes
  answers the same). Devices (`subscribe_key`) can neither write nor read here
  (`401 bad_signature`). Body over 1 KB: `413 too_large`. Storing has its own quota (60 per
  cluster and hour, `429`); fetching counts with the state reads (1200). The settings go away
  with the cluster (`ON DELETE CASCADE`). If both replicas fetch in the same second, their
  `GET` requests carry the same signature (no body, same path): the second gets
  `409 replayed` and asks once more right away with a new timestamp, failing that at its next
  report (agent up to 1.5.0: always only then). This is intended, not an error.
- **Read key for the state (watch):** `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`,
  32 bytes. The phone derives it and hands it to the watch; the `subscribe_key` stays on the phone. The
  relay recomputes it and stores nothing for it. It is only valid for
  `GET /v1/clusters/{cluster_id}/state/{device_id}` with exactly that device id; subscribing,
  unsubscribing, the sleep schedule, other devices and other clusters answer `401 bad_signature`. Whoever holds it sees the
  status colour, last report, sign-off, sleep schedule and whether an update is running, nothing else. **It cannot be revoked on its
  own**, not even by unsubscribing the device: it is valid until the agent gets a new `push_key` (after that it
  only shows the last state of the old `cluster_id` until the relay deletes it after 90 days). Reads with it
  count towards the state quota (1200). Test vector: `state_read_key` in `testdata/push/vectors.json`.
- **First contact:** for an unknown `cluster_id` the relay answers `404 unknown_cluster`; the
  agent then sends the report once more with `keys` (`report_key`, `subscribe_key`). The relay
  only creates the cluster if SHA-256(`report_key` ‖ `subscribe_key`) yields the `cluster_id`
  and the signature verifies with that `report_key`. For known clusters `keys` are ignored –
  stored keys are never replaced.
- **Subscription:** `platform` = `ios` (`token` hex, 64–200 characters) or `android` (FCM token, 100–1024 characters), `environment` only
  `production` (TestFlight and App Store; otherwise `400 unsupported_environment`), switches
  `red`, `yellow`, `green`, `details`, optional `unreachable` and `notice_min` (per notice kind the lowest level,
  e.g. `{"cve":"high"}`, `{"cert":"d7"}`, `{"node":"lost"}` or `{"support":"due"}`; absent means no notices). Subscribing to a cluster that is already red sends the
  push right away instead of waiting for the next report – provided the relay has received a
  report from that cluster since it started (replica state is kept in memory only). Otherwise
  the push comes with the agent's next heartbeat (at most 15 min).
- **"Green again"** only goes to devices that were actually pushed red or yellow before; a
  silently recorded state (switch off) does not count.
- **Status report:** `replica` (16 hex), `status` (`green|yellow|red`), `time` (RFC 3339),
  `details` (optional, base64, ≤ 2048 characters), `notices` (optional, per kind `cve`, `cert`, `node` or `support` a list
  of `tag` (32 hex), `level`, `d` (base64, ≤ 256 characters), `withdrawn`, `renewed` (tag only, level and `d` empty; not together with `withdrawn`); at most 64 per kind,
  tags unique per kind, not allowed with `bye`; an absent kind stays unchanged, an empty list
  means none open). Kinds the relay does not know (newer agent) are dropped unchecked and the
  report still counts; known kinds are validated strictly. Body size: 4 KiB base budget plus,
  per known notice kind and once more as an allowance for unknown kinds, 64 × (256 + 128) bytes
  (currently 124 KiB); larger reports are rejected with `413 too_large`. If the relay
  rejects a report carrying notices with 400 or 413, the agent re-sends it once right away
  without `notices` and leaves notices out for one hour.
- **Update running (`updating`):** optional boolean of the status report while a platform update is
  running. The state says `updating: true` as long as at least one replica that reported within the last 20 min
  says so; otherwise the field is absent. The `status` colour is unaffected, and it neither triggers nor
  changes a notification. It is kept in memory only; a replica's sign-off clears it. The relay thus learns that
  an update is running, not which one. Older relays reject the field with 400; the agent then reports without it
  and tries it again after an hour.
- **Sign-off:** on shutdown (SIGTERM) the agent, from v0.8.0, sends one report with
  `status: bye`, without `details` and `keys` (one attempt, at most 5 s). It does not count as
  a report. The cluster only counts as signed off once the last replica known to the relay has
  signed off; any status report lifts the sign-off. A rollout (new pods report, old ones sign
  off) therefore goes unnoticed. During the first 20 minutes after a relay start, the sign-off
  of a cluster it has not heard from since does not count yet.
- **Unreachable:** when a cluster has not reported for 20 minutes (since its last report or
  its sign-off), devices with the `unreachable` switch get one `unreachable` notification. If
  it then reports green, `reachable` follows; if it reports red or yellow, only the usual
  notification. The switch is optional and off when absent, so older apps never get these
  notifications. The check works from the database and survives a restart.
- **Notices (kind `cve`):** the relay takes the union of the findings of all replicas that
  reported the kind within the replica window (20 min) and stores only tag, level and the
  encrypted short text per finding. A device with `notice_min` gets `notice_new` as soon as a
  finding reaches its threshold; a higher level for a finding already notified is recorded
  silently. When a notified finding disappears because it is fixed, `notice_resolved`
  follows; a withdrawn CVE (`withdrawn`) is removed silently, without a notification. Up to 3 new findings are sent one by one (with the short text if `details` is on),
  more at once as one summary without text (`n` = count, `lvl` = highest level). At most one
  notice notification per device every 5 minutes, independent of status notifications; sleep
  schedule, mass-silence protection and self-check do not apply to notices. During the first
  20 minutes after a relay start notices are only added, never reported as resolved, because
  not all replicas have reported yet.
- **Notices (kind `cert`, expiring core certificates):** same rules as `cve`, with different
  levels: `d30` (30 days or less), `d7`, `d1`, `expired` (low to high). `tag` is derived from the certificate
  fingerprint as for `cve` (32 hex; the relay never sees the fingerprint), `d` is the short text (kind, name, subject CN, expiry date).
  The difference is `pushEveryRise`: for `cve` a rise above a device's threshold is recorded
  silently, for `cert` **every** rise (`d30` → `d7` → `d1` → `expired`) is notified again as long
  as it reaches or exceeds the device's threshold, so every level arrives once. A device with
  `notice_min` `{"cert":"d7"}` does not get `d30` but gets `d7`, `d1` and `expired`. "Renewed" is
  explicit (`explicitResolve`): only an entry with `renewed: true` (tag, everything else empty)
  triggers one `notice_resolved` ("renewed") for devices that were notified; the agent reports it
  for 24 h. A tag that is missing for any other reason (cap, agent restart, kubelet mode switch,
  unreachable, unreadable) stays silent and the device's record is kept; if it returns at the same
  level there is no new message. `renewed` is only allowed for kinds with `explicitResolve` (`cert`, `node`, `support`; 400 otherwise). A removed
  location (`withdrawn`, e.g. node deleted) is dropped silently; the device's record is kept here too. The light is untouched. Up to 3
  new findings are sent one by one, more as one summary; throttling and start window as for
  `cve`.
- **Notices (kind `node`, nodes that vanished unplanned):** one level: `lost`. `tag` is derived
  from node name and `creationTimestamp` (32 hex; a replaced node of the same name is a new
  finding, both replicas report the same tag and yield one message), `d` is the short text
  (name, time, last state `ready`/`notready`, minutes NotReady, without prior cordon).
  Resolution as for `cert` (`explicitResolve`), but the agent never sends `renewed`: there is no
  "resolved" message, not even when a replacement node arrives. A finding stays open for 24 h,
  then goes out as `withdrawn` for 24 h (silent, the device's record is kept), then it is
  forgotten. The agent only reports the kind once it knows the node list through a watch
  (otherwise it is absent from the report and the state stays unchanged). There is no rise
  (only `lost`). Up to 3 new findings are sent one by one, more as one summary; throttling and
  start window as for `cve`. The light is untouched.
- **Notices (kind `support`, end of support for the Kubernetes version):** one level: `due`. The agent reports one notice
  60 days before, 14 days before and after the last day, always only the current one, each with its own `tag` derived from
  the minor version and the point in time (32 hex). `d` is the short text (minor version, last day with support). The point
  in time is deliberately not the level: the level reaches the relay, Apple and Google in plain text, and "60 days left"
  would give the version away. Resolution as for `node`: a missing tag (upgrade, next point in time) stays silent, the
  device's record is kept, and the same tag does not notify again (unless the device was unsubscribed in between). For provider versions (GKE, EKS, k3s …) the agent reports
  an empty list. What remains: the relay (and Apple and Google from the push) sees **when** such a notice first arrives; if that is exactly 60 days before a
  known end of support, the minor version can be guessed. The light is untouched.
- **Sleep schedule:** time zone (IANA name) and 1 to 14 weekly windows (`day` 1 = Monday to
  7 = Sunday, `time` `HH:MM`; start inclusive, end exclusive; may cross midnight and the
  weekend). It belongs to the cluster and applies to all devices; any device holding the
  `subscribe_key` may change it. During the sleep schedule there is no `unreachable`, even if
  the 20 minutes only run out inside it. If the cluster has not reported 20 minutes after the
  wake time, `not_awake` is sent (not on top of an earlier `unreachable`). A sleep schedule
  never suppresses red, yellow or green. The relay uses embedded time zone data, daylight
  saving time included: times stay local times. A time that does not exist on the day of the
  change moves forward by the length of the gap (02:30 becomes 03:30); a time that exists
  twice means its first occurrence. The shared test vectors (`testdata/push/vectors.json`,
  `sleep` and `sleep_dst`) pin this for relay and apps.
- **Grace period and mass guard:** during the first 20 minutes after its start the relay sends
  none of these notifications; the agents report their state anew in that time. When at least
  three clusters fall silent within 20 minutes and they outnumber those still reporting, the
  relay holds their notifications and logs, at most once a minute, the error line "notify:
  many clusters went silent together, unreachable notices are held": the relay itself is then
  the likelier culprit. Signed-off and sleeping clusters do not count. When the state ends, the
  grace period applies once more. A notification is held for at most 40 minutes past its due
  time, so nobody can suppress other clusters' notifications with own clusters that fall
  silent together. **Limit of the guard:** agents
  report at staggered times, so in a relay-side outage clusters become due one after another.
  The guard only acts once the condition holds; until then about half of the clusters can get
  a notification (followed by `reachable` once they report again). The self-check closes
  that gap.
- **Self-check (`RELAY_PUBLIC_URL`):** with the relay's public address configured, it calls
  its own `/healthz` through that address every 30 seconds, i.e. through DNS, TLS and the
  reverse proxy like an agent. After two failures in a row it stops sending notifications
  about silent clusters (error line "selfcheck: relay cannot reach its own public address,
  unreachable notices are held", repeated every 10 minutes) until the address answers again
  and another 10 minutes have passed; that is the longest an agent takes to report back.
  After that the held notifications of clusters that are still silent go out. Every check
  opens a new connection. Red, yellow and green keep going out. The check recognises its own answer by a random value
  (`KP-Probe` out, `KP-Probe-Reply` back as an HMAC): when the address points to another
  relay after a move, it counts as not reached and the old relay sends no false
  notifications. **Limits:** a check that has never succeeded since start is ignored (error
  line naming `RELAY_PUBLIC_URL`), because a misconfigured address must not hide an outage.
  The check runs from the relay; it does not prove that every agent reaches the relay, and an
  outage in which the relay still reaches its own address internally (say through the local
  proxy during an uplink failure, as long as the name still resolves) goes unnoticed. The
  mass guard remains the fallback there.
- Body ≤ 4 KiB per request (status report with notices up to 124 KiB, settings 1 KiB), `Content-Type: application/json`, exactly one object without
  unknown fields; `cluster_id` and `device_id` 32 lowercase hex characters each.

| Error | Meaning |
|---|---|
| `400 invalid_field` | path, content type or field invalid |
| `400 unsupported_environment` | `environment` is not `production` |
| `401 bad_signature` | signature missing, wrong, older/newer than 300 s, or `keys` do not match the `cluster_id` |
| `404 unknown_cluster` | cluster unknown (subscription; status report without `keys`) |
| `409 too_many_devices` | already 50 devices for this cluster |
| `404 not_found` | settings: cluster unknown or nothing stored |
| `409 conflict` | settings: `version` not higher than the stored one (which is in the body) |
| `409 replayed` | this exact signed request has already taken effect |
| `413 too_large` | body over the route's limit |
| `429 rate_limited` | limit reached (see below) |
| `500 internal` | relay error (e.g. database); the agent retries later |
| `503 push_unavailable` | no push provider configured; for subscriptions: the provider of that platform (APNs for `ios`, FCM for `android`) is missing; or 100,000 clusters reached |
| `503 busy` | same request still running, or quota of remembered requests full; retry after `Retry-After` |

| Limit | Value |
|---|---|
| Status reports and sign-offs per cluster | 60 per rolling hour (excess counted, summary log at most once a minute) |
| Subscribe, unsubscribe, set/remove sleep schedule per cluster | 120 per rolling hour in total |
| Store settings per cluster | 60 per rolling hour |
| State reads per cluster | 1200 per rolling hour |
| New clusters per IP address (IPv6: per /56) | 10 per day |
| Clusters in total | 100,000 |
| Devices per cluster | 50 |

Limits only count after a valid signature, so strangers cannot use up a cluster's quota.

- **Who can create clusters:** anyone. A cluster is created on first contact with self-made
  keys; the relay only checks that the keys match the `cluster_id`. The limits guard against
  abuse: 10 new clusters per IP address (IPv6: per /56) per day, 100,000 in total. When the
  table is full, **new** clusters get `503 push_unavailable` until the cleanup removes clusters
  without a report for 90 days; existing clusters keep reporting and pushing. The relay logs
  this at Error ("push: cluster limit reached", at most once a minute).
- **Many clusters behind one NAT:** the 10 new clusters per address and day apply to all
  clusters behind the same public address. The 11th registers the next day; until then its
  agent keeps retrying with backoff (up to 5 min) and otherwise runs normally.
- **Rejected requests** (bad signature, invalid fields …) never block an address – otherwise
  strangers behind the same NAT could lock out valid requests. Single rejections only go to the
  debug log; the info log gets at most one summary line per error code per minute ("push
  rejected", `code`, `count`). Operators who want extra throttling can add a rate limit at the
  reverse proxy (e.g. Caddy).
- **Configuration errors** at APNs (`BadTopic`, `TopicDisallowed`, `MissingTopic`, certificate,
  any other `403`) and FCM (any `403`, including `SENDER_ID_MISMATCH`, refusal at the token
  endpoint) do not consume an alert: the relay keeps retrying and logs an error line at
  most once a minute, without the token.

- Stored per cluster: `cluster_id`, `report_key`, `subscribe_key`, time of the last report,
  time of the sign-off, sleep schedule.
  Per device: `device_id`, push token, switches, last reported and last pushed status, time
  of the last push. Also per cluster encrypted settings with version and open notices (kind, tag, level,
  encrypted short text), per device platform, threshold per notice kind and notices already sent; plus one
  copy of the CVE list. Replica state is kept in memory only.
- Cleanup: clusters and their subscriptions after 90 days without a report (daily run);
  tokens that Apple (`400 BadDeviceToken`/`DeviceTokenNotForTopic`, `410`) or Google (`404 UNREGISTERED`,
  `400 INVALID_ARGUMENT`) reports as invalid immediately.
- Logs never contain tokens, keys, signatures, bodies, details, sleep schedules or device
  IDs; the `cluster_id` at most with its first 8 characters.

### Feedback checks

In this order, stopping at the first failure:

| What | Limit | Error |
|---|---|---|
| Whole request | ≤ 8 MiB, enforced while reading | `413 too_large` |
| Required fields | `install_id` is a UUID, versions 1–64 characters, no unknown or duplicate fields | `400 invalid_field` |
| Text | 1–4000 characters, valid UTF-8 | `400 invalid_text` |
| Email | optional, ≤ 254 characters, simple shape check | `400 invalid_email` |
| Images | ≤ 3 | `400 too_many_images` |
| Images | each ≤ 2 MB, JPEG or PNG (detected by content), ≤ 4096 × 4096 pixels | `400 invalid_image` |
| Rate | 20 per IP address (IPv6: per /56) per day, then 5 per installation per day | `429 rate_limited` |

- Images are decoded and stored again as JPEG; metadata (location, device, time) is dropped.
  File names are random; the files are not reachable over HTTP.
- Stored: text, email, app and iOS version, time, images. **Not** stored: IP address and
  installation ID (both only in memory for the rate limits).
- Logs never contain the text, email, installation ID or IP.
- Feedback is deleted automatically after 12 months (at start and then daily).
- An address that has used up its daily quota is rejected before the body is read; an
  exhausted installation does not spend IP quota.
- At most 16 requests are read at the same time (2 per address, 60 s read deadline) and 2 are
  decoded; beyond that `503 busy`, on a read timeout `408 timeout`.
- The daily cleanup also empties `/data/export/` and removes image files without an entry that
  are older than one hour. `feedback delete` also removes the entry's export.
- `feedback list` and `show` strip control characters from submitted text so it cannot drive
  the terminal.
- `X-Forwarded-For` only counts when the request comes from a network in
  `RELAY_TRUSTED_PROXIES` (the reverse proxy). Otherwise the socket address applies.

### Operation

Image: `ghcr.io/marcobockelbrink/kube-pulse-relay` (distroless, non-root UID 65532, no shell,
signed with cosign like the agent image).

| Setting | Environment | Default |
|---|---|---|
| `--listen` | `RELAY_LISTEN` | `:8080` |
| `--data` | `RELAY_DATA` | `/data` (must exist and be owned by UID 65532) |
| `--trusted-proxies` | `RELAY_TRUSTED_PROXIES` | empty (no proxy trusted) |
| – | `RELAY_APNS_KEY_FILE` | path of the APNs key (`.p8`) inside the container |
| – | `RELAY_APNS_KEY_ID` | key ID of that key (Apple Developer) |
| – | `RELAY_APNS_TEAM_ID` | team ID (Apple Developer) |
| – | `RELAY_APNS_TOPIC` | the app's bundle ID, `io.github.marcobockelbrink.kubepulse` |
| – | `RELAY_FCM_CREDENTIALS_FILE` | path of the Google service-account JSON key (Android push) inside the container |
| `--public-url` | `RELAY_PUBLIC_URL` | empty (no self-check); otherwise the public address, `https://<relay-host>` without a path |
| `--cve-every` | `RELAY_CVE_EVERY` | `6h`; interval of CVE fetches, `0` turns the CVE list off |
| `--cve-osv-url` | `RELAY_CVE_OSV_URL` | `https://api.osv.dev` |
| `--cve-feed-url` | `RELAY_CVE_FEED_URL` | `https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json` |
| `--releases-every` | `RELAY_RELEASES_EVERY` | `6h`; interval of Kubernetes release fetches, `0` turns the list off |
| `--releases-schedule-url`, `--releases-eol-url` | `RELAY_RELEASES_SCHEDULE_URL`, `RELAY_RELEASES_EOL_URL` | `schedule.yaml` and `eol.yaml` of the Kubernetes project |

**Enabling push:** for iPhones set all four `RELAY_APNS_*`, for Android set
`RELAY_FCM_CREDENTIALS_FILE`; either or both. With neither the relay runs without push (one
info line "push disabled: neither APNs nor FCM configured" at start; the push endpoints answer
`503 push_unavailable`, feedback keeps working). With only some set the relay refuses to start
and names the missing variables. The relay only talks to the APNs production environment
(`api.push.apple.com`); builds run from Xcode (sandbox tokens) are not supported. With only
one platform configured, subscriptions for the other get `503 push_unavailable`.

**FCM:** the relay sends data-only messages (`cid`, `st`, the encrypted `d` if requested; for
notices also `k` = kind, `n` = count as a string, `lvl` = highest level) with collapse key
`<cluster_id>`, or `<cluster_id>-<kind>` for notices so a notice never replaces a status
message; the phone builds the visible text, so Google sees the same as Apple. Give the service account
**only** the role "Firebase Cloud Messaging API Admin" in the Firebase project – not the Admin
SDK key from the Firebase settings, which may change the whole project. Treat the JSON file like
the `.p8` key (see below); if it leaks, delete the key in the Google Cloud Console and create a
new one.

**The `.p8` key** belongs in a file readable only by the container user (UID 65532, mode
`0400`), mounted read-only into the container (Compose `secrets` or a `:ro` volume) – never in
the image, the repository or an environment variable. It is not part of the data directory
and does not belong in its backup; if it leaks, revoke it in Apple Developer and create a new
one.

> **Warning:** Never expose the relay port to the internet directly. The relay speaks plain
> HTTP without TLS and belongs behind a reverse proxy that terminates TLS. Set
> `--trusted-proxies` only to that proxy's address: whoever is trusted there can dictate the
> client address used for rate limits.

Examples with placeholders: [`deploy/relay/compose.example.yaml`](../deploy/relay/compose.example.yaml),
[`deploy/relay/Caddyfile.example`](../deploy/relay/Caddyfile.example). The reverse proxy
terminates TLS; the relay itself only speaks HTTP on the internal network. The relay must be
served at the root path and the proxy must pass the path through unchanged (no prefix, no
stripping, no rewriting): the signature covers the escaped path, so a changed path yields
`401 bad_signature`. Forward `/v1/feedback`, `/healthz`, `/v1/subscriptions/*`,
`/v1/clusters/*`, `/v1/cve/kubernetes` and `/v1/kubernetes/releases` (lists for the agents). For `/v1/clusters/*`
the proxy must allow bodies up to 124 KiB (status reports with notices; the examples set 128 KiB).

Reading feedback (the image has no shell, the command runs directly):

```bash
docker exec <container> /relay feedback list
docker exec <container> /relay feedback show 12      # images to /data/export/12/ (emptied daily)
docker cp <container>:/data/export/12 ./feedback-12
docker exec <container> /relay feedback delete 12
```

Backup: back up `/data/relay.db` (SQLite, WAL; also holds push subscriptions and cluster keys) and `/data/images/` encrypted and off-site;
for a consistent copy stop the container briefly or use `sqlite3 .backup` on the host.

### Self-hosting

Self-hosters use the same image. Whoever runs a relay is responsible for what it stores.
