# Ablaufende Kern-Zertifikate – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Der Agent kennt das Ablaufdatum aller ohne Secrets sichtbaren Kern-Zertifikate, die Apps zeigen sie im Cluster-Detail, und über den gemeinsamen Hinweis-Weg (Art `cert`) kommen Mitteilungen bei 30/7/1 Tag, „abgelaufen“ und „erneuert“.

**Architecture:** Neues Paket `internal/certs` (Modell, Stufen, PEM, Zusammenführen nach Fingerabdruck, Fundort-Gedächtnis) mit Quellen (CA der Verbindung, API-Server per Handshake je EndpointSlice-Adresse, ConfigMap `extension-apiserver-authentication`, Webhook- und APIService-`caBundle`, Kubelet-Handshake). Ein `certTracker` im Agenten prüft alle 6 h (Kubelets neuer Nodes beim nächsten Puls) und hängt das Ergebnis an den Puls (`Pulse.Certs`). Der Reporter meldet ab `d30` als Hinweis-Art `cert`; der Relay kennt die Art schon fast (Regel `pushEveryRise`). Proto `CertCheck certs = 25`; Apps zeigen Abschnitt, Kachel-Symbol, Schwelle je Cluster.

**Tech Stack:** Go (crypto/x509, crypto/tls, client-go fake), Helm, protobuf, Swift/SwiftUI, Kotlin/Compose.

**Spec:** `docs/superpowers/specs/2026-12-18-certificates-design.md` (und `2026-12-18-notices-design.md` für den Hinweis-Weg)

## Global Constraints

- Agent bleibt rein lesend, **nie Secrets**. Neue Rechte genau: Role in `default`: `list` auf `endpointslices` (`discovery.k8s.io`); Role in `kube-system`: `get` auf `configmaps` mit `resourceNames: ["extension-apiserver-authentication"]`; ClusterRole: `list` auf `validatingwebhookconfigurations`, `mutatingwebhookconfigurations` (`admissionregistration.k8s.io`) und `apiservices` (`apiregistration.k8s.io`).
- Kubelet: nur TLS-Handshake ohne Client-Zertifikat, Zertifikat lesen, sofort schließen; **keine HTTP-Anfrage**; Prüfung gegen leere CA-Liste, Zertifikate aus dem Prüffehler (seit dem CodeQL-Fix kein `InsecureSkipVerify` mehr); Zeitlimit 5 s, höchstens 10 gleichzeitig.
- Chart-Upgrade bricht nichts: `nodeCIDRs` leer → **kein Render-Fehler**, keine Kubelet-Egress-Regel, Agent bekommt `KUBE_PULSE_KUBELET_CERTS=no-egress`.
- Ampel bleibt unberührt.
- Stufen (Wire-Werte, aufsteigend): `d30`, `d7`, `d1`, `expired`. Restlaufzeit `r`: `r <= 0` → `expired`; `r <= 24h` → `d1`; `r <= 7·24h` → `d7`; `r <= 30·24h` → `d30`; sonst ok (nicht gemeldet).
- Fundort-Arten (Wire-Werte, in dieser Reihenfolge als Rang für den Hauptfundort): `cluster-ca`, `apiserver`, `client-ca`, `front-proxy-ca`, `webhook-ca`, `apiservice-ca`, `kubelet`.
- Hinweis-Tag: `pushproto.NoticeTag(detailKey, "cert", <SHA-256 des DER, hex>)`.
- Takt: alle 6 h (±10 % Streuung); Kubelets neuer Nodes beim nächsten Puls. Fundort nicht erreichbar → letzter Stand bis 24 h, dann still weg. Fundort entfernt → einmal `withdrawn`. Nach Agent-Start bis zur ersten vollständigen Prüfung: `notices.cert` fehlt (keine Aussage).
- Höchstens 50 Einträge im Puls (kürzeste Restlaufzeit zuerst), Gesamtzahl separat; Hinweise höchstens 64 je Bericht (nur ganze Stufen kürzen, wie bei CVE).
- App-Schwelle je Cluster: `off` / `d30` (alle Stufen) / `d7`; Standard `d30` für neue **und** bestehende Cluster (einmalige stille Umstellung wie bei CVE). iOS und Android gleich, Texte DE/EN wortgleich.
- Proto additiv, Feld 25 in `Pulse`; `ProtocolLevel` bleibt 1. Kein Release, kein Tag, kein Upload. Go-Tests `-count=1`.

## Review Focus

1. **Älterer Relay (nur `cve`):** `notice_min {"cve":…,"cert":…}` wird abgelehnt → Apps müssen ohne `cert` erneut versuchen, `cve` darf dabei nicht verloren gehen; Picker für Zertifikate gesperrt mit Hinweis (Tasks 7, 8).
2. **Kubelet nicht erreichbar / NetworkPolicy blockt:** kein Warten auf 10×5 s je Runde bei `no-egress`; bei Timeouts `PARTIAL` + alter Stand bis 24 h, nie „erneuert“ (Task 3, 4).
3. **Kaputte oder riesige `caBundle`s / Nicht-Zertifikat-PEM-Blöcke:** überspringen, nie abstürzen, Größe begrenzen (64 KiB je Bundle, 20 Zertifikate je Bundle) (Task 2).
4. **Zertifikat am selben Fundort erneuert, altes noch an anderem Fundort:** Fingerabdruck bleibt mit den verbleibenden Fundorten, kein „erneuert“, solange er irgendwo noch gelesen wird (Task 2).
5. **Fremd-Texte (CN, Webhook-Namen) in Push-Blob und Apps:** säubern, kürzen; Blob passt immer in 256 Base64-Zeichen (Task 1, 6).

---

### Task 1: Hinweis-Art `cert` im Protokoll und im Relay; Quellen mit eigenem Fingerabdruck

**Files:**
- Modify: `internal/pushproto/notice.go` (+ Test), `testdata/push/vectors.json` (Vektor `notice_cert`), Vektor-Generator-Test
- Modify: `internal/relay/notify/notice.go` (`noticeRules["cert"] = {pushEveryRise: true}`), `docs/relay-openapi.yaml` (Art `cert` und ihre Stufen bei `notices` und `notice_min`), Relay-Tests
- Modify: `internal/push/notices.go`, `internal/push/reporter.go` (Quelle als Struct)

**Interfaces:**
- Produces:
  - `pushproto.NoticeKinds["cert"] = []string{"d30","d7","d1","expired"}`
  - `type CertDetails struct { Kind string \`json:"k"\`; Name string \`json:"n"\`; CN string \`json:"cn"\`; NotAfter string \`json:"na"\` }` (`NotAfter` als `2006-01-02`)
  - `func SealCert(detailKey [32]byte, clusterID string, d CertDetails) (string, error)` – kürzt bei Bedarf erst `CN`, dann `Name` (je um Runen), bis der Blob ≤ `MaxNoticeBlob`; Fehler erst, wenn beide leer nicht passen.
  - Vektor `notice_cert`: gleiche `cluster_id`/Schlüssel wie `notice`, `kind "cert"`, `key` = `"5f2b…"` (64 Hex-Zeichen, im Test festgelegt), Klartext `{"k":"kubelet","n":"node-3","cn":"node-3","na":"2027-01-04"}`, Nonce `d0d1d2d3d4d5d6d7d8d9dadb`.
  - `type NoticeSource struct { Kind string; Build func(p pulse.Pulse, keys pushproto.Keys, clusterID string) (list []pushproto.Notice, ok bool, err error); Fingerprint func(p pulse.Pulse, keys pushproto.Keys) (fp string, ok bool) }` – `Reporter.fingerprint` iteriert alle Quellen (sortiert nach `Kind`), `"<kind>=" + fp + ";"` je Quelle mit `ok`. Die CVE-Quelle wird auf dieses Struct umgestellt (Verhalten unverändert).

- [ ] **Step 1: Failing tests:** `TestNoticeKindsCert` (`LevelRank("cert","d7") == 2`, `ValidNoticeMin({"cve":"high","cert":"d30"})`), `TestSealCertVector` (Vektor reproduzierbar), `TestSealCertFitsLongNames` (CN und Name je 300 Zeichen → Blob ≤ 256), Relay: `TestNoticeCertEveryRiseNotifies` (Gerät mit Schwelle `d30`: `d30` → Mitteilung, später `d7` → **genau eine** weitere; Gerät mit Schwelle `d7`: erst bei `d7` eine), `TestFingerprintCoversAllSources` (zwei Quellen; Änderung nur in der zweiten ändert den Fingerabdruck), bestehende CVE-Reporter-Tests bleiben grün.
- [ ] **Step 2:** `go test -count=1 ./internal/pushproto/ ./internal/relay/... ./internal/push/` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `go vet ./...`, `go test -count=1 ./...` → PASS.
- [ ] **Step 5: Commit** `feat(relay): Hinweis-Art cert`

### Task 2: Paket `internal/certs` – Modell, Stufen, PEM, Zusammenführen, Gedächtnis

**Files:** Create `internal/certs/certs.go`, `internal/certs/memory.go`, Tests.

**Interfaces:**
- Produces:
  - `const (KindClusterCA="cluster-ca"; KindAPIServer="apiserver"; KindClientCA="client-ca"; KindFrontProxyCA="front-proxy-ca"; KindWebhookCA="webhook-ca"; KindAPIServiceCA="apiservice-ca"; KindKubelet="kubelet")`, `func KindRank(kind string) int`
  - `type Level string` mit `LevelOK=""`, `LevelD30="d30"`, `LevelD7="d7"`, `LevelD1="d1"`, `LevelExpired="expired"`; `func LevelAt(notAfter, now time.Time) Level`
  - `type Source struct { Kind, Name string }`
  - `type Cert struct { Sources []Source; Subject string; NotAfter time.Time; Fingerprint string; LastRead time.Time }` (Sources sortiert: `KindRank`, dann Name; `Subject` = CN, gesäubert, ≤ 64)
  - `func ParsePEM(data []byte) []*x509.Certificate` – nur `CERTIFICATE`-Blöcke, kaputte überspringen, höchstens 20, Eingabe > 64 KiB → nur die ersten 64 KiB
  - `type Reading struct { Source Source; Certs []*x509.Certificate; Err error }` (eine Lesung je Fundort; `Err != nil` = nicht erreichbar)
  - `type Memory struct{...}` (nebenläufig sicher), `func NewMemory() *Memory`
  - `func (m *Memory) Apply(readings []Reading, present map[Source]bool, now time.Time) (certs []Cert, withdrawn []string)` – `present` = Fundorte, die es im Cluster noch gibt (Node/Webhook/APIService existiert; feste Fundorte immer). Regeln: erfolgreiche Lesung ersetzt den Stand des Fundorts; Fehler hält den alten Stand bis 24 h ab `LastRead`; nicht mehr `present` → Stand weg, und seine Fingerabdrücke, die an keinem anderen Fundort mehr stehen, kommen **einmal** in `withdrawn`; danach nie wieder. Ergebnis zusammengeführt nach Fingerabdruck (alle Fundorte), sortiert nach `NotAfter`, dann Fingerabdruck.
  - `func (m *Memory) Complete() bool` – true nach dem ersten `Apply`, das alle Quellen enthielt (Agent setzt das über einen Parameter `full bool` in `Apply`; Signatur dann `Apply(readings, present, now, full)`).

- [ ] **Step 1: Failing tests:** `TestLevelAt` (31 d → ok, 30 d → d30, 7 d → d7, 1 d → d1, 0 → expired, −3 d → expired); `TestParsePEMSkipsJunk` (zwei Zertifikate + `PRIVATE KEY`-Block + Müll → 2); `TestParsePEMCaps` (25 Zertifikate → 20; 100 KiB → nur der Anfang); `TestMergeByFingerprint` (gleiches Zertifikat an `client-ca` und `webhook-ca/x` → ein Eintrag, Fundorte in Rang-Reihenfolge); `TestUnreachableKeepsFor24h` (Fehler bei +23 h → noch da, `LastRead` alt; +25 h → weg, **nicht** in `withdrawn`); `TestRemovedSourceWithdrawnOnce`; `TestRenewedAtSameSource` (neuer Fingerabdruck am Fundort → alter fehlt in `certs`, nicht in `withdrawn`); `TestOldCertStillElsewhere` (Fundort A erneuert, B hat das alte noch → altes bleibt mit Fundort B).
- [ ] **Step 2:** `go test -count=1 ./internal/certs/` → FAIL.
- [ ] **Step 3:** Umsetzen (Testzertifikate per `x509.CreateCertificate` im Test erzeugen).
- [ ] **Step 4:** `go test -count=1 -race ./internal/certs/` → PASS.
- [ ] **Step 5: Commit** `feat(agent): Zertifikate zusammenführen und Fundorte merken`

### Task 3: Quellen lesen

**Files:** Create `internal/certs/sources.go`, `internal/certs/sources_test.go`.

**Interfaces:**
- Consumes: Task 2.
- Produces:
  - `type KubeletMode string` – `KubeletOn="on"`, `KubeletNoEgress="no-egress"`, `KubeletOff="off"`
  - `type Reader struct { CS kubernetes.Interface; CAData []byte; ServerName string; APIPort string; Dial func(ctx context.Context, addr string, serverName string) ([]*x509.Certificate, error); Kubelets KubeletMode; Log *slog.Logger }`
  - `func (r *Reader) Read(ctx context.Context, nodes []corev1.Node, onlyNodes map[string]bool) (readings []Reading, present map[Source]bool, kubeletsUnreachable int)` – `onlyNodes != nil`: nur Kubelets dieser Nodes lesen (neue Nodes), sonst alles.
  - `func TLSDial(timeout time.Duration) func(ctx context.Context, addr, serverName string) ([]*x509.Certificate, error)` – `tls.Dialer` mit leerer `RootCAs`-Liste (Prüfung schlägt immer fehl), kein Client-Zertifikat, `ServerName`; die Zertifikate aus `tls.CertificateVerificationError.UnverifiedCertificates` kopieren; nichts schreiben. (Ursprünglich `InsecureSkipVerify` + `PeerCertificates`, ersetzt wegen CodeQL `go/disabled-certificate-check`.)

Regeln:
- `cluster-ca`: `ParsePEM(CAData)`, Name `"cluster-ca"`.
- `apiserver`: EndpointSlices in `default` mit Label `kubernetes.io/service-name=kubernetes`; jede bereite Adresse + Port `https` (sonst `APIPort`); Name = `ip:port`; nur das Blatt-Zertifikat (`PeerCertificates[0]`). Fehler beim Listen → eine Lesung `apiserver/*` mit Err (Stand bleibt).
- `client-ca`, `front-proxy-ca`: ConfigMap `kube-system/extension-apiserver-authentication`, Schlüssel `client-ca-file`, `requestheader-client-ca-file`; fehlender Schlüssel → Fundort nicht `present`.
- `webhook-ca`: je Webhook-Konfiguration und Webhook mit `caBundle`: Name `<config>/<webhook>`; `apiservice-ca`: je APIService mit `caBundle`, Name = APIService-Name.
- `kubelet`: nur bei `KubeletOn`; `InternalIP` + `status.daemonEndpoints.kubeletEndpoint.Port`; höchstens 10 gleichzeitig; Zeitlimit kommt vom Dialer (5 s); nicht erreichbar → Lesung mit Err und Zähler `kubeletsUnreachable`.
- 403/404 einer Quelle → übrige laufen weiter; einmal Warnung im Log je Quelle und Zustandswechsel.

- [ ] **Step 1: Failing tests** (fake clientset + Fake-Dialer, für `TLSDial` ein `httptest.NewTLSServer`, der zählt, dass keine HTTP-Anfrage kam): `TestReadAllSources`, `TestTwoAPIServersTwoEntries`, `TestConfigMapForbiddenOthersRun`, `TestCABundleTwoCerts`, `TestKubeletTimeoutCountsUnreachable`, `TestKubeletNoEgressNoDial` (Dialer darf nie gerufen werden), `TestKubeletConcurrencyMax10`, `TestTLSDialNoHTTPRequest`, `TestOnlyNewNodes`.
- [ ] **Step 2:** `go test -count=1 ./internal/certs/` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `go test -count=1 -race ./internal/certs/` → PASS.
- [ ] **Step 5: Commit** `feat(agent): Kern-Zertifikate ohne Secrets lesen`

### Task 4: Agent, Konfiguration und Chart

**Files:**
- Modify: `internal/pulse/pulse.go` (`Pulse.Certs CertCheck`), `internal/agent/agent.go` (+ `internal/agent/certs.go` für den `certTracker`), `internal/config/config.go` (`KUBE_PULSE_KUBELET_CERTS`, Standard `on`, ungültig → Startfehler), `internal/kube/client.go` (CA-Daten und Servername der Verbindung herausgeben)
- Modify: `deploy/helm/kube-pulse/values.yaml`, `templates/clusterrole.yaml`, neue `templates/role-certs.yaml` (Roles in `default` und `kube-system` + Bindings), `templates/networkpolicy.yaml`, `templates/deployment.yaml`, `deploy/examples/rbac.yaml`, `deploy/helm/chart_test.go`, Übersetzungen der Logs

**Interfaces:**
- Produces: `pulse.CertCheck{ CheckedTime time.Time; Certs []certs.Cert; Total int; Withdrawn []string; KubeletState KubeletState; KubeletsUnreachable int; Complete bool }` mit `KubeletState` `KubeletStateOff=1`, `KubeletStateNoAccess=2`, `KubeletStatePartial=3`, `KubeletStateOK=4` (Werte = Proto-Enum). `Withdrawn` wird nur im Puls direkt nach dem Apply gesetzt, der es erzeugt hat. Zeroer Wert = noch nie geprüft.
- Chart: `certificates.kubelet: true`; `networkPolicy.nodeCIDRs: []`, `networkPolicy.kubeletPort: 10250`; Env `KUBE_PULSE_KUBELET_CERTS` = `off` (Schalter aus) | `no-egress` (Schalter an, NetworkPolicy an, `nodeCIDRs` leer) | `on`. Egress-Regel zu `nodeCIDRs:kubeletPort` nur, wenn `nodeCIDRs` gesetzt und Schalter an.

- [ ] **Step 1: Failing tests:** Chart: RBAC exakt (ClusterRole + zwei Roles mit `resourceNames`), `certificates.kubelet=false` → `off`, keine Regel; NetworkPolicy an + `nodeCIDRs` leer → rendert, `no-egress`, keine Regel; `nodeCIDRs` gesetzt → Regel mit Port 10250, `on`; ohne NetworkPolicy → `on`. Config: ungültiger Wert → Fehler. Agent: erster Puls ohne fertige Prüfung → `Certs.Complete == false`; nach der Prüfung → Einträge; neuer Node → beim nächsten Puls nur sein Kubelet gelesen; Takt 6 h ± 10 %.
- [ ] **Step 2:** `go test -count=1 ./deploy/helm/ ./internal/config/ ./internal/agent/` → FAIL.
- [ ] **Step 3:** Umsetzen. Die Prüfung läuft in einer eigenen Goroutine, nie im Puls-Pfad; der Puls übernimmt den letzten Stand.
- [ ] **Step 4:** `go vet ./...`, `go test -count=1 ./...` → PASS.
- [ ] **Step 5: Commit** `feat(chart): Agent darf Kern-Zertifikate lesen`

### Task 5: Proto, Server, CLI

**Files:** `proto/kubepulse/v1/pulse.proto`, generierter Go- und Swift-Code, `internal/server/server.go`, `internal/cli/format.go`, `docs/architecture.md`, Tests.

**Interfaces:**
```proto
enum KubeletCertState {
  KUBELET_CERT_STATE_UNSPECIFIED = 0; // agent too old
  KUBELET_CERT_STATE_OFF = 1;
  KUBELET_CERT_STATE_NO_ACCESS = 2;
  KUBELET_CERT_STATE_PARTIAL = 3;
  KUBELET_CERT_STATE_OK = 4;
}
message CertSource { string kind = 1; string name = 2; }
message Certificate {
  repeated CertSource sources = 1; // first = main location
  string subject = 2;
  google.protobuf.Timestamp not_after = 3;
  string fingerprint = 4;          // SHA-256 of the DER, hex
  google.protobuf.Timestamp last_read = 5;
}
message CertCheck {
  google.protobuf.Timestamp checked_time = 1; // unset = not checked yet
  repeated Certificate certificates = 2;      // at most 50, shortest first
  KubeletCertState kubelet_state = 3;
  int32 kubelets_unreachable = 4;
  int32 certificates_total = 5;
}
// in Pulse:
CertCheck certs = 25;
```
Server: Texte säubern (Namen 253, Kind/Subject 64, Fingerabdruck nur 64 Hex), höchstens 10 Fundorte je Zertifikat, Zahlen klemmen; `certs` nur setzen, wenn geprüft. CLI: Zeile je Zertifikat ab `d30` („kubelet node-3 expires in 5 days“), Kubelet-Zustand.

- [ ] **Step 1: Failing tests:** Server-Mapping, Feldnummern in `TestProtoFieldNumbersStable` (`certs: 25`), CLI-Ausgabe.
- [ ] **Step 2:** `go test -count=1 ./internal/server/ ./internal/cli/` → FAIL.
- [ ] **Step 3:** Umsetzen, Code erzeugen.
- [ ] **Step 4:** `go test -count=1 ./...`, `make proto-compat REF=origin/main` → PASS.
- [ ] **Step 5: Commit** `feat(proto): Zertifikate im Puls`

### Task 6: Hinweise `cert` im Statusbericht

**Files:** `internal/push/notices.go` (neue Quelle `certNotices`), `internal/push/reporter.go` (Quelle eintragen), Tests.

Regeln: `ok=false`, solange `Certs.Complete == false`. Gemeldet werden alle Zertifikate mit `LevelAt(now) != ok` (Stufe aus `now` des Reporters, nicht aus der Prüfzeit) plus `Withdrawn` mit `Withdrawn: true`; Kurztext `CertDetails{Kind, Name, CN, NotAfter}` vom Hauptfundort; Tag aus dem Fingerabdruck. Mehr als 64 → ganze Stufen von unten weglassen; passt die höchste allein nicht → `ok=false`. Seal-Fehler → `ok=false` (einmal loggen). Fingerabdruck der Quelle: Tags + Stufen + withdrawn (ohne Blobs).

- [ ] **Step 1: Failing tests:** ohne fertige Prüfung keine Art `cert`; Zertifikat in 40 Tagen → nicht gemeldet; in 5 Tagen → `d7`; Stufenwechsel durch Zeitablauf ändert den Fingerabdruck (ein neuer Bericht); `withdrawn` genau in einem Bericht; 70 Hinweise → ganze Stufen gekürzt.
- [ ] **Step 2:** `go test -count=1 ./internal/push/` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `go test -count=1 ./...` → PASS.
- [ ] **Step 5: Commit** `feat(push): Zertifikats-Hinweise an den Relay`

### Task 7: iOS

**Files (Muster wie CVE aus #133):** KubePulseKit `Certs.swift` (neu), `Notices.swift`, `PushPayload.swift`, `PushRewrite.swift`, `RelayClient.swift` (`PushSwitches.certMin`, `notice_min` mit `cert`, Rückfall-Kette), Tests (Vektor `notice_cert`); App `Support/CertText.swift` (neu), `Views/ClusterDetailView.swift` (Abschnitt), Kachel-Symbol, `Views/PushSection.swift` (Picker), `PushCoordinator.swift`/`SleepCoordinator.swift` (stille Umstellung, Neuversuch), `Support/DemoScenario.swift`, `Localizable.xcstrings`, Tests.

Verhalten:
- Abschnitt „Zertifikate“ nur, wenn der Agent `certs` liefert; Kopfzeile „geprüft vor {rel}“; je Eintrag Art, Name (Hauptfundort, „+N weitere Fundorte“ wenn mehr), Restlaufzeit; Farbe gelb ≤ 30 Tage, rot ≤ 7 Tage/abgelaufen, sonst neutral; „zuletzt gelesen vor {rel}“, wenn `last_read` älter als `checked_time` − 1 min; Kubelet-Zeile je Zustand; „+N weitere“ bei `certificates_total` > Liste.
- Kachel-Symbol mit Anzahl der Zertifikate ab 30 Tagen; ohne solche kein Symbol.
- Schwelle `certMin` (`off`/`d30`/`d7`), Standard `d30`, stille Umstellung bestehender Cluster einmal (Muster `quiet` aus CVE). `notice_min` = `{"cve":…,"cert":…}` (nur gesetzte). Rückfall bei `INVALID_FIELD`: erst ohne `cert` (CVE bleibt), dann wie bisher. Abgelehntes `cert` → Picker gesperrt, Fußzeile, Neuversuch einmal täglich (Muster CVE).
- Push: `notice_new` Art `cert` → Text nach Stufe, `notice_resolved` → „erneuert“; mehrere → Sammeltext; Entschlüsselung scheitert → allgemeiner Text.

Texte (verbindlich, DE / EN):
- Abschnitt „Zertifikate“ / „Certificates“; „geprüft vor {rel}“ / „checked {rel}“
- Restlaufzeit: „läuft ab in {n} Tag|Tagen“ / „expires in {n} day|days“; ab 2 Jahren „läuft ab in {n} Jahren“ / „expires in {n} years“; „läuft heute ab“ / „expires today“ (< 24 h); „abgelaufen“ / „expired“
- „zuletzt gelesen vor {rel}“ / „last read {rel}“; „+{n} weitere Fundorte“ / „+{n} more locations“
- Kubelet: OK „Kubelet: nur Serving-Zertifikat sichtbar“ / „Kubelet: only the serving certificate is visible“; NO_ACCESS „Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs setzen“ / „Kubelet certificates not reachable – set networkPolicy.nodeCIDRs“; PARTIAL „{n} Kubelet nicht erreichbar|{n} Kubelets nicht erreichbar“ / „{n} kubelet not reachable|{n} kubelets not reachable“; OFF „Kubelet-Prüfung im Chart ausgeschaltet“ / „Kubelet check switched off in the chart“
- Picker „Zertifikate“ / „Certificates“: „Aus“ / „Off“, „Alle Stufen (ab 30 Tagen)“ / „All stages (30 days and less)“, „Nur 7 Tage und kürzer“ / „Only 7 days and less“; Fußzeile bei altem Relay „Dein Relay kennt Zertifikats-Hinweise noch nicht“ / „Your relay does not support certificate notices yet“
- Push neu: `d30`/`d7`/`d1` „Zertifikat läuft in {n} Tag|Tagen ab: {kind} {name}“ / „Certificate expires in {n} day|days: {kind} {name}“; `expired` „Zertifikat abgelaufen: {kind} {name}“ / „Certificate expired: {kind} {name}“; erneuert „Zertifikat erneuert: {kind} {name}“ / „Certificate renewed: {kind} {name}“; Sammel „{n} Zertifikate laufen bald ab“ / „{n} certificates expire soon“; ohne Details „Ein Zertifikat läuft bald ab“ / „A certificate expires soon“
- Demo: Staging-Cluster mit `kubelet node-3` in 5 Tagen, `apiserver 10.0.0.10:6443` in 24 Tagen, `cluster-ca` in 9 Jahren, Kubelet-Zustand OK.

- [ ] **Step 1: Failing tests** (Texte je Fall inkl. Plural, Farben, Kachel, Rückfall-Kette, stille Umstellung, Vektor, Push-Texte, Demo).
- [ ] **Step 2:** `make -C apps/ios test` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `make -C apps/ios check` → PASS; Bildschirmfoto Detail im Demo-Modus in den sdd-Ordner, Simulator beenden.
- [ ] **Step 5: Commit** `feat(ios): ablaufende Zertifikate im Cluster-Detail und als Mitteilung`

### Task 8: Android

Wie Task 7 auf Android (Muster CVE aus #133: core `Cve.kt`/`PushNotice.kt`/`PushText.kt`/`RelayClient.kt`/`NoticeCipher.kt`, app `PulseMapper.kt`, `DetailScreen.kt`, `OverviewScreen.kt`, `ClusterSettingsScreen.kt`, `PushSwitches.kt`, `ClusterRepository.kt`, `Notifications.kt`, `strings.xml` DE/EN). Texte exakt wie Task 7.

- [ ] **Step 1: Failing tests** wie Task 7.
- [ ] **Step 2:** `make -C apps/android check` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `make -C apps/android check` → PASS; Bildschirmfoto Detail im Demo-Modus, Emulator beenden.
- [ ] **Step 5: Commit** `feat(android): ablaufende Zertifikate im Cluster-Detail und als Mitteilung`

### Task 9: Ende-zu-Ende im docker-lab, Doku, PR

- [ ] **Step 1:** `test/e2e/certs_test.go` (Build-Tag `e2e`, Muster `rollout_test.go`, Agent mit genau der Chart-RBAC, nur `--context admin@docker-lab`): Kubelet- und API-Server-Zertifikat erscheinen mit plausiblem Ablaufdatum; Agent darf keine Secrets lesen (Probe mit `get secrets` → verboten). docker-lab nur dafür starten, danach stoppen.
- [ ] **Step 2:** Doku: README (Funktionsliste), `docs/app-ios.md`, `docs/app-android.md`, `docs/relay.md` (Art `cert`, Stufen, `pushEveryRise`), Chart-Werte (`certificates.kubelet`, `networkPolicy.nodeCIDRs`, `kubeletPort`) mit Hinweis für Bestandsinstallationen.
- [ ] **Step 3:** `go vet ./...`, `go vet -tags e2e ./...`, `go test -count=1 ./...`, `make proto-compat REF=origin/main`, `make -C apps/ios check`, `make -C apps/android check` – grün mit `set -o pipefail`.
- [ ] **Step 4:** `code-reviewer` über den ganzen Branch, `sicherheits-review` (neue Rechte, TLS-Handshakes, Fremd-Texte). Befunde beheben.
- [ ] **Step 5:** PR per `gh pr create`, nach grüner CI squash-mergen. **Kein Tag, kein Release, kein Upload.**
