# iOS-App kube-pulse

Die App zeigt auf iPhone und iPad auf einen Blick, ob alle eingerichteten Cluster grün
sind. Sie ist rein lesendes Monitoring: Sie ändert nie etwas am Cluster, und der
Agent hat nur Leserechte (ADR-001; einzige Ausnahme mit Einladungen: sein Recht auf den
Status der Einladungen, [ADR-005](adr/005-invitation-enrollment.md)). Code: [`apps/ios/`](../apps/ios/),
Entscheidung für native Apps: [ADR-004](adr/004-native-apps.md).

English version below: [English](#english).

## Was die App zeigt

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
  [Kalender des Kubernetes-Projekts](relay.md#kubernetes-versionen). Bei Versionen eines Anbieters (GKE, EKS, k3s) ohne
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
  [deploy.md](deploy.md#ablaufende-kern-zertifikate)). Die Kachel in der Übersicht zeigt ein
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
[architecture.md](architecture.md#nodes-kommen-und-gehen).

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
  Protokollstufe (siehe [Betrieb](deploy.md)). Verlangt der Agent eine neuere App,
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
| `make -C apps/ios ui-test` | UI-Rundgang im Simulator (`KubePulseUITests`): startet die App mit Demo-Daten (`-KPDemo mixed -KPDemoPush`, nur in Debug-Builds, ohne Netz und Keychain) und öffnet Übersicht, Detail, Verlauf, App- und Cluster-Einstellungen; benennt einen Cluster über den Stift um und stellt den Originalnamen wieder her. Läuft in der CI als eigener Schritt. |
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
(Anleitung: [deploy.md](deploy.md#einladungen-anmeldung-ohne-oidc)). Link oder QR-Code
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
Agent braucht für diesen Issuer `dpop: optional` ([deploy.md](deploy.md)). Die
App warnt beim ersten Cluster dieses Issuers deutlich („Tokens nicht an dein
Gerät gebunden“) und macht nur nach ausdrücklicher Zustimmung weiter;
„Abbrechen“ widerruft das Token und speichert nichts. Die Zustimmung gilt je
Issuer und endet, sobald er ein gebundenes Token liefert oder der letzte Cluster
des Issuers entfernt wird. Restrisiko: Ein abgegriffenes Token lässt sich dort
zum Registrieren eines fremden Geräts wiederverwenden (ADR-003).

## Dev-Umgebung fürs iPhone

Gegen docker-lab und den Dev-Keycloak über das Heimnetz: Anleitung in
[deploy.md, „iPhone im Heimnetz“](deploy.md#iphone-im-heimnetz--iphone-on-the-home-network)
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
  beginnt er leer. Die App holt ihn per `ListEvents` ([Absicherung](security-grpc.md)).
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
- App-Datenschutz in App Store Connect: [`AppStore/privacy.md`](../apps/ios/AppStore/privacy.md).
- Datenschutz: [Webseite](https://kube-pulse.app/datenschutz/#push-ios).

### Widgets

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
  einzeln sperren ([relay.md](relay.md)).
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
(`RelayLinks.base`, Server: [relay.md](relay.md)). Die App spricht ihn nur beim Absenden an.
Ohne Internet erscheint „Ohne Internet nicht möglich – schreib an app@bockelbrink.net“; Text,
E-Mail und Bilder bleiben erhalten. Vorschau im Simulator: `-KPDemo green -KPDemoSettings feedback`.

Datenschutzangaben dazu in App Store Connect: [`AppStore/privacy.md`](../apps/ios/AppStore/privacy.md).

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

## English

The app shows on iPhone and iPad at a glance whether all configured clusters are
green. It is read-only monitoring: it never changes anything in a cluster, and
the agent only has read permissions (ADR-001; the only exception, with invitations: its right on the
status of invitations, [ADR-005](adr/005-invitation-enrollment.md)). Code: [`apps/ios/`](../apps/ios/);
decision for native apps: [ADR-004](adr/004-native-apps.md).

### What the app shows

- **Overview:** a large circle with the worst state across all clusters, below
  it one row per cluster (colour, short text, age of the last pulse), worst
  first. Tap for details.
- **Detail:** numbers (nodes ready, pods), the not-ready nodes, node notices
  (memory pressure, disk pressure, PID pressure, cordoned – they never change
  the colour) and the pods with problems grouped by namespace (most problems
  first; at most 20 per kind, the rest as "+N more"), last pulse, signed in as,
  device valid until. Per pod: name, "crashing" or "stuck", below it reason,
  exit code and restarts (e.g. "OOMKilled · Exit 137 · 4 restarts") or why it
  does not start and since when (e.g. "image cannot be pulled · since 12:24").
  Tapping a row shows what else the agent sends: container, "since …" and
  image (the operator can hide images). Agents without these fields: restarts
  and time only, no stuck pods, no notices.
- **Rollouts** (in the detail, only when one is stuck): Deployments, StatefulSets and DaemonSets
  whose rollout does not finish, longest stuck first (at most 20, the rest as "+N more"). Per
  entry name, kind and reason, below it namespace and since when: "Rollout of web is stuck: new
  pods do not become ready (0 of 3)", "… new pods crash (4 restarts)" or "… progress deadline
  exceeded"; unknown reasons of future agents as "Rollout of web is stuck". A crashing pod of a
  stuck rollout carries "part of rollout web" in the pod list. In the detail header and in the
  overview, yellow names the rollouts too ("Yellow · 1 rollout stuck", "2 pods crashing, 1
  rollout stuck"); they do not count in the pods tile. Agents without these fields or without
  the read permission on `apps` (older chart): no section.
- **Cluster** (in the detail, above the vulnerabilities): Kubernetes version, node versions and operating systems with their
  number (at most 5 lines, then "+N more"). With notifications set up also "New patch: …" or "Latest patch" and "Supported
  until …" (yellow from 60 days before, then red "Support ended on …"), following the
  [Kubernetes project's calendar](relay.md#kubernetes-releases). For versions of a provider (GKE, EKS, k3s) without the patch hint
  and without a warning colour, because they have periods of their own. If the list is older than 14 days, "Latest patch" is left
  out. Never changes the light. Older agents: the section is missing.
- **Vulnerabilities** (in the detail, below the problem lists): the CVEs in the Kubernetes
  core the agent found for the cluster's versions (API server, kubelets), with CVE number,
  level (low to critical), component, affected versions ("1.36.2 · 3 nodes"), fix ("fixed in
  1.36.3" or "no fix yet") and a "Details" link (`https` only, opens the browser); at most 50,
  the rest as "+N more". Above it "As of …" (age of the relay's list, older than 24 h in
  yellow). Instead of the list it may say "No known vulnerabilities", "The CVE list is still
  loading", "The CVE check needs notifications to be set up" (push off at the agent) or "The
  agent does not know the CVE check yet". For managed clusters (vendor tag in the version,
  e.g. gke, eks, k3s) a hint to check the provider's bulletin. In the overview a shield with the count
  shows open findings. Vulnerabilities never change the light.
- **Certificates** (in the detail): the expiry dates of the cluster's core certificates,
  shortest remaining time first, even when everything is fine: cluster CA, API server (per
  address), client and front-proxy CA, CA bundles of webhooks and APIServices, kubelet serving
  certificates. Per entry kind, name, subject and "expires in 5 days"; yellow from 30 days, red
  from 7 days and when expired. Above it "checked 2 h ago"; if a location could not be read
  last time it says "last read …" (the agent keeps the last state for up to 24 hours). A
  certificate found in several places shows once ("+N more locations"). Hints below the list:
  "Kubelet: only the serving certificate is visible" (the kubelet's client certificate cannot
  be read from outside), "Kubelet certificates not reachable – set networkPolicy.nodeCIDRs",
  "N kubelets not reachable" and "Kubelet check switched off in the chart" (see
  [deploy.md](deploy.md#ablaufende-kern-zertifikate)). The overview tile shows an icon with a
  count as soon as at least one certificate expires within 30 days. An older agent without the
  certificate field: no section. Certificates never change the light.
- **The agent is not trusted blindly.** Everything it sends is cleaned before
  it is shown (`EventLog.clean`): control characters (line breaks and tabs
  included), format characters (bidi overrides, zero-width characters, soft
  hyphen, tag characters), private-use and unassigned characters are dropped;
  whitespace (also no-break space, em space) collapses to one space per run and
  is trimmed. Names and images are limited to 253, reasons to 64 Unicode
  scalars (not graphemes); at most four times that is read. If nothing is left
  of a namespace, pod or node name, "–" is shown. Numbers: the larger of the
  counter and the length of the list counts, never negative, at most 1,000,000
  per counter (also in the overview's sum). Yellow without a known reason shows
  only the colour, never "0 pods crashing". A node notice with none of the four
  known flags (a future kind) is neither shown nor counted. All of this is
  derived once per pulse (`PulseDetails` in `AppModel.swift`), not on every
  redraw.
- **Resource usage** (in the detail, directly below the numbers): three gauges
  for CPU, RAM and pods. CPU and RAM show the usage in percent of capacity
  ("used"), below it "requested N%" (what the scheduler has reserved). If the
  cluster reports no usage (no metrics server, or switched off in the agent),
  the gauge shows the requested share ("requested", "no metrics"). Pods: pod
  slots in use ("used", "212 / 550"). Without capacity "–" and "no data". With
  large text the line below a gauge wraps; at accessibility sizes the three
  gauges are stacked, with the text to the right. Below
  the pods with problems follows **Usage per node**: one bar each for CPU and
  RAM per node, most loaded first, at most 20 ("The 20 most loaded of 37
  nodes"). Colour by the shown number only: below 80% green, from 80% yellow,
  from 90% red, grey without a number; the number is always shown. Resource
  usage never changes the traffic light. Absolute values ("3.4 of 8 cores",
  "12.4 of 32 GiB") are spoken by VoiceOver only. Stale data is dimmed. Agents
  without these fields: both sections are missing. Numbers and validation:
  `KubePulseKit/Load.swift`, text: `Support/ResourceText.swift`, view:
  `Views/ResourceViews.swift`.
- **Disappeared nodes** (per cluster, notifications): switch on/off, default on. A notification
  "Node node-3 disappeared (not removed by an autoscaler)", more than three at once as one
  summary; never a "resolved" notification. If the relay lacks the kind, the app falls back
  step by step (end of support, node, certificate, CVE). The **history** shows "node vanished", "node removed
  (autoscaler/maintenance)" and "node joined".
- **End of support** (per cluster, notifications): switch on/off, default on. A notification 60 and 14 days before support
  for the Kubernetes version ends, and the day after ("Kubernetes 1.35: support ends in 60 days (Feb 28, 2027)"); the
  iPhone counts the days. Without "Include details" it says "End of support for the Kubernetes version: see the app",
  because a point in time would give the version away. Never for provider versions (GKE, EKS, k3s …), never "resolved".
  Existing clusters with notifications get the switch silently with the update. If the relay lacks the kind, only this one
  is dropped; the switch is locked and retried silently once a day.
- **Join grace and maintenance grace** (cluster settings, "Nodes" section): join grace 2 to
  60 min (step 1), maintenance grace 5 to 240 min (step 5), per cluster, not per device. Only a
  device that set the cluster up by login (OIDC) may change them; an invitation device sees the
  values locked with "only the setup can change this". The agent stores them encrypted at the
  relay; without push they hold only until the agent restarts (the app says so). If the value
  was changed elsewhere meanwhile, the app reloads and says so. At most 10 changes per minute
  and replica.
- **Settings** (gear): security (app lock); notification defaults for new clusters; clusters with a page each
  (name with a pencil to rename and "Restore original name", access, certificate expiry, agent version with a hint
  when the agent is older than the app, nodes, notifications, sleep times, remove); watch (with a paired Apple Watch); feedback; demo; about (read-only, privacy, legal
  notice, source code on GitHub – links in German or English by device
  language); at the very bottom the app version with build, long-press to copy.
  Older agents without a version show "unknown".
- **Demo** without a cluster: "Try the demo" on the welcome screen or in Settings. Three sample clusters change state
  about every 75 s; a banner with "Exit" stays visible. It connects to no cluster.
- Language follows the system (German or English); light and dark mode follow the system.

### Traffic-light rules

The **agent** computes the colour (one rule for app and CLI):

| Colour | Condition |
|---|---|
| **Red** | the cluster has no nodes, or at least one node is not ready and neither "joining" nor "in maintenance" (see below) |
| **Yellow** | otherwise, if at least one pod is crashing (a container, init containers included, waiting in `CrashLoopBackOff` or currently terminated with a non-zero exit code after at least one restart; only pods in Running/Pending whose `restartPolicy` is not `Never`) – or if a pod has not been able to start for five minutes (it fits on no node, or a container waits with `ImagePullBackOff`, `ErrImagePull`, `ErrImageNeverPull`, `InvalidImageName`, `CreateContainerConfigError`, `CreateContainerError`, `RunContainerError` or – only while the pod has never run – `ContainerCreating`; pods being deleted, finished pods and pods with scheduling gates do not count) – or if a rollout is stuck (a Deployment past its progress deadline `progressDeadlineSeconds`, not paused; a StatefulSet or DaemonSet with `RollingUpdate` without progress on the same revision for 10 minutes, a deliberately staged StatefulSet with `partition` does not count) |
| **Green** | otherwise |

Old terminated pods (Failed/Succeeded) do not count.

**Nodes come and go.** A node that is not ready does not turn red while it is *joining*
(`creationTimestamp` younger than the join grace, default 10 min) or *in maintenance* (cordoned
or autoscaler-tainted, not ready for less than the maintenance grace, default 30 min). The list
shows them grey as "joining · 3 min" or "in maintenance · 3 min"; the header counts "4/5 nodes
· 1 joining · 1 in maintenance". After that the node counts as before: red. An agent
without these fields (state unknown) is read as "not ready". More in
[architecture.md](architecture.md#nodes-come-and-go).

The app adds:

- **Blue** means "platform update in progress": the nodes are restarted or replaced one after
  the other. Overview and detail give the progress ("Updating · 3 of 14"), the detail adds a card
  with the start time and a bar. Blue takes the place of green or yellow; red stays red (the card is
  there then too), stale data stays grey. An older agent reports no update, so the normal light
  stays.
- **Grey** means "no fresh data": no connection, sign-in required, device
  expired, not authorized, unknown status – **never green without fresh data**.
- A pulse is **stale** (grey) if it was received more than 2 × interval + 10 s
  ago (the agent reports its interval; if missing: 30 s, i.e. 70 s; interval
  capped at 300 s). The local receive time counts, not the timestamp in the
  pulse. A receive time more than 5 s in the future (clock set back) also counts as stale.
- **Overall result:** the worst state wins, order red > yellow > grey > blue >
  green; grey without clusters.
- **App update needed / Agent too old** (grey): app and agent carry a protocol
  level (see [operations](deploy.md)). If the agent needs a newer app, the app shows
  "App update needed", a notice at the top of the overview and an "Open in the
  App Store" button (installed from TestFlight: TestFlight). If the agent is too old
  for the app, it shows "Agent too old" – the cluster admin has to update the agent.
  In both cases the app only tries again the next time it is opened or on
  pull-to-refresh (no loop) and writes nothing to the history.

The app watches clusters only in the foreground (`WatchPulse`). On any error it
shows "no connection" at once and reconnects (1 s to 30 s, ±20 %). If the agent
stays silent for longer than 2 × interval + 10 s, the connection counts as lost.
The app watches nothing in the background; only the widgets (state from the relay) and the
notification extension work then.

**Pull to refresh** (overview: all clusters, detail: that cluster) reconnects
grey clusters at once instead of waiting for the backoff; live connections stay.
It also fetches the full agent history (even within the one-minute limit, but
never in parallel with a running fetch). The spinner ends once the reconnected
clusters have a pulse again, after 5 s at the latest.

### Build

Requirements: a Mac with Xcode 27.3 (iOS 27.3 simulator),
[XcodeGen](https://github.com/yonaskolb/XcodeGen) and – for `proto` only –
`protoc` 36.2 (`brew install protobuf`). The app runs on iOS 26 and later on
iPhone (including iPhone Duo) and iPad. On iPad and wide screens the overview, detail and history
sit in a centred column (at most 640 pt); with little height (iPhone in landscape) the light is
small next to the headline (`Support/Layout.swift`). In debug builds
`-KPDemoOrientation portrait|landscape` turns the overview (the simulator runs headless).

All targets from the repository root:

| Command | What it does |
|---|---|
| `make -C apps/ios proto` | Generate Swift code from `proto/` (generators built from the pinned packages into `apps/ios/.tools/`). The result is committed; CI checks that it matches `proto/`. |
| `make -C apps/ios project` | Generate the Xcode project `apps/ios/KubePulse.xcodeproj` from `project.yml` (git-ignored). With `WATCH=NO` without the watch app, see [Apple Watch](#build-with-and-without-the-watch). |
| `make -C apps/ios test` | `KubePulseKit` via `swift test` (without the end-to-end test) and the app tests on the "iPhone 17 Pro" simulator (iOS 27.3; created if missing, ad-hoc signed). |
| `make -C apps/ios test-watch` | Watch app tests on their own watch simulator (newest installed watchOS runtime, name via `WATCH_SIM_NAME`; created if missing). |
| `make -C apps/ios ui-test` | UI tour on the simulator (`KubePulseUITests`): starts the app with demo data (`-KPDemo mixed -KPDemoPush`, debug builds only, no network, no keychain) and opens overview, detail, history, app and cluster settings; renames a cluster via the pencil and restores the original name. Runs as its own CI step. |
| `make -C apps/ios check` | `test`, `test-watch`, `ui-test`, the check that only debug builds log, and the check that the device build contains neither the software key nor the demo start (`-KPDemo`). CI also checks that the generated code matches `proto/`. |
| `make -C apps/ios e2e` | End-to-end test on the simulator against docker-lab (only with environment variables, see below). |

The logic without UI lives in the Swift package `apps/ios/KubePulseKit`
(connection, sign-in, keys, traffic light); the UI lives in `apps/ios/KubePulse`. The target
`KubePulseCore` in the same package holds the part without gRPC (widget colours, relay state, keychain) and
also builds for watchOS.

### Install on an iPhone

1. `make -C apps/ios project`, then open `apps/ios/KubePulse.xcodeproj` in Xcode.
2. Pick the `KubePulse` scheme and the connected iPhone, then **Run**. Signing is
   automatic (`CODE_SIGN_STYLE: Automatic`) with the team ID from
   `apps/ios/project.yml` (`DEVELOPMENT_TEAM`). To build with another team, put
   your team ID there and regenerate the project.
3. The first time, enable Developer Mode on the iPhone and trust the developer
   certificate (Settings, General, VPN & Device Management).

CI tests on the simulator and also makes an unsigned device build (check for software keys). Distribution is via the
[App Store](https://apps.apple.com/app/kube-puls/id6844105474); new builds go to TestFlight first.

### Add a cluster: setup link

The operator creates a link with the CLI (no login, no cluster needed):

```sh
kubepulse setup-link --name prod --addr pulse.example.org:9090 \
  --enroll-addr pulse.example.org:9443 \
  --issuer https://sso.example.org/realms/ops --client-id kube-pulse \
  --server-ca server-ca.pem --qr
```

The link `kubepulse://add?…` carries name, pulse address, enrollment address,
issuer, client ID and the SHA-256 fingerprint of the server CA – **no secrets**. After confirmation the app fetches
the CA from the agent and compares it (`--embed-ca` embeds the whole CA instead). `--qr` also prints
it as a QR code in the terminal. On the iPhone: open the link, scan the QR code
in the app ("Scan QR code", Apple's VisionKit scanner; iOS asks for the camera once, a
denial shows a hint with a way to Settings; devices without a scanner and the simulator hide
the button), scan it with the Camera app, or paste the link. A scanned code goes through the
same checks as a pasted link; the app only gets the code's text, no camera images.

The app validates the link strictly (at most 4096 bytes, same rules and test
cases as the CLI) and then shows a **confirmation** with all values and the
SHA-256 fingerprint of the server CA. Compare the fingerprint, e.g. with
`openssl x509 -in server-ca.pem -outform der | shasum -a 256`. Only "Continue to
sign-in" stores anything or makes contact; then the browser sign-in and the
automatic device enrollment follow. A card shows the steps: "Signing in…" →
"Signed in" → "Registering device…" → "Done"; VoiceOver announces each change.
If a step fails, the card shows a clear message with "Try again" and "Cancel".
"Sign in again" in the detail view shows the same steps.

The confirmation shows a clear **warning** if

- the link uses an identity provider that is already configured: your sign-in
  there then goes to a new server, so only confirm links from your own operator;
- enrollment uses a different host than the pulse.

It **blocks** if the same identity provider is already configured with a
different client ID (tokens are per identity provider). A cluster with the same
address and issuer is not added twice. There is no manual entry, because only
the link brings the server CA's fingerprint safely.

### Add a cluster: invitation

If the cluster has no identity provider, the operator invites you with `kubepulse invite
<person>` ([deploy.md](deploy.md#einladungen-anmeldung-ohne-oidc)). Open or scan the link or QR
code (`kubepulse://add?v=3&…`). **The link is a one-time secret**, valid 15 minutes by default;
whoever redeems it first is the invited person. It needs an app with invitations (build 11 and
later); older builds reject it with "This is not a valid kube-pulse setup link."

Flow: confirmation "Access as anna (invitation)" with cluster name, addresses and the server CA
fingerprint (no network traffic yet) → "Redeem invitation" → "Check server", redeeming, "Done".
There is no sign-in window and no token; the iPhone gets its own certificate (key in the Secure
Enclave). An invitation works once.

Cluster settings then show "By invitation as anna", the **device id** (first 8 characters, as in
`kubepulse invite list`) and the certificate expiry; OIDC clusters show the **certificate
serial** instead, with which an admin can block exactly that device (`kubepulse device revoke`).
The certificate lasts 30 days at most (never beyond the end of the enrollment CA) and renews itself while the app is opened (less than 20 days left,
at most once a day); a device not opened for 30 days shows "Certificate expired – new
invitation needed". "Access revoked – new invitation needed" means the admin removed the device
("Scan new invitation" replaces the entry); "No connection" (detail view: "The agent cannot be reached right now. The app keeps trying while it
is open.") is not a revocation (the agent or the Kubernetes API cannot be reached, also briefly
right after redeeming or renewing with several replicas) and the app keeps trying.

| Message | Meaning | What to do |
|---|---|---|
| "This invitation is not valid: it is unknown, expired or has already been used." | wrong link, too late or already redeemed | get a new invitation from the admin |
| "This invitation is no longer valid. It was probably used up by the interrupted attempt just now. Ask your admin for a new invitation." | the connection broke while redeeming | new invitation |
| "The invitation is fine, but your access has not been granted yet. Ask your admin to grant it, then try the same link again." | valid invitation, no rights granted | ask the admin to grant them; open the same link again |
| "The agent cannot be reached or cannot check the invitation right now. Try again in a moment." | while redeeming: agent or Kubernetes API unreachable (also briefly on another replica) | wait; no revocation |
| "Access revoked – new invitation needed" | the admin removed the device | "Scan new invitation" replaces the entry |
| "This agent cannot redeem invitations (too old or invitations switched off). Ask your admin for help." | agent before v0.5.0 or without `invite.enabled` | ask the admin |
| "Too many attempts. Wait a few minutes, then try again." | rate limit on the enrollment port | wait |

### Security model

- **Secure Enclave device key, one per identity provider (issuer):** EC P-256,
  not exportable, this device only, usable after first unlock, not in backups or
  iCloud. All clusters of the same issuer share that key; each cluster issues its
  **own device certificate** for it (`EnrollDevice`, 30 days). The key is created
  before the first sign-in at the issuer and is never silently replaced; it is
  deleted with the last cluster of its issuer. Invited clusters have no identity provider and therefore
  one key per cluster. Software keys exist only in the
  simulator; CI checks that the device build does not contain that code path.
- **DPoP binding (RFC 9449):** the authorization request carries `dpop_jkt`; code
  exchange, refresh and revocation send a DPoP proof signed with that key, so
  tokens are bound to it (`cnf.jkt`). The agent (`dpop: required`) requires
  `cnf.jkt` to equal the thumbprint of the CSR key at enrollment and of the
  client-certificate key on the pulse API (mTLS). A leaked token is useless
  without the iPhone's key. The app accepts unbound tokens only after explicit
  consent (see Zitadel); a bound session never becomes unbound.
- **Sign-in:** OIDC authorization code with PKCE (S256) and `state` via
  `ASWebAuthenticationSession`; the browser returns via the app's own redirect URI
  `io.github.marcobockelbrink.kubepulse:/oauth/callback`. Every enrollment needs a
  **fresh sign-in** (`prompt=login`, `max_age=0`), as the agent requires (ADR-003).
  Token requests never follow redirects and use an ephemeral session without
  cache or cookies.
- **CA pinning per cluster and TLS 1.3:** the connection to the agent trusts
  **only** the server CA from the setup link (no system CAs, verification never
  disabled), checks the host name against the address and aborts unless TLS 1.3
  was negotiated – before any token is sent. The pulse API uses mTLS with the
  device certificate, enrollment uses server TLS.
- **Name for "Signed in as":** the app requests `profile` and shows
  `preferred_username`, else `email`, else `name` from the ID token (display
  only, unverified). The app does not pass the name on. The ID token goes to
  the agent at device enrollment (only to check the sign-in, not stored). The
  agent writes `preferred_username` from the access token to its audit log, on
  every call and never for decisions; whether the name is in there depends on
  the identity provider. If the identity provider puts no name into the ID
  token, the app shows only the provider. The name appears after the next
  sign-in.
- **Sessions of up to 30 days:** the app requests `offline_access`. The refresh
  token rotates on every use and ends after 30 days at most (earlier when unused,
  14 days in the dev realm). Tokens are per identity provider. From day 20 of the
  certificate lifetime the app asks for a new sign-in; afterwards it shows "sign-in
  required" or "device expired" (grey). If the agent rejects a token, the app
  refreshes it at most twice per 60 s.
- **Storage:** tokens, certificate chains and consents live in the Keychain (this
  device only, after first unlock, not synchronised, shared access group for
  notifications and widgets). The cluster list (nothing secret) lives in Application Support,
  excluded from backups.
- **Face ID lock, on by default:** the overview is locked on cold start and after
  5 minutes or more in the background until Face ID or the device passcode
  confirms (briefly locking the iPhone or switching apps does not ask again; a
  clock moved backwards locks immediately).
  Turning it off in Settings also requires Face ID or the passcode.
- **Fresh install wipes the Keychain:** the Keychain survives deleting the app,
  the cluster list does not. If the list is missing at launch, the app first
  deletes all of its Keychain items (keys, chains, tokens, consents); old items
  are never silently reused.
- **Setup links only after confirmation**, with warnings (see above).
- **Removing** a cluster deletes its chain. For the last cluster of an issuer the
  app also revokes the refresh token at the identity provider (with a DPoP proof)
  and deletes tokens, consent and key.
- **Replaced sessions are revoked:** when a new sign-in replaces an issuer's
  session (another cluster, renewal), the app then revokes the old refresh token;
  likewise a sign-in that was not used (adding failed). This happens only when the
  token belongs to a different session at the identity provider (`sid` in the ID
  token): Keycloak revokes per session, and with browser SSO the old and new
  sign-in often share one.
- **Unreadable cluster list:** if the list cannot be read at launch (e.g. before
  the first unlock), the app blocks adding, renewing and removing and reads it
  again the next time it is opened; the stored list is never overwritten.
- No tokens, certificates or pod names in logs; no analytics or tracking SDKs.

### Identity provider setup

**Keycloak** (>= 26.4): public client `kube-pulse` with PKCE S256, redirect URI
`io.github.marcobockelbrink.kubepulse:/oauth/callback`, `offline_access` as an
optional scope, "Require DPoP bound tokens"; in the realm, refresh token rotation
("Revoke Refresh Token", no reuse), offline session 14 days idle, 30 days at most.
Template: `hack/dev/keycloak/kube-pulse-realm.json`.

**Scopes:** the apps request `openid profile offline_access` (up to 0.6.0
without `profile`). The client must allow all three; in Keycloak `profile` is a
default client scope, in Zitadel only "User Info inside ID Token" puts the name
into the ID token. If the identity provider rejects a scope, the app only says
"The sign-in service rejected the sign-in.": check the client's allowed
scopes first.

**Zitadel:** native app with PKCE, redirect URI as above, enable refresh tokens
and set the refresh token lifetimes accordingly (e.g. 14 days idle, 30 days at
most). Zitadel does not support DPoP yet
([zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)): the
agent needs `dpop: optional` for this issuer ([deploy.md](deploy.md)). For the
first cluster of this issuer the app shows a clear warning ("Tokens not bound to
your device") and continues only after explicit consent; "Cancel" revokes the
token and stores nothing. Consent is per issuer and ends as soon as the issuer
returns a bound token or the last cluster of the issuer is removed. Residual
risk: a leaked token can be replayed there to enroll someone else's device (ADR-003).

### Development setup for the iPhone

Against docker-lab and the dev Keycloak over the home network: see
[deploy.md, "iPhone on the home network"](deploy.md#iphone-im-heimnetz--iphone-on-the-home-network)
(LAN IP as SAN, Keycloak bound to the LAN IP, `forward --address`, setup link as
QR code, dev CA as a profile only for the sign-in page – and clean up afterwards).

#### End-to-end test on the simulator

`make -C apps/ios e2e` runs on the simulator against the agent from
`hack/dev/docker-lab.sh` (with `forward`) and the dev Keycloak: alice signs in
freshly (the login form is submitted over HTTP instead of a browser, otherwise
like the app: PKCE, `dpop_jkt`, DPoP on code exchange), enrolls the device and
sees `.live` with a green light; bob is refused at enrollment (PermissionDenied).
The test trusts the dev CA only in its own connections. It runs only when all
variables are set and is skipped with a message otherwise; CI never runs it.

```sh
KUBE_PULSE_E2E_ISSUER=https://host.docker.internal:8443/realms/kube-pulse \
KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
KUBE_PULSE_E2E_SERVER_CA=$HOME/kube-pulse-dev/server-ca.crt \
KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… \
make -C apps/ios e2e
```

Prerequisites: alice is authorized via RBAC (group `keycloak:/kube-pulse-viewers`
bound to `kube-pulse-viewer`, see `deploy/examples/rbac.yaml`), bob is not, and
the cluster is green. Passwords only from the dev Keycloak's git-ignored `.env`,
never in notes or tickets.

#### Timing (debug builds only)

Debug builds measure the steps of adding and renewing: `auth.session` (browser
sign-in, including typing), `auth.exchange` (code exchange), `dpop.key`,
`enroll.keyCSR`, `enroll.rpc`, `enroll.saveChain`, `save`. Only the step name and
duration are logged, never tokens, URLs, names or certificates. To read them:
Console.app → choose the iPhone or simulator → filter
`subsystem:io.github.marcobockelbrink.kubepulse category:timing`, and enable
Action → "Include Info Messages" and "Include Debug Messages"; intervals also show
in Instruments (os_signpost). Release builds contain no logger
(`make -C apps/ios check-debug-only-logging`, runs in CI).

### History

The history shows when each cluster changed colour and what else happened:

- **Agent colour changes** with the reasons (not-ready nodes, crashing pods as
  `namespace/pod (N×)`, stuck pods as `namespace/pod (reason)`, e.g.
  "shop/cart-0 (image cannot be pulled)").
- **Node events:** disappeared, removed (autoscaler/maintenance), joined.
- **App events:** cluster added/removed, device enrolled/renewed, login
  required, not authorized, connection lost/restored (state changes, not every retry).

Where: the "History" button in the overview (all clusters, newest
first); in a cluster's detail the last 5 entries plus "Show all".

How it is built:

- The **agent** keeps colour changes per replica in memory only (at most 200
  entries, 7 days, not persisted); a restart starts empty. The app fetches them
  via `ListEvents` ([security](security-grpc.md)).
- If the agent history starts after the last fetch (all replicas restarted), the
  app adds "Gap in agent history (agent restarted)"; changes in between are
  missing, and "agent history since" moves forward to the restart.
- The **app** merges the replicas' answers by content (same cluster, same
  colours, at most 120 s apart). The earlier entry stays and also names what
  only the other replica saw: at most 60 names (what one event names: 20 nodes,
  20 crashing, 20 stuck pods), further pods as "+N". Merging the same answer
  again changes nothing (nothing is written again). Only names containing `/`
  (`namespace/pod`) count as pods. It never merges across flaps.
- Stored only on this iPhone: per cluster at most 200 agent changes, 100 app
  events and 100 node entries, 7 days, excluded from backup. When a cluster is removed its history is
  deleted except the "Cluster removed" entry, which has no
  name and is kept for 7 days; a fresh install deletes everything.
- Fetched while connected, at most once per minute and only in the foreground;
  after the first fetch only changes since the newest stored one (2 min overlap).
  Pull to refresh fetches the full history.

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
  The calculation lives in `SleepSchedule` (`KubePulseCore`) and is checked against relay and Android through
  `testdata/push/vectors.json`. An older relay that rejects the new subscription field gets the
  subscription without it; switch and sleep times are then missing for that cluster. After the
  update every cluster with a switch on subscribes once more, now with "Unreachable".
Delivery via APNs (production only, like the relay). Push only after the user confirms it: on
the add screen with "Notify me when the cluster turns red" plus "Continue to sign-in", or later
in Settings on the cluster's page (red, yellow, green again, unreachable, vulnerabilities, certificates, disappeared nodes, end of support, include details). Only then does iOS
ask for the permission and the app register with the relay; if declined, switches stay off. A
failed registration is retried on the next foreground or cluster-page open (at most 3 attempts).
The agent must have push enabled; the app fetches relay address, cluster ID and keys with
`GetPushConfig` and registers (`platform: "ios"`). The relay sends `loc-key = "push.generic"`
with `mutable-content`, `cid`, `st` and optional `d`. Notices (`st = notice_new|notice_resolved`)
come with `loc-key = "push.notice"` plus `k` (kind), `n` (count, a number), `lvl` (highest
level) and `d` only for a single finding, collapse ID `<cluster_id>-<kind>` so they never
replace status messages. **Vulnerabilities:** "Off", "Medium and up", "High and up" (default, for
new clusters and, once and quietly, for existing ones with a switch on), "Critical only", sent to the relay as `notice_min` (`{"cve":"high"}`); one notification for a
new CVE at or above the level and one when it is fixed, naming CVE, component and fix version
with "Include details", more than 3 new ones at once as one summary with the count. An older
relay without notices locks the picker ("Your relay does not support security notices yet");
the app asks again daily. **Certificates:** per cluster "Off", "All stages (30 days and less)"
(default) and "Only 7 days and less", sent to the relay as `notice_min` (`{"cert":"d30"}` or
`{"cert":"d7"}`): one notification for every level a certificate reaches (30 days, 7 days, 1 day,
expired; each level once) and one when it is renewed, with kind, name and expiry date if
"Include details" is on. A relay without certificate notices locks the picker ("Your relay does
not support certificate notices yet"). The **Notification Service Extension**
(same keychain group, no network) fills in name, status and decrypted details (`PushRewrite`).
The details list the reasons, stuck rollouts last, then the names (on yellow rollouts first, on red nodes
and pods first, rollouts last): "1 pod
crash-looping, 1 rollout stuck: shop/web, shop/web-7d4f9-x2k8p". Stuck rollouts trigger no
notification of their own; they come with the yellow one.
Unknown cluster, switch off, invalid data or timeout → generic text. Foreground notifications
still show as a banner; tapping opens the cluster. Default for new clusters (changeable): red, unreachable,
vulnerabilities high and up, certificates (all stages), disappeared nodes and end of support on; yellow, green again and details off. Removing a cluster or turning all switches off
unregisters it. Keys, device ID and token live only in the keychain and are wiped on reinstall.
Only Release builds have push; `simctl push` skips the extension, so the text rewrite is checked
by tests and on a device (checklist in the German section).

### Widgets

- **Content:** the light of the chosen clusters (set per widget; none chosen means all), worst first, with the time of
  the state; "+3 more" if they do not fit. Sizes: small, medium, large; on the lock screen circular, rectangular and
  inline, on the iPad also small.
- **Source:** the newer of what the app last saw itself and the relay's colour. A status notification makes the widgets
  ask the relay at once. They ask it only for clusters with a notification switch on.
- **Age:** the system reloads widgets at its own discretion (requested every 20 min). A state is valid for one hour
  after the cluster's last report, then it turns grey. If a cluster fails without a notification arriving, its widget can
  show the old colour for up to an hour.
- **Platform update:** blue, even while the app is closed: the relay's state says `updating`, green and yellow then show
  as blue, red stays red. If the agent or the relay does not send the field (older version), blue shows only if the app
  saw it itself.
- **Privacy:** lock screen widgets never name clusters, only colour and count. Elsewhere names are marked as private
  (`privacySensitive`); whether iOS hides them on a locked device depends on its settings. Tapping opens the cluster page
  behind the app lock.
- **Storage:** shared keychain (`WidgetVault`). The demo never writes to the widgets.

### Apple Watch

Status: part of the iPhone app from 1.6. Checked on a real watch through TestFlight (25 Dec 2026): transfer from the iPhone, loading
when opened, "Show on iPhone" and the symbol on the watch face. What is still open is listed below.
Design (German): [`2026-12-24-watch-apps-design.md`](superpowers/specs/2026-12-24-watch-apps-design.md).

- **Watch app:** the selected clusters, worst first, with the time of the state. A cluster's page shows colour, time and at most
  five problems, then "+N more". If the problems are more than 60 s older than the colour, they carry their own time
  ("8 problems, seen at 12:31 AM"). Without known details: "Red. Details on your iPhone".
- **Watch face:** the symbol of the worst colour and the number of red and yellow clusters, never names. It does not update
  immediately because watchOS limits this. The notification is the fastest way.
- **Empty watch:** if nothing ever arrived from the iPhone it says "Open Kube Pulse on your iPhone". If the iPhone sends no
  clusters (all deselected) it says "No clusters selected for the watch. Choose them on your iPhone in Settings → Watch."
- **"Watch" page** (settings on the iPhone): only with a paired watch, outside the demo, and only if the iPhone app was built with
  the watch app. All clusters are selected at first, including ones added later; each can be deselected. For clusters without
  notifications the watch only knows the iPhone's last reading. The page changes no notification switches.
- **Show on iPhone:** the iPhone posts the notification "View prod-1"; tapping it opens the page behind the app lock. The watch then
  says "Notification sent" and names no place, because iOS may forward it to the watch while the iPhone is locked. If notifications are
  not allowed the watch says so; the app never asks for permission here. The notification disappears when the cluster is removed
  or the demo ends. Handoff carries only the cluster's local ID.
- **Source:** like the widgets, the iPhone and the relay, whichever is newer. The watch asks the relay itself, with its own read key and
  at most once a minute per cluster. After `401` it pauses for an hour, after `429` for as long as `Retry-After` says (at least 60 s,
  at most one hour, 10 min if not given). It has no push subscription of its own.
- **Demo:** the watch app shows the samples marked "Demo", the watch face never does. When the iPhone app goes to the background during
  the demo, the watch gets the real clusters, so that a real red is not hidden.
- **Security:** the watch gets name, colour, short problem texts and, for clusters with notifications, the relay address, IDs and a
  derived read key; never `subscribe_key`, `detail_key`, certificates or tokens. The read key cannot be revoked on its own
  ([relay.md](relay.md#english)).
- **Storage:** keychain only (this device): account `watch.link` on the iPhone, group `….watch.shared` on the watch. Both are wiped after
  a reinstall. The watch deletes removed and deselected clusters with the next payload. The watch face's account can keep ID,
  colour, sleep schedule, times and a hash of the access until the face loads the next time; if it is no longer set up, until no cluster is left.
  It never holds names, problem texts or keys.

#### Build with and without the watch

- watchOS 26 or later. The watch targets are in `apps/ios/watch.yml` and included by default; CI tests them.
- The App IDs `io.github.marcobockelbrink.kubepulse.watchkitapp` and
  `io.github.marcobockelbrink.kubepulse.watchkitapp.widgets` with their profiles have existed since 25 December 2026.
- **Whether there is a watch app is stated in the Info.plist** (`KPWatchApp`, `YES` only from `watch.yml`). Looking inside the package is
  not enough: TestFlight and the App Store deliver the watch app separately to the watch, so the iPhone has no `Watch` folder.
- **Build the iPhone app without the watch app (for experiments only; releasing it would take the watch app away from users):** `make -C apps/ios project WATCH=NO`, then archive as usual. The iPhone app
  then has no `Watch` folder, does not need the two App IDs, shows no "Watch" page and sends nothing to a watch. Check with
  `make -C apps/ios check-no-software-key WATCH=NO`. Run `make -C apps/ios project` afterwards, otherwise the watch app stays out
  of the project.

#### Open, needs real devices

1. Can notifications on the watch be held back per kind? So far only the switch for the whole app in Apple's Watch app.
2. Does "View prod-1" appear on the iPhone or on the watch, and what does a tap do there?
3. How often does the watch face really reload?
4. Does the decrypted text of a notification reach the watch, or only the general one?
5. Does Handoff work, and how does the face look with real tinting and the always-on display?

#### TestFlight checklist (watch)

1. Crash a pod → cluster yellow, the problem is on the watch; the face follows.
2. Replay a platform update → blue, with progress if the iPhone app saw it.
3. iPhone in flight mode → the watch fetches the colour itself; "Show on iPhone" says "iPhone not reachable".
4. Relay access gone (new push keys) → only the iPhone's reading counts, grey after an hour.
5. "Show on iPhone" with the iPhone locked and the app lock on → notification; a tap leads to the lock first, then to the page.
6. Deselect a cluster → gone from the watch; deselect all → hint about the selection.
7. Open the demo, send the iPhone app to the background → the watch shows the real clusters again.

### Feedback

Settings → "Send feedback": text (required, at most 4000 characters), an email for follow-up
questions (optional) and up to 3 images from the photo library (`PhotosPicker`, no photo
permission needed). The app shrinks each image to at most 2000 px on its longest side and
re-encodes it as JPEG without metadata (`Support/FeedbackImages.swift`). It adds the app and
iOS version and a random installation ID (only for the rate limit), no cluster data.

The target is the relay server at `https://api.kube-puls.bockelbrink.net`
(`RelayLinks.base`, server: [relay.md](relay.md#english)). The app only contacts it when
sending. Without internet it shows "Not possible without internet – write to
app@bockelbrink.net" and keeps text, email and images. Simulator preview:
`-KPDemo green -KPDemoSettings feedback`.

Privacy details for App Store Connect: [`AppStore/privacy.md`](../apps/ios/AppStore/privacy.md) (German).

### Known limits

- **Nodes come and go:** an agent restart forgets what vanished meanwhile; with a single
  replica a loss is missed if the agent ran on the lost host. A node created and deleted between
  two observations stays invisible. If both replicas fetch the settings in the same second, the
  second asks once more right away, failing that at its next report (the relay accepts each
  signature once). The history
  shows node entries for at most half (100 of 200).
- **Apple Watch:** the watch face does not update immediately, notification kinds cannot be chosen there, and
  Handoff has not been tested on a real watch yet.
- No background refresh of the app (only notifications and widgets).
- No manual entry, setup link only.
- No "reset device": a new key means removing all clusters of the issuer and adding them again.
- No dedicated iPad layout (a centred column instead of two columns), no Mac app.
