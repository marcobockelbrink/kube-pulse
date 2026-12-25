# Kube Pulse auf Wear OS: Umsetzungsplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Eine Wear-OS-Uhr zeigt auf dem Zifferblatt und in einer kleinen App, welche Cluster kaputt sind und was, wie die Apple Watch.

**Architecture:** Neues Modul `:wear` in `apps/android` mit gleicher App-ID und Signatur, aber eigenem Bundle. Das Handy schickt Namen,
Kurzfehler und Leseschlüssel über die Data Layer; die Farbe liest die Uhr zusätzlich selbst beim Relay. Die Logik liegt ohne
Android-Abhängigkeit in `:core` und rechnet wie `apps/ios/Watch`.

**Tech Stack:** Kotlin, Compose for Wear OS (Material 3), Data Layer, Complication Data Source, OkHttp, Android Keystore, Robolectric.

**Spec:** `docs/superpowers/specs/2026-12-24-watch-apps-design.md`. Vorbild im Code: `apps/ios/Watch`, `apps/ios/WatchWidgets`,
`apps/ios/KubePulse/Support/Watch*.swift` samt Tests. Im Zweifel gilt dasselbe Verhalten wie dort.

**Schon fertig:** Relay-Leseschlüssel und `updating` (#191), Agent (#193), in Kotlin `stateReadKey`, `ClusterRelayState.updating`, `WidgetBoard.problems`.

## Global Constraints

- Nie auf die Uhr: `subscribe_key`, `detail_key`, Zertifikate, Anmelde-Tokens. Kein Name, Fehlertext oder Schlüssel in Logs oder `toString`.
- Ein Stand und ein Fehlertext gelten höchstens 3600 s, danach Grau bzw. kein Text. Problem = Rot oder Gelb; Rot geht vor Blau.
- Das Zifferblatt nennt nie Namen und nie Beispiele der Demo. Höchstens 5 Fehler je Cluster, je Text höchstens 80 Codepoints, danach „+N weitere“.
- Die Uhr-App hat kein Firebase und zeigt keine eigenen Mitteilungen; Mitteilungen kommen vom Handy.
- `applicationId` `io.github.marcobockelbrink.kubepulse`, `minSdk 30` (Wear OS 3), `targetSdk 36`, `standalone=false`, `uses-feature android.hardware.type.watch` ohne `required=false`.
- Versionscodes: Handy fortlaufend ab 16, Uhr ab 1 000 001. Jeder Code ist in der ganzen App einmalig.
- Nur diese neuen Abhängigkeiten, stabile Versionen: `androidx.wear.compose:compose-material3` und `compose-foundation` 1.6.2 (1.7 verlangt compileSdk 37 und AGP 9.1),
  `androidx.wear.watchface:watchface-complications-data-source-ktx` 1.3.0, `androidx.wear:wear-remote-interactions` 1.2.0,
  `com.google.android.gms:play-services-wearable` 20.0.1 (auch in `:app`).
- Texte deutsch und englisch, gleiche Schlüssel in beiden Sprachen. Auf Android heißt es „Handy“, nie „iPhone“.
- Je Verhalten erst ein Test, der fehlschlägt; Marco sieht ihn vor der Umsetzung. Vor jedem PR `code-reviewer` und `sicherheits-review`, danach Codacy.
- Nichts hochladen ohne „roll aus“.

## Review Focus

1. Handy ohne Play-Dienste oder Wearable-API (z. B. Huawei) → App startet und arbeitet normal, keine Seite „Uhr“, kein Fehler (Task 3).
2. Zwei Uhren am selben Handy, nur eine hat bestätigt → die Daten bleiben liegen, bis auch die zweite sie hat (Task 3).
3. Uhr mit neuem Paket vor dem ersten Entsperren → nichts geht verloren, beim Öffnen wird nachgelesen (Task 4).
4. Fremde App oder Webseite ruft `kubepulse://cluster/<uuid>` auf → nur bekannte Cluster, App-Sperre bleibt davor, sonst passiert nichts (Task 3).
5. Wer Hinweise auf der Uhr schon ohne unsere Uhr-App bekam, verliert durch das Handy-Update keine (Task 3).

---

### Task 1: Ablage und Symbole teilen (PR `refactor/android-shared`)

Reines Umziehen; die bestehende Suite ist die Spezifikation.

**Files:**
- Create: `apps/android/shared/build.gradle.kts` (`com.android.library`, Namespace `…kubepulse.shared`, `minSdk 29`), Eintrag in `settings.gradle.kts` und Version Catalog
- Move nach `shared/src/main`: `app/…/store/SecureFile.kt` (Paketname bleibt), `res/drawable/ic_widget_*.xml`, `ic_event_warning.xml`, `ic_event_wifi_off.xml`,
  aus `strings.xml` (beide Sprachen) `widget_light_*`, `widget_stand`, `widget_no_stand`, `widget_more`, aus `colors.xml` `kp_widget_*` (mit `values-night`)
- Move nach `shared/src/test`: `SecureFileTest.kt`
- Create: `apps/android/buildSrc/` mit `CheckManifestPermissions.kt` und `UploadSigning.kt`, beide aus `app/build.gradle.kts` herausgelöst
- Modify: `app/build.gradle.kts`, `StatusWidget.kt` (R-Verweise), `Makefile` (`:shared:testDebugUnitTest`, `:shared:lintDebug`)

**Interfaces (Produces):**
- `SecureFile`, `Sealer`, `KeystoreSealer(alias)`, `UnreadableStoreException` unverändert in `…kubepulse.store`
- `class UploadSigning(val keystore: File, val password: String)`, `fun Project.uploadSigning(): UploadSigning?` mit denselben Abbrüchen wie heute

- [ ] **Vorher grün:** `make -C apps/android check`, Zahl der Tests notieren.
- [ ] **Umziehen.** Dateiformat, AAD und Alias `kp.store` nicht anfassen: Bestehende Ablagen müssen lesbar bleiben.
- [ ] **Prüfen:** `make -C apps/android check` grün, gleiche Zahl Tests. Am Emulator die Version 1.5 mit einem Demo-freien Cluster-Eintrag durch den
  neuen Build ersetzen (`adb install -r`): Der Cluster ist noch da, das Widget zeigt Symbole und Texte.
- [ ] **Commit** `refactor(android): Ablage und Symbole für die Uhr teilen`.

### Task 2: Kern für die Uhr (PR `feat/wear-core`)

**Files:**
- Create: `core/…/core/watch/WatchModel.kt`, `WatchStore.kt`, `FaceSchedule.kt`
- Modify: `core/…/push/RelayClient.kt`, `core/…/widget/WidgetStatus.kt`
- Test: `core/src/test/…/watch/{WatchModelTest,WatchStoreTest,FaceScheduleTest}.kt`, `RelayClientTest.kt`

**Interfaces (Produces):**
- `data class WatchFault(val subject: String, val text: String)`
- `class WatchRelayAccess(val url: String, val clusterId: String, val deviceId: String, val readKey: ByteArray)` mit `equals`/`hashCode` über den Inhalt
- `data class WatchCluster(val id: UUID, val name: String, val reading: WidgetReading?, val faults: List<WatchFault>, val moreFaults: Int, val faultsAt: Instant?, val updateText: String?, val relay: WatchRelayAccess?)`
  mit `visibleFaults(status: WidgetStatus, now: Instant): List<WatchFault>` und `visibleUpdate(status: WidgetStatus, now: Instant): String?`
- `data class WatchPayload(val epoch: UUID, val seq: Long, val demo: Boolean, val clusters: List<WatchCluster>)` mit `toJson(): String` und
  `companion fun parse(json: String): WatchPayload?`; Feld `version` = 1, andere Version oder Unlesbares → `null`
- `suspend fun RelayClient.state(access: WatchRelayAccess): Result<ClusterRelayState>`; beide `state` teilen sich den Weg samt Neuversuch bei `409 replayed`
- `interface WatchStorage { fun read(): ByteArray?; fun write(data: ByteArray) }`: `null` = nichts da oder dauerhaft unlesbar, `IOException` = gerade nicht lesbar
- `class WatchStore(storage: WatchStorage, fetch: suspend (WatchRelayAccess) -> Result<ClusterRelayState>, clock: Clock)` mit
  `suspend fun accept(json: String): Accepted?`, `suspend fun content(fetching: Boolean): WatchContent`; `data class Accepted(val epoch: UUID, val seq: Long, val isNew: Boolean)`
- `data class WatchContent(val source: Source, val clusters: List<Pair<WatchCluster, WidgetCluster>>)`, `enum class Source { UNREADABLE, NOTHING, PHONE, DEMO }`
- `data class FaceContent(val light: WidgetLight?, val problems: Int)`; `fun faceSchedule(c: WatchContent, now: Instant): List<Pair<Instant, FaceContent>>` (erster Eintrag ab `now`);
  `fun faceReloadNeeded(changed: Boolean, shown: Instant?, until: Instant?, now: Instant): Boolean`

Anders als bei Apple laufen App und Zifferblatt auf Wear OS in einem Prozess: ein `Mutex`, eine Datei mit Paket und Relay-Antworten zusammen, keine zwei Schreiber.

- [ ] **Tests schreiben, Modell:** `payloadRoundTrip`; `unknownVersionIsRejected`; `toStringHidesNamesTextsAndKeys`; `visibleFaults` ist leer bei Grün, Blau, Grau
  und Schlaf, wenn `faultsAt` fehlt oder älter als 3600 s ist und wenn `reading.light` nicht die gezeigte Farbe ist, sonst höchstens 5.
- [ ] **Tests schreiben, Relay:** `stateWithReadKeySignsWithIt`: Unterschrift mit `readKey`, Pfad `/v1/clusters/{c}/state/{d}`; `http://` → `INVALID_CONFIG`, keine Anfrage.
- [ ] **Tests schreiben, Ablage** (gleiche Fälle wie `WatchStoreTests.swift`): `acceptReplacesAndDeletes`, `olderSeqIsIgnored`, `newEpochReplacesEverything`,
  `fetchDuringAcceptIsDropped`, `greenDeletesFaults` (auch bei späterem Gelb nicht wieder da), `olderGreenKeepsFaults`, `unknownVersionKeepsOldData`,
  `unauthorizedFallsBackToPhone` (3600 s keine Anfrage), `rateLimitPauses` (600 s), `offlineBecomesGrey` (nach 3601 s), `reuseWithin60s` (zwei Ladevorgänge → eine
  Anfrage), `answerFromTheFutureIsIgnored`, `demoKeepsSettledFaultsSettled`, `demoNeverAsksRelay`, `ioErrorIsUnreadableNotNothing`.
- [ ] **Tests schreiben, Zifferblatt:** rot und gelb → rot, 2; blau und grün → blau, 0; Demo oder keine Cluster → `null`, 0; ein Grün enthält den späteren Eintrag
  „grau“ nach 3601 s; `faceReloadNeeded` wie `testReloadDecision` (geändert → ja; Ende um weniger als 20 min verschoben → nein; abgelaufen → ja).
- [ ] **Rot zeigen:** `./gradlew :core:test`, dann umsetzen. JSON von Hand mit `JsonElement` wie im übrigen Kern (kein Serialisierungs-Plugin).
- [ ] **Grün:** `make -C apps/android check`; Commit `feat(android): Kern für die Uhr`.

### Task 3: Handy-Seite (PR `feat/wear-phone`)

**Files:**
- Create: `app/…/watch/WatchFaults.kt`, `WatchPublisher.kt`, `WatchFeed.kt`, `WatchLink.kt` (Data Layer), `ui/WatchSettingsScreen.kt`, `res/values/wear.xml`
- Modify: `KubePulsApplication.kt`, `MainActivity.kt`, `AndroidManifest.xml`, `ui/SettingsScreen.kt`, `ui/KubePulsRoot.kt` (`Route.Watch`, Kennung `w`),
  `push/{Notifications,KpMessagingService}.kt`, `widget/WidgetData.kt`, `strings.xml` (beide Sprachen), `docs/app-android.md`
- Test: `app/src/test/…/watch/{WatchFaultsTest,WatchPublisherTest,WatchFeedTest}.kt`, `NotificationsTest.kt`, `LinkIntentTest.kt`, `ScreensTest.kt`

**Interfaces:**
- Consumes: Task 2.
- Produces, Data Items (Pfad → Felder): Handy → Uhr `/kp/state` → `p` (JSON als `String`), `setUrgent()`. Uhr → Handy `/kp/ack` → `epoch`, `seq`;
  `/kp/need` → `id` (zufällige UUID, damit jede Bitte eine Änderung ist). Gelöschte Items ignoriert die Uhr.
- Produces, Fähigkeiten in `res/values/wear.xml` (`android_wear_capabilities`, mit `tools:keep`): Handy `kube_pulse_phone`, Uhr `kube_pulse_watch`
- Produces, Link: `kubepulse://cluster/<uuid>` (`VIEW`, `DEFAULT`, `BROWSABLE`)
- `interface WatchChannel { suspend fun push(json: String); suspend fun clear() }`
- `class WatchPublisher(channel: WatchChannel, file: SecureFile)` mit `suspend fun update(clusters: List<WatchCluster>, demo: Boolean, force: Boolean = false)`,
  `acknowledged(node: String, epoch: UUID, seq: Long, watches: Set<String>)`, `requested()`, `forget()`
- `fun watchFaults(res: Resources, s: ClusterSummary): Pair<List<WatchFault>, Int>`, `fun watchFaults(res: Resources, d: PushDetails): Pair<List<WatchFault>, Int>`
- `enum class WatchNotice { STATUS, CVE, CERT, NODE, SUPPORT }`; `PushNotifications.Content.localOnly: Boolean`

Festlegungen:
- **Seite „Uhr“** erscheint, sobald eine Uhr mit unserer Uhr-App bekannt ist (`CapabilityClient`, `FILTER_ALL`). Solange es die Uhr-App nicht gibt, sieht sie also niemand.
- **Mitteilungsarten:** `setLocalOnly(true)` nur für abgewählte Arten und nur, solange die Uhr-App installiert ist. Voreingestellt ist allein `STATUS` (Rot, Gelb,
  „behoben“, „nicht erreichbar“). Eine unbekannte Art geht immer mit.
- **Fehler aus einer Mitteilung** (App schläft, „Details mitsenden“ an): erst den Relay fragen (`refreshAfterPush`). Nur wenn dessen Farbe die der Mitteilung ist, gehen
  `reading` und `faultsAt` mit `lastReport` hinaus. Je Name ein Fehler; der Text nennt die Art nur, wenn genau ein Zähler größer 0 ist, sonst bleibt er leer.
  `moreFaults` = Summe der Zähler minus gezeigte Namen.
- **Auslöser und Takt** wie `WatchPublisher.swift`: jeder Wechsel sofort, reine Zeit erst nach 5 min, beim Gang in den Hintergrund immer und dann mit den eigenen Clustern statt der Demo.
- **Ablage:** `filesDir/watch_link.bin` (Alias `kp.watch`) mit `epoch`, `seq`, zuletzt Gesendetem und Bestätigungen; abgewählte Cluster und Mitteilungsarten in `kp.settings`.

- [ ] **Tests schreiben, Inhalt:** `payloadHasNoForbiddenKeys` (weder `subscribe_key` noch `detail_key`, auch nicht als Base64 oder Hex); `faultsInOrder`: Nodes, abstürzende,
  hängende Pods, Rollouts, 7 Fehler → 5 und 2, beitretende Nodes und Wartung zählen nicht; `pushDetailsBecomeFaults` mit einer und mit zwei Fehlerarten; `pushWithOtherRelayColourSendsNoFaults`.
- [ ] **Tests schreiben, Übertragung:** `deselectedAndRemovedClustersAreGone`, `newClusterIsSelected`, `clusterWithoutPushHasNoRelayAccess`, `demoIsMarkedAndEnds`,
  `seqGrowsAcrossRestarts`, `ackWithForeignEpochOrOldSeqChangesNothing`, `needSendsAgain`, `over60kBytesDropsFaultTexts`,
  `clearsOnlyAfterEveryWatchAcknowledged` (zwei Uhren), `forgetWhenWatchAppIsGone`.
- [ ] **Tests schreiben, Rand:** `missingWearableApiStaysSilent`: Der Kanal wirft `ApiException(API_UNAVAILABLE)` → App-Start, Widgets und Mitteilungen laufen, keine Seite „Uhr“.
  `deselectedKindIsLocalOnly`; `withoutWatchAppNothingIsLocalOnly`; `unknownKindIsBridged`.
  `clusterLink`: gültige UUID → `openCluster`; keine UUID, Zusatzpfad oder Start aus der Liste der letzten Apps → nichts; `add`-Links wie bisher;
  unbekannter Cluster öffnet keine Seite; gesperrt → erst die Sperre.
- [ ] **Rot zeigen:** `./gradlew :app:testDebugUnitTest --tests '*Watch*' --tests '*Notifications*' --tests '*LinkIntent*'`
- [ ] **Umsetzen.** `WatchLink` ist ein `WearableListenerService` nur für `/kp/ack`, `/kp/need` und den Fähigkeitswechsel; alles andere verwirft er. Hinweise auf der Seite
  wie auf dem iPhone: Cluster ohne Push zeigen nur den Stand vom Handy; das Zifferblatt lädt nicht sofort; die Seite ändert keine Schalter.
- [ ] **Grün:** `make -C apps/android check`; neue Berechtigungen im Manifest sind keine zu erwarten, sonst anhalten. Commit `feat(android): Stand und Fehler an die Wear-OS-Uhr geben`.

### Task 4: Uhr-App (PR `feat/wear-app`, zusammen mit Task 5)

**Files:**
- Create: `apps/android/wear/` mit `build.gradle.kts`, `proguard-rules.pro`, `AndroidManifest.xml`, `WearApplication.kt`, `WearActivity.kt`, `WearModel.kt`, `PhoneLink.kt`,
  `FileWatchStorage.kt`, `ui/{ClusterListScreen,ClusterScreen,WearTexts,WearTheme}.kt`, `res/values{,-de}/strings.xml`, `res/values/wear.xml`, `res/xml/network_security_config.xml`
- Modify: `settings.gradle.kts`, `gradle/libs.versions.toml`, `Makefile` (`check`: Tests, Lint, Berechtigungen, `:wear:bundleRelease`; neu `bundle-wear`), `README.md`
- Test: `wear/src/test/…/{WearModelTest,FileWatchStorageTest,WearScreensTest,WearStringsTest}.kt`

**Interfaces:**
- Consumes: Task 2, Pfade, Fähigkeiten und Link aus Task 3, `uploadSigning()` aus Task 1.
- Produces: Gradle-Eigenschaft `kp.wearVersionCode` (ohne Angabe 1000000); `WearApplication.store: WatchStore`;
  `class WearModel(store: WatchStore, phone: PhoneLink, reloadFace: () -> Unit, clock: Clock)` mit `content: StateFlow<WatchContent?>`, `suspend fun received(json: String)`,
  `suspend fun refresh()`, `suspend fun open(id: UUID): OpenResult`; `enum class OpenResult { SHOWN, FAILED, UNREACHABLE }`
- `interface PhoneLink { suspend fun ack(epoch: UUID, seq: Long); suspend fun need(); suspend fun latest(): String?; suspend fun open(id: UUID): OpenResult }`

- [ ] **Tests schreiben, Modell:** `savesBeforeAcknowledging`; `unknownVersionIsNotAcknowledged`; `emptyStoreAsksPhoneOncePerOpening`; `rereadsItemMissedBeforeUnlock`;
  `loadStartedBeforeAPayloadNeverOverwritesIt`; `openWithoutReachablePhoneIsUnreachable`; `openWithoutPhoneAppIsFailed`.
- [ ] **Tests schreiben, Ablage:** fehlende Datei oder fehlender Schlüssel → `null`; anderer Lesefehler → `IOException`.
- [ ] **Tests schreiben, Oberfläche** (Robolectric, `w227dp-h227dp-round-watch-xhdpi`, deutsch und englisch): schlimmster Cluster zuerst mit Zahl und „Stand“; 7 Fehler → 5 Zeilen und
  „+2 weitere“; ältere Fehler nennen ihre eigene Zeit; Rot ohne Texte → „Rot. Details am Handy“; Blau mit Fortschritt; leer → „Öffne Kube Pulse auf dem Handy“;
  nichts gewählt → Hinweis auf Einstellungen → Uhr; Demo → „Demo“; jede Zeile nennt für TalkBack den Zustand als Wort; bei Schriftgröße 1,3 ist nichts abgeschnitten.
- [ ] **Rot zeigen:** `./gradlew :wear:testDebugUnitTest`
- [ ] **Umsetzen:** `ScreenScaffold` mit `TransformingLazyColumn`, `SwipeToDismissBox` für die Cluster-Seite, schwarzer Hintergrund, Farben aus `:shared`, keine eigene Sperre.
  Datei `filesDir/watch.bin`, Alias `kp.watch`, `allowBackup=false`. „Auf dem Handy zeigen“: `RemoteActivityHelper` mit dem Link aus Task 3 an das Handy mit
  `kube_pulse_phone`; danach „Am Handy geöffnet“, „Nicht geklappt. Öffne Kube Pulse auf dem Handy“ oder „Handy nicht erreichbar“.
  Erlaubte Berechtigungen: `INTERNET`, `ACCESS_NETWORK_STATE`, `WAKE_LOCK`, `…DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION`.
- [ ] **Grün:** `make -C apps/android check`. Im Bundle prüfen: kein Firebase, und zu jeder nativen Bibliothek gibt es `arm64-v8a`. Commit `feat(wear): Uhr-App mit Clustern und Fehlern`.

### Task 5: Zifferblatt (gleicher PR)

**Files:**
- Create: `wear/…/face/StatusComplicationService.kt`, `face/FaceData.kt`; Modify: `wear/src/main/AndroidManifest.xml`, `WearModel.kt`
- Test: `wear/src/test/…/face/FaceDataTest.kt`

**Interfaces:**
- Consumes: `faceSchedule`, `faceReloadNeeded`, `WearApplication.store`.
- Produces: `fun faceData(c: FaceContent, type: ComplicationType, context: Context): ComplicationData?`

- [ ] **Tests schreiben:** je Typ `SHORT_TEXT` (Symbol und Zahl, ohne Problem nur das Symbol mit kurzem Wort), `LONG_TEXT` („2 mit Problem“), `SMALL_IMAGE` (farbiges Symbol),
  `MONOCHROMATIC_IMAGE`: Inhaltsbeschreibung „Rot, 2 Cluster mit Problem“, nie ein Name; anderer Typ → `null`; Demo und leere Ablage → neutrales Symbol der App;
  der Zeitplan wird lückenlos zu Abschnitten, der letzte Zustand ist der Standardwert, ein altes Grün wird also ohne neues Laden grau; Vorschau ohne echte Daten.
- [ ] **Rot zeigen**, **umsetzen:** `SuspendingTimelineComplicationDataSourceService`, geschützt mit `BIND_COMPLICATION_PROVIDER`, `UPDATE_PERIOD_SECONDS` 1200, Tippen öffnet
  `WearActivity`. Eine Anfrage wartet höchstens 7 s auf den Relay und zeigt sonst das Bekannte. Neu geladen wird nur nach `faceReloadNeeded` (Android bremst unter 5 min).
- [ ] **Am Emulator** (`Family-Wear-Test`, gekoppelt mit einem Handy-Emulator, beide Release-Builds mit Debug-Signatur wegen R8): Demo erscheint auf der Uhr, nicht auf dem Zifferblatt;
  Cluster am docker-lab auf Gelb bringen → Farbe und Text; Cluster abwählen → weg; Handy in den Flugmodus → Stand wird nach einer Stunde grau; „Auf dem Handy zeigen“ öffnet hinter der Sperre.
  docker-lab danach wieder stoppen. Lässt sich ein Emulator-Paar nicht koppeln, das im PR sagen und diese Punkte in Task 6 am echten Gerät prüfen.
- [ ] **Grün:** `make -C apps/android check`, Bildschirmfotos im PR. Commit `feat(wear): Zifferblatt`.

### Task 6: Unterlagen, Upload und Test an der echten Uhr (PR `docs/wear`)

**Files:**
- Modify: `docs/app-android.md`, `docs/architecture.md`, `docs/milestones.md`, `apps/android/play/{data_safety.md,review_notes.txt,README.md}`, `play/{de-DE,en-US}/` (Text), `site/public/` (nur Datenschutzseite)
- Create: `apps/android/play/screenshots/wear/{de-DE,en-US}/`; außerhalb des Repos `~/kube-pulse-dev/scripts/playup_wear.py`; Modify dort `playup12.py`

- [ ] **Unterlagen:** was auf der Uhr liegt; dass die Übertragung ohne Bluetooth über Google läuft, laut Google Ende-zu-Ende verschlüsselt; dass Systemkopien bis zur Bestätigung
  aller Uhren bestehen. `site/check.sh` grün. Homepage und Werbetexte nennen Wear OS erst nach der Prüfung an der echten Uhr.
- [ ] **Play-Eintrag:** „Wear OS“ und das Zifferblatt im Text nennen, sonst lehnt Google ab (sichtbar nur für Tester, solange die App nicht in Produktion ist).
  Je Sprache drei Bilder vom Emulator, quadratisch, mindestens 384 × 384, ohne Rahmen. Prüfhinweise: Demo am Handy starten, dann die Uhr-App öffnen.
- [ ] **Skripte:** `playup_wear.py <aab> <code> <name>` listet zuerst die Tracks und bricht ab, wenn der angegebene `wear:…`-Track fehlt oder der Code unter 1 000 001 oder schon
  vergeben ist. `playup12.py` lässt beim größten vergebenen Code alles ab 1 000 000 außer Acht, sonst scheitert das nächste Handy-Release.
- [ ] **Ausrollen, nur auf „roll aus“:** Relay → Agent → Website → Handy-App (alpha und Kollegen) → Uhr-App in den geschlossenen Wear-Track. Marco schaltet in der Console den eigenen
  Wear-Track ein, legt den geschlossenen Test mit `kube-puls-tester@googlegroups.com` an und stimmt danach der Prüfrichtlinie zu.
- [ ] **An einer echten Uhr** (Tester aus dem geschlossenen Track): Zifferblatt auf zwei Herstellern, wie oft es lädt, Mitteilung und abgewählte Art, „Auf dem Handy zeigen“ mit gesperrtem Handy und
  mit App-Sperre, Neuinstallation der Uhr-App. **Erst danach** offener Test oder Produktion.
