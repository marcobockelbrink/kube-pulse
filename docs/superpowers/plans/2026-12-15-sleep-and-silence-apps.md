# Sleep schedule, sign-off and silence: iOS and Android apps

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Both apps let the user switch on "unreachable" notifications, set a sleep schedule per cluster and see "sleeps until …" instead of a bare connection error.

**Architecture:** The relay side is merged (PR #96, #97). The apps add protocol types and the sleep calculation to their platform-neutral module (`KubePulseKit` / `:core`), verified against the shared vectors, then the relay calls, then model and UI. Every task is done for iOS and Android with the same behaviour and the same test names where the frameworks allow.

**Tech Stack:** Swift 6 / SwiftUI / Swift Testing + XCTest (XcodeGen); Kotlin / Compose / JUnit + Robolectric.

**Spec:** `docs/superpowers/specs/2026-12-15-sleep-and-silence-design.md` (sections "Verhalten", "Schlafzeit", "Apps", addendum). Protocol: `docs/relay.md`, `docs/relay-openapi.yaml`, `internal/pushproto/sleep.go`.

## Global Constraints

- Feature parity: every task lands in both apps in the same PR pair; gaps are named.
- Threshold 20 minutes everywhere. Sleep window: start inclusive, end exclusive; DST: a skipped local time moves forward by the gap, a repeated one means its first occurrence. `testdata/push/vectors.json` (`sleep`, `sleep_dst`) is the authority; both apps must pass every case.
- Subscription field `unreachable` is optional on the wire; the apps send it. Default in the app: **on**, for new and for existing subscriptions (the latter on the first start of the new version, only for clusters that already have a switch on).
- Old stored data stays readable: a missing `unreachable` in stored switches reads as "not yet decided" and becomes on.
- A relay that rejects the field (`400 invalid_field`): subscribe once more without it, remember "relay without silence support" for that cluster, hide the switch and the sleep schedule there.
- State read `409 replayed`: retry once after one second with a new timestamp; never treat as success. At most one read per cluster and second.
- The app holds relay address and keys only while a switch is on (unchanged). No switch on: no sleep display, connection error as today.
- Notification texts live in Kit/core code (the iOS extension has no string catalog), German and English, with the local cluster name; unknown cluster: generic text.
- No new permissions, no new dependencies. No secrets or keys in logs.
- Texts (German / English):
  - Switch: „Nicht erreichbar“ / "Unreachable"; footer „Meldet, wenn sich der Cluster 20 Minuten nicht meldet oder nach der Schlafzeit nicht aufwacht.“ / "Notifies you when the cluster has not reported for 20 minutes or does not wake up after its sleep time."
  - Notifications: „<Name> ist nicht erreichbar“ / "<Name> is unreachable"; „<Name> ist nicht aufgewacht“ / "<Name> did not wake up"; „<Name> ist wieder erreichbar“ / "<Name> is reachable again".
  - Status lines: „schläft bis Mo 07:00“ / "sleeps until Mon 07:00"; „abgemeldet seit 14:32“ / "signed off since 14:32"; „nicht erreichbar seit 14:32“ / "unreachable since 14:32"; „sollte seit 07:00 wach sein“ / "should be awake since 07:00". A day name is added when the time is not today.
  - Sleep section: „Schlafzeiten“ / "Sleep times"; templates „Nie“ / "Never", „Abends und am Wochenende“ / "Evenings and weekends" (Mon–Thu 20:00–07:00, Fri 20:00 – Mon 07:00), „Nur Wochenende“ / "Weekends only" (Fri 20:00 – Mon 07:00), „Eigene Zeiten“ / "Custom" (fall-asleep time, wake time, switch „Am Wochenende durchgehend“ / "All weekend"); time zone line „Zeitzone: Europe/Berlin“.

## Review Focus

- A stored subscription from the old app version (no `unreachable`) must still load, in the app and in the iOS notification extension.
- A schedule saved on another device with windows the editor cannot express (e.g. three different nights) must be shown as "Custom (set on another device)" and not be overwritten silently.
- Phone time zone differs from the schedule's zone: "sleeps until" is shown in phone local time, the editor shows the schedule's zone.
- Relay offline while the cluster is also unreachable: the cached schedule decides; without a cache the connection error stays.
- A cluster that reports again: the sleep line disappears immediately, even if the cached relay state still says signed off.

---

### Task 1: Sleep schedule type and calculation (Kit / core)

**Files:** iOS `KubePulseKit/Sources/KubePulseKit/SleepSchedule.swift`, tests `Tests/KubePulseKitTests/SleepScheduleTests.swift`; Android `core/.../core/push/SleepSchedule.kt`, tests `core/src/test/.../core/push/SleepScheduleTest.kt`.

**Interfaces (produce):** `SleepSchedule(tz, windows)`, `SleepWindow(from, to)`, `WeekTime(day 1…7, time "HH:MM")`; `validate()`; `asleep(at) -> until?`; `prevWake(at) -> instant?`; JSON exactly as `internal/pushproto/sleep.go`; `ClusterRelayState(sleep?, lastReport, signedOff?)`; templates `eveningsAndWeekends(tz)`, `weekendsOnly(tz)`, `custom(sleepAt, wakeAt, allWeekend, tz)` and `template(of schedule) -> never | evenings | weekends | custom(…) | foreign`.

- [ ] Test: every case of vectors `sleep` and `sleep_dst` (asleep, until).
- [ ] Test: validation rejects 0 and 15 windows, empty window, day 0/8, "24:00", zone "Local" and unknown zones.
- [ ] Test: templates produce the windows named in the spec; `template(of:)` round-trips and returns `foreign` for other shapes.
- [ ] Implement; run Kit / core tests.

### Task 2: Switch "unreachable" in the stored model

**Files:** iOS `RelayClient.swift` (`PushSwitches`), `PushVault.swift`, `PushCoordinator.swift`; Android `PushSwitches.kt`, `store/ClusterRepository.kt` (`StoreCodec.switches`).

- [ ] Test: stored switches without the field load; `unreachable` then reads as on (iOS: `PushDefaults`, `PushRecord`, keychain `PushEntry`; Android: store codec).
- [ ] Test: `anyOn` is true when only `unreachable` is on (relay keys stay held).
- [ ] Test: default for new clusters has `unreachable` on together with red.
- [ ] Implement tolerant decoding and the new default.

### Task 3: Relay calls

**Files:** iOS `RelayClient.swift`, `PushCoordinator.swift` (`RelayAPI`), fakes in `KubePulseTests`; Android `RelayClient.kt`, `PushRegistrar.kt` (`RelayApi`), `AndroidPush.kt`, `TestEnv.kt` (`FakeRelay`).

**Interfaces (produce):** `subscribe(..., switches)` sends `unreachable`; `putSleep(cfg, deviceID, schedule)`, `deleteSleep(cfg, deviceID)`, `state(cfg, deviceID) -> ClusterRelayState`; new error `relayTooOld` (400 `invalid_field` on subscribe with the field).

- [ ] Test: subscribe body contains `"unreachable":true|false`; signature matches a vector computed with the Go implementation.
- [ ] Test: 400 `invalid_field` → one retry without the field succeeds → result says "no silence support".
- [ ] Test: `putSleep` / `deleteSleep` / `state` use the documented method, path and signature; `state` signs an empty body.
- [ ] Test: `state` with 409 `replayed` retries once with a later timestamp; a second 409 is an error.
- [ ] Test: `state` response with unknown fields or an invalid schedule yields "no schedule", not a crash.
- [ ] Implement by generalising the private `call` (method, path, optional body).

### Task 4: Notifications

**Files:** iOS `PushPayload.swift`, `PushRewrite.swift`; Android `PushNotice.kt`, `PushText.kt`, `Notifications.kt`.

- [ ] Test: `unreachable`, `not_awake`, `reachable` render the texts above in de and en with the cluster name; without a known cluster the generic text.
- [ ] Test: all three are shown only when the switch `unreachable` is on; red/yellow/green rules unchanged.
- [ ] Implement.

### Task 5: Model: relay state, cache, display state

**Files:** iOS `AppModel.swift`, `PushCoordinator.swift`, `KubePulseKit/.../Light.swift`; Android `model/AppModel.kt`, `model/AppTypes.kt`, `core/.../Light.kt`, `store/ClusterRepository.kt`.

**Interfaces (produce):** `SilenceInfo` = `sleeping(until)` | `signedOff(since)` | `unreachable(since)` | `overslept(since wake)`; pure function `silenceInfo(state: ClusterRelayState?, now) -> SilenceInfo?` in Kit / core; the model exposes it per cluster only while the cluster has no live connection.

- [ ] Test (pure): each row of the spec's behaviour table maps to the right `SilenceInfo`; a last report younger than 20 minutes gives none.
- [ ] Test: the model reads the relay state when the cluster list loads and when a cluster loses its connection, at most once per second and cluster; it keeps the last answer per cluster on disk and uses it when the relay is offline.
- [ ] Test: no switch on → no read, no display state. Cluster with "no silence support" → no read.
- [ ] Test: a cluster that is live shows no `SilenceInfo` even with a stale cached state.
- [ ] Test: saving a schedule calls `putSleep`, "Never" calls `deleteSleep`; a failure keeps the previous schedule and surfaces the existing push problem texts.
- [ ] Test: first start of the new version re-subscribes clusters with a switch on, now with `unreachable` on, once.
- [ ] Implement.

### Task 6: UI

**Files:** iOS `Views/PushSection.swift`, new `Views/SleepSection.swift`, `Views/OverviewView.swift`, `Views/ClusterDetailView.swift`, `Support/Theme.swift`, `Localizable.xcstrings`; Android `ui/ClusterSettingsScreen.kt`, new `ui/SleepSection.kt`, `ui/SettingsScreen.kt`, `ui/OverviewScreen.kt`, `ui/DetailScreen.kt`, `ui/Texts.kt`, `ui/Theme.kt`, `res/values*/strings.xml`.

- [ ] Test: every new string key exists in de and en (`PushStringsTests` / `StringsTest`).
- [ ] Test: status-line text for each `SilenceInfo`, with and without day name, in both languages.
- [ ] Test (Android Compose / iOS model-level): the sleep section is hidden without an active switch and for a relay without silence support; a `foreign` schedule shows "Custom (set on another device)" and changing the template asks before replacing it.
- [ ] Implement: switch row below "Green", sleep section below the push section on the cluster settings page, defaults page gets the switch too; sleeping uses a calm colour (new `LightStyle` variant, not red, not the grey of "no connection").
- [ ] Screenshots of list, cluster page and sleep section in light and dark for Marco.

### Task 7: Demo mode

**Files:** iOS `Support/DemoScenario.swift`, `DemoDriver.swift`, `Demo.swift`; Android `core/.../demo/DemoScenario.kt`, `DemoDriver.kt`.

- [ ] Test: the demo has a fourth cluster "Testumgebung" that shows "sleeps until Mon 07:00"; the existing three-cluster script still runs (guards on the first three).
- [ ] Implement.

### Task 8: Privacy and docs

**Files:** `site/public/datenschutz/index.html`, `site/public/en/privacy/index.html`, `AppStore/privacy.md`, `docs/app-ios.md`, `docs/app-android.md`, `README.md`.

- [ ] Text: the relay additionally stores, per cluster ID, the sleep schedule (time zone and weekly windows) and the time of the agent's sign-off, still without names; the apps send the switch "unreachable".
- [ ] `site/tests/check_test.sh` green.
