# Kubernetes-CVE-Meldung Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Kube Puls meldet bekannte CVEs im Kubernetes-Kern (API-Server, Kubelet, kube-proxy) je Cluster, mit Schweregrad und Fix-Version, in der App und per Mitteilung ab einer einstellbaren Schwelle.

**Architecture:** Der Relay lädt alle 6 h die CVE-Daten und liefert eine öffentliche Liste unter `GET /v1/cve/kubernetes`. Der Agent holt sie, gleicht sie mit seinen Versionen ab, gibt die Funde im `Pulse` an die App und meldet sie dem Relay als HMAC-Tags mit Schweregrad und verschlüsseltem Kurztext. Der Relay entscheidet über die gespeicherte Tag-Menge je Art, was neu und was behoben ist, und schickt eigene Hinweis-Mitteilungen (`notice_new`/`notice_resolved`).

**Tech Stack:** Go (Agent, Relay, SQLite über modernc), Protobuf/gRPC, Swift/SwiftUI (iOS, KubePulseKit, NotificationService), Kotlin/Compose (Android, core-Modul).

**Spec:** `docs/superpowers/specs/2026-12-18-kubernetes-cve-design.md` und gemeinsamer Hinweis-Weg `docs/superpowers/specs/2026-12-18-notices-design.md` (Namen dort gehen vor). Dieser Plan baut den Hinweis-Weg **allgemein** (Arten `cve`, später `cert`, `node`); CVE ist die erste Art.

## Global Constraints

- Kein Release: kein Tag, keine Versionsnummern hochziehen, kein TestFlight/Play-Upload, kein Ausrollen. Ende = PR(s) gemergt auf `main`.
- Agent bleibt rein lesend: keine neue RBAC-Regel (Nodes listet er schon, `/version` ist Discovery). Keine neue Egress-Regel: der Agent spricht nur mit dem Relay.
- Der Relay sieht nie Kubernetes-Versionen oder CVE-Nummern im Klartext; nur Tag, Schweregrad, Flag `withdrawn`, verschlüsselte Blobs.
- Ampel Rot/Gelb/Grün bleibt unberührt.
- Abruf Relay und Agent: alle **6 Stunden**. Replika-Fenster **20 Minuten**. CVE-Sperrzeit je Gerät **5 Minuten**. Sammelmitteilung bei **mehr als 3** Funden auf einmal und immer beim ersten Bericht eines Clusters. Liste „veraltet“ ab **24 Stunden**.
- Schweregrad aus CVSS v3 Basiswert: ≥ 9,0 `critical`, ≥ 7,0 `high`, ≥ 4,0 `medium`, sonst `low`; ohne CVSS der Wert der Quelle; ohne beides `medium`.
- Schwelle je Art in `notice_min` (JSON-Objekt, z. B. `{"cve":"high"}`); fehlende Art = aus. CVE-Stufen `low` < `medium` < `high` < `critical`; in den Apps wählbar aus/`medium`/`high`/`critical`, Voreinstellung `high`. Apps ohne Feld → keine Hinweis-Mitteilungen.
- Tag = HMAC-SHA-256(`detail_key`, `kind + ":" + Schlüssel`) (bei `cve`: CVE-Nummer), erste 16 Byte als 32 Hex-Zeichen. Kurztext-Blob je Fund höchstens **256** Zeichen Base64, AAD `clusterID + "/" + kind`.
- Arten und Stufen stehen an **einer** Stelle (`pushproto.NoticeKinds`), damit `cert` und `node` später nur einen Eintrag brauchen.
- iOS und Android gleicher Funktionsumfang; Texte DE und EN.
- Go-Tests immer `go test -count=1 ./...` (Chart-Tests sonst gecacht). Vor jedem Commit: Tests + Linter grün (`set -o pipefail`).

## Review Focus

1. **Node-Upgrade läuft schrittweise, zwei Replikas melden unterschiedlich:** kein „behoben“, solange eine Replika im 20-Minuten-Fenster den Tag noch meldet → Test in Task 7.
2. **Relay startet neu, erste Replika meldet weniger Tags als gespeichert:** in den ersten 20 Minuten nach dem Start werden Tags nur ergänzt, nie entfernt → Test in Task 7.
3. **Kubelet-Version mit Anbieter-Zusatz oder führendem `v` (`v1.31.4-gke.1234`, `v1.30.2+k3s1`, `1.29.0-eks-abcdef`):** wird als `1.31.4` verglichen, `managed = true`; unlesbare Versionen werden übersprungen, nicht als „betroffen“ gewertet → Test in Task 2.
4. **Relay-Quelle nicht erreichbar oder liefert Müll:** letzte gute Liste bleibt, Zeitstempel bleibt alt, Agent hält den Stand; App zeigt nach 24 h „veraltet“ → Tests in Task 4 und Task 9.
5. **Rot-Mitteilung und CVE-Mitteilung im selben Tick:** beide werden zugestellt, getrennte Sperrzeit, getrennte Collapse-ID → Tests in Task 7 und Task 8.

---

### Task 1: Quelle prüfen (Spike, ohne Produktcode)

**Files:**
- Create: `internal/cve/testdata/osv-kubernetes.json` (gekürzter echter Abzug, 5–10 Einträge inkl. einem mit CVSS-Vektor und einem `withdrawn`, falls vorhanden)
- Modify: dieser Plan, Abschnitt „Ergebnis Task 1“ unten

- [ ] **Step 1:** OSV abfragen: `curl -s https://api.osv.dev/v1/query -d '{"package":{"name":"k8s.io/kubernetes","ecosystem":"Go"}}'`. Zusätzlich den offiziellen Feed `https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json` laden.
- [ ] **Step 2:** Für alle Kern-CVEs (Komponenten kube-apiserver, kubelet, kube-proxy) der letzten 24 Monate aus dem offiziellen Feed prüfen: Gibt es einen OSV-Eintrag mit `ranges` (`introduced`/`fixed`) und einen Schweregrad (`severity[].score` als CVSS-Vektor oder `database_specific.severity`)? Woran ist die Komponente erkennbar (`affected[].ecosystem_specific.imports[].path` o. ä.)?
- [ ] **Step 3:** Ergebnis unten eintragen: gewählte Quelle(n), Feld für Schweregrad, Feld für Komponente, Lücken. Fehlt OSV bei mehr als 2 Kern-CVEs, ergänzt der Relay aus dem offiziellen Feed (Task 4 bekommt dann einen zweiten Adapter).
- [ ] **Step 4:** Commit `docs(plan): CVE-Quelle geprüft` mit Testdaten.

**Ergebnis Task 1:** (geprüft am 19.12.2026, Abzüge in `internal/cve/testdata/`)

**Entscheidung:** OSV (`k8s.io/kubernetes`, Ecosystem Go) als Hauptquelle für Versionsbereiche und Schweregrad, der offizielle Feed als zweiter Adapter (Task 4) für Lücken und Aktualität. Der Schwellwert „mehr als 2 Kern-CVEs ohne OSV“ ist mit genau 2 nicht überschritten, aber beide fehlenden sind die neuesten (OSV ist seit 16.12.2025 stehengeblieben, jede neue Kern-CVE fehlt dort bis zur Synchronisierung). Der Feed-Adapter ist deshalb nötig, nicht optional.

**OSV-Abfrage** (`POST https://api.osv.dev/v1/query`): 87 Einträge in einer Antwort, kein `next_page_token`. 43 `GHSA-…` (mit Schweregrad), 44 `GO-…` (ohne Schweregrad). Dieselbe CVE kommt meist doppelt vor (GHSA + GO); Zusammenführen über `aliases[]` (CVE-Nummer). Neueste Einträge: GO-2025-4240 / GHSA-r6j8-c6r2-37rr (Dezember 2025). `withdrawn` kommt in keinem der 87 Einträge vor; das Feld trotzdem auswerten (Eintrag verwerfen, wenn gesetzt).

**Felder:**
- Schweregrad: `severity[].score` mit `severity[].type == "CVSS_V3"` ist der Vektor (`CVSS:3.1/AV:N/…`), kein Zahlenwert; Zahl muss der Relay selbst aus dem Vektor berechnen. Manche haben zusätzlich `CVSS_V4`. Grobstufe steht in `database_specific.severity` (`LOW`, `MODERATE`, `HIGH`, `CRITICAL`), nur bei GHSA. 43 von 87 haben beides, die 44 GO-Einträge keins von beiden.
- Komponente: nicht strukturiert. `affected[].ecosystem_specific.imports[].path` gibt es nur bei GO-Einträgen und nur bei 46 von 174 `affected`-Blöcken (z. B. `k8s.io/kubernetes/pkg/kubelet/server`), bei GHSA nie. Sonst nur Freitext in `summary`/`details` („Kubernetes kubelet arbitrary command execution“). Zuordnung kube-apiserver/kubelet/kube-proxy daher per Stichwort in `summary`+`details`, Rest = „Sonstige“ und wird nicht gemeldet. Das `package.name` taugt nicht (fast immer `k8s.io/kubernetes`; daneben `k8s.io/client-go`, `k8s.io/apimachinery`, `k8s.io/mount-utils`, `github.com/kubernetes/kubernetes` – nur `k8s.io/kubernetes` verwenden).
- Versionsbereiche: `affected[].ranges[]` mit `type: "SEMVER"` (alle 174), `events[]` mit `introduced`, `fixed`, selten `last_affected` (9 Mal; z. B. GHSA-3wgm-2gw2-vh5m: `introduced 0`, `last_affected 1.32.3`). Pro Minor-Linie ein eigener `affected`-Block (GHSA) oder mehrere `introduced/fixed`-Paare in einem Block (GO). Selten `affected[].versions[]` mit einzelnen Versionen (3 Einträge, z. B. `1.28.0`).
- Versionsform: **ohne** `v`-Präfix, dreiteilig (`1.31.6`), keine Pseudo-Versionen. `introduced` ist `0` (67 Mal) oder `1.29.0`. Vorabversionen kommen vor (`1.32.0-alpha.0`, `1.20.0-alpha.1`, `1.x.y-rc.N`, `-beta.N`); Semver-Vergleich mit Vorabversion nötig. Der Agent liest `v1.31.6+suffix` (z. B. `-gke.1`, `+k3s1`) und muss das vor dem Vergleich abschneiden.

**Offizieller Feed** (`…/official-cve-feed/index.json`, JSON Feed, 98 Einträge, `status` `fixed`, einmal `unknown` bei CVE-2020-8554): Felder `id` (CVE), `summary`, `date_published`, `url`, `external_url`, `content_text` (Markdown). Schweregrad und Versionen sind **nicht strukturiert**: CVSS-Vektor per Regex `CVSS:3\.\d/[A-Z:/]+` aus `content_text` (in allen 31 Einträgen der letzten 24 Monate vorhanden, Zahl steht daneben), Komponente und Bereiche aus Zeilen wie `kubelet: <= v1.34.11` unter „Affected Versions“ / „Fixed Versions“. Format schwankt (mit/ohne `v`, `-` oder Leerzeichen als Bereichstrenner, manchmal nur „All versions“). Bereiche sind „bis einschließlich“ je Minor-Linie; Anfang meist offen.

**Kern-CVEs der letzten 24 Monate** (kube-apiserver/kubelet/kube-proxy im Feed, 7 Stück):

| CVE | Komponente | OSV | Schweregrad OSV | Bereiche OSV |
|---|---|---|---|---|
| CVE-2026-124275 | kube-apiserver | **fehlt** | – | – |
| CVE-2026-76654 | kubelet (Windows) | **fehlt** | – | – |
| CVE-2025-5187 | kube-apiserver | ja | CVSS_V3, MODERATE | ja |
| CVE-2025-4563 | kube-apiserver/kubelet | ja | CVSS_V3, LOW | ja |
| CVE-2025-1767 | kubelet | ja | CVSS_V3, MODERATE | `introduced 0`, `last_affected 1.32.3` (Feed: „alle Versionen“) |
| CVE-2025-0426 | kubelet | ja | CVSS_V3, MODERATE | ja |
| CVE-2024-9042 | kubelet (Windows) | ja | CVSS_V3, MODERATE | ja |

Kein Kern-Eintrag ist (außer den zwei fehlenden) ohne Bereiche oder Schweregrad, sofern der GHSA-Eintrag genommen wird. Die GO-Zwillinge haben nie einen Schweregrad: Schweregrad aus dem GHSA-Zwilling über `aliases` ziehen. kube-proxy kommt in den letzten 24 Monaten in keiner CVE vor. Weitere Feed-Einträge (kube-controller-manager: CVE-2026-126533, CVE-2026-2270, ingress-nginx, Client-Bibliotheken, CSI-Treiber) sind nicht Kern und werden ignoriert; kube-controller-manager ist nicht in der Komponentenliste und fehlt ebenfalls in OSV.

**Folgen für Task 4:** (1) OSV-Adapter: Zwillinge über `aliases` verschmelzen, Schweregrad aus dem GHSA-Eintrag, Komponente per Stichwort, `withdrawn` verwerfen. (2) Feed-Adapter für alles, was OSV (noch) nicht hat: CVSS per Regex, Komponente und Bereiche per Zeilenparser; unlesbare Bereiche -> Eintrag ohne Bereiche markieren und nicht als „betroffen“ melden. (3) Zusammenführen über CVE-Nummer, OSV gewinnt, wenn beide vorhanden. Testdaten: `internal/cve/testdata/osv-kubernetes.json` (9 Einträge, Antwortformat `{"vulns":[…]}`, ohne `withdrawn`, da keiner existiert; ein Eintrag mit CVSS_V3+V4, einer mit `last_affected`, einer mit `versions[]`, GO ohne Schweregrad) und `internal/cve/testdata/k8s-official-feed.json` (6 Einträge, `content_text` auf 2500 Zeichen gekürzt).

### Task 2: Paket `internal/cve`: Listenformat und Abgleich

**Files:**
- Create: `internal/cve/cve.go`, `internal/cve/match.go`, `internal/cve/version.go`
- Test: `internal/cve/match_test.go`, `internal/cve/version_test.go`

**Interfaces:**
- Produces:
  - `type Severity string` mit `Low="low"`, `Medium="medium"`, `High="high"`, `Critical="critical"`; `func (s Severity) Rank() int` (0 unbekannt, 1–4); `func FromCVSS(score float64) Severity`
  - `type Range struct{ Introduced, Fixed string }` (JSON `introduced`, `fixed`; leeres `Fixed` = kein Fix)
  - `type Entry struct{ ID, Component string; Severity Severity; Ranges []Range; URL string; Published time.Time; Withdrawn bool }` (JSON snake_case); `Component` ∈ `kube-apiserver`, `kubelet`, `kube-proxy`, `kubernetes`
  - `type List struct{ Generated time.Time; Entries []Entry }` (JSON `generated`, `entries`) – Wire-Format der Relay-Route
  - `type Versions struct{ APIServer string; Kubelets map[string]int }` (Rohstring → Anzahl Nodes)
  - `type VersionCount struct{ Version string; Nodes int }`
  - `type Finding struct{ ID, Component string; Severity Severity; Current []VersionCount; Fixed []string; URL string; Managed, Withdrawn bool }`
  - `func CoreVersion(raw string) (core string, managed bool, ok bool)`
  - `func Match(l List, v Versions) []Finding` – sortiert nach Severity absteigend, dann ID

- [ ] **Step 1: Failing tests** in `version_test.go`: Tabelle `TestCoreVersion` mit `v1.31.4`→(`1.31.4`,false,true); `v1.31.4-gke.1234`→(`1.31.4`,true,true); `v1.30.2+k3s1`→(`1.30.2`,true,true); `1.29.0-eks-abcdef`→(`1.29.0`,true,true); `v1.32.0-rc.1`→(`1.32.0`,false,true) (Vorabversion = nicht managed); `latest`→ok=false.
- [ ] **Step 2: Failing tests** in `match_test.go`:
  - `TestMatchKubeletBelowFix`: Entry kubelet `{introduced:"1.31.0", fixed:"1.31.6"}`, Kubelets `{"v1.31.2":3}` → ein Finding, `Current=[{1.31.2,3}]`, `Fixed=["1.31.6"]`.
  - `TestMatchAfterUpgrade`: dieselbe Entry, Kubelets `{"v1.31.6":3}` → leer.
  - `TestMatchMixedKubelets`: `{"v1.31.2":1,"v1.31.6":2}` → Finding mit `Current=[{1.31.2,1}]`.
  - `TestMatchKubeProxyUsesKubelet`: Component `kube-proxy` wird gegen Kubelet-Versionen geprüft.
  - `TestMatchKubernetesComponentChecksAll`: Component `kubernetes` trifft API-Server-Version, `Current` enthält API-Server (Nodes 0) und Kubelets.
  - `TestMatchManaged`: API-Server `v1.31.4-gke.1234` → `Managed=true`.
  - `TestMatchUnparseableSkipped`: Kubelet `"weird"` → kein Finding, kein Panic.
  - `TestMatchWithdrawnFlagged`: Entry `Withdrawn=true`, Version im Bereich → Finding mit `Withdrawn=true`.
  - `TestMatchMultipleRangesFixedPerMinor`: Ranges für 1.30 und 1.31 → `Fixed` enthält nur die Fix-Version der betroffenen Minor.
- [ ] **Step 3: Run** `go test -count=1 ./internal/cve/` → FAIL (undefined).
- [ ] **Step 4: Implement.** SemVer-Vergleich nur auf `major.minor.patch` (eigener kleiner Vergleich, keine neue Abhängigkeit). `Introduced == "0"` oder leer = ab Anfang.
- [ ] **Step 5: Run** → PASS; `go vet ./internal/cve/`.
- [ ] **Step 6: Commit** `feat(cve): Listenformat und Abgleich der Kern-Versionen`.

### Task 3: `pushproto`: Hinweise (Arten, Stufen, Tag, Kurztext, Schwelle)

**Files:**
- Create: `internal/pushproto/notice.go`
- Modify: `internal/pushproto/pushproto.go` (`StatusReport` Z. 225, `Subscription` Z. 240, Push-Status-Konstanten)
- Test: `internal/pushproto/notice_test.go`

**Interfaces:**
- Consumes: `cve.Severity` (Task 2) nur als Stufen-Namen
- Produces:
  - `type Notice struct{ Tag string `json:"tag"`; Level string `json:"level"`; D string `json:"d"`; Withdrawn bool `json:"withdrawn,omitempty"` }`
  - `StatusReport.Notices map[string][]Notice `json:"notices,omitempty"`` (fehlende Art = keine Aussage, leere Liste = nichts offen; JSON `[]` muss als leere, nicht-nil Liste ankommen)
  - `Subscription.NoticeMin map[string]string `json:"notice_min,omitempty"``
  - `NoticeKinds = map[string][]string{"cve": {"low","medium","high","critical"}}`; `func LevelRank(kind, level string) int` (0 = unbekannt); `func ValidNoticeMin(m map[string]string) bool`
  - Konstanten `PushNoticeNew = "notice_new"`, `PushNoticeResolved = "notice_resolved"`; `MaxNoticeBlob = 256`; `MaxNoticesPerKind = 64`
  - `func NoticeTag(detailKey [32]byte, kind, key string) string`
  - `func SealNotice(detailKey [32]byte, clusterID, kind string, plain []byte) (string, error)` / `func OpenNotice(detailKey [32]byte, clusterID, kind, blob string) ([]byte, error)` – Fehler, wenn das Ergebnis > `MaxNoticeBlob`
  - `type CVEDetails struct{ ID, Component, Severity, Current, Fixed string }` (JSON `id`,`c`,`s`,`v`,`f`; `Current`/`Fixed` als kommagetrennte Kurzform, z. B. `"1.31.2×3"`); `func SealCVE(detailKey, clusterID string, d CVEDetails) (string, error)` kürzt `Current`/`Fixed`, bis der Blob passt
  - Testvektor (fester Schlüssel, Cluster, Nonce) als exportierte Testkonstante für iOS/Android

- [ ] **Step 1: Failing tests:** `TestNoticeTagStableAndKeyed` (gleich bei gleichem Key/Art/Schlüssel, 32 Hex; andere Art oder Key → anders); `TestSealOpenNoticeRoundTrip`; `TestOpenNoticeWrongKindOrCluster` (AAD); `TestSealCVEFitsLimit` (50 Versionen → ≤ 256); `TestStatusReportNoticesAbsentVsEmpty` (ohne `notices` → nil; `{"notices":{"cve":[]}}` → Art vorhanden, leer); `TestValidNoticeMin` (unbekannte Art/Stufe → false); `TestLevelRank`.
- [ ] **Step 2: Run** `go test -count=1 ./internal/pushproto/` → FAIL.
- [ ] **Step 3: Implement.** AES-GCM wie `sealWithNonce`, AAD `clusterID + "/" + kind`, damit ein Hinweis-Blob nie als Details-Blob aufgeht.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(pushproto): Hinweise mit Tags, Stufen und verschlüsseltem Kurztext`.

### Task 4: Relay: CVE-Liste laden, speichern, ausliefern

**Files:**
- Create: `internal/relay/cvefeed/feed.go` (Laden + Umwandeln), `internal/relay/cvefeed/osv.go` (Adapter laut Task 1), `internal/relay/cvefeed/handler.go`
- Modify: `internal/relay/store/store.go` (Tabelle `cve_list`), `internal/relay/cli/cli.go` (Flags, Start), `internal/relay/pushapi/handler.go` (Route einhängen) oder `internal/relay/server` (wo die übrigen Routen gebaut werden)
- Test: `internal/relay/cvefeed/feed_test.go`, `internal/relay/cvefeed/handler_test.go`, `internal/relay/store/store_test.go`

**Interfaces:**
- Consumes: `cve.List`, `cve.Entry`, `cve.FromCVSS` (Task 2); Testdaten aus Task 1
- Produces:
  - `type Source interface{ Fetch(ctx context.Context) ([]cve.Entry, error) }`; `func NewOSV(client *http.Client, baseURL string) Source`
  - `type Feed struct{…}`; `func New(src Source, st ListStore, now func() time.Time, log *slog.Logger) *Feed`; `func (f *Feed) Run(ctx context.Context, every time.Duration)`; `func (f *Feed) Current() (body []byte, etag string, ok bool)`
  - `type ListStore interface{ SaveCVEList(ctx, body []byte, etag string, at time.Time) error; LoadCVEList(ctx) (body []byte, etag string, at time.Time, err error) }` (in `store.Store` umgesetzt, Tabelle `cve_list(id INTEGER PRIMARY KEY CHECK(id=1), body BLOB, etag TEXT, fetched_at INTEGER)`)
  - Route `GET /v1/cve/kubernetes`: 200 mit `application/json` + `ETag` + `Cache-Control: public, max-age=3600`; `If-None-Match` passend → 304; noch keine Liste → 503 `problem+json` Code `cve_list_unavailable`
  - Flags: `--cve-every` (env `RELAY_CVE_EVERY`, Default `6h`, `0` = aus, dann Route 404), `--cve-osv-url` (env `RELAY_CVE_OSV_URL`, Default `https://api.osv.dev`)

- [ ] **Step 1: Failing tests:** `TestFeedBuildsListFromOSV` (Testdaten → Einträge mit Severity, Component, Ranges, Withdrawn); `TestFeedKeepsLastGoodOnError` (2. Abruf Fehler → `Current` liefert alte Liste, alter `Generated`); `TestFeedRejectsEmptyResult` (Quelle liefert 0 Einträge → alte Liste bleibt); `TestFeedLoadsFromStoreOnStart`; `TestHandlerETag304`; `TestHandler503BeforeFirstList`; Store: `TestCVEListSaveLoad`.
- [ ] **Step 2: Run** `go test -count=1 ./internal/relay/...` → FAIL.
- [ ] **Step 3: Implement.** ETag = erste 16 Byte SHA-256 des Bodys hex. Antwortgröße der Quelle begrenzen (`io.LimitReader`, 16 MiB). Rate-Limit wie die übrigen öffentlichen Routen.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5:** `docs/relay-openapi.yaml` und `docs/relay.md` um Route und Flags ergänzen.
- [ ] **Step 6: Commit** `feat(relay): CVE-Liste laden und unter /v1/cve/kubernetes ausliefern`.

### Task 5: Relay-Store: Hinweise, Gerätevermerke, Schwelle

**Files:**
- Modify: `internal/relay/store/store.go` (Schema, `migrate`, `Subscription`-Struct, `ListSubscriptions`, Upsert der Anmeldung)
- Test: `internal/relay/store/store_test.go`

**Interfaces:**
- Produces:
  - Tabelle `notice(cluster_id TEXT, kind TEXT, tag TEXT, level TEXT, blob TEXT, PRIMARY KEY(cluster_id, kind, tag))`
  - Tabelle `notice_notified(cluster_id TEXT, device_id TEXT, kind TEXT, tag TEXT, level TEXT, blob TEXT, PRIMARY KEY(cluster_id, device_id, kind, tag))`
  - Spalten `subscription.notice_min TEXT NOT NULL DEFAULT ''` (JSON), `subscription.last_notice_push_at INTEGER NOT NULL DEFAULT 0`
  - `store.Subscription` Felder `NoticeMin map[string]string`, `LastNoticePushAt time.Time`
  - `type Notice struct{ Kind, Tag, Level, Blob string }`
  - `Notices(ctx, clusterID, kind)`, `ReplaceNotices(ctx, clusterID, kind string, add []Notice, remove []string)`, `NoticesNotified(ctx, clusterID, deviceID, kind)`, `MarkNoticesNotified(ctx, clusterID, deviceID, kind string, add []Notice, remove []string, at time.Time)` (setzt `last_notice_push_at`), `ForgetNotice(ctx, clusterID, kind, tag)`
  - Löschen von Cluster/Anmeldung löscht zugehörige Zeilen.

- [ ] **Step 1: Failing tests:** `TestNoticesReplace`, `TestNoticesNotifiedMark`, `TestForgetNotice`, `TestNoticeKindsSeparate`, `TestMigrateAddsNoticeColumns`, `TestSubscriptionNoticeMinRoundTrip`, `TestDeleteClusterRemovesNoticeRows`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(relay): Speicher für Hinweise und Gerätevermerke`.

### Task 6: Relay-API: `notices` im Statusbericht, `notice_min` in der Anmeldung

**Files:**
- Modify: `internal/relay/pushapi/handler.go` (`validReport`, `status`, `subscribe`)
- Test: `internal/relay/pushapi/handler_test.go`

**Interfaces:**
- Consumes: Task 3
- Produces: `h.Notifier.ReportNotices(cluster, rep.Replica, rep.Notices)` nach `Report(...)`, nur wenn `rep.Notices != nil`.

- [ ] **Step 1: Failing tests:** `TestStatusAcceptsNotices`; `TestStatusRejectsBadNotices` (unbekannte Art, Tag nicht 32 Hex, Stufe unbekannt, Blob > 256 oder kein Base64, > 64 je Art, doppelter Tag, `notices` bei `bye` → 400); `TestStatusWithoutNoticesDoesNotCallReportNotices`; `TestSubscribeStoresNoticeMin`; `TestSubscribeRejectsBadNoticeMin`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** Logs nennen nie Tag oder Blob. **Step 4: Run** → PASS.
- [ ] **Step 5:** `docs/relay-openapi.yaml` ergänzen. **Commit** `feat(relay): Hinweise im Statusbericht und Schwelle in der Anmeldung`.

### Task 7: Relay-Notifier: Hinweis-Auswertung und Mitteilungen

**Files:**
- Create: `internal/relay/notify/notice.go`
- Modify: `internal/relay/notify/notify.go` (Struct `cluster`: `notices map[kind]map[replica]noticeReplica`; `Tick` ruft `evaluateNotices`; `SubscriptionStore` erweitern)
- Test: `internal/relay/notify/notice_test.go`

**Interfaces:**
- Consumes: Store (Task 5), `pushproto` (Task 3), `deliver.Message.Kind/Count/Level` (in diesem Task anlegen, Task 8 nutzt sie)
- Produces: `func (n *Notifier) ReportNotices(clusterID, replicaID string, rep map[string][]pushproto.Notice)`

Ablauf **je Art** und Cluster (in `evaluateNotices`, unter `evalMu`):
1. Offene Menge = Vereinigung der Funde aller Replikas, die diese Art in `ReplicaWindow` gemeldet haben (je Tag höchste Stufe, Blob der neuesten Meldung). Keine solche Replika → nichts tun.
2. `withdrawn` → `ForgetNotice`, still.
3. Vergleich mit `Notices`: `add` = neu oder andere Stufe, `remove` = gespeichert, nicht offen. Vor `startQuiet` bleibt `remove` leer. `ReplaceNotices`.
4. Je Anmeldung mit Schwelle für diese Art: `due_new` = offene mit `LevelRank ≥ Schwelle`, die nicht vermerkt sind oder mit Stufe unter der Schwelle vermerkt waren (Aufstieg über die Schwelle meldet neu; Aufstieg oberhalb der Schwelle meldet ebenfalls neu – bei `cert` ist das die Stufen-Mitteilung; bei `cve` still neu vermerken, siehe CVE-Entwurf „Neubewertung still“); `due_resolved` = Vermerke, die nicht mehr offen sind. Sperrzeit: `LastNoticePushAt + Cooldown` (gilt für alle Arten zusammen, getrennt von Rot/Gelb/Grün).
5. Je Gerät und Tick höchstens eine Nachricht; `due_new` vor `due_resolved`. Einzeln mit Blob, wenn genau 1 Fund und das Gerät für diese Art schon Vermerke hat; sonst Sammelnachricht (`Count`, `Level` = höchste, ohne Blob) bei erstem Vermerk oder mehr als 3; 2–3 einzeln über die Ticks. Danach `MarkNoticesNotified`.
6. Massenschutz und `Blind` gelten nicht.

Steuerung je Art (`noticeRules`): `cve` → Aufstieg oberhalb der Schwelle still; `cert` (später) → jede Stufe meldet. Für diesen Plan nur `cve` eintragen.

- [ ] **Step 1: Failing tests** (Fake-Zustellung, Testuhr): `TestNoticeFirstReportOneSummary`, `TestNoticeNewSingle`, `TestNoticeBelowThresholdSilent`, `TestNoticeNoMinNoPush`, `TestNoticeReplicasUnion`, `TestNoticeRestartOnlyAdds`, `TestNoticeResolvedOnlyToNotified`, `TestNoticeWithdrawnSilent`, `TestNoticeRaisedCrossesThreshold`, `TestCVERescoreAboveThresholdSilent`, `TestNoticeCooldownSeparateFromStatus`, `TestNoticeMoreThanThreeSummary`, `TestNoticeKindsIndependent` (zweite Art per Test-Regel registriert, Fund dort ändert nichts an `cve`).
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** Keine Store-Aufrufe unter `n.mu`. **Step 4: Run** → PASS inkl. bestehender Tests.
- [ ] **Step 5: Commit** `feat(relay): Hinweis-Mitteilungen mit eigener Sperrzeit`.

### Task 8: Zustellung: Nachrichtenfelder, Collapse-ID, Payload

**Files:**
- Modify: `internal/relay/deliver/deliver.go` (`Message`), `internal/relay/apns/apns.go`, `internal/relay/fcm/fcm.go`
- Test: `internal/relay/apns/apns_test.go`, `internal/relay/fcm/fcm_test.go`

**Interfaces:**
- Produces: `deliver.Message` + `Kind string`, `Count int`, `Level string`; Payload-Schlüssel `k`, `n`, `lvl` (nur bei Hinweisen), `d` wie bisher; APNs `loc-key` `push.notice`; Collapse-ID / FCM-`collapse_key` und Tag = `ClusterID + "-" + Kind` bei Hinweisen, sonst unverändert.

- [ ] **Step 1: Failing tests:** `TestPayloadNotice`, `TestSendNoticeCollapseID` (`<cid>-cve`), `TestSendStatusCollapseUnchanged`, FCM `TestSendNoticeData`, `TestSendNoticeCollapseKey`.
- [ ] **Step 2–4:** FAIL → implementieren → PASS.
- [ ] **Step 5: Commit** `feat(relay): Hinweis-Mitteilungen getrennt von Statusmitteilungen zustellen`.

### Task 9: Agent: Versionen, Liste holen, Funde im Puls

**Files:**
- Create: `internal/agent/cve.go`
- Modify: `internal/pulse/pulse.go` (`Pulse`: `KubeletVersions map[string]int`; in `CollectWith` aus der vorhandenen Node-Liste Z. ~333 füllen), `internal/agent/agent.go` (`setupPush` Z. 406: Tracker anlegen; `collect` Z. 501: Server-Version holen, `p.CVE` setzen vor `store.Set`)
- Test: `internal/agent/cve_test.go`, `internal/pulse/pulse_test.go`

**Interfaces:**
- Consumes: `cve.List`, `cve.Versions`, `cve.Match`, `cve.Finding` (Task 2)
- Produces:
  - `pulse.CVEState` (int): `CVENoPush=1`, `CVEPending=2`, `CVEOK=3`
  - `pulse.CVECheck struct{ State CVEState; ListTime time.Time; Findings []cve.Finding }`; Feld `Pulse.CVE CVECheck`
  - `type cveTracker struct{…}`; `func newCVETracker(url string, client *http.Client, now func() time.Time, log *slog.Logger) *cveTracker`; `func (t *cveTracker) Run(ctx context.Context, every time.Duration)`; `func (t *cveTracker) Check(v cve.Versions) pulse.CVECheck`
  - URL = `RelayURL + "/v1/cve/kubernetes"`, Client = `a.relayClient`, `If-None-Match`, Antwort max. 8 MiB

- [ ] **Step 1: Failing tests:** `TestCollectFillsKubeletVersions` (fake clientset, 3 Nodes, 2 Versionen); `TestTrackerNoPush` (Agent ohne Push → `State=CVENoPush`, kein HTTP); `TestTrackerPendingUntilFirstList`; `TestTrackerMatchesAfterLoad` (httptest-Relay mit Liste → `CVEOK`, Funde); `TestTracker304KeepsList`; `TestTrackerErrorKeepsLastList` (zweiter Abruf 500 → alte Funde, alte `ListTime`); `TestCollectQueriesServerVersion` (fake Discovery `v1.31.2` → API-Server im Abgleich).
- [ ] **Step 2–4:** FAIL → implementieren → PASS (`go test -count=1 ./...`).
- [ ] **Step 5: Commit** `feat(agent): Kubernetes-Versionen mit der CVE-Liste abgleichen`.

### Task 10: Agent → Relay: Hinweise im Statusbericht

**Files:**
- Create: `internal/push/notices.go`
- Modify: `internal/push/reporter.go` (`Run`: neu senden auch bei geänderter Tag-/Stufen-Menge; `send`: `rep.Notices` füllen)
- Test: `internal/push/reporter_test.go`, `internal/push/notices_test.go`

**Interfaces:**
- Consumes: `pulse.CVECheck` (Task 9), Task 3
- Produces: `type NoticeSource func(p pulse.Pulse, keys pushproto.Keys, clusterID string) (kind string, list []pushproto.Notice, ok bool, err error)`; Reporter bekommt eine Liste davon (CVE jetzt, `cert`/`node` später). `ok=false` → Art fehlt im Bericht. `cveNotices` – `ok=false` wenn `State != CVEOK`; höchstens `MaxNoticesPerKind`, höchste Stufe zuerst.

- [ ] **Step 1: Failing tests:** `TestReportIncludesCVEWhenOK`; `TestReportOmitsCVEWhenPending` (Art fehlt); `TestReportCVEEmptyWhenNoneOpen` (`"notices":{"cve":[]}`); `TestReporterResendsOnTagChange`; `TestReportNoticesOnGreen`; `TestSignOffWithoutNotices`.
- [ ] **Step 2–4:** FAIL → implementieren → PASS.
- [ ] **Step 5: Commit** `feat(agent): Hinweise an den Relay melden`.

### Task 11: Protokoll Agent → App

**Files:**
- Modify: `proto/kubepulse/v1/pulse.proto` (nach Feld 23), `internal/server/server.go` (Abbildung ~Z. 256), generierter Code (`make proto`, `make ios-proto`, Android-Build generiert selbst)
- Test: `internal/server/server_test.go`

**Interfaces:**
- Produces (Proto):
  ```proto
  // Known CVEs of the Kubernetes core. Unset from agents older than this field.
  CveCheck cve = 24;

  message CveCheck {
    CveState state = 1;
    google.protobuf.Timestamp list_time = 2;
    repeated Vulnerability vulnerabilities = 3;
  }
  enum CveState { CVE_STATE_UNSPECIFIED = 0; CVE_STATE_NO_PUSH = 1; CVE_STATE_PENDING = 2; CVE_STATE_OK = 3; }
  enum Severity { SEVERITY_UNSPECIFIED = 0; SEVERITY_LOW = 1; SEVERITY_MEDIUM = 2; SEVERITY_HIGH = 3; SEVERITY_CRITICAL = 4; }
  message Vulnerability {
    string id = 1; string component = 2; Severity severity = 3;
    repeated VersionCount current = 4; repeated string fixed_versions = 5;
    string url = 6; bool managed = 7;
  }
  message VersionCount { string version = 1; int32 nodes = 2; }
  ```
- **Abweichung vom Entwurf:** `ProtocolLevel` bleibt 1. Die Felder sind additiv (wie `resources`, Feld 22), `make proto-compat` bleibt grün. „Agent zu alt“ erkennt die App an `cve` unset bzw. `CVE_STATE_UNSPECIFIED`.

- [ ] **Step 1: Failing test:** `TestPulseMapsCVE` (alle Felder, Withdrawn-Funde werden **nicht** an die App gegeben, `nodes=0` für API-Server).
- [ ] **Step 2–4:** FAIL → Proto + Abbildung → PASS; `make proto-compat REF=origin/main` grün.
- [ ] **Step 5:** `docs/architecture.md` (Datenfluss CVE) ergänzen. **Commit** `feat(proto): CVE-Funde im Puls`.

### Task 12: iOS

**Files:**
- Modify (Kit): `apps/ios/KubePulseKit/Sources/KubePulseKit/PushPayload.swift` (`PushStatus` + `noticeNew`/`noticeResolved`, `PushNotice` + `kind`, `count`, `level`), `PushRewrite.swift` (Texte), `RelayClient.swift` (Anmeldung mit `notice_min`), `ClusterConfig.swift` (Schwelle je Cluster speichern, Voreinstellung `high`), generierter Proto-Code
- Create (Kit): `apps/ios/KubePulseKit/Sources/KubePulseKit/Notices.swift` (`NoticeCipher.open` mit AAD `cid/kind`, `CVEDetails`), `CVE.swift` (Modell `Vulnerability`, `CVEThreshold`)
- Modify (App): `Views/ClusterDetailView.swift` (Abschnitt „Sicherheitslücken“), `Views/OverviewView.swift` (Schild + Anzahl), `Views/PushSection.swift` (Auswahl Schwelle), `PushCoordinator.swift`, `Support/DemoScenario.swift` (ein Beispiel-Fund), `Localizable.xcstrings` (DE/EN), `NotificationService/NotificationService.swift`
- Test: `apps/ios/KubePulseTests/…` (bestehende Dateien erweitern, neue `CVETests.swift`)

**Interfaces:**
- Consumes: Wire-Format aus Task 3 (`cid`, `st`, `k`, `d`, `n`, `lvl`; Blob-JSON `id`,`c`,`s`,`v`,`f`; AAD `clusterID + "/" + kind`), Proto aus Task 11
- Produces: `public enum CVEThreshold: String { case off = "", medium, high, critical }`; `public enum NoticeCipher { static func open(key: Data, clusterID: String, kind: String, blob: String) throws -> Data }`

Texte (DE; EN entsprechend):
- neu, einzeln mit Details: „Cluster {name}: {id} ({stufe}) in {komponente} {version}, behoben in {fix}“
- neu, ohne Details/Sammlung: „Cluster {name}: {n} neue Sicherheitslücke(n), höchste: {stufe}“
- behoben: „Cluster {name}: {id} behoben“ / „{n} Sicherheitslücken behoben“
- Detail ohne Liste: „CVE-Prüfung braucht eingerichtete Mitteilungen“; Agent zu alt: „Agent kennt die CVE-Prüfung noch nicht, bitte aktualisieren“; veraltet (> 24 h): Stand in Gelb; Managed: „Managed-Cluster: Bulletin des Anbieters prüfen“

- [ ] **Step 1: Failing tests:** `NoticeCipherTests` (Round-Trip gegen einen in Go erzeugten Testvektor aus Task 3 – Vektor als Konstante in beiden Testsuiten); `PushNoticeCVETests` (`st=notice_new`, `k=cve`, `n=4`, `lvl=critical` → Sammeltext); `PushRewriteCVETests` (einzeln/Sammlung/behoben, DE+EN); `ClusterConfig` Voreinstellung `high`; `RelayClient` sendet `notice_min` `{"cve":"high"}`; Detail-Zustände (no push / alt / veraltet / ok) als Modelltest.
- [ ] **Step 2:** `make -C apps/ios test` → FAIL.
- [ ] **Step 3:** Implementieren. Link öffnen über die bestehende sichere URL-Öffnung (nur `https`).
- [ ] **Step 4:** `make -C apps/ios test` → PASS; Simulator-Screenshot von Detail, Kachel und Schwelle im Demo-Modus.
- [ ] **Step 5: Commit** `feat(ios): Sicherheitslücken im Cluster-Detail und als Mitteilung`.

### Task 13: Android

**Files:**
- Modify (core): `core/push/PushNotice.kt` (`PushStatus.NOTICE_NEW/NOTICE_RESOLVED`, `kind`, `count`, `level`), `core/push/PushText.kt`, `core/push/PushSwitches.kt` (`cveMin: CveThreshold = CveThreshold.HIGH` in `DEFAULT_NEW`), `core/push/RelayClient.kt` (`notice_min`), `core/PulseModel.kt` (Modell `Vulnerability`, `CveCheck`), `core/demo/DemoScenario.kt`
- Create (core): `core/push/NoticeCipher.kt`
- Modify (app): `agent/PulseMapper.kt`, `ui/DetailScreen.kt`, `ui/OverviewScreen.kt`, `ui/ClusterSettingsScreen.kt` (Schwelle), `ui/Texts.kt`, `push/KpMessagingService.kt` (eigener Notification-Tag `<cid>-<kind>`)
- Test: `apps/android/core/src/test/...` (bestehende Tests erweitern, `NoticeCipherTest.kt`)

**Interfaces:**
- Consumes: wie Task 12
- Produces: `enum class CveThreshold(val wire: String) { OFF(""), MEDIUM("medium"), HIGH("high"), CRITICAL("critical") }`; `object NoticeCipher { fun open(key: ByteArray, clusterId: String, kind: String, blob: String): ByteArray }`

Texte identisch zu Task 12.

- [ ] **Step 1: Failing tests:** wie Task 12, gleicher Testvektor; zusätzlich `PushSwitches.DEFAULT_NEW.cveMin == HIGH`; Benachrichtigungs-Tag für Hinweise ≠ Status-Tag.
- [ ] **Step 2:** `cd apps/android && ./gradlew test` → FAIL.
- [ ] **Step 3:** Implementieren.
- [ ] **Step 4:** `./gradlew test lint` → PASS; Emulator-Screenshot im Demo-Modus.
- [ ] **Step 5: Commit** `feat(android): Sicherheitslücken im Cluster-Detail und als Mitteilung`.

### Task 14: Ende-zu-Ende im docker-lab, Doku, PR

**Files:**
- Create: `test/e2e/cve_test.go` (oder im bestehenden E2E-Muster unter `test/`)
- Modify: `README.md` (Funktionsliste), `docs/app-ios.md`, `docs/app-android.md`, `docs/relay.md`

- [ ] **Step 1:** E2E-Test: Relay mit Fake-Quelle (eine Entry, die die Talos-Version des docker-lab trifft) + Agent gegen `--context admin@docker-lab` → Puls enthält den Fund, Relay hat einen Tag, Fake-Sender erhielt `notice_new` mit `k=cve`. Danach Entry entfernen → `notice_resolved`. docker-lab nur für den Test starten und danach stoppen.
- [ ] **Step 2:** `go test -count=1 ./...`, `make proto-compat REF=origin/main`, iOS- und Android-Tests, Linter – alle grün mit `set -o pipefail`.
- [ ] **Step 3:** `code-reviewer` über den ganzen Branch, danach `sicherheits-review` (neuer öffentlicher Endpunkt, Kryptografie, Push). Befunde beheben.
- [ ] **Step 4:** PR per `gh pr create` mit Beschreibung, Testergebnissen und Review-Ergebnis; nach grüner CI squash-mergen. **Kein Tag, kein Release, kein Upload.**
