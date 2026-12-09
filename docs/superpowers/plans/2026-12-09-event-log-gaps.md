# Ereignis-Log: ehrliche Lücken – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die App zeigt eine Lücke im Agent-Verlauf nur noch, wenn keine Replika durchgehend aufgezeichnet hat, beschriftet Kürzungen ehrlich, erklärt beides per ⓘ und holt je Vordergrund-Sitzung einmal den ganzen Verlauf.

**Architecture:** Der Agent ermittelt aus den Pods seines eigenen Deployments (nur `list`, Namespace per Downward API, Selector per Flag) den Start der ältesten bereiten Replika und meldet ihn als `covered_since`; zusätzlich `truncated_before`, wenn er Einträge verworfen hat. Die App entscheidet „Lücke“ anhand von `covered_since` statt `recording_since`, kennt einen neuen Eintrag „gekürzt“ und erzwingt den ersten Abruf je Vordergrund-Sitzung vollständig.

**Tech Stack:** Go 1.x (client-go, gRPC, protobuf), Helm, Swift/SwiftUI (KubePulseKit, Swift Testing + XCTest).

**Spec:** `docs/superpowers/specs/2026-12-09-event-log-gaps-design.md`

## Global Constraints

- Agent bleibt rein lesend: nur `get/list/watch` auf Pods; keine neuen RBAC-Regeln (ClusterRole erlaubt `list` auf Pods schon).
- Proto abwärtskompatibel: nur neue Felder `covered_since = 3`, `truncated_before = 4` in `ListEventsResponse`; `recording_since` behält seine Bedeutung.
- Alte Agents (Felder fehlen) → App verhält sich exakt wie heute.
- Replika-Fenster 120 s (`EventLog.replicaWindow`) gilt auch für die neuen Vergleiche.
- Texte de/en in `Localizable.xcstrings`; Gesprochenes (VoiceOver) wie bestehende Einträge.
- Go-Code nach `make proto` / iOS-Code nach `make -C apps/ios proto` regenerieren (protoc 36.2, CI prüft Drift).
- Test zuerst (Marco-Regel): alle neuen Tests rot vorzeigen und mit Marco durchsprechen, bevor implementiert wird.

## Review Focus

1. Pod-Liste nicht lesbar (RBAC eingeschränkt, Timeout) → `covered_since` = eigener Start, kein Absturz, kein Warn-Spam je Puls.
2. Replika noch nicht Ready (startet gerade) → zählt nicht als Abdeckung.
3. Agent läuft lokal ohne Namespace/Selector (`--kubeconfig`) → Abdeckung aus, Verhalten wie eine einzelne Replika.
4. Agent 7+ Tage ohne Farbwechsel → `truncated_before` wandert mit der Altersgrenze, App (täglich geöffnet) zeigt **keinen** Kürzungs-Eintrag.
5. Uhrenversatz Agent ↔ iPhone ≤ 120 s → weder Lücke noch Kürzung.

---

### Task 1: Agent – Kürzung und Abdeckung im Store, Proto, Server

**Files:**
- Modify: `proto/kubepulse/v1/pulse.proto` (ListEventsResponse), regenerate `gen/`
- Modify: `internal/pulse/store.go`
- Create: `internal/pulse/coverage.go`
- Modify: `internal/server/server.go` (`ListEvents`)
- Test: `internal/pulse/store_test.go`, `internal/pulse/coverage_test.go`, `internal/server/server_test.go`

**Interfaces:**
- Produces:
  - `type pulse.History struct { Events []Event; RecordingSince, CoveredSince, TruncatedBefore time.Time }`
  - `func (s *Store) History(since time.Time) History` (ersetzt `Events`; zero `RecordingSince` = noch kein Puls)
  - `func (s *Store) SetPeersSince(t time.Time)` – frühester Start bereiter Geschwister; zero = unbekannt
  - `func pulse.PeersSince(pods []corev1.Pod) time.Time` – frühestes `state.running.startedAt` des ersten Containers unter Pods mit Condition `Ready=True`; zero, wenn keiner
  - Proto: `google.protobuf.Timestamp covered_since = 3; google.protobuf.Timestamp truncated_before = 4;`

Semantik: `CoveredSince` = min(eigener erster Puls, PeersSince falls nicht zero). `TruncatedBefore` = Zeit des ältesten behaltenen Eintrags, sobald je ein Eintrag durch Grenze (200) oder Alter (7 Tage) verworfen wurde; sind alle verworfen: die Altersgrenze `now-7d`; nie verworfen: zero → Feld nicht gesetzt.

- [ ] **Step 1: Failing tests**
  - `TestHistoryCoveredSinceUsesOldestReadyPeer`: Store-Start 10:00, `SetPeersSince(08:00)` → `CoveredSince == 08:00`.
  - `TestHistoryCoveredSinceIgnoresLaterPeer`: Start 10:00, Peers 11:00 → `10:00`.
  - `TestHistoryCoveredSinceWithoutPeers`: kein `SetPeersSince` → eigener Start.
  - `TestHistoryTruncatedBeforeAfterCap`: 201 Wechsel → `TruncatedBefore == events[oldest kept].Time`.
  - `TestHistoryTruncatedBeforeAfterAgePrune`: Wechsel vor 8 Tagen, Uhr vorgestellt → gesetzt; ohne Verwerfen → zero.
  - `TestPeersSinceSkipsNotReady`: zwei Pods, einer `Ready=False` mit früherem Start → Start des bereiten.
  - `TestPeersSinceEmpty`: keine Pods / keiner running → zero.
  - `TestListEventsSetsCoverageFields` (server): beide Felder gesetzt bzw. `truncated_before` nil, wenn zero.
- [ ] **Step 2:** `go test ./internal/pulse/ ./internal/server/` → FAIL (undefined: History/PeersSince/CoveredSince).
- [ ] **Step 3:** Proto-Felder ergänzen, `make proto`; Store um `peersSince`, `truncated bool` erweitern (in `prune` und Cap setzen), `History` implementieren, `Events` entfernen und Aufrufer umstellen; `PeersSince` in `coverage.go`; `ListEvents` setzt Felder.
- [ ] **Step 4:** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5:** Commit `fix(agent): report covered_since and truncated_before in ListEvents`.

### Task 2: Agent – Geschwister finden (Config, Agent-Loop, Chart)

**Files:**
- Modify: `internal/config/config.go` (+ `config_test.go`)
- Modify: `internal/agent/agent.go` (+ `agent_test.go`)
- Modify: `deploy/helm/kube-pulse/templates/deployment.yaml`, `docs/deploy.md` (ein Satz)

**Interfaces:**
- Consumes: `pulse.PeersSince`, `Store.SetPeersSince` (Task 1)
- Produces: `Config.PodNamespace string` (Env `POD_NAMESPACE`), `Config.PeerSelector string` (Flag `--peer-selector`, Env `KUBE_PULSE_PEER_SELECTOR`)

- [ ] **Step 1: Failing tests**
  - `TestParsePeerSelectorFlagAndEnv` (config): Flag gewinnt vor Env; ungültiger Selector (`labels.Parse` Fehler) → Startfehler.
  - `TestCollectSetsPeersSinceFromOwnPods` (agent, fake clientset): zwei Pods mit passenden Labels im Namespace `kp`, ein fremder Pod mit früherem Start in anderem Namespace → `CoveredSince` = Start des eigenen älteren.
  - `TestCollectPeerListErrorKeepsOwnStart`: Fake-Reactor liefert Fehler auf gefiltertes `list pods` → `CoveredSince` = eigener Start, Puls trotzdem gespeichert, höchstens ein Warn-Log je Fehlerwechsel (nicht je Puls).
  - `TestCollectWithoutNamespaceSkipsPeers`: leerer Namespace oder Selector → kein zusätzlicher `list`-Aufruf.
- [ ] **Step 2:** `go test ./internal/config/ ./internal/agent/` → FAIL.
- [ ] **Step 3:** Config-Felder; in `collect` nach `store.Set` einmal `Pods(ns).List(ctx, {LabelSelector})` → `SetPeersSince(PeersSince(items))`, bei Fehler `SetPeersSince(time.Time{})`, Warnung nur beim Übergang ok→Fehler. Chart: `env: POD_NAMESPACE` via `fieldRef: metadata.namespace`, Arg `--peer-selector=app.kubernetes.io/name={{ .Chart.Name }},app.kubernetes.io/instance={{ .Release.Name }}`.
- [ ] **Step 4:** `go test ./... && go vet ./...` → PASS; `helm template t deploy/helm/kube-pulse -f <test-values> | grep -E 'POD_NAMESPACE|peer-selector'` → beide Zeilen.
- [ ] **Step 5:** Commit `fix(agent): find sibling replicas for history coverage`.

### Task 3: App-Kit – neue Felder, Lücke nach Abdeckung, Kürzungs-Eintrag

**Files:**
- Modify: `apps/ios/KubePulseKit/Sources/KubePulseKit/Generated/*` (`make -C apps/ios proto`)
- Modify: `AgentConnection.swift` (`AgentHistory`, Mapping)
- Modify: `EventLog.swift` (`merge`, `EventKind`, `EventText`)
- Modify: `apps/ios/KubePulse/AppModel.swift:1026` (neue Argumente durchreichen)
- Modify: `apps/ios/KubePulse/Localizable.xcstrings`
- Test: `AgentConnectionTests.swift`, `EventLogTests.swift`, `AppModelTests.swift`

**Interfaces:**
- Produces:
  - `AgentHistory.coveredSince: Date?`, `AgentHistory.truncatedBefore: Date?`
  - `EventLog.merge(agent:clusterID:recordingSince:coveredSince: Date? = nil, truncatedBefore: Date? = nil)`
  - `LogEntry.Kind.historyTruncated`
  - Texte: de „Ältere Einträge nicht mehr verfügbar“ / en „Older entries no longer available“

Regel in `merge` (nur wenn eine Marke existiert, `last` wie heute = letztes erfolgreiches Zusammenführen):
1. `base = coveredSince ?? recordingSince`. Liegt `base > last + 120 s` → `.historyGap` bei `base` (wie heute).
2. Sonst, wenn `truncatedBefore > last + 120 s` → `.historyTruncated` bei `truncatedBefore`.
3. Sonst kein Eintrag. Marke rückt im Fall 1/2 auf die Eintragszeit, sonst wie heute (früheste).
Ohne `coveredSince` und ohne `truncatedBefore` (alter Agent) → exakt heutiges Verhalten.

- [ ] **Step 1: Failing tests**
  - `listEventsMapsCoverageFields` (Kit): Antwort mit beiden Feldern → `AgentHistory` trägt sie; ohne → `nil`.
  - `replicaRestartCoveredBySiblingIsNoGap`: Marke gesetzt, Zusammenführen um T; danach `recordingSince = T+1h`, `coveredSince = T-1d` → kein `.historyGap`.
  - `allReplicasRestartedIsGap`: `coveredSince = T+1h` → `.historyGap` bei T+1h.
  - `truncationIsNotLabelledRestart`: `coveredSince = T-1d`, `truncatedBefore = T+1h` → `.historyTruncated`, kein `.historyGap`.
  - `quietWeekTruncationBeforeLastMergeIsSilent`: `truncatedBefore = T-1h` → nichts.
  - `oldAgentWithoutCoverageKeepsTodaysBehaviour`: nur `recordingSince = T+1h` → `.historyGap` (wie heute).
  - `truncatedTitleDeEn` (App): Titel/Sprechtext de/en wie oben.
- [ ] **Step 2:** `make -C apps/ios test-kit` und `make -C apps/ios test-app` → FAIL (fehlende Member).
- [ ] **Step 3:** Proto regenerieren, Felder mappen, `merge` nach Regel oben, neuen Kind + Texte, `AppModel` reicht `history.coveredSince/truncatedBefore` durch.
- [ ] **Step 4:** `make -C apps/ios check` (Tests + Prüfungen) → PASS.
- [ ] **Step 5:** Commit `fix(ios): show history gaps only when no replica covered them`.

### Task 4: App – ganzer Abruf je Vordergrund-Sitzung, ⓘ-Hilfe

**Files:**
- Modify: `apps/ios/KubePulse/AppModel.swift` (`fetchAgentHistoryIfDue`, `sceneBecameActive`)
- Modify: `apps/ios/KubePulse/Views/EventLogView.swift`
- Modify: `apps/ios/KubePulse/Localizable.xcstrings`
- Test: `apps/ios/KubePulseTests/AppModelTests.swift`

**Interfaces:**
- Consumes: `.historyGap`, `.historyTruncated` (Task 3)
- Produces: `EventText.help(_ entry: LogEntry, language: String) -> String?` (nil für andere Kinds)

Hilfetexte (Marco liest gegen):
- Lücke de: „Zu dieser Zeit lief im Cluster kein kube-pulse-Agent – alle Replikas wurden neu gestartet. Farbwechsel davor, die die App noch nicht abgeholt hatte, sind nicht erfasst. Der Verlauf kann hier unvollständig sein.“ / en: „No kube-pulse agent was running in the cluster at this time – all replicas restarted. Color changes before it that the app had not fetched yet were not recorded. The history may be incomplete here.“
- Gekürzt de: „Der Agent behält höchstens 200 Einträge und 7 Tage. Ältere Einträge sind herausgefallen, bevor die App sie abholen konnte. Der Verlauf davor kann unvollständig sein.“ / en: „The agent keeps at most 200 entries and 7 days. Older entries dropped out before the app could fetch them. The history before this may be incomplete.“

- [ ] **Step 1: Failing tests**
  - `firstFetchPerForegroundSessionIsFull`: Cluster mit gespeichertem Wechsel; `sceneBecameActive` → erster Abruf mit `since == nil`, zweiter fälliger Abruf mit `since != nil`; nach `sceneEnteredBackground` + `sceneBecameActive` wieder `nil`.
  - `helpTextForGapAndTruncated`: de/en wie oben; `colorChange` → `nil`.
- [ ] **Step 2:** `make -C apps/ios test-app` → FAIL.
- [ ] **Step 3:** `fullFetched: Set<UUID>` in AppModel, beim Aktivwerden leeren; `fetchAgentHistoryIfDue` nutzt `full: !fullFetched.contains(id)` und merkt sich erfolgreichen Vollabruf. In `EventLogView` an Zeilen mit Hilfetext einen `Button` mit `Image(systemName: "info.circle")` und `accessibilityLabel` „Erklärung“/„Explanation“, der ein `.popover`/Sheet mit dem Text zeigt.
- [ ] **Step 4:** `make -C apps/ios check` → PASS; Simulator-Demo (`-KPDemoHistory`) mit Lücke sichtbar prüfen (Screenshot im PR).
- [ ] **Step 5:** Commit `feat(ios): explain history gaps and fetch full history once per session`.

### Abschluss

- [ ] `go test ./...`, `make -C apps/ios check` grün (`set -o pipefail`).
- [ ] `code-reviewer` über den Branch, danach `sicherheits-review` (Punkte: RBAC unverändert, keine neuen Endpunkte, Pod-Metadaten nur intern).
- [ ] PR `fix: honest history gaps across agent replicas`, CI vollständig grün prüfen, squash-merge.
- [ ] Später (Marco): Test auf seinem Gardener-Cluster mit 2 Replikas, eine Replika löschen → keine Lücken-Zeile.
