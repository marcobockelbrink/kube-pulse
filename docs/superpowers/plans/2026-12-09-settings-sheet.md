# Einstellungsblatt (Teil 1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Das Einstellungsblatt nach Entwurf B neu gliedern (Cluster-Unterseite, „Über“ mit Datenschutz/Impressum/GitHub, Versionszeile ganz unten), die Agent-Version je Cluster anzeigen und die Webseite um ein eigenes Impressum ergänzen.

**Architecture:** Der Agent bekommt ein Paket `internal/version` (per `-ldflags` gesetzt) und liefert die Version im Puls (`agent_version = 15`). Die App gliedert `SettingsView` neu, ergänzt `ClusterSettingsView` als Unterseite und hält Links und Versionstext in kleinen, testbaren Helfern. Die Webseite bekommt `/impressum/` und `/en/imprint/`; Datenschutz nennt den Verantwortlichen direkt.

**Tech Stack:** Go 1.26, protobuf (protoc 36.2, protoc-gen-go, grpc-swift-2), SwiftUI/XCTest, statische HTML-Seite mit `site/check.sh`.

**Spec:** `docs/superpowers/specs/2026-12-09-push-feedback-design.md` (Abschnitte „Reihenfolge“, „Teil 1“, „Webseite: Datenschutz und Impressum“).

## Global Constraints

- Agent bleibt rein lesend; keine neuen RBAC-Rechte, keine ausgehenden Verbindungen.
- Proto-Feldnummern sind stabil; neues Feld `string agent_version = 15;` in `Pulse`, kein Umnummerieren.
- Ältere Agents ohne Feld: App zeigt „unbekannt“ / „unknown“.
- Webseiten-URL: `https://kube-puls.bockelbrink.net`; Pfade de `/datenschutz/`, `/impressum/`; en `/en/privacy/`, `/en/imprint/`; GitHub `https://github.com/marcobockelbrink/kube-pulse`.
- Impressum (§ 5 DDG): Marco Bockelbrink, Hasenweg 7, 32051 Herford, Deutschland; E-Mail app@bockelbrink.net; verantwortlich für den Inhalt: Marco Bockelbrink, Anschrift wie oben; Art des Angebots: privates, kostenloses Projekt ohne Verkauf, Werbung oder Vertragsabschluss.
- Keine Server-Infrastruktur-Details (Host, Pfade, IP, Container) im Repo; `site/deploy.env` nie committen.
- Alle neuen App-Texte in `Localizable.xcstrings` auf Deutsch und Englisch.
- Push-Schalter und „Voreinstellung für neue Cluster“ gehören zu Teil 3 und erscheinen hier **nicht**; „Feedback senden“ gehört zu Teil 2.
- Seiten bestehen `bash site/check.sh` (kein Inline-Style/-Script, hreflang-Paare).
- Webseite und App werden erst auf Marcos „roll aus“ ausgerollt.

## Review Focus

- Gerät mit Sprache weder de noch en (z. B. fr): Links müssen auf die englischen Seiten zeigen.
- Cluster wird auf der Unterseite entfernt: Unterseite schließt sich, Liste stimmt, kein Absturz durch fehlenden Datensatz.
- Agent ohne Versions-Build (lokal `go run`): zeigt „dev“, nicht leer.
- Kein Puls geladen (Cluster offline): Agent-Version „unbekannt“, Unterseite bleibt bedienbar.
- Kopieren der Versionszeile liefert genau „Kube Puls <v> (Build <b>)“ ohne Zeilenumbruch.

---

### Task 1: Agent-Version im Puls

**Files:**
- Create: `internal/version/version.go`
- Modify: `proto/kubepulse/v1/pulse.proto` (Message `Pulse`), regenerierte Dateien unter `gen/` und `apps/ios/KubePulseKit/Sources/KubePulseKit/Generated/`
- Modify: `internal/server/server.go` (`toProto`)
- Modify: `Dockerfile` (ARG `VERSION`, ldflags), `.github/workflows/image.yml` (build-arg)
- Test: `internal/server/server_test.go`

**Interfaces:**
- Produces: `version.Version string` (Standard `"dev"`); Proto-Feld `Pulse.agent_version` (Go `AgentVersion`, Swift `agentVersion`).

- [ ] **Step 1: Failing test** in `server_test.go`:

```go
func TestGetPulseCarriesAgentVersion(t *testing.T) {
	old := version.Version
	version.Version = "1.2.3"
	t.Cleanup(func() { version.Version = old })
	// Store mit einem Puls befüllen wie in TestGetPulse, dann:
	got, err := srv.GetPulse(ctx, &kubepulsev1.GetPulseRequest{})
	if err != nil { t.Fatal(err) }
	if got.GetAgentVersion() != "1.2.3" { t.Fatalf("agent_version = %q", got.GetAgentVersion()) }
}
```
Ergänze in `TestProtoFieldNumbersStable` die Erwartung `agent_version` = 15.

- [ ] **Step 2:** `go test ./internal/server/ -run 'AgentVersion|FieldNumbers'` → FAIL (Feld/Paket fehlt, Kompilierfehler).
- [ ] **Step 3:** Feld `string agent_version = 15;` mit Kommentar („Build version of the agent, e.g. 0.3.0; "dev" for local builds.“) in `Pulse`; `make proto` und `make -C apps/ios proto`; `internal/version/version.go` mit `var Version = "dev"`; `toProto` setzt `AgentVersion: version.Version`.
- [ ] **Step 4:** Dockerfile: `ARG VERSION=dev` in der Build-Stufe, ldflags `-s -w -X github.com/marcobockelbrink/kube-pulse/internal/version.Version=${VERSION}` (Modulpfad aus `go.mod` übernehmen). `image.yml`: `build-args: VERSION=${{ steps.meta.outputs.version }}`.
- [ ] **Step 5:** `set -o pipefail; go test -race ./... && go vet ./...` → PASS; Proto-Drift-Prüfung (`git diff --exit-code gen/` nach erneutem `make proto`) sauber.
- [ ] **Step 6: Commit** `feat(agent): report agent version in pulse`

### Task 2: Webseite – eigenes Impressum, Verantwortlicher direkt

**Files:**
- Create: `site/public/impressum/index.html`, `site/public/en/imprint/index.html`
- Modify: `site/public/datenschutz/index.html`, `site/public/en/privacy/index.html`, alle Fußzeilen (`site/public/index.html`, `site/public/en/index.html`, `site/public/support/index.html`, `site/public/en/support/index.html`), `site/public/sitemap.xml`, `site/check.sh` (`pair_of`: `impressum` ↔ `en/imprint`)

- [ ] **Step 1: Failing check:** `pair_of` um `impressum) echo "en/imprint"` und `en/imprint) echo "impressum"` erweitern, dann `bash site/check.sh` → muss mit Befund zu fehlenden Links/Seiten scheitern, sobald die Fußzeilen auf `/impressum/` zeigen (Fußzeilen zuerst umstellen).
- [ ] **Step 2:** Impressumsseiten im Aufbau der Datenschutzseite (gleiche Kopf-/Fußzeile, Sprachumschalter, keine Inline-Styles) mit den Angaben aus den Global Constraints; englisch als „Legal notice“ mit Hinweis, dass die deutsche Fassung maßgeblich ist.
- [ ] **Step 3:** Datenschutz de/en: „Verantwortlicher: siehe Impressum“ ersetzen durch Name, Anschrift und app@bockelbrink.net; Kontaktzeile auf app@bockelbrink.net (GitHub-Issues zusätzlich erlaubt). Kein Verweis mehr auf `bockelbrink.net/impressum`.
- [ ] **Step 4:** Sitemap um beide Seiten mit hreflang-Paar ergänzen.
- [ ] **Step 5:** `bash site/check.sh` → Exit 0; `grep -rn "bockelbrink.net/impressum" site/public` → keine Treffer.
- [ ] **Step 6: Commit** `feat(site): own imprint page and direct controller details`

### Task 3: App-Helfer für Links und Versionen

**Files:**
- Create: `apps/ios/KubePulse/Support/AppInfo.swift`
- Test: `apps/ios/KubePulseTests/AppInfoTests.swift`

**Interfaces:**
- Produces:
  - `enum SiteLinks { static func privacy(for locale: Locale) -> URL; static func imprint(for locale: Locale) -> URL; static let github: URL }`
  - `enum AppInfo { static func versionLine(info: [String: Any]?) -> String }` → `"Kube Puls 1.2 (Build 7)"`, fehlende Werte als `"?"`
  - `enum AgentVersionText { static func display(_ raw: String?) -> String }` → `nil`/leer → lokalisiert „unbekannt“/„unknown“, sonst unverändert

- [ ] **Step 1: Failing tests:**

```swift
func testPrivacyLinkFollowsLanguage() {
  XCTAssertEqual(SiteLinks.privacy(for: Locale(identifier: "de_DE")).absoluteString, "https://kube-puls.bockelbrink.net/datenschutz/")
  XCTAssertEqual(SiteLinks.privacy(for: Locale(identifier: "en_US")).absoluteString, "https://kube-puls.bockelbrink.net/en/privacy/")
  XCTAssertEqual(SiteLinks.privacy(for: Locale(identifier: "fr_FR")).absoluteString, "https://kube-puls.bockelbrink.net/en/privacy/")
}
func testImprintLinkFollowsLanguage() {
  XCTAssertEqual(SiteLinks.imprint(for: Locale(identifier: "de_AT")).absoluteString, "https://kube-puls.bockelbrink.net/impressum/")
  XCTAssertEqual(SiteLinks.imprint(for: Locale(identifier: "fr_FR")).absoluteString, "https://kube-puls.bockelbrink.net/en/imprint/")
}
func testVersionLine() {
  XCTAssertEqual(AppInfo.versionLine(info: ["CFBundleShortVersionString": "1.2", "CFBundleVersion": "7"]), "Kube Puls 1.2 (Build 7)")
  XCTAssertEqual(AppInfo.versionLine(info: nil), "Kube Puls ? (Build ?)")
}
func testAgentVersionFallsBackToUnknown() {
  XCTAssertEqual(AgentVersionText.display("0.3.0"), "0.3.0")
  XCTAssertEqual(AgentVersionText.display(""), String(localized: "cluster.agentVersionUnknown"))
  XCTAssertEqual(AgentVersionText.display(nil), String(localized: "cluster.agentVersionUnknown"))
}
```

- [ ] **Step 2:** `make -C apps/ios test-app` (bzw. nur `AppInfoTests`) → FAIL (Typen fehlen).
- [ ] **Step 3:** Helfer umsetzen; Sprache über `locale.language.languageCode == .german`. Schlüssel `cluster.agentVersionUnknown` (de „unbekannt“, en „unknown“) anlegen. `SettingsView.version` entfällt zugunsten `AppInfo.versionLine(info: Bundle.main.infoDictionary)`.
- [ ] **Step 4:** Tests → PASS, ganze App-Suite grün.
- [ ] **Step 5: Commit** `feat(ios): link and version helpers for settings`

### Task 4: Einstellungsblatt neu gliedern + Cluster-Unterseite

**Files:**
- Modify: `apps/ios/KubePulse/Views/SettingsView.swift`
- Create: `apps/ios/KubePulse/Views/ClusterSettingsView.swift`
- Modify: `apps/ios/KubePulse/Localizable.xcstrings`
- Modify: `apps/ios/KubePulse/AppModel.swift` nur falls die Agent-Version des letzten Pulses nicht schon über den vorhandenen Cluster-Zustand (`pulse`) erreichbar ist
- Test: `apps/ios/KubePulseTests/AppModelTests.swift`

**Interfaces:**
- Consumes: `SiteLinks`, `AppInfo.versionLine`, `AgentVersionText.display` (Task 3); `Pulse.agentVersion` (Task 1).

Aufbau (Reihenfolge der Abschnitte fest):

```
Sicherheit:  App-Sperre (+ bestehende Fußnote)
Cluster:     je Cluster eine Zeile (Name, Issuer-Host) → NavigationLink zu ClusterSettingsView; Wischen „Entfernen“ bleibt
Über:        „Nur lesend“ (Auge) · Datenschutz ↗ · Impressum ↗ · GitHub ↗   (Link-Zeilen, öffnen Safari)
Fußzeile:    AppInfo.versionLine, klein/grau, zentriert, .textSelection(.enabled) + Kontextmenü „Kopieren“
```

`ClusterSettingsView(clusterID:)`: Abschnitt Infos (Name, Issuer-Host, Agent-Version), Abschnitt mit destruktivem Knopf „Cluster entfernen“ mit der vorhandenen Bestätigung (`detail.removeConfirm`/`detail.removeMessage`); nach dem Entfernen schließt sich die Unterseite. Existiert der Cluster nicht mehr (z. B. anderswo entfernt), zeigt sie nichts und kehrt zurück.

- [ ] **Step 1: Failing test** (Modell-Ebene, falls ein Helfer nötig ist), z. B.:

```swift
func testAgentVersionOfClusterComesFromLatestPulse() async throws {
  let model = makeModel()
  let id = try await addCluster(model, name: "Produktion", issuer: issuerA)
  XCTAssertEqual(model.agentVersion(of: id), nil)
  // Puls mit agentVersion "0.3.0" einspielen wie in den bestehenden Puls-Tests
  XCTAssertEqual(model.agentVersion(of: id), "0.3.0")
}
```
(Liefert der vorhandene Zustand die Version schon direkt, entfällt der Helfer; dann Ruling im Ledger und kein neuer Modelltest.)

- [ ] **Step 2:** Test → FAIL.
- [ ] **Step 3:** Views umsetzen; neue Texte: `settings.security` (Sicherheit/Security), `settings.about` (Über/About), `settings.privacy` (Datenschutz/Privacy), `settings.imprint` (Impressum/Legal notice), `settings.github` (GitHub), `settings.copyVersion` (Version kopieren/Copy version), `cluster.settingsTitle` (Cluster), `cluster.issuer` (Anmeldedienst/Sign-in service), `cluster.agentVersion` (Agent-Version/Agent version), `cluster.remove` (Cluster entfernen/Remove cluster).
- [ ] **Step 4:** `set -o pipefail; make -C apps/ios check` → grün (Build, Tests, Prüfungen).
- [ ] **Step 5:** Simulator-Screenshots hell/dunkel von Blatt und Unterseite (de und en) in den Scratchpad, Marco zeigen.
- [ ] **Step 6: Commit** `feat(ios): settings sheet with cluster page, about links and version footer`

### Task 5: Doku und PR

- [ ] `docs/app-ios.md`: Abschnitt Einstellungen an neue Gliederung anpassen; `docs/architecture.md`/`docs/deploy.md`: Agent-Version im Puls und Build-Arg `VERSION` erwähnen.
- [ ] Ganze Prüfung: `set -o pipefail; go test -race ./... && helm lint deploy/helm/kube-pulse -f deploy/helm/kube-pulse/ci-values.yaml --strict && bash site/check.sh && make -C apps/ios check`.
- [ ] `code-reviewer`, dann `sicherheits-review`; Befunde beheben.
- [ ] Commit `docs: settings sheet and agent version`, PR per `gh pr create` mit Tests und Review-Ergebnis; nach grüner CI squash-mergen. Kein Deploy ohne „roll aus“.
