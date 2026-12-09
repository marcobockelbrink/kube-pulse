# Einstellungen, Feedback und Push – Entwurf

Stand 09.12.2026. Entscheidungen Marco: Einstellungs-Entwurf B, Server-Weg A
(eigener Go-Dienst, direkt über Apples Push-Dienst), Impressum mit derselben
Anschrift wie bockelbrink.net, Push im Helm-Chart standardmäßig aus.

## Warum

Kube Puls zeigt den Zustand nur, wenn man die App öffnet. Wer einen Cluster
betreut, will bei Rot benachrichtigt werden, ohne nachzusehen – und zwar
je Cluster einstellbar: Staging darf anders alarmieren als Produktion, und
manche Cluster sind unwichtig. Außerdem fehlt ein Weg, wie Nutzer
Rückmeldung geben (Fehler, Wünsche, Screenshots).

Erfolg: Ein Produktions-Cluster wird rot, und das iPhone zeigt innerhalb
weniger Sekunden „<Clustername> ist rot“ – ohne dass Marcos Server weiß,
wie der Cluster heißt oder was kaputt ist.

## Ziele

- Push je Cluster mit vier Schaltern: **Rot**, **Gelb**, **Zurück auf Grün**,
  **Details mitsenden**.
- Voreinstellung für neu hinzugefügte Cluster: Rot an, alles andere aus;
  die Voreinstellung selbst ist in den Einstellungen änderbar.
- Push-Text: „<Clustername> ist rot/gelb/wieder grün“. Den Namen setzt das
  iPhone ein; der Server kennt nur eine zufällige Cluster-ID.
- Details (z. B. „2 Nodes NotReady, 3 Pods im Crash-Loop“) nur, wenn
  eingeschaltet, und Ende-zu-Ende-verschlüsselt: erst das iPhone entschlüsselt.
- Feedback aus der App: Freitext, freiwillige E-Mail für Rückfragen, bis zu
  3 Screenshots; landet in einer SQLite-Datenbank auf dem Server, ohne Oberfläche.
- Für alle App-Store-Nutzer, mit Missbrauchsschutz und Rate-Grenzen.
- Eigene Datenschutzseite und eigenes Impressum auf der Kube-Puls-Seite,
  ohne Verweis auf bockelbrink.net.
- Wer will, betreibt den Server selbst (dasselbe Image).

## Nicht-Ziele (jetzt)

- Kein Mailversand (kommt später). Marco antwortet aus seinem Mailprogramm
  von app@bockelbrink.net.
- Keine Weboberfläche für Feedback; Zugriff per Befehl auf dem Server.
- Kein Android/FCM. Die Zustellschicht ist so geschnitten, dass FCM später
  ohne Änderung an Agent oder Datenbank dazukommt.
- Kein Drittanbieter-Push (OneSignal, Firebase-SDK in der App o. ä.).

## Ohne Internet (air-gapped)

Kube Puls muss in abgeschotteten Netzen ohne Internet voll nutzbar bleiben
(Marco, 09.12.2026). Deshalb:

- Überwachung, Anmeldung und Verlauf hängen nie am Push-Server oder am
  Internet – wie heute.
- Push ist im Chart standardmäßig aus; ohne `push.enabled=true` baut der
  Agent keine einzige Verbindung nach außen auf (Test: keine ausgehende
  Verbindung außer API-Server/OIDC).
- Die App spricht den Push-Server nur an, wenn für einen Cluster Push an ist
  oder jemand Feedback absendet. Ist er nicht erreichbar, läuft alles andere
  unverändert; Feedback zeigt „Ohne Internet nicht möglich – schreib an
  app@bockelbrink.net“ und behält die Eingaben.
- Push in einem WLAN ganz ohne Internet (Apples „Local Push Connectivity“)
  ist **nicht** geplant.

 (wäre ein Fehlschlag, auch wenn es läuft)

- Der Server sieht Clusternamen, Adressen, Node-/Pod-Namen oder Klartext-Details.
- Der Agent bekommt Schreibrechte im Cluster oder muss sich Geräte merken.
- Jemand kann fremden Geräten Pushes schicken oder sich für fremde Cluster
  anmelden.
- Ein flatternder Cluster schickt Dutzende Pushes.
- Der Server lässt sich über Uploads oder Massenanfragen vollschreiben.

## Wege (betrachtet)

- **A) Eigener kleiner Go-Dienst im Repo (gewählt).** Ein Programm mit
  SQLite, Container auf Marcos Hetzner-Server hinter Caddy, spricht direkt
  mit APNs. Gleiche Sprache, CI und Reviews wie der Agent; selbst betreibbar.
  Kosten: ein Server zu pflegen (Updates, Sicherung).
- **B) Serverlos (z. B. Cloudflare Workers + D1).** Kein Server, aber andere
  Sprache/Werkzeuge, US-Anbieter, für Selbstbetreiber umständlich. Verworfen.
- **C) Fertiger Push-Dienst (OneSignal, Firebase).** Dritter sieht Geräte und
  Inhalte, SDK in der App, Feedback braucht trotzdem einen Server. Verworfen.

## Reihenfolge (drei Teilprojekte, je ein PR bzw. eine PR-Folge)

1. **Einstellungsblatt (Entwurf B)** – nur App, noch ohne Server: neue
   Gliederung, Cluster-Unterseite, „Über“-Bereich mit Links auf Datenschutz
   und Impressum. Push-Schalter und Kurzfassung erscheinen erst mit Teil 3,
   damit keine Schalter ohne Wirkung sichtbar sind.
2. **Server-Grundgerüst + Feedback** – neuer Dienst `cmd/relay`, Feedback-
   Endpunkt, Feedback-Formular in der App, Datenschutz/Impressum der Webseite.
3. **Push** – Schlüssel im Helm-Chart, neue Agent-RPC, Agent meldet
   Statuswechsel, Server stellt über APNs zu, Notification Service Extension
   in der App, Schalter je Cluster werden wirksam.

Impressum und Datenschutz-Verantwortlicher können als kleiner Vorab-PR auf
der Webseite schon vor Teil 2 live gehen (nur auf „roll aus“).

## Teil 1: Einstellungsblatt

Heute: Zahnrad oben in der Übersicht (`OverviewView.swift:118`) öffnet
`SettingsView` mit App-Sperre, Cluster-Liste, „nur lesend“ und Version.

Neu (Entwurf B):

```
Einstellungen                         Fertig
─ Sicherheit
   App-Sperre                         [an]
─ Cluster
   Produktion          Rot            ›
   Staging             Rot · Gelb     ›
   Spielwiese          aus            ›
─ Benachrichtigungen
   Voreinstellung für neue Cluster    ›
─ Hilfe
   Feedback senden                    ›   (Teil 2)
─ Über
   Nur lesend
   Datenschutz ↗   Impressum ↗   GitHub ↗

              Kube Puls 1.x (Build n)          ← klein, grau, ganz unten
```

- App-Version mit Build-Nummer steht als Fußzeile ganz unten im Blatt
  (Wunsch Marco), antippbar zum Kopieren – praktisch für Feedback und
  Fehlermeldungen.
- Die Cluster-Unterseite zeigt zusätzlich die **Agent-Version** des Clusters.
  Dafür bekommt der Puls ein neues Feld `agent_version` (gesetzt beim Build
  per `-ldflags`); ältere Agents ohne das Feld zeigen „unbekannt“.

- Tipp auf einen Cluster → Unterseite mit Name, Issuer und (ab Teil 3) den
  vier Schaltern; dort auch „Cluster entfernen“ (heute per Wischen, bleibt).
- Die Kurzfassung je Zeile („Rot · Gelb“, „aus“) erscheint ab Teil 3.
- Einstellungen je Cluster liegen im bestehenden Cluster-Datensatz
  (`ClusterRecord`), nicht in einer zweiten Liste; beim Entfernen eines
  Clusters verschwinden sie mit.
- Links öffnen die Webseite (Sprache nach Gerätesprache: `/datenschutz/`
  bzw. `/en/privacy/`, `/impressum/` bzw. `/en/imprint/`).

## Teil 2: Server und Feedback

### Server (`cmd/relay`, Paket `internal/relay/…`)

- Ein Go-Programm, ein Container-Image (distroless, nicht-root wie der Agent),
  SQLite-Datei und Bildordner auf einem Volume.
- Läuft hinter Caddy (TLS dort). Adresse z. B. `api.kube-puls.bockelbrink.net`;
  Marco richtet den Server ein. Server-Infrastruktur (Host, Pfade, IP) gehört
  **nicht** ins öffentliche Repo, nur eine Beispiel-Compose-Datei mit Platzhaltern.
- Fehlerantworten allgemein (kein Stacktrace, keine Ausnahme-Meldung);
  4xx dürfen sagen, was am Request falsch war.
- Logs ohne Feedback-Text, E-Mail, Geräte-Token oder Schlüssel.
- Befehle für Marco (per SSH im Container):
  `relay feedback list`, `relay feedback show <nr>` (legt Bilder in einen
  Ordner zum `scp`), `relay feedback delete <nr>`.
- Täglicher Aufräumlauf: Feedback samt Bildern nach 12 Monaten löschen.

### Feedback-Endpunkt

`POST /v1/feedback` (multipart): Felder `text`, `email` (optional),
`app_version`, `os_version`, `install_id`, bis zu 3 Dateien `image`.

Prüfungen in dieser Reihenfolge, Abbruch beim ersten Fehler:

| Was | Grenze |
|---|---|
| Ganzer Request | ≤ 8 MB, vor dem Einlesen (Body-Limit) |
| Text | 1–4000 Zeichen, gültiges UTF-8 |
| E-Mail | optional, ≤ 254 Zeichen, einfache Formprüfung |
| Bilder | ≤ 3, je ≤ 2 MB, Typ am Inhalt erkannt: JPEG, PNG, HEIC |
| Rate | 5 je `install_id` und Tag; zusätzlich je IP (z. B. 20/Tag), IP nur im Speicher |

- Jedes Bild wird dekodiert und neu als JPEG gespeichert (Metadaten weg);
  was sich nicht dekodieren lässt, wird abgelehnt. Dateiname zufällig,
  Ordner nicht über das Web erreichbar.
- Gespeichert: Text, E-Mail, App-/iOS-Version, Zeitpunkt, Bildpfade.
  Nicht gespeichert: IP-Adresse.
- `install_id`: zufällige ID, die die App einmal erzeugt (nicht die
  Geräte-ID von Apple), nur für die Rate-Grenze.
- HEIC: Wenn das Dekodieren in Go ohne cgo nicht sauber geht, nimmt der
  Server nur JPEG/PNG an – die App schickt ohnehin JPEG (siehe unten).

### Feedback in der App

- Einstellungen → „Feedback senden“: Textfeld, „E-Mail für Rückfragen
  (freiwillig)“, „Bild hinzufügen“ über den iOS-Fotoauswähler (`PhotosPicker`,
  keine Fotofreigabe nötig), höchstens 3.
- Hinweis beim Anhängen: „Screenshots können Clusternamen oder Adressen
  zeigen. Bitte nur senden, was du teilen möchtest.“
- Die App verkleinert jedes Bild auf ≤ 2000 px Kantenlänge und speichert es
  neu als JPEG (ohne Ort/Gerät/Zeit). App- und iOS-Version hängt sie selbst
  an; keine Clusterdaten.
- Danach „Danke“-Hinweis; bei Fehler verständliche Meldung, Eingaben bleiben
  erhalten.

### Webseite: Datenschutz und Impressum

- Neue Seiten `/impressum/` und `/en/imprint/`: Angaben nach § 5 DDG –
  Marco Bockelbrink, Hasenweg 7, 32051 Herford, Deutschland; E-Mail
  app@bockelbrink.net; verantwortlich für den Inhalt: Marco Bockelbrink,
  Anschrift wie oben; Art des Angebots (privates, kostenloses Projekt,
  keine Werbung).
- Datenschutzseite: Verantwortlicher direkt mit Name, Anschrift und
  app@bockelbrink.net (statt „siehe Impressum“ auf bockelbrink.net);
  Kontakt app@bockelbrink.net statt nur GitHub-Issues.
- Neuer Abschnitt **Feedback** (mit Teil 2): was gespeichert wird, wozu
  (Antworten, Verbesserung), Speicherort Hetzner Deutschland, Löschung nach
  12 Monaten oder auf Anfrage, keine IP-Speicherung, Rechtsgrundlage
  Einwilligung durch das Absenden.
- Neuer Abschnitt **Push** (mit Teil 3): Cluster-ID, Geräte-Token, die
  Schalter; Details verschlüsselt; Zustellung über Apple; Löschung beim
  Abschalten/Entfernen; selbst betriebene Server sind Sache ihres Betreibers.
- Bisherigen Satz „erhebt keine personenbezogenen Daten für den Entwickler“
  entsprechend anpassen.
- Alle Fußzeilen zeigen auf `/impressum/` bzw. `/en/imprint/`.
- App Store Connect: Datenschutzangaben ergänzen („Kontaktinformationen –
  optional“, „Nutzerinhalte – Feedback, Fotos“), aber erst mit der App-Version,
  die Feedback enthält.

## Teil 3: Push

### Schlüssel und Kopplung (Agent bleibt rein lesend und zustandslos)

- Das Secret mit `push_key` legt der Betreiber an (Entscheidung Marco,
  09.12.2026), nicht das Chart: Ein vom Chart erzeugter Zufallswert bliebe
  bei Argo CD, Flux und `helm template` nicht stabil, und das Chart legt
  grundsätzlich keine Secrets an (`TestNoSecretsRendered`). `push.enabled=true`
  verlangt `push.secretName`. Anlegen mit
  `kubectl create secret generic kube-pulse-push --from-literal=push_key=$(openssl rand -hex 32)`
  (64 Hex-Zeichen, 256 bit).
- Aus `push_key` leitet der Agent per HKDF drei Schlüssel ab:
  `report_key` (Statusmeldungen unterschreiben), `subscribe_key`
  (Geräte-Anmeldungen unterschreiben), `detail_key` (Details verschlüsseln).
- `cluster_id` = die ersten 16 Byte von SHA-256(`report_key` ‖ `subscribe_key`),
  hex. Die ID prüft sich selbst: Der Server nimmt beim ersten Kontakt
  `report_key` und `subscribe_key` an und kontrolliert, dass sie zur ID
  passen. Niemand kann eine fremde ID mit eigenen Schlüsseln belegen.
  `detail_key` und `push_key` erreichen den Server nie.
- Push ist im Chart **standardmäßig aus** (`push.enabled: false`,
  Entscheidung Marco): Der Betreiber schaltet es bei Bedarf bewusst ein,
  damit ein sonst nur lesendes Werkzeug nicht ungefragt nach außen
  verbindet. Die Server-Adresse ist einstellbar (`push.relayURL`, Standard:
  Marcos Server). Ist Push aus, zeigt die App die genaue Chart-Zeile zum
  Einschalten.
- Die NetworkPolicy bekommt eine Ausnahme für ausgehend 443 zum Server
  (`networkPolicy.relayCIDRs`), nur wenn Push an ist.
- Neue RPC `GetPushConfig` auf dem bestehenden, abgesicherten Kanal:
  liefert `relay_url`, `cluster_id`, `subscribe_key`, `detail_key` – **nie**
  `push_key` oder `report_key`. Jeder angemeldete Betrachter darf sie abrufen;
  wer sie hat (auch aus einem verlorenen iPhone), kann sich anmelden und
  Details lesen, aber keine Statusmeldungen fälschen.
- Alter Agent ohne `GetPushConfig` (Unimplemented) oder Push im Chart aus:
  Die Cluster-Unterseite zeigt statt der Schalter einen kurzen Hinweis
  („Für Benachrichtigungen muss der Agent aktualisiert bzw. Push im Chart
  eingeschaltet werden“).

### Anmeldung des iPhones beim Server

- `PUT /v1/subscriptions/{cluster_id}/{device}`: Plattform (`ios`),
  APNs-Token, Schalter (Rot/Gelb/Grün/Details), unterschrieben mit
  HMAC-SHA256 über `subscribe_key` + Zeitstempel (±5 min). Ohne gültige
  Unterschrift keine Anmeldung – wer `push_key` nicht hat, kann sich für den
  Cluster nicht anmelden. `{device}` ist eine zufällige ID der App je Gerät.
- `DELETE` dasselbe beim Abschalten aller Schalter oder Entfernen des Clusters.
- Der Server löscht Tokens, die Apple als ungültig meldet, und Cluster samt
  Anmeldungen, von denen 90 Tage keine Meldung kam.

### Statuswechsel vom Agenten

- Der Agent schickt bei jedem Wechsel (und als Herzschlag z. B. alle 15 min)
  `POST /v1/clusters/{cluster_id}/status` mit Status (grün/gelb/rot),
  Zeitpunkt, optional verschlüsselten Details; unterschrieben mit HMAC über
  `report_key` und Zeitstempel. Die erste Meldung trägt zusätzlich
  `report_key` und `subscribe_key` (siehe selbstprüfende ID).
- Jede Meldung trägt eine Replika-Kennung (Hash des Pod-Namens). Der Server
  merkt sich je Replika den letzten Status; **wirksamer Status** = der
  schlechteste Status aller Replikas, die in den letzten 20 Minuten gemeldet
  haben. Damit fallen doppelte Meldungen weg, kurzer Streit zwischen
  Replikas führt nicht zum Flattern, und eine verlorene Meldung wird beim
  nächsten Herzschlag nachgeholt.
- Wann ein Gerät einen Push bekommt (je Gerät gemerkt: zuletzt gemeldeter
  Status):
  - wirksamer Status wird **rot** und Schalter Rot an → „ist rot“;
  - wird **gelb** (von grün oder rot) und Schalter Gelb an → „ist gelb“;
  - wird **grün** und Schalter Grün an und dem Gerät wurde vorher Rot oder
    Gelb gemeldet → „ist wieder grün“; sonst still;
  - Rot/Gelb sofort; Grün erst, wenn der wirksame Status 2 Minuten lang grün
    blieb (Server-Zeitgeber, wird von jeder Nicht-Grün-Meldung abgebrochen).
- Gegen Flattern zusätzlich: höchstens ein Push je Cluster und Gerät alle
  5 Minuten; ein in der Sperrzeit verpasster Wechsel wird danach mit dem
  dann gültigen Stand nachgereicht.
- Rate-Grenze je Cluster-ID (z. B. 60 Meldungen/Stunde); Überschuss wird
  verworfen und gezählt.
- Gegen Massen-Anlage erfundener Cluster: neue Cluster-IDs höchstens
  10 je IP und Tag, Gesamtobergrenze (z. B. 100 000 Cluster), Geräte je
  Cluster höchstens 50. Die IP stammt aus `X-Forwarded-For`, aber nur, wenn
  die Anfrage vom eingestellten Proxy (Caddy) kommt; sonst die Socket-Adresse.
- Server nicht erreichbar: Agent wiederholt mit wachsendem Abstand und
  schickt immer nur den neuesten Stand; der Puls selbst wird davon nie
  aufgehalten.

### Inhalt und Verschlüsselung

- APNs-Nutzlast: `mutable-content: 1`, generischer Text als Rückfall
  („Ein Cluster hat seinen Status geändert“), `cluster_id`, Status und – nur
  wenn das Gerät Details eingeschaltet hat – das verschlüsselte Detailfeld.
- Details: AES-256-GCM mit `detail_key`, Klartext ist eine kurze Zusammenfassung
  (Zahl NotReady-Nodes, Crash-Loop-Pods, die ersten Namen), insgesamt
  < 2 KB, damit die APNs-Grenze von 4 KB hält.
- Notification Service Extension in der App: liest Clusternamen und
  Schlüssel aus dem gemeinsamen Schlüsselbund (App-Group gibt es schon),
  setzt „<Name> ist rot“, entschlüsselt ggf. Details. Klappt das nicht,
  bleibt der generische Text.
- Die App fragt die Push-Erlaubnis erst, wenn der erste Schalter an ist bzw.
  der erste Cluster mit Voreinstellung „Rot an“ hinzukommt.
- Bereits vorhandene Cluster beim Update auf die Push-Version: Schalter
  bleiben aus; die App zeigt einmal den Hinweis „Benachrichtigungen für
  deine Cluster einrichten?“ mit Sprung in die Einstellungen.

### APNs-Zugang

- Token-basiert (.p8-Schlüssel) über HTTP/2 an Apple; Schlüssel nur auf dem
  Server als Datei/Secret, nie im Repo.
- Nur Production-APNs (Entscheidung Marco, 09.12.2026): Der APNs-Schlüssel
  ist auf das Topic `io.github.marcobockelbrink.kubepulse` und die
  Production-Umgebung beschränkt. Der Relay nimmt nur
  `environment: "production"` an. Push wird mit TestFlight-Builds getestet;
  Xcode-Debug-Builds bekommen keine Pushes.
- Den .p8-Schlüssel legt Marco im Apple-Developer-Konto an. Bis dahin und in
  allen Tests stellt ein Fake-`Sender` zu; Ende-zu-Ende-Prüfung erst mit
  echtem Schlüssel auf dem Server.
- Die App bekommt die Push-Berechtigung (`aps-environment`), die neue
  Erweiterung dieselbe App-Group und Schlüsselbund-Gruppe wie die App.
- Zustellschicht als Schnittstelle (`Sender` mit `Send(ctx, platform, token,
  payload)`), umgesetzt nur für APNs.

## Sicherheit (Kurzfassung, vollständig im Sicherheits-Review je PR)

- Keine Anmeldung von Nutzern am Server; Schutz über die Unterschriften mit
  `push_key` (Agent-Meldungen, Geräte-Anmeldung) und Rate-Grenzen (Feedback).
- Uploads: Größengrenze vor dem Einlesen, Typ am Inhalt, Neukodierung,
  zufällige Namen, nicht ausgeliefert.
- Parametrisierte SQL-Abfragen; Datenbank und Bilder in Sicherung (verschlüsselt,
  außer Haus) – Aufbau der Sicherung legt Marco mit dem Server fest.
- Geheimnisse (APNs-Schlüssel) nur auf dem Server; der Agent kennt nur seinen
  eigenen `push_key`.

## Dem Bauenden überlassen

- Paketaufteilung im Server, SQLite-Treiber (ohne cgo bevorzugt), Migrationsform.
- HKDF-Labels und Signatur-Header-Format.
- Exakte Rate-Zahlen innerhalb der genannten Größenordnung.
- Texte und Übersetzungen (de/en) im Stil der bestehenden App.
