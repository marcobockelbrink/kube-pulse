# Android-App

[English](app-android.md) · **Deutsch**

Die App zeigt auf dem Android-Telefon auf einen Blick, ob alle eingerichteten
Cluster grün sind. Sie ist rein lesendes Monitoring: Sie ändert nie etwas am
Cluster, und der Agent hat nur Leserechte (ADR-001). Code:
[`apps/android/`](../apps/android/), Entscheidung für native Apps:
[ADR-004](adr/004-native-apps.de.md). Sie folgt der iOS-App
([docs/app-ios.de.md](app-ios.de.md)) bei Ampel-Regeln, Einrichtungs-Link und
Sicherheitsmodell; hier stehen nur die Android-Eigenheiten.

## Was die App zeigt

<p align="center">
  <img src="../apps/android/play/screenshots/de-DE/02-uebersicht.png" alt="Übersicht" width="200">
  <img src="../apps/android/play/screenshots/de-DE/03-detail-staging.png" alt="Cluster-Detail" width="200">
  <img src="../apps/android/play/screenshots/de-DE/05-einstellungen.png" alt="Einstellungen" width="200">
</p>

- **Übersicht:** großer Kreis mit dem schlimmsten Zustand über alle Cluster,
  darunter je Cluster eine Zeile; Tippen öffnet das Detail.
- **Detail:** Nodes und Pods mit Status, nicht bereite Nodes, Hinweise an Nodes
  („Speicher knapp“, „Platte knapp“, „Prozesse knapp“, „gesperrt“; mehrere an
  einem Node mit Komma getrennt: „Speicher knapp, Platte knapp“; sie ändern die
  Ampel nicht), Pods mit Problemen je Namespace (der Namespace mit den meisten
  zuerst): „stürzt ab“ mit Grund, Exit-Code und Neustarts, „hängt“ mit Grund in
  Alltagssprache und Uhrzeit („seit 12:31“, an einem anderen Tag mit Datum:
  „seit 12. Dez., 12:31“, in einem anderen Jahr mit Jahr: „seit 12. Dez. 2025,
  12:31“; Zeitzone und 12-/24-Stunden-Format des Geräts). Eine Zeit in der
  Zukunft (Uhr des Agenten geht vor) steht da wie jede andere. Ohne
  Grund steht nur „hängt“ da. Antippen einer Zeile zeigt Container und Image, bei
  abstürzenden Pods auch die Zeit des letzten Absturzes; aufgeklappte Zeilen
  bleiben beim Drehen des Geräts aufgeklappt. Kommen beide Arten vor,
  nennt der Grund unter dem Namen und in der Übersicht beide: „25 Pods crashen,
  2 Pods hängen“; die Kachel im Kopf zählt sie zusammen („mit Problemen“). Sendet
  ein Agent eine Liste, aber eine kleinere Zahl, zählt die App die gelisteten
  Pods. Ein Node-Hinweis, dessen Art die App nicht kennt, wird nicht gezeigt
  und nicht mitgezählt.
  Darunter letzter Puls, angemeldet als, Gerät gültig bis, „Neu anmelden“,
  „Cluster entfernen“. Bei Agenten, die diese Angaben noch nicht senden, stehen
  nur Name und Neustarts da.
- **Rollouts** (im Detail, nur wenn einer hängt), wortgleich zu iOS
  ([docs/app-ios.de.md](app-ios.de.md#was-die-app-zeigt)): Deployments, StatefulSets und DaemonSets,
  deren Rollout nicht fertig wird, am längsten hängende zuerst (höchstens 20, der Rest als „+N
  weitere“), je Eintrag Name, Art und Grund, darunter Namespace und seit wann: „Rollout von web
  hängt: neue Pods werden nicht bereit (0 von 3)“, „… neue Pods crashen (4 Neustarts)“ oder „…
  Frist überschritten“; unbekannte Gründe als „Rollout von web hängt“. Ein crashender Pod eines
  hängenden Rollouts trägt „gehört zu Rollout web“. Gelb nennt die Rollouts im Kopf und in der
  Übersicht mit („Gelb · 1 Rollout hängt“, „2 Pods crashen, 1 Rollout hängt“); die Kachel „mit
  Problemen“ zählt nur Pods. Agenten ohne diese Felder oder ohne Leserecht auf `apps` (älteres
  Chart): kein Abschnitt.
- **Auslastung** (im Detail, über den Problemlisten): drei Tachos für den ganzen
  Cluster – CPU, RAM, Pods. Die große Zahl ist der Verbrauch in Prozent der
  Kapazität („genutzt“), darunter „reserviert N %“; bei Pods die belegten Plätze
  („belegt“, darunter z. B. „212 / 550“). Meldet der Cluster keinen Verbrauch
  (kein Metrics-Server oder im Agenten abgeschaltet), zeigt der Tacho die
  Reservierung mit „reserviert“ und „keine Messwerte“. Unter 80 % grün, ab 80 %
  gelb, ab 90 % rot; die Zahl steht immer dabei. Ohne Kapazität steht „–“. Unter
  den Problemlisten folgt „Auslastung je Node“: je Node ein Balken für CPU und
  RAM (höchstens 20 Nodes, der am stärksten ausgelastete zuerst; hat der Cluster
  mehr, steht z. B. „Die 20 am stärksten ausgelasteten von 37 Nodes“ darunter).
  TalkBack liest jeden Tacho und jede Node-Zeile als eine Ansage, beim Tacho mit
  den absoluten Werten („4,2 von 8 Kernen“, „12,4 von 32 GiB“). Die Auslastung
  ändert die Ampel nie; bei älteren Agenten fehlt der Abschnitt. Bei großer
  Schrift wächst die Zahl im Tacho nur so weit, wie sie in den Bogen passt
  (höchstens ein Fünftel der Tachobreite); die Zeilen darunter brechen um.
- **Fremde Daten:** Alles, was der Agent sendet, gilt als fremd. Namen, Gründe,
  Images und die Agent-Version werden gesäubert: Steuer- und Formatzeichen
  (Bidi, Zeichen ohne Breite, Tag-Zeichen), halbe Surrogatpaare, private und
  nicht vergebene Codepoints werden zu einem Leerzeichen, Leerraum jeder Art
  wird zusammengezogen, die Länge ist begrenzt (Namen 253, Gründe 64, Images
  253, Version 64 Zeichen). Bleibt von einem Namen nichts übrig, steht „–“ da.
  Anzahlen (Pods, Nodes, Neustarts) übernimmt die App nur zwischen 0 und
  1 000 000, Listen bis 20 Einträge. Zeiten vor 1970-01-01T00:00:01Z oder nach
  dem Jahr 9999 gelten als unbekannt; die Zeile steht dann ohne „seit …“ da.
- **Cluster** (im Detail, vor den Sicherheitslücken): Kubernetes-Version mit „Neuer Patch“ und „Support bis …“, Versionen der Nodes
  und Betriebssysteme, wie unter iOS ([docs/app-ios.de.md](app-ios.de.md#was-die-app-zeigt)).
- **Sicherheitslücken** (im Detail): die CVEs im Kubernetes-Kern, die der Agent
  für die Versionen des Clusters gefunden hat, wie unter iOS
  ([docs/app-ios.de.md](app-ios.de.md#was-die-app-zeigt)): CVE-Nummer, Stufe,
  Komponente, betroffene Versionen, Fix, „Details“-Link (nur `https`), höchstens
  50 und „+N weitere“, darüber „Stand: …“ (älter als 24 h in Gelb), sonst ein
  Hinweis („Die CVE-Liste wird noch geladen“, „CVE-Prüfung braucht eingerichtete
  Mitteilungen“, „Agent kennt die CVE-Prüfung noch nicht“). In der Übersicht ein
  Schild mit Anzahl. Ändern die Ampel nie.
- **Zertifikate** (im Detail): die Ablaufdaten der Kern-Zertifikate, kürzeste Restlaufzeit zuerst,
  wie unter iOS ([docs/app-ios.de.md](app-ios.de.md#was-die-app-zeigt)): Art, Name, Subject,
  „läuft ab in 5 Tagen“ (Gelb ab 30, Rot ab 7 Tagen und bei abgelaufenen), „geprüft …“ und
  „zuletzt gelesen …“, dazu die Kubelet-Hinweise („Kubelet-Zertifikate nicht erreichbar –
  networkPolicy.nodeCIDRs setzen“, „N Kubelets nicht erreichbar“, „Kubelet-Prüfung im Chart
  ausgeschaltet“, siehe [deploy.de.md](deploy.de.md#ablaufende-kern-zertifikate)). In der Übersicht ein
  Symbol mit Anzahl ab einem Zertifikat in 30 Tagen oder früher. Ändern die Ampel nie.
- **Einstellungen** (Zahnrad): App-Sperre; Cluster mit Unterseite (Name mit Stift zum
  Umbenennen und „Originalname wiederherstellen“, Zugang, Ablauf des Zertifikats, Agent-Version mit Hinweis, wenn der
  Agent älter als die App ist, Nodes, Benachrichtigungen, Schlafzeiten, Entfernen);
  Voreinstellung für neue Cluster; Demo; Über (nur lesend, Datenschutz,
  Impressum, Quellcode).
- **Benachrichtigungen** je Cluster: Rot, Gelb, Wieder grün, Nicht erreichbar,
  Sicherheitslücken (aus / ab mittel / ab hoch / ab kritisch), Zertifikate (aus / alle Stufen / nur 7 Tage und kürzer), Verschwundene Nodes, Support-Ende, Details mitsenden
  (siehe [Push](#push)).
- **Demo** ohne Cluster: auf dem Begrüßungsbildschirm „Demo ansehen“. Drei
  erfundene Cluster, deren Zustand sich etwa alle 75 s ändert; das Band
  „Demo · erfundene Daten“ mit „Beenden“ bleibt sichtbar. Die Demo verbindet
  sich mit nichts und mischt sich nie mit echten Clustern.
- Telefon hoch und quer, Tablet: Bei wenig Höhe (Telefon quer) steht die Ampel klein neben der
  Überschrift; auf breiten Bildschirmen stehen Übersicht, Detail und Verlauf in einer mittigen
  Spalte (höchstens 640 dp, `ui/Layout.kt`, wie iOS). Der Clustername geht in der Liste vor,
  gekürzt wird zuerst der Grund rechts.
- Deutsch und Englisch nach Systemsprache, hell und dunkel nach Systemeinstellung.
- Ampel-Regeln (rot/gelb/grün/grau, „nie grün ohne frische Daten“) wie iOS:
  [docs/app-ios.de.md#ampel-regeln](app-ios.de.md#ampel-regeln). Die App beobachtet
  die Cluster nur im Vordergrund.
- **Plattform-Update (blau):** Werden die Nodes nacheinander neu gestartet oder ersetzt, ist der
  Cluster blau und zeigt den Stand („Update läuft · 3 von 14“), im Detail eine Karte mit Beginn und
  Balken. Blau steht anstelle von Grün oder Gelb, Rot geht immer vor. Ein älterer Agent meldet kein
  Update, dann bleibt die normale Ampel.

- **Support-Ende** (Schalter je Cluster, Standard an; stille Umstellung bei Clustern mit Mitteilungen): Mitteilung 60 und
  14 Tage bevor der Support der Kubernetes-Version endet und am Tag danach, nie bei Anbieter-Versionen (GKE, EKS,
  k3s …), nie „behoben“. Version und Datum nur mit „Details mitsenden“; die Tage rechnet das Telefon. Kennt der Relay die
  Art nicht, ist nur dieser Schalter gesperrt und wird täglich still neu versucht. Texte wie in
  [app-ios.de.md](app-ios.de.md).
- **Nodes kommen und gehen:** beitretende und gesperrte Nodes stehen grau mit „tritt bei“ bzw.
  „in Wartung“ im Detail, die Kopfzeile zählt „4/5 Nodes · 1 tritt bei · 1 in Wartung“; sie
  färben nicht rot, solange Anlaufzeit (Standard 10 min) bzw. Wartungsfrist (30 min) laufen
  (Regel: [app-ios.de.md](app-ios.de.md#ampel-regeln)). Ein Zustand 0 (älterer Agent) gilt als „nicht
  bereit“. Je Cluster der Schalter **Verschwundene Nodes** (aus / an, Standard an; stille
  Umstellung bei bestehenden Clustern; fehlt dem Relay die Art, Rückfall Support-Ende, Node, Zertifikat, CVE,
  mit täglichem neuem Versuch). Die Mitteilung nennt den Node-Namen nur mit „Details mitsenden“
  und ist nie ein „behoben“. In den Cluster-Einstellungen der Abschnitt **Nodes** mit Anlaufzeit
  (2 bis 60 min, Schritt 1) und Wartungsfrist (5 bis 240 min, Schritt 5) über
  `GetClusterSettings`/`SetClusterSettings`: nur mit OIDC-Anmeldung änderbar, Einladungs-Geräte
  sehen sie gesperrt; ohne Push gelten sie nur bis zum Neustart des Agenten. Höchstens
  10 Änderungen je Minute und Replika.

Noch nicht in der Android-App (kommt mit Updates im Test): Feedback. Node-Ereignisse
(„verschwunden“, „entfernt“, „beigetreten“) stehen im [Verlauf](#verlauf).
Weitere Grenzen dieser Funktion (Agent-Neustart, eine Replika, gleichzeitiger Abruf der
Einstellungen): [app-ios.de.md](app-ios.de.md#bekannte-grenzen).

## Bauen und testen

Voraussetzungen: JDK 17, Android SDK mit Plattform 36 (`ANDROID_HOME` oder
`apps/android/local.properties` mit `sdk.dir=…`). Gradle kommt über den Wrapper.
Die App läuft ab Android 10 (API 29).

| Befehl (aus dem Repo-Wurzelverzeichnis) | Was es tut |
|---|---|
| `make -C apps/android test` | Unit-Tests: `:core:test` (reines Kotlin, gemeinsame Vektoren aus `testdata/`), `:shared:testDebugUnitTest` (Ablage), `:app:testDebugUnitTest` und `:wear:testDebugUnitTest` (Robolectric) |
| `make -C apps/android check` | Alles, was der CI-Job `android-check` prüft: Tests, Lint, Berechtigungs-Prüfung des Manifests, Debug-APKs, Release-Bundles von Handy und Uhr |
| `make -C apps/android ui-test` | Bedien-Abläufe mit der echten App und erfundenen Daten in einem Emulator, den Gradle verwaltet; dieselben Abläufe wie auf dem iPhone (`testdata/uiflows/flows.txt`). CI-Job `ui-flows` |
| `make -C apps/android bundle` | Release-Bundle `apps/android/app/build/outputs/bundle/release/app-release.aab` |
| `make -C apps/android bundle-wear` | Release-Bundle der Uhr-App `apps/android/wear/build/outputs/bundle/release/wear-release.aab` |

**Instrumentierte Tests** (Emulator oder Gerät, nicht in der CI): Keystore-Schlüssel,
TLS 1.3 mit Client-Zertifikat, gRPC, verschlüsselte Ablage.

```sh
cd apps/android
ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest \
  -Pandroid.testInstrumentationRunnerArguments.notPackage=io.github.marcobockelbrink.kubepulse.ui
```

`PushProbeTest` läuft nur mit eigenen Argumenten gegen einen lokalen Relay
(siehe [apps/android/README.de.md](../apps/android/README.de.md)); `R8SmokeTest` prüft
den minifizierten Release-Build (`-Pkp.r8Smoke`).

### Firebase (Push) beim Bauen

`google-services.json` liegt **nie** im Repo. Der Build liest sie aus
`$KP_GOOGLE_SERVICES_JSON`, sonst aus `~/.config/kube-puls/google-services.json`.
Fehlt sie (CI), baut die App ohne Push (`BuildConfig.PUSH_ENABLED = false`); zeigt
`KP_GOOGLE_SERVICES_JSON` auf eine fehlende Datei, bricht der Build ab.

### Release-Signierung (Play-Upload-Schlüssel)

Play App Signing verwaltet den App-Schlüssel; lokal gibt es nur den
**Upload-Schlüssel**. Er liegt außerhalb des Repos, das Passwort nur im
macOS-Schlüsselbund:

- Keystore: `~/.config/kube-puls/upload-keystore.p12` (PKCS12, RSA 4096, Alias
  `upload`), anderer Ort über `KP_UPLOAD_KEYSTORE`.
- Passwort: Schlüsselbund-Eintrag `kube-puls-upload-key`, Konto `upload`.

```sh
export KP_UPLOAD_KEY_PASSWORD="$(security find-generic-password -s kube-puls-upload-key -a upload -w)"
make -C apps/android bundle
jarsigner -verify apps/android/app/build/outputs/bundle/release/app-release.aab   # "jar verified."
unset KP_UPLOAD_KEY_PASSWORD
```

Ohne `KP_UPLOAD_KEY_PASSWORD` bleibt das Bundle unsigniert (so baut die CI).
Ist das Passwort oder `KP_UPLOAD_KEYSTORE` gesetzt, aber der Keystore fehlt,
bricht der Build ab, statt still unsigniert zu bauen. Geht der Upload-Schlüssel
verloren, lässt er sich in der Play Console zurücksetzen; der App-Schlüssel bei
Google bleibt.

## Installieren

- **Geschlossener Test bei Google Play:** Mitglied der Google-Gruppe
  [kube-puls-tester](https://groups.google.com/g/kube-puls-tester) werden, dann
  über den Einladungslink installieren (siehe Webseite, Abschnitt „Beta für Android“).
- **Entwicklung:** `make -C apps/android check`, dann
  `adb install -r apps/android/app/build/outputs/apk/debug/app-debug.apk`.

## Cluster hinzufügen

<p align="center">
  <img src="../apps/android/play/screenshots/de-DE/06-hinzufuegen.png" alt="Cluster hinzufügen" width="200">
</p>

Wie iOS: Einrichtungs-Link `kubepulse://add?…` öffnen, QR-Code in der App
scannen („QR-Code scannen“ nutzt den Code-Scanner der Google-Play-Dienste, ohne
Kamera-Berechtigung) oder den Link einfügen. Die App zeigt alle Werte und den
SHA-256-Fingerabdruck der Server-CA; erst „Weiter zur Anmeldung“ nimmt Kontakt
auf. Anmeldung im Browser (Custom Tab, PKCE, `prompt=login`), danach registriert
sich das Telefon mit eigenem Zertifikat. Die App fordert die Scopes `openid profile
offline_access` an; `profile` liefert den Namen für „Angemeldet als“ (wie iOS;
der Client muss alle drei erlauben, siehe [app-ios.de.md](app-ios.de.md) unter „Scopes“). Link erzeugen und Warnungen:
[docs/app-ios.de.md#cluster-hinzufügen-einrichtungs-link](app-ios.de.md#cluster-hinzufügen-einrichtungs-link).

Per Einladung (Link v3 von `kubepulse invite`) wie iOS: Bestätigung „Zugang als <Person>
(Einladung)“ ohne Netzverkehr, dann „Einladung einlösen“ (Server prüfen, einlösen), kein
Anmeldefenster und kein Token. Das Gerät verlängert sein Zertifikat selbst im Vordergrund,
sobald weniger als 20 Tage übrig sind. Schlüssel je Cluster in zwei Keystore-Fächern
(`kp.invite.<id>.a|b`); welcher gilt, steht im gespeicherten Ketten-Datensatz, der Wechsel ist
ein Schreibvorgang. Prüfschritte auf dem Gerät: [docs/app-ios.de.md#prüfliste-testflight-einladung](app-ios.de.md#prüfliste-testflight-einladung)
(gleich, „QR-Code scannen“ statt Kamera-App).

Nach dem Einlösen zeigen die Cluster-Einstellungen „Per Einladung als <Person>“, die
Geräte-Kennung (die ersten 8 Zeichen wie in `kubepulse invite list`) und das Ablaufdatum des
Zertifikats; bei OIDC-Clustern steht dort die Seriennummer des Zertifikats (für
`kubepulse device revoke`). Die Verlängerung läuft nur, solange die App offen ist: Ein Gerät,
das 30 Tage nicht geöffnet wurde, braucht eine neue Einladung („Zertifikat abgelaufen – neue
Einladung nötig“). Meldungen und was zu tun ist:

- „Diese Einladung gilt nicht: Sie ist unbekannt, abgelaufen oder wurde schon benutzt.“ Beim
  Admin eine neue Einladung holen. Ein Link, der schon bei einem Versuch mit
  Verbindungsabbruch verbraucht wurde, wird ebenso ersetzt.
- „… dein Zugang ist noch nicht freigegeben.“ Der Admin muss die Rechte vergeben; danach
  denselben Link noch einmal öffnen.
- „Zugang entzogen – neue Einladung nötig“: Der Admin hat das Gerät entfernt. „Neue Einladung
  scannen“ ersetzt den alten Eintrag.
- „Keine Verbindung“ in der Liste (Detailansicht: „Der Agent ist gerade nicht erreichbar. Die App
  versucht es weiter, solange sie offen ist.“) ist kein Entzug: Agent oder Kubernetes-API sind gerade nicht zu
  erreichen, kurz nach dem Einlösen oder Verlängern auch einen Moment lang bei zwei Replikas.
  Die App versucht es weiter.
- „Dieser Agent kann keine Einladungen einlösen (zu alt oder Einladungen ausgeschaltet).“
  Beim Admin nachfragen (Agent v0.5.0 mit `invite.enabled`).
- Beim Einlösen „Der Agent ist gerade nicht erreichbar oder kann die Einladung nicht prüfen.
  Versuche es gleich noch einmal.“: Agent oder Kubernetes-API sind nicht erreichbar; kein Entzug,
  noch einmal versuchen.
- „Zu viele Versuche. Warte ein paar Minuten und versuche es dann erneut.“: Rate-Grenze am
  Anmelde-Port, warten.

Für Betreiber: [deploy.de.md](deploy.de.md#einladungen-anmeldung-ohne-oidc).

## Sicherheitsmodell

Gleich streng wie iOS ([docs/app-ios.de.md#sicherheitsmodell](app-ios.de.md#sicherheitsmodell)):

- **Geräteschlüssel:** ein P-256-Schlüssel je Anmeldedienst im Android Keystore,
  StrongBox wenn vorhanden, sonst TEE; nie exportierbar, nie ein Software-Schlüssel.
  Ohne gesicherte Hardware zeigt die App eine klare Meldung statt auszuweichen.
  Derselbe Schlüssel bindet die Tokens (DPoP), unterschreibt den CSR und dient als
  mTLS-Client-Schlüssel.
- **Verbindung:** gRPC über TLS 1.3, Vertrauen nur in die Server-CA aus dem
  Einrichtungs-Link, Hostname-Prüfung, Client-Zertifikat aus dem Keystore.
- **Network Security Config** (`res/xml/network_security_config.xml`): kein Klartext, für
  alles mit Standard-Vertrauen (Anmeldedienst, Push-Relay, Firebase) nur die System-Anker, keine
  Nutzer-CAs. Die Verbindung zum Agenten prüft ihre Server-CA selbst (eigener TrustManager mit
  genau der CA aus dem Link); daran ändert die Datei nichts.
- **Ablage:** Cluster-Liste, Tokens, Zertifikatsketten und Push-Schlüssel in einer
  Datei, verschlüsselt mit einem AES-GCM-Schlüssel aus dem Keystore, im
  No-Backup-Verzeichnis; `allowBackup=false`, Datenextraktion ausgeschlossen.
  Nach einer Neuinstallation löscht die App alte Keystore-Schlüssel.
- **App-Sperre:** an, sobald das Gerät eine Displaysperre hat; fragt beim Öffnen
  und nach 5 Minuten oder länger im Hintergrund (Biometrie oder Displaysperre).
  Die App-Vorschau im Task-Wechsler ist verdeckt.
- **Berechtigungen:** nur `INTERNET`, `POST_NOTIFICATIONS` (erst nach der
  Bestätigung von Push für einen Cluster) und die normalen Berechtigungen von
  Biometrie und FCM; der Build
  prüft das zusammengeführte Manifest gegen eine Erlaubt-Liste.
- **Logs** nur in Debug-Builds, nie Tokens, Schlüssel oder Clusternamen.

## Verlauf

Gleich wie auf iOS: dieselben Einträge, Regeln und Grenzen, beschrieben im
[Verlauf der iOS-App](app-ios.de.md#verlauf). Beide Apps prüfen das Zusammenführen gegen dieselben
Testfälle in [`testdata/eventlog/`](../testdata/eventlog/).

- **Inhalt:** Farbwechsel des Agenten mit Gründen, Node-Ereignisse (verschwunden, vom Autoscaler
  oder nach Wartung entfernt, entfernt, beigetreten), App-Ereignisse (Cluster hinzugefügt/entfernt,
  Gerät registriert/erneuert, Anmeldung nötig, keine Berechtigung, Verbindung
  verloren/wiederhergestellt) und die Marken „Agent-Verlauf seit“, „Lücke“ und „gekürzt“.
- **Wo:** in der Übersicht der Knopf „Verlauf“ (alle Cluster, nach Tagen, neueste oben), im Detail
  eines Clusters die letzten 5 Einträge mit „Alle anzeigen“. TalkBack liest jede Zeile als einen
  Eintrag.
- **Abruf:** `ListEvents` mit Node-Ereignissen, höchstens einmal pro Minute und nur im Vordergrund.
  Der erste Abruf nach jedem Öffnen holt alles, danach nur ab dem jüngsten gespeicherten Wechsel
  (2 min Überlappung). Ziehen zum Aktualisieren holt alles. Fehler bleiben still.
  Einladungs-Geräte fragen ohne Token.
- **Ablage:** nur auf diesem Telefon, verschlüsselt mit einem Keystore-Schlüssel
  (`files/event_log.bin`), vom Backup und von der Geräteübertragung ausgenommen. Je Cluster
  höchstens 200 Farbwechsel, 100 App-Ereignisse und 100 Node-Einträge, 7 Tage. Ist die Datei
  kaputt oder der Schlüssel weg, beginnt der Verlauf leer. Ist der Keystore nur gerade nicht
  erreichbar, bleibt die Datei unangetastet. „Ablage zurücksetzen“ löscht auch den Verlauf (wie
  eine Neuinstallation).
- **Entfernen:** Der Verlauf des Clusters wird gelöscht bis auf „Cluster entfernt“ (ohne Namen,
  7 Tage). Was dabei liegen blieb, räumt die App beim nächsten Start oder Öffnen weg.
- **Demo:** zeigt einen eigenen Beispiel-Verlauf und lässt den echten unberührt.

## Push

- **Nicht erreichbar und Schlafzeiten:** Der Schalter „Nicht erreichbar“ (ab Werk an) gilt für die
  Mitteilungen `unreachable`, `not_awake` und `reachable` des Relays (ohne Details). Solange für
  einen Cluster ein Schalter an ist, liest die App dessen Stand beim Relay (Schlafzeit, letzte
  Meldung, Abmeldung): im Vordergrund höchstens einmal je Minute, sofort beim Verlust der
  Verbindung und beim Öffnen der Cluster-Seite. Die letzte Antwort hält sie vor. Ein Cluster ohne
  Verbindung zeigt damit „schläft bis Mo 07:00“, „abgemeldet seit 14:32“, „nicht erreichbar seit
  14:32“ oder „sollte seit 07:00 wach sein“ statt „Keine Verbindung“; ein schlafender Cluster hat
  eine eigene ruhige Farbe, steht hinter den grünen und zählt nicht in die große Ampel. Die
  Schlafzeiten (Vorlagen „Nie“, „Abends und am Wochenende“, „Nur Wochenende“, „Eigene Zeiten“)
  stehen auf der Cluster-Seite unter den Mitteilungen, gelten für alle Geräte und werden mit der
  Zeitzone des Telefons gespeichert. Die Rechnung liegt in `SleepSchedule` (`:core`) und ist über
  `testdata/push/vectors.json` mit Relay und iOS abgeglichen. Ein älterer Relay, der das neue
  Feld der Anmeldung ablehnt, bekommt die Anmeldung ohne das Feld; Schalter und Schlafzeiten
  fehlen dann für diesen Cluster. Nach dem Update meldet sich jeder Cluster mit einem Schalter an
  einmal neu an, jetzt mit „Nicht erreichbar“.
- Zustellung über Firebase Cloud Messaging (nur `firebase-messaging`; Analytics
  und Werbe-ID per Manifest aus). Push nur nach Bestätigung: beim Hinzufügen
  mit dem Schalter „Benachrichtigen, wenn der Cluster rot wird“ (vorbelegt aus
  der Voreinstellung, an = die ganze Voreinstellung, ist sie ganz aus: die Voreinstellung ab Werk) und
  „Weiter zur Anmeldung“,
  oder später mit einem Schalter auf der Cluster-Seite. Erst dann fragt die App
  nach der Erlaubnis (ab Android 13), holt das FCM-Token und meldet beim Relay an;
  vorher spricht sie nicht mit Google Firebase und nicht mit dem Relay (der
  QR-Scanner ist ein Modul der Google-Play-Dienste). Schalter aus: kein Push,
  kein FCM, kein Relay. Scheitert `GetPushConfig` beim Hinzufügen, bleibt die Wahl
  gespeichert und wird beim nächsten Vordergrund oder Öffnen der Cluster-Seite
  nachgeholt (ohne FCM-Token, z. B. ohne Play-Dienste, höchstens 3 Versuche,
  dann mit Hinweis verworfen). In der Demo und in Builds ohne Push fehlt der
  Schalter.
- Der Agent des Clusters muss Push eingeschaltet haben (`push.enabled=true`,
  `push.secretName`). Die App holt per `GetPushConfig` Relay-Adresse, Cluster-ID
  und Schlüssel und meldet das Telefon beim Relay an
  (`platform: "android"`, FCM-Token, Schalter), unterschrieben mit `subscribe_key`.
- Der Relay schickt reine Datennachrichten (`cid`, `st`, optional `d`; bei
  Hinweisen `st = notice_new|notice_resolved` dazu `k` = Art, `n` = Anzahl als
  Text, `lvl` = höchste Stufe, `d` nur bei genau einem Fund). Collapse-Key ist
  `<cid>` bzw. `<cid>-<kind>` bei Hinweisen; das Telefon zeigt Hinweise ebenso
  unter dem Tag `<cid>-<kind>`, damit sie nie eine Statusmeldung ersetzen. Das
  Telefon setzt den Clusternamen aus seiner Ablage ein und entschlüsselt die
  Details; Google und der Relay sehen weder Namen noch Klartext. Meldungen für
  entfernte Cluster oder ausgeschaltete Schalter verwirft das Telefon; lässt sich
  ein Cluster nicht zuordnen, erscheint „Ein Cluster hat seinen Status geändert“.
  Die entschlüsselten Details zählen die Gründe auf, hängende Rollouts zuletzt, dann die Namen
  (bei Gelb Rollouts vorn, bei Rot Nodes und Pods vorn, Rollouts zuletzt): „1 Pod im Crash-Loop, 1 Rollout hängt: shop/web, shop/web-7d4f9-x2k8p“, wie
  iOS. Hängende Rollouts lösen keine eigene Mitteilung aus, sie kommen mit der Gelb-Mitteilung.
- **Sicherheitslücken:** Die Auswahl (ab Werk „ab hoch“, für neue Cluster und einmal still
  für bestehende mit einem Schalter an) geht als `notice_min` an den Relay. Mitteilung bei einer neuen CVE ab der Stufe und wenn sie behoben ist;
  mit „Details mitsenden“ mit CVE-Nummer, Komponente und Fix-Version, sonst
  Anzahl und höchste Stufe. Schwelle aus: Hinweise verwirft das Telefon. Kennt
  der Relay noch keine Hinweise, ist die Auswahl gesperrt („Dein Relay kennt
  Sicherheitslücken noch nicht“). Entfernen eines Clusters nimmt auch seine
  Hinweis-Benachrichtigungen weg.
- **Zertifikate:** Auswahl je Cluster „Aus“, „Alle Stufen (ab 30 Tagen)“ (ab Werk), „Nur 7 Tage
  und kürzer“; geht als `notice_min` (`{"cert":"d30"}` bzw. `{"cert":"d7"}`) an den Relay.
  Mitteilung bei jeder erreichten Stufe (30 Tage, 7 Tage, 1 Tag, abgelaufen) und wenn das
  Zertifikat erneuert ist; mit „Details mitsenden“ mit Art, Name und Ablaufdatum. Kennt der Relay
  keine Zertifikats-Hinweise, ist die Auswahl gesperrt („Dein Relay kennt Zertifikats-Hinweise
  noch nicht“).
- Voreinstellung für neue Cluster (änderbar): Rot, Nicht erreichbar, Sicherheitslücken ab hoch, Zertifikate (alle
  Stufen), Verschwundene Nodes und Support-Ende an; Gelb, Wieder grün und Details aus. Sie belegt den
  Schalter beim Hinzufügen vor. Alle Schalter aus oder Cluster entfernen →
  Abmeldung beim Relay; Entfernen nimmt auch die Benachrichtigung des Clusters
  weg. Neues FCM-Token → alle
  Cluster mit Push werden neu angemeldet.
- Relay: [docs/relay.de.md](relay.de.md). Datenschutz:
  [Webseite, Abschnitt Benachrichtigungen](https://kube-pulse.app/datenschutz/#push).

## Widgets

<p align="center">
  <img src="../apps/android/play/screenshots/de-DE/07-widgets.png" alt="Widgets auf dem Startbildschirm" width="200">
</p>

- **Inhalt:** Ampel der gewählten Cluster (je Widget einstellbar, ohne Auswahl alle), schlimmster zuerst, dazu
  „Stand 14:32“. Passt nicht alles hinein, steht „+3 weitere“ da. Zwei Widgets: „Cluster-Status“ (Liste, Größe änderbar) und „Ampel ohne Namen“.
- **Woher der Stand kommt:** Zwei Quellen, die jüngere gilt: was die App zuletzt selbst sah, und die Farbe vom
  Relay (`status` in `GET …/state/…`). Eine Status-Mitteilung lässt die Widgets sofort beim Relay nachfragen. Den Relay fragt ein Widget nur für
  Cluster, bei denen ein Mitteilungs-Schalter an ist; andere zeigen nur, was die App sah.
- **Alter:** Android lädt Widgets alle 30 min neu; grau zeichnet sie ein ungenauer Wecker, bis zu 10 min nach dem Ablauf. Ein Stand gilt eine Stunde ab der letzten Meldung des Clusters, danach wird er grau („Stand veraltet“), nie bleibt altes
  Grün stehen. Fällt ein Cluster aus, ohne dass eine Mitteilung kommt, kann sein Widget also bis zu 70 min
  die alte Farbe zeigen. „Nicht erreichbar“ steht nur da, wenn der Relay es beim Lesen so sah. Schlafende Cluster erscheinen ruhig.
- **Plattform-Update:** Blau, auch bei geschlossener App: Der Relay nennt im Stand `updating`, Grün und Gelb erscheinen
  dann als Blau, Rot bleibt Rot. Nennen Agent oder Relay das Feld nicht (ältere Version), ist Blau nur zu sehen, wenn die
  App es selbst sah.
- **Datenschutz:** „Cluster-Status“ mit Namen ist vom Sperrbildschirm ausgenommen (`not_keyguard`, ab Android 16); dort gibt es nur „Ampel ohne Namen“. Antippen öffnet die Cluster-Seite hinter der App-Sperre.
- **Ablage:** Farben, Zeiten, Schlafzeiten und Auswahl in SharedPreferences `kp.widgets`, Namen und Schlüssel nur in der verschlüsselten Ablage. Regeln: `core/widget/WidgetStatus.kt`. Ohne Glance und WorkManager, damit keine neuen Berechtigungen nötig sind. Die Demo schreibt nie in die Widgets.

## Uhr (Wear OS)

<p align="center">
  <img src="../apps/android/play/screenshots/wear/de-DE/01-cluster.png" alt="Cluster-Liste auf der Uhr" width="160">
  <img src="../apps/android/play/screenshots/wear/de-DE/02-staging.png" alt="Fehler eines Clusters" width="160">
  <img src="../apps/android/play/screenshots/wear/de-DE/03-zifferblatt.png" alt="Anzeige auf dem Zifferblatt" width="160">
</p>

Stand: Handy-Seite und Uhr-App sind gebaut, die Uhr-App ist im geschlossenen Test. Geprüft ist sie nur am Emulator und ohne gekoppeltes
Handy; die Übertragung zwischen zwei Geräten, „Auf dem Handy zeigen“ und das Zifferblatt auf einer echten Uhr sind ungeprüft. Ohne Uhr-App ist
am Handy davon nichts zu sehen. Entwurf: [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

**Am Handy**

- **Seite „Uhr“** (Einstellungen): nur mit einer Uhr, auf der unsere Uhr-App ist, und außerhalb der Demo. Anfangs sind alle Cluster
  gewählt, auch später hinzugefügte; jeder lässt sich abwählen. Für Cluster ohne Mitteilungen kennt die Uhr nur den letzten Stand des Handys.
- **Mitteilungen:** Die Uhr zeigt die des Handys. Mit der Uhr-App kommt anfangs nur der Status (rot, gelb, „behoben“, „nicht erreichbar“)
  auf die Uhr; Sicherheitslücken, Zertifikate, Nodes und Support-Ende sind einzeln zuschaltbar. Ohne Uhr-App bleibt alles wie bisher.
- **Was die Uhr bekommt:** Name, Farbe mit Zeit, höchstens fünf kurze Fehler und, wo ein Mitteilungs-Schalter an ist, Relay-Adresse,
  Kennungen und einen abgeleiteten Leseschlüssel; nie `subscribe_key`, `detail_key`, Zertifikate oder Tokens. Der Leseschlüssel lässt sich nicht
  einzeln sperren ([relay.de.md](relay.de.md)).
- **Wann:** bei jedem Wechsel, solange die App läuft, sonst höchstens alle 5 min und beim Gang in den Hintergrund. Schläft die App, geht mit
  jeder Statusmitteilung zu einem gewählten Cluster ein Paket hinaus, auch unverändert: Die Uhr fragt dann selbst den Relay (höchstens einmal je
  Minute). Nennt der Relay dem Handy auf Nachfrage dieselbe Farbe wie die Mitteilung, steht sie schon im Paket, der Grund nur mit „Details mitsenden“.
- **Übertragung:** Data Layer der Play-Dienste, Handy → Uhr `/kp/state`, Uhr → Handy `/kp/ack` und `/kp/need`. Haben alle Uhren bestätigt, löscht die App
  das Paket dort. Ohne Play-Dienste oder Wear-Anbindung bleibt alles still.
- **Ablage:** `watch_link.bin`, verschlüsselt (Keystore `kp.watch`), mit dem zuletzt Gesendeten; ist die Uhr-App weg, verschwindet der Inhalt. Die
  Auswahl steht in SharedPreferences `kp.settings`.
- **Link** `kubepulse://cluster/<uuid>`: öffnet die Seite eines bekannten Clusters hinter der App-Sperre, sonst passiert nichts.

**Auf der Uhr** (Modul `apps/android/wear`, ab Wear OS 3)

- **Uhr-App:** Liste der gewählten Cluster mit Symbol, Farbe und Zahl der Fehler. Die Seite eines Clusters zeigt Farbe, Stand, höchstens fünf
  Fehler in Kurzform („+N weitere“ für den Rest), bei einem Plattform-Update den Fortschritt und den Knopf „Auf dem Handy zeigen“. Eingerichtet
  wird nur am Handy; ohne Paket vom Handy steht dort „Öffne Kube Pulse auf dem Handy“, und „Aktualisiere Kube Pulse auf dem Handy“, wenn ein
  Handy verbunden ist, aber keines eine Fassung der App hat, die mit der Uhr spricht. Die Uhr-App hat kein Firebase, zeigt keine eigenen
  Mitteilungen und braucht nur die Berechtigung `INTERNET`.
- **Farbe vom Relay:** Für Cluster mit Mitteilungen fragt die Uhr den Relay selbst (`GET /v1/clusters/{cluster_id}/state/{device_id}` mit dem
  Leseschlüssel), auch ohne Handy in der Nähe: solange die App offen ist, wenn das Zifferblatt neu lädt und nach jedem Paket des Handys (also auch nach jeder
  Statusmitteilung, bei geschlossener Uhr-App), höchstens einmal je Cluster und Minute; nach `401` 1 h Pause, nach `429` 10 min. Damit eine
  neue Farbe nicht in dieser Pause hängen bleibt, steht sie nach einer Mitteilung schon im Paket des Handys.
  Sonst zählt die letzte Ablesung des Handys. Es gelten die Regeln der Widgets: Ein Stand gilt eine Stunde, danach wird er grau.
- **Fehlertexte:** nur bei Rot oder Gelb, nur zu der Farbe, mit der das Handy sie schickte, und höchstens eine Stunde lang. Meldet der Relay
  danach Grün oder Blau, verschwinden sie. Sonst steht dort „Details am Handy“.
- **Zifferblatt** (Complication; kurzer Text, langer Text, kleines Bild, Symbol): Symbol des schlimmsten Zustands und die Zahl der Cluster
  mit Problem (rot oder gelb), sonst ein kurzes Wort („ok“, „Update“, „alt“, „offline“, „schläft“). Nie Namen. Farbig ist das Symbol nur,
  wo das Zifferblatt Farben zulässt; die vorinstallierten Zifferblätter im Emulator zeichnen es einfarbig. Ein Tipp öffnet die Uhr-App.
- **Zifferblatt lädt nicht sofort:** Das System fragt etwa alle 20 min neu, dazu bittet die App darum, wenn nach einem Paket oder einer
  Antwort des Relays etwas anderes zu sehen wäre. Hat das Zifferblatt noch nichts zu zeigen, fragt die Uhr höchstens einmal je Stunde das Handy.
  Wear OS begrenzt das; wie oft es wirklich lädt, zeigt erst eine echte Uhr. Ein alter Stand wird auch ohne Neuladen grau. Am schnellsten
  ist die Mitteilung.
- **Demo:** Läuft am Handy die Demo und ist die App dort im Vordergrund, zeigt die Uhr-App dieselben Beispiele mit dem Schild „Demo“ und
  fragt den Relay nicht. Im Hintergrund schickt das Handy wieder nur die eigenen Cluster. Das Zifferblatt zeigt nie Beispiele, dann steht
  dort nur das neutrale Symbol.
- **Dauerdisplay** (ab Wear OS 6; davor zeigt das System ein unscharfes Bild der App): Namen und Fehlertexte sind verborgen („•••“), Symbol,
  Farbe, Zahl und Stand bleiben; ein alter Stand wird auch dort grau. Relay und Handy fragt die App dort nicht.
- **Auf dem Handy zeigen:** Die Uhr schickt nur die lokale Kennung des Clusters als Link `kubepulse://cluster/<uuid>` an ein erreichbares
  Handy mit unserer App und wartet höchstens 15 s. Ist keins erreichbar, sagt der Knopf das.
- **Ablage auf der Uhr:** Datei `watch.bin`, verschlüsselt (Keystore `kp.watch`), mit dem letzten Paket des Handys (Namen, Farbe mit Zeit,
  Kurzfehler, Update-Fortschritt, Relay-Adresse, Kennungen, Leseschlüssel) und den letzten Antworten des Relays. Nicht im Backup und nicht in
  der Geräteübertragung. Unverschlüsselt liegt nur, was das Zifferblatt zuletzt bekam: Farbe, Zahl und Zeit, ohne Namen (SharedPreferences
  `face`). Nach einem Neustart ist die Ablage erst lesbar, wenn die Uhr entsperrt wurde („Uhr zuerst entsperren“).
- **Weg der Übertragung:** Die Data Layer nutzt Bluetooth. Besteht keine Bluetooth-Verbindung, läuft sie über Googles Server, laut Google
  Ende-zu-Ende verschlüsselt ([Data Layer](https://developer.android.com/training/wearables/data/overview)). Die Play-Dienste stellen nur
  zwischen Apps mit gleicher App-ID und Signatur zu. Sie halten eine Kopie des Pakets, bis alle Uhren mit unserer Uhr-App es bestätigt haben;
  dann löscht das Handy es dort. Bestätigung und Bitte der Uhr bleiben liegen, sie enthalten nur eine Kennung der Installation, einen Zähler
  bzw. eine Zufallszahl.
- **Löschen:** Ein abgewählter oder entfernter Cluster verschwindet von der Uhr mit dem nächsten Paket, also erst, wenn sie das Handy wieder
  erreicht. Deinstallieren der Uhr-App löscht ihre Daten.
- **Bauen und Versionen:** eigenes Bundle mit derselben App-ID und Signatur wie die Handy-App, Versionscodes ab 1000001
  ([README](../apps/android/README.de.md)). Store-Bilder und Upload: [`apps/android/play/`](../apps/android/play/README.de.md).

**Prüfliste für die erste echte Uhr** (geschlossener Test; bis dahin ist nichts davon an einem Gerät gesehen)

1. Erste Zustellung: Handy-App und Uhr-App beide geschlossen, dann am Handy einen Cluster einrichten oder die App öffnen. Kommen die Cluster auf der Uhr an?
2. Wear OS 6: kein Absturz beim Öffnen, im Dauerdisplay und wenn ein Paket bei geschlossener Uhr-App kommt.
3. Zifferblatt auf Uhren von zwei Herstellern: Element „Kube Pulse“ wählbar, Symbol und Zahl stimmen, farbig oder einfarbig, Tipp öffnet die App. Wie schnell folgt es einem Wechsel?
4. Eine Stunde Flugmodus an Uhr und Handy: App und Zifferblatt werden grau („Stand veraltet“ bzw. „alt“), kein altes Grün bleibt stehen.
5. Mitteilung bei schlafender Handy-App, einmal mit und einmal ohne „Details mitsenden“: Die Uhr zeigt die neue Farbe, die Fehler nur mit Details, sonst „Details am Handy“. Danach Grün kurz nach Rot: Farbe und Fehlertexte verschwinden.
6. „Auf dem Handy zeigen“ bei gesperrtem Handy und mit App-Sperre: Die Seite erscheint erst nach dem Entsperren; ohne erreichbares Handy sagt der Knopf das.
7. Cluster am Handy abwählen, entfernen und umbenennen: Die Uhr folgt, sobald sie das Handy erreicht.
8. Demo am Handy: Die Uhr-App zeigt die Beispiele mit „Demo“, das Zifferblatt nicht; nach dem Ende sind sie weg.
9. Uhr-App löschen und neu installieren: Die Cluster kommen von selbst wieder. Handy-App neu installieren: Die Uhr übernimmt den neuen Stand.
10. Zwei Uhren an einem Handy: Beide bekommen alles, auch wenn eine zeitweise aus ist.
11. Uhr neu starten und gesperrt lassen, in der Zeit eine Mitteilung auslösen: Nach dem Entsperren und Öffnen steht der neue Stand da („Uhr zuerst entsperren“ davor).
12. Eine Art auf der Seite „Uhr“ abwählen (z. B. Zertifikate): Die Mitteilung bleibt auf dem Handy und erscheint nicht auf der Uhr.
13. Handy ohne Play-Dienste (z. B. Huawei): Die Handy-App läuft normal, keine Seite „Uhr“, keine Fehlermeldung.
14. Akku der Uhr über einen Tag mit dem Element auf dem Zifferblatt, verglichen mit einem Tag ohne.

## Google Play

Store-Texte, Grafiken, Screenshots, Antworten „Datensicherheit“ und Hinweise für
die Prüfung liegen in [`apps/android/play/`](../apps/android/play/). Google prüft
ohne Cluster: die Demo ist der Weg dafür (`review_notes.txt`). Hochladen per Play
Developer API von Hand, nicht aus der CI.

## Bekannte Grenzen

- Kein Feedback (kommt später).
- Keine manuelle Eingabe: nur der Einrichtungs-Link bringt den Fingerabdruck der Server-CA sicher mit.
- Push braucht Internet (Relay und Google); ohne Internet läuft alles andere weiter.
- Telefone ohne StrongBox/TEE für P-256 werden nicht unterstützt.
