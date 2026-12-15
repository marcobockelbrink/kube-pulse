# Schlafzeit, Abmeldung und Stille – Teil 1: Relay und Agent

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Der Relay erkennt Cluster, die sich nicht mehr melden, kennt eine Schlafzeit je Cluster und verschickt „nicht erreichbar“, „nicht aufgewacht“ und „wieder erreichbar“; der Agent meldet sich beim Beenden ab.

**Architecture:** Die Regeln für Schlafzeiten liegen in `internal/pushproto` (gemeinsam mit den Apps über Testvektoren). Der Store bekommt drei Spalten, `pushapi` zwei neue Routen und die Abmeldung, `notify` eine Stille-Prüfung aus dem Store. Der Agent schickt beim Beenden eine Meldung mit Status `bye`.

**Tech Stack:** Go (Standardbibliothek, `modernc.org/sqlite` wie bisher), keine neue Abhängigkeit.

**Spec:** `docs/superpowers/specs/2026-12-15-sleep-and-silence-design.md`

Teil 2 (iOS) und Teil 3 (Android) sind eigene Pläne und folgen, wenn Teil 1 ausgerollt ist.

## Global Constraints

- Schwelle überall 20 Minuten (`notify.Config.ReplicaWindow`, Vorgabe 20 min); Sperrzeit je Gerät 5 Minuten wie bisher.
- Eine Schlafzeit unterdrückt nie Rot, Gelb oder Grün.
- Statuswerte auf der Leitung: Meldung `bye`; Mitteilung `unreachable`, `not_awake`, `reachable`.
- Feld `unreachable` der Anmeldung ist optional; fehlt es, gilt `false`. Nur Geräte mit `unreachable: true` bekommen eine der drei neuen Mitteilungen.
- Schlafzeit: IANA-Zeitzone plus 1 bis 14 Wochenfenster, Wochentag 1 = Montag bis 7 = Sonntag, Uhrzeit `HH:MM`.
- Logs enthalten nie Token, Schlüssel, Unterschriften, Bodys, Geräte-IDs oder Schlafzeiten; die `cluster_id` höchstens mit 8 Zeichen.
- Der Agent bekommt keine neuen Rechte; am Chart ändert sich nur die Version.
- Tests: `set -o pipefail; go test -count=1 ./...` muss grün sein, dazu `go vet ./...`.
- Reihenfolge je Aufgabe: Test rot zeigen, umsetzen, grün; vor dem Commit `code-reviewer` und `sicherheits-review` (Projektregel).

## Review Focus

1. Relay-Neustart mitten in einem Ausfall: keine Mitteilung in den ersten 20 Minuten, danach genau eine.
2. Sommerzeit-Umstellung in einer Schlafzeit (Europe/Berlin, letzter Sonntag im März und Oktober): Weckzeit bleibt 07:00 Ortszeit.
3. Zwei Replikas, eine meldet sich ab, die andere läuft: Cluster gilt nicht als abgemeldet.
4. Ein Gerät ändert die Schlafzeit, während ein anderes schon „nicht erreichbar“ bekommen hat: keine zweite Mitteilung, kein „nicht aufgewacht“ obendrauf.
5. Unterschrift einer Leseanfrage ohne Body und zwei Geräte in derselben Sekunde: beide bekommen eine Antwort.

---

### Task 1: Schlafzeit-Regeln in `pushproto`

**Files:**
- Modify: `internal/pushproto/pushproto.go`
- Create: `internal/pushproto/sleep.go`, `internal/pushproto/sleep_test.go`
- Modify: `internal/pushproto/pushproto_test.go`, `testdata/push/vectors.json` (neuer Schlüssel `sleep`)

**Interfaces:**
- Produces:

```go
const StatusBye = "bye"
const (
	PushUnreachable = "unreachable"
	PushNotAwake    = "not_awake"
	PushReachable   = "reachable"
)

// Subscription bekommt: Unreachable bool `json:"unreachable,omitempty"`

type WeekTime struct {
	Day  int    `json:"day"`  // 1 = Montag … 7 = Sonntag
	Time string `json:"time"` // "HH:MM"
}
type SleepWindow struct {
	From WeekTime `json:"from"`
	To   WeekTime `json:"to"`
}
type SleepSchedule struct {
	TZ      string        `json:"tz"`
	Windows []SleepWindow `json:"windows"`
}
const MaxSleepWindows = 14

func (s SleepSchedule) Validate() error
// Asleep: liegt t in einem Fenster? until = Ende der zusammenhängenden Schlafzeit.
func (s SleepSchedule) Asleep(t time.Time) (asleep bool, until time.Time)
// PrevWake: spätestes Fensterende <= t, an dem danach nicht geschlafen wird.
func (s SleepSchedule) PrevWake(t time.Time) (wake time.Time, ok bool)

// ClusterState ist die Antwort der Lese-Route.
type ClusterState struct {
	Sleep      *SleepSchedule `json:"sleep,omitempty"`
	LastReport string         `json:"last_report"`          // RFC 3339
	SignedOff  string         `json:"signed_off,omitempty"` // RFC 3339
}
```

- [ ] **Step 1: Tests schreiben** in `sleep_test.go`. Vorlage „Abends und am Wochenende“ = Fenster Mo–Do 20:00 bis Folgetag 07:00 und Fr 20:00 bis Mo 07:00, `Europe/Berlin`:

| Test | Eingabe | Erwartung |
|---|---|---|
| `TestAsleepWeeknight` | Di 15.12.2026 23:00 Berlin | `true`, bis Mi 16.12. 07:00 |
| `TestAwakeDaytime` | Di 15.12.2026 12:00 | `false` |
| `TestAsleepWeekend` | Sa 19.12.2026 12:00 | `true`, bis Mo 21.12. 07:00 |
| `TestBoundaries` | Di 20:00:00 und Mi 07:00:00 | 20:00 `true`, 07:00 `false` |
| `TestPrevWake` | Mi 16.12.2026 07:10 | Mi 16.12. 07:00, `true` |
| `TestPrevWakeSkipsAdjoiningWindows` | zwei Fenster Fr 20:00–Sa 20:00 und Sa 20:00–Mo 07:00, gefragt Mo 08:00 | Mo 07:00 |
| `TestDSTSpringForward` | So 28.03.2027 Schlaf über die Umstellung, gefragt Mo 29.03. 06:59 und 07:00 Berlin | `true` / `false` |
| `TestDSTFallBack` | Mo 01.11.2027 06:59 und 07:00 Berlin (Umstellung So 31.10.) | `true` / `false` |
| `TestEmptyScheduleNeverAsleep` | keine Fenster | `false`, `PrevWake` `ok=false` |
| `TestValidate` | unbekannte Zeitzone; 0 und 15 Fenster; Tag 0 und 8; `"24:00"`, `"7:00"`, `"07:60"`; Fenster mit `From == To` | je ein Fehler; die Vorlage oben: kein Fehler |

  Dazu in `pushproto_test.go`: `TestSubscriptionUnreachableOptional` (JSON ohne das Feld ergibt `false`; `false` wird nicht ausgegeben) und im Vektor-Test ein Block `sleep` mit der Vorlage und acht Zeitpunkten samt erwartetem `asleep`/`until` (RFC 3339), damit die Apps gleich rechnen.

- [ ] **Step 2: Rot zeigen.** Run: `go test -count=1 ./internal/pushproto/` — Expected: Kompilierfehler `undefined: SleepSchedule`.
- [ ] **Step 3: Umsetzen** in `sleep.go`. Ansatz: Zeitpunkt in die Zeitzone umrechnen, je Fenster Beginn und Ende mit `time.Date` für die laufende und die vorige Woche bilden (so stimmt die Ortszeit über die Sommerzeit), überlappende und anstoßende Fenster zusammenfassen.
- [ ] **Step 4: Grün.** Run: `go test -count=1 ./internal/pushproto/ -update` einmal für die Vektoren, dann ohne `-update` — Expected: `ok`.
- [ ] **Step 5: Commit** `feat(pushproto): sleep schedule rules and sign-off status`.

---

### Task 2: Store – Schlafzeit, Abmeldung, Schalter

**Files:**
- Modify: `internal/relay/store/store.go` (Schema, `migrate`, `schemaVersion = 4`)
- Test: `internal/relay/store/store_test.go`

**Interfaces:**
- Produces:

```go
// Cluster bekommt:   Sleep string (JSON, "" = keine); SignedOff time.Time
// Subscription bekommt: Unreachable bool

func (s *Store) SetSleep(ctx context.Context, id, sleepJSON string) error      // ErrNotFound
func (s *Store) SetSignedOff(ctx context.Context, id string, t time.Time) error
// TouchCluster setzt zusätzlich signed_off_at auf 0.
// SilentClusters: Cluster mit last_report_at < before, die mindestens eine Anmeldung mit
// unreachable = 1 und last_notified NOT IN ('unreachable','not_awake') haben.
func (s *Store) SilentClusters(ctx context.Context, before time.Time) ([]Cluster, error)
func (s *Store) CountReporting(ctx context.Context, since time.Time) (int, error)
```

  Spalten: `cluster.sleep TEXT NOT NULL DEFAULT ''`, `cluster.signed_off_at INTEGER NOT NULL DEFAULT 0`, `subscription.unreachable INTEGER NOT NULL DEFAULT 0`. `PutSubscription`, `ListSubscriptions`, `GetCluster` führen die neuen Felder mit.

- [ ] **Step 1: Tests schreiben:** `TestMigrateV3AddsSleepColumns` (Datenbank mit dem alten Schema und einer Anmeldung anlegen, `Open`, Anmeldung noch da, `Unreachable == false`, `user_version == 4`), `TestSetSleepRoundTrip`, `TestSetSleepUnknownCluster` (`ErrNotFound`), `TestTouchClearsSignedOff`, `TestSilentClustersFilters` (vier Cluster: meldet noch; still mit Schalter; still ohne Schalter; still, schon `unreachable` vermerkt → nur der zweite), `TestCountReporting`, `TestPutSubscriptionKeepsUnreachable`.
- [ ] **Step 2: Rot.** Run: `go test -count=1 ./internal/relay/store/` — Expected: `undefined: (*Store).SetSleep`.
- [ ] **Step 3: Umsetzen.** `migrate` prüft jede der drei Spalten mit `hasColumn` und ergänzt sie.
- [ ] **Step 4: Grün.** Run wie oben — Expected: `ok`.
- [ ] **Step 5: Commit** `feat(relay): store sleep schedule, sign-off time and unreachable switch`.

---

### Task 3: Notifier – Stille erkennen und melden

**Files:**
- Modify: `internal/relay/notify/notify.go`, `internal/relay/deliver/deliver.go` (nur Kommentar zu `Message.Status`)
- Test: `internal/relay/notify/notify_test.go`

**Interfaces:**
- Consumes: `store.SilentClusters`, `store.CountReporting`, `pushproto.SleepSchedule`, die drei `Push…`-Konstanten.
- Produces:

```go
// SubscriptionStore bekommt SilentClusters und CountReporting (Signaturen wie im Store).
// SignOff entfernt die Replika aus dem Speicher; last = keine lebende Replika mehr bekannt
// (auch bei unbekanntem Cluster).
func (n *Notifier) SignOff(clusterID, replicaID string) (last bool)
// decide liefert zusätzlich den Status der Mitteilung:
func decide(eff string, greenReady bool, sub store.Subscription) (due, want bool, msg string)
```

  Regeln für `Tick` (neue Methode `silence(ctx, now)`):
  - Vor `Start + ReplicaWindow` geschieht nichts (Schonfrist; `Start` = Zeitpunkt von `New`).
  - Je Cluster aus `SilentClusters(now - ReplicaWindow)`: `lastSeen = max(LastReport, SignedOff)`. Schläft er laut Schlafzeit, nichts. Sonst: liegt `PrevWake(now)` nach `lastSeen`, Grund `not_awake`, fällig ab Weckzeit + 20 min; andernfalls Grund `unreachable`, fällig ab `lastSeen` + 20 min. Eine unlesbare Schlafzeit zählt als keine.
  - Massenschutz: Gruppe = fällige, nicht schlafende Cluster, deren `lastSeen` höchstens 20 min vor dem jüngsten `lastSeen` der Gruppe liegt. Hat die Gruppe mindestens 3 Cluster und mehr Cluster als `CountReporting(now - ReplicaWindow)`, bekommt sie nichts; Error-Zeile `notify: many clusters went silent together, unreachable notices are held` höchstens einmal je Minute. Endet der Zustand, beginnt eine neue Schonfrist von 20 min.
  - Zustellung an Anmeldungen mit `Unreachable` und `LastNotified` weder `unreachable` noch `not_awake`; Sperrzeit und Fehlerbehandlung wie in `evaluateCluster`; danach `MarkNotified` mit dem Grund.
  - `decide` bei Grün: Ist `LastNotified` `unreachable` oder `not_awake`, dann `due = greenReady`, `want = sub.Unreachable && LastPushed` ist einer der beiden, `msg = reachable`; vermerkt wird `green`. Rot und Gelb bleiben wie bisher.

- [ ] **Step 1: Tests schreiben** (mit dem vorhandenen `env`; dessen Store-Attrappe um die zwei Abfragen und um Cluster mit `LastReport`, `SignedOff`, `Sleep` erweitern):

| Test | Ablauf | Erwartung |
|---|---|---|
| `TestSilenceNotifiesAfterWindow` | grün, 19 min still, dann 2 min | erst nichts, dann einmal `unreachable` |
| `TestSilenceOnlyWithSwitch` | Gerät ohne Schalter | nichts |
| `TestSilenceNotRepeated` | weitere 60 min still | bleibt bei einer |
| `TestSignOffStartsClockAtSignOff` | Meldung, 10 min später Abmeldung | Mitteilung 20 min nach der Abmeldung |
| `TestSignOffOfOneReplicaKeepsCluster` | zwei Replikas, eine meldet sich ab | `SignOff` liefert `false` |
| `TestNoNoticeWhileAsleep` | still ab 20:05, Schlafzeit 20:00–07:00 | bis 07:00 nichts |
| `TestSilenceEndingInSleepIsQuiet` | still ab 19:50 | um 20:10 nichts |
| `TestNotAwakeAfterWakeTime` | schläft, 07:19 / 07:21 | nichts / einmal `not_awake` |
| `TestNoNotAwakeAfterUnreachable` | 14:20 `unreachable`, weiter still über Nacht | um 07:21 nichts |
| `TestReachableAfterGreen` | nach `unreachable` meldet grün, 2 min | einmal `reachable`, vermerkt `green` |
| `TestRedAfterUnreachableSendsRed` | nach `unreachable` meldet rot | `red`, kein `reachable` |
| `TestGraceAfterStart` | neuer Notifier, Cluster seit 3 h still | 19 min nichts, dann `unreachable` |
| `TestMassSilenceIsHeld` | 4 Cluster verstummen zugleich, 1 meldet | nichts, eine Error-Zeile |
| `TestFewSilentAmongManyNotHeld` | 2 von 10 verstummen | zwei Mitteilungen |
| `TestCooldownAppliesToSilence` | Rot vor 2 min gepusht, dann fällig | erst nach Ablauf der 5 min |

- [ ] **Step 2: Rot.** Run: `go test -count=1 ./internal/relay/notify/` — Expected: `undefined: (*Notifier).SignOff`.
- [ ] **Step 3: Umsetzen.**
- [ ] **Step 4: Grün.** Run wie oben, dazu `go test -count=1 -race ./internal/relay/notify/` — Expected: `ok`.
- [ ] **Step 5: Commit** `feat(relay): notify when a cluster goes silent or does not wake up`.

---

### Task 4: Relay-Routen – Abmeldung, Schlafzeit, Stand

**Files:**
- Modify: `internal/relay/pushapi/handler.go`, `internal/relay/server/server.go` (nichts außer dem, was die Tests verlangen), `cmd/relay/main.go` (`import _ "time/tzdata"`), `docs/relay-openapi.yaml`
- Test: `internal/relay/pushapi/handler_test.go`, `internal/relay/pushapi/e2e_test.go`, `internal/relay/server/hardening_test.go` (bleibt über `Routes` grün)

**Interfaces:**
- Consumes: Tasks 1 bis 3.
- Produces (alle drei mit `subscribe_key` unterschrieben, Pfadteile wie bisher 32 Hex):

```
PUT    /v1/clusters/{cluster}/sleep/{device}   Body: pushproto.SleepSchedule   → {"ok":true}
DELETE /v1/clusters/{cluster}/sleep/{device}   ohne Body                      → {"ok":true}
GET    /v1/clusters/{cluster}/state/{device}   ohne Body                      → pushproto.ClusterState
```

  `Notifier`-Schnittstelle des Handlers bekommt `SignOff(clusterID, replica string) bool`.
  - `POST …/status` mit `status: "bye"`: nur für bekannte Cluster (sonst `unknown_cluster`), `details` und `keys` müssen fehlen (`invalid_field`), zählt gegen dasselbe Meldungs-Kontingent, ruft **nicht** `TouchCluster`; liefert `SignOff` `true`, dann `SetSignedOff(now)`.
  - Schlafzeit setzen und löschen: Wiederholungsschutz (`claim`) und das Kontingent `subscriptionsPerHour`; `Validate` schlägt fehl → `invalid_field`. Nach Erfolg `Notifier.Wake`. Log nur `push: sleep schedule stored` / `removed` mit gekürzter Cluster-ID.
  - Stand lesen: eigenes Kontingent `stateReadsPerHour = 1200` je Cluster, **kein** Wiederholungsschutz (liest nur, Unterschrift und Zeitfenster gelten); kein Log bei Erfolg.
  - `Unavailable` und `Routes` nennen alle sechs Routen.

- [ ] **Step 1: Tests schreiben:** `TestByeSetsSignedOff`, `TestByeDoesNotTouchLastReport`, `TestByeWithOtherReplicaAlive` (kein `signed_off`), `TestByeUnknownCluster` (404), `TestByeWithDetailsRejected`, `TestReportClearsSignedOff`, `TestPutSleepStoresAndWakes`, `TestPutSleepInvalid` (15 Fenster; unbekannte Zeitzone; unbekanntes Feld), `TestPutSleepBadSignature`, `TestPutSleepWithReportKeyRejected`, `TestDeleteSleep`, `TestGetState` (Schlafzeit, `last_report`, `signed_off`; nichts sonst im JSON), `TestGetStateTwoDevicesSameSecond` (beide 200), `TestGetStateRateLimited` (1201. Anfrage 429, Anmeldung danach weiter möglich), `TestSubscribeStoresUnreachable`, `TestSubscribeWithoutUnreachableIsFalse`. In `e2e_test.go`: `TestSilenceEndToEnd` (melden, Schlafzeit setzen, Uhr vorstellen, Mitteilungen wie in der Tabelle des Entwurfs).
- [ ] **Step 2: Rot.** Run: `go test -count=1 ./internal/relay/...` — Expected: neue Tests schlagen mit 404 `not_found` bzw. 400 `invalid_field` fehl, `TestOpenAPIMatchesRoutes` noch grün.
- [ ] **Step 3: Umsetzen**, OpenAPI ergänzen.
- [ ] **Step 4: Grün.** Run: `go test -count=1 ./internal/relay/... ./cmd/relay/...` — Expected: `ok`.
- [ ] **Step 5: Commit** `feat(relay): sleep schedule, cluster state and sign-off endpoints`.

---

### Task 5: Agent meldet sich ab

**Files:**
- Modify: `internal/push/reporter.go`, `internal/agent/agent.go:268-281`
- Test: `internal/push/reporter_test.go`, `internal/agent/agent_test.go`

**Interfaces:**
- Produces: `ReporterConfig.SignOffTimeout time.Duration` (Vorgabe 5 s). `Run` schickt nach dem Ende von `ctx` genau eine Meldung `{replica, status: "bye", time}` mit eigenem Zeitlimit, wenn der Relay vorher mindestens eine Meldung bestätigt hat. Kein Wiederholen, kein Log, kein erneuter Versuch mit `keys`. `Agent.Run` wartet auf das Ende von `reporter.Run`, bevor es zurückkehrt.

- [ ] **Step 1: Tests schreiben:** `TestReporterSignsOffOnShutdown` (Status `bye`, Unterschrift gültig, kein `details`), `TestReporterNoSignOffBeforeFirstSuccess`, `TestReporterSignOffGivesUpAfterTimeout` (Relay antwortet nicht; `Run` kehrt nach `SignOffTimeout` zurück), `TestReporterSignOffErrorNotLogged` (Relay antwortet 400; Log leer), `TestAgentWaitsForSignOff` (Agent mit Test-Relay; nach `cancel` ist die Abmeldung angekommen, bevor `Run` zurückkehrt).
- [ ] **Step 2: Rot.** Run: `go test -count=1 ./internal/push/ ./internal/agent/` — Expected: `TestReporterSignsOffOnShutdown` läuft in `relay.next` in die Zeitgrenze.
- [ ] **Step 3: Umsetzen.**
- [ ] **Step 4: Grün.** Run wie oben mit `-race` — Expected: `ok`.
- [ ] **Step 5: Commit** `feat(agent): sign off from the push relay on shutdown`.

---

### Task 6: Doku und Version

**Files:**
- Modify: `docs/relay.md` (Routen, gespeicherte Daten, Massenschutz, Schonfrist), `docs/security-grpc.md` oder die Push-Doku (Abmeldung), `docs/milestones.md`, `README.md`, `deploy/helm/kube-pulse/Chart.yaml` (0.8.0), `site/public/datenschutz/index.html` und `site/public/en/…` (Relay speichert zusätzlich Schlafzeit und Abmeldezeit je Cluster-Kennung)

- [ ] **Step 1:** Texte ergänzen. Kein Server-Detail (Host, Adresse, Pfad) in der Doku.
- [ ] **Step 2: Prüfen.** Run: `set -o pipefail; go test -count=1 ./... && go vet ./...` — Expected: alles `ok`.
- [ ] **Step 3: Commit** `docs: sleep schedule, sign-off and silence detection`.

Ausrollen (Relay, dann Agent 0.8.0 auf dem Gardener-Test-Shoot, Website) geschieht erst auf Marcos Zuruf und ist nicht Teil dieses Plans.
