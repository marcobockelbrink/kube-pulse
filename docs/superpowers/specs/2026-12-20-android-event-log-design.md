# Ereignis-Log für Android

Stand: 20.12.2026 · freigegeben von Marco („A“, „ja los.. mach weiter mit Weg 1“)

## Warum

iOS und Android sollen den gleichen Funktionsumfang haben. Den Verlauf gibt es nur auf iOS. Deshalb
sieht man auf Android weder die Farbwechsel des Agenten mit ihren Gründen noch die neuen
Knoten-Ereignisse aus PR #136 (verschwunden, entfernt, beigetreten) noch die Ereignisse der App
(Verbindung verloren, Anmeldung nötig …). Ein Cluster, der nachts kurz rot war, hinterlässt auf
Android keine Spur.

## Ziel

Android bekommt den Verlauf **vollständig wie iOS, in einem Schritt** (Marco: „A“). Verhalten,
Grenzen und Texte (DE/EN) sind gleich. Maßstab ist der Stand auf main (iOS `EventLog.swift`,
`EventLogView.swift`, `AppModel` und `docs/app-ios.md`, Abschnitt „Verlauf“).

**Nicht-Ziele**
- Am Agent, am Relay und am Protokoll ändert sich nichts. `ListEvents` mit `include_node_events`
  gibt es schon.
- Kein neues Verhalten auf iOS. iOS bekommt nur den gemeinsamen Vektortest (siehe unten) und
  Korrekturen, falls der Vektor eine Abweichung zeigt.
- Kein Verlauf im Hintergrund, kein Push aus dem Verlauf, kein Export.

**Anti-Ziele (wäre ein Fehlschlag, auch wenn es läuft)**
- Android führt Replikas anders zusammen als iOS: doppelte Einträge, verlorene Gründe oder andere
  Kürzungen.
- Der Verlauf verrät Tokens, Zertifikate oder Gerätedaten, landet im Backup oder wird ins Log
  geschrieben.
- Viele Knoten-Ereignisse verdrängen Farbwechsel oder App-Ereignisse.

## Ansätze

1. **iOS-Logik nach Kotlin übertragen, mit gemeinsamen Testfällen (gewählt).** Die Regeln liegen in
   `apps/android/core` (rein, ohne Android-Abhängigkeit). Die Fälle stehen als JSON-Vektoren unter
   `testdata/eventlog/`, und iOS und Android prüfen beide dagegen. Der Vorteil: Gleichheit ist
   belegt. Der Nachteil: etwas mehr Arbeit, und iOS bekommt einen weiteren Test.
2. Übertragen ohne gemeinsame Testfälle: schneller, aber Abweichungen fallen nicht auf. Verworfen.
3. Das Zusammenführen in den Agent verlegen: ändert Agent und iOS, und alte Agents brauchen
   trotzdem den App-Weg. Verworfen.

## Was gebaut wird

### Kern (`apps/android/core`, Paket `…core.eventlog`)
Er bildet `EventLog` und `LogEntry` von iOS ab:
- **Einträge**
  - Arten wie iOS: `colorChange`, `clusterAdded`, `clusterRemoved`, `deviceEnrolled`,
    `deviceRenewed`, `loginRequired`, `notAuthorized`, `connectionLost`, `connectionRestored`,
    `agentHistoryStart`, `historyGap`, `historyTruncated`, `nodeLost`, `nodeRemovedAutoscaler`,
    `nodeRemovedMaintenance`, `nodeRemoved`, `nodeJoined`, `nodeChanged`.
  - Felder: `id`, `clusterId`, `time`, `kind`, `from`, `to`, `reasons`, `mergedAt`.
- **Grenzen je Cluster**
  - 200 Farbwechsel, 100 App-Ereignisse und 100 Knoten-Einträge. Keine Gruppe verdrängt eine
    andere.
  - Höchstens 7 Tage alt, neueste zuerst.
  - Feldlängen und Säuberung wie iOS: höchstens 253 Zeichen je Feld, 64 je Grund, 20 Gründe je
    Meldung, 60 nach dem Zusammenführen, `+N`-Rest. Entfernt werden Steuer-, Format- und
    Trennzeichen.
- **Zusammenführen der `ListEvents`-Antworten**
  - Dieselbe Änderung kommt von mehreren Replikas: gleicher Cluster, gleiche Farben (bei Knoten
    gleiche Art und gleicher Name), höchstens 120 s Abstand.
  - Der frühere Eintrag bleibt und nimmt die Gründe auf, die nur die andere Replika sah.
  - Als Pod gilt nur, was ein `/` enthält.
  - Dieselbe Antwort ein zweites Mal ändert nichts und wird nicht erneut gespeichert.
- **Marken**
  - `agentHistoryStart`: „Agent-Verlauf seit“ (`recording_since`), dazu `mergedAt`. Ohne andere
    Änderung wird sie höchstens alle 10 Minuten gespeichert.
  - `historyGap`: Der Agent zeichnet erst seit einem Zeitpunkt nach dem letzten Abruf auf. Wie
    auf iOS fließt `covered_since` ein: Deckt eine andere Replika den Zeitraum ab, entsteht keine
    Lücke. `historyTruncated` wird nur geprüft, wenn keine Lücke vorliegt. Die Vektoren decken das
    ab.
  - `historyTruncated`: Der Agent hat ältere Einträge verworfen (`truncated_before`).
- **Zeitsprünge:** Agent-Zeiten, die mehr als 300 s in der Zukunft liegen, behandelt Kotlin wie
  iOS.
- **Abbildung von Protokoll auf Eintrag** (Festlegung von mir: `core` hat keine
  Protobuf-Abhängigkeit, deshalb nimmt der Kern einen einfachen Kotlin-Eingabetyp an; die
  Umsetzung von Proto auf diesen Typ liegt in `app` neben `PulseMapper`)
  - `PulseEvent` wird zu einem Eintrag: Farben, Gründe und `node_event`.
  - Ein Node-Ereignis wird je nach Art zu `nodeLost`, `nodeRemovedAutoscaler`,
    `nodeRemovedMaintenance`, `nodeRemoved` oder `nodeJoined`. Eine unbekannte Art wird
    `nodeChanged`.
- **Weitere Aufrufe:** `entries(cluster)`, `record(kind, cluster)`, `newestAgentChange(cluster)`,
  `removeCluster` und `wipe`.
- **Ablage:** über eine Schnittstelle `EventLogStore` (`load`/`save`). Der Kern schreibt nach jeder
  Änderung, aber nie, bevor er den Bestand gelesen hat.

### Gemeinsame Testfälle (`testdata/eventlog/*.json`)
- Jeder Vektor besteht aus: vorhandener Verlauf, eine oder mehrere `ListEvents`-Antworten (Events
  als JSON, nicht als Proto-Binärdaten), die Uhrzeit und der erwartete Verlauf danach.
- **Abgedeckt sind mindestens:**
  - zwei Replikas mit gleichem Wechsel und verschiedenen Gründen;
  - über 60 Gründe nach dem Zusammenführen samt `+N`;
  - eine Knoten-Replika-Dublette;
  - die Grenzen von 100 Knoten- und 200 Farbwechsel-Einträgen;
  - die 7-Tage-Grenze;
  - Lücke und Abschneiden;
  - eine Agent-Zeit in der Zukunft;
  - Steuer-, Format- und Bidi-Zeichen;
  - eine unbekannte Node-Art.
- iOS (KubePulseKit) und Android (core) lesen dieselben Dateien. Die Vektoren werden auf Grundlage
  des heutigen iOS-Verhaltens geschrieben. Zeigt iOS dabei einen eigenen Fehler, wird er behoben und
  im PR genannt.

### App (`apps/android/app`)
- **Abruf**
  - Bei verbundener App höchstens einmal pro Minute und nur im Vordergrund.
  - Der erste Abruf jeder Vordergrund-Sitzung holt den ganzen Verlauf, damit eine Lücke erkannt
    wird. Danach kommen nur Wechsel ab dem jüngsten gespeicherten, mit 2 Minuten Überlappung. Ein
    fehlgeschlagener Abruf bleibt still. Als „ganz geholt“ zählt eine Sitzung erst nach einem
    erfolgreichen Zusammenführen (wie `fullFetched` auf iOS).
  - **Immer mit `include_node_events = true`.**
  - Ziehen zum Aktualisieren holt den ganzen Verlauf, nie parallel zu einem laufenden Abruf.
  - Bei Einladungs-Geräten so wie iOS: ohne Token.
- **App-Ereignisse:** dieselben Stellen wie auf iOS.
  - Beim Hinzufügen eines Clusters: `clusterAdded` und `deviceEnrolled`.
  - Beim Erneuern des Geräts: `deviceRenewed`.
  - Beim Wechsel des Verbindungszustands: `connectionLost` (nur wenn vorher live),
    `loginRequired`, `notAuthorized` und `connectionRestored`. Nur echte Zustandswechsel zählen,
    nicht jeder Wiederholungsversuch.
  - Beim Entfernen eines Clusters wird sein Verlauf gelöscht, bis auf den Eintrag
    `clusterRemoved` ohne Namen. Der bleibt 7 Tage.
- **Ablage**
  - Eine Datei, verschlüsselt über `SecureFile` wie bei den Clustern.
  - Vom Backup ausgenommen: `allowBackup="false"` steht schon im Manifest, und die
    Datenregeln schließen `filesDir` aus. Ein Test belegt, dass die Datei dort liegt.
  - Eine frische Installation beginnt leer: Android löscht beim Deinstallieren die privaten
    Dateien, anders als die iOS-Keychain.
  - Ist die Datei unlesbar, startet der Verlauf leer und überschreibt sie nicht vor der ersten
    echten Änderung.
- **Ansicht (Compose)**
  - In der Übersicht ein Knopf „Verlauf“ für alle Cluster, neueste oben.
  - Im Detail eines Clusters die letzten 5 Einträge und „Alle anzeigen“.
  - Zeilen, Texte, Farben und Symbole folgen `EventLogView.swift`. Die DE/EN-Texte werden
    wortgleich aus `Localizable.xcstrings` übernommen.
- **Demo:** Die Demo-Cluster haben einen Verlauf wie auf iOS, Knoten-Ereignisse eingeschlossen.
- **Barrierefreiheit:** Jede Zeile wird als ein Eintrag vorgelesen, mit Zeit, Cluster und
  Ereignis.

### Doku
- `docs/app-android.md` bekommt einen Abschnitt „Verlauf“ wie iOS.
- README und `docs/architecture.md`: Den Satz „Android hat kein Ereignis-Log“ streichen.

## Grenzen
- Wie iOS: Der Verlauf liegt nur auf diesem Gerät. Was vor der Installation oder vor einem
  Agent-Neustart passierte, fehlt, und die App vermerkt dann eine Lücke.
- Ein Bildschirmfoto gibt es nur, wenn ein passendes Android-Gerät bereitsteht. Robolectric-Tests
  decken die Ansicht ab.

## Dem Builder überlassen
- Kotlin-Struktur, Namen und Dateiaufteilung im Rahmen der bestehenden Muster: `NodeLifecycle`,
  `Certs` und `PulseMapper`.
- Wie der Abruf in `AppModel` und `ModelHost` hängt, solange die Abrufregeln oben gelten.
- Das genaue JSON-Format der Vektoren, solange beide Plattformen es lesen.
