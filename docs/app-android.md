# Android-App kube-pulse

Die App zeigt auf dem Android-Telefon auf einen Blick, ob alle eingerichteten
Cluster grün sind. Sie ist rein lesendes Monitoring: Sie ändert nie etwas am
Cluster, und der Agent hat nur Leserechte (ADR-001). Code:
[`apps/android/`](../apps/android/), Entscheidung für native Apps:
[ADR-004](adr/004-native-apps.md). Sie folgt der iOS-App
([docs/app-ios.md](app-ios.md)) bei Ampel-Regeln, Einrichtungs-Link und
Sicherheitsmodell; hier stehen nur die Android-Eigenheiten.

English version below: [English](#english).

## Was die App zeigt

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
  ([docs/app-ios.md](app-ios.md#was-die-app-zeigt)): Deployments, StatefulSets und DaemonSets,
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
  und Betriebssysteme, wie unter iOS ([docs/app-ios.md](app-ios.md#was-die-app-zeigt)).
- **Sicherheitslücken** (im Detail): die CVEs im Kubernetes-Kern, die der Agent
  für die Versionen des Clusters gefunden hat, wie unter iOS
  ([docs/app-ios.md](app-ios.md#was-die-app-zeigt)): CVE-Nummer, Stufe,
  Komponente, betroffene Versionen, Fix, „Details“-Link (nur `https`), höchstens
  50 und „+N weitere“, darüber „Stand: …“ (älter als 24 h in Gelb), sonst ein
  Hinweis („Die CVE-Liste wird noch geladen“, „CVE-Prüfung braucht eingerichtete
  Mitteilungen“, „Agent kennt die CVE-Prüfung noch nicht“). In der Übersicht ein
  Schild mit Anzahl. Ändern die Ampel nie.
- **Zertifikate** (im Detail): die Ablaufdaten der Kern-Zertifikate, kürzeste Restlaufzeit zuerst,
  wie unter iOS ([docs/app-ios.md](app-ios.md#was-die-app-zeigt)): Art, Name, Subject,
  „läuft ab in 5 Tagen“ (Gelb ab 30, Rot ab 7 Tagen und bei abgelaufenen), „geprüft …“ und
  „zuletzt gelesen …“, dazu die Kubelet-Hinweise („Kubelet-Zertifikate nicht erreichbar –
  networkPolicy.nodeCIDRs setzen“, „N Kubelets nicht erreichbar“, „Kubelet-Prüfung im Chart
  ausgeschaltet“, siehe [deploy.md](deploy.md#ablaufende-kern-zertifikate)). In der Übersicht ein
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
  [docs/app-ios.md#ampel-regeln](app-ios.md#ampel-regeln). Die App beobachtet
  die Cluster nur im Vordergrund.
- **Plattform-Update (blau):** Werden die Nodes nacheinander neu gestartet oder ersetzt, ist der
  Cluster blau und zeigt den Stand („Update läuft · 3 von 14“), im Detail eine Karte mit Beginn und
  Balken. Blau steht anstelle von Grün oder Gelb, Rot geht immer vor. Ein älterer Agent meldet kein
  Update, dann bleibt die normale Ampel.

- **Support-Ende** (Schalter je Cluster, Standard an; stille Umstellung bei Clustern mit Mitteilungen): Mitteilung 60 und
  14 Tage bevor der Support der Kubernetes-Version endet und am Tag danach, nie bei Anbieter-Versionen (GKE, EKS,
  k3s …), nie „behoben“. Version und Datum nur mit „Details mitsenden“; die Tage rechnet das Telefon. Kennt der Relay die
  Art nicht, ist nur dieser Schalter gesperrt und wird täglich still neu versucht. Texte wie in
  [app-ios.md](app-ios.md).
- **Nodes kommen und gehen:** beitretende und gesperrte Nodes stehen grau mit „tritt bei“ bzw.
  „in Wartung“ im Detail, die Kopfzeile zählt „4/5 Nodes · 1 tritt bei · 1 in Wartung“; sie
  färben nicht rot, solange Anlaufzeit (Standard 10 min) bzw. Wartungsfrist (30 min) laufen
  (Regel: [app-ios.md](app-ios.md#ampel-regeln)). Ein Zustand 0 (älterer Agent) gilt als „nicht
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
Einstellungen): [app-ios.md](app-ios.md#bekannte-grenzen).

## Bauen und testen

Voraussetzungen: JDK 17, Android SDK mit Plattform 36 (`ANDROID_HOME` oder
`apps/android/local.properties` mit `sdk.dir=…`). Gradle kommt über den Wrapper.
Die App läuft ab Android 10 (API 29).

| Befehl (aus dem Repo-Wurzelverzeichnis) | Was es tut |
|---|---|
| `make -C apps/android test` | Unit-Tests: `:core:test` (reines Kotlin, gemeinsame Vektoren aus `testdata/`), `:shared:testDebugUnitTest` (Ablage) und `:app:testDebugUnitTest` (Robolectric) |
| `make -C apps/android check` | Alles, was die CI prüft: Tests, Lint, Berechtigungs-Prüfung des Manifests, Debug-APK, Release-Bundle |
| `make -C apps/android bundle` | Release-Bundle `apps/android/app/build/outputs/bundle/release/app-release.aab` |

**Instrumentierte Tests** (Emulator oder Gerät, nicht in der CI): Keystore-Schlüssel,
TLS 1.3 mit Client-Zertifikat, gRPC, verschlüsselte Ablage.

```sh
cd apps/android
ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest
```

`PushProbeTest` läuft nur mit eigenen Argumenten gegen einen lokalen Relay
(siehe [apps/android/README.md](../apps/android/README.md)); `R8SmokeTest` prüft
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

Wie iOS: Einrichtungs-Link `kubepulse://add?…` öffnen, QR-Code in der App
scannen („QR-Code scannen“ nutzt den Code-Scanner der Google-Play-Dienste, ohne
Kamera-Berechtigung) oder den Link einfügen. Die App zeigt alle Werte und den
SHA-256-Fingerabdruck der Server-CA; erst „Weiter zur Anmeldung“ nimmt Kontakt
auf. Anmeldung im Browser (Custom Tab, PKCE, `prompt=login`), danach registriert
sich das Telefon mit eigenem Zertifikat. Die App fordert die Scopes `openid profile
offline_access` an; `profile` liefert den Namen für „Angemeldet als“ (wie iOS;
der Client muss alle drei erlauben, siehe [app-ios.md](app-ios.md) unter „Scopes“). Link erzeugen und Warnungen:
[docs/app-ios.md#cluster-hinzufügen-einrichtungs-link](app-ios.md#cluster-hinzufügen-einrichtungs-link).

Per Einladung (Link v3 von `kubepulse invite`) wie iOS: Bestätigung „Zugang als <Person>
(Einladung)“ ohne Netzverkehr, dann „Einladung einlösen“ (Server prüfen, einlösen), kein
Anmeldefenster und kein Token. Das Gerät verlängert sein Zertifikat selbst im Vordergrund,
sobald weniger als 20 Tage übrig sind. Schlüssel je Cluster in zwei Keystore-Fächern
(`kp.invite.<id>.a|b`); welcher gilt, steht im gespeicherten Ketten-Datensatz, der Wechsel ist
ein Schreibvorgang. Prüfschritte auf dem Gerät: [docs/app-ios.md#prüfliste-testflight-einladung](app-ios.md#prüfliste-testflight-einladung)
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

## Sicherheitsmodell

Gleich streng wie iOS ([docs/app-ios.md#sicherheitsmodell](app-ios.md#sicherheitsmodell)):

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
[Verlauf der iOS-App](app-ios.md#verlauf). Beide Apps prüfen das Zusammenführen gegen dieselben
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
- Relay: [docs/relay.md](relay.md). Datenschutz:
  [Webseite, Abschnitt Benachrichtigungen](https://kube-pulse.app/datenschutz/#push).

## Widgets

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

Stand: Handy-Seite und Uhr-App sind gebaut, die Uhr-App ist noch nicht veröffentlicht. Geprüft ist sie nur am Emulator und ohne gekoppeltes
Handy; die Übertragung zwischen zwei Geräten, „Auf dem Handy zeigen“ und das Zifferblatt auf einer echten Uhr sind ungeprüft. Ohne Uhr-App ist
am Handy davon nichts zu sehen. Entwurf: [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

**Am Handy**

- **Seite „Uhr“** (Einstellungen): nur mit einer Uhr, auf der unsere Uhr-App ist, und außerhalb der Demo. Anfangs sind alle Cluster
  gewählt, auch später hinzugefügte; jeder lässt sich abwählen. Für Cluster ohne Mitteilungen kennt die Uhr nur den letzten Stand des Handys.
- **Mitteilungen:** Die Uhr zeigt die des Handys. Mit der Uhr-App kommt anfangs nur der Status (rot, gelb, „behoben“, „nicht erreichbar“)
  auf die Uhr; Sicherheitslücken, Zertifikate, Nodes und Support-Ende sind einzeln zuschaltbar. Ohne Uhr-App bleibt alles wie bisher.
- **Was die Uhr bekommt:** Name, Farbe mit Zeit, höchstens fünf kurze Fehler und, wo ein Mitteilungs-Schalter an ist, Relay-Adresse,
  Kennungen und einen abgeleiteten Leseschlüssel; nie `subscribe_key`, `detail_key`, Zertifikate oder Tokens. Der Leseschlüssel lässt sich nicht
  einzeln sperren ([relay.md](relay.md)).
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
  ([README](../apps/android/README.md)). Store-Bilder und Upload: [`apps/android/play/`](../apps/android/play/README.md).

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

---

## English

The app shows on an Android phone at a glance whether all configured clusters are
green. It is read-only monitoring: it never changes anything in a cluster, and the
agent only has read access (ADR-001). Code: [`apps/android/`](../apps/android/).
Traffic-light rules, setup link and security model follow the iOS app
([docs/app-ios.md](app-ios.md#english)); this page covers what is specific to Android.

### What the app shows

Overview with the worst state across all clusters and one row per cluster; detail
with nodes and pods: nodes that are not ready, node notices ("memory pressure",
"disk pressure", "PID pressure", "cordoned"; several on one node are joined with
a comma; they never change the light) and
problem pods grouped by namespace ("crashing" with reason, exit code and restarts,
"stuck" with a plain-language reason and the clock time – "since 12:31 PM", with
the date on another day: "since Dec 12, 12:31 PM", and with the year in another
year: "since Dec 12, 2025, 12:31 PM", in the device's time zone and
12/24-hour format; a time in the future (agent clock ahead) is shown like any
other; without a reason just "stuck"; tapping a row shows container
and image, for crashing pods also the time of the last crash, and expanded rows
stay expanded when the device is rotated; when both kinds
occur, the reason line and the overview name both: "25 pods crashing, 2 pods
stuck", and the header tile shows the sum "with problems"; if an agent sends a
list but a smaller number, the app counts the listed pods; a node notice of a kind
the app does not know is neither shown nor counted; agents that do not send these details yet
show name and restarts only);
stuck rollouts, worded as on iOS (only when one is stuck: Deployments, StatefulSets and
DaemonSets whose rollout does not finish, longest stuck first, at most 20 plus "+N more", with
name, kind, reason, namespace and since when – "Rollout of web is stuck: new pods do not become
ready (0 of 3)", "… new pods crash (4 restarts)" or "… progress deadline exceeded"; a crashing
pod of a stuck rollout carries "part of rollout web"; yellow names them in the header and the
overview, "Yellow · 1 rollout stuck", while the "with problems" tile counts pods only; agents
without these fields or without read access to `apps` show no section);
resource usage: three gauges for the whole cluster (CPU, RAM, pods) above the
problem lists – the big number is the usage in percent of capacity ("used") with
"requested N%" below, for pods the slots in use ("212 / 550"); without a metrics
server the gauge shows the requested share with "requested" and "no metrics";
green below 80%, yellow from 80%, red from 90%, the number is always shown, "–"
without capacity – and below the problem lists "Usage per node" with a CPU and a
RAM bar per node (at most 20 nodes, most loaded first, e.g. "The 20 most loaded of
37 nodes" if there are more); TalkBack reads each gauge and each node row as one
announcement; usage never changes the light, and agents that do not send it yet
show no such section; at large font sizes the number in a gauge grows only as far
as it fits inside the arc;
everything the agent sends is untrusted: names, reasons, images and the agent
version are cleaned (control and format characters, lone surrogates, private-use
and unassigned code points become a space, whitespace is collapsed, lengths are
capped) and an empty name is shown as "–"; counts are accepted between 0 and
1,000,000; times before 1970-01-01T00:00:01Z or after the year 9999 count as
unknown and the row shows no "since …";
settings with app lock, per-cluster page (name with a pencil to
rename and "Restore original name", access, certificate expiry, agent version with a hint when the agent is older than
the app, nodes, notifications, sleep times, remove), defaults for new clusters,
demo and about links. A "Cluster" section in the detail with the Kubernetes version, "New patch" and "Supported until …", node
versions and operating systems, as on iOS. Vulnerabilities in the detail as on iOS (CVE number, level,
component, affected versions, fix, `https`-only "Details" link, at most 50 plus "+N
more", "As of …" in yellow when older than 24 h, otherwise a hint such as "The CVE
list is still loading"), a shield with the count in the overview; the cluster's core
certificates in the detail as on iOS (kind, name, subject, "expires in 5 days", yellow from 30 and
red from 7 days, kubelet hints such as "Kubelet certificates not reachable – set
networkPolicy.nodeCIDRs"), an icon with a count in the overview; per cluster a certificate
threshold ("Off", "All stages (30 days and less)", "Only 7 days and less", sent as `notice_min`
`{"cert":"d30"}` or `{"cert":"d7"}`); neither changes
the light. Notifications per cluster: red, yellow, green again, unreachable,
vulnerabilities (off / medium and up / high and up / critical only), certificates, disappeared nodes, end of support, include
details. Demo without a cluster: "Try the demo" on the welcome screen, three sample
clusters that change about every 75 s, a "Demo · made-up data" banner with "Exit";
the demo connects to nothing. Phone portrait and landscape and tablets: with little height
the light is small next to the headline, on wide screens the overview, detail and history sit in
a centred column (at most 640 dp, `ui/Layout.kt`, as on iOS). German and English, light and dark. Not yet on
Android: feedback.

**Platform update (blue):** while the nodes are restarted or replaced one after the other, the
cluster is blue and shows the progress ("Updating · 3 of 14"), in the detail a card with the start
time and a bar. Blue takes the place of green or yellow, red always wins. An older agent reports no
update, so the normal light stays.

**End of support** (switch per cluster, default on; silent migration for clusters with notifications): notifies 60 and
14 days before support for the Kubernetes version ends, and the day after; never for provider versions (GKE, EKS,
k3s …), never "resolved". Version and date only with "include details"; the phone counts the days. If the relay lacks the
kind, only this switch is locked and retried silently once a day.

**Nodes come and go:** joining and cordoned nodes show grey as "joining" or "in maintenance" in
the detail, the header counts "4/5 nodes · 1 joining · 1 in maintenance"; they do not turn red
while the join grace (default 10 min) or the maintenance grace (30 min) runs (rule:
[app-ios.md](app-ios.md#english)). A state of 0 (older agent) counts as "not ready". Per cluster
the **Disappeared nodes** switch (off / on, default on; silent migration for existing clusters; if
the relay lacks the kind, fallback end of support, node, certificate, CVE, with a daily retry). The notification
names the node only with "include details" and is never a "resolved". In the cluster settings
the **Nodes** section sets the join grace (2 to 60 min, step 1) and the maintenance grace (5 to
240 min, step 5) through `GetClusterSettings`/`SetClusterSettings`: changeable only with an
OIDC sign-in, invitation devices see them locked; without push they hold only until the agent
restarts. At most 10 changes per minute and replica. Node events ("vanished", "removed",
"joined") are in the [history](#history). Further limits of this feature
(agent restart, single replica, simultaneous settings fetch): see
[app-ios.md](app-ios.md#english).

### Build and test

JDK 17 and the Android SDK with platform 36. From the repository root:
`make -C apps/android test` (unit tests: `:core:test`, `:shared:testDebugUnitTest`, `:app:testDebugUnitTest`),
`make -C apps/android check` (everything CI runs: tests, lint, manifest permission
check, debug APK, release bundle), `make -C apps/android bundle` (release bundle).
Instrumented tests on an emulator or device (not in CI):
`ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest` in
`apps/android`.

`google-services.json` is never in the repository: the build reads it from
`$KP_GOOGLE_SERVICES_JSON` or `~/.config/kube-puls/google-services.json`. Without it
(CI) the app builds without push.

Release signing: Play App Signing holds the app key; locally there is only the
upload key at `~/.config/kube-puls/upload-keystore.p12` (PKCS12, RSA 4096, alias
`upload`; override with `KP_UPLOAD_KEYSTORE`), its password only in the macOS
keychain (service `kube-puls-upload-key`, account `upload`):

```sh
export KP_UPLOAD_KEY_PASSWORD="$(security find-generic-password -s kube-puls-upload-key -a upload -w)"
make -C apps/android bundle
```

Without `KP_UPLOAD_KEY_PASSWORD` the bundle stays unsigned (CI). If the password or
`KP_UPLOAD_KEYSTORE` is set but the keystore is missing, the build fails instead of
silently producing an unsigned bundle.

### Install

Closed test on Google Play: join the Google group
[kube-puls-tester](https://groups.google.com/g/kube-puls-tester) and install via the
invite link. Development: `adb install -r apps/android/app/build/outputs/apk/debug/app-debug.apk`.

### Add a cluster by invitation

Open the v3 link from `kubepulse invite` or scan its QR code: the app shows "Access as
<person> (invitation)" without any network traffic, then "Redeem invitation" checks the server
and redeems the one-time code; there is no sign-in window and no token. The cluster settings
show "By invitation as <person>", the device id (first 8 characters, as in `kubepulse invite
list`) and the certificate expiry (OIDC clusters show the certificate serial instead). The
certificate renews itself while the app is open; a device not opened for 30 days needs a new
invitation. "Access revoked – new invitation needed" means the admin removed the device;
"No connection" (detail view: "The agent cannot be reached right now. The app keeps trying while
it is open.") is not a revocation, the app keeps trying. Messages (same strings as iOS):

| Message | Meaning |
|---|---|
| "This invitation is not valid: it is unknown, expired or has already been used." | wrong link, too late or already redeemed: get a new invitation |
| "This invitation is no longer valid. It was probably used up by the interrupted attempt just now. Ask your admin for a new invitation." | the connection broke while redeeming |
| "The invitation is fine, but your access has not been granted yet. Ask your admin to grant it, then try the same link again." | no rights granted yet |
| "The agent cannot be reached or cannot check the invitation right now. Try again in a moment." | agent or Kubernetes API unreachable; no revocation |
| "Access revoked – new invitation needed" | the admin removed the device |
| "This agent cannot redeem invitations (too old or invitations switched off). Ask your admin for help." | agent before v0.5.0 or without `invite.enabled` |
| "Too many attempts. Wait a few minutes, then try again." | rate limit |

Operator side: [deploy.md](deploy.md#einladungen-anmeldung-ohne-oidc).

### Security model

As strict as iOS: one P-256 key per identity provider in the Android Keystore
(StrongBox if present, otherwise TEE; never exportable, never a software key), used
for DPoP, the CSR and the mTLS client certificate; gRPC over TLS 1.3 trusting only
the setup link's server CA; an explicit network security config without cleartext and
with system trust anchors only for everything else (the pinned server CA path is unaffected); cluster list, tokens, chains and push keys in a file
encrypted with a Keystore AES-GCM key in the no-backup directory, backups disabled;
app lock with biometrics or the screen lock; only the `INTERNET` and
`POST_NOTIFICATIONS` permissions plus the normal ones from biometrics and FCM,
checked against an allow-list at build time; logs only in debug builds, never
tokens, keys or cluster names.

### History

Same as on iOS: the same entries, rules and limits, described in the
[iOS app's history](app-ios.md#history). Both apps test merging against the same cases in
[`testdata/eventlog/`](../testdata/eventlog/).

- **Content:** agent colour changes with reasons, node events (vanished, removed by the
  autoscaler or after maintenance, removed, joined), app events (cluster added/removed, device
  enrolled/renewed, login required, not authorized, connection lost/restored) and the markers
  "agent history since", "gap" and "truncated".
- **Where:** the "History" button in the overview (all clusters, by day, newest
  first); in a cluster's detail the last 5 entries plus "Show all". TalkBack
  reads each row as one item.
- **Fetching:** `ListEvents` with node events, at most once per minute and only in the
  foreground. The first fetch after each opening fetches everything, later ones only from the
  newest stored change (2 min overlap). Pull to refresh fetches everything. Errors stay silent.
  Invitation devices ask without a token.
- **Storage:** only on this phone, encrypted with a Keystore key (`files/event_log.bin`),
  excluded from backup and device transfer. Per cluster at most 200 colour changes, 100 app
  events and 100 node entries, 7 days. If the file is corrupt or the key is gone, the history
  starts empty; if the Keystore is only unavailable for a moment, the file is left untouched. "Reset storage" also clears the history
  (like a fresh install).
- **Removing:** the cluster's history is deleted except "Cluster removed"
  (no name, 7 days). Anything left behind is cleaned up at the next start or opening.
- **Demo:** shows its own sample history and leaves the real one untouched.

### Push

- **Unreachable and sleep times:** the switch "Unreachable" (on by default) covers the relay's
  notifications `unreachable`, `not_awake` and `reachable` (no details). While a switch is on for
  a cluster the app reads that cluster's state from the relay (sleep schedule, last report,
  sign-off): at most once a minute in the foreground, at once when the connection is lost and
  when the cluster page opens. It keeps the last answer. A cluster without a connection then
  shows "sleeps until Mon 07:00", "signed off since 14:32", "unreachable since 14:32" or "should
  be awake since 07:00" instead of "No connection"; a sleeping cluster has a calm colour of its
  own, sorts behind the green ones and does not count towards the big light. Sleep times
  (templates "Never", "Evenings and weekends", "Weekends only", "Custom") sit on the cluster
  page below the notifications, apply to all devices and are saved with the phone's time zone.
  The calculation lives in `SleepSchedule` (`:core`) and is checked against relay and iOS through
  `testdata/push/vectors.json`. An older relay that rejects the new subscription field gets the
  subscription without it; switch and sleep times are then missing for that cluster. After the
  update every cluster with a switch on subscribes once more, now with "Unreachable".
Delivery via Firebase Cloud Messaging (messaging only, analytics and advertising
ID off). Push only after the user confirms it: on the add screen with the switch
"Notify me when the cluster turns red" (preset from the default; on = the whole
default set, or the factory default if that is all off) plus "Continue to sign-in", or later with a switch on the cluster's
page. Only then does the app ask for the permission (Android 13+), fetch the FCM
token and register with the relay; with the switch off there is no push, no FCM and
no relay call. If `GetPushConfig` fails while adding, the choice is stored and
retried on the next foreground or cluster-page open. The
cluster's agent must have push enabled; the app fetches the relay address, cluster
ID and keys with `GetPushConfig` and registers the phone with the relay
(`platform: "android"`). The relay sends data-only messages (`cid`, `st`, optional
`d`; for notices, `st = notice_new|notice_resolved`, also `k` = kind, `n` = count as a
string, `lvl` = highest level, `d` only for a single finding) with collapse key `<cid>`,
or `<cid>-<kind>` for notices; the phone shows notices under the tag `<cid>-<kind>` too,
so they never replace a status notification. The vulnerability level ("High and up" by default, for
new clusters and, once and quietly, for existing ones with a switch on)
goes to the relay as `notice_min`: one notification for a new CVE at or above it and one
when it is fixed, with CVE number, component and fix version if "Include details" is on,
otherwise count and highest level; an older relay without notices locks the picker. The
phone fills in the cluster name and decrypts the details, so neither
Google nor the relay sees names or plain text. The details list the reasons, stuck rollouts
last, then the names (on yellow rollouts first, on red nodes and pods first, rollouts
last): "1 pod crash-looping, 1 rollout stuck: shop/web,
shop/web-7d4f9-x2k8p", as on iOS; stuck rollouts trigger no notification of their own, they
come with the yellow one. Notices for removed clusters or
switches that are off are dropped on the phone. Default for new clusters (changeable): red, unreachable,
vulnerabilities high and up, certificates (all stages), disappeared nodes and end of support on; yellow, green again and details off.
Turning all switches off or removing the cluster unregisters the phone; removing
also clears the cluster's notification.

### Widgets

- **Content:** the light of the chosen clusters (set per widget; none chosen means all), worst first, with the time of
  the state. Two widgets: "Cluster status" (list, resizable) and "Traffic light without names".
- **Source:** the newer of what the app last saw itself and the relay's colour. A status notification makes the widgets
  ask the relay at once. They ask it only for clusters with a notification switch on.
- **Age:** Android reloads widgets every 30 min. A state is valid for one hour after the cluster's last report, then it
  turns grey, at most 10 min late. If a cluster fails without a notification arriving, its widget can show the old colour
  for up to 70 min.
- **Platform update:** blue, even while the app is closed: the relay's state says `updating`, green and yellow then show
  as blue, red stays red. If the agent or the relay does not send the field (older version), blue shows only if the app
  saw it itself.
- **Privacy:** "Cluster status" names clusters and is excluded from the lock screen (`not_keyguard`, Android 16 and
  later); only the widget without names is available there. Tapping opens the cluster page behind the app lock.
- **Storage:** colours, times, sleep times and the selection in SharedPreferences `kp.widgets`, names and keys only in the
  encrypted store. The demo never writes to the widgets.

### Watch (Wear OS)

Status: the phone side and the watch app are built, the watch app is not published yet. It has only been checked on the emulator and
without a paired phone; the transfer between two devices, "Show on phone" and the watch face on a real watch are unverified. Without the
watch app nothing of this is visible on the phone. Design: [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

**On the phone**

- **"Watch" page** (settings): only with a watch that has our watch app, and outside the demo. All clusters are selected at first,
  including ones added later; each can be deselected. For clusters without notifications the watch only knows the phone's last status.
- **Notifications:** the watch shows those of the phone. With the watch app, only status (red, yellow, resolved, unreachable) reaches the
  watch at first; vulnerabilities, certificates, nodes and end of support can be added. Without the watch app nothing changes.
- **What the watch gets:** name, colour with time, at most five short faults and, where a notification switch is on, relay address, identifiers and
  a derived read key; never `subscribe_key`, `detail_key`, certificates or tokens. The read key cannot be revoked on its own ([relay.md](relay.md)).
- **When:** on every change while the app runs, otherwise at most every 5 min and when it goes to the background. While the app sleeps, every
  status notification for a selected cluster sends one packet, even unchanged: the watch then asks the relay itself (at most once a minute). If the relay,
  when asked by the phone, names the same colour as the notification, the packet already carries it; the reason only with "Include details".
- **Transfer:** Data Layer of Play services, phone to watch `/kp/state`, watch to phone `/kp/ack` and `/kp/need`. Once every watch has
  confirmed, the app deletes the packet there. Without Play services or Wear support everything stays silent.
- **Storage:** `watch_link.bin`, encrypted (keystore `kp.watch`), with what was last sent; it is emptied when the watch app is gone. The
  selection is in SharedPreferences `kp.settings`.
- **Link** `kubepulse://cluster/<uuid>`: opens the page of a known cluster behind the app lock, otherwise nothing happens.

**On the watch** (module `apps/android/wear`, Wear OS 3 and later)

- **Watch app:** a list of the selected clusters with symbol, colour and number of faults. A cluster's page shows colour, time of the status,
  at most five short faults ("+N more" for the rest), the progress during a platform update and the button "Show on phone". Setup happens on
  the phone only; without a packet from the phone it says "Open Kube Pulse on your phone", and "Update Kube Pulse on your phone" when a phone is
  connected but none has a version of the app that talks to the watch. The watch app has no Firebase, shows no
  notifications of its own and needs only the `INTERNET` permission.
- **Colour from the relay:** for clusters with notifications the watch asks the relay itself (`GET /v1/clusters/{cluster_id}/state/{device_id}`
  with the read key), also without the phone nearby: while the app is open, when the watch face reloads and after every packet from the phone (so also after every
  status notification, with the watch app closed), at most once per cluster and minute; 1 h pause after a `401`, 10 min after a `429`. So that
  a new colour does not get stuck in that pause, the phone's packet already carries it after a notification. Otherwise the phone's last reading counts. The widget rules apply: a status is valid for one hour, then it turns grey.
- **Fault texts:** only for red or yellow, only for the colour the phone sent them with, and for one hour at most. If the relay reports
  green or blue after that, they disappear. Otherwise it says "Details on your phone".
- **Watch face** (complication; short text, long text, small image, icon): the symbol of the worst state and the number of clusters with a
  problem (red or yellow), otherwise a short word ("ok", "Update", "old", "offline", "asleep"). Never names. The symbol is only coloured
  where the watch face allows colours; the preinstalled watch faces in the emulator draw it in one colour. A tap opens the watch app.
- **The watch face does not update instantly:** the system asks again about every 20 min, and the app asks for a reload when something else
  would be shown after a packet or an answer from the relay. While the watch face has nothing to show yet, the watch asks the phone at most
  once an hour. Wear OS limits this; how often it really reloads only a real watch can show. An old status turns grey even without a
  reload. The notification is the fastest way.
- **Demo:** while the demo runs on the phone and the app is in the foreground there, the watch app shows the same examples with the badge
  "Demo" and does not ask the relay. In the background the phone sends only the user's own clusters again. The watch face never shows
  examples; it then shows only the neutral symbol.
- **Always-on display** (Wear OS 6 and later; before that the system shows a blurred picture of the app): names and fault texts are hidden
  ("•••"), symbol, colour, number and time of the status stay; an old status turns grey there too. The app does not ask relay or phone there.
- **Show on phone:** the watch only sends the cluster's local ID as the link `kubepulse://cluster/<uuid>` to a reachable phone that has our
  app and waits 15 s at most. If none is reachable, the button says so.
- **Storage on the watch:** the file `watch.bin`, encrypted (keystore `kp.watch`), with the phone's last packet (names, colour with time,
  short faults, update progress, relay address, identifiers, read key) and the relay's last answers. Not in backups and not in device
  transfers. Only what the watch face last got is stored unencrypted: colour, number and time, without names (SharedPreferences `face`).
  After a restart the store is readable only once the watch has been unlocked ("Unlock your watch first").
- **Transfer path:** the Data Layer uses Bluetooth. Without a Bluetooth connection it goes through Google's servers, end-to-end encrypted
  according to Google ([Data Layer](https://developer.android.com/training/wearables/data/overview)). Play services only deliver
  between apps with the same app ID and signature. They keep a copy of the packet until every watch with our watch app has confirmed it;
  then the phone deletes it there. The watch's confirmation and request stay; they only contain an ID of the installation, a counter
  or a random number.
- **Deletion:** a deselected or removed cluster disappears from the watch with the next packet, that is only once it reaches the phone
  again. Uninstalling the watch app deletes its data.
- **Build and versions:** its own bundle with the same app ID and signature as the phone app, version codes from 1000001
  ([README](../apps/android/README.md)). Store pictures and upload: [`apps/android/play/`](../apps/android/play/README.md).

**Checklist for the first real watch** (closed test; until then none of this has been seen on a device)

1. First delivery: phone app and watch app both closed, then set up a cluster on the phone or open the app. Do the clusters arrive on the watch?
2. Wear OS 6: no crash when opening, in the always-on display and when a packet arrives while the watch app is closed.
3. Watch face on watches from two manufacturers: the complication "Kube Pulse" can be chosen, symbol and number are right, coloured or in one colour, a tap opens the app. How fast does it follow a change?
4. One hour of flight mode on watch and phone: app and watch face turn grey ("Out of date" or "old"), no old green stays.
5. A notification while the phone app sleeps, once with and once without "Include details": the watch shows the new colour, the faults only with details, otherwise "Details on your phone". Then green shortly after red: colour and fault texts disappear.
6. "Show on phone" with the phone locked and with the app lock: the page appears only after unlocking; without a reachable phone the button says so.
7. Deselect, remove and rename a cluster on the phone: the watch follows as soon as it reaches the phone.
8. Demo on the phone: the watch app shows the examples with "Demo", the watch face does not; after the demo they are gone.
9. Delete and reinstall the watch app: the clusters come back by themselves. Reinstall the phone app: the watch takes over the new state.
10. Two watches on one phone: both get everything, even if one is off for a while.
11. Restart the watch and leave it locked, trigger a notification meanwhile: after unlocking and opening, the new state is there ("Unlock your watch first" before that).
12. Deselect one kind on the "Watch" page (for example certificates): the notification stays on the phone and does not appear on the watch.
13. A phone without Play services (for example Huawei): the phone app works normally, no "Watch" page, no error message.
14. The watch's battery over a day with the complication on the watch face, compared with a day without.

### Google Play

Listing texts, graphics, screenshots, Data safety answers and reviewer notes live in
[`apps/android/play/`](../apps/android/play/). Reviewers use the demo mode.

### Known limits

No feedback yet; no manual entry; push needs internet; phones without
StrongBox/TEE support for P-256 are not supported.
