# Protokollstufe – Agent, Protokoll, CI – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Der Agent kennt seine Protokollstufe, meldet sie im Puls, lehnt zu alte Apps klar ab, und die CI verhindert einen Protokollbruch ohne Stufenerhöhung.

**Architecture:** Zwei Konstanten im Paket `internal/version`; zwei neue Felder im `Pulse`; ein Prüfschritt vorn in den gRPC-Interceptoren (Puls- und Enrollment-Server); ein CI-Job mit `buf breaking` plus Skript, das bei Bruch eine Stufenerhöhung verlangt. Verhalten heute unverändert (alles Stufe 1).

**Tech Stack:** Go, gRPC-Go, protoc (bestehendes `make proto`), buf CLI (fest gepinnt), Bash, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-12-10-protocol-level-design.md`

## Global Constraints

- Heute: `ProtocolLevel = 1`, `MinAppLevel = 1`.
- App → Agent: gRPC-Metadatum `kp-protocol` (Dezimalzahl). Fehlt es → 1 (heutige Apps). Mehrfach, leer, keine Zahl, ≤ 0 oder > 1000000 → `INVALID_ARGUMENT` „bad_protocol“ (eine kaputte App soll auffallen, nicht still als 1 durchgehen).
- Zu alt (`app < MinAppLevel`): `FAILED_PRECONDITION`, Nachricht genau `app_too_old`, Trailer `kp-min-app-level: <MinAppLevel>`; keine Daten, kein Handler-Aufruf; Audit-Zeile mit Grund `app_too_old`.
- Prüfung **vor** der Anmeldeprüfung (verrät nur die Mindeststufe, keine Clusterdaten).
- `Pulse`: `int32 protocol_level = 16; int32 min_app_level = 17;` immer gesetzt.
- Proto-Änderungen in Go, iOS (`make ios-proto`) und Android (Gradle erzeugt selbst) regenerieren; Drift-Tests müssen grün bleiben.
- CI-Regel: Meldet `buf breaking` (gegen `origin/main`, Kategorie `WIRE_JSON`) einen Bruch, muss `ProtocolLevel` gegenüber `origin/main` gestiegen **und** `MinAppLevel == ProtocolLevel` sein, sonst rot. Kein Bruch → grün, egal wie die Zahlen stehen.
- buf-Version fest gepinnt (Download mit SHA-256-Prüfung oder `bufbuild/buf-action` per Commit-SHA).

## Review Focus

- App schickt `kp-protocol` zweimal oder mit Leerzeichen → `bad_protocol`, kein Panic.
- Enrollment-Server (eigener `grpc.Server` ohne Unary-Interceptor heute) prüft ebenso.
- Stream (`WatchPulse`) mit zu alter App → Fehler vor dem ersten Puls, Stream endet.
- CI-Skript auf `main` selbst (kein Vergleichsstand / gleicher Stand) → grün, nicht rot.
- Shallow Clone in Actions: `origin/main` muss vorhanden sein (`fetch-depth: 0` oder gezieltes Fetch).

---

### Task 1: Konstanten und Puls-Felder

**Files:** Modify `internal/version/version.go`, `proto/kubepulse/v1/pulse.proto`, `internal/server/server.go:235` (Puls-Aufbau); regenerierte `*.pb.go`, iOS-Proto; Test in `internal/server/server_test.go`.
**Interfaces:** Produces `version.ProtocolLevel`, `version.MinAppLevel` (untypisierte `const`), `Pulse.ProtocolLevel`, `Pulse.MinAppLevel`.

- [ ] Step 1: Failing test `TestPulseCarriesProtocolLevels` — ein Puls aus dem Server hat `ProtocolLevel == 1` und `MinAppLevel == 1`.
- [ ] Step 2: Run `go test ./internal/server -run TestPulseCarriesProtocolLevels` → FAIL (Feld fehlt / Build-Fehler).
- [ ] Step 3: Konstanten anlegen (Kommentar: wann erhöhen), Proto-Felder 16/17 mit Kommentar, `make proto`, `make ios-proto`, Puls-Aufbau setzt beide.
- [ ] Step 4: Run `go test -race ./...` und iOS-Proto-Drift-Test (falls vorhanden) → PASS.
- [ ] Step 5: Commit `feat(agent): protocol level in pulse`.

### Task 2: Zu alte App ablehnen (Puls- und Enrollment-Server)

**Files:** Create `internal/server/protocol.go`, Test `internal/server/protocol_test.go`; Modify `internal/server/interceptors.go` (unary + stream, vor `authenticate`), `internal/server/enroll.go` (Unary-Interceptor ergänzen).
**Interfaces:** Consumes Task 1 Konstanten. Produces `func checkAppLevel(md metadata.MD, minApp int) error` (gRPC-Status-Fehler oder nil).

- [ ] Step 1: Failing tests:
  - `TestCheckAppLevel` (Tabelle): fehlt → nil; `"1"` → nil; `"0"`, `"-1"`, `"x"`, `""`, `" 1"`, zwei Werte, `"1000001"` → `InvalidArgument` „bad_protocol“; bei `minApp=2`: `"1"` → `FailedPrecondition` „app_too_old“.
  - `TestTooOldAppRejectedBeforeAuth` (über echten Server wie in `secure_test.go`, `MinAppLevel` für den Test auf 2 setzbar): Unary `GetPulse` ohne Token mit `kp-protocol: 1` → `FailedPrecondition`, Trailer `kp-min-app-level: 2`, Handler nicht aufgerufen.
  - `TestTooOldAppStreamEndsBeforeFirstPulse`.
  - `TestEnrollRejectsTooOldApp`.
  - `TestCurrentAppWithoutHeaderStillWorks` (Regression: heutige Apps).
- [ ] Step 2: Run `go test ./internal/server -run 'AppLevel|TooOld|WithoutHeader'` → FAIL.
- [ ] Step 3: Umsetzen. Mindeststufe für Tests injizierbar über ein Feld in `Security`/Enroll-Config (Standard `version.MinAppLevel`), nicht über globale Variable. Trailer per `grpc.SetTrailer` (unary) bzw. `ss.SetTrailer` (stream). Audit-Grund `app_too_old` / `bad_protocol`.
- [ ] Step 4: Run `go test -race ./...` → PASS.
- [ ] Step 5: Commit `feat(agent): reject apps below the minimum protocol level`.

### Task 3: CI-Sperre gegen unbemerkten Protokollbruch

**Files:** Create `scripts/proto-compat.sh`, `scripts/tests/proto_compat_test.sh` (Wegwerf-Git-Repos als Fixtures), `proto/buf.yaml`; Modify `.github/workflows/ci.yml` (neuer Job `proto-compat`), `Makefile` (`proto-compat`).
**Interfaces:** `scripts/proto-compat.sh [AGAINST_REF]` (Standard `origin/main`), Exit 0 ok / 1 Bruch ohne Erhöhung / 2 Werkzeugfehler; liest die Zahlen per `grep` aus `internal/version/version.go` beider Stände.

- [ ] Step 1: Failing test-Skript mit vier Fällen: kein Bruch → 0; Feld entfernt ohne Erhöhung → 1; Feld entfernt mit `ProtocolLevel=2, MinAppLevel=2` → 0; Feld entfernt mit `ProtocolLevel=2, MinAppLevel=1` → 1. Plus: gleicher Stand wie Vergleich → 0.
- [ ] Step 2: Run `bash scripts/tests/proto_compat_test.sh` → FAIL (Skript fehlt).
- [ ] Step 3: Umsetzen; buf gepinnt; CI-Job mit `fetch-depth: 0`, `permissions: contents: read`, Actions per SHA gepinnt; auf `push` nach `main` gegen `HEAD~1`, auf PR gegen `origin/<base>`.
- [ ] Step 4: Run Test-Skript → PASS; `make proto-compat` lokal → 0.
- [ ] Step 5: Commit `ci: block protocol breaks without a level bump`.

### Task 4: Doku

**Files:** Modify `docs/deploy.md` (Abschnitt „Updates und Renovate“: Stufe, was Nutzer sehen), `docs/architecture.md` o. ä. (Protokollstufe), `CHANGELOG.md` falls vorhanden; Spec-Status „umgesetzt (Agent)“.
- [ ] Step 1: Texte de/en wie bestehende Doku, kein neuer Test.
- [ ] Step 2: Commit `docs: protocol level and agent updates`.
