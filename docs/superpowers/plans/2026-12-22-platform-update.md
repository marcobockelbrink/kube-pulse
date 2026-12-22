# Plattform-Update (blaue Anzeige) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Läuft ein rollendes Knoten-Update, zeigen iOS, Android und CLI „Plattform-Update läuft · 3 von 14 Knoten fertig“ in Blau.

**Architecture:** Der `NodeTracker` des Agenten erkennt das Update aus dem Knoten-Watch und meldet es als neues Feld neben der unveränderten Ampel. Der `Reporter` hält Gelb währenddessen zurück. Die Apps leiten daraus einen Anzeigezustand ab, wie schon bei „schläft“; `Light` bekommt keinen neuen Wert.

**Tech Stack:** Go (client-go Informer), Protobuf, SwiftUI, Kotlin/Compose.

**Spec:** `docs/superpowers/specs/2026-12-22-platform-update-design.md`

## Global Constraints

- Ruhezeit 15 min, fest. Wartungsfrist und Anlaufzeit aus `NodeGrace` (Standard 30 und 10 min).
- Gelbe erste Meldung ohne synchronen Watch: höchstens 2 min zurückhalten.
- Der Agent liest nur. Keine neuen Rechte, keine neue Protokollstufe, keine Relay-Änderung, keine Einstellung.
- Kein Wert zu `Light` (iOS/Android) hinzufügen: Die Werte stehen im gespeicherten Verlauf.
- Schwere der Anzeige: schläft < grün < blau < grau < gelb < rot.
- Texte DE/EN wortgleich in beiden Apps (Tabelle in Task 4).
- Farben hell/dunkel: Kern `0x0EA5E9`, Symbol `0x082F49`, Punkt `0x0284C7`/`0x38BDF8`, Kopf `0xE0F2FE`/`0x082F49`, Kopfschrift `0x0F172A`/`0xE0F2FE`, Zweitschrift `0x0369A1`/`0x7DD3FC`, Kachel `0xFFFFFF`/`0x0C4A6E`.
- Tests zuerst. Marco sieht die roten Tests in Alltagssprache und gibt sie frei, bevor umgesetzt wird (je Teil: Agent, iOS, Android).
- Vor jedem Commit: Tests grün mit `set -o pipefail`, dann `code-reviewer`, dann `sicherheits-review`.
- Kein Tag, kein Release, kein Ausrollen ohne Marcos Zuruf.

## Review Focus

1. Zeiten von Kubernetes sind sekundengenau, die Agent-Uhr nicht: Ein Knoten, der in derselben Sekunde wie der Beginn entsteht, zählt als fertig (Task 1).
2. Ein Knoten ohne Versionsangaben (gerade registriert) gilt nicht als „neue Version“ (Task 1).
3. Ein Knoten flattert (bereit/nicht bereit) nach einer Sperre: Derselbe Knoten zählt nie als „zweiter“ (Task 1).
4. Ein kaputter Agent meldet „20 von 14“, negative Zahlen oder keinen Beginn: Die App zeigt nie Unsinn und stürzt nicht ab (Tasks 4, 5).
5. Der Relay ist beim Übergang Gelb → Blau nicht erreichbar: Es gilt der letzte *bestätigte* Status, nicht der letzte versuchte (Task 3).

---

### Task 1: Update im Agenten erkennen

**Files:**
- Create: `internal/pulse/update.go`, `internal/pulse/update_test.go`
- Modify: `internal/pulse/nodes.go` (`nodeSnap`, `NodeTracker`, `OnAdd`, `OnDelete`), `internal/pulse/pulse.go` (`Pulse`, `CollectWith`)

**Interfaces:**
- Consumes: `NodeTracker`, `nodeSnap`, `leaveReason`, `nodeState`, `NodeGrace`; Testhelfer `newTr`, `mkNode`, `cordoned`, `tainted`, `nt0`, `collectNodes`.
- Produces: `type PlatformUpdate struct { Since time.Time; Done, Total int }`; Feld `Pulse.PlatformUpdate *PlatformUpdate` (nil = keins); `func (t *NodeTracker) platformUpdate(nodes []corev1.Node, now time.Time, g NodeGrace) *PlatformUpdate`; `const updateQuiet = 15 * time.Minute`.

**Festlegungen:**
- `nodeSnap` bekommt `versions nodeVersions` (vier Felder aus `status.nodeInfo`), `before nodeVersions` (Stand vor dem Ausfall) und `cordonSeen time.Time` (auf ganze Sekunden abgeschnitten; Null, wenn nicht gesperrt oder Autoscaler-Knoten).
- Der Zustand steht in einem eigenen Typ `updateState` in `update.go`: `none`, `noted`, `running`, dazu Beginn, letzte Aktivität, Schlüssel (`nodeKey`) der schon gewechselten Knoten, Zeit der letzten Auswertung und `seenEnd bool`. `OnAdd`/`OnDelete` rufen ihn unter dem vorhandenen Lock.
- „Ruhen“ heißt: Während einer Pause wächst die letzte Aktivität um die Zeit seit der letzten Auswertung mit. Die 15 min laufen danach weiter, nicht neu an.
- Versionen vergleichen, wenn der Knoten wieder bereit ist. Ist eine der beiden Seiten in allen vier Feldern leer, gilt das nicht als neue Version.
- Die Ableitung nach dem Start läuft genau einmal: bei der ersten Auswertung mit synchronem Watch.

- [ ] **Step 1: Fehlschlagende Tests in `update_test.go`**

Helfer: `versioned(os string) nodeOpt` (setzt `NodeInfo.OSImage`), `readySince(t time.Time) nodeOpt`, `(*clockTracker).update(nodes ...*corev1.Node) *PlatformUpdate` (ruft `platformUpdate` mit `DefaultNodeGrace`), `(*clockTracker).reboot(name string, start, end time.Duration, os string) *corev1.Node` (sperren → nicht bereit → entsperrt und bereit). Alle Tests mit drei Knoten `a`, `b`, `c`, erstellt vor 100 Tagen, wenn nichts anderes dasteht.

| Test | Ablauf | Erwartung |
|---|---|---|
| `TestUpdateSingleRebootSameVersion` | `a` startet neu, gleiche Version; prüfen während des Ausfalls, danach, nach 16 min | immer `nil` |
| `TestUpdateNewVersionStarts` | `a` 0→2 min, kommt mit `v2` | `{Since: nt0, Done: 1, Total: 3}` |
| `TestUpdateSecondNodeStarts` | `a` 0→2 min gleiche Version, `b` wird bei 10 min nicht bereit | `{nt0, 1, 3}` |
| `TestUpdateSecondNodeTooLate` | `a` 0→2 min, `b` erst bei 22 min | `nil` |
| `TestUpdateFlappingNodeIsNotSecond` | `a` startet zweimal binnen 10 min neu, gleiche Version | `nil` |
| `TestUpdateSurvivesPause` | läuft; 8 min Ruhe | nicht `nil` |
| `TestUpdateEndsAfterQuiet` | läuft; letzte Aktivität bei 2 min; prüfen bei 16:59 und 17:01 | erst gesetzt, dann `nil` |
| `TestUpdateEndsWhenAllDone` | alle drei nacheinander mit `v2` | nach dem dritten sofort `nil` |
| `TestUpdateCordonAloneIsNothing` | `a` nur gesperrt, 60 min | `nil` |
| `TestUpdateAutoscalerRemovalIsNothing` | zwei Knoten mit `ToBeDeletedByClusterAutoscaler` verschwinden, neuer mit `v2` kommt | `nil` |
| `TestUpdateReplacement` | `a` gesperrt bei 0, weg bei 3 min, `d` mit `v2` erstellt bei 4 min | `{nt0, 1, 3}`; mit gleicher Version `nil` |
| `TestUpdateSurgeNodeCounts` | `d` mit `v2` erstellt 5 min vor der Sperre von `a`, `a` weg bei 3 min | `Since` = Erstellung von `d`, `Done` 1 |
| `TestUpdateSameSecondCounts` | Agent-Uhr `nt0+700ms` bei der Sperre, `d` erstellt bei `nt0` | `Done` 1 |
| `TestUpdateEmptyVersionsAreNoChange` | `a` kommt ohne `NodeInfo` zurück | `nil` |
| `TestUpdateLongDrainHoldsOn` | läuft; `b` gesperrt ab 5 min, bereit; prüfen bei 34 min und bei 60 min | gesetzt, dann `nil` |
| `TestUpdateUnplannedOutageStaysRed` | läuft; `c` fällt ohne Sperre aus; über `CollectWith` | `StatusRed` und `PlatformUpdate` gesetzt |
| `TestUpdateLeavesLightAlone` | läuft, ein Pod in CrashLoop; über `CollectWith` | `StatusYellow` und `PlatformUpdate` gesetzt |
| `TestUpdateNeedsSyncedWatch` | wie `NewVersionStarts`, Watch nicht synchron | `nil` |

- [ ] **Step 2: Tests für den Neustart des Agenten (neuer Tracker, `base(...)` mit dem vorgefundenen Stand)**

| Test | Vorgefundener Stand | Erwartung |
|---|---|---|
| `TestUpdateRestartMidway` | 5 Knoten; `a` bereit seit −12 min, `b` seit −4 min, Rest seit Tagen | `{Since: −12 min, Done: 2, Total: 5}` |
| `TestUpdateRestartOneRebooted` | nur `a` seit −4 min | `nil`; wird danach `b` geplant nicht bereit: gesetzt, `Since` −4 min |
| `TestUpdateRestartWhileDraining` | `a` bereit seit −20 min, `b` gesperrt und bereit | gesetzt |
| `TestUpdateRestartWhileRebooting` | `a` bereit seit −14 min, `b` gesperrt, nicht bereit seit −2 min | gesetzt, `Done` 1 |
| `TestUpdateRestartFirstNodeDown` | nur `b` gesperrt, nicht bereit seit −2 min | `nil` |
| `TestUpdateRestartAfterScaleUp` | `x`, `y` erstellt vor 6 min, bereit seit −5 min | `nil` |
| `TestUpdateRestartAllDone` | alle Knoten in der Kette | `nil` |
| `TestUpdateNoChainAfterSeenEnd` | Update zu Ende gesehen, 5 min später zwei Knoten neu | `Since` = Beginn des neuen, nicht des alten |

- [ ] **Step 3: Rot belegen und Marco zeigen**

Run: `set -o pipefail; go test -count=1 -run 'TestUpdate' ./internal/pulse/`
Erst ein Gerüst, in dem `platformUpdate` immer `nil` liefert, damit die Tests an ihrer Aussage scheitern und nicht am Übersetzen. Expected: FAIL bei allen Tests, die ein laufendes Update erwarten. Dann auf Marcos OK warten.

- [ ] **Step 4: Umsetzen** nach „Regel im Agenten“ der Spec. `CollectWith` ruft `opts.Nodes.platformUpdate(nodes.Items, p.Timestamp, grace)` nach der Knotenschleife; `Status` bleibt unberührt.

- [ ] **Step 5: Grün belegen**

Run: `set -o pipefail; gofmt -l internal/pulse; go vet ./internal/pulse/; go test -race -count=1 ./internal/pulse/`
Expected: keine Datei von `gofmt`, PASS, auch alle `TestPlannedReboot*` und `TestTracker*`.

- [ ] **Step 6: Commit** `feat(agent): rollendes Plattform-Update erkennen`

### Task 2: Protokollfeld, Server, CLI

**Files:**
- Modify: `proto/kubepulse/v1/pulse.proto`, `internal/server/server.go` (`toProto`), `internal/cli/format.go` (`FormatPulse`)
- Generate: `gen/kubepulse/v1/`, `apps/ios/KubePulseKit/Sources/KubePulseKit/Generated/`
- Test: `internal/server/server_test.go`, vorhandene Testdatei zu `FormatPulse` in `internal/cli`

**Interfaces:**
- Consumes: `pulse.PlatformUpdate` (Task 1).
- Produces: `Pulse.platform_update = 30`, `message PlatformUpdate { since = 1; nodes_done = 2; nodes_total = 3; }`, Wortlaut samt Kommentar aus der Spec.

- [ ] **Step 1: Fehlschlagende Tests.** `TestProtoFieldNumbersStable` um Feld 30 und die drei Felder ergänzen. `TestPlatformUpdateToProto`: `nil` → `GetPlatformUpdate() == nil`; `{nt, 3, 14}` → Beginn, 3, 14. `TestFormatPulsePlatformUpdate`: Zeile `  platform update: 3/14 nodes done, since 17:21` (Ortszeit, `15:04`) direkt nach der Zusammenfassung; ohne Feld fehlt sie; ohne Beginn entfällt `, since …`.
- [ ] **Step 2:** `make proto && make ios-proto`; `go test -count=1 ./internal/server/ ./internal/cli/` → FAIL an den neuen Aussagen.
- [ ] **Step 3: Umsetzen** in `toProto` und `FormatPulse`.
- [ ] **Step 4:** `set -o pipefail; go test -count=1 ./... && make proto-compat REF=origin/main` → PASS.
- [ ] **Step 5: Commit** `feat(proto): Plattform-Update im Puls und in der CLI`

### Task 3: Gelbe Mitteilung während des Updates zurückhalten

**Files:**
- Modify: `internal/push/reporter.go` (`Run`, `send`), `internal/push/reporter_test.go`

**Interfaces:**
- Consumes: `Pulse.PlatformUpdate`, `Pulse.NodesSynced`.
- Produces: `func reportStatus(p pulse.Pulse, sent string, waited time.Duration) string` (leer = noch nichts melden); `const syncWait = 2 * time.Minute`.

**Festlegungen:**
- `sent` ist der zuletzt vom Relay bestätigte Status. `waited` zählt ab der ersten Messung dieses Prozesses (`cfg.Now`).
- Jede Stelle in `Run`, die heute `statusString(p.Status)` mit `sent` vergleicht oder den Herzschlag auslöst, nutzt `reportStatus`. `send` hängt Details an, wenn der *gemeldete* Status nicht grün ist.
- Der Testhelfer `pl` setzt künftig `NodesSynced: true`, wie der Agent im Normalbetrieb; Tests, die eigene `pulse.Pulse` mit Gelb als erste Meldung bauen, ebenso.

- [ ] **Step 1: Fehlschlagende Tests**

```go
func TestReportStatus(t *testing.T) {
	up := &pulse.PlatformUpdate{Done: 1, Total: 3}
	for _, c := range []struct {
		name   string
		p      pulse.Pulse
		sent   string
		waited time.Duration
		want   string
	}{
		{"gelb im Update nach grün", pulse.Pulse{Status: pulse.StatusYellow, NodesSynced: true, PlatformUpdate: up}, "green", time.Hour, "green"},
		{"gelb im Update, noch nichts gemeldet", pulse.Pulse{Status: pulse.StatusYellow, NodesSynced: true, PlatformUpdate: up}, "", 0, "green"},
		{"gelb im Update nach gelb", pulse.Pulse{Status: pulse.StatusYellow, NodesSynced: true, PlatformUpdate: up}, "yellow", time.Hour, "yellow"},
		{"gelb im Update nach rot", pulse.Pulse{Status: pulse.StatusYellow, NodesSynced: true, PlatformUpdate: up}, "red", time.Hour, "yellow"},
		{"rot im Update", pulse.Pulse{Status: pulse.StatusRed, NodesSynced: true, PlatformUpdate: up}, "green", time.Hour, "red"},
		{"gelb nach dem Update", pulse.Pulse{Status: pulse.StatusYellow, NodesSynced: true}, "green", time.Hour, "yellow"},
		{"erste Messung gelb, Watch nicht synchron", pulse.Pulse{Status: pulse.StatusYellow}, "", 119 * time.Second, ""},
		{"nach 2 min doch gelb", pulse.Pulse{Status: pulse.StatusYellow}, "", 2 * time.Minute, "yellow"},
		{"rot wartet nie", pulse.Pulse{Status: pulse.StatusRed}, "", 0, "red"},
		{"grün wartet nie", pulse.Pulse{Status: pulse.StatusGreen}, "", 0, "green"},
	} {
		if got := reportStatus(c.p, c.sent, c.waited); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
```

Über den ganzen `Reporter` mit Test-Relay:
- `TestReporterHoldsYellowDuringUpdate`: grün → gelb mit Update: keine Meldung (100 ms); dann gelb ohne Update: Meldung `yellow` mit `Details`.
- `TestReporterHeldYellowHasNoDetails`: erste Messung gelb mit Update: Meldung `green`, `Details` leer.
- `TestReporterUsesAcknowledgedStatus`: Relay antwortet auf `yellow` mit 500, danach gelb mit Update: gemeldet wird `green`, weil Gelb nie bestätigt wurde.

- [ ] **Step 2:** Gerüst `reportStatus` = `statusString(p.Status)`; `go test -count=1 -run 'TestReport' ./internal/push/` → FAIL an den Update-Fällen. Zusammen mit Task 1, Step 3 Marco zeigen.
- [ ] **Step 3: Umsetzen.**
- [ ] **Step 4:** `set -o pipefail; go vet ./... && go test -race -count=1 ./internal/push/ ./internal/agent/ && go test -count=1 ./...` → PASS.
- [ ] **Step 5:** `docs/architecture.md` DE und EN: im Abschnitt „Nodes kommen und gehen“ / „Nodes come and go“ Beginn, Ende, Zählung, Mitteilungen und Grenzen des Updates.
- [ ] **Step 6: Commit** `feat(agent): gelbe Mitteilung während eines Plattform-Updates zurückhalten`

### Task 4: iOS

**Files:**
- Create: `apps/ios/KubePulseKit/Sources/KubePulseKit/PlatformUpdate.swift`, `apps/ios/KubePulseKit/Tests/KubePulseKitTests/PlatformUpdateTests.swift`, `apps/ios/KubePulseTests/PlatformUpdateTests.swift`
- Modify: `apps/ios/KubePulse/AppModel.swift` (`overall`, `rows`, `ClusterSummary`), `Support/Theme.swift` (`LightStyle`), `Views/OverviewView.swift` (`BigLight`, `sentence`, `subline`, Zeile), `Views/ClusterDetailView.swift` (Karte), `Support/Demo.swift`, `Support/DemoScenario.swift`, `Localizable.xcstrings`

**Interfaces:**
- Consumes: `Kubepulse_V1_Pulse.platformUpdate` (Task 2).
- Produces:
  - Kit: `public struct PlatformUpdate: Equatable, Sendable { public let since: Date?; public let done: Int; public let total: Int; public init?(_ p: Kubepulse_V1_Pulse) }`. `total` in 0…`NodeCounts.maxCount`, `done` in 0…`total`, ungültiger oder fehlender Beginn = `nil`.
  - App: `enum DisplayLight: Equatable { case light(Light), updating }` mit `var rank: Int` (grün 0, blau 1, grau 2, gelb 3, rot 4); `ClusterSummary.update: PlatformUpdate?` (gesetzt bei frischem Puls, auch bei Rot), `ClusterSummary.isUpdating: Bool` (`update != nil` und Ampel grün oder gelb), `ClusterSummary.display: DisplayLight`; `AppModel.overallDisplay(at: Date) -> DisplayLight` ersetzt `overall(at:)` in der Übersicht; `LightStyle.updating` (Symbol `arrow.triangle.2.circlepath`).

**Texte (gelten auch für Android):**

| Zweck | Deutsch | Englisch |
|---|---|---|
| Kopf, großer Satz, Vorlesen | Plattform-Update läuft · 3 von 14 Knoten fertig | Platform update in progress · 3 of 14 nodes done |
| ohne brauchbare Gesamtzahl | Plattform-Update läuft | Platform update in progress |
| Zeile in der Übersicht | Update läuft · 3 von 14 | Updating · 3 of 14 |
| Zeile ohne Gesamtzahl | Update läuft | Updating |
| Titel der Karte | Plattform-Update | Platform update |
| Stand der Karte | 3 von 14 fertig | 3 of 14 done |
| Beginn der Karte | seit 17:21 (Uhrzeit wie an den Pods; ohne Beginn leer) | since 5:21 PM |

- [ ] **Step 1: Fehlschlagende Tests.**
  - Kit: ohne Feld `nil`; 3/14; `done` 20 von 14 → 14/14; −1/−5 → 0/0; Beginn 0 oder nach dem Jahr 9999 → `nil`.
  - App: grün + Update und gelb + Update → `display == .updating`; rot + Update → `.light(.red)`, `update` gesetzt; veraltet + Update → `.light(.grey)`, `update == nil`; ohne Feld wie heute.
  - `overallDisplay`: blau + grün → `.updating`; blau + keine Verbindung → grau; blau + gelber anderer Cluster → gelb; zwei Cluster blau und schlafend → `.updating`; Demo beginnt weiter rot.
  - `rows`: Reihenfolge rot, gelb, grau, blau, grün, schlafend.
  - „N nicht grün“ zählt blau nicht mit. Alle Texte in DE und EN, auch ohne Gesamtzahl.
  - Verlauf: vorhandene Tests in `EventLogTests` bleiben unverändert grün.
- [ ] **Step 2:** `make -C apps/ios test` → FAIL an den neuen Aussagen. Marco zeigen, OK abwarten.
- [ ] **Step 3: Umsetzen.** Karte direkt unter dem Kopf, sobald `update != nil`: Titel links, Beginn rechts, Balken `done/total` (ohne Gesamtzahl kein Balken), Stand. Die Karte ist ein Element für VoiceOver. Symbol ohne Animation. Kein eigenes Farbzeichen ohne Text.
- [ ] **Step 4:** Demo-Szenario `-KPDemo updating` (nur Debug): Produktion mit 14 Knoten, 3 fertig, `worker-2` in Wartung, 2 hängende Pods; die anderen zwei grün. Bildschirmfotos Übersicht und Detail, hell und dunkel, große Schrift, neben einem schlafenden Cluster: Blau und Blauviolett klar unterscheidbar. Marco zeigen. Simulator beenden.
- [ ] **Step 5:** `make -C apps/ios check` → PASS.
- [ ] **Step 6: Commit** `feat(ios): Plattform-Update in Blau anzeigen`

### Task 5: Android

**Files** (Paketpfad `io/github/marcobockelbrink/kubepulse`):
- Create: `core/.../core/PlatformUpdate.kt`, `core/src/test/.../core/PlatformUpdateTest.kt`
- Modify: `core/.../core/PulseModel.kt`, `core/.../core/demo/DemoScenario.kt`, `app/.../agent/PulseMapper.kt`, `app/.../model/AppTypes.kt` (`ClusterRow`), `app/.../model/AppModel.kt` (`overall`, `sortRows`), `app/.../ui/Theme.kt`, `Texts.kt`, `Components.kt` (`BigLight`), `OverviewScreen.kt`, `DetailScreen.kt`, `app/src/main/res/values/strings.xml`, `values-de/strings.xml`
- Test: `PulseMapperTest.kt`, `AppModelTest.kt`, `TextsTest.kt`, `ScreensTest.kt`, `StringsTest.kt`

**Interfaces:**
- Consumes: `PulseOuterClass.Pulse.platformUpdate` (Task 2, der Gradle-Build erzeugt den Code).
- Produces: `data class PlatformUpdate(val since: Instant?, val done: Int, val total: Int)`, begrenzt im `PulseMapper` wie in Task 4 (`MAX_COUNT`, `ShownTime`); `PulseSnapshot.platformUpdate: PlatformUpdate? = null`; `enum class DisplayLight { GREEN, UPDATING, GREY, YELLOW, RED }`, Reihenfolge = Schwere; `ClusterRow.display`, `ClusterSummary.display`, `ClusterSummary.update`; `AppModel.overall: StateFlow<DisplayLight>`; `LightStyle.updating(dark: Boolean)`.

- [ ] **Step 1: Fehlschlagende Tests** mit denselben Fällen und Texten wie Task 4, Step 1; dazu `StringsTest` (jeder Schlüssel in beiden Sprachen) und `ScreensTest`: Detail zeigt die Karte bei Blau und bei Rot, ohne Feld nicht; die Übersicht liest „Plattform-Update läuft“ vor.
- [ ] **Step 2:** `make -C apps/android test` → FAIL an den neuen Aussagen. Marco zeigen, OK abwarten.
- [ ] **Step 3: Umsetzen.** Symbol: zwei kreisende Pfeile. `material-icons-core` hat dafür nur `Refresh` (ein Pfeil); deshalb ein eigenes `ImageVector` in `Theme.kt`. Keine neue Abhängigkeit.
- [ ] **Step 4:** Bildschirmfotos wie Task 4, Step 4, im Emulator mit einem Demo-Zustand nur für Tests; Farben und Texte neben iOS vergleichen. Emulator beenden.
- [ ] **Step 5:** `make -C apps/android check` → PASS.
- [ ] **Step 6: Commit** `feat(android): Plattform-Update in Blau anzeigen`

### Task 6: Ende-zu-Ende, Doku, PR

**Files:**
- Modify: `test/e2e/nodes_test.go`, `README.md`, `docs/app-ios.md`, `docs/app-android.md`

- [ ] **Step 1:** `TestPlatformUpdateEndToEnd` (Build-Tag `e2e`, dieselben Schutzprüfungen wie `TestNodeLifecycleEndToEnd`: nur `admin@docker-lab`, nur Worker, nie die Control Plane): Worker 1 sperren, Container neu starten, entsperren → kein `platform_update` (gleiche Version). Worker 2 sperren und neu starten → `platform_update` mit `nodes_done >= 1`, Ampel nie rot. Aufräumen in `t.Cleanup`.
- [ ] **Step 2:** docker-lab starten, beide Knoten-Tests laufen lassen → PASS, docker-lab stoppen.
- [ ] **Step 3:** Doku der Apps und README um die blaue Anzeige ergänzen.
- [ ] **Step 4:** Alle Prüfungen: `set -o pipefail; go vet ./... && go vet -tags e2e ./... && go test -race -count=1 ./...`, `make -C apps/ios check`, `make -C apps/android check`.
- [ ] **Step 5:** `code-reviewer` über den ganzen Branch, `sicherheits-review`. PR per `gh pr create`; Codacy und CI abwarten, Befunde erledigen, per Squash mergen. Kein Tag, kein Release.
- [ ] **Step 6:** Nach dem nächsten echten Talos-Upgrade prüfen: Beginn, Stand und Ende gegen `kubectl get nodes` (nur lesend).
