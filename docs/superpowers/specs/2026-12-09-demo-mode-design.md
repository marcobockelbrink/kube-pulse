# Demo-Modus in der App

Stand: 09.12.2026 · Branch `feat/demo-mode`

## Warum

Apple hat TestFlight-Build 3 für die externe Gruppe nach Richtlinie 2.1 (App
Completeness) abgelehnt. Ohne eigenen Cluster und Anmeldedienst sehen Prüfer nur
den Begrüßungsbildschirm; unsere Prüfer-Hinweise sagen das sogar. 2.1 verlangt
ein Demo-Konto oder einen voll funktionsfähigen Demo-Modus. Build 4 wartet mit
denselben Hinweisen auf Prüfung und läuft vermutlich in dieselbe Ablehnung.

Die Demo ist nicht nur für Apple: Wer über den TestFlight-Link oder später den
App Store kommt und (noch) keinen Cluster mit Agent hat, soll sehen, was Kube
Puls kann, und von dort einen echten Cluster anbinden können.

## Ziele

- Auf dem Begrüßungsbildschirm (keine Cluster) ein deutlicher Einstieg
  „Demo ansehen“.
- Die Demo **lebt**: Ampeln wechseln im Lauf von Minuten, Ereignisse kommen
  herein, Daten wirken frisch. Übersicht, Cluster-Detail und Ereignisprotokoll
  sind voll bedienbar.
- **Eigener Modus**: oben immer sichtbar ein Band „Demo“ mit „Beenden“. Demo und
  echte Cluster mischen sich nie; nichts aus der Demo wird gespeichert.
- Aus der Demo heraus „Eigenen Cluster hinzufügen“: beendet die Demo und öffnet
  den normalen Hinzufügen-Ablauf.
- Deutsch und Englisch.

## Nicht-Ziele

- Kein Demo-Server, kein Demo-Konto, kein Netzverkehr in der Demo.
- Keine Demo, wenn schon echte Cluster eingerichtet sind (Einstieg nur auf dem
  Begrüßungsbildschirm; über die Einstellungen später denkbar, nicht jetzt).
- Push (läuft parallel auf `feat/push`) wird in der Demo nicht nachgebildet.

## Anti-Ziele

- Die Demo darf echte Daten nie berühren: kein Schreiben in den echten
  Cluster-Speicher, die Keychain, das echte Ereignisprotokoll oder
  `UserDefaults.standard`; keine Schlüssel, keine Verbindungen.
- Demo-Daten dürfen nie für echte gehalten werden (Band immer sichtbar, auch im
  Detail und Protokoll).
- Kein Aufweichen der Sicherheitsprüfungen (`check-no-software-key.sh`,
  `check-debug-only-logging.sh` bleiben grün).

## Ansätze

1. **Eigenes `AppModel` mit erfundenen Quellen (gewählt).** Die vorhandene
   Debug-Vorschau (`KubePulse/Support/Demo.swift`) baut schon ein `AppModel` mit
   Speicher-, Keychain- und Login-Attrappen. Wir machen die Szenario-Daten
   release-fähig und setzen ein zweites `AppModel` ein, das `RootView` statt des
   echten zeigt. Ein Taktgeber spielt ein Drehbuch ab (`setState` + Einträge
   ins Demo-Ereignisprotokoll). Vorteil: dieselben Ansichten wie echt, kaum
   Eingriff in `AppModel.swift` (wichtig wegen paralleler Push-Arbeit).
2. **Demo-Flag im echten `AppModel`.** Jede Stelle müsste fragen „Demo?“;
   großer Eingriff in `AppModel.swift`, Gefahr, echte Daten zu berühren.
   Verworfen.
3. **Erfundene `PulseSource`/`EventHistorySource` im echten Ablauf.** Braucht
   Geräteschlüssel und Anmeldung, die es in der Demo nicht gibt. Verworfen.

Marco hat gewählt: Demo-Modus (statt Demo-Cluster mit Testkonto), lebendig,
eigener Modus.

## Entwurf

- **`DemoScenario`** (release, `KubePulse/Support/`): drei Cluster
  („Produktion“, „Staging“, „docker-lab“, Adressen unter `example.org`),
  Startzustände und Verlauf wie in der heutigen Debug-Vorschau. Die Debug-Argumente
  `-KPDemo …` bleiben und nutzen dieselben Daten.
- **`DemoDriver`**: zyklisches Drehbuch (Vorschlag, Builder darf feinjustieren):
  Zeitstempel alle paar Sekunden frisch halten; ungefähr alle 60–90 s ein
  Wechsel, z. B. Staging gelb→grün, Produktion rot→grün, docker-lab Verbindung
  weg→wieder da, Produktion grün→rot (worker-4), Staging grün→gelb … und von
  vorn. Jeder Wechsel schreibt einen passenden Eintrag ins Demo-Protokoll. Uhr
  und Takt sind einspritzbar, damit Tests ohne Warten laufen.
- **Einstieg/Ausstieg**: `RootView` hält das echte Modell und optional ein
  Demo-Modell. „Demo ansehen“ erzeugt es frisch, „Beenden“ verwirft es samt
  Taktgeber (keine Reste). „Eigenen Cluster hinzufügen“ = Beenden + Hinzufügen
  im echten Modell öffnen. Ein Einrichtungs-Link (`kubepulse://`) beendet die
  Demo ebenfalls und geht an das echte Modell.
- **Gesperrt in der Demo**: Plus/Hinzufügen (führt zum Ausstieg), Cluster
  entfernen/erneuern/neu anmelden, App-Sperre. Einstellungen zeigen, was sinnvoll
  ist; Feedback senden bleibt möglich (geht an den echten Relay, ist nicht an
  einen Cluster gebunden).
- **Band**: schmal, oben über allen Ansichten der Demo, Akzentfarbe, Text
  „Demo · erfundene Daten“ + Knopf „Beenden“; VoiceOver-tauglich.
- **App-Store-Texte**: Prüfer-Hinweise (Beta-Review-Notes) neu: „Tap ‚Try the
  demo‘ on the welcome screen …“; Datei im Repo unter `apps/ios/AppStore/`
  anlegen bzw. ergänzen. Das Hochladen zu Apple geschieht erst nach Marcos OK.

## Tests (zuerst, je Verhalten einer)

- Demo-Modell schreibt nichts in echte Speicher (echte Store-/Keychain-Attrappen
  bleiben unberührt, `UserDefaults.standard` unverändert).
- Ein Takt des Drehbuchs ändert eine Ampel und legt genau einen passenden
  Protokolleintrag an.
- Beenden stoppt den Taktgeber; danach ändert sich nichts mehr.
- „Eigenen Cluster hinzufügen“ aus der Demo landet im echten Modell im
  Hinzufügen-Ablauf.

Marco hat für diese Runde vorab freigegeben, ohne Testbesprechung bis zum PR zu
gehen; die Tests bespricht er nachträglich im PR.

## Dem Builder überlassen

Genaues Drehbuch und Takt, Wortlaut der Texte, Gestaltung des Bands im Rahmen
des bestehenden `Theme`, welche Einstellungszeilen in der Demo ausgeblendet
werden.

## Konfliktvermeidung mit `feat/push`

Push Teil 3 ändert später `AppModel.swift`, `KubePulseApp.swift`,
`Localizable.xcstrings`, `AppModelTests.swift` und die App-Store-Angaben.
Demo-Code daher möglichst in neue Dateien; in `AppModel.swift` nur, was
zwingend ist; neue Tests in eigener Datei (`DemoTests.swift`).
