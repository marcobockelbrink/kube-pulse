# Mitteilung vor dem Support-Ende: Umsetzungsplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 60 und 14 Tage vor dem Support-Ende der Kubernetes-Version und am Tag danach kommt je eine Mitteilung.

**Architecture:** Neue Hinweisart `support` neben `cve`, `cert`, `node`. Der Agent berechnet aus `pulse.ClusterInfo` den
aktuellen Zeitpunkt und meldet genau einen Hinweis, dessen Tag Version und Zeitpunkt verdeckt. Der Relay behandelt die Art
wie `node`. Die Apps melden sich mit `notice_min.support` an und bauen den Text aus dem verschlüsselten Kurztext.

**Tech Stack:** Go (Relay, Agent), Swift/SwiftUI (`KubePulseKit`, App, Notification-Extension), Kotlin/Compose, Caddy.

**Spec:** `docs/superpowers/specs/2026-12-24-support-end-notice-design.md`

## Global Constraints

- Reihenfolge Relay → Agent → iOS → Android, je ein PR. Nichts ausrollen ohne „roll aus“.
- Beim Ausrollen: Relay mit Caddy-Datei zuerst, dann die Website mit der ergänzten Datenschutzseite, erst danach Agent und Apps.
- Art `support`, einzige Stufe `due`. Tag = `NoticeTag(detail_key, "support", "<minor>/<60|14|end>")`.
- Kurztext `{"v":"1.35","e":"2027-02-28"}`; Version und Datum nie im Klartext, auch nicht in Logs.
- Zeitpunkte ab 08:00 UTC: `60` ab Ende−60 Tage, `14` ab Ende−14 Tage, `end` ab Ende+1 Tag.
- Anbieter-Versionen (`Managed`): leere Liste. Keine Aussage: Art fehlt im Bericht.
- Keine „behoben“-Mitteilung; der Agent sendet nie `renewed` für `support`. Keine neuen Cluster-Rechte. Ampel unverändert.
- Je Verhalten erst ein Test, der fehlschlägt. Vor jedem PR `code-reviewer` und `sicherheits-review`, danach Codacy.

## Review Focus

1. Agent und Telefon rechnen am Wechseltag verschieden (Mitteilung kommt verspätet an) → Text rechnet nach dem Telefon:
   „in 13 Tagen“, „heute“, „endete am“ (Tasks 3 und 4).
2. Kurztext fehlt, ist kaputt oder hat ein unmögliches Datum → allgemeiner Satz, kein Absturz (Tasks 3 und 4).
3. Zwei Replikas melden am Wechseltag gleichzeitig `60` und `14` → keine Sammelmitteilung an Geräte, die `60` schon
   haben (Task 1).
4. Liste geladen, aber die Version ist zu alt oder zu neu für sie → keine Aussage statt leerer Liste (Task 2).
5. Relay ohne `support`, aber mit `node` → `node`, `cert`, `cve` bleiben angemeldet (Tasks 3 und 4).

---

### Task 1: Vertrag und Relay (PR `feat/support-notice-relay`)

**Files:**
- Modify: `internal/pushproto/notice.go`, `testdata/push/vectors.json` (Generator in `pushproto_test.go`)
- Modify: `internal/relay/notify/notice.go`, `deploy/relay/Caddyfile.example`, `deploy/relay/kube-puls-relay.caddy`
- Modify: `docs/relay.md` (deutsch und englisch), `docs/relay-openapi.yaml`
- Test: `internal/pushproto/pushproto_test.go`, `internal/relay/notify/notice_test.go`, `internal/relay/pushapi/handler_test.go`

**Interfaces (Produces):**
- `NoticeKinds["support"] = {"due"}`, `ExplicitResolveKinds["support"] = true`
- `type SupportDetails struct { Version string \`json:"v"\`; Ends string \`json:"e"\` }`
- `func SealSupport(detailKey [32]byte, clusterID string, d SupportDetails) (string, error)`; passt es nicht: Fehler, kein Kürzen
- Testvektor `notice_support` mit Schlüssel `1.35/60`, sonst wie `notice_node`

- [ ] **Tests schreiben:** `TestNoticeKindsSupport` (Stufe `due` hat Rang 1, `lost` Rang 0, `ValidNoticeMin({"support":"due"})`),
  `TestSealSupportVector`, `TestNoticeSupportStepsPushOncePerTag` (Tag 60 → 1 Push, Tag 14 → 2, Tag end → 3, jeder
  wiederholte Bericht → keiner), `TestNoticeSupportGoneIsSilent` (leere Liste → kein `notice_resolved`; alter Tag erneut →
  kein Push), `TestNoticeSupportReplicasStraddleSwitch` (A meldet 60, B 14, Gerät kennt 60 → genau ein einzelner Push mit
  dem Kurztext von 14). Dazu im Handler-Test: `notice_min {"support":"due"}` wird
  angenommen, `{"support":"lost"}` mit 400 abgelehnt.
- [ ] **Rot zeigen:** `go test -count=1 ./internal/pushproto ./internal/relay/...`; auch `TestCaddyfilesAllowLargestStatusReport`
  muss nach dem Eintrag in `NoticeKinds` rot sein, bis Caddy angepasst ist.
- [ ] **Umsetzen:** `noticeRules["support"] = {explicitResolve: …}`; `max_size 100KiB` → `128KiB` in beiden Caddy-Dateien.
- [ ] **Doku:** `support` überall dort, wo `node` als Art steht; Absatz, was der Relay aus dem Zeitpunkt schließen kann.
- [ ] **Grün:** `go test -count=1 ./... && go vet ./...`; Commit `feat(relay): Hinweisart Support-Ende`.

### Task 2: Agent (PR `feat/support-notice-agent`)

**Files:**
- Create: `internal/push/support.go`, `internal/push/support_test.go`
- Modify: `internal/push/reporter.go` (`dropOrder`, Voreinstellung `cfg.Notices`), `internal/k8srelease/k8srelease.go`
- Modify: `docs/architecture.md`, `docs/deploy.md` (wo die Hinweisarten stehen)

**Interfaces:**
- Consumes: `pushproto.SealSupport`, `pulse.ClusterInfo{APIServer, SupportEnds, Managed, ListTime}`
- Produces: `func k8srelease.Minor(raw string) (string, bool)` („v1.35.4“ → „1.35“);
  `func supportStep(ends, now time.Time) string` („“, „60“, „14“, „end“);
  `func supportNotices(log *slog.Logger, now func() time.Time) NoticeSource`

- [ ] **Tests schreiben:** `TestSupportStep` für Ende 2027-02-28: 2026-12-30T07:59Z → „“, 08:00Z → „60“,
  2027-02-14T07:59Z → „60“, 08:00Z → „14“, 2027-02-28T23:59Z → „14“, 2027-03-01T07:59Z → „14“, 08:00Z → „end“.
  `TestSupportNotices`: ein Hinweis mit Tag, Stufe `due` und entschlüsselbarem Kurztext; Patch-Wechsel → gleicher Tag;
  1.36 → leere Liste; GKE → leere Liste, auch ohne Liste; keine Version, keine Liste oder Version nicht gelistet → keine
  Aussage; Verschlüsselungsfehler → keine Aussage. `TestSupportFingerprintChangesWithTime`.
  `TestSupportReportHasNoPlainVersion`: JSON des Berichts enthält weder `1.35` noch `2027-02-28`.
  `TestReporterDropsSupportFirst`: Relay lehnt `support` mit 400 ab → `node`, `cert`, `cve` gehen durch.
- [ ] **Rot zeigen:** `go test -count=1 ./internal/push ./internal/k8srelease`
- [ ] **Umsetzen:** `dropOrder = {"support", "node", "cert", "cve"}`.
- [ ] **Grün:** ganze Go-Suite und `go vet`; Commit `feat(agent): Support-Ende als Hinweis melden`.

### Task 3: iOS (PR `feat/support-notice-ios`)

**Files:**
- Modify: `KubePulseKit/Sources/KubePulseKit/{RelayClient,Notices,PushPayload,PushRewrite}.swift`
- Modify: `KubePulse/{PushCoordinator,SleepCoordinator}.swift`, Aufrufer von `migrateToNodes`, `Views/PushSection.swift`,
  `Localizable.xcstrings`, `docs/app-ios.md`
- Test: `KubePulseKitTests/SupportNoticeTests.swift`, `KubePulseTests/SupportNoticeTests.swift` (Projektdatei wie bei `NodeTests`)

**Interfaces (Produces):**
- `PushSwitches.supportEnd: Bool` (fehlt in alter Ablage → `false`; zählt in `anyOn` und `hasDetails`; `defaultNew`: `true`)
- `RelaySupport.supportNotices: Bool = true`
- `struct SupportDetails { let version: String; let ends: Date }`, `init(json: Data) throws`
- `PushText.render(_:name:support:language:now:)`
- `PushRecord.noSupportNoticesSince: Date?`, `PushRecord.deferredSupport: Bool?`, `migrateToSupport()`, Vermerk `push.supportMigrated`

**Texte:**

| Fall | Deutsch | Englisch |
|---|---|---|
| ab 2 Tagen | Kubernetes 1.35: Support endet in 60 Tagen (28.02.2027) | Kubernetes 1.35: support ends in 60 days (Feb 28, 2027) |
| morgen | Kubernetes 1.35: Support endet morgen (28.02.2027) | Kubernetes 1.35: support ends tomorrow (Feb 28, 2027) |
| heute | Kubernetes 1.35: Support endet heute (28.02.2027) | Kubernetes 1.35: support ends today (Feb 28, 2027) |
| vorbei | Kubernetes 1.35: Support endete am 28.02.2027 | Kubernetes 1.35: support ended on Feb 28, 2027 |
| ohne Details | Support-Ende der Kubernetes-Version: Näheres in der App | End of support for the Kubernetes version: see the app |
| Schalter | Support-Ende | End of support |
| Hinweis | Support-Ende: Mitteilung 60 und 14 Tage bevor der Support der Kubernetes-Version endet und am Tag danach. Nicht bei Anbieter-Versionen wie GKE, EKS oder k3s. | End of support: notifies 60 and 14 days before support for the Kubernetes version ends, and the day after. Not for provider versions such as GKE, EKS or k3s. |
| gesperrt | Dein Relay kennt Hinweise zum Support-Ende noch nicht | Your relay does not support notices about the end of support yet |

- [ ] **Tests schreiben:** alle Textzeilen, Testvektor `notice_support`, Gerät in `America/Los_Angeles` zeigt denselben Tag,
  kaputter Kurztext (kein JSON, `2027-02-30`, leere Version) → Satz ohne Details, Schalter aus → allgemeiner Text ohne
  Clustername; Anmeldung sendet `"support":"due"`; Rückfall `support` → `node` → `cert` → `cve`; Umstellung einmal und still,
  Cluster ohne Mitteilungen bleibt aus, spätere Wahl „aus“ bleibt; abgelehnt → gesperrt, nach 24 h neu gefragt.
- [ ] **Rot zeigen:** `swift test --filter Support` und App-Test im Simulator.
- [ ] **Umsetzen**; `add.push.defaultsNote` um „Support-Ende“ / „end of support“ ergänzen.
- [ ] **Grün:** ganze Kit-Suite und App-Tests; Commit `feat(ios): Mitteilung vor dem Support-Ende`.

### Task 4: Android und Datenschutzseite (PR `feat/support-notice-android`)

**Files:**
- Modify: `core/push/{PushSwitches,RelayClient,NoticeCipher,PushText}.kt`, `push/{Notifications,PushRegistrar}.kt`,
  `store/ClusterRepository.kt`, `model/AppModel.kt`, `ui/{ClusterSettingsScreen,SettingsScreen}.kt`,
  `res/values/strings.xml`, `res/values-de/strings.xml`, `docs/app-android.md`
- Modify: `site/public/datenschutz/index.html`, `site/public/en/privacy/index.html`
- Test: `SupportNoticeTest.kt` (core), `AppModelSupportTest.kt`, `StoreSupportTest.kt`, `ScreensTest.kt`

**Interfaces (Produces):** `enum SupportThreshold { OFF(""), DUE("due") }`, `PushSwitches.supportMin`,
`RelaySupport.supportNotices`, `SupportDetails(version: String, ends: LocalDate)`, `DeferredSupport(since, support)`,
Ablage `support`, `push_support`, `push_no_support_notices`.

- [ ] **Tests schreiben:** dieselben Verhalten und Texte wie Task 3.
- [ ] **Rot zeigen**, dann **umsetzen**.
- [ ] **Datenschutzseite (de/en):** Schalter und Werkseinstellung ergänzen; ein Satz, dass der Zeitpunkt eines solchen
  Hinweises auf die Kubernetes-Version schließen lassen kann.
- [ ] **Grün:** Tests und Lint, `site/check.sh`; Commit `feat(android): Mitteilung vor dem Support-Ende`.
