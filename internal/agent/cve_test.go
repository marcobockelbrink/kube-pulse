package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

var testListTime = time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)

// testCVEList has one kubelet CVE (fixed in 1.31.6) and one API-server CVE
// (fixed in 1.31.5).
func testCVEList() cve.List {
	return cve.List{Generated: testListTime, Entries: []cve.Entry{
		{ID: "CVE-2026-1111", Component: cve.ComponentKubelet, Severity: cve.High,
			Ranges: []cve.Range{{Introduced: "1.31.0", Fixed: "1.31.6"}}},
		{ID: "CVE-2026-2222", Component: cve.ComponentAPIServer, Severity: cve.Medium,
			Ranges: []cve.Range{{Introduced: "1.31.0", Fixed: "1.31.5"}}},
	}}
}

func listJSON(t *testing.T, l cve.List) []byte {
	t.Helper()
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ids(fs []cve.Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.ID)
	}
	return strings.Join(out, ",")
}

var kubelet1312 = cve.Versions{Kubelets: map[string]int{"v1.31.2": 3}}

// Verhalten: Ohne Push-Einrichtung gibt es keine CVE-Prüfung: kein Tracker,
// kein Abruf, keine Discovery-Abfrage, und der Puls sagt „kein Push“.
func TestTrackerNoPush(t *testing.T) {
	cs := fake.NewSimpleClientset(readyNodeWithKubelet("n1", "v1.31.2"))
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	if _, _, err := a.setupPush(); err != nil {
		t.Fatal(err)
	}
	if a.cve != nil {
		t.Fatal("push is off: no CVE tracker may exist")
	}
	a.collect(context.Background())
	p, ok := a.store.Get()
	if !ok {
		t.Fatal("no pulse stored")
	}
	if p.CVE.State != pulse.CVENoPush || !p.CVE.ListTime.IsZero() || len(p.CVE.Findings) != 0 {
		t.Fatalf("CVE = %+v, want NoPush without list", p.CVE)
	}
	for _, act := range cs.Actions() {
		if act.GetResource().Resource == "version" {
			t.Fatal("push is off: the API-server version must not be queried")
		}
	}
}

// Verhalten: Bis die erste Liste da ist, meldet der Tracker „ausstehend“ ohne
// Funde und ohne Stand.
func TestTrackerPendingUntilFirstList(t *testing.T) {
	tr := newCVETracker("https://relay.invalid/v1/cve/kubernetes", nil, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := tr.Check(kubelet1312)
	if got.State != pulse.CVEPending || !got.ListTime.IsZero() || len(got.Findings) != 0 {
		t.Fatalf("Check = %+v, want Pending", got)
	}
}

// Verhalten: Nach dem ersten Abruf gleicht der Tracker die Versionen mit der
// Liste ab; Stand ist der Zeitstempel der Liste.
func TestTrackerMatchesAfterLoad(t *testing.T) {
	var paths atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths.Store(r.URL.Path)
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(listJSON(t, testCVEList()))
	}))
	defer srv.Close()

	tr := newCVETracker(srv.URL+cveListPath, srv.Client(), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { tr.Run(ctx, time.Hour); close(done) }()
	defer func() { cancel(); <-done }()

	if !waitFor(3*time.Second, func() bool { return tr.Check(kubelet1312).State == pulse.CVEOK }) {
		t.Fatal("tracker did not load the list")
	}
	if p, _ := paths.Load().(string); p != "/v1/cve/kubernetes" {
		t.Fatalf("path = %q", p)
	}
	got := tr.Check(cve.Versions{APIServer: "v1.31.2", Kubelets: map[string]int{"v1.31.2": 3}})
	if !got.ListTime.Equal(testListTime) {
		t.Fatalf("ListTime = %v, want %v", got.ListTime, testListTime)
	}
	if ids(got.Findings) != "CVE-2026-1111,CVE-2026-2222" {
		t.Fatalf("findings = %s", ids(got.Findings))
	}
	// Nach dem Upgrade verschwinden die Funde.
	if got := tr.Check(cve.Versions{APIServer: "v1.31.6", Kubelets: map[string]int{"v1.31.6": 3}}); len(got.Findings) != 0 {
		t.Fatalf("findings after upgrade = %s", ids(got.Findings))
	}
}

// Verhalten: Der zweite Abruf schickt das ETag mit; 304 behält Liste und
// Stand.
func TestTracker304KeepsList(t *testing.T) {
	var calls atomic.Int32
	var ifNoneMatch atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("ETag", `"abc"`)
			_, _ = w.Write(listJSON(t, testCVEList()))
			return
		}
		ifNoneMatch.Store(r.Header.Get("If-None-Match"))
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()

	tr := newCVETracker(srv.URL+cveListPath, srv.Client(), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for i := 0; i < 2; i++ {
		if err := tr.fetch(context.Background()); err != nil {
			t.Fatalf("fetch %d: %v", i+1, err)
		}
	}
	if got, _ := ifNoneMatch.Load().(string); got != `"abc"` {
		t.Fatalf("If-None-Match = %q", got)
	}
	got := tr.Check(kubelet1312)
	if got.State != pulse.CVEOK || !got.ListTime.Equal(testListTime) || ids(got.Findings) != "CVE-2026-1111" {
		t.Fatalf("after 304: %+v", got)
	}
}

// Verhalten: Schlägt ein späterer Abruf fehl, bleiben Liste und Stand (die App
// zeigt dann nach 24 h „veraltet“); gewarnt wird einmal je Fehlerserie.
func TestTrackerErrorKeepsLastList(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write(listJSON(t, testCVEList()))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	var logs bytes.Buffer
	tr := newCVETracker(srv.URL+cveListPath, srv.Client(), time.Now, slog.New(slog.NewTextHandler(&logs, nil)))
	if err := tr.fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := tr.Check(kubelet1312)
	for i := 0; i < 2; i++ {
		tr.refresh(context.Background())
	}
	after := tr.Check(kubelet1312)
	if after.State != pulse.CVEOK || !after.ListTime.Equal(before.ListTime) || ids(after.Findings) != ids(before.Findings) {
		t.Fatalf("after error: %+v, before: %+v", after, before)
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Fatalf("want one warning per failure streak, got %d:\n%s", n, logs.String())
	}
}

// Verhalten: Eine Antwort über 8 MiB wird verworfen; die alte Liste bleibt.
func TestTrackerRejectsOversizedList(t *testing.T) {
	body := append(listJSON(t, testCVEList()), bytes.Repeat([]byte(" "), maxCVEListBytes)...)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	tr := newCVETracker(srv.URL+cveListPath, srv.Client(), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := tr.fetch(context.Background()); err == nil {
		t.Fatal("oversized list accepted")
	}
	if got := tr.Check(kubelet1312); got.State != pulse.CVEPending {
		t.Fatalf("Check = %+v, want Pending", got)
	}
}

func readyNodeWithKubelet(name, v string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{
		Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: v},
	}}
}

// loadedTracker returns a tracker that already holds l (no HTTP).
func loadedTracker(t *testing.T, l cve.List) *cveTracker {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(listJSON(t, l))
	}))
	defer srv.Close()
	tr := newCVETracker(srv.URL+cveListPath, srv.Client(), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := tr.fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	return tr
}

func versionCalls(cs *fake.Clientset) int {
	n := 0
	for _, act := range cs.Actions() {
		if act.GetVerb() == "get" && act.GetResource().Resource == "version" {
			n++
		}
	}
	return n
}

// Verhalten: collect fragt die API-Server-Version über Discovery ab und
// gleicht sie zusammen mit den Kubelet-Versionen ab. Die Version wird
// zwischengespeichert (nicht bei jedem Puls abgefragt); schlägt eine spätere
// Abfrage fehl, gilt die zuletzt bekannte.
func TestCollectQueriesServerVersion(t *testing.T) {
	cs := fake.NewSimpleClientset(readyNodeWithKubelet("n1", "v1.31.6"))
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.31.2"}
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	now := time.Now()
	a.clock = func() time.Time { return now }
	a.cve = loadedTracker(t, testCVEList())

	a.collect(context.Background())
	p, _ := a.store.Get()
	if p.CVE.State != pulse.CVEOK || ids(p.CVE.Findings) != "CVE-2026-2222" {
		t.Fatalf("CVE = %+v, want the API-server finding only", p.CVE)
	}
	if n := versionCalls(cs); n != 1 {
		t.Fatalf("version queried %d times, want 1", n)
	}

	a.collect(context.Background())
	if n := versionCalls(cs); n != 1 {
		t.Fatalf("version queried again within the cache time (%d calls)", n)
	}

	now = now.Add(serverVersionTTL + time.Second)
	cs.PrependReactor("get", "version", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("discovery down")
	})
	a.collect(context.Background())
	if n := versionCalls(cs); n != 2 {
		t.Fatalf("version not queried again after the cache time (%d calls)", n)
	}
	p, _ = a.store.Get()
	if ids(p.CVE.Findings) != "CVE-2026-2222" {
		t.Fatalf("after a failed query the last known version must count: %+v", p.CVE)
	}
}

// Verhalten: Eine Antwort ohne Stand (leeres Objekt, null, Liste ohne
// generated) oder mit Stand weit in der Zukunft ersetzt die gute Liste nicht;
// Funde und Stand bleiben.
func TestTrackerRejectsListWithoutValidTime(t *testing.T) {
	future := listJSON(t, cve.List{Generated: time.Now().Add(2 * time.Hour)})
	for name, bad := range map[string][]byte{
		"empty object": []byte(`{}`),
		"null":         []byte(`null`),
		"no generated": []byte(`{"entries":[]}`),
		"future":       future,
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					_, _ = w.Write(listJSON(t, testCVEList()))
					return
				}
				_, _ = w.Write(bad)
			}))
			defer srv.Close()
			tr := newCVETracker(srv.URL+cveListPath, srv.Client(), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err := tr.fetch(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := tr.fetch(context.Background()); err == nil {
				t.Fatal("list without a valid time accepted")
			}
			got := tr.Check(kubelet1312)
			if !got.ListTime.Equal(testListTime) || ids(got.Findings) != "CVE-2026-1111" {
				t.Fatalf("after bad list: %+v", got)
			}
		})
	}
}

// Verhalten: Die Wartezeiten streuen um ±10 %, damit nicht alle Agenten
// gleichzeitig beim Relay anklopfen.
func TestJitterStaysWithinTenPercent(t *testing.T) {
	const d = 6 * time.Hour
	lo, hi := d-d/10, d+d/10
	seenLow, seenHigh := false, false
	for i := 0; i < 1000; i++ {
		j := jitter(d)
		if j < lo || j > hi {
			t.Fatalf("jitter(%v) = %v, want within [%v, %v]", d, j, lo, hi)
		}
		seenLow = seenLow || j < d
		seenHigh = seenHigh || j > d
	}
	if !seenLow || !seenHigh {
		t.Fatal("jitter does not spread to both sides")
	}
}

// Verhalten: Die API-Server-Version kommt ohne Steuerzeichen an und wird
// nicht mitten in einem UTF-8-Zeichen abgeschnitten.
func TestServerVersionIsSanitized(t *testing.T) {
	cs := fake.NewSimpleClientset()
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{
		GitVersion: "v1.31.2\x1b[31m\n" + strings.Repeat("ä", 40)}
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	got := a.apiServerVersion(context.Background())
	if strings.ContainsAny(got, "\x1b\n") {
		t.Fatalf("control characters kept: %q", got)
	}
	if !utf8.ValidString(got) || len(got) > 64 {
		t.Fatalf("version = %q (%d bytes), want valid UTF-8 within 64 bytes", got, len(got))
	}
	if !strings.HasPrefix(got, "v1.31.2") {
		t.Fatalf("version = %q", got)
	}
}

// Verhalten: Ist die API-Server-Version unbekannt (Discovery schlägt fehl,
// noch nie eine Version gelesen), sagt die CVE-Prüfung in diesem Durchlauf
// nichts (Pending, im Bericht fehlt die Art). Sonst fielen die API-Server-Funde
// weg und würden fälschlich als behoben gemeldet. Ohne bekannte Version wird
// beim nächsten Puls erneut gefragt (nicht erst nach serverVersionTTL); dann
// kommen die Funde samt API-Server.
func TestCollectUnknownServerVersionGivesNoStatement(t *testing.T) {
	cs := fake.NewSimpleClientset(readyNodeWithKubelet("n1", "v1.31.2"))
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.31.2"}
	var down atomic.Bool
	down.Store(true)
	cs.PrependReactor("get", "version", func(k8stesting.Action) (bool, runtime.Object, error) {
		if down.Load() {
			return true, nil, errors.New("discovery down")
		}
		return false, nil, nil
	})
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	now := time.Now()
	a.clock = func() time.Time { return now }
	a.cve = loadedTracker(t, testCVEList())

	a.collect(context.Background())
	p, _ := a.store.Get()
	if p.CVE.State != pulse.CVEPending || len(p.CVE.Findings) != 0 {
		t.Fatalf("CVE = %+v, want Pending while the API-server version is unknown", p.CVE)
	}

	down.Store(false)
	now = now.Add(time.Minute) // nächster Puls, weit vor serverVersionTTL
	a.collect(context.Background())
	if n := versionCalls(cs); n != 2 {
		t.Fatalf("version queried %d times, want a retry on the next pulse", n)
	}
	p, _ = a.store.Get()
	if p.CVE.State != pulse.CVEOK || ids(p.CVE.Findings) != "CVE-2026-1111,CVE-2026-2222" {
		t.Fatalf("CVE = %+v, want kubelet and API-server findings", p.CVE)
	}
}
