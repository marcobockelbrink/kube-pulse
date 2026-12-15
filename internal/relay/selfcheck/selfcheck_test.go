package selfcheck

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t     *testing.T
	m     *Monitor
	clock *clock
	log   *bytes.Buffer
	// mode steuert, wie die öffentliche Adresse antwortet.
	mode atomic.Value // "self", "down", "foreign", "redirect"
}

// newEnv baut einen Monitor, dessen öffentliche Adresse ein Testserver ist.
// In der Betriebsart "self" antwortet dort der Monitor selbst (wie /healthz
// des Relays), in "foreign" ein anderer Relay, in "down" ein Fehler.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, clock: &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}, log: &bytes.Buffer{}}
	e.mode.Store("self")
	other, err := New(Config{URL: "https://other.example"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" { // Ziel der Weiterleitung: antwortet richtig
			e.m.Answer(w.Header(), r)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		switch e.mode.Load() {
		case "down":
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		case "redirect":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		case "foreign":
			other.Answer(w.Header(), r)
		default:
			e.m.Answer(w.Header(), r)
		}
		_, _ = w.Write([]byte("ok\n"))
	}))
	t.Cleanup(ts.Close)
	e.m, err = New(Config{
		URL: ts.URL, Now: e.clock.Now, Grace: 10 * time.Minute,
		Log: slog.New(slog.NewTextHandler(e.log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// probe prüft einmal in der Betriebsart mode und stellt die Uhr 30 s vor.
func (e *env) probe(mode string) {
	e.t.Helper()
	e.mode.Store(mode)
	e.m.Probe(context.Background())
	e.clock.Add(30 * time.Second)
}

func (e *env) wantBlind(want bool) {
	e.t.Helper()
	if got := e.m.Blind(e.clock.Now()); got != want {
		e.t.Fatalf("Blind = %v, want %v", got, want)
	}
}

func TestReachableRelayIsNotBlind(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.wantBlind(false)
}

func TestBlindAfterTwoFailedProbes(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.probe("down")
	e.wantBlind(false) // ein einzelner Aussetzer hält nichts zurück
	e.probe("down")
	e.wantBlind(true)
	if !strings.Contains(e.log.String(), "level=ERROR") || !strings.Contains(e.log.String(), "cannot reach its own public address") {
		t.Fatalf("no error line: %s", e.log)
	}
}

func TestStaysBlindForGraceAfterRecovery(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.probe("down")
	e.probe("down")
	e.probe("self") // wieder erreichbar: Die Agenten brauchen noch, bis sie melden
	e.wantBlind(true)
	e.clock.Add(9 * time.Minute)
	e.wantBlind(true)
	e.clock.Add(time.Minute)
	e.wantBlind(false)
}

func TestSingleFailureStartsNoGrace(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.probe("down")
	e.probe("self")
	e.wantBlind(false)
}

// Eine Prüfung, die seit dem Start nie gelang, ist eher falsch eingestellt
// als ein Ausfall: Sie darf keine Mitteilung zurückhalten.
func TestNeverSucceededIsNotBlind(t *testing.T) {
	e := newEnv(t)
	e.probe("down")
	e.probe("down")
	e.probe("down")
	e.wantBlind(false)
	if !strings.Contains(e.log.String(), "level=ERROR") || !strings.Contains(e.log.String(), "RELAY_PUBLIC_URL") {
		t.Fatalf("no error line naming the setting: %s", e.log)
	}
}

// Zeigt die öffentliche Adresse auf einen anderen Relay (Umzug), erreicht
// dieser Relay sich nicht selbst, auch wenn dort "ok" kommt.
func TestForeignRelayCountsAsFailure(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.probe("foreign")
	e.probe("foreign")
	e.wantBlind(true)
}

func TestRedirectCountsAsFailure(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.probe("redirect")
	e.probe("redirect")
	e.wantBlind(true)
}

func TestAnswerIgnoresMalformedProbe(t *testing.T) {
	m, err := New(Config{URL: "https://relay.example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", "abc", strings.Repeat("z", 32), strings.Repeat("a", 33)} {
		r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		if v != "" {
			r.Header.Set(HeaderProbe, v)
		}
		h := http.Header{}
		m.Answer(h, r)
		if got := h.Get(HeaderReply); got != "" {
			t.Fatalf("probe %q answered with %q", v, got)
		}
	}
}

func TestNewRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "relay.example", "ftp://relay.example", "https://", "https://user:pw@relay.example",
		"https://relay.example/path", "https://relay.example?x=1", "https://relay.example#f"} {
		if _, err := New(Config{URL: u}); err == nil {
			t.Errorf("New(%q) accepted", u)
		}
	}
	for _, u := range []string{"https://relay.example", "https://relay.example/", "http://127.0.0.1:8080"} {
		if _, err := New(Config{URL: u}); err != nil {
			t.Errorf("New(%q): %v", u, err)
		}
	}
}

func TestRunProbesUntilCancelled(t *testing.T) {
	e := newEnv(t)
	e.m.cfg.Interval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.m.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !e.m.everOK() {
		if time.Now().After(deadline) {
			t.Fatal("Run never probed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end")
	}
}

// Jede Prüfung baut eine neue Verbindung auf, wie ein Agent bei seiner
// Meldung: Nur so fallen ein abgelaufenes Zertifikat oder ein geänderter
// DNS-Eintrag auf.
func TestEveryProbeOpensANewConnection(t *testing.T) {
	var conns atomic.Int32
	var m *Monitor
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.Answer(w.Header(), r)
		_, _ = w.Write([]byte("ok\n"))
	}))
	ts.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	ts.Start()
	t.Cleanup(ts.Close)
	var err error
	if m, err = New(Config{URL: ts.URL}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		m.Probe(context.Background())
	}
	if !m.everOK() || conns.Load() != 3 {
		t.Fatalf("ok=%v, %d connections for 3 probes, want 3", m.everOK(), conns.Load())
	}
}

// Was die öffentliche Adresse als Statustext schickt, gehört nicht ins Log.
func TestLogCarriesNoRemoteText(t *testing.T) {
	e := newEnv(t)
	e.probe("self")
	e.probe("down")
	e.probe("down")
	if !strings.Contains(e.log.String(), "502") || strings.Contains(e.log.String(), "Bad Gateway") {
		t.Fatalf("log = %s", e.log)
	}
}
