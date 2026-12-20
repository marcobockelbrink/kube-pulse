# Ereignis-Log für Android – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Android bekommt den Verlauf (Farbwechsel, Knoten-Ereignisse, App-Ereignisse, Marken) vollständig und gleich wie iOS.

**Architecture:** Die iOS-Regeln (`apps/ios/KubePulseKit/Sources/KubePulseKit/EventLog.swift`) kommen als reiner Kotlin-Kern nach `apps/android/core` (`…core.eventlog`). Gemeinsame JSON-Vektoren unter `testdata/eventlog/` belegen gleiches Verhalten auf iOS und Android. Die App hängt den Abruf von `ListEvents`, die App-Ereignisse, die verschlüsselte Ablage und die Compose-Ansicht an.

**Tech Stack:** Kotlin (JVM-Modul `core`, Android-App `app`, Compose, Robolectric), Swift Testing (KubePulseKit), gRPC/protobuf (schon generiert).

**Spec:** `docs/superpowers/specs/2026-12-20-android-event-log-design.md`

## Global Constraints

- Maßstab ist iOS auf main 0eeafb5: `EventLog.swift`, `EventLogView.swift`, `AppModel.swift` (`recordEvents`, `refreshEvents`, der History-Abruf um Zeile 1790–1870) und `docs/app-ios.md` („Verlauf“). Wo dieser Plan schweigt, gilt das iOS-Verhalten.
- Grenzen je Cluster: 200 Farbwechsel, 100 App-Ereignisse, 100 Knoten-Einträge, 7 Tage. Feldlänge 253, Grund 64, 20 Gründe je Meldung, 60 nach dem Zusammenführen, Rest höchstens 999 999 999. Replika-Fenster 120 s, Zukunft höchstens 300 s, `mergedAt` ohne andere Änderung höchstens alle 600 s speichern. ID-Länge höchstens 64.
- Abruf: höchstens einmal je 60 s, nur im Vordergrund. Der erste Abruf je Vordergrund-Sitzung holt alles und ist erst nach erfolgreichem Zusammenführen „ganz geholt“. Danach `since = newestAgentChange − 120 s`. Ziehen zum Aktualisieren holt alles, nie parallel. Fehler bleiben still. **Immer `include_node_events = true`.** Bei Einladungs-Geräten ohne Token.
- Texte DE/EN wortgleich aus `apps/ios/KubePulse/Localizable.xcstrings`. Die Standardsprache in `res/values` ist Englisch, Deutsch steht in `res/values-de`.
- Kein Logging von Einträgen. Keine Tokens, Zertifikate oder Gerätedaten im Verlauf. Die Ablage liegt per `SecureFile` in `filesDir` und ist vom Backup ausgenommen (das gilt schon).
- `core` bekommt keine Protobuf-Abhängigkeit.
- Test zuerst: je Verhalten ein Test, rot aus dem richtigen Grund, dann grün. Android prüft mit `make -C apps/android check`, iOS mit `swift test --skip KubePulseKitE2ETests` (in `apps/ios/KubePulseKit`) und `make -C apps/ios check`. Der bekannte Wackel-Test `ModelHostTest.buildsOffTheCallerAndQueuesActionsInOrder` wird einmal neu gestartet.
- Nie ein Cluster, nie kubectl, nichts auf einem echten Handy installieren. Kein Push ohne den Koordinator.

## Review Focus

1. Antworten von zwei Replikas kommen abwechselnd mehrmals hintereinander. Der Verlauf wächst nicht und speichert nicht erneut (gleiche Antwort ⇒ kein `save`). Test in Task 2.
2. Die Geräteuhr springt zurück oder vor. Agent-Einträge mit Zeit über 300 s in der Zukunft verhalten sich wie auf iOS (Vektor in Task 1), und die 7-Tage-Grenze verliert keine `agentHistoryStart`-Marke mit jüngerem `mergedAt` (Vektor in Task 1).
3. Die Ablage-Datei ist kaputt oder kann nicht entschlüsselt werden. Der Verlauf startet leer, überschreibt die Datei nicht vor der ersten echten Änderung, und die App stürzt nicht ab. Test in Task 3.
4. Ein Cluster wird während eines laufenden Abrufs entfernt. Danach steht kein Eintrag dieses Clusters im Verlauf außer `clusterRemoved`. Test in Task 4.
5. Ein alter Agent kennt `include_node_events` nicht oder antwortet mit `UNIMPLEMENTED`. Farbwechsel kommen weiter an, und ein Fehler bleibt still. Test in Task 4.

---

### Task 1: Kotlin-Kern `EventLog` und gemeinsame Vektoren

**Files:**
- Create: `apps/android/core/src/main/kotlin/io/github/marcobockelbrink/kubepulse/core/eventlog/LogEntry.kt`, `EventLog.kt`, `AgentEvent.kt`
- Create: `testdata/eventlog/merge.json` (oder mehrere Dateien, ein Fall je Objekt)
- Test: `apps/android/core/src/test/kotlin/io/github/marcobockelbrink/kubepulse/core/eventlog/EventLogTest.kt`, `EventLogVectorsTest.kt`
- Test (iOS): `apps/ios/KubePulseKit/Tests/KubePulseKitTests/EventLogVectorTests.swift` (liest dieselben Vektoren, Muster `DPoPTests.swift:20`)

**Interfaces:**
- Produces:
  - `enum class LogKind` mit den 18 Arten aus der Spec und den Eigenschaften `isAgent` und `isNode`.
  - `data class LogEntry(id: String, clusterId: UUID, time: Instant, kind: LogKind, from: Light? = null, to: Light? = null, reasons: List<String> = emptyList(), mergedAt: Instant? = null)`. `Light` kommt aus `core/Light.kt`.
  - `data class AgentEvent(id: String, time: Instant, from: Light?, to: Light?, reasons: List<String>, node: AgentNodeChange?)` und `data class AgentNodeChange(kind: String, name: String, reason: String)`. Das ist der proto-freie Eingabetyp. Die Gründe sind schon gesäubert und gebaut, siehe Task 4: Die Abbildung von Gründen gehört nach `core` (`EventLog.reasons(...)`), damit die Vektoren sie mit prüfen.
  - `data class AgentHistory(events: List<AgentEvent>, recordingSince: Instant?, coveredSince: Instant?, truncatedBefore: Instant?)`.
  - `interface EventLogStore { fun load(): List<LogEntry>; fun save(entries: List<LogEntry>) }`.
  - `class EventLog(store: EventLogStore, now: () -> Instant = Instant::now, maxAgentEntries: Int = 200, maxAppEntries: Int = 100, maxAge: Duration = 7.days)` mit:
    - `suspend fun entries(cluster: UUID?): List<LogEntry>`
    - `suspend fun record(kind: LogKind, cluster: UUID)`
    - `suspend fun merge(cluster: UUID, history: AgentHistory)`
    - `suspend fun newestAgentChange(cluster: UUID): Instant?`
    - `suspend fun removeCluster(cluster: UUID)`
    - `suspend fun wipe()`

    Thread-sicher per `Mutex`, so wie `actor EventLog` auf iOS.
  - `object EventLogText` gehört **nicht** hierher, Texte kommen in Task 5.

- [ ] **Step 1: Write the failing tests.**
  - `EventLogTest` deckt diese Verhaltensfälle ab:
    - `recordKeepsNewestFirst`
    - `appEntriesCappedAt100PerCluster`
    - `colorChangesCappedAt200`
    - `nodeEntriesCappedAt100AndDoNotEvictColorChanges`
    - `olderThan7DaysDropped`
    - `removeClusterKeepsOnlyClusterRemoved`
    - `wipeEmptiesStore`
    - `neverSavesBeforeLoad`
  - Die Vektoren stehen in `testdata/eventlog/merge.json`, Format je Fall: `{name, now, before:[LogEntry-JSON], histories:[{events:[…], recording_since, covered_since, truncated_before}], after:[LogEntry-JSON], saves:int}`. Die Fälle:
    - zwei Replikas, gleicher Wechsel, verschiedene Gründe ⇒ ein Eintrag mit Vereinigung;
    - über 60 Gründe ⇒ Kürzung mit `+N`;
    - dieselbe Antwort zweimal ⇒ `saves` unverändert;
    - Node-Dublette innerhalb von 120 s ⇒ ein Eintrag, außerhalb ⇒ zwei;
    - eine unbekannte Node-Art ⇒ `nodeChanged`;
    - `recording_since` nach dem letzten Abruf ⇒ `historyGap`;
    - dieselbe Lage mit `covered_since` davor ⇒ keine Lücke;
    - `truncated_before` ohne Lücke ⇒ `historyTruncated`;
    - eine Agent-Zeit 10 min in der Zukunft;
    - Steuer-, Format- und Bidi-Zeichen (U+202E, U+200B, U+061C, U+FEFF) in Namen und Gründen;
    - eine Feldlänge über 253.

  Die Erwartungen leiten sich aus dem heutigen iOS-Code ab: Den Vektor zuerst in Swift laufen lassen (Step 2).
- [ ] **Step 2: Run the iOS vector test first.** Command: `cd apps/ios/KubePulseKit && swift test --skip KubePulseKitE2ETests --filter EventLogVector`. Expected: PASS against the unchanged iOS code. If iOS fails a case, do not change the expectation to fit; check `EventLog.swift`, decide whether iOS or the vector is wrong, and record that in the report.
- [ ] **Step 3: Run the Kotlin tests.** Command: `cd apps/android && ./gradlew --no-daemon :core:test --tests '*eventlog*'`. Expected: FAIL (compile error, API missing).
- [ ] **Step 4: Implement** `LogEntry`, `AgentEvent`, `EventLog` and `EventLog.clean` / `EventLog.reasons` 1:1 nach `EventLog.swift`: `sameChange`, `sameNodeChange`, `mergedReasons`, `split`, `remainder`, `stuckParts`, `bounded`, `clean(scalars:)`. Die Säuberung entfernt die Kategorien Cc, Cf, Zl, Zp, Cs, Co und Cn wie `EventLog.clean`.
- [ ] **Step 5: Run.** `./gradlew --no-daemon :core:test` und `swift test --skip KubePulseKitE2ETests`, beide PASS.
- [ ] **Step 6: Commit** `feat(android): Ereignis-Log-Kern mit gemeinsamen Vektoren`.

### Task 2: Zusammenführen ohne unnötiges Speichern

Dieser Task gehört zur Review-Fokus-Zeile 1. Er ist nicht mit Task 1 zusammengelegt, weil hier das Speicherverhalten über viele Runden geprüft wird.

**Files:** Test `…/core/eventlog/EventLogMergeRoundsTest.kt`; Modify `EventLog.kt` falls nötig.
**Interfaces:** Consumes Task 1.
- [ ] **Step 1: Test** `alternatingReplicasTenRoundsSavesOnce`. Zwei feste `AgentHistory`-Antworten A und B laufen abwechselnd 10-mal durch `merge`. Danach ist die Zahl der Einträge gleich wie nach der ersten A+B-Runde, und der Fake-Store zählt höchstens 2 `save`-Aufrufe, plus die `mergedAt`-Speicherungen nur, wenn die Uhr um mindestens 600 s vorgestellt wird.
- [ ] **Step 2: Run, expect FAIL** falls Task 1 bei unveränderten Daten speichert, sonst PASS als Absicherung (im Bericht vermerken).
- [ ] **Step 3: Fix** in `EventLog.merge`: `commit` nur bei echter Änderung.
- [ ] **Step 4: Commit** `test(android): Verlauf speichert bei gleicher Antwort nicht erneut`.

### Task 3: Ablage in `SecureFile`

**Files:**
- Create: `apps/android/app/src/main/kotlin/io/github/marcobockelbrink/kubepulse/store/EventLogFile.kt`
- Test: `apps/android/app/src/test/kotlin/…/store/EventLogFileTest.kt`

**Interfaces:**
- Produces: `class EventLogFile(file: SecureFile) : EventLogStore`. Die JSON-Kodierung macht `org.json` oder das, was `ClusterRepository` schon nutzt; Zeiten als ISO-8601.
- Dazu `fun AppGraph.eventLog(): EventLog`: eine Instanz je Prozess, Datei `filesDir/event_log.bin`.

- [ ] **Step 1: Tests**
  - `roundTrip`
  - `corruptFileLoadsEmptyAndIsNotOverwrittenUntilChange`: kaputte Bytes; `load()` ist leer; die Datei bleibt byte-gleich, bis `record` aufgerufen wird.
  - `undecryptableLoadsEmpty`
  - `fileLivesInExcludedBackupDomain`: Der Pfad liegt unter `context.filesDir`, und `data_extraction_rules.xml` schließt die Domain `file` aus.
- [ ] **Step 2: Run, expect FAIL** (compile).
- [ ] **Step 3: Implement.** Ein Lesefehler ergibt eine leere Liste. `save` schreibt atomar über `SecureFile.write`.
- [ ] **Step 4: Run** `./gradlew --no-daemon :app:testDebugUnitTest --tests '*EventLogFile*'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(android): Verlauf verschlüsselt ablegen`.

### Task 4: Abruf und App-Ereignisse im `AppModel`

**Files:**
- Modify: `apps/android/app/src/main/kotlin/…/agent/GrpcPulseSource.kt` (oder die Datei, in der die Pulse-Aufrufe hängen). Neu ist `suspend fun listEvents(since: Instant?, accessToken: String?): AgentHistory`, immer mit `setIncludeNodeEvents(true)`. Für Einladungs-Geräte ohne Token, wie `Enroller.kt:209`.
- Modify: `…/agent/PulseMapper.kt`. Neu ist `fun PulseOuterClass.ListEventsResponse.toHistory(): AgentHistory`. Gründe aus Pulse-Feldern wie iOS `EventLog.reasons(of:)` (Nodes, crashende Pods `ns/pod (N×)`, hängende Pods `ns/pod [Grund]`, `+N`). Die Node-Art geht als Rohtext durch, die Zuordnung zu den Arten macht `core`.
- Modify: `…/model/AppModel.kt`.
  - Neu ist `val events: StateFlow<List<LogEntry>>`. Es enthält nur bekannte Cluster plus `clusterRemoved`, wie `refreshEvents` auf iOS.
  - Die App-Ereignisse kommen an diese Stellen:
    - Hinzufügen ⇒ `clusterAdded`, `deviceEnrolled`;
    - Erneuern ⇒ `deviceRenewed`;
    - Zustandswechsel ⇒ `connectionLost` (nur wenn vorher live), `loginRequired`, `notAuthorized`, `connectionRestored`;
    - Entfernen ⇒ `removeCluster` plus `record(clusterRemoved)`.
  - Abruf nach den Global Constraints. Alle Log-Operationen laufen nacheinander (eine Coroutine-Queue wie `logOp` auf iOS).
  - `refresh()` holt alles.
- Test: `apps/android/app/src/test/kotlin/…/model/AppModelEventLogTest.kt`; `AgentHistoryMapperTest.kt`.

**Interfaces:**
- Consumes: Task 1 (`EventLog`, `AgentHistory`) und Task 3 (`EventLogFile`).
- Produces: `AppModel.events`, `AppModel.refreshEvents()` und den Test-Fake `FakePulseSource.history` (bestehenden Fake erweitern).

- [ ] **Step 1: Tests**
  - `listEventsAlwaysAsksForNodeEvents`
  - `firstFetchPerForegroundIsFull`, danach `sinceIsNewestMinus2Min`
  - `atMostOncePerMinute`
  - `pullToRefreshFetchesFullNeverParallel`
  - `failedFetchSilentAndNotMarkedFull`
  - `addClusterRecordsAddedAndEnrolled`
  - `renewRecordsRenewed`
  - `connectionLostOnlyAfterLive`
  - `retryDoesNotRepeatLoginRequired`
  - `removeDuringFetchLeavesOnlyClusterRemoved` (Review-Fokus 4)
  - `oldAgentUnimplementedStaysSilent` (Review-Fokus 5)
  - `inviteDeviceSendsNoToken`
  - Im Mapper-Test: Gründe für Nodes, crashende und hängende Pods und `+N` gleich wie iOS (dieselben Beispielwerte wie iOS `EventLogTests`).
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `./gradlew --no-daemon :app:testDebugUnitTest`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(android): Verlauf abrufen und App-Ereignisse aufzeichnen`.

### Task 5: Ansicht, Texte, Demo

**Files:**
- Create: `apps/android/app/src/main/kotlin/…/ui/EventLogScreen.kt` (alle Cluster oder einer) und `EventLogRow`.
- Modify: `OverviewScreen.kt` (Knopf „Verlauf“), `DetailScreen.kt` (die letzten 5 und „Alle anzeigen“), `KubePulsRoot.kt` (Navigation), `Texts.kt`, `res/values/strings.xml`, `res/values-de/strings.xml` und die Demo-Daten in `core/demo` (Verlauf wie iOS-Demo, Knoten-Ereignisse eingeschlossen).
- Test: `ScreensTest.kt` (Robolectric) und `TextsTest.kt`.

**Interfaces:** Consumes `AppModel.events` und `LogEntry`.
- Zeilen, Symbole, Farben und Texte folgen `EventLogView.swift`, alle Arten und Marken inbegriffen.
- Leere Liste: iOS-Text. Jede Zeile ist für TalkBack ein einziger Eintrag (Zeit, Cluster, Ereignis).
- [ ] **Step 1: Tests**
  - `historyButtonOpensAllClusters`
  - `detailShowsLast5AndShowAll`
  - `everyKindHasDeAndEnText` (DE und EN wortgleich zu `Localizable.xcstrings`, Schlüssel der iOS-Texte im Test aufgeführt)
  - `rowIsOneAccessibilityNode`
  - `demoHasNodeEvents`
- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `make -C apps/android check`. Expected: BUILD SUCCESSFUL.
- [ ] **Step 5: Commit** `feat(android): Verlauf anzeigen`.

### Task 6: Doku, Gesamtprüfung, PR

- [ ] `docs/app-android.md` bekommt den Abschnitt „Verlauf“ wie `docs/app-ios.md`. Den Satz „Android hat kein Ereignis-Log“ aus README und `docs/architecture.md` (DE/EN) streichen und durch die Parität ersetzen.
- [ ] Alle Prüfungen mit `set -o pipefail`: `make -C apps/android check`, `swift test --skip KubePulseKitE2ETests`, `make -C apps/ios check` und `go test -count=1 ./...` (der Go-Test prüft `testdata`, falls er sie liest).
- [ ] `code-reviewer` über den Branch, `sicherheits-review` (Ablage, Backup, Logging, Säuberung).
- [ ] PR per `gh pr create`, nach grüner CI per Squash mergen. Kein Tag, kein Release, kein Upload.
