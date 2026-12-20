# Nodes kommen und gehen – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ungeplant verschwundene Nodes kommen als Mitteilung (Hinweis-Art `node`, Stufe `lost`); beitretende und gesperrte Nodes färben die Ampel innerhalb einer Anlauf- bzw. Wartungsfrist nicht rot; beide Fristen sind je Cluster in der App einstellbar, nur von OIDC-Geräten.

**Architecture:** Im Paket `pulse` vergleicht ein `NodeTracker` (Speicher im Agenten, wie `RolloutClock`) die Node-Liste per Watch (nicht je Runde) mit dem vorigen Stand und ordnet Verschwundene nach dem letzten gesehenen Zustand ein; dieselbe Runde gibt nicht bereiten Nodes einen Zustand (`NotReady`/`Joining`/`Maintenance`) und färbt nur `NotReady` rot. Verlorene Nodes gehen über die vorhandene Hinweis-Quelle-Schnittstelle (`push.NoticeSource`) an den Relay; die Art `node` nutzt `explicitResolve` (nie „behoben“). Die Fristen liegen verschlüsselt beim Relay (`PUT/GET /v1/clusters/{c}/settings`, signiert mit dem Report-Schlüssel); der Agent bietet `Get/SetClusterSettings` per gRPC an.

**Tech Stack:** Go (client-go fake), SQLite im Relay, protobuf, Swift/SwiftUI, Kotlin/Compose.

**Spec:** `docs/superpowers/specs/2026-12-19-node-lifecycle-design.md` (Hinweis-Weg: `2026-12-18-notices-design.md`; Muster `explicitResolve`: `2026-12-18-certificates-design.md`, Abschnitt „Fund verschwindet“)

## Global Constraints

- Agent rein lesend: keine neuen Kubernetes-Rechte (Nodes `get/list/watch` gibt es schon), keine Schreibzugriffe auf den Cluster.
- Einordnung beim Verschwinden nach dem **zuletzt gesehenen** Zustand: Taint `ToBeDeletedByClusterAutoscaler`, `karpenter.sh/disrupted` oder `karpenter.sh/disruption` → geplant (`autoscaler`); `spec.unschedulable` → geplant (`maintenance`); sonst ungeplant. `DeletionCandidateOfClusterAutoscaler` allein zählt **nicht**.
- Ampel: rot, wenn mindestens ein nicht bereiter Node weder „tritt bei“ (`creationTimestamp` jünger als Anlaufzeit) noch „in Wartung“ (gesperrt oder Autoscaler-Taint und NotReady seit weniger als Wartungsfrist ab `Ready.lastTransitionTime`) ist, oder `NodesTotal == 0`. `NodesReady/NodesTotal` unverändert.
- Standard Anlaufzeit 10 min, Wartungsfrist 30 min; Bereiche Anlaufzeit 2–60 min, Wartungsfrist 5–240 min (je ganze Minuten).
- Hinweis `node`: Stufe `lost`; Tag `pushproto.NoticeTag(detailKey, "node", name + ":" + creationTimestamp.UTC().Format(time.RFC3339))`; offen 24 h, danach 24 h `withdrawn`, dann vergessen; nie `notice_resolved` (Relay-Regel `explicitResolve: true`, `pushEveryRise: false`).
- Kurztext `pushproto.NodeDetails{N string "n"; T string "t" (RFC 3339, Zeit des Verschwindens); S string "s" ("ready"|"notready"); M int "m" (Minuten NotReady, 0 wenn ready); U bool "u" (ohne vorheriges Sperren, immer true für lost)}`, versiegelt wie CVE/Cert (AAD `clusterID + "/node"`), ≤ 256 Base64.
- Einstellungen: nur Zertifikatsart `auth.KindOIDC` darf `SetClusterSettings`; `KindInvite` → `PermissionDenied`. Werte außerhalb → `InvalidArgument`. Ablage beim Relay als AES-GCM-Blob (eigener Schlüssel aus `push_key` per HKDF, Info `kube-pulse/v1/settings`, AAD `clusterID + "/settings"`), Relay nimmt nur höhere `version`. Ohne Push: nur im Speicher der Replika.
- App-Schalter „Verschwundene Nodes“ je Cluster: an/aus, Standard an (`notice_min.node = "lost"`), stille Umstellung bestehender Cluster einmal (Muster CVE/Cert). Rückfall bei altem Relay: Arten einzeln weglassen, bis er annimmt (erst `node`, dann `cert`), nie `cve` verlieren.
- Ereignis-Log: `node_lost`, `node_removed` (Grund `autoscaler`|`maintenance`), `node_joined`; gleiche Grenzen wie heute.
- Proto additiv: `NotReadyNode.state`, `Pulse.nodes_joining = 28`, `Pulse.nodes_maintenance = 29`, `Event.node_event`, `ClusterSettings`, RPCs. Protokoll-Stufe bleibt. iOS/Android gleich, Texte DE/EN wortgleich. Kein Release, kein Tag, kein Upload. Go-Tests `-count=1`.

## Review Focus

1. **Agent-Neustart, Listenfehler, erste Runde:** Ohne vorige Liste keine Aussage über Verschwundene; eine fehlgeschlagene Node-Liste darf nie „alle verschwunden“ bedeuten (Task 1).
2. **Node mit gleichem Namen neu angelegt** (Talos/Gardener ersetzt die VM): neuer UID/creationTimestamp → altes als verschwunden, neues als beigetreten; Tag aus Name + creationTimestamp hält beide auseinander (Task 1, 3).
3. **Zwei Replikas, Einstellungen gleichzeitig geändert:** höhere Version gewinnt beim Relay, die verlierende Replika übernimmt beim nächsten Abgleich; App sieht nach dem Speichern den gültigen Stand (Task 4, 5).
4. **Älterer Relay:** `PUT /settings` → 404: Agent behält Wert im Speicher und meldet `persisted=false`, App sagt „gilt bis zum Neustart des Agents“; `notice_min.node` abgelehnt → Rückfall ohne `node` (Tasks 5, 7, 8).
5. **Fremd-Texte (Node-Namen) und Mengen:** Namen säubern/kürzen; höchstens 64 Hinweise; viele gleichzeitig verschwundene Nodes ergeben eine Sammelmitteilung (Task 3).

---

### Task 1: Node-Zustände, Ampelregel und `NodeTracker`

**Files:** Modify `internal/pulse/pulse.go` (+ Test), Create `internal/pulse/nodes.go`, `internal/pulse/nodes_test.go`.

**Interfaces:**
- Produces:
  - `type NodeState int` mit `NodeNotReady = 1`, `NodeJoining = 2`, `NodeMaintenance = 3` (= Proto-Enum); `NotReadyNode.State NodeState`.
  - `type NodeGrace struct { Join, Maintenance time.Duration }`, `DefaultNodeGrace = NodeGrace{10 * time.Minute, 30 * time.Minute}`; `Options.NodeGrace func() NodeGrace` (nil = Standard).
  - `Pulse.NodesJoining, NodesMaintenance int`.
  - `type NodeLeaveReason string` – `NodeLeftAutoscaler = "autoscaler"`, `NodeLeftMaintenance = "maintenance"`, `NodeLeftUnplanned = "unplanned"`.
  - `type LostNode struct { Name string; Created, At time.Time; WasReady bool; NotReadyFor time.Duration }`
  - `type NodeChange struct { Kind string /* "lost"|"removed"|"joined" */; Name string; Reason NodeLeaveReason; At time.Time }`
  - `type NodeTracker struct{...}`, `func NewNodeTracker() *NodeTracker`, `Options.Nodes *NodeTracker`.
  - `Pulse.LostNodes []LostNode` (offen: jünger als 24 h), `Pulse.LostWithdrawn []LostNode` (24–48 h), `Pulse.NodeChanges []NodeChange` (nur Änderungen dieser Runde, für das Ereignis-Log). Agent-intern, nicht im Proto außer über Events.
- Regeln Tracker: Schlüssel UID; erste Runde nach Start und jede Runde nach einer fehlgeschlagenen Node-Liste setzt nur den Stand (keine Changes). `joined` nur für Nodes, die nach der ersten Runde neu erscheinen. Verschwundene nach Tabelle in Global Constraints.

- [ ] **Step 1: Failing tests:** `TestJoiningNodeGreen` (NotReady, erzeugt vor 9 min → grün, `NodesJoining == 1`, State Joining; 11 min → rot); `TestCordonedNodeMaintenance` (unschedulable, NotReady seit 29 min → grün, Maintenance; 31 min → rot); `TestAutoscalerTaintMaintenance` (Taint `ToBeDeletedByClusterAutoscaler` wie gesperrt); `TestPlainNotReadyRed`; `TestCandidateTaintNotMaintenance`; `TestNodeGraceFromOptions` (Join 2 min → nach 3 min rot); `TestTrackerAutoscalerRemoval` (letzter Stand Taint, Node weg → `removed/autoscaler`, keine LostNodes); `TestTrackerKarpenterRemoval` (beide Taint-Namen); `TestTrackerCordonRemoval` (`removed/maintenance`); `TestTrackerUnplannedLoss` (→ LostNodes mit WasReady, `lost`); `TestTrackerLostAfterNotReady` (NotReadyFor = Zeit seit lastTransition); `TestTrackerFirstRoundSilent`; `TestTrackerListErrorSilent` (Fehlerrunde, dann Liste ohne Node X → keine Aussage, weil Vergleichsbasis fehlt); `TestTrackerSameNameNewNode` (neuer UID → lost + joined); `TestTrackerLostWindow` (24 h offen, 24–48 h withdrawn, danach weg).
- [ ] **Step 2:** `go test -count=1 ./internal/pulse/` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `go test -count=1 -race ./internal/pulse/` → PASS.
- [ ] **Step 5: Commit** `feat(pulse): Anlaufzeit und Wartungsfrist für Nodes, verschwundene Nodes erkennen`

### Task 2: Ereignis-Log

**Files:** `internal/pulse/events.go` (+ Test), Agent-Verdrahtung (`internal/agent/agent.go`).

- Produces: `Event.Node *NodeChange` (Ereignis ohne Ampelwechsel: `From == To == ` aktueller Status). Jede `NodeChange` einer Runde ergibt ein Ereignis; Grenzen (200 Einträge, 7 Tage) unverändert.
- [ ] Step 1: Failing tests: drei Änderungen in einer Runde → drei Ereignisse; Ampelwechsel und Node-Ereignis in einer Runde → beide. Step 2 FAIL. Step 3 umsetzen, Agent übergibt `NodeTracker` und `NodeGrace` in `Options`. Step 4 `go test -count=1 ./internal/pulse/ ./internal/agent/` PASS. Step 5 Commit `feat(agent): Node-Ereignisse im Ereignis-Log`.

### Task 3: Hinweis-Art `node`

**Files:** `internal/pushproto/notice.go` (+ Vektor `notice_node` in `testdata/push/vectors.json`), `internal/relay/notify/notice.go`, `internal/relay/pushapi/handler.go` (nichts Neues außer Art bekannt), `docs/relay.md`, `docs/relay-openapi.yaml`, `internal/push/notices.go`, `internal/push/reporter.go`, Tests.

- Produces: `NoticeKinds["node"] = {"lost"}`; `ExplicitResolveKinds["node"] = true`; `noticeRules["node"] = {explicitResolve: true}`; `NodeDetails`, `SealNode` (kürzt `N` bei Bedarf); Quelle `nodeNotices` (Kind `"node"`): `ok=false`, solange der Tracker keine Vergleichsbasis hat; `LostNodes` offen (Stufe `lost`), `LostWithdrawn` als `withdrawn`; höchstens 64, offene zuerst (neueste zuerst), glatt gekürzt.
- [ ] Step 1: Failing tests: Vektor reproduzierbar; Relay: zwei Replikas melden denselben Tag → eine Mitteilung; 4 auf einmal → Sammelmitteilung; Tag fällt weg → keine Mitteilung; `withdrawn` → still. Push: erste Runde → keine Art `node`; ein verlorener → ein Hinweis mit Kurztext; nach 24 h withdrawn. Step 2 FAIL. Step 3 umsetzen. Step 4 `go test -count=1 ./...` PASS. Step 5 Commit `feat(push): verschwundene Nodes als Hinweis`.

### Task 4: Relay – Einstellungen ablegen

**Files:** `internal/relay/store/store.go` (Tabelle `cluster_settings(cluster_id TEXT PRIMARY KEY REFERENCES cluster ON DELETE CASCADE, version INTEGER NOT NULL, blob TEXT NOT NULL)`), `internal/relay/pushapi/handler.go` (`routeSettingsPut = "PUT /v1/clusters/{cluster}/settings"`, `routeSettingsGet = "GET /v1/clusters/{cluster}/settings"`), `docs/relay-openapi.yaml`, `docs/relay.md`, Tests.

- Body PUT: `{"version": <int64 ≥ 1>, "blob": "<base64, ≤ 512>"}`; beide Routen signiert mit dem Report-Schlüssel des Clusters (gleiche Prüfung wie `status`, unbekannter Cluster → 404 `not_found`). Version ≤ gespeicherter → 409 `conflict` mit gespeicherter Version im Body. GET → 200 `{"version","blob"}` mit `ETag: "<version>"`, `If-None-Match` gleich → 304, nichts gespeichert → 404 `not_found`. Rate-Limit wie Status.
- [ ] Step 1: Failing tests (PUT/GET, Version, Signatur falsch → 401, Gerät mit Subscribe-Schlüssel → 401, 304, Body zu groß → 413). Step 2 FAIL. Step 3 umsetzen. Step 4 `go test -count=1 ./internal/relay/...` PASS. Step 5 Commit `feat(relay): Cluster-Einstellungen verschlüsselt ablegen`.

### Task 5: Agent – Einstellungen, RPCs, Abgleich

**Files:** `proto/kubepulse/v1/pulse.proto` (nur RPCs + `ClusterSettings`, Rest in Task 6), Create `internal/agent/settings.go` (+ Test), `internal/push/settings.go` (Relay-Client, + Test), `internal/server/settings.go` (+ Test), `internal/agent/agent.go`.

**Interfaces:**
```proto
message ClusterSettings {
  google.protobuf.Duration join_grace = 1;
  google.protobuf.Duration maintenance_grace = 2;
  int64 version = 3;      // 0 = defaults, never saved
  bool editable = 4;      // the calling device may change them
  bool persisted = 5;     // stored at the relay (false: this replica only, until restart)
}
message GetClusterSettingsRequest {}
message SetClusterSettingsRequest { google.protobuf.Duration join_grace = 1; google.protobuf.Duration maintenance_grace = 2; int64 base_version = 3; }
// in PulseService:
rpc GetClusterSettings(GetClusterSettingsRequest) returns (ClusterSettings);
// OIDC devices only (PERMISSION_DENIED for invited devices); INVALID_ARGUMENT
// outside 2–60 / 5–240 whole minutes; ABORTED when base_version is not the
// current version (reload and retry).
rpc SetClusterSettings(SetClusterSettingsRequest) returns (ClusterSettings);
```
- `agent.Settings` (nebenläufig sicher): `Grace() pulse.NodeGrace`, `Get() (NodeGrace, version int64, persisted bool)`, `Set(ctx, g, baseVersion) (…, error)`: neue Version = max(bekannt)+1, versiegeln, `PUT`; 409 → Relay-Stand übernehmen, `ABORTED`; 404/kein Push → nur Speicher, `persisted=false`. Abgleich: beim Start und nach jedem Statusbericht `GET` mit ETag; höhere Version übernehmen; Blob nicht entschlüsselbar → ignorieren, einmal loggen.
- [ ] Step 1: Failing tests: Invite → PermissionDenied; OIDC → gilt sofort (nächste Runde nutzt neue Grace); 1 min → InvalidArgument; base_version alt → Aborted; zwei Agent-Instanzen mit Fake-Relay: A setzt, B übernimmt nach nächstem Abgleich; Relay 404 → persisted false; Get liefert `editable` je Zertifikatsart. Step 2 FAIL. Step 3 umsetzen (Code erzeugen). Step 4 `go test -count=1 ./...`, `make proto-compat REF=origin/main` PASS. Step 5 Commit `feat(agent): Anlaufzeit und Wartungsfrist je Cluster einstellbar`.

### Task 6: Proto für Zustände und Ereignisse, Server, CLI

- `enum NodeState { NODE_STATE_UNSPECIFIED = 0; NODE_STATE_NOT_READY = 1; NODE_STATE_JOINING = 2; NODE_STATE_MAINTENANCE = 3; }`, `NotReadyNode.state` (nächste freie Nummer), `Pulse.nodes_joining = 28`, `Pulse.nodes_maintenance = 29`, `message NodeEvent { string kind = 1; string name = 2; string reason = 3; }`, `Event.node_event` (nächste freie Nummer). Server-Mapping mit Säubern, `TestProtoFieldNumbersStable` ergänzen. CLI: „4/5 ready, 1 joining“, Node-Ereignisse in der Ereignis-Ausgabe.
- [ ] Steps wie gewohnt; Commit `feat(proto): Node-Zustände und Node-Ereignisse`.

### Task 7: iOS

Muster: Zertifikate (#135). Verhalten:
- NotReady-Liste: Joining „tritt bei“, Maintenance „in Wartung“ (grau), nur NotReady rot; Kopf „4/5 bereit · 1 tritt bei“ / „1 in Wartung“.
- Ereignis-Log: „node-3 verschwunden (nicht vom Autoscaler entfernt)“, „node-3 entfernt (Autoscaler)“, „node-3 entfernt (Wartung)“, „node-7 beigetreten“.
- Push-Schalter „Verschwundene Nodes“ (an/aus, Standard an, stille Umstellung einmal, Rückfall-Kette `node` → `cert` → nur `cve`), Mitteilung „Node {name} ist verschwunden (nicht vom Autoscaler entfernt)“ / Sammel „{n} Nodes verschwunden“ / ohne Details „Ein Node ist verschwunden“.
- Cluster-Einstellungen: Abschnitt „Nodes“ mit „Anlaufzeit neuer Nodes“ (2–60 min) und „Wartungsfrist gesperrter Nodes“ (5–240 min), Speichern über `SetClusterSettings`; nicht `editable` → gesperrt, Fußzeile „Nur die Einrichtung per Anmeldung kann das ändern“; `persisted == false` → „Gilt bis zum Neustart des Agents (Push aus)“; Agent ohne RPC (UNIMPLEMENTED) → Abschnitt ausgeblendet; ABORTED → neu laden und Hinweis „Inzwischen geändert, bitte prüfen“.
- Hilfe: „Läuft der Agent nur mit einer Replika auf dem verlorenen Host, kann die Meldung fehlen.“
- EN-Texte: „joining“, „in maintenance“, „Node {name} disappeared (not removed by an autoscaler)“, „{n} nodes disappeared“, „A node disappeared“, „node-3 removed (autoscaler)“, „node-3 removed (maintenance)“, „node-7 joined“, „Disappeared nodes“, „Join grace for new nodes“, „Maintenance grace for cordoned nodes“, „Only the setup via sign-in can change this“, „Applies until the agent restarts (push off)“, „Changed in the meantime, please check“, „If the agent runs as a single replica on the lost host, the notification can be missing.“
- [ ] Steps: Failing tests → `make -C apps/ios test` FAIL → umsetzen → `make -C apps/ios check` PASS, Bildschirmfoto Demo (Detail mit „tritt bei“, Einstellungen) → Simulator beenden → Commit `feat(ios): Nodes kommen und gehen`.

### Task 8: Android

Wie Task 7, Texte wortgleich. `make -C apps/android check`, Bildschirmfoto, Emulator beenden. Commit `feat(android): Nodes kommen und gehen`.

### Task 9: Ende-zu-Ende im docker-lab, Doku, PR

- [ ] `test/e2e/nodes_test.go` (Build-Tag `e2e`, nur `--context admin@docker-lab`, Muster `certs_test.go`): (a) Worker sperren (Test-Kubeconfig, nicht der Agent), Container neu starten → Pulse grün mit Maintenance, danach entsperren; (b) Worker-Node-Objekt ohne Sperren löschen → Tracker meldet `lost` und nach Neuanmeldung des Kubelets `joined`. Aufräumen in `t.Cleanup`. docker-lab nur dafür starten, danach stoppen.
- [ ] Doku: README, `docs/app-ios.md`, `docs/app-android.md`, `docs/relay.md` (Art `node`, Einstellungen), `docs/architecture.md`.
- [ ] Alle Prüfungen grün mit `set -o pipefail`; `code-reviewer` über den Branch, `sicherheits-review` (neue Relay-Routen, RPC-Berechtigung, Versiegelung). PR per `gh pr create`, nach grüner CI squash-mergen. Kein Tag, kein Release, kein Upload.
