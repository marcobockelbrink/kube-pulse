# iOS QR-Scanner Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** QR-Code im Hinzufügen-Blatt direkt in der App scannen (Gleichstand mit Android).
**Architecture:** Reine Entscheidungen (`QRScan.availability`, `QRScan.link(from:)`) in der App, testbar; `QRScannerView` hüllt `DataScannerViewController`; Ergebnis geht in `AppModel.add(link:)`.
**Tech Stack:** SwiftUI, VisionKit, AVFoundation (nur Erlaubnis-Status), XCTest.
**Spec:** `docs/superpowers/specs/2026-12-11-ios-qr-scanner-design.md`

## Global Constraints
- Deployment iOS 26, Swift 6 strikt; Texte de/en im String-Katalog (Format: `json.dumps(…, ensure_ascii=False, indent=2)`, sortiert, ohne Zeilenende).
- Kein Kontakt zum Cluster vor der Bestätigung; keine neuen Abhängigkeiten.

## Review Focus
- Erlaubnis `.restricted` (Bildschirmzeit) → wie abgelehnt behandeln.
- Code mit Leerzeichen/Zeilenumbruch → `add(link:)` trimmt schon.
- Zweiter Code, während der erste verarbeitet wird → nur einmal `add(link:)`.
- Erlaubnis wird in den Einstellungen nachträglich erteilt → beim Zurückkehren neu prüfen.
- Offene Bestätigung vorhanden → `error.pendingOpen` wie beim Einfügen.

---

### Task 1: Entscheidungen

**Files:** Create `apps/ios/KubePulse/Support/QRScan.swift`; Test `apps/ios/KubePulseTests/QRScanTests.swift`

**Interfaces — Produces:**
- `enum QRScanAvailability: Equatable { case ready, denied, unsupported }`
- `QRScan.availability(supported: Bool, available: Bool, camera: AVAuthorizationStatus) -> QRScanAvailability`
- `QRScan.link(from payloads: [String]) -> String?`

- [ ] Step 1: Tests `testAvailability` (nicht unterstützt → `.unsupported`; denied/restricted → `.denied`; notDetermined/authorized → `.ready`, `available: false` bei authorized → `.unsupported`) und `testPrefersSetupLink` (`["https://x", "kubepulse://add?a"]` → `"kubepulse://add?a"`; `["foo"]` → `"foo"`; `[]` → `nil`).
- [ ] Step 2: RED zeigen, Marcos OK abwarten.
- [ ] Step 3: Umsetzen. Step 4: `make -C apps/ios test-app` → grün. Step 5: Commit `feat(ios): qr scan decisions`.

### Task 2: Scanner-Blatt, Knopf, Texte, Doku

**Files:** Create `apps/ios/KubePulse/Views/QRScannerView.swift`; Modify `AddClusterView.swift`, `Localizable.xcstrings`, `InfoPlist.xcstrings`, `project.yml` (`NSCameraUsageDescription`), `docs/app-ios.md`, `site/public/datenschutz/index.html`, `site/public/en/privacy/index.html`, `apps/ios/AppStore/*/testflight_what_to_test.txt`.

- [ ] Step 1: Test `testScannerStringsExistInBothLanguages` (Schlüssel `add.scanQR`, `add.scanHint`, `add.scanDenied`, `add.openSettings`, `NSCameraUsageDescription` in de/en).
- [ ] Step 2: RED zeigen, OK abwarten.
- [ ] Step 3: Umsetzen: Knopf nur bei `.ready`/`.denied` und nicht in der Demo; `.denied` → Hinweis + Knopf `UIApplication.openSettingsURLString`; Verfügbarkeit bei `scenePhase == .active` neu prüfen; Scanner `recognizedDataTypes: [.barcode(symbologies: [.qr])]`, erster Treffer schließt das Blatt und ruft einmal `model.add(link:)`.
- [ ] Step 4: `set -o pipefail; make -C apps/ios check` → grün; Simulator-Screenshot des Hinzufügen-Blatts (Knopf fehlt im Simulator – mit Hinweis dazu).
- [ ] Step 5: Commit `feat(ios): scan setup qr code in the app`.
