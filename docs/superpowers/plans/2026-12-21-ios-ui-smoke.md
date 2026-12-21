# iOS-UI-Rundgang (Rauchprobe) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ein XCUITest-Ziel `KubePulseUITests` läuft einen Rundgang durch die iOS-App: Übersicht, Detail, Verlauf, App-Einstellungen, Cluster-Einstellungen sowie Umbenennen mit Wiederherstellen. Er läuft lokal und in der CI.

**Architecture:** Die Tests starten die App mit `-KPDemo mixed` (nur in Debug-Builds, `Support/Demo.swift`). Das sind Demo-Daten in `DemoStore` im Arbeitsspeicher, ohne Netz und Keychain, und `isDemo` bleibt `false`, also ist der Stift sichtbar. An schwer auffindbare Bedienelemente kommen `accessibilityIdentifier`. Ein Check belegt, dass der Release-Build kein `-KPDemo` enthält.

**Tech Stack:** Swift, XCUITest, XcodeGen (`project.yml`), make, GitHub Actions (self-hosted Runner `kube-pulse`)

**Spec:** `docs/superpowers/specs/2026-12-21-ios-ui-smoke-design.md`

## Global Constraints

- Start immer mit `launchArguments = ["-KPDemo", "mixed", "-AppleLanguages", "(de)", "-AppleLocale", "de_DE"]`.
- Kein neuer App-Code außer `accessibilityIdentifier` (kein Verhalten ändern).
- Warten nur mit `waitForExistence(timeout:)`, niemals mit `sleep`.
- Simulator und Signatur wie `test-app`: `$(DESTINATION)` und `$(SIM_SIGNING)` aus `apps/ios/Makefile`.
- `make -C apps/ios test` darf die UI-Tests nicht mitlaufen lassen (`-skip-testing:KubePulseUITests`).
- Identifier-Schema: `kp.<bildschirm>.<element>`, z. B. `kp.overview.settings`.

## Review Focus

- Der Rundgang darf nicht von der Uhrzeit abhängen. Demo-Zeiten sind relativ („seit 34 min“), deshalb prüft der Test keine Zeit-Texte.
- Er muss auf einem frisch angelegten Simulator laufen: Das Benachrichtigungs-Popup darf nicht blockieren. Push fragt in `-KPDemo` ohne `-KPDemoPush` nicht.
- Nach dem Umbenennen soll der Übersichts-Name stimmen, nicht nur der Name in den Einstellungen.
- Der Release-Check braucht eine Gegenprobe, sonst prüft er womöglich die falsche Datei.
- `make test` bleibt so schnell wie heute.

---

### Task 1: UI-Test-Ziel, make-Ziel und erster Starttest

**Files:**
- Modify: `apps/ios/project.yml` (neues Ziel `KubePulseUITests`, `type: bundle.ui-testing`, `platform: iOS`, `sources: [KubePulseUITests]`, `dependencies: [target: KubePulse]`, Bundle-ID `io.github.marcobockelbrink.kubepulse.uitests`, `GENERATE_INFOPLIST_FILE: YES`, `TEST_TARGET_NAME: KubePulse`; unter `scheme.testTargets` ergänzen)
- Modify: `apps/ios/Makefile` (`test-app` mit `-skip-testing:KubePulseUITests`; neues Ziel `ui-test: project simulator` mit `-only-testing:KubePulseUITests`)
- Create: `apps/ios/KubePulseUITests/SmokeTests.swift`

**Interfaces:**
- Produces: `final class SmokeTests: XCTestCase` mit `func launchDemo() -> XCUIApplication` (setzt die Startparameter aus Global Constraints, `continueAfterFailure = false`).

- [ ] **Step 1: Test** `testOverviewShowsDemoClusters`: Nach `launchDemo()` stehen `app.staticTexts["Produktion"]`, `["Staging"]` und `["docker-lab"]` da (`waitForExistence(timeout: 10)`).
- [ ] **Step 2:** `make -C apps/ios ui-test` → grün. `make -C apps/ios test-app` → läuft ohne UI-Tests.
- [ ] **Step 3: Commit** `test(ios): UI-Test-Ziel und Starttest`

### Task 2: Rundgang durch Detail, Verlauf und Einstellungen

**Files:**
- Modify: `apps/ios/KubePulse/Views/OverviewView.swift` (Identifier an Zahnrad `kp.overview.settings` und Verlauf-Knopf `kp.overview.history`)
- Modify: weitere Views nur, wo ein Element sonst nicht eindeutig zu finden ist
- Test: `apps/ios/KubePulseUITests/SmokeTests.swift`

- [ ] **Step 1: Test** `testTourThroughScreens`:
  1. „Produktion“ antippen; im Detail erscheint `worker-6c8d5f7b9-hq4zt` (hängender Pod der Demo). Zurück.
  2. `kp.overview.history` antippen; die Liste zeigt mindestens einen Eintrag. Zurück.
  3. `kp.overview.settings` antippen; die App-Einstellungen zeigen die Zeile „Produktion“.
  4. „Produktion“ antippen; die Cluster-Einstellungen zeigen die Abschnitte „Benachrichtigungen“, „Schlafzeit“ und „Nodes“. Für jeden Abschnitt, den die Demo ohne Agent-Antwort ausblendet, gilt: im Test den sichtbaren Abschnitt prüfen und das Ausblenden in einem Kommentar begründen.
- [ ] **Step 2:** Laufen lassen. Fehlt ein Element, den Identifier setzen und wiederholen, bis grün.
- [ ] **Step 3:** `make -C apps/ios test` grün (Unit-Tests unberührt).
- [ ] **Step 4: Commit** `test(ios): UI-Rundgang durch Detail, Verlauf und Einstellungen`

### Task 3: Umbenennen über den Stift

**Files:**
- Modify: `apps/ios/KubePulse/Views/ClusterSettingsView.swift` (Identifier `kp.cluster.name` an der Namenszeile, `kp.cluster.restoreName` an „Originalnamen wiederherstellen“, `kp.rename.field` und `kp.rename.save` im Umbenennen-Blatt)
- Test: `apps/ios/KubePulseUITests/SmokeTests.swift`

- [ ] **Step 1: Test** `testRenameAndRestoreOriginalName`:
  1. Einstellungen → „Produktion“ öffnen.
  2. Über `kp.cluster.name` das Blatt öffnen, das Feld leeren und „Live“ eingeben, dann `kp.rename.save`.
  3. Prüfen: `kp.cluster.name` zeigt „Live“, und nach dem Zurückgehen zeigt die Übersicht „Live“, nicht mehr „Produktion“.
  4. `kp.cluster.restoreName` antippen; wieder „Produktion“, und `kp.cluster.restoreName` ist verschwunden.
- [ ] **Step 2:** Laufen lassen, bis grün.
- [ ] **Step 3: Commit** `test(ios): Umbenennen und Originalnamen im UI-Rundgang`

### Task 4: Release enthält den Demo-Start nicht

**Files:**
- Modify: `apps/ios/scripts/check-no-software-key.sh` (zweite Nadel im selben Geräte-Release-Build, damit kein zweiter Build nötig ist): Der String `-KPDemo` darf in keinem Mach-O der App stehen. Gegenprobe: Der String `-KPDemo` MUSS im Debug-Simulator-Build stehen, den `ui-test` gebaut hat. Fehlt dieser Build, wird die Gegenprobe übersprungen und die Ausgabe sagt das. Alternative ohne Debug-Build: ein Release-String als Gegenprobe, der sicher drin ist, z. B. `error.saveClusters`. Der Bauende wählt eine der beiden und begründet die Wahl im Skriptkopf.
- Modify: Skriptkopf beschreibt beide Nadeln.

- [ ] **Step 1:** Rot belegen: Im Skript die Nadel vorübergehend auf einen String setzen, der im Release-Build sicher vorkommt → das Skript schlägt fehl. Zurücksetzen.
- [ ] **Step 2:** `apps/ios/scripts/check-no-software-key.sh` → ok.
- [ ] **Step 3: Commit** `test(ios): Release-Build ohne Demo-Startparameter prüfen`

### Task 5: CI-Schritt und Doku

**Files:**
- Modify: `.github/workflows/ios.yml` (nach „make -C apps/ios test“ ein eigener Schritt `UI-Rundgang` mit `make -C apps/ios ui-test`, `timeout-minutes: 20`)
- Modify: `docs/app-ios.md` (Abschnitt Tests, DE und EN: was der Rundgang prüft, `make -C apps/ios ui-test`, Startparameter `-KPDemo`)

- [ ] **Step 1:** `make -C apps/ios check` und `make -C apps/ios test` und `make -C apps/ios ui-test` lokal grün.
- [ ] **Step 2: Commit** `ci(ios): UI-Rundgang als eigener Schritt`
- [ ] **Step 3:** PR. Die CI muss auf dem self-hosted Runner grün sein, inklusive des neuen Schritts.
