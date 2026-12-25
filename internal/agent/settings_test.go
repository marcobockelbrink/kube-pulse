package agent

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/push"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/server"
)

const testSettingsCluster = "cluster-1"

var testReportKey = [32]byte{7}

// testSettingsKey is the key the settings blob is sealed with.
// testKeys come from one push_key; the replica seals with testKeys.Settings,
// the negative tests use the other keys of the same push_key.
var testKeys = pushproto.Derive([32]byte{9})

var testSettingsKey = testKeys.Settings

// fakeSettingsRelay follows the relay contract of the settings route (signed
// PUT/GET, version rule with 409, ETag/304, 404).
type fakeSettingsRelay struct {
	srv      *httptest.Server
	key      [32]byte
	mu       sync.Mutex
	ver      int64
	blob     string
	notFound bool // older relay: every request 404
	failPuts int  // answer this many PUTs with 503
	failGets int  // answer this many GETs with failCode
	failCode int  // status for failGets (default 503)
	puts     int
	getDelay time.Duration   // set before use: slow GET of the settings
	getSigs  map[string]bool // set before use: take each GET signature once, then 409 "replayed"
	replays  int             // GETs answered with "replayed"
}

func newFakeSettingsRelay(t *testing.T) *fakeSettingsRelay {
	f := &fakeSettingsRelay{key: [32]byte{1}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSettingsRelay) handle(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/settings") && f.getDelay > 0 {
		time.Sleep(f.getDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/settings") { // status reports and the CVE list
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}
	if pushproto.Verify(f.key[:], r.Method, r.URL.EscapedPath(), r.Header.Get(pushproto.HeaderTimestamp),
		r.Header.Get(pushproto.HeaderSignature), b, time.Now()) != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.notFound {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method == http.MethodPut {
		f.puts++
		if f.failPuts > 0 {
			f.failPuts--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Version int64  `json:"version"`
			Blob    string `json:"blob"`
		}
		_ = json.Unmarshal(b, &in)
		if in.Version <= f.ver {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"conflict","version":` + strconv.FormatInt(f.ver, 10) + `}`))
			return
		}
		f.ver, f.blob = in.Version, in.Blob
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if sig := r.Header.Get(pushproto.HeaderSignature); f.getSigs != nil {
		if f.getSigs[sig] {
			f.replays++
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"replayed"}`))
			return
		}
		f.getSigs[sig] = true
	}
	if f.failGets > 0 {
		f.failGets--
		if f.failCode == 0 {
			f.failCode = http.StatusServiceUnavailable
		}
		w.WriteHeader(f.failCode)
		return
	}
	if f.ver == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	etag := `"` + strconv.FormatInt(f.ver, 10) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"version": f.ver, "blob": f.blob})
}

func (f *fakeSettingsRelay) stored() (int64, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ver, f.blob
}

func (f *fakeSettingsRelay) failNextGets(n, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failGets, f.failCode = n, code
}

func (f *fakeSettingsRelay) setStored(v int64, blob string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ver, f.blob = v, blob
}

// newReplica is one agent replica's settings against the fake relay.
func (f *fakeSettingsRelay) newReplica(log *slog.Logger) *Settings {
	rc := push.NewSettingsClient(push.SettingsConfig{RelayURL: f.srv.URL, ClusterID: testSettingsCluster, Report: f.key, Client: f.srv.Client()})
	return NewSettings(SettingsConfig{Remote: rc, SettingsKey: testSettingsKey, ClusterID: testSettingsCluster, Log: log})
}

func grace(j, m int) pulse.NodeGrace {
	return pulse.NodeGrace{Join: time.Duration(j) * time.Minute, Maintenance: time.Duration(m) * time.Minute}
}

// Verhalten: Ohne Speichern gelten die Standardfristen (Version 0, nicht abgelegt).
func TestSettingsDefaults(t *testing.T) {
	s := NewSettings(SettingsConfig{})
	g, v, p := s.Get()
	if g != pulse.DefaultNodeGrace || v != 0 || p || s.Grace() != pulse.DefaultNodeGrace {
		t.Fatalf("Get = %v %d %v, Grace = %v", g, v, p, s.Grace())
	}
}

// Verhalten: Speichern gilt sofort (Grace der nächsten Runde), legt beim Relay
// einen verschlüsselten Blob mit Version 1 ab und meldet persisted.
func TestSettingsSetAppliesAndStoresSealed(t *testing.T) {
	f := newFakeSettingsRelay(t)
	s := f.newReplica(nil)
	g, v, p, err := s.Set(context.Background(), grace(5, 60), 0)
	if err != nil || g != grace(5, 60) || v != 1 || !p {
		t.Fatalf("Set = %v %d %v %v", g, v, p, err)
	}
	if s.Grace() != grace(5, 60) {
		t.Fatalf("Grace = %v", s.Grace())
	}
	rv, blob := f.stored()
	if rv != 1 {
		t.Fatalf("relay version = %d", rv)
	}
	plain, err := pushproto.OpenNotice(testSettingsKey, testSettingsCluster, "settings", blob)
	if err != nil {
		t.Fatalf("blob does not open with the settings key and AAD cluster/settings: %v", err)
	}
	if strings.Contains(string(plain), "\"nodes") || len(plain) == 0 {
		t.Fatalf("plain = %q", plain)
	}
}

// Verhalten: Mit veralteter base_version wird nicht überschrieben.
func TestSettingsSetStaleBase(t *testing.T) {
	s := NewSettings(SettingsConfig{})
	if _, _, _, err := s.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := s.Set(context.Background(), grace(9, 90), 0)
	if !errors.Is(err, server.ErrSettingsConflict) {
		t.Fatalf("err = %v, want ErrSettingsConflict", err)
	}
	if s.Grace() != grace(5, 60) {
		t.Fatalf("Grace changed to %v", s.Grace())
	}
}

// Verhalten: Zwei Replikas: A setzt, B übernimmt beim nächsten Abgleich.
func TestSettingsReplicaAdoptsOnSync(t *testing.T) {
	f := newFakeSettingsRelay(t)
	a, b := f.newReplica(nil), f.newReplica(nil)
	if _, _, _, err := a.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	if b.Grace() != pulse.DefaultNodeGrace {
		t.Fatal("B must not know before the sync")
	}
	b.Sync(context.Background())
	g, v, p := b.Get()
	if g != grace(5, 60) || v != 1 || !p {
		t.Fatalf("B after sync = %v %d %v", g, v, p)
	}
	b.Sync(context.Background()) // 304, nothing changes
	if g2, v2, _ := b.Get(); g2 != g || v2 != v {
		t.Fatalf("second sync changed B: %v %d", g2, v2)
	}
}

// Verhalten: Setzen beide Replikas gleichzeitig, gewinnt die höhere Version
// beim Relay; die Verlierende bekommt Aborted-Fehler und übernimmt den Stand.
func TestSettingsLosingReplicaAdoptsRelayState(t *testing.T) {
	f := newFakeSettingsRelay(t)
	a, b := f.newReplica(nil), f.newReplica(nil)
	if _, _, _, err := a.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := b.Set(context.Background(), grace(9, 90), 0) // B has not synced yet
	if !errors.Is(err, server.ErrSettingsConflict) {
		t.Fatalf("B err = %v, want ErrSettingsConflict", err)
	}
	g, v, p := b.Get()
	if g != grace(5, 60) || v != 1 || !p {
		t.Fatalf("B did not adopt A's state: %v %d %v", g, v, p)
	}
	if rv, _ := f.stored(); rv != 1 {
		t.Fatalf("relay version = %d, want 1", rv)
	}
}

// Verhalten: Älterer Relay (404): der Wert gilt im Speicher, persisted=false.
func TestSettingsOldRelayMemoryOnly(t *testing.T) {
	f := newFakeSettingsRelay(t)
	f.notFound = true
	s := f.newReplica(nil)
	g, v, p, err := s.Set(context.Background(), grace(5, 60), 0)
	if err != nil || g != grace(5, 60) || v != 1 || p {
		t.Fatalf("Set = %v %d %v %v, want applied, version 1, persisted=false", g, v, p, err)
	}
	if s.Grace() != grace(5, 60) {
		t.Fatalf("Grace = %v", s.Grace())
	}
	s.Sync(context.Background()) // 404 must not undo it
	if s.Grace() != grace(5, 60) {
		t.Fatalf("sync undid the value: %v", s.Grace())
	}
}

// Verhalten: Ohne Push (kein Relay) gilt der Wert nur im Speicher.
func TestSettingsNoRelayMemoryOnly(t *testing.T) {
	s := NewSettings(SettingsConfig{})
	_, v, p, err := s.Set(context.Background(), grace(5, 60), 0)
	if err != nil || v != 1 || p || s.Grace() != grace(5, 60) {
		t.Fatalf("Set = %d %v %v", v, p, err)
	}
}

// Verhalten: Schlug das Ablegen nur vorübergehend fehl, holt der nächste
// Abgleich es nach (persisted wird wahr).
func TestSettingsTransientFailureRetriedOnSync(t *testing.T) {
	f := newFakeSettingsRelay(t)
	f.failPuts = 1
	s := f.newReplica(nil)
	if _, _, p, err := s.Set(context.Background(), grace(5, 60), 0); err != nil || p {
		t.Fatalf("Set persisted=%v err=%v, want memory only", p, err)
	}
	s.Sync(context.Background())
	if _, v, p := s.Get(); !p || v != 1 {
		t.Fatalf("after sync: version %d persisted %v", v, p)
	}
	if rv, _ := f.stored(); rv != 1 {
		t.Fatalf("relay version = %d", rv)
	}
}

// Verhalten: Ein Blob, der nicht zu entschlüsseln ist (falscher Schlüssel,
// anderer Cluster) oder Werte außerhalb der Bereiche trägt, wird ignoriert und
// nur einmal geloggt; die Fristen bleiben.
func TestSettingsBadBlobIgnoredLoggedOnce(t *testing.T) {
	f := newFakeSettingsRelay(t)
	other := [32]byte{9}
	bad, err := pushproto.SealNotice(other, testSettingsCluster, "settings", []byte(`{"j":5,"m":60}`))
	if err != nil {
		t.Fatal(err)
	}
	outOfRange, err := pushproto.SealNotice(testSettingsKey, testSettingsCluster, "settings", []byte(`{"v":3,"j":1,"m":9999}`))
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := f.newReplica(slog.New(slog.NewTextHandler(&logs, nil)))
	f.setStored(1, bad)
	s.Sync(context.Background())
	f.setStored(2, bad)
	s.Sync(context.Background())
	f.setStored(3, outOfRange)
	s.Sync(context.Background())
	if s.Grace() != pulse.DefaultNodeGrace {
		t.Fatalf("Grace = %v, bad blobs must be ignored", s.Grace())
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Fatalf("logged %d warnings, want 1:\n%s", n, logs.String())
	}
}

// Verhalten: Ein Stand mit niedrigerer Version beim Relay setzt eine neuere
// lokale nicht zurück.
func TestSettingsLowerRelayVersionIgnored(t *testing.T) {
	f := newFakeSettingsRelay(t)
	s := f.newReplica(nil)
	if _, _, _, err := s.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	old, _ := pushproto.SealNotice(testSettingsKey, testSettingsCluster, "settings", []byte(`{"v":1,"j":3,"m":30}`))
	f.setStored(0, "")
	f.mu.Lock()
	f.ver, f.blob = 1, old // same version, other content: not higher
	f.mu.Unlock()
	s.Sync(context.Background())
	if s.Grace() != grace(5, 60) {
		t.Fatalf("Grace = %v", s.Grace())
	}
}

// Verhalten (im Agenten): Beim Start holt der Agent die Fristen vom Relay, und
// die nächste Runde nutzt sie (nodeGrace). Ohne Einstellungen gilt der Standard.
func TestAgentTakesSettingsFromRelayAtStart(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "push_key")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("0f", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pk, err := pushproto.ParsePushKey(strings.Repeat("0f", 32))
	if err != nil {
		t.Fatal(err)
	}
	keys := pushproto.Derive(pk)
	id := pushproto.ClusterID(keys.Report, keys.Subscribe)
	f := newFakeSettingsRelay(t)
	f.key = keys.Report
	blob, err := pushproto.SealNotice(keys.Settings, id, "settings", []byte(`{"v":3,"j":4,"m":45}`))
	if err != nil {
		t.Fatal(err)
	}
	f.setStored(3, blob)

	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: freeAddr(t),
		PushKeyFile: keyFile, RelayURL: f.srv.URL})
	a.relayClient = f.srv.Client()
	if a.nodeGrace() != pulse.DefaultNodeGrace {
		t.Fatalf("before the start: %v", a.nodeGrace())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for a.nodeGrace() != grace(4, 45) {
		if time.Now().After(deadline) {
			t.Fatalf("nodeGrace = %v, want 4/45 from the relay", a.nodeGrace())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

// Verhalten (im Agenten): Auch ohne Push gibt es Einstellungen im Speicher,
// und die Runde nutzt, was gesetzt wurde.
func TestAgentNodeGraceFollowsSettings(t *testing.T) {
	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{})
	a.settings.Store(NewSettings(SettingsConfig{}))
	if _, _, _, err := a.settings.Load().Set(context.Background(), grace(3, 20), 0); err != nil {
		t.Fatal(err)
	}
	if a.nodeGrace() != grace(3, 20) {
		t.Fatalf("nodeGrace = %v", a.nodeGrace())
	}
}

// Verhalten: Die Version bleibt unter 2^53 (Grenze des Relays). Ist der
// nächste Wert darüber, gibt es einen Fehler und nichts ändert sich.
func TestSettingsVersionCap(t *testing.T) {
	f := newFakeSettingsRelay(t)
	s := f.newReplica(nil)
	s.mu.Lock()
	s.version, s.relayVer = push.MaxSettingsVersion, push.MaxSettingsVersion
	s.mu.Unlock()
	_, v, _, err := s.Set(context.Background(), grace(5, 60), push.MaxSettingsVersion)
	if err == nil || errors.Is(err, server.ErrSettingsConflict) {
		t.Fatalf("err = %v, want a cap error", err)
	}
	if v != push.MaxSettingsVersion || s.Grace() != pulse.DefaultNodeGrace {
		t.Fatalf("state changed: version %d, grace %v", v, s.Grace())
	}
	if f.puts != 0 {
		t.Fatalf("nothing may be sent, got %d PUTs", f.puts)
	}
}

// Verhalten: Der Relay kann ein älteres, echtes Blob nicht unter einer
// höheren Version wieder einspielen; die Version steckt im versiegelten Text.
func TestSettingsReplayedOldBlobUnderHigherVersionIgnored(t *testing.T) {
	f := newFakeSettingsRelay(t)
	a := f.newReplica(nil)
	if _, _, _, err := a.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	_, oldBlob := f.stored()
	if _, _, _, err := a.Set(context.Background(), grace(20, 120), 1); err != nil {
		t.Fatal(err)
	}
	f.setStored(3, oldBlob) // böswilliger Relay: altes Blob, neue Nummer
	b := f.newReplica(nil)
	b.Sync(context.Background())
	if g, _, _ := b.Get(); g == grace(5, 60) {
		t.Fatal("replica took over a replayed old blob")
	}
	a.Sync(context.Background())
	if g, v, _ := a.Get(); g != grace(20, 120) || v != 2 {
		t.Fatalf("A rolled back: %v %d", g, v)
	}
}

// Verhalten: Zwei Replikas setzen bei gleicher Version verschiedene Werte (A
// kam nicht durch, B schon); nach dem Abgleich haben beide den Wert des Relays,
// A gilt als abgelegt und sendet nicht weiter.
func TestSettingsPendingTieConvergesToRelay(t *testing.T) {
	f := newFakeSettingsRelay(t)
	a, b := f.newReplica(nil), f.newReplica(nil)
	f.failPuts = 1
	if _, _, p, err := a.Set(context.Background(), grace(5, 60), 0); err != nil || p {
		t.Fatalf("a: %v %v", p, err)
	}
	if _, _, p, err := b.Set(context.Background(), grace(10, 120), 0); err != nil || !p {
		t.Fatalf("b: %v %v", p, err)
	}
	for i := 0; i < 5; i++ {
		a.Sync(context.Background())
	}
	ga, va, pa := a.Get()
	gb, vb, _ := b.Get()
	if ga != gb || va != vb || ga != grace(10, 120) || !pa {
		t.Fatalf("a = %v v%d persisted=%v, b = %v v%d", ga, va, pa, gb, vb)
	}
	before := f.puts
	for i := 0; i < 5; i++ {
		a.Sync(context.Background())
	}
	if f.puts != before {
		t.Fatalf("A kept putting: %d extra PUTs", f.puts-before)
	}
}

// Verhalten: Kam die Antwort auf ein PUT nicht an (der Relay hat den Wert),
// merkt der nächste Abgleich es: abgelegt, keine weiteren PUTs.
func TestSettingsLostAckBecomesPersisted(t *testing.T) {
	f := newFakeSettingsRelay(t)
	a := f.newReplica(nil)
	f.failPuts = 1
	if _, _, p, err := a.Set(context.Background(), grace(5, 60), 0); err != nil || p {
		t.Fatalf("Set: %v %v", p, err)
	}
	blob, err := a.seal(grace(5, 60), 1)
	if err != nil {
		t.Fatal(err)
	}
	f.setStored(1, blob) // the relay did store it, only the answer was lost
	before := f.puts
	for i := 0; i < 5; i++ {
		a.Sync(context.Background())
	}
	g, v, p := a.Get()
	if !p || v != 1 || g != grace(5, 60) {
		t.Fatalf("a = %v v%d persisted=%v", g, v, p)
	}
	if n := f.puts - before; n > 1 {
		t.Fatalf("%d PUTs after the lost ack, want at most 1", n)
	}
}

// Verhalten: Ein App-Zeitlimit (abgebrochener Kontext) macht aus einer
// angewendeten Änderung keine verlorene Antwort: das PUT läuft zu Ende.
func TestSettingsSetPutSurvivesCanceledContext(t *testing.T) {
	f := newFakeSettingsRelay(t)
	s := f.newReplica(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, v, p, err := s.Set(ctx, grace(5, 60), 0)
	if err != nil || v != 1 || !p {
		t.Fatalf("Set = v%d persisted=%v err=%v, want stored at the relay", v, p, err)
	}
	if rv, _ := f.stored(); rv != 1 {
		t.Fatalf("relay version = %d", rv)
	}
}

// Verhalten: Fehler beim Relay werden je Art (401, 429, 5xx) einmal als Warnung
// geloggt, ohne URL; nach einem Erfolg wieder.
func TestSettingsRelayErrorsLoggedOncePerKind(t *testing.T) {
	f := newFakeSettingsRelay(t)
	var logs bytes.Buffer
	s := f.newReplica(slog.New(slog.NewTextHandler(&logs, nil)))
	warns := func() int { return strings.Count(logs.String(), "level=WARN") }
	f.failNextGets(2, http.StatusServiceUnavailable)
	s.Sync(context.Background())
	s.Sync(context.Background())
	if warns() != 1 {
		t.Fatalf("two 503: %d warnings, want 1:\n%s", warns(), logs.String())
	}
	f.failNextGets(1, http.StatusTooManyRequests)
	s.Sync(context.Background())
	if warns() != 2 {
		t.Fatalf("429 after 503: %d warnings, want 2:\n%s", warns(), logs.String())
	}
	f.failNextGets(1, http.StatusTooManyRequests)
	s.Sync(context.Background())
	if warns() != 2 {
		t.Fatalf("429 again: %d warnings, want 2", warns())
	}
	f.setStored(1, "x")
	s.Sync(context.Background()) // answer arrives (blob unreadable: its own warning)
	base := warns()
	f.failNextGets(1, http.StatusServiceUnavailable)
	s.Sync(context.Background())
	if warns() != base+1 {
		t.Fatalf("503 after a success: %d warnings, want %d:\n%s", warns(), base+1, logs.String())
	}
	if strings.Contains(logs.String(), "https://") || strings.Contains(logs.String(), f.srv.URL) {
		t.Fatalf("log shows the URL:\n%s", logs.String())
	}
}

// Verhalten: Fragen zwei Replikas in derselben Sekunde (gleiche Unterschrift),
// weist der Relay die zweite Anfrage als Wiederholung ab. Das ist normal: keine
// Warnung, die Einstellungen bleiben, der nächste Abgleich holt den Stand nach.
func TestSettingsReplicasAskingInTheSameSecondDoNotWarn(t *testing.T) {
	f := newFakeSettingsRelay(t)
	f.getSigs = map[string]bool{}
	now := time.Now()
	var logs bytes.Buffer
	replica := func() *Settings {
		rc := push.NewSettingsClient(push.SettingsConfig{RelayURL: f.srv.URL, ClusterID: testSettingsCluster,
			Report: f.key, Client: f.srv.Client(), Now: func() time.Time { return now }})
		return NewSettings(SettingsConfig{Remote: rc, SettingsKey: testSettingsKey, ClusterID: testSettingsCluster,
			Log: slog.New(slog.NewTextHandler(&logs, nil))})
	}
	a, b := replica(), replica()
	if _, _, _, err := a.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	a.Sync(context.Background())
	b.Sync(context.Background())
	if f.replays != 1 {
		t.Fatalf("relay saw %d replays, want 1", f.replays)
	}
	if strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("replayed GET logged a warning:\n%s", logs.String())
	}
	if b.Grace() != pulse.DefaultNodeGrace {
		t.Fatalf("Grace = %v, want it unchanged after a replayed GET", b.Grace())
	}
	now = now.Add(time.Second)
	b.Sync(context.Background())
	if b.Grace() != grace(5, 60) {
		t.Fatalf("Grace = %v, want the relay's value at the next sync", b.Grace())
	}
}

// Verhalten: Verliert eine Replika beim Speichern gegen eine andere und scheitert
// auch das Nachlesen (hier: ein 409 ohne Fehlercode), übernimmt sie den Stand des Relays
// beim nächsten Abgleich. Eine nur gemeldete Version gilt nicht als bekannt.
func TestSettingsConflictThenFailedGetAdoptsOnNextSync(t *testing.T) {
	f := newFakeSettingsRelay(t)
	a, b := f.newReplica(nil), f.newReplica(nil)
	if _, _, _, err := a.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatal(err)
	}
	f.failNextGets(1, http.StatusConflict)
	if _, _, _, err := b.Set(context.Background(), grace(9, 90), 0); !errors.Is(err, server.ErrSettingsConflict) {
		t.Fatalf("err = %v, want ErrSettingsConflict", err)
	}
	b.Sync(context.Background())
	if b.Grace() != grace(5, 60) {
		t.Fatalf("Grace = %v, want the relay's value after the next sync", b.Grace())
	}
}

// Verhalten: Höchstens 10 Änderungen je Minute und Replika; danach
// ErrSettingsRateLimited, ohne den Stand zu ändern, und nach der Minute wieder frei.
func TestSettingsSetRateLimited(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewSettings(SettingsConfig{Now: func() time.Time { return now }})
	var v int64
	for i := 0; i < 10; i++ {
		var err error
		_, v, _, err = s.Set(context.Background(), grace(2+i, 60), v)
		if err != nil {
			t.Fatalf("set %d: %v", i, err)
		}
	}
	_, v2, _, err := s.Set(context.Background(), grace(30, 60), v)
	if !errors.Is(err, server.ErrSettingsRateLimited) || v2 != v || s.Grace() != grace(11, 60) {
		t.Fatalf("11th set: err=%v version=%d grace=%v", err, v2, s.Grace())
	}
	now = now.Add(61 * time.Second)
	if _, _, _, err := s.Set(context.Background(), grace(30, 60), v); err != nil {
		t.Fatalf("after the minute: %v", err)
	}
}

// Verhalten: Ein Blob, der mit dem detail_key versiegelt ist (den auch die
// Geräte kennen), wird nicht angenommen; nur der aus push_key abgeleitete
// Einstellungs-Schlüssel gilt.
func TestSettingsBlobSealedWithDetailKeyRejected(t *testing.T) {
	f := newFakeSettingsRelay(t)
	detailKey := testKeys.Detail // what devices hold, same push_key
	forged, err := pushproto.SealNotice(detailKey, testSettingsCluster, "settings", []byte(`{"v":3,"j":4,"m":45}`))
	if err != nil {
		t.Fatal(err)
	}
	s := f.newReplica(nil)
	f.setStored(3, forged)
	s.Sync(context.Background())
	if s.Grace() != pulse.DefaultNodeGrace {
		t.Fatalf("Grace = %v, a blob under a device-known key must be ignored", s.Grace())
	}
}

func settingsAgentFixture(t *testing.T, f *fakeSettingsRelay) *Agent {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "push_key")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("0f", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pk, err := pushproto.ParsePushKey(strings.Repeat("0f", 32))
	if err != nil {
		t.Fatal(err)
	}
	keys := pushproto.Derive(pk)
	id := pushproto.ClusterID(keys.Report, keys.Subscribe)
	f.key = keys.Report
	blob, err := pushproto.SealNotice(keys.Settings, id, "settings", []byte(`{"v":3,"j":4,"m":45}`))
	if err != nil {
		t.Fatal(err)
	}
	f.setStored(3, blob)
	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Hour, GRPCAddr: freeAddr(t),
		PushKeyFile: keyFile, RelayURL: f.srv.URL})
	a.relayClient = f.srv.Client()
	return a
}

// Verhalten: Die erste Runde wartet (höchstens kurz) auf die Einstellungen vom
// Relay; sie läuft nicht mit den Standardfristen, wenn der Relay gleich antwortet.
func TestAgentFirstRoundWaitsForSettings(t *testing.T) {
	f := newFakeSettingsRelay(t)
	f.getDelay = 300 * time.Millisecond
	a := settingsAgentFixture(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := a.store.Get(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no first pulse")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if a.nodeGrace() != grace(4, 45) {
		t.Fatalf("first round ran with %v, want the relay's 4/45", a.nodeGrace())
	}
	cancel()
	<-done
}

// Verhalten: Antwortet der Relay nicht, startet die erste Runde nach der
// Schranke trotzdem (mit den Standardfristen).
func TestAgentFirstRoundNotBlockedBySlowRelay(t *testing.T) {
	f := newFakeSettingsRelay(t)
	f.getDelay = 3 * time.Second
	a := settingsAgentFixture(t, f)
	a.settingsWait = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := a.store.Get(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first round blocked by a slow relay")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

// Verhalten: Ein Blob unter einem Schlüssel, den der Relay aus report_key
// ableiten kann, wird verworfen.
func TestSettingsBlobUnderRelayDerivableKeyIgnored(t *testing.T) {
	f := newFakeSettingsRelay(t)
	relayKey, err := hkdf.Key(sha256.New, testKeys.Report[:], nil, "kube-pulse settings v1", 32)
	if err != nil {
		t.Fatal(err)
	}
	var k [32]byte
	copy(k[:], relayKey)
	forged, err := pushproto.SealNotice(k, testSettingsCluster, "settings", []byte(`{"v":3,"j":4,"m":45}`))
	if err != nil {
		t.Fatal(err)
	}
	s := f.newReplica(nil)
	f.setStored(3, forged)
	s.Sync(context.Background())
	if s.Grace() != pulse.DefaultNodeGrace {
		t.Fatalf("Grace = %v, a relay-forgeable blob must be ignored", s.Grace())
	}
}

// Verhalten: Ein unlesbarer Blob mit der höchsten Version sperrt das Setzen
// nicht; nur ein echter (lesbarer) Stand hebt die bekannte Relay-Version.
func TestSettingsUnreadableHugeVersionDoesNotLockSet(t *testing.T) {
	f := newFakeSettingsRelay(t)
	s := f.newReplica(nil)
	f.setStored(push.MaxSettingsVersion, "YWJj") // kein gültiges Siegel
	s.Sync(context.Background())
	f.setStored(0, "")
	if _, _, _, err := s.Set(context.Background(), grace(5, 60), 0); err != nil {
		t.Fatalf("Set after an unreadable huge version: %v", err)
	}
}
