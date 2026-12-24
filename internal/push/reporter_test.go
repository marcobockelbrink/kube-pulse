package push

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

type got struct {
	method, path string
	header       http.Header
	body         []byte
	report       pushproto.StatusReport
}

type relay struct {
	srv  *httptest.Server
	reqs chan got
	mu   sync.Mutex
	h    func(n int, w http.ResponseWriter, g got) // n = 1-based request number
	n    int
}

func newRelay(t *testing.T, h func(n int, w http.ResponseWriter, g got)) *relay {
	t.Helper()
	r := &relay{reqs: make(chan got, 100), h: h}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		g := got{method: req.Method, path: req.URL.EscapedPath(), header: req.Header.Clone(), body: b}
		_ = json.Unmarshal(b, &g.report)
		r.mu.Lock()
		r.n++
		n := r.n
		r.mu.Unlock()
		if r.h != nil {
			r.h(n, w, g)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		r.reqs <- g
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *relay) next(t *testing.T) got {
	t.Helper()
	select {
	case g := <-r.reqs:
		return g
	case <-time.After(3 * time.Second):
		t.Fatal("no request arrived")
		return got{}
	}
}

func (r *relay) none(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case g := <-r.reqs:
		t.Fatalf("unexpected request: %s", g.body)
	case <-time.After(d):
	}
}

var testKeys = func() pushproto.Keys {
	k, err := pushproto.ParsePushKey(strings.Repeat("ab", 32))
	if err != nil {
		panic(err)
	}
	return pushproto.Derive(k)
}()

func startReporter(t *testing.T, r *relay, mod func(c *ReporterConfig)) (*Reporter, string) {
	t.Helper()
	id := pushproto.ClusterID(testKeys.Report, testKeys.Subscribe)
	cfg := ReporterConfig{
		RelayURL:   r.srv.URL,
		ClusterID:  id,
		Keys:       testKeys,
		Replica:    Replica("pod-0"),
		Client:     r.srv.Client(),
		Now:        func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) },
		Heartbeat:  time.Hour,
		MinBackoff: 5 * time.Millisecond,
		MaxBackoff: 20 * time.Millisecond,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if mod != nil {
		mod(&cfg)
	}
	rep := NewReporter(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rep.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return rep, id
}

// pl is a pulse as the agent sends it in normal operation: the node watch has
// synced.
func pl(s pulse.Status) pulse.Pulse { return pulse.Pulse{Status: s, NodesSynced: true} }

// plUpdate is pl while a platform update is running.
func plUpdate(s pulse.Status) pulse.Pulse {
	p := pl(s)
	p.PlatformUpdate = &pulse.PlatformUpdate{Done: 1, Total: 3}
	return p
}

// Verhalten: Nur ein Statuswechsel löst eine Meldung aus.
func TestReporterSendsOnChangeOnly(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusGreen))
	if g := r.next(t); g.report.Status != "green" {
		t.Fatalf("first = %q", g.report.Status)
	}
	rep.Observe(pl(pulse.StatusGreen))
	r.none(t, 100*time.Millisecond)
	rep.Observe(pl(pulse.StatusRed))
	if g := r.next(t); g.report.Status != "red" {
		t.Fatalf("second = %q", g.report.Status)
	}
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Ohne Wechsel kommt nach dem Herzschlag-Intervall eine erneute Meldung.
func TestReporterHeartbeat(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.Heartbeat = 30 * time.Millisecond })
	rep.Observe(pl(pulse.StatusYellow))
	r.next(t)
	g := r.next(t)
	if g.report.Status != "yellow" {
		t.Fatalf("heartbeat status = %q", g.report.Status)
	}
}

// Verhalten: Kennt der Relay den Cluster nicht, wird dieselbe Meldung genau
// einmal sofort mit den Schlüsseln wiederholt.
func TestReporterRetriesWithKeysOnUnknownCluster(t *testing.T) {
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if g.report.Keys == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unknown_cluster"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusRed))
	first := r.next(t)
	second := r.next(t)
	if first.report.Keys != nil || second.report.Keys == nil {
		t.Fatalf("keys: first=%v second=%v", first.report.Keys, second.report.Keys)
	}
	if second.report.Keys.Report != base64.StdEncoding.EncodeToString(testKeys.Report[:]) ||
		second.report.Keys.Subscribe != base64.StdEncoding.EncodeToString(testKeys.Subscribe[:]) {
		t.Fatal("keys do not match derived keys")
	}
	if first.report.Status != second.report.Status || first.report.Time != second.report.Time || first.report.Replica != second.report.Replica {
		t.Fatal("retry must be the same report")
	}
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Fällt der Relay aus, wird nach Wartezeit nur der neueste Stand gesendet.
func TestReporterBackoffSendsLatestOnly(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.MinBackoff, c.MaxBackoff = 80*time.Millisecond, 80*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusYellow))
	r.next(t) // fails
	rep.Observe(pl(pulse.StatusRed))
	rep.Observe(pl(pulse.StatusGreen))
	rep.Observe(pl(pulse.StatusRed))
	down.Store(false)
	g := r.next(t)
	if g.report.Status != "red" {
		t.Fatalf("after outage got %q, want latest (red)", g.report.Status)
	}
	r.none(t, 200*time.Millisecond)
}

// Verhalten: Ein fehlgeschlagener Herzschlag bleibt offen, auch wenn danach ein
// Puls mit gleichem Status eintrifft; sobald der Relay wieder da ist, kommt
// die Meldung vor dem nächsten Herzschlag.
func TestReporterFailedHeartbeatStaysPending(t *testing.T) {
	var down atomic.Bool
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.Heartbeat = 400 * time.Millisecond
		c.MinBackoff, c.MaxBackoff = 100*time.Millisecond, 100*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusRed))
	r.next(t) // ok
	down.Store(true)
	r.next(t) // heartbeat, fails
	rep.Observe(pl(pulse.StatusRed))
	down.Store(false)
	start := time.Now()
	g := r.next(t)
	if g.report.Status != "red" || time.Since(start) > 300*time.Millisecond {
		t.Fatalf("pending heartbeat not retried in time (status %q, after %s)", g.report.Status, time.Since(start))
	}
}

// Verhalten: Die Wartezeit verdoppelt sich bis zum Höchstwert.
func TestReporterBackoffDoubles(t *testing.T) {
	var mu sync.Mutex
	var times []time.Time
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests) // 429 counts as failure
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.MinBackoff, c.MaxBackoff = 40*time.Millisecond, 80*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusRed))
	for i := 0; i < 4; i++ {
		r.next(t)
	}
	mu.Lock()
	defer mu.Unlock()
	gaps := []time.Duration{times[1].Sub(times[0]), times[2].Sub(times[1]), times[3].Sub(times[2])}
	if gaps[0] < 35*time.Millisecond || gaps[1] < 75*time.Millisecond || gaps[2] < 75*time.Millisecond || gaps[2] > 250*time.Millisecond {
		t.Fatalf("gaps = %v", gaps)
	}
}

// Verhalten: Observe blockiert nie, auch wenn niemand Run ausführt.
func TestObserveNeverBlocks(t *testing.T) {
	rep := NewReporter(ReporterConfig{ClusterID: "x", Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			rep.Observe(pl(pulse.StatusRed))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Observe blocked")
	}
}

// Verhalten: Die Unterschrift stimmt über Methode, Pfad und genau den gesendeten Body.
func TestReporterSignatureVerifies(t *testing.T) {
	r := newRelay(t, nil)
	rep, id := startReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusRed))
	g := r.next(t)
	if g.method != http.MethodPost || g.path != "/v1/clusters/"+id+"/status" {
		t.Fatalf("%s %s", g.method, g.path)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	err := pushproto.Verify(testKeys.Report[:], g.method, g.path, g.header.Get(pushproto.HeaderTimestamp), g.header.Get(pushproto.HeaderSignature), g.body, now)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if g.header.Get("Content-Type") != "application/json" {
		t.Fatalf("content-type %q", g.header.Get("Content-Type"))
	}
	if g.report.Replica != Replica("pod-0") || len(g.report.Replica) != 16 {
		t.Fatalf("replica %q", g.report.Replica)
	}
	if _, err := time.Parse(time.RFC3339, g.report.Time); err != nil {
		t.Fatalf("time: %v", err)
	}
}

// Verhalten: Namen stehen nie im Klartext im Body; mit dem Detail-Schlüssel
// lassen sie sich öffnen. Bei Grün gibt es keine Details.
func TestReporterDetailsEncrypted(t *testing.T) {
	r := newRelay(t, nil)
	rep, id := startReporter(t, r, nil)
	rep.Observe(pulse.Pulse{
		Status:        pulse.StatusRed,
		NotReadyNodes: []pulse.NotReadyNode{{Name: "secret-node-1", State: pulse.NodeNotReady}, {Name: "secret-node-2", State: pulse.NodeNotReady}},
		CrashingPods:  []pulse.CrashingPod{{Namespace: "prod", Name: "billing-0"}},
		PodsCrashing:  7,
	})
	g := r.next(t)
	for _, s := range []string{"secret-node", "billing", "prod"} {
		if bytes.Contains(g.body, []byte(s)) {
			t.Fatalf("body leaks %q", s)
		}
	}
	d, err := pushproto.OpenDetails(testKeys.Detail, id, g.report.Details)
	if err != nil {
		t.Fatal(err)
	}
	if d.NodesNotReady != 2 || d.PodsCrashing != 7 || len(d.Names) != 3 || d.Names[0] != "secret-node-1" || d.Names[2] != "prod/billing-0" {
		t.Fatalf("details = %+v", d)
	}
	rep.Observe(pl(pulse.StatusGreen))
	if g := r.next(t); g.report.Details != "" {
		t.Fatal("green must not carry details")
	}
}

// Verhalten: Unbekannter Status wird nicht gemeldet.
func TestReporterSkipsUnknownStatus(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pl(0))
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Umleitungen werden nicht verfolgt (Unterschrift gilt nur für diesen Pfad).
func TestReporterDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		hits.Add(1)
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.MinBackoff, c.MaxBackoff = time.Hour, time.Hour })
	rep.Observe(pl(pulse.StatusRed))
	r.next(t)
	r.none(t, 100*time.Millisecond)
	if hits.Load() != 1 {
		t.Fatalf("hits = %d", hits.Load())
	}
}

// Verhalten: Der Pod-Name wird zur 16-stelligen Replika-Kennung gehasht.
func TestReplica(t *testing.T) {
	a, b := Replica("kube-pulse-0"), Replica("kube-pulse-1")
	if len(a) != 16 || a == b || a != Replica("kube-pulse-0") {
		t.Fatalf("%q %q", a, b)
	}
}

// Verhalten: Fehler werden nur beim Wechsel von ok zu gestört geloggt, ohne URL.
func TestReporterLogsTransitionsOnly(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	var buf syncBuf
	rep, id := startReporter(t, r, func(c *ReporterConfig) {
		c.Log = slog.New(slog.NewTextHandler(&buf, nil))
		c.MinBackoff, c.MaxBackoff = 5*time.Millisecond, 5*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusRed))
	for i := 0; i < 4; i++ {
		r.next(t)
	}
	down.Store(false)
	r.next(t)
	time.Sleep(50 * time.Millisecond) // let the recovery log line land
	out := buf.String()
	if strings.Count(out, "level=WARN") != 1 || strings.Count(out, "level=INFO") != 1 {
		t.Fatalf("want one WARN and one INFO, got:\n%s", out)
	}
	if strings.Contains(out, r.srv.URL) || strings.Contains(out, id) {
		t.Fatalf("log leaks url or full cluster id:\n%s", out)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// Verhalten: Hängende Pods stehen mit Namen in den verschlüsselten Details.
func TestDetailsNameStuckPods(t *testing.T) {
	d := details(pulse.Pulse{
		Status:    pulse.StatusYellow,
		StuckPods: []pulse.StuckPod{{Namespace: "mon", Name: "loki-0"}},
		PodsStuck: 1,
	})
	if d.PodsStuck != 1 {
		t.Errorf("PodsStuck = %d", d.PodsStuck)
	}
	if len(d.Names) != 1 || d.Names[0] != "mon/loki-0" {
		t.Errorf("names: %v", d.Names)
	}
}

func cveFinding(id string, sev cve.Severity) cve.Finding {
	return cve.Finding{ID: id, Component: cve.ComponentKubernetes, Severity: sev,
		Current: []cve.VersionCount{{Version: "1.31.2", Nodes: 3}}, Fixed: []string{"1.31.5"}}
}

// withCVE leaves the node watch out (not synced), so that the report carries
// no node notices and the tests see the cve kind alone.
func withCVE(p pulse.Pulse, st pulse.CVEState, fs ...cve.Finding) pulse.Pulse {
	p.NodesSynced = false
	p.CVE = pulse.CVECheck{State: st, ListTime: time.Unix(1, 0), Findings: fs}
	return p
}

// Verhalten: Mit CVE-Ergebnis steht jeder offene Fund als Hinweis im Bericht;
// im Klartext steht keine CVE-Nummer.
func TestReportIncludesCVEWhenOK(t *testing.T) {
	r := newRelay(t, nil)
	rep, id := startReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, cveFinding("CVE-2026-1", cve.High)))
	g := r.next(t)
	if bytes.Contains(g.body, []byte("CVE-2026-1")) {
		t.Fatal("body leaks the CVE id")
	}
	list := g.report.Notices["cve"]
	if len(list) != 1 || list[0].Level != "high" || list[0].Withdrawn ||
		list[0].Tag != pushproto.NoticeTag(testKeys.Detail, "cve", "CVE-2026-1") {
		t.Fatalf("notices = %+v", g.report.Notices)
	}
	if _, err := pushproto.OpenNotice(testKeys.Detail, id, "cve", list[0].D); err != nil {
		t.Fatal(err)
	}
}

// Verhalten: Solange die Liste fehlt (Pending), sagt der Bericht nichts zu cve.
func TestReportOmitsCVEWhenPending(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEPending))
	g := r.next(t)
	if bytes.Contains(g.body, []byte("notices")) {
		t.Fatalf("body = %s", g.body)
	}
}

// Verhalten: Ohne offene Funde steht eine leere Liste im Bericht (nichts offen).
func TestReportCVEEmptyWhenNoneOpen(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK))
	g := r.next(t)
	if !bytes.Contains(g.body, []byte(`"notices":{"cve":[]}`)) {
		t.Fatalf("body = %s", g.body)
	}
}

// Verhalten: Hinweise werden auch bei grünem Status mitgeschickt.
func TestReportNoticesOnGreen(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, cveFinding("CVE-1", cve.Low)))
	g := r.next(t)
	if g.report.Status != "green" || g.report.Details != "" || len(g.report.Notices["cve"]) != 1 {
		t.Fatalf("report = %s", g.body)
	}
}

// Verhalten: Ändert sich die Menge der Hinweise, wird neu gemeldet, auch bei
// gleichem Ampelstatus; ohne Änderung nicht (die Blobs wechseln, die Menge nicht).
func TestReporterResendsOnTagChange(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	a := cveFinding("CVE-1", cve.High)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a))
	r.next(t)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a))
	r.none(t, 100*time.Millisecond)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a, cveFinding("CVE-2", cve.Low)))
	if g := r.next(t); len(g.report.Notices["cve"]) != 2 {
		t.Fatalf("second = %s", g.body)
	}
	b := cveFinding("CVE-2", cve.Medium) // Stufe geändert
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a, b))
	r.next(t)
	b.Withdrawn = true // zurückgezogen
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a, b))
	if g := r.next(t); !g.report.Notices["cve"][1].Withdrawn {
		t.Fatalf("withdrawn missing: %s", g.body)
	}
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a, b))
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Kommt das Ergebnis erst nach „Pending“, wird neu gemeldet, auch bei
// gleichem Ampelstatus und leerer Liste.
func TestReporterResendsWhenPendingBecomesOK(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEPending))
	if g := r.next(t); bytes.Contains(g.body, []byte("notices")) {
		t.Fatalf("pending: %s", g.body)
	}
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK))
	if g := r.next(t); !bytes.Contains(g.body, []byte(`"notices":{"cve":[]}`)) {
		t.Fatalf("ok: %s", g.body)
	}
}

// Verhalten: Lehnt der Relay einen Bericht mit Hinweisen ab (400 oder 413,
// etwa ein älteres Relay oder zu viele Hinweise), geht derselbe Bericht sofort
// einmal ohne Hinweise raus; Status und Details kommen an. Eine Stunde lang
// bleiben die Hinweise weg, danach werden sie wieder versucht.
func TestReporterDropsNoticesAfterRejection(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var reject atomic.Bool
			reject.Store(true)
			r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
				if reject.Load() && g.report.Notices != nil {
					w.WriteHeader(code)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
			var offset atomic.Int64
			rep, _ := startReporter(t, r, func(c *ReporterConfig) {
				c.Now = func() time.Time { return start.Add(time.Duration(offset.Load())) }
				c.Heartbeat = 50 * time.Millisecond
			})
			rep.Observe(withCVE(pl(pulse.StatusRed), pulse.CVEOK, cveFinding("CVE-1", cve.High)))
			first, second := r.next(t), r.next(t)
			if first.report.Notices == nil {
				t.Fatalf("first without notices: %s", first.body)
			}
			if second.report.Notices != nil || second.report.Status != "red" || second.report.Details == "" ||
				second.report.Time != first.report.Time {
				t.Fatalf("re-send = %s", second.body)
			}
			// Innerhalb der Stunde: Herzschläge ohne Hinweise, kein erneuter Fehlversuch.
			offset.Store(int64(59 * time.Minute))
			for i := 0; i < 2; i++ {
				if g := r.next(t); g.report.Notices != nil {
					t.Fatalf("notices within the hour: %s", g.body)
				}
			}
			// Nach der Stunde: wieder mit Hinweisen (der Relay nimmt sie jetzt an).
			reject.Store(false)
			offset.Store(int64(61 * time.Minute))
			for i := 0; ; i++ {
				g := r.next(t)
				if g.report.Notices != nil {
					break
				}
				if i == 2 {
					t.Fatal("notices not tried again after the hour")
				}
			}
		})
	}
}

// Verhalten: Ein älteres Relay, das nur die Art „node“ nicht kennt (400), nimmt
// den Bericht ohne diese Art an; cve und cert kommen an. Die angenommene Menge
// gilt eine Stunde, ohne dass jeder Bericht neu abgelehnt wird.
func TestReporterDropsOnlyNewestKindsOnRejection(t *testing.T) {
	var rejected atomic.Int32
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if _, ok := g.report.Notices["node"]; ok {
			rejected.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.Notices = []NoticeSource{fixedNotice("cve"), fixedNotice("cert"), fixedNotice("node")}
		c.Heartbeat = 50 * time.Millisecond
	})
	rep.Observe(pl(pulse.StatusGreen))
	first, second := r.next(t), r.next(t)
	if _, ok := first.report.Notices["node"]; !ok {
		t.Fatalf("first report should carry node: %s", first.body)
	}
	if _, ok := second.report.Notices["node"]; ok || len(second.report.Notices["cve"]) != 1 ||
		len(second.report.Notices["cert"]) != 1 || second.report.Time != first.report.Time {
		t.Fatalf("re-send must keep cve and cert, drop node: %s", second.body)
	}
	// Folgeberichte: weiter ohne node, kein neuer Fehlversuch.
	for i := 0; i < 2; i++ {
		g := r.next(t)
		if _, ok := g.report.Notices["node"]; ok || len(g.report.Notices["cve"]) != 1 {
			t.Fatalf("later report: %s", g.body)
		}
	}
	if rejected.Load() != 1 {
		t.Fatalf("relay rejected %d times, want 1", rejected.Load())
	}
}

// Verhalten: Andere Fehler (etwa 503) lassen die Hinweise im Bericht; es
// gilt der übliche Wiederholversuch.
func TestReporterKeepsNoticesOnOtherErrors(t *testing.T) {
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, cveFinding("CVE-1", cve.High)))
	for i := 0; i < 2; i++ {
		if g := r.next(t); g.report.Notices == nil {
			t.Fatalf("request %d without notices", i+1)
		}
	}
}

// Verhalten: Bei Gelb stehen hängende Rollouts als ns/name vor allen anderen
// Namen, ihre volle Zahl kommt mit.
func TestDetailsRolloutsFirst(t *testing.T) {
	d := details(pulse.Pulse{
		Status:        pulse.StatusYellow,
		NotReadyNodes: []pulse.NotReadyNode{{Name: "node-a", State: pulse.NodeNotReady}},
		StuckRollouts: []pulse.StuckRollout{{Namespace: "shop", Name: "web", Kind: pulse.KindDeployment, Reason: pulse.RolloutCrashing}},
		RolloutsStuck: 1,
		CrashingPods:  []pulse.CrashingPod{{Namespace: "shop", Name: "web-7d9f-abcde", Rollout: "web"}},
		PodsCrashing:  1,
	})
	if d.RolloutsStuck != 1 {
		t.Errorf("RolloutsStuck = %d", d.RolloutsStuck)
	}
	if len(d.Names) == 0 || d.Names[0] != "shop/web" {
		t.Fatalf("names: %v", d.Names)
	}
	if strings.Join(d.Names, ",") != "shop/web,node-a,shop/web-7d9f-abcde" {
		t.Errorf("names: %v", d.Names)
	}
	// die volle Zahl zählt, auch wenn die Liste gekürzt ist
	if d := details(pulse.Pulse{Status: pulse.StatusYellow, RolloutsStuck: 25,
		StuckRollouts: []pulse.StuckRollout{{Namespace: "a", Name: "b"}}}); d.RolloutsStuck != 25 {
		t.Errorf("RolloutsStuck = %d, want 25", d.RolloutsStuck)
	}
}

// Verhalten: Bei Rot bleibt die alte Reihenfolge (Knoten, crashende Pods,
// hängende Pods, Rollouts zuletzt), damit der Grund für Rot unter den
// ersten Namen steht.
func TestDetailsRedRolloutsLast(t *testing.T) {
	d := details(pulse.Pulse{
		Status:        pulse.StatusRed,
		NotReadyNodes: []pulse.NotReadyNode{{Name: "node-a", State: pulse.NodeNotReady}},
		StuckRollouts: []pulse.StuckRollout{
			{Namespace: "shop", Name: "web", Kind: pulse.KindDeployment},
			{Namespace: "shop", Name: "db", Kind: pulse.KindStatefulSet},
			{Namespace: "kube-system", Name: "cni", Kind: pulse.KindDaemonSet},
		},
		RolloutsStuck: 3,
	})
	if len(d.Names) == 0 || d.Names[0] != "node-a" {
		t.Fatalf("names: %v, want node-a first", d.Names)
	}
	if strings.Join(d.Names, ",") != "node-a,shop/web,shop/db" {
		t.Errorf("names: %v", d.Names)
	}
	if d.RolloutsStuck != 3 {
		t.Errorf("RolloutsStuck = %d", d.RolloutsStuck)
	}
}

// Verhalten: 20 hängende Rollouts mit 253 Zeichen langen Namen passen immer
// in die Meldung; der erste Name bleibt ein Rollout, die Zahl bleibt voll.
func TestDetailsManyRolloutsFit(t *testing.T) {
	p := pulse.Pulse{Status: pulse.StatusYellow, RolloutsStuck: 20}
	for i := range 20 {
		p.StuckRollouts = append(p.StuckRollouts, pulse.StuckRollout{
			Namespace: strings.Repeat("n", 63), Name: fmt.Sprintf("%02d", i) + strings.Repeat("r", 251),
			Kind: pulse.KindStatefulSet, Reason: pulse.RolloutNotReady})
	}
	id := pushproto.ClusterID(testKeys.Report, testKeys.Subscribe)
	blob, err := pushproto.SealDetails(testKeys.Detail, id, details(p))
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) > pushproto.MaxDetails {
		t.Fatalf("len = %d > %d", len(blob), pushproto.MaxDetails)
	}
	d, err := pushproto.OpenDetails(testKeys.Detail, id, blob)
	if err != nil {
		t.Fatal(err)
	}
	if d.RolloutsStuck != 20 || len(d.Names) == 0 || !strings.HasPrefix(d.Names[0], strings.Repeat("n", 8)) {
		t.Errorf("details = %+v", d)
	}
}

// Verhalten: Bleibt der Status gelb, löst ein neu hängender Rollout keinen
// eigenen Bericht aus (das Relay meldet Gelb→Gelb nie, Extra-Berichte kosten
// nur Ratenlimit). Der nächste Herzschlag trägt die neuen Details.
func TestReporterNewStuckRolloutWaitsForHeartbeat(t *testing.T) {
	r := newRelay(t, nil)
	rep, id := startReporter(t, r, func(c *ReporterConfig) { c.Heartbeat = 400 * time.Millisecond })
	crash := pulse.Pulse{Status: pulse.StatusYellow, NodesSynced: true, PodsCrashing: 1,
		CrashingPods: []pulse.CrashingPod{{Namespace: "shop", Name: "api-0"}}}
	rep.Observe(crash)
	r.next(t)

	stuck := crash
	stuck.StuckRollouts = []pulse.StuckRollout{{Namespace: "shop", Name: "web", Kind: pulse.KindDeployment, Reason: pulse.RolloutDeadline}}
	stuck.RolloutsStuck = 1
	rep.Observe(stuck)
	r.none(t, 200*time.Millisecond)

	g := r.next(t) // heartbeat
	d, err := pushproto.OpenDetails(testKeys.Detail, id, g.report.Details)
	if err != nil {
		t.Fatal(err)
	}
	if g.report.Status != "yellow" || d.RolloutsStuck != 1 || d.Names[0] != "shop/web" {
		t.Fatalf("heartbeat = %s, details = %+v", g.report.Status, d)
	}
}

// Verhalten: Im Statustext zählen und heißen nur wirklich nicht bereite Nodes;
// beitretende und in Wartung zählen nicht, auch nicht über NodesTotal-NodesReady.
func TestDetailsCountOnlyNotReadyNodes(t *testing.T) {
	p := pulse.Pulse{
		Status: pulse.StatusRed, NodesTotal: 5, NodesReady: 2, NodesJoining: 1, NodesMaintenance: 1,
		NotReadyNodes: []pulse.NotReadyNode{
			{Name: "joining", State: pulse.NodeJoining},
			{Name: "broken", State: pulse.NodeNotReady},
			{Name: "drained", State: pulse.NodeMaintenance},
		},
	}
	d := details(p)
	if d.NodesNotReady != 1 || len(d.Names) != 1 || d.Names[0] != "broken" {
		t.Fatalf("details = %+v", d)
	}
	// Nur beitretende: keine nicht bereiten Nodes.
	p = pulse.Pulse{Status: pulse.StatusYellow, NodesTotal: 3, NodesReady: 2, NodesJoining: 1,
		NotReadyNodes: []pulse.NotReadyNode{{Name: "joining", State: pulse.NodeJoining}}}
	if d := details(p); d.NodesNotReady != 0 || len(d.Names) != 0 {
		t.Fatalf("joining only: %+v", d)
	}
}

// Verhalten: Nach jeder vom Relay angenommenen Meldung wird OnReported
// gerufen, nach einer abgelehnten nicht.
func TestReporterCallsOnReportedAfterAck(t *testing.T) {
	r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	var calls atomic.Int32
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.OnReported = func() { calls.Add(1) }
		c.MinBackoff, c.MaxBackoff = 300*time.Millisecond, 300*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t) // rejected; the retry follows after 300 ms
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		t.Fatalf("OnReported after a failed report: %d calls", n)
	}
	r.next(t) // retry accepted
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("OnReported calls = %d, want 1", n)
	}
}

// Verhalten: Gelb während eines Updates wird nur dann als Grün gemeldet, wenn
// zuletzt Grün oder noch nichts bestätigt war. Rot geht immer sofort raus.
// Ohne synchronen Watch wartet eine gelbe erste Meldung höchstens 2 Minuten.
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

// Verhalten: Gelb während eines Updates wird nach Grün nicht gemeldet; ist
// das Update vorbei und die Ampel noch gelb, geht Gelb mit Details raus.
func TestReporterHoldsYellowDuringUpdate(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusGreen))
	if g := r.next(t); g.report.Status != "green" {
		t.Fatalf("first = %q", g.report.Status)
	}
	rep.Observe(plUpdate(pulse.StatusYellow))
	if g := r.next(t); g.report.Status != "green" || !g.report.Updating || g.report.Details != "" {
		t.Fatalf("the update begins: %s, want green with updating and without details", g.body)
	}
	r.none(t, 100*time.Millisecond)
	rep.Observe(pl(pulse.StatusYellow))
	if g := r.next(t); g.report.Status != "yellow" || g.report.Details == "" {
		t.Fatalf("after the update: status %q, details %q; want yellow with details", g.report.Status, g.report.Details)
	}
}

// Verhalten: Ist schon die erste Messung gelb und läuft ein Update, meldet der
// Agent Grün, und zwar ohne Details.
func TestReporterHeldYellowHasNoDetails(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(plUpdate(pulse.StatusYellow))
	if g := r.next(t); g.report.Status != "green" || g.report.Details != "" {
		t.Fatalf("status %q, details %q; want green without details", g.report.Status, g.report.Details)
	}
}

// Verhalten: Es zählt der zuletzt bestätigte Status. Hat der Relay Gelb nicht
// angenommen und beginnt dann ein Update, wird Grün gemeldet.
func TestReporterUsesAcknowledgedStatus(t *testing.T) {
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		if g.report.Status == "yellow" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.MinBackoff, c.MaxBackoff = 200*time.Millisecond, 200*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t)
	rep.Observe(pl(pulse.StatusYellow))
	if g := r.next(t); g.report.Status != "yellow" {
		t.Fatalf("before the update: %q, want yellow", g.report.Status)
	}
	rep.Observe(plUpdate(pulse.StatusYellow)) // the retry follows after 200 ms
	if g := r.next(t); g.report.Status != "green" {
		t.Fatalf("yellow was never acknowledged: got %q, want green", g.report.Status)
	}
}

// Verhalten: Bleibt der Watch nach dem Start ohne Stand, wartet eine gelbe
// erste Meldung 2 Minuten und geht dann mit Details raus.
func TestReporterSendsHeldYellowAfterSyncWait(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	})
	p := pulse.Pulse{Status: pulse.StatusYellow}
	rep.Observe(p)
	r.none(t, 100*time.Millisecond)
	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	rep.Observe(p)
	if g := r.next(t); g.report.Status != "yellow" || g.report.Details == "" {
		t.Fatalf("after 2 min: status %q, details %q; want yellow with details", g.report.Status, g.report.Details)
	}
}

// Verhalten: Ändern sich während eines Updates die Hinweise, gehen sie raus,
// mit dem zurückgehaltenen Status Grün und ohne Details.
func TestReporterSendsNoticesDuringUpdate(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	a := cveFinding("CVE-1", cve.High)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, a))
	r.next(t)
	rep.Observe(withCVE(plUpdate(pulse.StatusYellow), pulse.CVEOK, a, cveFinding("CVE-2", cve.Low)))
	g := r.next(t)
	if g.report.Status != "green" || g.report.Details != "" || len(g.report.Notices["cve"]) != 2 {
		t.Fatalf("report = %s, want green without details and with two notices", g.body)
	}
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Auch der Herzschlag meldet während eines Updates weiter Grün.
func TestReporterHeartbeatDuringUpdate(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.Heartbeat = 150 * time.Millisecond })
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t)
	rep.Observe(plUpdate(pulse.StatusYellow))
	if g := r.next(t); g.report.Status != "green" || !g.report.Updating {
		t.Fatalf("the update begins: %s, want green with updating", g.body)
	}
	r.none(t, 75*time.Millisecond)
	for i := 0; i < 2; i++ {
		if g := r.next(t); g.report.Status != "green" || g.report.Details != "" {
			t.Fatalf("heartbeat %d: status %q, details %q; want green without details", i+1, g.report.Status, g.report.Details)
		}
	}
}

// Verhalten: Trifft Gelb im Update ein, während noch Grün gesendet wird, folgt
// danach nur der Beginn des Updates, weiter mit Grün.
func TestReporterHoldsYellowArrivingDuringSend(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
		if n == 1 {
			close(started)
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusGreen))
	<-started
	rep.Observe(plUpdate(pulse.StatusYellow))
	close(release)
	r.next(t)
	if g := r.next(t); g.report.Status != "green" || !g.report.Updating {
		t.Fatalf("after the first report: %s, want green with updating", g.body)
	}
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Eine zurückgehaltene erste Meldung geht weder mit dem Herzschlag
// noch als Wiederholung einer gescheiterten Meldung vorzeitig raus.
func TestReporterHeldFirstYellowStaysHeld(t *testing.T) {
	t.Run("heartbeat", func(t *testing.T) {
		r := newRelay(t, nil)
		rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.Heartbeat = 30 * time.Millisecond })
		rep.Observe(pulse.Pulse{Status: pulse.StatusYellow})
		r.none(t, 150*time.Millisecond)
	})
	t.Run("retry", func(t *testing.T) {
		r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
			if n == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		rep, _ := startReporter(t, r, func(c *ReporterConfig) {
			c.MinBackoff, c.MaxBackoff = 100*time.Millisecond, 100*time.Millisecond
		})
		rep.Observe(pulse.Pulse{Status: pulse.StatusRed})
		r.next(t) // fails
		rep.Observe(pulse.Pulse{Status: pulse.StatusYellow})
		r.none(t, 300*time.Millisecond)
		p := pl(pulse.StatusYellow) // the watch has synced, no update
		rep.Observe(p)
		if g := r.next(t); g.report.Status != "yellow" {
			t.Fatalf("after the sync: %q, want yellow", g.report.Status)
		}
	})
}

// Verhalten: Nur die erste Meldung wartet auf den Watch. Ist Grün schon
// bestätigt, geht Gelb sofort raus.
func TestReporterWaitsForWatchOnlyBeforeFirstReport(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pulse.Pulse{Status: pulse.StatusGreen})
	r.next(t)
	rep.Observe(pulse.Pulse{Status: pulse.StatusYellow})
	if g := r.next(t); g.report.Status != "yellow" {
		t.Fatalf("second = %q, want yellow", g.report.Status)
	}
}

// movable is a clock that runs on its own and can be moved forward.
type movable struct {
	mu    sync.Mutex
	start time.Time
	moved time.Duration
}

func (m *movable) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).Add(time.Since(m.start) + m.moved)
}

func (m *movable) move(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.moved += d
}

// Verhalten: Nach Gelb oder Rot zählt Grün erst als letzte Meldung, wenn der
// Relay es 6 Minuten durchgehend bestätigt hat. Bis dahin wird Gelb auch im
// Update gemeldet, sonst käme „wieder grün“, obwohl Pods hängen.
func TestReporterShortGreenDoesNotHideYellow(t *testing.T) {
	for _, alarm := range []pulse.Status{pulse.StatusYellow, pulse.StatusRed} {
		t.Run(statusString(alarm), func(t *testing.T) {
			r := newRelay(t, nil)
			clock := &movable{start: time.Now()}
			rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.Now = clock.Now })
			rep.Observe(pl(alarm))
			r.next(t)
			// The second green starts the 6 minutes over.
			for i, green := range []time.Duration{30 * time.Second, 5*time.Minute + 30*time.Second} {
				rep.Observe(plUpdate(pulse.StatusGreen))
				if g := r.next(t); g.report.Status != "green" {
					t.Fatalf("green %d: %q", i+1, g.report.Status)
				}
				r.none(t, 50*time.Millisecond) // the answer has arrived
				clock.move(green)
				rep.Observe(plUpdate(pulse.StatusYellow))
				if g := r.next(t); g.report.Status != "yellow" || g.report.Details == "" {
					t.Fatalf("after %s of green: status %q, details %q; want yellow with details", green, g.report.Status, g.report.Details)
				}
			}
		})
	}
}

// Verhalten: War es 6 Minuten durchgehend grün, wird Gelb im Update wieder
// zurückgehalten.
func TestReporterSettledGreenHoldsYellow(t *testing.T) {
	r := newRelay(t, nil)
	clock := &movable{start: time.Now()}
	rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.Now = clock.Now })
	rep.Observe(pl(pulse.StatusYellow))
	r.next(t)
	rep.Observe(plUpdate(pulse.StatusGreen))
	if g := r.next(t); g.report.Status != "green" {
		t.Fatalf("green: %q", g.report.Status)
	}
	r.none(t, 50*time.Millisecond) // the answer has arrived
	clock.move(6 * time.Minute)
	rep.Observe(plUpdate(pulse.StatusYellow))
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Geht die Antwort auf Rot verloren, kann die Meldung trotzdem
// angekommen sein. Gelb im Update wird danach nicht zurückgehalten.
func TestReporterLostAnswerCountsAsDelivered(t *testing.T) {
	r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
		if n == 2 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	clock := &movable{start: time.Now()}
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.Now = clock.Now
		c.MinBackoff, c.MaxBackoff = 100*time.Millisecond, 100*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t)
	r.none(t, 50*time.Millisecond) // the answer has arrived
	clock.move(time.Hour)          // the green before does not count
	rep.Observe(pl(pulse.StatusRed))
	r.next(t) // the answer gets lost
	rep.Observe(plUpdate(pulse.StatusYellow))
	if g := r.next(t); g.report.Status != "yellow" {
		t.Fatalf("after the lost answer: %q, want yellow", g.report.Status)
	}
}

// Verhalten: Eine zurückgehaltene erste Meldung geht nach der Wartezeit von
// selbst raus, auch wenn keine neue Messung mehr kommt.
func TestReporterReleasesHeldYellowWithoutNewPulse(t *testing.T) {
	r := newRelay(t, nil)
	clock := &movable{start: time.Now()}
	rep, _ := startReporter(t, r, func(c *ReporterConfig) { c.Now = clock.Now })
	p := pulse.Pulse{Status: pulse.StatusYellow}
	rep.Observe(p)
	r.none(t, 50*time.Millisecond)
	clock.move(syncWait - 300*time.Millisecond)
	rep.Observe(p) // the last pulse, still within the wait
	r.none(t, 100*time.Millisecond)
	if g := r.next(t); g.report.Status != "yellow" || g.report.Details == "" {
		t.Fatalf("status %q, details %q; want yellow with details", g.report.Status, g.report.Details)
	}
}

// Verhalten: Bei 502 und 504 kann der Relay die Meldung trotzdem bekommen
// haben; Gelb wird danach im Update weiter gemeldet. Bei 500 und 503 gilt sie
// als nicht zugestellt, und Gelb wird zurückgehalten.
func TestReporterGatewayErrorCountsAsDelivered(t *testing.T) {
	for code, want := range map[int]string{
		http.StatusBadGateway:          "yellow",
		http.StatusGatewayTimeout:      "yellow",
		http.StatusInternalServerError: "green",
		http.StatusServiceUnavailable:  "green",
	} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
				if n == 2 {
					w.WriteHeader(code)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			rep, _ := startReporter(t, r, func(c *ReporterConfig) {
				c.MinBackoff, c.MaxBackoff = 100*time.Millisecond, 100*time.Millisecond
			})
			rep.Observe(pl(pulse.StatusGreen))
			r.next(t)
			rep.Observe(pl(pulse.StatusYellow))
			r.next(t) // answered with code
			rep.Observe(plUpdate(pulse.StatusYellow))
			if g := r.next(t); g.report.Status != want {
				t.Fatalf("after %d: %q, want %s", code, g.report.Status, want)
			}
		})
	}
}

// Verhalten: Läuft ein Update und ist der Cluster nicht rot, steht `updating`
// im Bericht, egal ob Grün oder Gelb gemeldet wird. Sonst fehlt das Feld.
func TestReportCarriesUpdating(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before pulse.Status // reported first, if set
		p      pulse.Pulse
		status string
		want   bool
	}{
		{"grün im Update", 0, plUpdate(pulse.StatusGreen), "green", true},
		{"gelb im Update, als Grün gemeldet", 0, plUpdate(pulse.StatusYellow), "green", true},
		{"gelb im Update, als Gelb gemeldet", pulse.StatusRed, plUpdate(pulse.StatusYellow), "yellow", true},
		{"rot im Update", 0, plUpdate(pulse.StatusRed), "red", false},
		{"grün ohne Update", 0, pl(pulse.StatusGreen), "green", false},
		{"gelb ohne Update", 0, pl(pulse.StatusYellow), "yellow", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRelay(t, nil)
			rep, _ := startReporter(t, r, nil)
			if tc.before != 0 {
				rep.Observe(pl(tc.before))
				r.next(t)
				r.none(t, 50*time.Millisecond) // the answer has arrived
			}
			rep.Observe(tc.p)
			g := r.next(t)
			if g.report.Status != tc.status || g.report.Updating != tc.want {
				t.Fatalf("report = %s, want %s with updating %v", g.body, tc.status, tc.want)
			}
			if !tc.want && bytes.Contains(g.body, []byte("updating")) {
				t.Fatalf("updating must be absent: %s", g.body)
			}
		})
	}
}

// Verhalten: Beginn und Ende eines Updates werden sofort gemeldet, auch bei
// gleicher Farbe; dazwischen löst dasselbe Update nichts weiter aus.
func TestUpdatingStartAndEndAreReported(t *testing.T) {
	r := newRelay(t, nil)
	rep, _ := startReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t)
	for _, running := range []bool{true, false} {
		p := pl(pulse.StatusGreen)
		if running {
			p = plUpdate(pulse.StatusGreen)
		}
		rep.Observe(p)
		if g := r.next(t); g.report.Status != "green" || g.report.Updating != running {
			t.Fatalf("report = %s, want green with updating %v", g.body, running)
		}
		if running {
			p.PlatformUpdate = &pulse.PlatformUpdate{Done: 2, Total: 3} // only progress
		}
		rep.Observe(p)
		r.none(t, 100*time.Millisecond)
	}
}

// Verhalten: Geht die Antwort auf den Beginn verloren (502) und endet das Update
// vor der Wiederholung, trägt diese den neuesten Stand ohne `updating`. Der
// Relay kann den Beginn schon haben und bliebe sonst bei „Update läuft“.
func TestUpdatingBeginWithLostAnswer(t *testing.T) {
	var relayUpdating atomic.Bool // what the relay has
	r := newRelay(t, func(n int, w http.ResponseWriter, g got) {
		relayUpdating.Store(g.report.Updating)
		if n == 2 {
			w.WriteHeader(http.StatusBadGateway) // processed, but the answer got lost
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.MinBackoff, c.MaxBackoff = 200*time.Millisecond, 200*time.Millisecond
	})
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t)
	rep.Observe(plUpdate(pulse.StatusGreen))
	if g := r.next(t); !g.report.Updating {
		t.Fatalf("the update begins: %s, want updating", g.body)
	}
	rep.Observe(pl(pulse.StatusGreen)) // ends before the retry after 200 ms
	if g := r.next(t); g.report.Status != "green" || g.report.Updating {
		t.Fatalf("retry = %s, want green without updating", g.body)
	}
	r.none(t, 300*time.Millisecond)
	if relayUpdating.Load() {
		t.Fatal("the relay still says updating")
	}
}

// fixedNotice is a source with one notice that never changes.
func fixedNotice(kind string) NoticeSource {
	return NoticeSource{Kind: kind,
		Build: func(pulse.Pulse, pushproto.Keys, string) ([]pushproto.Notice, bool, error) {
			return []pushproto.Notice{{Tag: kind, Level: "x", D: "d"}}, true, nil
		},
		Fingerprint: func(pulse.Pulse, pushproto.Keys) (string, bool) { return kind, true }}
}

// Verhalten: Lehnt ein älterer Relay `updating` ab, geht derselbe Bericht
// sofort ohne das Feld raus, mit Status und allen Hinweisen. Eine Stunde lang
// bleibt es weg, danach wird es wieder versucht. Das gilt auch ohne Hinweise.
func TestOldRelayRejectsUpdating(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		for _, kinds := range [][]string{{}, {"cve", "cert", "node", "support"}} {
			t.Run(fmt.Sprintf("%d mit %d Hinweisarten", code, len(kinds)), func(t *testing.T) {
				r := newRelay(t, func(_ int, w http.ResponseWriter, g got) {
					if g.report.Updating {
						w.WriteHeader(code)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				})
				clock := &movable{start: time.Now()}
				rep, _ := startReporter(t, r, func(c *ReporterConfig) {
					c.Now = clock.Now
					c.Notices = []NoticeSource{}
					for _, k := range kinds {
						c.Notices = append(c.Notices, fixedNotice(k))
					}
				})
				// Yellow after red is reported as yellow, with details.
				rep.Observe(pl(pulse.StatusRed))
				r.next(t)
				r.none(t, 50*time.Millisecond) // the answer has arrived
				rejectedOnce := func(when string) {
					t.Helper()
					rep.Observe(plUpdate(pulse.StatusYellow))
					first, second := r.next(t), r.next(t)
					if !first.report.Updating {
						t.Fatalf("%s: first without updating: %s", when, first.body)
					}
					if second.report.Updating || second.report.Status != "yellow" || second.report.Time != first.report.Time ||
						second.report.Details != first.report.Details || len(second.report.Notices) != len(kinds) {
						t.Fatalf("%s: re-send must only drop updating: %s", when, second.body)
					}
					rep.Observe(plUpdate(pulse.StatusYellow))
					r.none(t, 100*time.Millisecond)
				}
				rejectedOnce("at the start")
				clock.move(59 * time.Minute)
				rep.Observe(plUpdate(pulse.StatusYellow))
				r.none(t, 100*time.Millisecond)
				clock.move(2 * time.Minute)
				rejectedOnce("after the hour")
			})
		}
	}
}

// Verhalten: Hilft das Weglassen von `updating` nicht, fällt wie bisher die
// neueste Hinweisart weg. Der nächste Bericht folgt sofort und klärt, ob der
// Relay `updating` kennt: Es gilt nur als abgelehnt, wenn es daran lag.
func TestRejectedKindDoesNotBlameUpdating(t *testing.T) {
	for _, tc := range []struct {
		name  string
		knows bool // the relay knows updating
		want  []string
	}{
		{"Relay kennt updating", true, []string{"updating cve support", "cve support", "cve", "updating cve"}},
		{"Relay kennt beides nicht", false, []string{"updating cve support", "cve support", "cve", "updating cve", "cve"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRelay(t, func(_ int, w http.ResponseWriter, g got) {
				if _, ok := g.report.Notices["support"]; ok || g.report.Updating && !tc.knows {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			rep, _ := startReporter(t, r, func(c *ReporterConfig) {
				c.Notices = []NoticeSource{fixedNotice("cve"), fixedNotice("support")}
			})
			rep.Observe(plUpdate(pulse.StatusGreen))
			for i, want := range tc.want {
				g := r.next(t)
				var parts []string
				if g.report.Updating {
					parts = append(parts, "updating")
				}
				for _, k := range []string{"cve", "support"} {
					if len(g.report.Notices[k]) == 1 {
						parts = append(parts, k)
					}
				}
				if got := strings.Join(parts, " "); got != want || g.report.Status != "green" {
					t.Fatalf("request %d carries %q, want green with %q: %s", i+1, got, want, g.body)
				}
			}
			rep.Observe(plUpdate(pulse.StatusGreen))
			r.none(t, 100*time.Millisecond)
		})
	}
}
