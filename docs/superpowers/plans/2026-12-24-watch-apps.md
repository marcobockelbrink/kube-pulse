# Kube Pulse auf der Apple Watch: Umsetzungsplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die Apple Watch zeigt auf dem Zifferblatt und in einer kleinen App, welche Cluster kaputt sind und was.

**Architecture:** Die Uhr liest die Ampelfarbe selbst beim Relay, mit einem abgeleiteten Schlüssel, der nur lesen darf.
Namen und Fehlertexte schickt das iPhone per WatchConnectivity. Die Rechenlogik der Widgets wandert in ein Ziel ohne gRPC
(`KubePulseCore`), das iPhone und Uhr gemeinsam nutzen. Relay und Agent bekommen ein Feld für „Update läuft“.

**Tech Stack:** Go (Relay, Agent), Swift 6.2/SwiftUI, WidgetKit, WatchConnectivity, watchOS 26, XcodeGen; Kotlin nur für das neue Feld.

**Spec:** `docs/superpowers/specs/2026-12-24-watch-apps-design.md`

**Nicht in diesem Plan:** die Wear-OS-App. Sie bekommt einen eigenen Plan, wenn die Apple-Watch-App steht. Relay, Agent und
das Android-Widget sind danach schon vorbereitet.

## Global Constraints

- Reihenfolge: Versuch → Relay → Agent → Handy-Apps und Uhr. Je Task ein PR, sofern nicht anders genannt. Nichts ausrollen ohne „roll aus“.
- Leseschlüssel = `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`; gilt nur für `GET /v1/clusters/{c}/state/{d}`.
- Nie auf die Uhr: `subscribe_key`, `detail_key`, Zertifikate, Anmelde-Tokens. Kein Schlüssel und kein Fehlertext in Logs.
- Ein Stand und ein Fehlertext gelten höchstens 3600 s. Danach Grau bzw. kein Text.
- Problem = Rot oder Gelb. Blau, wenn ein Update läuft und der Cluster nicht rot ist. Das Zifferblatt nennt nie Namen und nie Beispiele der Demo.
- Übertragenes trägt `epoch` (je Installation des iPhones) und `seq` (steigend).
- Höchstens 5 Fehler je Cluster, danach „+N weitere“. Texte deutsch und englisch.
- Mindestversion watchOS 26.0. Keine neuen Abhängigkeiten.
- Je Verhalten erst ein Test, der fehlschlägt. Vor jedem PR `code-reviewer` und `sicherheits-review`, danach Codacy.

## Review Focus

1. Uhr neu installiert oder gewechselt, das iPhone hat das Übertragene schon gelöscht → die Uhr fordert den Stand neu an (Task 5).
2. Cluster am Handy entfernt, während die Uhr aus ist → verschwindet beim nächsten Kontakt samt Schlüssel (Tasks 5 und 6).
3. Alte Fehlertexte, Relay meldet inzwischen Grün → kein Fehlertext (Task 4).
4. Relay älter als die App (`401`) → Stand vom Handy, keine Fehlermeldung, kein Dauerfeuer (Task 6).
5. Zwei Agent-Replikas, nur eine sieht das Update → Blau, solange eine lebende es meldet (Task 1).

---

### Task 0: Versuch an der echten Uhr (Wegwerf-Code, kein PR)

Braucht Marco mit iPhone und Apple Watch. Der Code liegt außerhalb des Repos in `~/kube-pulse-dev/watch-spike/`.

- [ ] **Vorab ohne Code:** watchOS-Version der Uhr notieren (nötig: 26). Mit TestFlight 1.5, „Details mitsenden“ an und
  gesperrtem iPhone am docker-lab einen Pod abstürzen lassen (Gelb am Handy an): Steht auf der Uhr der entschlüsselte Text?
- [ ] **Kleine App mit Uhr-Teil bauen:** drei Knöpfe am iPhone für lokale Mitteilungen der Arten A und B, Uhr-App mit
  `willPresent`, das Art B unterdrückt, eine Complication, die ihre letzte Ladezeit zeigt, und ein Knopf auf der Uhr, der per
  `sendMessage` am iPhone eine Mitteilung auslöst.
- [ ] **Messen:** (1) Lässt sich B von der Uhr fernhalten, bei Uhr-App zu und offen? (2) Wo erscheint „ansehen“, mit iPhone
  gesperrt und entsperrt? (3) Wie oft lädt die Complication in 4 Stunden Tragen?
- [ ] **Ergebnis** in den Entwurf unter „offene Punkte“ eintragen und Marco zeigen. Folgen:
  - (1) nein → Task 5 lässt die Mitteilungs-Auswahl weg und zeigt den Verweis auf die Watch-App von Apple.
  - (2) nur auf der Uhr → Task 7 nutzt allein Handoff.
  - (3) seltener als einmal je Stunde → anhalten, Marco entscheidet: Das Zifferblatt wäre oft grau.

### Task 1: Relay (PR `feat/watch-relay`)

**Files:**
- Modify: `internal/pushproto/pushproto.go`, `internal/pushproto/sleep.go`, `testdata/push/vectors.json` (Generator in `pushproto_test.go`)
- Modify: `internal/relay/pushapi/handler.go`, `internal/relay/notify/notify.go`
- Modify: `docs/relay.md` (deutsch und englisch), `docs/relay-openapi.yaml`
- Test: `internal/pushproto/pushproto_test.go`, `internal/relay/notify/notify_test.go`, `internal/relay/pushapi/state_status_test.go`

**Interfaces (Produces):**
- `func StateReadKey(subscribeKey []byte, deviceID string) []byte`; Testvektor `state_read_key` mit `device_id` und `key` (Hex)
- `StatusReport.Updating bool` und `ClusterState.Updating bool`, beide `json:"updating,omitempty"`
- `Notifier.Report(clusterID, replica, status, details string, updating bool)`, `Notifier.Updating(clusterID string) bool`

- [ ] **Tests schreiben:** `TestStateReadKeyVector`. `TestStateAcceptsReadKey`: 200 mit dem abgeleiteten Schlüssel, weiter 200 mit dem
  `subscribe_key`. `TestReadKeyIsReadOnly`: `PUT`/`DELETE` Anmeldung, `PUT`/`DELETE` Schlafzeit, anderes Gerät, anderer Cluster und
  `GET …/settings` → 401. `TestStateUpdating`: Bericht mit `updating` → im Stand wahr; nächster Bericht ohne → Feld fehlt; nach 20 min
  ohne Meldung → fehlt. `TestUpdatingAnyLiveReplica`: A mit, B ohne → wahr. `TestUpdatingNeverPushes`: Grün, dann Grün mit
  `updating` → kein Push.
- [ ] **Rot zeigen:** `go test -count=1 ./internal/pushproto ./internal/relay/...`
- [ ] **Umsetzen:** Nur die Route `state` nimmt den zweiten Schlüssel. `deviceRequest` bleibt für alle anderen unverändert.
- [ ] **Doku:** Feld, Leseschlüssel, was er verrät und dass er sich nicht einzeln sperren lässt.
- [ ] **Grün:** `go test -count=1 ./... && go vet ./...`; Commit `feat(relay): Leseschlüssel für den Stand und „Update läuft“`.

### Task 2: Agent (PR `feat/watch-agent`)

**Files:**
- Modify: `internal/push/reporter.go`, `docs/architecture.md`; Test: `internal/push/reporter_test.go`

**Interfaces:** Consumes: `StatusReport.Updating`.

- [ ] **Tests schreiben:** `TestReportCarriesUpdating`: `PlatformUpdate != nil` und nicht rot → wahr, auch wenn Gelb gemeldet wird; rot →
  fehlt; kein Update → fehlt. `TestUpdatingStartAndEndAreReported`: Beginn und Ende lösen sofort einen Bericht aus, auch bei gleicher
  Farbe. `TestOldRelayRejectsUpdating`: Antwort 400 → derselbe Bericht ohne `updating`, Status und alle Hinweise kommen an; der
  nächste Versuch mit `updating` folgt nach derselben Wartezeit wie bei abgelehnten Hinweisarten.
- [ ] **Rot zeigen:** `go test -count=1 ./internal/push`
- [ ] **Umsetzen:** Bei einer Ablehnung wird `updating` vor allen Hinweisarten weggelassen.
- [ ] **Grün:** ganze Go-Suite, `-race` für `internal/push`; Commit `feat(agent): laufendes Plattform-Update melden`.

### Task 3: Gemeinsamer Kern für iOS (PR `refactor/kubepulse-core`)

**Files:**
- Modify: `apps/ios/KubePulseKit/Package.swift` (Ziel und Produkt `KubePulseCore`, Plattform `.watchOS(.v26)`)
- Move nach `Sources/KubePulseCore/`: `WidgetStatus.swift`, `SleepSchedule.swift`, `SecureStore.swift`, die Aufzählung `Light` samt
  `clockSkewToleranceSeconds` aus `Light.swift`, `RelaySignature`, `PushNotice.isClusterID`
- Create: `Sources/KubePulseCore/RelayStateClient.swift`, `Sources/KubePulseKit/Exports.swift` (`@_exported import KubePulseCore`)

**Interfaces (Produces):**
- `public struct RelayStateClient: Sendable { public func state(relayURL: URL, clusterID: String, deviceID: String, key: Data) async throws(PushError) -> ClusterRelayState }`
  mit Größengrenze, ohne Weiterleitungen und mit einmaligem Neuversuch bei `409 replayed`; `RelayClient.state` ruft sie auf.
  `PushError` zieht mit um.

- [ ] **Vorher grün:** `make -C apps/ios test-kit`, Anzahl der Tests notieren.
- [ ] **Umziehen:** Kein Verhalten ändern. Was nur im Paket gebraucht wird, bekommt `package` statt `public`.
- [ ] **Prüfen:** gleiche Zahl Tests grün; `make -C apps/ios test-app` grün;
  `xcodebuild build -scheme KubePulseCore -destination 'generic/platform=watchOS'` im Paketordner endet mit `BUILD SUCCEEDED`.
- [ ] **CI:** diesen watchOS-Build in den iOS-Workflow aufnehmen. Commit `refactor(ios): Kern ohne gRPC abtrennen`.

### Task 4: Blau und Fehlertexte im Kern (PR `feat/updating-widgets`, iOS und Android)

**Files:**
- Modify: `Sources/KubePulseCore/{SleepSchedule,WidgetStatus}.swift`; Create: `Sources/KubePulseCore/WatchModel.swift`
- Modify: `apps/android/core/…/push/` (`ClusterRelayState`), `apps/android/core/…/widget/WidgetStatus.kt`
- Test: `WidgetStatusTests.swift`, neu `WatchModelTests.swift`, `WidgetStatusTest.kt`

**Interfaces (Produces):**
- `ClusterRelayState.updating: Bool` (fehlt = falsch, auch beim Lesen alter Ablagen), in Kotlin gleich
- `public struct WatchFault: Codable, Equatable, Sendable { public var subject: String; public var text: String }`
- `public struct WatchCluster: Codable, Equatable, Sendable, Identifiable` mit `id: UUID`, `name: String`, `reading: WidgetReading?`,
  `faults: [WatchFault]`, `moreFaults: Int`, `faultsAt: Date?`, `updateText: String?`, `relay: WatchRelayAccess?`
- `public struct WatchRelayAccess: Codable, Equatable, Sendable { public var url: URL; public var clusterID, deviceID: String; public var readKey: Data }`
- `public struct WatchPayload: Codable, Equatable, Sendable { public var version = 1; public var epoch: UUID; public var seq: Int; public var demo: Bool; public var clusters: [WatchCluster] }`
- `public func stateReadKey(subscribeKey: Data, deviceID: String) -> Data`, in Kotlin `stateReadKey(ByteArray, String): ByteArray`
- `WidgetBoard.problems: Int` (Zahl roter und gelber Zeilen)
- `WatchCluster.visibleFaults(status: WidgetStatus, now: Date) -> [WatchFault]`

- [ ] **Tests schreiben, Farbe (beide Plattformen):** Relay `green` oder `yellow` mit `updating` → blau; `red` mit `updating` → rot; `updating`
  mit abgelaufener Meldung → grau; `keepingColor` behält auch `updating`; Stand ohne das Feld → wie bisher.
- [ ] **Tests schreiben, Kern:** `stateReadKey` gegen den Vektor aus Task 1 (Swift und Kotlin). `problems` bei je einer roten, gelben, blauen und grünen Zeile = 2 (nur Rot und Gelb zählen).
  `visibleFaults` ist leer bei Grün, Blau, Grau und Schlaf, wenn `faultsAt` fehlt oder älter als 3600 s ist und wenn die gezeigte Farbe
  nicht mehr die ist, mit der das Handy die Texte schickte (`reading.light`); sonst höchstens 5.
- [ ] **Rot zeigen**, umsetzen, **grün:** `make -C apps/ios test`, `./gradlew test lint` in `apps/android`.
  Commit `feat(apps): Update in Blau auch bei geschlossener App`.

### Task 5: iPhone-Seite (PR `feat/watch-phone`)

**Files:**
- Create: `apps/ios/KubePulse/Support/WatchLink.swift` (WCSession), `Support/WatchPublisher.swift` (Inhalt), `Views/WatchSettingsView.swift`
- Modify: `KubePulse/AppModel.swift`, `Views/SettingsView.swift`, `Support/WidgetPublisher.swift` (gleiche Auslöser), `Localizable.xcstrings`
- Test: `apps/ios/KubePulseTests/WatchPublisherTests.swift`

**Interfaces:**
- Consumes: alles aus Task 4.
- Produces: `protocol WatchChannel: Sendable { func push(_ payload: Data) throws }`;
  `@MainActor final class WatchPublisher { init(channel: any WatchChannel, store: any TokenStorage); func update(_ clusters: [WatchCluster], demo: Bool); func acknowledged(seq: Int); func requested() }`;
  `static func WatchPublisher.faults(_ s: ClusterSummary) -> (shown: [WatchFault], more: Int)`.
- Nachrichten Uhr → iPhone: `{"ack": seq, "epoch": "<UUID>"}`, `{"need": true}`, `{"open": "<UUID>"}`. iPhone → Uhr: `updateApplicationContext(["p": Data])`.

- [ ] **Tests schreiben:**
  - `testPayloadHasNoForbiddenKeys`: Die kodierten Bytes enthalten weder `subscribe_key` noch `detail_key`, auch nicht als Base64 oder Hex.
  - `testDeselectedAndRemovedClustersAreGone`; `testNewClusterIsSelected`: gespeichert werden die abgewählten, nicht die gewählten.
  - `testAckClearsContext`: nach `ack` der letzten `seq` wird ein leerer Kontext gesendet; ein altes `ack` ändert nichts.
  - `testEpochSurvivesRestartAndChangesOnReinstall`: `epoch` entsteht einmal je Installation, `seq` steigt über Neustarts weiter; ein
    `ack` mit fremder `epoch` ändert nichts.
  - `testNeedSendsAgain`. `testClusterWithoutPushHasNoRelayAccess`.
  - `testFaults`: erst Nodes, dann abstürzende, dann hängende Pods, dann Rollouts; 7 Fehler → 5 und `more` 2; jeder Text höchstens 80
    Codepoints und gesäubert.
  - `testDemoIsMarkedAndEnds`: Demo an → `demo` wahr und nur Beispiele; Demo aus → echte Cluster.
- [ ] **Rot zeigen:** `make -C apps/ios test-app`
- [ ] **Umsetzen:** Seite „Uhr“ nur bei `WCSession.isPaired`. Auswahl der Mitteilungen nur, wenn Task 0 (1) „ja“ ergab. Hinweise auf der
  Seite: Cluster ohne Push zeigen nur den Stand vom Handy; das Zifferblatt lädt nicht sofort; die Seite ändert keine Schalter.
- [ ] **Grün** und Commit `feat(ios): Stand und Fehler an die Apple Watch geben`.

### Task 6: Uhr-App (PR `feat/watch-app`, zusammen mit Task 7)

**Files:**
- Create: `apps/ios/Watch/` mit `WatchApp.swift`, `WatchStore.swift`, `WatchSession.swift`, `ClusterListView.swift`, `ClusterView.swift`,
  `Localizable.xcstrings`, `Watch.entitlements`
- Modify: `apps/ios/project.yml` (Ziel `Watch`, Bundle-ID `io.github.marcobockelbrink.kubepulse.watchkitapp`, eingebettet in `KubePulse`; Testziel
  `WatchTests`), `apps/ios/Makefile` (`test-watch`), iOS-Workflow
- Test: `apps/ios/WatchTests/WatchStoreTests.swift`

**Interfaces:**
- Consumes: `WatchPayload`, `RelayStateClient`, `WidgetBoard`, `SecureStore`, Nachrichten aus Task 5.
- Produces: `actor WatchStore { init(store: any TokenStorage, fetch: @escaping Fetch, now: @escaping @Sendable () -> Date); func accept(_ data: Data) async throws -> (epoch: UUID, seq: Int); func load() async -> [(WatchCluster, WidgetCluster)] }`
  mit `typealias Fetch = @Sendable (WatchRelayAccess) async throws -> ClusterRelayState`.

- [ ] **Tests schreiben:** `testAcceptReplacesAndDeletes`: fehlender Cluster → Schlüssel, Stand und Texte sind aus der Ablage weg.
  `testOlderSeqIsIgnored` gilt nur bei gleicher `epoch`; `testNewEpochReplacesEverything`: iPhone neu installiert, `seq` beginnt wieder bei 1 →
  wird angenommen, auch Löschungen. `testFetchDuringAcceptIsDropped`: Eine Abfrage läuft, inzwischen entfernt `accept` den Cluster → weder
  Ablage noch Rückgabe enthalten ihn (Prüfung gegen `epoch` und `seq` vor dem Ablegen und vor der Rückgabe). `testGreenDeletesFaults`: Der Relay meldet
  nach `faultsAt` Grün oder Blau → die Texte sind gelöscht und erscheinen bei einem späteren Gelb nicht wieder. `testUnknownVersionKeepsOldData`. `testUnauthorizedFallsBackToPhone`: 401 → Stand vom Handy und für diesen Cluster
  eine Stunde keine Anfrage. `testOfflineBecomesGrey`: nach 3601 s grau. `testEmptyStoreAsksPhone`: leere Ablage → `need`.
  `testReuseWithin60s`: zwei Ladevorgänge → eine Anfrage.
- [ ] **Rot zeigen:** `make -C apps/ios test-watch`
- [ ] **Umsetzen:** Liste und Cluster-Seite wie in der Skizze des Entwurfs. Eigene Symbole je Farbe, VoiceOver nennt den Zustand als Wort.
  Leer: „Kube Pulse am iPhone einrichten“. Demo: Banner „Demo“. Ablage in der Keychain der Uhr, `AfterFirstUnlockThisDeviceOnly`,
  in der Gruppe `$(AppIdentifierPrefix)io.github.marcobockelbrink.kubepulse.watch.shared`, eingetragen in `Watch.entitlements` und `WatchWidgets.entitlements`.
- [ ] **Grün:** auch `make -C apps/ios test-kit test-app`. Commit `feat(watch): Uhr-App mit Clustern und Fehlern`.

### Task 7: Zifferblatt und „Auf dem Handy zeigen“ (gleicher PR)

**Files:**
- Create: `apps/ios/WatchWidgets/` mit `StatusComplication.swift`, `Info.plist`, `WatchWidgets.entitlements`
- Modify: `apps/ios/project.yml` (Bundle-ID `….watchkitapp.widgets`), `Watch/ClusterView.swift`, `KubePulse/Support/{WatchLink,PushAppDelegate}.swift`
- Test: `apps/ios/WatchTests/ComplicationTests.swift`, `apps/ios/KubePulseTests/OpenFromWatchTests.swift`

**Interfaces:**
- Consumes: `WatchStore.load()`, `WidgetBoard.{worst,problems,changes}`, `AppModel.openFromWidget(_:)`.
- Produces: `struct ComplicationContent: Equatable { let light: WidgetLight?; let problems: Int }`, `init(board: WidgetBoard, demo: Bool)`.

- [ ] **Tests schreiben:** `testKeychainGroupMatches`: Uhr-App und Complication nennen in Entitlements und Info.plist dieselbe Gruppe; die Complication
  liest darüber, was die App abgelegt hat (Simulator). `ComplicationContent`: eine rote und eine gelbe Zeile → rot, 2; blau und grün → blau, 0; Demo → `nil`; alles alt → grau, 0.
  Zeitplan enthält einen Eintrag für das Grauwerden. `testOpenPostsNotificationForKnownCluster`; `testOpenIgnoresUnknownAndMalformed`:
  unbekannte UUID, kein Text → nichts; `testRepeatedOpenReplaces`: dreimal → eine Mitteilung; `testTapOpensBehindLock`.
- [ ] **Rot zeigen**, **umsetzen:** Formen `accessoryCircular`, `accessoryCorner`, `accessoryInline`, Wunsch alle 20 min neu. Knopf nach dem Ergebnis von
  Task 0 (2), immer zusätzlich Handoff mit derselben Cluster-ID. iPhone nicht erreichbar → „iPhone nicht erreichbar“ auf der Uhr.
- [ ] **Grün:** `make -C apps/ios check`. Bildschirmfotos vom Simulator für den PR. Commit `feat(watch): Zifferblatt und Sprung zum iPhone`.

### Task 8: Abnahme und Unterlagen (PR `docs/watch`)

**Files:** `docs/app-ios.md`, `docs/architecture.md`, `docs/milestones.md`, `site/public/` (Homepage und Datenschutzseite, deutsch und englisch), `apps/ios/AppStore/`

- [ ] **Unterlagen:** was auf der Uhr liegt, dass Systemkopien der Übertragung bestehen können, dass der Relay erfährt, dass ein Update läuft;
  Uhr nur für das iPhone nennen. `site/check.sh` grün.
- [ ] **Bei Apple anlegen (nach Rückfrage):** zwei App-IDs und Verteilprofile, Eintrag in `ExportOptions-manual.plist`, Store-Bilder für die Uhr.
- [ ] **Mit Marco an der echten Uhr:** Pod abstürzen lassen → Gelb und Text; Update nachstellen → Blau; iPhone im Flugmodus → Farbe bleibt aktuell;
  Relay-Zugang weg → nach einer Stunde grau; „Auf dem Handy zeigen“ mit gesperrtem iPhone und mit App-Sperre; Cluster abwählen → weg.
- [ ] **Ausrollen** nur auf „roll aus“: Relay → Agent → Website → TestFlight.
