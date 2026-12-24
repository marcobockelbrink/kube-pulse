package push

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

// runReporter startet einen Reporter, dessen Ende der Test selbst auslöst.
func runReporter(t *testing.T, r *relay, mod func(c *ReporterConfig)) (rep *Reporter, id string, stop func(), done <-chan struct{}) {
	t.Helper()
	id = pushproto.ClusterID(testKeys.Report, testKeys.Subscribe)
	cfg := ReporterConfig{
		RelayURL: r.srv.URL, ClusterID: id, Keys: testKeys, Replica: Replica("pod-0"), Client: r.srv.Client(),
		Now:       func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) },
		Heartbeat: time.Hour, MinBackoff: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond,
	}
	if mod != nil {
		mod(&cfg)
	}
	rep = NewReporter(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	d := make(chan struct{})
	go func() { rep.Run(ctx); close(d) }()
	t.Cleanup(func() { cancel(); <-d })
	return rep, id, cancel, d
}

// acknowledged meldet zwei Stände. Der Reporter schickt nacheinander: Kommt
// die zweite Meldung an, hat er die Antwort auf die erste verarbeitet.
func acknowledged(t *testing.T, r *relay, rep *Reporter) {
	t.Helper()
	rep.Observe(pl(pulse.StatusGreen))
	if g := r.next(t); g.report.Status != "green" {
		t.Fatalf("first = %q", g.report.Status)
	}
	rep.Observe(pl(pulse.StatusRed))
	if g := r.next(t); g.report.Status != "red" {
		t.Fatalf("second = %q", g.report.Status)
	}
}

func waitDone(t *testing.T, done <-chan struct{}, within time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(within):
		t.Fatalf("Run did not return within %s", within)
	}
}

// Verhalten: Beim Beenden meldet sich der Agent genau einmal beim Relay ab.
func TestReporterSignsOffOnShutdown(t *testing.T) {
	r := newRelay(t, nil)
	rep, id, stop, done := runReporter(t, r, nil)
	acknowledged(t, r, rep)
	stop()
	g := r.next(t)
	if g.report.Status != "bye" || g.report.Replica != Replica("pod-0") {
		t.Fatalf("sign-off = %s", g.body)
	}
	if g.method != http.MethodPost || g.path != "/v1/clusters/"+id+"/status" {
		t.Fatalf("%s %s", g.method, g.path)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := pushproto.Verify(testKeys.Report[:], g.method, g.path, g.header.Get(pushproto.HeaderTimestamp),
		g.header.Get(pushproto.HeaderSignature), g.body, now); err != nil {
		t.Fatalf("verify: %v", err)
	}
	// Auch bei Rot: keine Details, keine Schlüssel.
	if bytes.Contains(g.body, []byte("details")) || bytes.Contains(g.body, []byte("keys")) {
		t.Fatalf("sign-off carries details or keys: %s", g.body)
	}
	waitDone(t, done, 2*time.Second)
	r.none(t, 100*time.Millisecond)
}

// Verhalten: Hat der Relay nie eine Meldung bestätigt, gibt es keine Abmeldung.
func TestReporterNoSignOffBeforeFirstSuccess(t *testing.T) {
	r := newRelay(t, func(_ int, w http.ResponseWriter, _ got) { w.WriteHeader(http.StatusInternalServerError) })
	rep, _, stop, done := runReporter(t, r, nil)
	rep.Observe(pl(pulse.StatusGreen))
	r.next(t)
	stop()
	waitDone(t, done, 2*time.Second)
	for {
		select {
		case g := <-r.reqs:
			if g.report.Status == "bye" {
				t.Fatal("signed off although no report was ever acknowledged")
			}
			continue
		case <-time.After(100 * time.Millisecond):
		}
		break
	}

	quiet := newRelay(t, nil)
	_, _, stop, done = runReporter(t, quiet, nil)
	stop()
	waitDone(t, done, 2*time.Second)
	quiet.none(t, 100*time.Millisecond)
}

// Verhalten: Antwortet der Relay nicht, wartet der Agent höchstens SignOffTimeout.
func TestReporterSignOffGivesUpAfterTimeout(t *testing.T) {
	release := make(chan struct{})
	r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
		if n > 2 {
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	})
	t.Cleanup(func() { close(release) }) // vor dem Schließen des Servers
	rep, _, stop, done := runReporter(t, r, func(c *ReporterConfig) { c.SignOffTimeout = 50 * time.Millisecond })
	acknowledged(t, r, rep)
	start := time.Now()
	stop()
	waitDone(t, done, 2*time.Second)
	if d := time.Since(start); d < 40*time.Millisecond {
		t.Fatalf("returned after %s: did not wait for the sign-off", d)
	}
}

// Verhalten: Eine abgelehnte Abmeldung (älterer Relay) wird weder geloggt noch wiederholt.
func TestReporterSignOffErrorNotLoggedNotRetried(t *testing.T) {
	r := newRelay(t, func(n int, w http.ResponseWriter, _ got) {
		if n > 2 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unknown_cluster"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	var logs syncBuf
	rep, _, stop, done := runReporter(t, r, func(c *ReporterConfig) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) })
	acknowledged(t, r, rep)
	stop()
	if g := r.next(t); g.report.Status != "bye" {
		t.Fatalf("after shutdown = %s", g.body)
	}
	waitDone(t, done, 2*time.Second)
	r.none(t, 100*time.Millisecond) // kein zweiter Versuch, auch nicht mit Schlüsseln
	if logs.String() != "" {
		t.Fatalf("sign-off failure was logged: %s", logs.String())
	}
}

// Verhalten: Die Abmeldung trägt nie Hinweise, auch wenn zuvor welche gemeldet wurden.
func TestSignOffWithoutNotices(t *testing.T) {
	r := newRelay(t, nil)
	rep, _, stop, done := runReporter(t, r, nil)
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK, cveFinding("CVE-1", cve.High)))
	if g := r.next(t); len(g.report.Notices["cve"]) != 1 {
		t.Fatalf("first = %s", g.body)
	}
	// a second report: once it arrives, the answer to the first was processed
	rep.Observe(withCVE(pl(pulse.StatusGreen), pulse.CVEOK))
	r.next(t)
	stop()
	g := r.next(t)
	waitDone(t, done, 3*time.Second)
	if g.report.Status != pushproto.StatusBye || g.report.Notices != nil || bytes.Contains(g.body, []byte("notices")) {
		t.Fatalf("sign-off = %s", g.body)
	}
}

// Verhalten: Auch während eines Updates trägt die Abmeldung kein `updating`.
func TestSignOffWithoutUpdating(t *testing.T) {
	r := newRelay(t, nil)
	rep, _, stop, done := runReporter(t, r, nil)
	rep.Observe(plUpdate(pulse.StatusGreen))
	if g := r.next(t); !g.report.Updating {
		t.Fatalf("report without updating: %s", g.body)
	}
	r.none(t, 50*time.Millisecond) // the answer has arrived
	stop()
	if g := r.next(t); g.report.Status != "bye" || bytes.Contains(g.body, []byte("updating")) {
		t.Fatalf("sign-off = %s", g.body)
	}
	waitDone(t, done, 2*time.Second)
}
