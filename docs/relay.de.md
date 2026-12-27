# Relay-Server

[English](relay.md) · **Deutsch**

Der Relay ist ein kleiner, optionaler Go-Dienst außerhalb der Cluster. Er nimmt
**Feedback** aus der App an und reicht **Push-Benachrichtigungen** über Apple (APNs) und
Google (Firebase Cloud Messaging, FCM) weiter
(Entwurf: [Spec](superpowers/specs/2026-12-09-push-feedback-design.md)).

Für Überwachung, Anmeldung und Verlauf ist er nie nötig. Die Apps sprechen ihn nur an,
wenn Push für einen Cluster an ist (Anmeldung, Schlafzeit, Stand, auch für die Widgets), und die iOS-App, wenn
jemand Feedback absendet; ohne Internet zeigt sie dann „Ohne Internet nicht möglich – schreib an
app@bockelbrink.net“ und behält die Eingaben.

## Endpunkte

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

## CVE-Liste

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

## Kubernetes-Versionen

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

## Push

Ablauf und Datenschutz: [architecture.de.md → Push](architecture.de.md#push). Kurz: Der Agent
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

## Prüfungen beim Feedback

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

## Betrieb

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
Die gemeinsame Caddyfile muss die benannte Route `geosperre` enthalten, die unser Block aufruft
(Länder- und Scanner-Sperre).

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

## Selbst betreiben

Wer den Relay selbst betreibt, verwendet dasselbe Image. Was dort gespeichert wird, verantwortet
der jeweilige Betreiber.
