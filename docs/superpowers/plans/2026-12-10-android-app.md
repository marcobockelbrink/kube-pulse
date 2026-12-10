# Android-App – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Kube Puls für Android: Cluster per Einrichtungs-Link anmelden, Ampel und Detail sehen, Push bei Rot/Gelb/Grün, Demo-Modus – genauso streng wie iOS.

**Architecture:** Gradle-Projekt `apps/android` mit zwei Modulen. `core` ist reines Kotlin/JVM ohne Android: Einrichtungs-Link, Ampel, DPoP/JWK/CSR-Bytes, OIDC-Client (OkHttp), Relay-Client und Push-Krypto, Watch-Schleife und Demo-Skript – alles mit JUnit gegen die gemeinsamen Vektoren in `testdata/`. `app` ist die Android-Hülle: Keystore-Schlüssel, mTLS, gRPC (grpc-okhttp, protobuf-lite aus `proto/`), verschlüsselte Ablage, Compose-Oberfläche, Custom-Tabs-Login, FCM-Dienst.

**Tech Stack:** Kotlin 2.x, JDK 17, AGP 8.x, Gradle Kotlin DSL + Versionskatalog, Jetpack Compose (Material 3), kotlinx-coroutines, kotlinx-serialization-json, OkHttp 4 (+ MockWebServer in Tests), grpc-okhttp + grpc-kotlin-stub + protobuf-kotlin-lite (Protobuf-Gradle-Plugin), AndroidX Browser (Custom Tabs), Google Code Scanner (`play-services-code-scanner`, keine Kamera-Berechtigung), `firebase-messaging` (ohne Analytics), JUnit 4, Robolectric nur wo nötig, Bouncy Castle **nur in Tests** (CSR-Prüfung).

**Spec:** `docs/superpowers/specs/2026-12-10-android-app-design.md`; Protokoll: `docs/superpowers/specs/2026-12-10-android-protocol-notes.md` (Abschnitte 1–9, verbindlich); Push: `docs/superpowers/specs/2026-12-09-push-feedback-design.md` (Teil 3), Relay-API `docs/relay-openapi.yaml`.

## Global Constraints

- Paket/`applicationId` `io.github.marcobockelbrink.kubepulse`; minSdk 29, targetSdk 36, compileSdk 36; `versionCode` aus Gradle-Property `kp.versionCode` (Standard 1), `versionName` = Agent-Version aus `VERSION`-Datei falls vorhanden, sonst `0.1.0`.
- Redirect-URI `io.github.marcobockelbrink.kubepulse:/oauth/callback`; Einrichtungs-Link-Schema `kubepulse://add?...`.
- Ein P-256-Schlüssel je Issuer im Android Keystore (Alias `kp.key.<32 hex = erste 16 Byte SHA-256(issuer)>`), `PURPOSE_SIGN`, `DIGEST_SHA256`, StrongBox wenn vorhanden, sonst TEE; nie exportierbar, nie Software-Schlüssel im Release (Test prüft `KeyInfo.securityLevel`/`isInsideSecureHardware`).
- Derselbe Schlüssel für `dpop_jkt`, CSR und mTLS-Client-Zertifikat.
- TLS: nur TLS 1.3; Vertrauen ausschließlich in die Setup-Link-CA; Hostname-Prüfung gegen den Host aus `addr`/`enroll`; Client-Kette `[leaf, enrollment CA]`.
- gRPC-Metadaten: genau ein `authorization: Bearer <access token>`; Keepalive ≥ 30 s (oder aus).
- Enrollment nur mit dem Access-Token des gerade erfolgten interaktiven Logins (`prompt=login&max_age=0`).
- Ampel, Watch-Schleife, Backoff, Stall-Erkennung, Refresh-Budget: exakt wie Protokoll-Notizen §4–5.
- Relay: Unterschrift `KP-Timestamp`/`KP-Signature` (Hex-HMAC über `METHOD\nPATH\nTS\nhex(SHA256(body))`), Anmeldung `{"platform":"android","token":…,"environment":"production","red","yellow","green","details"}`; Fehler RFC 9457 (`error`-Feld lesen); `409 replayed` = Erfolg.
- FCM-Daten `cid`, `st`, `d`; Text „<Name> ist rot/gelb/wieder grün“ (de) / „<Name> is red/yellow/green again“ (en); Rückfall „Ein Cluster hat seinen Status geändert“ / “A cluster changed its status”. Name nur aus lokaler Ablage.
- Push-Schalter je Cluster Rot/Gelb/Wieder grün/Details; Voreinstellung neuer Cluster Rot an, Rest aus; `POST_NOTIFICATIONS` erst beim ersten eingeschalteten Schalter; abgelehnt → Schalter zurück.
- Firebase: nur `firebase-messaging`; Manifest `firebase_analytics_collection_deactivated=true`, `google_analytics_adid_collection_enabled=false`; `google-services.json` nie im Repo (Pfad aus `KP_GOOGLE_SERVICES_JSON` oder `~/.config/kube-puls/google-services.json`; CI ohne Datei baut mit Platzhalter und deaktiviertem Push).
- Ablage: Cluster-Liste, Tokens, Ketten, Push-Schlüssel in einer mit Keystore-AES-GCM-Schlüssel verschlüsselten Datei im No-Backup-Verzeichnis; `android:allowBackup="false"`, `dataExtractionRules` schließt alles aus. Neuinstallation (Datei fehlt) löscht Alt-Schlüssel.
- Logs (Logcat) nur in Debug, nie Tokens/Schlüssel/Clusternamen.
- Texte de + en (`values/strings.xml`, `values-de/strings.xml`); Demo-Band „Demo · erfundene Daten“ / “Demo · made-up data”.
- Keine Berechtigung außer `INTERNET`, `POST_NOTIFICATIONS`.
- Upload-Schlüssel und Signier-Passwörter nie im Repo; Release-Signierung nur, wenn `KP_UPLOAD_KEYSTORE` gesetzt ist.

## Review Focus

- Keystore-Schlüssel wird ungültig (Gerät zurückgesetzt, Sperre geändert) → Cluster zeigt „Gerät neu anmelden“, keine Endlosschleife, kein Absturz.
- Telefon ohne StrongBox und ohne TEE-Unterstützung für P-256 → klare Fehlermeldung statt Software-Schlüssel.
- FCM-Token wechselt (`onNewToken`) → alle Cluster mit Push werden mit dem neuen Token neu angemeldet.
- Push kommt für einen Cluster, der inzwischen entfernt wurde → generischer Text, kein Absturz; Abmeldung beim Entfernen auch offline (lokal weg, Relay-Abmeldung wird nachgeholt oder verfällt).
- Prozess-Tod während des Logins (Custom Tab im Vordergrund) → Rücksprung mit `state` funktioniert nach Neustart des Prozesses (PKCE-Zustand in `SavedStateHandle`/Ablage), sonst saubere Meldung.

---

### Task 1: Gerüst, CI, Proto-Erzeugung

**Files:** Create `apps/android/{settings.gradle.kts,build.gradle.kts,gradle.properties,gradle/libs.versions.toml,gradlew,gradlew.bat,gradle/wrapper/*}`, `apps/android/core/build.gradle.kts`, `apps/android/app/build.gradle.kts`, `apps/android/app/src/main/AndroidManifest.xml`, `apps/android/app/src/main/kotlin/.../MainActivity.kt` (leere Compose-Seite „Kube Puls“), `apps/android/Makefile` (`test`, `check`, `bundle`), `apps/android/README.md`, `.github/workflows/android.yml`, `.gitignore`-Ergänzungen.
**Interfaces:** Produces: Module `:core` (JVM, `src/main/kotlin/io/github/marcobockelbrink/kubepulse/core/...`), `:app` (Android); generierte Kotlin-gRPC-Klassen aus `../../proto/kubepulse/v1/*.proto` im Modul `:app`.
- [ ] Step 1: Failing test `core/.../SmokeTest.kt` (`testdataDirIsReachable`: liest `testdata/setuplink/cases.json` über Systemeigenschaft `kp.testdata`).
- [ ] Step 2: `make -C apps/android test` → FAIL (kein Projekt).
- [ ] Step 3: Gerüst anlegen; `testdata` als Systemeigenschaft an JVM-Tests; Proto-Plugin konfigurieren; Firebase-Plugin nur, wenn `google-services.json` gefunden.
- [ ] Step 4: `make -C apps/android check` (Tests, `lint`, `assembleDebug`, `bundleRelease` unsigniert) → PASS; Workflow `android.yml` (ubuntu, JDK 17, Gradle-Cache, `make -C apps/android check`, Pfadfilter `apps/android/**`, `proto/**`, `testdata/**`).
- [ ] Step 5: Commit `feat(android): project skeleton, CI and proto generation`.

### Task 2: Einrichtungs-Link (`core`)

**Files:** `core/.../SetupLink.kt`, Test `SetupLinkTest.kt`.
**Interfaces:** Produces `data class ClusterConfig(id: UUID, name, addr, enrollAddr, issuer: URI, clientId, serverCaDer: ByteArray)`, `object SetupLink { fun parse(link: String, id: UUID = UUID.randomUUID()): ClusterConfig /* throws SetupLinkException(keyword) */ }`.
- [ ] Step 1: Failing tests `allValidCasesParse` (alle `valid` aus `cases.json`, inkl. `caSHA256`), `allInvalidCasesFailWithKeyword` (alle 63 `invalid`, Schlüsselwort gleich).
- [ ] Step 2–4: rot → umsetzen (kanonischer Neuaufbau, Byte-Vergleich) → grün.
- [ ] Step 5: Commit `feat(android): setup link parser`.

### Task 3: Ampel (`core`)

**Files:** `core/.../Light.kt`, Test `LightTest.kt`.
**Interfaces:** Produces `enum class Light { GREEN, GREY, YELLOW, RED }` (Schwere `RED > YELLOW > GREY > GREEN`), `sealed interface ClusterState { Live(pulse: PulseSnapshot, receivedAt: Instant); NoConnection; LoginRequired; DeviceExpired; NotAuthorized }`, `data class PulseSnapshot(status: PulseStatus, intervalSeconds: Int, …Zähler, notReadyNodes, crashingPods, podsCrashing, agentVersion)`, `fun light(state, now): Light`, `fun overall(lights): Light`.
- [ ] Step 1: Failing tests – die 13 Fälle aus `apps/ios/KubePulseKit/Tests/KubePulseKitTests/LightTests.swift` (gleiche Namen in camelCase).
- [ ] Step 2–5: rot → umsetzen → grün → Commit `feat(android): traffic light`.

### Task 4: Schlüsselmaterial-Bytes: JWK, DPoP, CSR, PKCE (`core`)

**Files:** `core/.../crypto/{Jwk.kt,Dpop.kt,Csr.kt,Pkce.kt,EcSignature.kt}`, Tests.
**Interfaces:** Produces `fun interface P256Signer { fun signDer(data: ByteArray): ByteArray }` (DER-ECDSA-SHA256, wie Keystore), `class DeviceKeyMaterial(publicKey: ECPublicKey, signer: P256Signer)`, `Jwk.thumbprint(pub): String`, `Dpop.proof(key, htm, htu, nonce?, now, jti?): String`, `Csr.build(key): ByteArray`, `EcSignature.derToRaw(der): ByteArray`, `Pkce.new(): Pkce(verifier, challenge, state)`.
- [ ] Step 1: Failing tests `thumbprintMatchesVector` (`testdata/dpop/thumbprint.json`), `derToRawPadsTo32`, `proofHeaderAndClaims` (sortierte Schlüssel, kein `/`-Escaping, `htu` ohne Query), `proofVerifiesWithPublicKey`, `proofCarriesNonceOnlyWhenGiven`, `csrParsesAndVerifies` (Bouncy Castle: P-256, leeres Subject, keine Attribute, Signatur gültig), `pkceChallengeIsS256`.
- [ ] Step 2–5: rot → umsetzen (Software-Schlüssel nur in Tests) → grün → Commit `feat(android): DPoP, JWK thumbprint, CSR and PKCE`.

### Task 5: OIDC-Client und Token-Verwaltung (`core`)

**Files:** `core/.../oidc/{Discovery.kt,OidcClient.kt,TokenManager.kt,TokenStore.kt}`, Tests mit MockWebServer (HTTPS über `okhttp-tls` `HeldCertificate`).
**Interfaces:** Produces `OidcClient(http: OkHttpClient)` mit `discover(issuer)`, `authorizationUrl(...)`, `parseCallback(uri, expectedState)`, `exchange(...)`, `refresh(...)`, `revoke(...)`; `TokenManager(store: TokenStore, client, clock)` mit `accessToken(issuer, key, force: Boolean = false): String` und Regeln aus Protokoll-Notizen §2; `interface TokenStore { load(issuer); save(issuer, tokens); delete(issuer) }`.
- [ ] Step 1: Failing tests – Fälle aus `OIDCTests.swift` und `TokenManagerTests.swift`, die das Protokoll festlegen: Discovery-Prüfungen, Auth-URL-Parameter (`dpop_jkt`, `prompt=login`, `max_age=0`), Callback (`state` falsch, `error=`, fehlender `code`), Code-Tausch mit DPoP-Proof, Nonce-Wiederholung genau einmal, `token_type`-Regeln (DPoP/Bearer/sonst), keine Redirects, `expires_in`-Deckel, Refresh < 60 s, ein Refresh gleichzeitig, Zwangs-Refresh ≤ 2/60 s, Sitzungsende-Fehler, Netzfehler behält Tokens, Revoke.
- [ ] Step 2–5: rot → umsetzen → grün → Commit `feat(android): OIDC client with PKCE and DPoP`.

### Task 6: Push-Bausteine und Relay-Client (`core`)

**Files:** `core/.../push/{RelaySignature.kt,RelayClient.kt,DetailCipher.kt,PushText.kt,PushNotice.kt,PushSwitches.kt}`, Tests.
**Interfaces:** Produces `data class PushClusterConfig(relayUrl, clusterId, subscribeKey, detailKey)`, `data class PushSwitches(red, yellow, green, details) { companion val DEFAULT_NEW; val anyOn }`, `RelaySignature.sign(key, method, path, ts, body): String`, `RelayClient(http, clock)` mit `subscribe(cfg, deviceId, fcmToken, switches)` / `unsubscribe(cfg, deviceId)` → `Result`/`PushError { OFFLINE, UNAUTHORIZED, TOO_MANY_DEVICES, RATE_LIMITED, UNAVAILABLE, SERVER }`, `DetailCipher.open(key, clusterId, blob): PushDetails`, `PushNotice.from(data: Map<String,String>): PushNotice?`, `PushText.render(notice, name: String?, details: PushDetails?, locale): Pair<title, body>`.
- [ ] Step 1: Failing tests `signatureMatchesGoVectors`, `detailOpenMatchesGoVectors` (`testdata/push/vectors.json`), `subscribeSendsSignedJson` (Pfad, Header, `platform: android`, `environment: production`), `errorMapping` (401, 409 too_many_devices, 409 replayed = Erfolg, 429, 503, offline; RFC-9457-Körper), `noticeParsesData`, `textRedWithName` („Produktion ist rot“), `textFallsBackWithoutName`, `textIncludesDetailsWhenDecryptable`, `textIgnoresBrokenDetails`, `englishTexts`.
- [ ] Step 2–5: rot → umsetzen → grün → Commit `feat(android): push building blocks and relay client`.

### Task 7: Watch-Schleife und Demo-Skript (`core`)

**Files:** `core/.../watch/PulseWatcher.kt`, `core/.../demo/{DemoScenario.kt,DemoDriver.kt}`, Tests mit virtueller Zeit (`kotlinx-coroutines-test`).
**Interfaces:** Consumes Task 3. Produces `interface PulseSource { suspend fun open(token: String): Flow<PulseSnapshot> }` und Fehlertypen (`Unauthenticated`, `PermissionDenied`, `Other`), `PulseWatcher(source, tokens: suspend (force: Boolean) -> String, chainValid: () -> Boolean, clock, random)` mit `state: StateFlow<ClusterState>`, `start()`, `stop()`; `DemoScenario.initial(now)`, `DemoDriver(scope, clock)` mit `StateFlow<List<DemoCluster>>`.
- [ ] Step 1: Failing tests – die Verhaltensfälle aus `PulseWatcherTests.swift` (Backoff 1→30 s mit Jitter-Grenzen, Reset nur nach Puls, sofort `NoConnection` bei Fehler, Stall nach `2*interval+10 s`, Unauthenticated → Zwangs-Refresh, Budget, `PermissionDenied` stoppt, `DeviceExpired`, Generationen) und aus `DemoTests.swift` (drei Cluster, Start-Zustände, 6-Schritt-Zyklus je 75 s, Frische alle 5 s).
- [ ] Step 2–5: rot → umsetzen → grün → Commit `feat(android): pulse watcher and demo script`.

### Task 8: Keystore, mTLS, gRPC, Enrollment (`app`)

**Files:** `app/.../security/{DeviceKeys.kt,PinnedTls.kt}`, `app/.../agent/{AgentChannel.kt,Enroller.kt,GrpcPulseSource.kt,PushConfigFetcher.kt}`, Instrumentierte Tests `app/src/androidTest/...` (Emulator).
**Interfaces:** Consumes Task 4, 7. Produces `DeviceKeys.forIssuer(issuer): DeviceKeyMaterial` (Keystore, StrongBox→TEE, wirft `NoSecureHardware`), `PinnedTls.socketFactory(caDer, host, clientChain?, key?)`, `AgentChannel.open(addr, caDer, identity?)`, `Enroller.enroll(cfg, accessToken, key): EnrolledChain`, `GrpcPulseSource : PulseSource`, `PushConfigFetcher.fetch(...): PushAvailability { Available(cfg) | Disabled | AgentTooOld }`.
- [ ] Step 1 (Spike zuerst, eigener Commit): instrumentierter Test `tls13ClientAuthWithKeystoreKey` – MockWebServer mit TLS 1.3, verlangt Client-Zertifikat, Kette `[leaf, CA]` aus Test-PKI, Schlüssel im Keystore; muss grün sein, bevor der Rest gebaut wird. Schlägt er fehl: Ruling im Ledger, Marco fragen.
- [ ] Step 2: Failing tests `keyIsHardwareBackedAndNonExportable`, `keyReusedPerIssuer`, `pinnedTlsRejectsForeignCa`, `pinnedTlsRejectsWrongHostname`, `pinnedTlsRejectsTls12`, `enrollRejectsLeafWithOtherKey`, `pushConfigMapsGrpcCodes` (FailedPrecondition → Disabled, Unimplemented → AgentTooOld) gegen einen In-Prozess-gRPC-Server (grpc-netty-shaded nur in androidTest oder grpc `InProcess`).
- [ ] Step 3–5: umsetzen → `connectedDebugAndroidTest` auf dem Emulator grün → Commit `feat(android): keystore identity, pinned mTLS and gRPC agent client`.

### Task 9: Ablage und App-Modell (`app`)

**Files:** `app/.../store/{SecureFile.kt,ClusterRepository.kt,AndroidTokenStore.kt}`, `app/.../model/AppModel.kt` (ViewModel), Tests (Robolectric für Repository-Logik, instrumentiert für Keystore-Verschlüsselung).
**Interfaces:** Consumes Tasks 2–8. Produces `ClusterRecord(config, enrolledAt, deviceNotAfter, signedInAs, push: PushSwitches?)`, `AppModel` mit `clusters: StateFlow<List<ClusterRow>>`, `overall: StateFlow<Light>`, `add(link)`, `signIn(id)`, `remove(id)`, `setPush(id, switches)`, `pushDefaults`, `startDemo()/endDemo()`.
- [ ] Step 1: Failing tests `fileIsEncryptedAtRest`, `freshInstallWipesKeys`, `removeClusterDeletesChainTokensAndPushEntry`, `demoNeverTouchesRealStore`, `oldRecordsDecodeWithPushOff`.
- [ ] Step 2–5: rot → umsetzen → grün → Commit `feat(android): encrypted store and app model`.

### Task 10: Oberfläche und Login-Ablauf (`app`)

**Files:** `app/.../ui/{Theme.kt,WelcomeScreen.kt,OverviewScreen.kt,DetailScreen.kt,SettingsScreen.kt,ClusterSettingsScreen.kt,DemoBanner.kt,AddClusterScreen.kt}`, `app/.../login/{LoginActivity.kt,RedirectActivity.kt}`, `res/values{,-de}/strings.xml`, App-Symbol aus `apps/ios/KubePulse/Assets.xcassets/AppIcon.appiconset` (adaptive icon), Compose-UI-Tests (Robolectric).
**Interfaces:** Consumes Task 9.
- [ ] Step 1: Failing UI tests `welcomeShowsAddAndDemo`, `demoShowsBannerAndThreeClusters`, `settingsOffersDemoWhileClustersExist`, `detailShowsNotReadyNodesAndCrashingPods`, `germanAndEnglishStringsComplete` (gleiche Schlüssel in beiden `strings.xml`).
- [ ] Step 2: Umsetzen: Material 3, Ampelfarben wie iOS (`apps/ios/KubePulse/Support/Theme.swift`), QR über Google Code Scanner, Intent-Filter `kubepulse://add`, Custom Tabs mit `RedirectActivity` für die Redirect-URI, PKCE-Zustand übersteht Prozess-Tod.
- [ ] Step 3: Grün; Screenshots (Emulator, de, hell/dunkel) nach `~/Documents/kube-pulse/screenshots/android/`.
- [ ] Step 4: Commit `feat(android): screens, sign-in flow and demo`.

### Task 11: Push in der App (`app`)

**Files:** `app/.../push/{KpMessagingService.kt,PushRegistrar.kt,Notifications.kt}`, Manifest, Tests.
**Interfaces:** Consumes Tasks 6, 8, 9.
- [ ] Step 1: Failing tests `newClusterGetsDefaults`, `turningOnAsksPermissionOnce`, `permissionDeniedRevertsSwitch`, `switchesSubscribeWithFcmToken`, `allOffUnsubscribes`, `removeClusterUnsubscribesEvenOffline`, `newFcmTokenResubscribesAll`, `messageForUnknownClusterShowsGenericText`, `messageShowsNameAndDetails`, `disabledAndTooOldShowHint`.
- [ ] Step 2: Umsetzen: Kanal „Cluster-Status“ (hohe Wichtigkeit), Benachrichtigung je Cluster (Tag = `cid`), Tipp öffnet das Cluster-Detail.
- [ ] Step 3–4: grün; Emulator-Probe mit einer echten FCM-Nachricht an das Debug-Gerät (Skript im Scratchpad, Relay-Code lokal mit `~/.config/kube-puls/fcm-relay.json`).
- [ ] Step 5: Commit `feat(android): push notifications per cluster`.

### Task 12: Doku, Datenschutz, Store-Vorbereitung

**Files:** `docs/app-android.md` (de/en), `README.md`, `apps/android/README.md`, `site/public/datenschutz/index.html` und `site/public/en/privacy/index.html` (Android, Zustellung über Google FCM), `apps/android/play/` (Store-Texte de/en, Antworten „Datensicherheit“, Hinweise für die Prüfung mit Demo), Webseite: Android-Hinweis.
- [ ] Step 1: Texte schreiben; `bash site/check.sh` → rc 0.
- [ ] Step 2: Upload-Schlüssel lokal erzeugen (nicht im Repo), `bundleRelease` signiert bauen, `apksigner`/`bundletool` prüfen.
- [ ] Step 3: Commit `docs: android app, privacy and store texts`; code-reviewer, sicherheits-review, PR.
- [ ] Step 4 (nur auf „roll aus“): Upload in den geschlossenen Test per Play API, Testerliste, Einladungslink an Marco.
