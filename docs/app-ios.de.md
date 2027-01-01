# iOS-App

[English](app-ios.md) · **Deutsch**

Die App zeigt auf iPhone und iPad auf einen Blick, ob alle eingerichteten Cluster grün
sind. Sie ist rein lesendes Monitoring: Sie ändert nie etwas am Cluster, und der
Agent hat nur Leserechte (ADR-001; einzige Ausnahme mit Einladungen: sein Recht auf den
Status der Einladungen, [ADR-005](adr/005-invitation-enrollment.de.md)). Code: [`apps/ios/`](../apps/ios/),
Entscheidung für native Apps: [ADR-004](adr/004-native-apps.de.md).

## Was die App zeigt

<p align="center">
  <img src="../apps/ios/AppStore/screenshots/de-DE/01-overview.png" alt="Übersicht" width="200">
  <img src="../apps/ios/AppStore/screenshots/de-DE/02-detail.png" alt="Cluster-Detail" width="200">
  <img src="../apps/ios/AppStore/screenshots/de-DE/04-all-green.png" alt="Alle Cluster grün" width="200">
</p>

- **Übersicht:** ein großer Kreis mit dem schlimmsten Zustand über alle Cluster,
  darunter je Cluster eine Zeile (Farbe, Kurztext, Alter des letzten Pulses),
  schlimmste zuerst. Tippen öffnet das Detail.
- **Detail:** Zahlen (Nodes bereit, Pods), Liste der nicht bereiten Nodes,
  Hinweise zu Nodes (Speicher knapp, Platte knapp, Prozesse knapp, gesperrt –
  ändern die Farbe nie) und die Pods mit Problemen nach Namespace (meiste
  Probleme zuerst; je Art höchstens 20, der Rest als „+N weitere“), letzter
  Puls, angemeldet als, Gerät gültig bis. Je Pod: Name, „stürzt ab“ oder
  „hängt“, darunter Grund, Exit-Code und Neustarts (z. B. „OOMKilled · Exit 137
  · 4 Neustarts“) bzw. warum er nicht startet und seit wann (z. B. „Image nicht
  ladbar · seit 12:24“). Antippen zeigt, was der Agent darüber hinaus sendet:
  Container, „seit …“ und Image (der Betreiber kann Images ausblenden).
  Agenten ohne diese Felder: nur Neustarts und Zeit, keine hängenden Pods,
  keine Hinweise.
- **Rollouts** (im Detail, nur wenn einer hängt): Deployments, StatefulSets und DaemonSets, deren
  Rollout nicht fertig wird, am längsten hängende zuerst (höchstens 20, der Rest als „+N
  weitere“). Je Eintrag Name, Art und Grund, darunter Namespace und seit wann: „Rollout von web
  hängt: neue Pods werden nicht bereit (0 von 3)“, „… neue Pods crashen (4 Neustarts)“ oder
  „… Frist überschritten“; unbekannte Gründe künftiger Agents als „Rollout von web hängt“. Ein
  crashender Pod eines hängenden Rollouts trägt in der Pod-Liste „gehört zu Rollout web“. In der
  Kopfzeile des Details und in der Übersicht nennt Gelb die Rollouts mit („Gelb · 1 Rollout
  hängt“, „2 Pods crashen, 1 Rollout hängt“); in der Pod-Kachel zählen sie nicht. Agenten ohne
  diese Felder oder ohne das Leserecht auf `apps` (älteres Chart): kein Abschnitt.
- **Cluster** (im Detail, vor den Sicherheitslücken): Kubernetes-Version, Versionen der Nodes und Betriebssysteme mit
  Anzahl (höchstens 5 Zeilen, dann „+N weitere“). Mit eingerichteten Mitteilungen dazu „Neuer Patch: …“ oder
  „Aktueller Patch“ und „Support bis …“ (gelb ab 60 Tagen vorher, danach rot „Support endete am …“), nach dem
  [Kalender des Kubernetes-Projekts](relay.de.md#kubernetes-versionen). Bei Versionen eines Anbieters (GKE, EKS, k3s) ohne
  Patch-Hinweis und ohne Warnfarbe, denn dort gelten eigene Fristen. Ist die Liste älter als 14 Tage, entfällt „Aktueller Patch“.
  Ändert die Ampel nie. Ältere Agenten: Der Abschnitt fehlt.
- **Sicherheitslücken** (im Detail, unter den Problemlisten): die CVEs im Kubernetes-Kern, die
  der Agent für die Versionen des Clusters gefunden hat (API-Server, Kubelets), mit CVE-Nummer,
  Stufe (niedrig bis kritisch), Komponente, betroffenen Versionen („1.36.2 · 3 Nodes“), Fix
  („behoben in 1.36.3“ oder „noch kein Fix“) und einem „Details“-Link (nur `https`, öffnet den
  Browser); höchstens 50, der Rest als „+N weitere“. Darüber „Stand: …“ (Alter der Liste des
  Relays, älter als 24 h in Gelb). Statt der Liste steht da, wenn nötig: „Keine bekannten
  Sicherheitslücken“, „Die CVE-Liste wird noch geladen“, „CVE-Prüfung braucht eingerichtete
  Mitteilungen“ (Push am Agenten aus) oder „Agent kennt die CVE-Prüfung noch nicht“. Bei
  Managed-Clustern (Anbieterkennung in der Version, etwa gke, eks, k3s) der Hinweis, das Bulletin des
  Anbieters zu prüfen. In der Übersicht zeigt ein Schild mit Anzahl offene Funde. Die
  Sicherheitslücken ändern die Ampel nie.
- **Zertifikate** (im Detail): die Ablaufdaten der Kern-Zertifikate des Clusters, kürzeste
  Restlaufzeit zuerst, auch wenn alles in Ordnung ist: Cluster-CA, API-Server (je Adresse),
  Client- und Front-Proxy-CA, CA-Bündel der Webhooks und APIServices, Serving-Zertifikate der
  Kubelets. Je Eintrag Art, Name, Subject und „läuft ab in 5 Tagen“; Gelb ab 30 Tagen, Rot ab
  7 Tagen und bei abgelaufenen. Darüber „geprüft vor 2 h“; war ein Fundort zuletzt nicht
  erreichbar, steht „zuletzt gelesen …“ (der Agent behält den letzten Stand bis zu 24 Stunden).
  Ein Zertifikat, das an mehreren Orten liegt, erscheint einmal („+N weitere Fundorte“). Hinweise
  unter der Liste: „Kubelet: nur Serving-Zertifikat sichtbar“ (das Client-Zertifikat des Kubelets
  ist von außen nicht lesbar), „Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs
  setzen“, „N Kubelets nicht erreichbar“ und „Kubelet-Prüfung im Chart ausgeschaltet“ (siehe
  [deploy.de.md](deploy.de.md#ablaufende-kern-zertifikate)). Die Kachel in der Übersicht zeigt ein
  Symbol mit Anzahl, sobald mindestens ein Zertifikat in 30 Tagen oder früher abläuft. Ohne
  Zertifikats-Feld im Puls (älterer Agent) gibt es keinen Abschnitt. Zertifikate ändern die
  Ampel nie.
- **Dem Agenten wird nicht blind getraut.** Alles, was er sendet, wird vor der
  Anzeige gesäubert (`EventLog.clean`): Steuerzeichen (auch Zeilenumbruch und
  Tabulator), Formatzeichen (Bidi-Overrides, Zeichen ohne Breite, weiches
  Trennzeichen, Tag-Zeichen), privat genutzte und nicht vergebene Zeichen
  entfallen; Leerraum (auch geschütztes Leerzeichen, Geviert) wird je Folge zu
  einem Leerzeichen und entfällt am Rand. Namen und Images sind auf 253, Gründe
  auf 64 Unicode-Zeichen (Skalare, nicht Grapheme) begrenzt; gelesen wird
  höchstens das Vierfache davon. Bleibt von einem Namespace, Pod- oder
  Node-Namen nichts übrig, steht „–“ da. Zahlen: Es gilt der größere Wert aus
  Zähler und Länge der Liste, nie negativ, höchstens 1 000 000 je Zähler (auch
  in der Summe der Übersicht). Gelb ohne bekannten Grund zeigt nur die Farbe,
  nie „0 Pods crashen“. Ein Node-Hinweis ohne eine der vier bekannten Angaben
  (künftige Art) wird weder gezeigt noch mitgezählt. Das alles wird einmal je
  Puls berechnet (`PulseDetails` in `AppModel.swift`), nicht bei jedem
  Zeichnen.
- **Auslastung** (im Detail, direkt unter den Zahlen): drei Tachos für CPU, RAM
  und Pods. CPU und RAM zeigen den Verbrauch in Prozent der Kapazität
  („genutzt“), darunter „reserviert N %“ (was der Scheduler vergeben hat).
  Meldet der Cluster keinen Verbrauch (kein Metrics-Server oder im Agenten
  abgeschaltet), zeigt der Tacho die Reservierung („reserviert“, „keine
  Messwerte“). Pods: belegte Pod-Plätze („belegt“, „212 / 550“). Ohne Kapazität
  „–“ und „keine Angabe“. Bei großer Schrift bricht die Zeile unter dem Tacho
  um; bei den Bedienungshilfen-Größen stehen die drei Tachos untereinander, der
  Text rechts daneben. Unter den Pods mit Problemen folgt **Auslastung je
  Node**: je Node ein Balken für CPU und RAM, die am stärksten ausgelasteten
  zuerst, höchstens 20 („Die 20 am stärksten ausgelasteten von 37 Nodes“).
  Farbe nur nach der gezeigten Zahl: unter 80 % grün, ab 80 % gelb, ab 90 % rot,
  ohne Zahl grau; die Zahl steht immer dabei. Die Auslastung ändert die Ampel
  nie. Absolute Werte („3,4 von 8 Kernen“, „12,4 von 32 GiB“) nennt nur
  VoiceOver. Veraltete Daten sind gedimmt. Agenten ohne diese Felder: beide
  Abschnitte fehlen. Rechnen und Prüfen der Zahlen: `KubePulseKit/Load.swift`,
  Texte: `Support/ResourceText.swift`, Ansicht: `Views/ResourceViews.swift`.
- **Verschwundene Nodes** (je Cluster, Benachrichtigungen): Schalter an/aus, Standard an. Eine
  Mitteilung „Node node-3 ist verschwunden (nicht vom Autoscaler entfernt)“, mehr als drei auf
  einmal als Sammelmitteilung; nie eine „behoben“-Mitteilung. Fehlt dem Relay die Art, fällt die
  App Stufe für Stufe zurück (Support-Ende, Node, Zertifikat, CVE). Im **Verlauf** stehen die Ereignisse
  „Node verschwunden“, „Node entfernt (Autoscaler/Wartung)“ und „Node beigetreten“.
- **Support-Ende** (je Cluster, Benachrichtigungen): Schalter an/aus, Standard an. Eine Mitteilung 60 und 14 Tage bevor
  der Support der Kubernetes-Version endet und am Tag danach („Kubernetes 1.35: Support endet in 60 Tagen
  (28.02.2027)“); die Tage rechnet das iPhone. Ohne „Details mitsenden“ steht dort „Support-Ende der
  Kubernetes-Version: Näheres in der App“, weil ein Zeitpunkt die Version verriete. Nie bei Anbieter-Versionen (GKE,
  EKS, k3s …), nie „behoben“. Bestehende Cluster mit Mitteilungen bekommen den Schalter beim Update still dazu. Kennt
  der Relay die Art nicht, fällt nur sie weg; der Schalter ist gesperrt und wird täglich still neu versucht.
- **Anlaufzeit und Wartungsfrist** (Cluster-Einstellungen, Abschnitt „Nodes“): Anlaufzeit 2 bis
  60 min (Schritt 1), Wartungsfrist 5 bis 240 min (Schritt 5), je Cluster, nicht je Gerät. Ändern
  darf nur ein Gerät, das den Cluster per Login (OIDC) eingerichtet hat; ein Einladungs-Gerät
  sieht die Werte gesperrt mit „nur die Einrichtung kann das ändern“. Der Agent legt sie
  verschlüsselt beim Relay ab; ohne Push gelten sie nur bis zum Neustart des Agenten (die App sagt
  das). Wurde der Wert inzwischen von anderer Stelle geändert, lädt die App neu und sagt es.
  Höchstens 10 Änderungen je Minute und Replika.
- **Einstellungen** (Zahnrad): Sicherheit (App-Sperre); Voreinstellung der Mitteilungen für neue Cluster; Cluster
  mit Unterseite (Name mit Stift zum Umbenennen und „Originalname wiederherstellen“, Zugang, Ablauf des Zertifikats,
  Agent-Version mit Hinweis, wenn der Agent älter als die App ist, Nodes, Mitteilungen, Schlafzeiten, Entfernen);
  Uhr (mit gekoppelter Apple Watch); Feedback; Demo; Über (nur lesend,
  Datenschutz, Impressum, Quellcode auf GitHub – Links auf Deutsch oder
  Englisch je nach Gerätesprache); ganz unten die App-Version mit Build,
  antippen und halten zum Kopieren. Ältere Agents ohne Versionsangabe
  zeigen „unbekannt“.
- **Demo** ohne Cluster: „Demo ansehen“ auf dem Begrüßungsbildschirm oder in den Einstellungen. Drei erfundene
  Cluster ändern etwa alle 75 s ihren Zustand; ein Band mit „Beenden“ bleibt sichtbar. Sie verbindet sich mit keinem Cluster.
- Sprache folgt dem System (Deutsch oder Englisch), hell und dunkel nach Systemeinstellung.

### Ampel-Regeln

Die Farbe rechnet der **Agent** (eine Regel für App und CLI):

| Farbe | Bedingung |
|---|---|
| **Rot** | der Cluster hat keine Nodes, oder mindestens ein Node ist nicht bereit und weder „tritt bei“ noch „in Wartung“ (siehe unten) |
| **Gelb** | sonst, wenn mindestens ein Pod crasht (ein Container, auch Init-Container, wartet mit `CrashLoopBackOff` oder ist aktuell mit Exit-Code ungleich 0 beendet und wurde mindestens einmal neu gestartet; nur Pods in Running/Pending mit `restartPolicy` ungleich `Never`) – oder wenn ein Pod seit fünf Minuten nicht startet (passt auf keinen Node, oder ein Container wartet mit `ImagePullBackOff`, `ErrImagePull`, `ErrImageNeverPull`, `InvalidImageName`, `CreateContainerConfigError`, `CreateContainerError`, `RunContainerError` oder – nur solange der Pod noch nie lief – `ContainerCreating`; Pods in Löschung, fertige Pods und Pods mit Scheduling Gates zählen nicht) – oder wenn ein Rollout hängt (Deployment über seiner Fortschrittsfrist `progressDeadlineSeconds`, nicht pausiert; StatefulSet oder DaemonSet mit `RollingUpdate` seit 10 Minuten ohne Fortschritt auf derselben Revision, ein gewollt gestaffeltes StatefulSet mit `partition` zählt nicht) |
| **Grün** | sonst |

Alte beendete Pods (Failed/Succeeded) zählen nicht.

**Nodes kommen und gehen.** Ein nicht bereiter Node färbt nicht rot, solange er *tritt bei*
(`creationTimestamp` jünger als die Anlaufzeit, Standard 10 min) oder *in Wartung* ist (gesperrt
oder mit Autoscaler-Taint, NotReady seit weniger als der Wartungsfrist, Standard 30 min). In der
Liste stehen sie grau mit „tritt bei · 3 min“ bzw. „in Wartung · 3 min“, die Kopfzeile zählt
„4/5 Nodes · 1 tritt bei · 1 in Wartung“. Danach zählt der Node wie bisher: rot. Ein
Agent ohne diese Angaben (Zustand unbekannt) wird als „nicht bereit“ gelesen. Mehr in
[architecture.de.md](architecture.de.md#nodes-kommen-und-gehen).

Die App ergänzt:

- **Blau** heißt „Plattform-Update läuft“: Die Nodes werden nacheinander neu gestartet oder
  ersetzt. Übersicht und Detail nennen den Stand („Update läuft · 3 von 14“), das Detail zeigt dazu
  eine Karte mit Beginn und Balken. Blau steht anstelle von Grün oder Gelb; Rot bleibt rot (die Karte
  steht auch dann da), veraltete Daten bleiben grau. Ein älterer Agent meldet kein Update, dann
  bleibt die normale Ampel.
- **Grau** heißt „keine frischen Daten“: keine Verbindung, Anmeldung nötig, Gerät
  abgelaufen, keine Berechtigung, unbekannter Status – **nie grün ohne frische Daten**.
- Ein Puls ist **veraltet** (grau), wenn er vor mehr als 2 × Intervall + 10 s
  empfangen wurde (Intervall meldet der Agent; fehlt es: 30 s, also 70 s;
  höchstens 300 s Intervall). Gemessen wird mit der lokalen Empfangszeit, nicht
  mit dem Zeitstempel im Puls. Liegt die Empfangszeit mehr als 5 s in der
  Zukunft (Uhr zurückgestellt), gilt der Puls ebenfalls als veraltet.
- **Gesamtergebnis:** der schlimmste Zustand gewinnt, Reihenfolge rot > gelb >
  grau > blau > grün; ohne Cluster grau.
- **App-Update nötig / Agent zu alt** (grau): App und Agent haben eine
  Protokollstufe (siehe [Betrieb](deploy.de.md)). Verlangt der Agent eine neuere App,
  zeigt die App „App-Update nötig“, oben in der Übersicht einen Sammelhinweis und
  einen Knopf „Im App Store öffnen“ (aus TestFlight installiert: TestFlight). Ist
  der Agent zu alt für die App, steht „Agent zu alt“ – dann muss der Cluster-Admin
  den Agenten aktualisieren. In beiden Fällen versucht die App es erst beim
  nächsten Öffnen oder beim Herunterziehen erneut (keine Schleife) und schreibt
  nichts in den Verlauf.

Die App beobachtet die Cluster nur im Vordergrund (`WatchPulse`). Bei jedem
Fehler zeigt sie sofort „keine Verbindung“ und baut neu auf (1 s bis 30 s,
±20 %). Schweigt der Agent länger als 2 × Intervall + 10 s, gilt die Verbindung
als verloren. Im Hintergrund beobachtet die App nichts; dann arbeiten nur
die Widgets (Stand vom Relay) und die Mitteilungs-Erweiterung.

**Ziehen zum Aktualisieren** (Übersicht: alle Cluster, Detail: dieser Cluster)
verbindet graue Cluster sofort neu, ohne die Wartezeit abzuwarten; bestehende
Live-Verbindungen bleiben. Dazu holt die App den ganzen Agent-Verlauf (auch
innerhalb der Minutengrenze, aber nie parallel zu einem laufenden Abruf). Der
Spinner endet, sobald die neu verbundenen Cluster wieder einen Puls haben,
spätestens nach 5 s.

## Bauen

Voraussetzungen: Mac mit Xcode 27.3 (Simulator iOS 27.3),
[XcodeGen](https://github.com/yonaskolb/XcodeGen) und – nur für `proto` –
`protoc` in Version 36.2 (`brew install protobuf`). Die App läuft ab iOS 26 auf
iPhone (auch iPhone Duo) und iPad. Auf dem iPad und auf breiten Bildschirmen steht der Inhalt
von Übersicht, Detail und Verlauf in einer mittigen Spalte (höchstens 640 pt); bei wenig Höhe
(iPhone quer) steht die Ampel klein neben der Überschrift (`Support/Layout.swift`). Im
Debug-Build dreht `-KPDemoOrientation portrait|landscape` die Übersicht hoch oder quer (der
Simulator läuft ohne Oberfläche).

Alle Ziele aus dem Repo-Wurzelverzeichnis:

| Befehl | Was es tut |
|---|---|
| `make -C apps/ios proto` | Swift-Code aus `proto/` erzeugen (Generatoren aus den gepinnten Paketen, nach `apps/ios/.tools/`). Das Ergebnis wird committet; die CI prüft, dass es zu `proto/` passt. |
| `make -C apps/ios project` | Xcode-Projekt `apps/ios/KubePulse.xcodeproj` aus `project.yml` erzeugen (git-ignoriert). Mit `WATCH=NO` ohne die Uhr-App, siehe [Apple Watch](#bauen-mit-und-ohne-uhr). |
| `make -C apps/ios test` | `KubePulseKit` mit `swift test` (ohne Ende-zu-Ende-Test) und die App-Tests im Simulator „iPhone 17 Pro“ (iOS 27.3; legt ihn bei Bedarf an, ad hoc signiert). |
| `make -C apps/ios test-watch` | Tests der Uhr-App in einem eigenen Uhren-Simulator (neueste installierte watchOS-Laufzeit, Name über `WATCH_SIM_NAME`; legt ihn bei Bedarf an). |
| `make -C apps/ios ui-test` | UI-Rundgang im Simulator (`KubePulseUITests`): startet die App mit Demo-Daten (`-KPDemo mixed -KPDemoPush`, für das Demo-Ende `-KPDemo empty`; nur in Debug-Builds, ohne Netz und Keychain) und öffnet Übersicht, Detail, Verlauf, App- und Cluster-Einstellungen; benennt einen Cluster über den Stift um und stellt den Originalnamen wieder her; dreht, beendet die Demo auf einer Cluster-Seite, prüft lange Titel im Verlauf und beide Sprachen. Android hat dieselben Abläufe (`testdata/uiflows/flows.txt`). Läuft in der CI als eigener Schritt. |
| `make -C apps/ios ui-test-duo` | Derselbe Rundgang im Simulator iPhone Duo, dazu `FoldTests`: Beim Auf- und Zuklappen bleibt die offene Seite stehen. Nicht in der CI. |
| `make -C apps/ios check` | `test`, `test-watch`, `ui-test`, die Prüfung, dass nur Debug-Builds protokollieren, und die Prüfung, dass der Geräte-Build weder den Software-Schlüssel noch den Demo-Start (`-KPDemo`) enthält. Die CI prüft zusätzlich, dass der erzeugte Code zu `proto/` passt. |
| `make -C apps/ios e2e` | Ende-zu-Ende im Simulator gegen docker-lab (nur mit Umgebungsvariablen, siehe unten). |

Die Logik ohne Oberfläche liegt im Swift-Package `apps/ios/KubePulseKit`
(Verbindung, Anmeldung, Schlüssel, Ampel), die Oberfläche in `apps/ios/KubePulse`. Das Ziel
`KubePulseCore` im selben Package enthält den Teil ohne gRPC (Widget-Farben, Stand beim Relay, Keychain) und
baut auch für watchOS.

## Auf dem iPhone installieren

1. `make -C apps/ios project`, dann `apps/ios/KubePulse.xcodeproj` in Xcode öffnen.
2. Schema `KubePulse`, als Ziel das angeschlossene iPhone wählen, **Run**.
   Signiert wird automatisch (`CODE_SIGN_STYLE: Automatic`) mit der Team-ID aus
   `apps/ios/project.yml` (`DEVELOPMENT_TEAM`). Wer mit einem anderen Team baut,
   trägt dort seine Team-ID ein und erzeugt das Projekt neu.
3. Beim ersten Mal auf dem iPhone den Entwicklermodus einschalten und dem
   Entwicklerzertifikat vertrauen (Einstellungen, Allgemein, VPN & Geräteverwaltung).

Die CI testet im Simulator und baut zusätzlich unsigniert für das Gerät (Prüfung ohne Software-Schlüssel). Verteilt wird über
den [App Store](https://apps.apple.com/app/kube-puls/id6844105474); neue Stände gehen vorab an TestFlight.

## Cluster hinzufügen: Einrichtungs-Link

Der Betreiber erzeugt einen Link mit der CLI (kein Login, kein Cluster nötig):

```sh
kubepulse setup-link --name prod --addr pulse.example.org:9090 \
  --enroll-addr pulse.example.org:9443 \
  --issuer https://sso.example.org/realms/ops --client-id kube-pulse \
  --server-ca server-ca.pem --qr
```

Der Link `kubepulse://add?…` enthält Name, Puls-Adresse, Enroll-Adresse,
Issuer, Client-ID und den SHA-256-Fingerabdruck der Server-CA – **keine Geheimnisse**. Die CA selbst holt die App
nach der Bestätigung vom Agenten und vergleicht sie damit (`--embed-ca` bettet sie stattdessen ganz ein).
`--qr` gibt ihn zusätzlich als QR-Code im Terminal aus. Auf dem iPhone: Link
öffnen, QR-Code in der App scannen („QR-Code scannen“, Apples Scanner aus VisionKit;
iOS fragt beim ersten Mal nach der Kamera, abgelehnt → Hinweis mit Weg in die Einstellungen;
Geräte ohne Scanner und der Simulator zeigen den Knopf nicht), mit der Kamera-App scannen
oder den Link in der App einfügen. Ein gescannter Code läuft durch dieselbe Prüfung wie ein
eingefügter Link; die App bekommt nur den Text des Codes, keine Kamerabilder.

Die App prüft den Link streng (höchstens 4096 Bytes, dieselben Regeln und
Testfälle wie die CLI) und zeigt dann eine **Bestätigung** mit allen Werten und
dem SHA-256-Fingerabdruck der Server-CA. Den Fingerabdruck vergleichen, z. B. mit
`openssl x509 -in server-ca.pem -outform der | shasum -a 256`. Erst „Weiter zur
Anmeldung“ speichert etwas oder nimmt Kontakt auf; dann folgen die Anmeldung im
Browser und die automatische Geräte-Registrierung. Eine Karte zeigt dabei die
Schritte: „Anmelden …“ → „Angemeldet“ → „Gerät wird registriert …“ → „Fertig“;
VoiceOver sagt jeden Wechsel an. Scheitert ein Schritt, steht dort eine
verständliche Meldung mit „Erneut versuchen“ und „Abbrechen“. „Neu anmelden“ im
Detail zeigt dieselben Schritte.

Die Bestätigung **warnt** deutlich, wenn

- der Link einen schon eingerichteten Anmeldedienst nutzt: die Anmeldung dort
  geht dann an einen neuen Server, also nur bestätigen, wenn der Link vom eigenen
  Betreiber stammt;
- die Registrierung über einen anderen Host läuft als der Puls.

Sie **blockiert**, wenn derselbe Anmeldedienst schon mit einer anderen Client-ID
eingerichtet ist (Tokens gelten je Anmeldedienst). Ein Cluster mit derselben
Adresse und demselben Issuer wird nicht doppelt angelegt. Eine Eingabe von Hand
gibt es nicht, weil nur der Link den Fingerabdruck der Server-CA sicher mitbringt.

## Cluster hinzufügen: Einladung

Hat der Cluster keinen Anmeldedienst, lädt der Betreiber mit `kubepulse invite <person>` ein
(Anleitung: [deploy.de.md](deploy.de.md#einladungen-anmeldung-ohne-oidc)). Link oder QR-Code
(`kubepulse://add?v=3&…`) öffnen oder scannen wie beim Einrichtungs-Link. **Der Link ist ein
Einmal-Geheimnis** und standardmäßig 15 Minuten gültig; wer ihn zuerst einlöst, ist die
eingeladene Person. Er braucht eine App mit Einladungen (ab Build 11); ältere Builds melden bei
einem solchen Link nur „Das ist kein gültiger kube-pulse-Einrichtungs-Link.“.

Ablauf: Bestätigung „Zugang als anna (Einladung)“ mit Cluster-Name, Adressen und Fingerabdruck
der Server-CA (noch kein Netzverkehr) → „Einladung einlösen“ → „Server prüfen“, „Einladung wird
eingelöst“, „Fertig“. Es gibt **kein Anmeldefenster und kein Token**; das iPhone bekommt ein
eigenes Zertifikat (Schlüssel im Secure Enclave). Dieselbe Einladung gilt nur einmal.

Die Cluster-Einstellungen zeigen danach „Per Einladung als anna“, die **Geräte-Kennung** (die
ersten 8 Zeichen, wie in `kubepulse invite list`) und „Zertifikat gültig bis“. Bei OIDC-Clustern
steht dort stattdessen die **Seriennummer des Zertifikats**; damit sperrt der Admin genau dieses
Gerät (`kubepulse device revoke`).

**Verlängern:** Das Zertifikat gilt höchstens 30 Tage (nie über das Ende der Enrollment-CA hinaus). Solange die App im Vordergrund geöffnet wird,
verlängert sie sich selbst, sobald weniger als 20 Tage übrig sind (höchstens einmal am Tag). Ein
Gerät, das 30 Tage lang nicht geöffnet wurde, zeigt „Zertifikat abgelaufen – neue Einladung
nötig“ und braucht eine neue Einladung.

Meldungen und was zu tun ist:

| Meldung | Bedeutung | Was tun |
|---|---|---|
| „Diese Einladung gilt nicht: Sie ist unbekannt, abgelaufen oder wurde schon benutzt.“ | Link falsch, zu spät oder schon eingelöst | neue Einladung beim Admin holen |
| „Diese Einladung gilt nicht mehr. Sie wurde wahrscheinlich beim abgebrochenen Versuch eben schon verbraucht.“ | Verbindung brach beim Einlösen ab | neue Einladung |
| „… dein Zugang ist noch nicht freigegeben.“ | Einladung gültig, aber keine Rechte vergeben | Admin bitten, die Rechte zu vergeben; derselbe Link noch einmal |
| Beim Einlösen: „Der Agent ist gerade nicht erreichbar oder kann die Einladung nicht prüfen. Versuche es gleich noch einmal.“; später in der Liste „Keine Verbindung“, in der Detailansicht „Der Agent ist gerade nicht erreichbar. Die App versucht es weiter, solange sie offen ist.“ | Agent oder Kubernetes-API nicht erreichbar; kurz nach dem Einlösen oder Verlängern auch einen Moment lang bei mehreren Replikas | kurz warten, die App versucht es weiter; kein Entzug |
| „Zugang entzogen – neue Einladung nötig“ | Admin hat das Gerät entfernt | „Neue Einladung scannen“ ersetzt den alten Eintrag |
| „Dieser Agent kann keine Einladungen einlösen (zu alt oder Einladungen ausgeschaltet).“ | Agent vor v0.5.0 oder ohne `invite.enabled` | Admin fragen |
| „Zu viele Versuche. Warte ein paar Minuten …“ | Rate-Grenze am Anmelde-Port | warten |

## Sicherheitsmodell

- **Geräteschlüssel in der Secure Enclave, einer je Anmeldedienst (Issuer):**
  EC P-256, nicht exportierbar, nur auf diesem Gerät, nutzbar ab dem ersten
  Entsperren nach dem Start, nicht in Backups oder iCloud. Alle Cluster desselben
  Issuers nutzen denselben Schlüssel; jeder Cluster stellt dafür sein **eigenes
  Gerätezertifikat** aus (`EnrollDevice`, 30 Tage). Der Schlüssel entsteht vor der
  ersten Anmeldung beim Issuer und wird nie still ersetzt; gelöscht wird er mit
  dem letzten Cluster seines Issuers. Eingeladene Cluster haben keinen Anmeldedienst und daher
  je Cluster einen eigenen Schlüssel. Software-Schlüssel gibt es nur im
  Simulator; die CI prüft, dass der Geräte-Build diesen Pfad nicht enthält.
- **DPoP-Bindung (RFC 9449):** Die Anmeldung trägt `dpop_jkt`, Code-Tausch,
  Erneuerung und Widerruf schicken einen DPoP-Nachweis mit diesem Schlüssel.
  Tokens sind damit an den Schlüssel gebunden (`cnf.jkt`). Der Agent verlangt
  (`dpop: required`) bei der Registrierung `cnf.jkt` = Fingerabdruck des
  CSR-Schlüssels und an der Puls-API = Fingerabdruck des Schlüssels im
  Client-Zertifikat (mTLS). Ein abgegriffenes Token nützt ohne den Schlüssel des
  iPhones nichts. Ungebundene Tokens nimmt die App nur nach ausdrücklicher
  Zustimmung an (siehe Zitadel); eine gebundene Sitzung wird nie ungebunden.
- **Anmeldung:** OIDC Authorization Code mit PKCE (S256) und `state` über
  `ASWebAuthenticationSession`; Rückkehr über die eigene Redirect-URI
  `io.github.marcobockelbrink.kubepulse:/oauth/callback`. Jede Registrierung
  verlangt eine **frische Anmeldung** (`prompt=login`, `max_age=0`), wie der Agent
  es fordert (ADR-003). Token-Anfragen folgen nie Weiterleitungen und laufen über
  eine flüchtige Sitzung ohne Cache und Cookies.
- **CA-Pinning je Cluster und TLS 1.3:** Die Verbindung zum Agenten vertraut
  **nur** der Server-CA aus dem Einrichtungs-Link (keine System-CAs, keine
  abgeschaltete Prüfung), prüft den Hostnamen gegen die Adresse und bricht ab,
  wenn nicht TLS 1.3 ausgehandelt wurde – bevor ein Token hinausgeht. Die
  Puls-API nutzt mTLS mit dem Gerätezertifikat, die Registrierung Server-TLS.
- **Name für „Angemeldet als“:** Die App fordert `profile` an und zeigt aus
  dem ID-Token `preferred_username`, sonst `email`, sonst `name` (nur Anzeige,
  ungeprüft). Die App gibt den Namen nicht weiter. Das ID-Token geht bei der
  Geräte-Anmeldung an den Agenten (nur zur Prüfung der Anmeldung, nicht
  gespeichert). Ins Audit-Log schreibt der Agent `preferred_username` aus dem
  Access-Token, bei jedem Aufruf und nie für Entscheidungen; ob der Name dort
  steht, hängt vom Anmeldedienst ab. Liefert der Anmeldedienst keinen Namen
  im ID-Token, zeigt die App nur den Anmeldedienst. Der Name erscheint nach
  der nächsten Anmeldung.
- **Sitzung bis 30 Tage:** Die App fordert `offline_access` an. Das
  Erneuerungs-Token rotiert bei jeder Nutzung und endet nach höchstens 30 Tagen
  (ohne Nutzung früher, im Dev-Realm 14 Tage). Tokens gelten je Anmeldedienst.
  Ab Tag 20 der Zertifikatslaufzeit bittet die App um eine neue Anmeldung; danach
  zeigt sie „Anmeldung nötig“ bzw. „Gerät abgelaufen“ (grau). Lehnt der Agent ein
  Token ab, erneuert die App es höchstens zweimal je 60 s.
- **Ablage:** Tokens, Zertifikatsketten und Zustimmungen liegen in der Keychain
  (nur dieses Gerät, ab erstem Entsperren, nicht synchronisiert, geteilte
  Zugriffsgruppe für Mitteilungen und Widgets). Die Cluster-Liste (nichts Geheimes)
  liegt in Application Support, nicht im Backup.
- **Face-ID-Sperre, standardmäßig an:** Die Übersicht ist beim Kaltstart und
  nach 5 Minuten oder länger im Hintergrund gesperrt, bis Face ID bzw. der
  Gerätecode bestätigt (kürzeres Sperren des iPhones oder ein App-Wechsel fragt
  nicht erneut; eine zurückgestellte Uhr sperrt sofort). Ausschalten in den Einstellungen geht nur nach Face ID bzw. Gerätecode.
- **Neuinstallation leert die Keychain:** Die Keychain überlebt das Löschen der
  App, die Cluster-Liste nicht. Fehlt die Liste beim Start, löscht die App zuerst
  alle ihre Keychain-Einträge (Schlüssel, Ketten, Tokens, Zustimmungen); alte
  Einträge werden nie still weiterverwendet.
- **Einrichtungs-Link nur nach Bestätigung**, mit Warnungen (siehe oben).
- **Entfernen** eines Clusters löscht seine Kette. Beim letzten Cluster eines
  Issuers widerruft die App zusätzlich das Erneuerungs-Token beim Anmeldedienst
  (mit DPoP-Nachweis) und löscht Tokens, Zustimmung und Schlüssel.
- **Ersetzte Sitzung wird widerrufen:** Ersetzt eine neue Anmeldung die Sitzung
  eines Issuers (weiterer Cluster, Erneuern), widerruft die App danach das alte
  Erneuerungs-Token; eine nicht übernommene Anmeldung (Hinzufügen gescheitert)
  ebenso. Das geschieht nur, wenn das Token zu einer anderen Sitzung beim
  Anmeldedienst gehört (`sid` im ID-Token): Keycloak widerruft je Sitzung, und
  mit SSO im Browser teilen alte und neue Anmeldung oft eine.
- **Unlesbare Cluster-Liste:** Lässt sich die Liste beim Start nicht lesen (z. B.
  vor dem ersten Entsperren), sperrt die App Hinzufügen, Erneuern und Entfernen
  und liest beim nächsten Öffnen erneut; die gespeicherte Liste wird nie
  überschrieben.
- Keine Tokens, Zertifikate oder Pod-Namen in Logs; keine Analytics- oder Tracking-SDKs.

## Anmeldedienst einrichten

**Keycloak** (≥ 26.4): Public Client `kube-pulse` mit PKCE S256, Redirect-URI
`io.github.marcobockelbrink.kubepulse:/oauth/callback`, `offline_access` als
optionaler Scope, „Require DPoP bound tokens“; im Realm Refresh-Token-Rotation
(„Revoke Refresh Token“, keine Wiederverwendung), Offline-Sitzung 14 Tage ohne
Nutzung, höchstens 30 Tage. Vorlage: `hack/dev/keycloak/kube-pulse-realm.json`.

**Scopes:** Die Apps fordern `openid profile offline_access` an (bis 0.6.0 ohne
`profile`). Der Client muss alle drei erlauben; bei Keycloak ist `profile` ein
Standard-Scope des Clients, bei Zitadel liefert erst „User Info inside ID
Token“ den Namen ins ID-Token. Lehnt der Anmeldedienst einen Scope ab, meldet
die App nur „Der Anmeldedienst hat die Anmeldung abgelehnt.“: dann zuerst die
erlaubten Scopes des Clients prüfen.

**Zitadel:** Native App mit PKCE, Redirect-URI wie oben, Refresh-Token
einschalten und die Laufzeiten des Erneuerungs-Tokens passend setzen (z. B. 14
Tage ohne Nutzung, höchstens 30 Tage). Zitadel kann noch kein DPoP
([zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)): Der
Agent braucht für diesen Issuer `dpop: optional` ([deploy.de.md](deploy.de.md)). Die
App warnt beim ersten Cluster dieses Issuers deutlich („Tokens nicht an dein
Gerät gebunden“) und macht nur nach ausdrücklicher Zustimmung weiter;
„Abbrechen“ widerruft das Token und speichert nichts. Die Zustimmung gilt je
Issuer und endet, sobald er ein gebundenes Token liefert oder der letzte Cluster
des Issuers entfernt wird. Restrisiko: Ein abgegriffenes Token lässt sich dort
zum Registrieren eines fremden Geräts wiederverwenden (ADR-003).

## Dev-Umgebung fürs iPhone

Gegen docker-lab und den Dev-Keycloak über das Heimnetz: Anleitung in
[deploy.de.md, „iPhone im Heimnetz“](deploy.de.md#iphone-im-heimnetz)
(LAN-IP als SAN, Keycloak an die LAN-IP gebunden, `forward --address`,
Einrichtungs-Link als QR-Code, Dev-CA als Profil nur für die Anmeldeseite – und
danach wieder aufräumen).

### Ende-zu-Ende-Test im Simulator

`make -C apps/ios e2e` läuft im Simulator gegen den Agenten aus
`hack/dev/docker-lab.sh` (mit `forward`) und den Dev-Keycloak: alice meldet sich
frisch an (Anmeldeformular per HTTP statt Browser, sonst wie die App: PKCE,
`dpop_jkt`, DPoP beim Code-Tausch), registriert das Gerät und sieht `.live` mit
grüner Ampel; bob wird bei der Registrierung abgewiesen (PermissionDenied). Der
Test vertraut der Dev-CA nur in seinen eigenen Verbindungen. Er läuft nur, wenn
alle Variablen gesetzt sind, sonst wird er mit Hinweis übersprungen; die CI
führt ihn nie aus.

```sh
KUBE_PULSE_E2E_ISSUER=https://host.docker.internal:8443/realms/kube-pulse \
KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
KUBE_PULSE_E2E_SERVER_CA=$HOME/kube-pulse-dev/server-ca.crt \
KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… \
make -C apps/ios e2e
```

Voraussetzungen: alice ist per RBAC berechtigt (Gruppe `keycloak:/kube-pulse-viewers`
an `kube-pulse-viewer` gebunden, siehe `deploy/examples/rbac.yaml`), bob nicht, und
der Cluster ist grün. Passwörter nur aus der git-ignorierten `.env` des
Dev-Keycloaks, nie in Notizen oder Tickets.

### Zeitmessung (nur Debug-Builds)

Debug-Builds messen die Schritte beim Hinzufügen und Erneuern: `auth.session`
(Browser-Anmeldung, inklusive Eingabe), `auth.exchange` (Code-Tausch),
`dpop.key`, `enroll.keyCSR`, `enroll.rpc`, `enroll.saveChain`, `save`.
Protokolliert werden nur Schrittname und Dauer, nie Tokens, URLs, Namen oder
Zertifikate. Lesen: Console.app → iPhone bzw. Simulator wählen → Filter
`subsystem:io.github.marcobockelbrink.kubepulse category:timing`, im Menü
Aktion „Infomeldungen einschließen“ und „Debugmeldungen einschließen“
aktivieren; Intervalle auch in Instruments
(os_signpost). Release-Builds enthalten keinen Logger
(`make -C apps/ios check-debug-only-logging`, läuft in der CI).

## Verlauf

<p align="center">
  <img src="../apps/ios/AppStore/screenshots/de-DE/03-history.png" alt="Verlauf der Farbwechsel" width="200">
</p>

Der Verlauf zeigt, wann welcher Cluster die Farbe gewechselt hat und was sonst
passiert ist:

- **Farbwechsel des Agenten** mit den Gründen (nicht bereite Nodes, crashende Pods
  als `namespace/pod (N×)`, hängende Pods als `namespace/pod (Grund)`, z. B.
  „shop/cart-0 (Image nicht ladbar)“).
- **Node-Ereignisse:** verschwunden, entfernt (Autoscaler/Wartung), beigetreten.
- **App-Ereignisse:** Cluster hinzugefügt/entfernt, Gerät registriert/erneuert,
  Anmeldung nötig, keine Berechtigung, Verbindung verloren/wiederhergestellt
  (Wechsel des Zustands, nicht jeder Wiederholungsversuch).

Wo: in der Übersicht der Knopf „Verlauf“ (alle Cluster, neueste oben), im Detail
eines Clusters die letzten 5 Einträge mit „Alle anzeigen“.

So entsteht er:

- Der **Agent** führt den Farbwechsel-Verlauf je Replika nur im Speicher
  (höchstens 200 Einträge, 7 Tage, nicht gespeichert). Nach einem Neustart
  beginnt er leer. Die App holt ihn per `ListEvents` ([Absicherung](security-grpc.de.md)).
- Beginnt der Agent-Verlauf erst nach dem letzten Abruf (alle Replikas neu
  gestartet), vermerkt die App „Lücke im Agent-Verlauf (Agent neu gestartet)“;
  Wechsel dazwischen fehlen, „Agent-Verlauf seit“ rückt auf den Neustart vor.
- Die **App** führt die Antworten mehrerer Replikas inhaltlich zusammen
  (gleicher Cluster, gleiche Farben, höchstens 120 s Abstand). Der frühere
  Eintrag bleibt und nennt zusätzlich, was nur die andere Replika sah:
  höchstens 60 Namen (so viele nennt eine Meldung: 20 Nodes, 20 crashende, 20
  hängende Pods), weitere Pods als „+N“. Dieselbe Antwort noch einmal ändert
  nichts mehr (es wird nicht erneut gespeichert). Als Pod gilt nur, was ein `/`
  enthält (`namespace/pod`). Über Farbwechsel hinweg wird nicht zusammengelegt.
- Gespeichert wird nur auf diesem iPhone: je Cluster höchstens 200 Agent-Wechsel,
  100 App-Ereignisse und 100 Node-Einträge, 7 Tage, vom Backup ausgenommen. Beim Entfernen eines
  Clusters wird sein Verlauf gelöscht bis auf den Eintrag „Cluster entfernt“
  (ohne Namen, bleibt 7 Tage); bei einer frischen Installation der ganze Verlauf.
- Abgerufen wird, wenn die App verbunden ist, höchstens einmal pro Minute und
  nur im Vordergrund; nach dem ersten Abruf nur Wechsel ab dem jüngsten
  gespeicherten (mit 2 min Überlappung). Ziehen zum Aktualisieren holt den
  ganzen Verlauf.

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
  Zeitzone des Telefons gespeichert. Die Rechnung liegt in `SleepSchedule` (`KubePulseCore`) und ist über
  `testdata/push/vectors.json` mit Relay und Android abgeglichen. Ein älterer Relay, der das neue
  Feld der Anmeldung ablehnt, bekommt die Anmeldung ohne das Feld; Schalter und Schlafzeiten
  fehlen dann für diesen Cluster. Nach dem Update meldet sich jeder Cluster mit einem Schalter an
  einmal neu an, jetzt mit „Nicht erreichbar“.
- Zustellung über APNs (nur Produktion, wie der Relay). Push nur nach Bestätigung: beim
  Hinzufügen mit dem Schalter „Benachrichtigen, wenn der Cluster rot wird“ (vorbelegt aus der
  Voreinstellung) und „Weiter zur Anmeldung“, oder später in den Einstellungen auf der Seite des
  Clusters (Rot, Gelb, Wieder grün, Nicht erreichbar, Sicherheitslücken, Zertifikate, Verschwundene Nodes, Support-Ende, Details mitsenden). Erst dann fragt iOS nach der Erlaubnis,
  die App holt das APNs-Token und meldet beim Relay an. Abgelehnt: Schalter bleiben aus, kein
  Relay. Scheitert die Anmeldung, bleibt die Wahl gespeichert und wird beim nächsten Vordergrund
  oder Öffnen der Cluster-Seite nachgeholt (höchstens 3 Versuche, dann mit Hinweis verworfen).
- Der Agent muss Push eingeschaltet haben (`push.enabled=true`); die App holt per
  `GetPushConfig` Relay-Adresse, Cluster-ID und Schlüssel und meldet das Telefon an
  (`platform: "ios"`, APNs-Token, Schalter), unterschrieben mit `subscribe_key`.
  Push aus → Hinweis „beim Agenten aus“; alter Agent → „Agent zu alt“.
- Der Relay schickt `aps.alert.loc-key = "push.generic"`, `mutable-content: 1`, `cid`, `st`,
  optional `d`. Hinweise (`st = notice_new|notice_resolved`) kommen mit
  `loc-key = "push.notice"` sowie `k` (Art), `n` (Anzahl, Zahl), `lvl` (höchste Stufe) und `d`
  nur bei genau einem Fund; Collapse-ID `<cluster_id>-<kind>`, damit sie Statusmitteilungen
  nicht verdrängen (Android: gleiche Schlüssel als Strings, `n` als Text). Die **Notification Service Extension** (`NotificationService`, gleiche
  Keychain-Gruppe, kein Netz) setzt Namen, Status und, mit „Details mitsenden“, den
  entschlüsselten Text ein (`PushRewrite` im Kit). Der Text zählt die Gründe auf, hängende
  Rollouts zuletzt, dann die Namen (bei Gelb Rollouts vorn, bei Rot
  Nodes und Pods vorn, Rollouts zuletzt): „1 Pod im Crash-Loop, 1 Rollout hängt:
  shop/web, shop/web-7d4f9-x2k8p“. Hängende Rollouts lösen keine eigene Mitteilung aus, sie kommen mit der
  Gelb-Mitteilung. Unbekannter Cluster, Schalter aus,
  ungültige Daten oder Zeitüberschreitung → allgemeiner Text. Gruppiert je Cluster.
- **Sicherheitslücken:** Auswahl „Aus“, „ab mittel“, „ab hoch“ (ab Werk, für neue Cluster und
  einmal still für bestehende mit einem Schalter an), „ab kritisch“; die App
  meldet sie dem Relay als `notice_min` (`{"cve":"high"}`). Mitteilung bei einer neuen CVE ab der
  Stufe und wenn sie behoben ist; mit „Details mitsenden“ nennt sie CVE-Nummer, Komponente und
  Fix-Version, sonst steht ein allgemeiner Text da. Mehr als 3 neue auf einmal kommen als eine
  Sammelmitteilung mit Anzahl. Kennt der Relay keine Hinweise (älter), ist die Auswahl gesperrt
  mit „Dein Relay kennt Sicherheitslücken noch nicht“; die App fragt täglich neu.
- **Zertifikate:** Auswahl je Cluster „Aus“, „Alle Stufen (ab 30 Tagen)“ (ab Werk) und „Nur
  7 Tage und kürzer“; die App meldet sie dem Relay als `notice_min` (`{"cert":"d30"}` bzw.
  `{"cert":"d7"}`). Mitteilung bei jeder Stufe, die ein Zertifikat erreicht (30 Tage, 7 Tage,
  1 Tag, abgelaufen; jede Stufe einmal) und wenn es erneuert ist; mit „Details mitsenden“ mit
  Art, Name und Ablaufdatum. Kennt der Relay keine Zertifikats-Hinweise (älter), ist die
  Auswahl gesperrt mit „Dein Relay kennt Zertifikats-Hinweise noch nicht“.
- Im Vordergrund erscheint die Mitteilung trotzdem als Banner. Antippen öffnet die
  Cluster-Seite (eine laufende Demo endet).
- Voreinstellung für neue Cluster (änderbar): Rot, Nicht erreichbar, Sicherheitslücken ab hoch, Zertifikate (alle Stufen),
  Verschwundene Nodes und Support-Ende an; Gelb, Wieder grün und Details aus. Alle Schalter aus oder Cluster entfernen
  → Abmeldung beim Relay; Entfernen nimmt auch seine Mitteilungen weg. Neues APNs-Token → alle
  Cluster mit Push werden neu angemeldet.
- Schlüssel, Geräte-ID und Token nur im Schlüsselbund (dieses Gerät); Neuinstallation löscht
  sie. Schalter, Cluster-ID und der letzte Stand vom Relay (nicht geheim) in UserDefaults.
- Nur Release-Builds haben Push (`aps-environment: production`, `KP_PUSH_ENABLED=YES`);
  Debug-Builds und die Demo zeigen weder Schalter noch Hinweis.
- Simulator: `xcrun simctl push` liefert direkt an die Mitteilungszentrale und überspringt die
  Extension; die Text-Anpassung prüfen daher Tests (`PushRewriteTests`) und das Gerät.
- App-Datenschutz in App Store Connect: [`AppStore/privacy.de.md`](../apps/ios/AppStore/privacy.de.md).
- Datenschutz: [Webseite](https://kube-pulse.app/datenschutz/#push-ios).

### Widgets

<p align="center">
  <img src="../apps/ios/AppStore/screenshots/de-DE/05-widgets.png" alt="Widgets auf dem Home-Bildschirm" width="200">
  <img src="../apps/ios/AppStore/screenshots/de-DE/06-lockscreen.png" alt="Widget auf dem Sperrbildschirm ohne Cluster-Namen" width="200">
</p>

- **Inhalt:** Ampel der gewählten Cluster (je Widget einstellbar, ohne Auswahl alle), schlimmster zuerst, dazu
  „Stand 14:32“. Passt nicht alles hinein, steht „+3 weitere“ da. Größen: klein, mittel, groß; auf dem Sperrbildschirm rund, rechteckig und einzeilig, auf dem iPad dort auch klein.
- **Woher der Stand kommt:** Zwei Quellen, die jüngere gilt: was die App zuletzt selbst sah, und die Farbe vom
  Relay (`status` in `GET …/state/…`). Eine Status-Mitteilung lässt die Widgets sofort beim Relay nachfragen. Den Relay fragt ein Widget nur für
  Cluster, bei denen ein Mitteilungs-Schalter an ist; andere zeigen nur, was die App sah.
- **Alter:** Das System lädt Widgets nach eigenem Ermessen neu (gewünscht alle 20 min). Ein Stand gilt eine Stunde ab der letzten Meldung des Clusters, danach wird er grau („Stand veraltet“), nie bleibt altes
  Grün stehen. Fällt ein Cluster aus, ohne dass eine Mitteilung kommt, kann sein Widget also bis zu einer Stunde
  die alte Farbe zeigen. „Nicht erreichbar“ steht nur da, wenn der Relay es beim Lesen so sah. Schlafende Cluster erscheinen ruhig.
- **Plattform-Update:** Blau, auch bei geschlossener App: Der Relay nennt im Stand `updating`, Grün und Gelb erscheinen
  dann als Blau, Rot bleibt Rot. Nennen Agent oder Relay das Feld nicht (ältere Version), ist Blau nur zu sehen, wenn die
  App es selbst sah.
- **Datenschutz:** Die Widgets des Sperrbildschirms nennen nie Clusternamen, nur Farbe und Anzahl; das gilt auch für das kleine Widget auf dem iPad-Sperrbildschirm. Sonst (kleines Widget auf dem Home-Bildschirm und in StandBy, mittel, groß) sind Namen als vertraulich markiert (`privacySensitive`); ob iOS sie in StandBy und der Heute-Ansicht bei gesperrtem Gerät verbirgt, hängt von den Einstellungen des iPhones ab. Antippen öffnet die Cluster-Seite (`kubepulse://cluster/<id>`) hinter der App-Sperre.
- **Ablage:** Geteilte Keychain (`WidgetVault`), geschrieben von der App und der Notification Service Extension. Regeln: `WidgetStatus` (`KubePulseCore`). Vor dem ersten Build mit Widgets die App-ID `io.github.marcobockelbrink.kubepulse.Widgets` anlegen. Die Demo schreibt nie in die Widgets.

### Prüfliste TestFlight (Push)

1. Cluster mit Push-Agent hinzufügen, Schalter an → iOS fragt nach Erlaubnis, erlauben.
2. Node stoppen → „<Name> ist rot“; App im Vordergrund → Banner trotzdem.
3. Gelb an, Pod crashen lassen → „ist gelb“; Node zurück, „Wieder grün“ an → „ist wieder grün“.
4. „Details mitsenden“ an → Text mit Nodes/Pods; aus → nur Titel.
5. Mitteilung antippen → Cluster-Seite öffnet sich.
6. Erlaubnis in den iOS-Einstellungen entziehen → Hinweis auf der Cluster-Seite.
7. Cluster entfernen → keine Mitteilungen mehr, alte verschwinden.
8. App löschen und neu installieren → keine Mitteilungen, Schalter aus.

### Prüfliste TestFlight (QR-Scanner)

1. Frische Installation, „QR-Code scannen“ → iOS fragt nach der Kamera; erlauben → Scanner startet.
2. Einrichtungs-QR scannen → Bestätigung mit allen Werten.
3. Fremden QR-Code (z. B. Webseite) scannen → nach etwa 1 s Meldung „ungültiger Link“.
4. Kamera ablehnen → Hinweis mit „Einstellungen öffnen“; dort erlauben, zurück → Knopf da.
5. Blatt mit fremdem QR-Code und Einrichtungs-QR nebeneinander scannen → der Einrichtungs-QR gewinnt.
6. Scanner offen, App-Umschalter öffnen → Sperrbild statt Kamerabild.

### Prüfliste TestFlight (Einladung)

1. `kubepulse invite anna --qr` (Agent mit Einladungen) scannen → Bestätigung „Zugang als anna (Einladung)“ mit Cluster-Name, Agent- und Registrierungs-Adresse und Fingerabdruck; noch kein Netzverkehr.
2. „Einladung einlösen“ → „Server prüfen“, „Einladung wird eingelöst“, „Fertig“; kein Anmeldefenster; Cluster in der Übersicht, wird grün.
3. Cluster-Einstellungen → „Per Einladung als anna“, Geräte-Kennung (8 Zeichen, wie `kubepulse invite list`), „Zertifikat gültig bis“.
4. Denselben QR noch einmal scannen → „schon eingerichtet“; auf einem zweiten Gerät → „ungültig oder schon benutzt“.
5. Einladung mit `--no-binding` → „Zugang noch nicht freigegeben“; Bindung anlegen, denselben Link erneut → klappt.
6. `kubepulse invite revoke anna --device <kennung>` → Cluster grau „Zugang entzogen – neue Einladung nötig“, im Detail „Neue Einladung scannen“ und „Entfernen“; neue Einladung scannen → ersetzt den alten Eintrag.
7. Agent kurz von der Kubernetes-API trennen (oder alle Replikas neu starten) → „nicht erreichbar“, nie „Zugang entzogen“.
8. Verlängern (Test-Agent mit kurzer Laufzeit oder Gerätezeit vorstellen, weniger als 20 Tage übrig) → App im Vordergrund: Ablauf in den Einstellungen springt um 30 Tage, Cluster bleibt grün; `invite list` zeigt das neue Ablaufdatum.
9. OIDC-Cluster → Einstellungen zeigen die Seriennummer; `kubepulse device revoke <seriennummer>` sperrt genau dieses Gerät.
10. Push für den eingeladenen Cluster einschalten → Mitteilungen kommen wie bei OIDC.
11. Gerät länger als die Zertifikatslaufzeit nicht öffnen (Test-Agent mit kurzer Laufzeit oder Gerätezeit vorstellen) → „Zertifikat abgelaufen – neue Einladung nötig“, „Neue Einladung scannen“ ersetzt den Eintrag.

## Apple Watch

Stand: Teil der iPhone-App ab 1.6. An einer echten Uhr über TestFlight geprüft (25.12.2026): Übertragung vom iPhone, Laden beim
Öffnen, „Auf dem iPhone zeigen“ und das Symbol auf dem Zifferblatt. Was noch offen ist, steht unten.
Entwurf: [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

- **Uhr-App:** die gewählten Cluster, der schlimmste zuerst, mit „Stand“. Die Seite eines Clusters zeigt Farbe, „Stand“ und
  höchstens fünf Fehler, danach „+N weitere“. Sind die Fehler über 60 s älter als die Farbe, steht ihre eigene Zeit dabei
  („8 Fehler, gesehen um 00:31“). Ohne bekannte Einzelheiten: „Rot. Details am iPhone“.
- **Zifferblatt:** Symbol der schlimmsten Farbe und die Zahl der roten und gelben Cluster, nie Namen. Es lädt nicht sofort
  neu: watchOS begrenzt das. Am schnellsten ist die Mitteilung.
- **Leere Uhr:** Kam noch nie etwas vom iPhone, steht dort „Öffne Kube Pulse auf dem iPhone“. Schickt das iPhone keine
  Cluster (alle abgewählt), steht dort „Keine Cluster für die Uhr gewählt. Auswahl am iPhone unter Einstellungen → Uhr.“
- **Seite „Uhr“** (Einstellungen am iPhone): nur mit gekoppelter Uhr, außerhalb der Demo und nur, wenn die iPhone-App mit
  Uhr-App gebaut ist. Anfangs sind alle Cluster gewählt, auch später hinzugefügte; jeder lässt sich abwählen. Für Cluster ohne
  Mitteilungen kennt die Uhr nur den letzten Stand des iPhones. Die Seite ändert keine Mitteilungs-Schalter.
- **Auf dem iPhone zeigen:** Das iPhone schickt die Mitteilung „prod-1 ansehen“, ein Tipp darauf öffnet die Seite hinter der
  App-Sperre. Die Uhr sagt dann „Mitteilung geschickt“ und nennt keinen Ort, denn bei gesperrtem iPhone kann iOS sie an die
  Uhr weitergeben. Sind Mitteilungen nicht erlaubt, sagt die Uhr das; gefragt wird hier nie. Wird der Cluster entfernt oder die
  Demo beendet, verschwindet die Mitteilung. Handoff überträgt nur die lokale Kennung des Clusters.
- **Woher der Stand kommt:** wie bei den Widgets vom iPhone und vom Relay, der jüngere gilt. Den Relay fragt die Uhr selbst, mit
  eigenem Leseschlüssel und höchstens einmal je Minute und Cluster. Nach `401` macht sie eine Stunde Pause, nach `429` so
  lange, wie `Retry-After` sagt (mindestens 60 s, höchstens eine Stunde, ohne Angabe 10 min). Eine eigene Push-Anmeldung hat sie nicht.
- **Demo:** Die Uhr-App zeigt die Beispiele mit der Marke „Demo“, das Zifferblatt nie. Geht die iPhone-App während der Demo in den
  Hintergrund, bekommt die Uhr die eigenen Cluster, damit kein echtes Rot verdeckt bleibt.
- **Sicherheit:** Die Uhr bekommt Name, Farbe, kurze Fehlertexte und, bei Clustern mit Mitteilungen, Relay-Adresse, Kennungen und
  einen abgeleiteten Leseschlüssel; nie `subscribe_key`, `detail_key`, Zertifikate oder Tokens. Der Leseschlüssel lässt sich nicht
  einzeln sperren ([relay.de.md](relay.de.md)).
- **Ablage:** nur in der Keychain (dieses Gerät): Konto `watch.link` am iPhone, Gruppe `….watch.shared` auf der Uhr. Nach einer
  Neuinstallation werden beide geleert. Entfernte und abgewählte Cluster löscht die Uhr mit dem nächsten Paket. Im Konto des
  Zifferblatts können Kennung, Farbe, Schlafzeit, Zeiten und ein Hash des Zugangs bleiben, bis das Zifferblatt das nächste Mal lädt; ist es
  nicht mehr eingerichtet, bis kein Cluster mehr übrig ist. Namen, Fehlertexte und Schlüssel stehen dort nie.

### Bauen mit und ohne Uhr

- Ab watchOS 26. Die Ziele der Uhr stehen in `apps/ios/watch.yml` und sind ab Werk dabei; die CI prüft sie mit.
- Die App-IDs `io.github.marcobockelbrink.kubepulse.watchkitapp` und
  `io.github.marcobockelbrink.kubepulse.watchkitapp.widgets` samt Profilen gibt es seit dem 25.12.2026.
- **Ob es eine Uhr-App gibt, steht in der Info.plist** (`KPWatchApp`, `YES` nur aus `watch.yml`). Im Paket nachzusehen genügt nicht:
  TestFlight und App Store liefern die Uhr-App getrennt an die Uhr, auf dem iPhone fehlt dann der Ordner `Watch`.
- **iPhone-App ohne Uhr-App bauen (nur für Versuche; eine Version ohne Uhr-App nähme sie den Nutzern wieder weg):** `make -C apps/ios project WATCH=NO`, dann wie gewohnt
  archivieren. Die iPhone-App enthält dann keinen `Watch`-Ordner, braucht die beiden App-IDs nicht, zeigt keine Seite „Uhr“ und sendet
  nichts an eine Uhr. Prüfen: `make -C apps/ios check-no-software-key WATCH=NO`. Danach `make -C apps/ios project`, sonst fehlt die
  Uhr-App weiter im Projekt.

### Offen, nur an echten Geräten zu klären

1. Lassen sich Mitteilungen auf der Uhr je Art zurückhalten? Bisher nur der Schalter für die ganze App in Apples Watch-App.
2. Erscheint „prod-1 ansehen“ auf dem iPhone oder auf der Uhr, und was bewirkt dort ein Tipp?
3. Wie oft lädt das Zifferblatt wirklich neu?
4. Kommt der entschlüsselte Text einer Mitteilung auf der Uhr an oder nur der allgemeine?
5. Funktioniert Handoff, und wie sieht das Zifferblatt mit echter Färbung und immer eingeschaltetem Display aus?

### Prüfliste TestFlight (Uhr)

1. Pod crashen lassen → Cluster gelb, der Fehler steht auf der Uhr; das Zifferblatt zieht nach.
2. Plattform-Update nachstellen → Blau, mit Fortschritt, wenn die iPhone-App es sah.
3. iPhone im Flugmodus → Die Uhr holt die Farbe selbst; „Auf dem iPhone zeigen“ meldet „iPhone nicht erreichbar“.
4. Zugang zum Relay weg (neue Push-Schlüssel) → Es zählt nur der Stand vom iPhone, nach einer Stunde grau.
5. „Auf dem iPhone zeigen“ mit gesperrtem iPhone und App-Sperre → Mitteilung; ein Tipp führt erst zur Sperre, dann zur Seite.
6. Cluster abwählen → auf der Uhr weg; alle abwählen → Hinweis auf die Auswahl.
7. Demo öffnen, iPhone-App in den Hintergrund → Die Uhr zeigt wieder die eigenen Cluster.

## Feedback

Einstellungen → „Feedback senden“: Text (Pflicht, höchstens 4000 Zeichen), E-Mail für
Rückfragen (freiwillig) und bis zu 3 Bilder aus der Fotomediathek (`PhotosPicker`, keine
Fotofreigabe nötig). Die App verkleinert jedes Bild auf höchstens 2000 px Kantenlänge und
speichert es neu als JPEG ohne Metadaten (`Support/FeedbackImages.swift`). Mitgeschickt werden
App- und iOS-Version und eine zufällige Installations-ID (nur für die Rate-Grenze), keine
Clusterdaten.

Ziel ist der Relay-Server unter `https://api.kube-puls.bockelbrink.net`
(`RelayLinks.base`, Server: [relay.de.md](relay.de.md)). Die App spricht ihn nur beim Absenden an.
Ohne Internet erscheint „Ohne Internet nicht möglich – schreib an app@bockelbrink.net“; Text,
E-Mail und Bilder bleiben erhalten. Vorschau im Simulator: `-KPDemo green -KPDemoSettings feedback`.

Datenschutzangaben dazu in App Store Connect: [`AppStore/privacy.de.md`](../apps/ios/AppStore/privacy.de.md).

## Bekannte Grenzen

- **Nodes kommen und gehen:** Ein Agent-Neustart vergisst, was währenddessen verschwand; mit
  nur einer Replika geht ein Verlust verloren, wenn der Agent auf dem verlorenen Host lief. Ein
  Node, der zwischen zwei Beobachtungen angelegt und gelöscht wird, bleibt unsichtbar. Holen
  beide Replikas die Einstellungen in derselben Sekunde ab, fragt die zweite sofort einmal
  nach, notfalls beim nächsten Bericht (Relay nimmt jede Unterschrift nur einmal). Der Verlauf zeigt Node-Einträge
  höchstens zur Hälfte (100 von 200).

- **Apple Watch:** Das Zifferblatt ist nicht sofort aktuell, Mitteilungsarten lassen sich dort nicht wählen, und an einer echten
  Uhr ist noch nichts geprüft.
- Keine Aktualisierung der App im Hintergrund (nur Mitteilungen und Widgets).
- Keine Eingabe von Hand, nur Einrichtungs-Link.
- Kein „Gerät zurücksetzen“: neuer Schlüssel = alle Cluster des Issuers entfernen
  und neu hinzufügen.
- Kein eigenes iPad-Layout (mittige Spalte statt zwei Spalten), keine Mac-App.
