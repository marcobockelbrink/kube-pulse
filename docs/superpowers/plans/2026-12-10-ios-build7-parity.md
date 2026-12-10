# iOS Build 7 (Protokollstufe, „gerade eben“, Sperr-Text) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die iOS-App erkennt unverträgliche Agenten bzw. eine zu alte App je Cluster und zeigt es verständlich an; dazu „gerade eben“ und der korrigierte Sperr-Text.

**Architecture:** Protokoll-Logik im Paket `KubePulseKit` (Konstanten, Metadatum, zwei neue `ClusterState`-Fälle, Watcher hört in diesen Zuständen auf); Anzeige in der App (`AppModel`, Views, `L10n`). Neustart erst über den vorhandenen Vordergrund-Wechsel (`startWatcher` bei Resume).

**Tech Stack:** Swift 6, SwiftUI, grpc-swift 2, Swift Testing (`@Test`), String Catalog `Localizable.xcstrings`.

**Spec:** `docs/superpowers/specs/2026-12-10-ios-build7-parity-design.md` (Grundlage: `docs/superpowers/specs/2026-12-10-protocol-level-design.md`)

## Global Constraints

- App-Stufe `protocolLevel = 1`, `minAgentLevel = 1`; Metadatum `kp-protocol: 1` bei jedem Aufruf (Watch, ListEvents, Enroll).
- Fehlende/0-Werte im Puls gelten als 1 (`protocol_level`, `min_app_level`). Eine fehlende Angabe sperrt nie.
- Agent-Ablehnung: `FAILED_PRECONDITION`, Nachricht `app_too_old`, Trailer `kp-min-app-level` (fehlt er: App-Stufe + 1).
- Ampel in beiden neuen Zuständen Grau; kein Wiederholen bis zum nächsten Start/Vordergrund-Wechsel.
- Texte wie Android (de/en), „App Store“ statt „Play Store“. Demo-Modus unverändert.
- „gerade eben“ / „just now“ für Alter < 5 s.
- Sperr-Text: „nach 5 Minuten oder länger im Hintergrund“ / „after 5 minutes or more in the background“.
- Store: `https://apps.apple.com/app/id6844105474`; TestFlight: `itms-beta://beta.itunes.apple.com/v1/app/6844105474`.
- Test zuerst je Verhalten, rot zeigen (Marco), dann umsetzen. `make -C apps/ios check` grün vor dem Commit-Ende.

## Review Focus

- Alter Agent ohne die neuen Felder (0/0) → normales Grün/Gelb/Rot, nie „Agent zu alt“.
- Agent verlangt höhere App-Stufe mitten im laufenden Stream (Puls mit `min_app_level = 2`) → Zustand wechselt, Watcher endet.
- `FAILED_PRECONDITION` mit anderer Nachricht als `app_too_old` → bleibt „Keine Verbindung“ (keine Fehlklassifizierung).
- Zurück in den Vordergrund nach „App-Update nötig“ → genau ein neuer Versuch, keine Schleife.
- Demo-Modus zeigt nie die neuen Zustände.

---

### Task 1: Protokollstufe im Paket (KubePulseKit)

**Files:**
- Create: `apps/ios/KubePulseKit/Sources/KubePulseKit/ProtocolLevel.swift`
- Modify: `apps/ios/KubePulseKit/Sources/KubePulseKit/AgentConnection.swift` (Metadaten in `enroll`, `listEvents`, `watch`; `bearer(_:)`)
- Modify: `apps/ios/KubePulseKit/Sources/KubePulseKit/Light.swift` (`ClusterState`, `light(of:now:)`)
- Modify: `apps/ios/KubePulseKit/Sources/KubePulseKit/PulseWatcher.swift` (`classify`, `run`, `watch`, `set`-Gleichheit)
- Test: `apps/ios/KubePulseKit/Tests/KubePulseKitTests/PulseWatcherTests.swift`, `AgentConnectionTests.swift`, `TestAgent.swift` (zeichnet `kp-protocol` auf, kann `app_too_old` antworten, Puls mit Stufen senden)

**Interfaces:**
- Produces:
  - `public enum ProtocolLevel { public static let app: Int32 = 1; public static let minAgent: Int32 = 1; public static let metadataKey = "kp-protocol"; public static func effective(_ v: Int32) -> Int32 /* v <= 0 → 1 */ }`
  - `ClusterState.updateRequired(minAppLevel: Int32)` und `ClusterState.agentTooOld`
  - `public enum AgentConnectionError` bekommt `case appTooOld(minAppLevel: Int32)`; `enroll` wirft ihn bei `failedPrecondition` + `app_too_old`.
  - `static func compatibility(of pulse: Kubepulse_V1_Pulse) -> ClusterState?` in `PulseWatcher` (nil = passt).

- [ ] **Step 1: Failing tests**
  - `@Test func sendsProtocolLevelOnEveryCall()` — TestAgent zeichnet `kp-protocol` für watch, listEvents, enroll auf; erwartet jeweils `"1"`.
  - `@Test func pulseDemandingNewerAppIsUpdateRequiredAndStops()` — Puls `minAppLevel = 2` → Zustand `.updateRequired(minAppLevel: 2)`, danach keine weitere Verbindung (Zähler der Verbindungen bleibt 1 nach 2 × Backoff).
  - `@Test func agentBelowMinimumIsAgentTooOld()` — mit `minAgent` testweise 2 über `compatibility`: Puls `protocolLevel = 1` → `.agentTooOld`; `protocolLevel = 0` und `minAgent = 1` → nil.
  - `@Test func oldAgentWithoutLevelsStaysLive()` — Puls mit 0/0 → `.live`.
  - `@Test func appTooOldRejectionIsUpdateRequired()` — TestAgent antwortet `FAILED_PRECONDITION` `app_too_old` mit Trailer `kp-min-app-level: 3` → `.updateRequired(minAppLevel: 3)`; ohne Trailer → `minAppLevel: 2`.
  - `@Test func otherFailedPreconditionStaysNoConnection()` — Nachricht `"other"` → `.noConnection`.
  - `@Test func enrollRejectedAsTooOldThrowsAppTooOld()` — `enroll` wirft `AgentConnectionError.appTooOld(minAppLevel: 3)`.
  - `light(of: .updateRequired(minAppLevel: 2), now:) == .grey`, ebenso `.agentTooOld`.
- [ ] **Step 2: Run** `make -C apps/ios test-kit` → FAIL (Typen/Fälle fehlen bzw. Assertions). Marco den roten Lauf zeigen, auf OK warten.
- [ ] **Step 3: Implement** — `compatibility` vergleicht `effective(pulse.minAppLevel) > app` → `.updateRequired(minAppLevel:)`, `effective(pulse.protocolLevel) < minAgent` → `.agentTooOld`; in `watch` vor `update(.live…)` prüfen, bei Treffer Zustand setzen und mit eigenem Fehler enden; `classify` bekommt `case updateRequired(Int32)`; `run` setzt den Zustand und `return` (wie `.notAuthorized`). `minAgent` für den Test injizierbar (Parameter mit Standardwert), kein globaler Zustand.
- [ ] **Step 4: Run** `make -C apps/ios test-kit` → PASS.
- [ ] **Step 5: Commit** `feat(ios): protocol level in KubePulseKit (kp-protocol, update required, agent too old)`

### Task 2: Anzeige in der App

**Files:**
- Create: `apps/ios/KubePulse/Support/StoreLink.swift`
- Modify: `apps/ios/KubePulse/AppModel.swift` (`observe`, `reason`, neues `var needsAppUpdate: Bool`), `KubePulse/Views/ClusterDetailView.swift` (Hinweis + Knopf), `KubePulse/Views/OverviewView.swift` (Sammelhinweis oben), `KubePulse/Support/L10n.swift` (`UserMessage.text` für `AgentConnectionError.appTooOld`), `KubePulse/Localizable.xcstrings`, alle weiteren erschöpfenden `switch` über `ClusterState`.
- Test: `apps/ios/KubePulseTests/AppModelTests.swift`, `KubePulseTests.swift`

**Interfaces:**
- Consumes: Task 1 (`ClusterState.updateRequired`, `.agentTooOld`, `AgentConnectionError.appTooOld`).
- Produces: `enum StoreLink { static func url(isTestFlight: Bool) -> URL; static var isTestFlight: Bool /* appStoreReceiptURL?.lastPathComponent == "sandboxReceipt" */ }`

Texte (de / en):
- `state.updateRequired`: „App-Update nötig“ / „App update required“
- `state.agentTooOld`: „Agent zu alt“ / „Agent too old“
- `note.updateRequired`: „Der Agent dieses Clusters braucht eine neuere Version von Kube Puls. Aktualisiere die App, um den Cluster wieder zu sehen.“ / „This cluster's agent needs a newer version of Kube Puls. Update the app to see the cluster again.“
- `note.agentTooOld`: „Der Agent dieses Clusters ist zu alt für diese App. Bitte deinen Admin, den kube-pulse-Agenten zu aktualisieren.“ / „This cluster's agent is too old for this app. Ask your admin to update the kube-pulse agent.“
- `update.openStore`: „Im App Store öffnen“ / „Open in the App Store“
- `update.banner`: „Ein Cluster braucht eine neuere Version der App.“ / „A cluster needs a newer version of the app.“
- `error.appTooOld`: „Dieser Cluster braucht eine neuere Version von Kube Puls. Aktualisiere die App im App Store.“ / „This cluster needs a newer version of Kube Puls. Update the app in the App Store.“

- [ ] **Step 1: Failing tests**
  - `@Test func updateRequiredShowsReasonAndBanner()` — Cluster im Zustand `.updateRequired(minAppLevel: 2)` → `reason(language: "de") == "App-Update nötig"`, `model.needsAppUpdate == true`; nur `.agentTooOld` → `reason == "Agent zu alt"`, `needsAppUpdate == false`.
  - `@Test func newStatesWriteNoEventLogEntry()` — Wechsel in beide Zustände legt keinen Verlaufseintrag an (Ruling: wie `.deviceExpired`).
  - `@Test func enrollmentTooOldShowsAppTooOldMessage()` — `UserMessage.text(for: AgentConnectionError.appTooOld(minAppLevel: 2))` == `error.appTooOld` (de).
  - `@Test func storeLinkPointsToTestFlightOrAppStore()` — `url(isTestFlight: true).absoluteString == "itms-beta://beta.itunes.apple.com/v1/app/6844105474"`, `false` → `"https://apps.apple.com/app/id6844105474"`.
  - `@Test func resumeRetriesOnceAfterUpdateRequired()` — nach `.updateRequired` keine neue Verbindung bis Resume; nach Resume genau eine.
- [ ] **Step 2: Run** `make -C apps/ios test-app` → FAIL. Marco zeigen, OK abwarten.
- [ ] **Step 3: Implement** — Zustände in `reason`, `observe` (`break`), Detail-Hinweis mit Knopf (`openURL(StoreLink.url(isTestFlight: StoreLink.isTestFlight))`, nur bei `.updateRequired`), Sammelhinweis in der Übersicht wenn `needsAppUpdate`; Strings in den Katalog.
- [ ] **Step 4: Run** `make -C apps/ios test-app` → PASS.
- [ ] **Step 5: Commit** `feat(ios): show update required / agent too old with store button`

### Task 3: „gerade eben“

**Files:**
- Modify: `apps/ios/KubePulse/Support/L10n.swift` (`age(since:now:language:)`), `KubePulse/Localizable.xcstrings` (`age.justNow`)
- Test: `apps/ios/KubePulseTests/KubePulseTests.swift`

- [ ] **Step 1: Failing test** `@Test func ageUnderFiveSecondsIsJustNow()` — `age(since: t, now: t + 4, language: "de") == "gerade eben"`, `"en"` → `"just now"`; `now: t + 5` → `"vor 5 s"`; negativ (Uhr vorgestellt) → `"gerade eben"`.
- [ ] **Step 2: Run** `make -C apps/ios test-app` → FAIL; Marco zeigen.
- [ ] **Step 3: Implement** — Konstante `justNowSeconds = 5` in `L10n`, Zweig vor `age.seconds`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(ios): "gerade eben" for pulses under 5 seconds`

### Task 4: Sperr-Text und Abschluss

**Files:**
- Modify: `apps/ios/KubePulse/Localizable.xcstrings` (`settings.lockFooter`), `docs/app-ios.md` (de + en), `apps/ios/AppStore/de-DE/testflight_what_to_test.txt`, `apps/ios/AppStore/en-US/testflight_what_to_test.txt` (Sperr-Zeile; neuer Punkt zur Protokollstufe nur wenn die Datei Neuerungen auflistet)

- [ ] **Step 1:** Texte ändern (de „nach 5 Minuten oder länger im Hintergrund“, en „after 5 minutes or more in the background“). Kein neuer Test (reiner Text).
  Dazu in `docs/app-ios.md` (de + en) ein kurzer Absatz zu „App-Update nötig“ / „Agent zu alt“ wie in `docs/app-android.md`.
- [ ] **Step 2: Run** `set -o pipefail; make -C apps/ios check` → grün.
- [ ] **Step 3: Commit** `docs(ios): lock wording "5 minutes or more", protocol level in app docs`
