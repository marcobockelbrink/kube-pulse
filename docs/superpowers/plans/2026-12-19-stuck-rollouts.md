# Hängende Rollouts – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ein hängender Rollout von Deployment, StatefulSet oder DaemonSet färbt die Ampel gelb, steht mit Grund in beiden Apps und löst die bestehende Gelb-Mitteilung aus.

**Architecture:** Der Agent liest bei jeder Sammelrunde zusätzlich Deployments, ReplicaSets, StatefulSets und DaemonSets (nur `list`), bewertet sie in `internal/pulse/rollouts.go` und hält die 10-Minuten-Uhr für StatefulSet/DaemonSet in einem `RolloutClock` im Speicher. Das Ergebnis läuft auf den bestehenden Wegen weiter: Ampelregel in `CollectWith`, Push-Details (`rollouts_stuck` + Namen vorn), Proto-Felder 26/27, Apps zeigen einen Abschnitt „Rollouts“. Relay bleibt unverändert (Gelb kommt wie bisher über den Status).

**Tech Stack:** Go (client-go, fake clientset), Helm-Chart, protobuf (buf), Swift/SwiftUI (KubePulseKit + App), Kotlin/Compose (core + app).

**Spec:** `docs/superpowers/specs/2026-12-18-rollouts-design.md`

## Global Constraints

- Agent bleibt rein lesend: neue RBAC-Regel genau `apiGroups: ["apps"]`, `resources: ["deployments","replicasets","statefulsets","daemonsets"]`, `verbs: ["list","watch"]`. Keine Secrets, kein neuer Netzausgang.
- Ampel: `RolloutsStuck > 0` → gelb (nach der Rot-Regel, neben `PodsCrashing`/`PodsStuck`).
- Liste: höchstens `MaxListed` (20) `StuckRollouts`, längste zuerst (`Since` aufsteigend, dann Namespace, Name); `RolloutsStuck` ist die volle Zahl.
- Gründe (Wire-Werte): `crashing`, `not_ready`, `deadline`. Arten (Wire-Werte): `Deployment`, `StatefulSet`, `DaemonSet`. Clients zeigen unbekannte Werte unverändert.
- StatefulSet/DaemonSet gelten erst nach **10 Minuten** (`RolloutStuckAfter = 10 * time.Minute`) für dieselbe Revision/Generation als hängend; Agent-Neustart startet die Uhr neu.
- Proto additiv: `repeated StuckRollout stuck_rollouts = 26; int32 rollouts_stuck = 27;` in `Pulse`, `string rollout = 9;` in `CrashingPod`. Feld 25 bleibt für Zertifikate frei. `ProtocolLevel` bleibt 1.
- `PodsCrashing` bleibt die volle Zahl; ein crashender Pod eines hängenden Rollouts wird nur markiert, nicht abgezogen.
- Alle Texte aus dem Cluster gesäubert und gekürzt (`truncate`, Namen 253, Gründe 64); Zahlen nie negativ.
- iOS und Android gleicher Umfang; Texte DE/EN identisch zwischen den Plattformen.
- Kein Ereignis-Log-Eintrag für Rollouts (Nicht-Ziel). Kein Release, kein Tag, kein Upload.
- Go-Tests immer `go test -count=1 ./...`.

## Review Focus

1. **Altes Chart, neuer Agent (RBAC fehlt):** `list deployments` liefert Forbidden → die Runde darf nicht scheitern; Rollouts fehlen, Ampel wie ohne Rollouts, einmalige Warnung im Log (Test in Task 1 und 2).
2. **StatefulSet mit `rollingUpdate.partition > 0`:** gestaffelter Rollout ist Absicht, `updateRevision ≠ currentRevision` bleibt dauerhaft → nicht gelb, solange `updatedReplicas >= replicas - partition` und `readyReplicas >= replicas` (Test in Task 1).
3. **Deployment auf 0 skaliert oder ohne ReplicaSet mit Pods:** Frist überschritten, aber keine neuen Pods → Grund `deadline`, kein Absturz bei fehlendem `spec.replicas` (nil = 1) (Test in Task 1).
4. **Objekt verschwindet oder Revision wechselt:** Uhr-Eintrag fällt weg bzw. startet neu; kein Speicherwachstum über gelöschte Objekte (Test in Task 1).
5. **Sehr viele hängende Rollouts / lange Namen in der Push-Meldung:** Namen vorn, Kürzung über das bestehende `maxNames`/`SealDetails`-Kürzen, Meldung passt immer (Test in Task 3).

---

### Task 1: Rollout-Erkennung in `internal/pulse`

**Files:**
- Create: `internal/pulse/rollouts.go`, `internal/pulse/rollouts_test.go`
- Modify: `internal/pulse/pulse.go` (Options, Pulse, CrashingPod, CollectWith, Ampelregel)

**Interfaces:**
- Produces:
  - `const RolloutStuckAfter = 10 * time.Minute`
  - `const (RolloutCrashing = "crashing"; RolloutNotReady = "not_ready"; RolloutDeadline = "deadline")`
  - `const (KindDeployment = "Deployment"; KindStatefulSet = "StatefulSet"; KindDaemonSet = "DaemonSet")`
  - `type StuckRollout struct { Namespace, Name, Kind, Reason string; Ready, Updated, Desired, Restarts int; Since time.Time }`
  - `type RolloutClock struct{...}` (nebenläufig sicher), `func NewRolloutClock() *RolloutClock`
  - `Options.Rollouts *RolloutClock` – nil: frische Uhr nur für diesen Aufruf (StatefulSet/DaemonSet werden dann nie hängend, Deployments schon)
  - `Pulse.StuckRollouts []StuckRollout`, `Pulse.RolloutsStuck int`, `Pulse.RolloutError error` (nur fürs Log, wird nie gesendet – wie `UsageError`)
  - `CrashingPod.Rollout string` – Name des hängenden Rollouts im selben Namespace, sonst leer

Regeln (aus der Spec, verbindlich):

| Objekt | hängend, wenn |
|---|---|
| Deployment | Bedingung `Progressing` mit `Status=False` und `Reason=ProgressDeadlineExceeded`, und `spec.paused` nicht gesetzt. `Since` = `LastTransitionTime` dieser Bedingung. |
| StatefulSet | `updateStrategy.type` ≠ `OnDelete` und (`updateRevision ≠ currentRevision` **oder** `readyReplicas < replicas`) seit `RolloutStuckAfter` für dieselbe `updateRevision`. Mit `partition = p > 0`: statt Revisionsvergleich `updatedReplicas < replicas - p`. |
| DaemonSet | `updateStrategy.type` ≠ `OnDelete`, `observedGeneration == generation` und (`updatedNumberScheduled < desiredNumberScheduled` oder `numberUnavailable > 0`) seit `RolloutStuckAfter` für dieselbe `generation`. |

Neue Pods: Deployment → Pods, deren Controller-OwnerRef das ReplicaSet des Deployments mit der höchsten Annotation `deployment.kubernetes.io/revision` ist; StatefulSet → Label `controller-revision-hash == status.updateRevision`; DaemonSet → Label `pod-template-generation == generation` (so braucht der Agent keine ControllerRevisions). Zuordnung Pod→Objekt immer über Controller-OwnerRef-UID, nie über Namen.

Grund: mindestens ein neuer Pod ist `crashLooping` → `crashing`; sonst gibt es neue Pods und mindestens einer ist nicht bereit → `not_ready`; sonst `deadline`. `Ready` = bereite neue Pods, `Updated` = Zahl neuer Pods, `Desired` = `spec.replicas` (nil = 1) bzw. `desiredNumberScheduled`, `Restarts` = Summe der Container-Neustarts neuer Pods.

- [ ] **Step 1: Failing tests in `rollouts_test.go`** (fake clientset, feste `Options.Now`, eine gemeinsame `RolloutClock` über mehrere `CollectWith`-Aufrufe):
  - `TestDeploymentDeadlineNotReady`: Deadline überschritten, 3 gewünscht, neuer Pod 1 bereit von 3 → `Status == StatusYellow`, `StuckRollouts[0] == {Kind:"Deployment", Reason:"not_ready", Ready:1, Updated:3, Desired:3}`, `RolloutsStuck == 1`.
  - `TestDeploymentDeadlineCrashing`: neuer Pod im CrashLoop mit 5 Neustarts → `Reason "crashing"`, `Restarts 5`, und `CrashingPods[0].Rollout == "web"`, `PodsCrashing == 1`.
  - `TestDeploymentDeadlineNoNewPods`: auf 0 skaliert / `spec.replicas` nil ohne neue Pods → `Reason "deadline"`.
  - `TestDeploymentPausedNotStuck`, `TestDeploymentProgressingNotStuck` (Progressing=True) → grün, keine Einträge.
  - `TestOldReplicaSetCrashIgnored`: crashender Pod des *alten* ReplicaSets → `CrashingPods[0].Rollout == ""`.
  - `TestStatefulSetStuckAfterTenMinutes`: neue Revision, neuer Pod nicht bereit: bei +9 min grün, bei +10 min gelb (`Since` = erster Sichtzeitpunkt); danach `currentRevision == updateRevision` und alle bereit → grün.
  - `TestStatefulSetNewRevisionRestartsClock`: Revision wechselt bei +8 min → bei +12 min noch grün.
  - `TestStatefulSetPartitionNotStuck`: `partition 2`, `replicas 3`, `updatedReplicas 1`, alle bereit, 30 min → grün.
  - `TestOnDeleteNeverStuck`: StatefulSet und DaemonSet mit `OnDelete`, 60 min → grün.
  - `TestDaemonSetUnavailableTenMinutes`: `numberUnavailable 1` → nach 10 min gelb; `observedGeneration < generation` → nie gelb.
  - `TestRolloutClockForgetsVanished`: Objekt gelöscht → nach der nächsten Runde enthält die Uhr keinen Eintrag mehr (Test über eine kleine Hilfsfunktion `len()` im Testpaket).
  - `TestRolloutsListForbidden`: Reactor liefert Forbidden für `list deployments` → `CollectWith` liefert **kein** Fehler, `RolloutError != nil`, `StuckRollouts` leer, Ampel wie ohne Rollouts.
  - `TestStuckRolloutsCapAndOrder`: 25 hängende Deployments → 20 Einträge, ältestes `Since` zuerst, `RolloutsStuck == 25`.
  - `TestRolloutTextSanitised`: Name mit Steuerzeichen → gesäubert.
- [ ] **Step 2:** `go test -count=1 ./internal/pulse/ -run 'Rollout|Deployment|StatefulSet|DaemonSet|OnDelete|OldReplicaSet'` → FAIL (undefinierte Namen bzw. falsche Werte).
- [ ] **Step 3:** `func collectRollouts(ctx context.Context, cs kubernetes.Interface, pods []corev1.Pod, now time.Time, clock *RolloutClock) (stuck []StuckRollout, podRollout map[types.UID]string, err error)` in `rollouts.go`; `CollectWith` ruft es nach der Pod-Schleife, setzt `CrashingPod.Rollout` über die Pod-UID (dafür beim Anlegen der `CrashingPod` die UID merken, ohne sie ins Struct zu legen), sortiert/kürzt wie die anderen Listen und ergänzt die Ampelregel `p.PodsCrashing > 0 || p.PodsStuck > 0 || p.RolloutsStuck > 0`. `RolloutClock` speichert je `kind/ns/name` die Revision und den ersten Sichtzeitpunkt; Einträge, die in einer Runde nicht im wartenden Zustand gesehen wurden, werden entfernt.
- [ ] **Step 4:** `go test -count=1 ./internal/pulse/` → PASS; `go vet ./internal/pulse/`.
- [ ] **Step 5: Commit** `feat(agent): hängende Rollouts erkennen`

### Task 2: Agent und Chart

**Files:**
- Modify: `internal/agent/agent.go` (Feld `rollouts *pulse.RolloutClock`, in `collect` an `opts.Rollouts`; `RolloutError` einmalig loggen nach dem Muster von `logUsage`), Übersetzungsdateien der Agent-Logs (gleiches Muster wie `agent.node_metrics_unavailable`)
- Modify: `deploy/helm/kube-pulse/templates/clusterrole.yaml`, `deploy/examples/rbac.yaml`, `deploy/helm/chart_test.go` (`TestRBACExactlyReadAndSAR`)
- Test: `internal/agent/agent_test.go`

**Interfaces:**
- Consumes: `pulse.NewRolloutClock`, `pulse.Options.Rollouts`, `pulse.Pulse.RolloutError` (Task 1)

- [ ] **Step 1: Failing tests:** `TestRBACExactlyReadAndSAR` erwartet zusätzlich (nach `pods,nodes`) `{APIGroups: ["apps"], Resources: ["deployments","replicasets","statefulsets","daemonsets"], Verbs: ["list","watch"]}`; Agent-Test: zwei `collect`-Runden mit derselben Uhr machen ein StatefulSet nach 10 min gelb (Uhr bleibt über Runden erhalten); Forbidden auf `apps` → genau eine Warnzeile über zwei Runden, Wechsel zurück zu „geht“ → eine Info-Zeile.
- [ ] **Step 2:** `go test -count=1 ./deploy/helm/ ./internal/agent/` → FAIL.
- [ ] **Step 3:** Umsetzen; Kommentar in `clusterrole.yaml` auf Deutsch wie die bestehenden („Rollouts von Deployments, StatefulSets, DaemonSets; nur lesen“).
- [ ] **Step 4:** `go test -count=1 ./deploy/helm/ ./internal/agent/` → PASS.
- [ ] **Step 5: Commit** `feat(chart): Agent darf Rollouts lesen`

### Task 3: Push-Details

**Files:**
- Modify: `internal/pushproto/pushproto.go` (`Details.RolloutsStuck int \`json:"rollouts_stuck,omitempty"\``), `internal/push/reporter.go` (`details`)
- Modify: `testdata/push/vectors.json` (neuer Vektor `details_rollouts`)
- Test: `internal/pushproto/pushproto_test.go`, `internal/push/reporter_test.go`

**Interfaces:**
- Produces: JSON-Schlüssel `rollouts_stuck` (fehlt bei 0); Namen der hängenden Rollouts als `ns/name` **vor** allen anderen Namen; Vektor `details_rollouts` mit Klartext `{"nodes_not_ready":0,"pods_crashing":1,"rollouts_stuck":1,"names":["shop/web","shop/web-7d9f-abcde"]}` (gleiche `cluster_id`/Schlüssel wie `details`, eigene Nonce `c0c1…cbcb`), den Task 5/6 in den Apps prüfen.

- [ ] **Step 1: Failing tests:** `TestDetailsRolloutsFirst` (Pulse mit 1 Rollout `shop/web` + 1 crashendem Pod → `Names[0] == "shop/web"`, `RolloutsStuck == 1`); `TestDetailsNoRolloutsKeyOmitted` (JSON ohne `rollouts_stuck`); `TestDetailsVectorRollouts` (Vektor reproduzierbar mit fester Nonce); `TestDetailsManyRolloutsFit` (20 Rollouts mit 253-Zeichen-Namen → `SealDetails` liefert Blob ≤ `MaxDetails`).
- [ ] **Step 2:** `go test -count=1 ./internal/pushproto/ ./internal/push/` → FAIL.
- [ ] **Step 3:** Umsetzen; `RolloutsStuck = max(p.RolloutsStuck, len(p.StuckRollouts))`. Kein eigener Bericht bei neuen Rollouts: der Relay meldet gelb→gelb nie erneut; die Details kommen mit dem nächsten Herzschlag oder Statuswechsel (schützt das 60/h-Limit).
- [ ] **Step 4:** `go test -count=1 ./internal/pushproto/ ./internal/push/` → PASS.
- [ ] **Step 5: Commit** `feat(push): hängende Rollouts in den Mitteilungsdetails`

### Task 4: Proto, Server, CLI

**Files:**
- Modify: `proto/kubepulse/v1/pulse.proto`, generierter Code (`make proto` o. ä. – Go `gen/`, Swift `KubePulseKit/Generated/`), `internal/server/server.go`, `internal/cli/format.go`, `docs/architecture.md`
- Test: `internal/server/server_test.go` (bzw. `problems_test.go`), `internal/cli/*_test.go`

**Interfaces:**
- Produces:
  ```proto
  // A rollout that does not finish (see docs/superpowers/specs/2026-12-18-rollouts-design.md).
  message StuckRollout {
    string namespace = 1;
    string name = 2;
    // "Deployment", "StatefulSet" or "DaemonSet"; show unknown values as they are.
    string kind = 3;
    // "crashing", "not_ready" or "deadline"; show unknown values as they are.
    string reason = 4;
    int32 ready = 5;
    int32 updated = 6;
    int32 desired = 7;
    int32 restarts = 8;
    google.protobuf.Timestamp since = 9;
  }
  // in Pulse:
  repeated StuckRollout stuck_rollouts = 26; // at most 20, longest stuck first
  int32 rollouts_stuck = 27;                 // full number
  // in CrashingPod:
  string rollout = 9; // name of the stuck rollout (same namespace) this pod belongs to
  ```

- [ ] **Step 1: Failing tests:** Server-Test: Pulse mit einem `StuckRollout` → Proto-Felder gesetzt, Zählerwerte geklemmt (negativ → 0), Texte gesäubert; `CrashingPod.Rollout` kommt an. CLI-Test: Ausgabe enthält `shop/web rollout stuck (Deployment): not_ready 1/3` und `… and N more stuck rollouts`.
- [ ] **Step 2:** `go test -count=1 ./internal/server/ ./internal/cli/` → FAIL.
- [ ] **Step 3:** Proto ändern, Code erzeugen, `rolloutsToProto` neben `stuckPodsToProto`, CLI-Zeilen neben den Stuck-Pod-Zeilen.
- [ ] **Step 4:** `go test -count=1 ./...` und `make proto-compat REF=origin/main` → PASS / keine wire-brechende Änderung.
- [ ] **Step 5: Commit** `feat(proto): hängende Rollouts im Puls`

### Task 5: iOS

**Files (Muster wie Stuck-Pods aus #87):**
- KubePulseKit: `ProblemPods.swift` (bzw. neue `Rollouts.swift`), `PushPayload.swift` (`PushDetails.rolloutsStuck`, `count("rollouts_stuck")`, Body-Teil), Tests inkl. Vektor `details_rollouts`
- App: `Support/ProblemText.swift`, `Views/ClusterDetailView.swift` (Abschnitt „Rollouts“), Crash-Zeile mit Zusatz, `Support/DemoScenario.swift`, `Localizable.xcstrings`, Tests

Texte (verbindlich, DE / EN):
- Abschnitt: „Rollouts“ / „Rollouts“
- `not_ready`: „Rollout von {name} hängt: neue Pods werden nicht bereit ({ready} von {desired})“ / „Rollout of {name} is stuck: new pods do not become ready ({ready} of {desired})“
- `crashing`: „Rollout von {name} hängt: neue Pods crashen ({n} Neustart|Neustarts)“ / „Rollout of {name} is stuck: new pods crash ({n} restart|restarts)“
- `deadline`: „Rollout von {name} hängt: Frist überschritten“ / „Rollout of {name} is stuck: progress deadline exceeded“
- Unbekannter Grund: „Rollout von {name} hängt“ / „Rollout of {name} is stuck“
- Zusatz in der Crash-Liste: „gehört zu Rollout {name}“ / „part of rollout {name}“
- Mitteilungs-Body-Teil: „1 Rollout hängt“ / „{n} Rollouts hängen“; EN „1 rollout stuck“ / „{n} rollouts stuck“ – nach den Stuck-Pods, Namen wie bisher dahinter.
- Mehr als gelistet: „+{n} weitere“ / „+{n} more“ (vorhandenen Schlüssel nutzen, falls es ihn gibt).

- [ ] **Step 1: Failing tests:** Text je Grund inkl. Einzahl/Mehrzahl; unbekannte Art/Grund; Push-Body mit `rollouts_stuck`; Vektor `details_rollouts` entschlüsselt und gerendert; Demo enthält Deployment `web` mit `not_ready 1 von 3`.
- [ ] **Step 2:** `make -C apps/ios test` → FAIL.
- [ ] **Step 3:** Umsetzen; Zahlen klemmen, Texte über die vorhandene Säuberung.
- [ ] **Step 4:** `make -C apps/ios check` → PASS; Simulator-Bildschirmfoto Detail im Demo-Modus in den sdd-Ordner, Simulator danach beenden.
- [ ] **Step 5: Commit** `feat(ios): hängende Rollouts im Cluster-Detail`

### Task 6: Android

**Files (Muster wie Stuck-Pods aus #87):**
- core: `PulseModel.kt`, `push/DetailCipher.kt`, `push/PushText.kt`, `demo/DemoScenario.kt`, Tests inkl. Vektor `details_rollouts`
- app: `agent/PulseMapper.kt`, `ui/DetailScreen.kt`, `ui/Texts.kt`, `res/values/strings.xml`, `res/values-de/strings.xml`, Tests

Texte: exakt wie Task 5 (DE/EN wortgleich zu iOS).

- [ ] **Step 1: Failing tests:** wie Task 5 (Mapper klemmt Zahlen, Texte je Grund, Push-Body, Vektor, Demo).
- [ ] **Step 2:** `make -C apps/android check` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `make -C apps/android check` → PASS; Emulator-Bildschirmfoto Detail im Demo-Modus in den sdd-Ordner, Emulator danach beenden.
- [ ] **Step 5: Commit** `feat(android): hängende Rollouts im Cluster-Detail`

### Task 7: Ende-zu-Ende im docker-lab, Doku, PR

**Files:**
- Create: `test/e2e/rollout_test.go` (Build-Tag `e2e`, Muster wie `cve_test.go`)
- Modify: `README.md` (Funktionsliste), `docs/app-ios.md`, `docs/app-android.md`, `docs/architecture.md` (falls nicht in Task 4), Chart-README/`values.yaml`-Kommentar zur neuen RBAC-Regel

- [ ] **Step 1:** E2E: Test legt im docker-lab (nur `--context admin@docker-lab`) einen Namespace mit einem Deployment an (`progressDeadlineSeconds: 30`, Readiness-Probe schlägt immer fehl), Agent sammelt → `StuckRollouts` enthält es mit `not_ready`, Ampel gelb; Namespace danach löschen. docker-lab nur für den Test starten und danach stoppen. Der Agent selbst schreibt nichts.
- [ ] **Step 2:** `go vet ./...`, `go vet -tags e2e ./...`, `go test -count=1 ./...`, `make proto-compat REF=origin/main`, `make -C apps/ios check`, `make -C apps/android check` – alle grün mit `set -o pipefail`.
- [ ] **Step 3:** `code-reviewer` über den ganzen Branch, danach `sicherheits-review` (neue RBAC-Regel, Texte aus dem Cluster). Befunde beheben.
- [ ] **Step 4:** PR per `gh pr create` mit Beschreibung, Testergebnissen und Review-Ergebnis; nach grüner CI squash-mergen. **Kein Tag, kein Release, kein Upload.**
