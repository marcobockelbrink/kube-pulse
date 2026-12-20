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

var testDetailKey = [32]byte{7}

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
	puts     int
}

func newFakeSettingsRelay(t *testing.T) *fakeSettingsRelay {
	f := &fakeSettingsRelay{key: [32]byte{1}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSettingsRelay) handle(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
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

func (f *fakeSettingsRelay) setStored(v int64, blob string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ver, f.blob = v, blob
}

// newReplica is one agent replica's settings against the fake relay.
func (f *fakeSettingsRelay) newReplica(log *slog.Logger) *Settings {
	rc := push.NewSettingsClient(push.SettingsConfig{RelayURL: f.srv.URL, ClusterID: testSettingsCluster, Report: f.key, Client: f.srv.Client()})
	return NewSettings(SettingsConfig{Remote: rc, DetailKey: testDetailKey, ClusterID: testSettingsCluster, Log: log})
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
	plain, err := pushproto.OpenNotice(testDetailKey, testSettingsCluster, "settings", blob)
	if err != nil {
		t.Fatalf("blob does not open with detail key and AAD cluster/settings: %v", err)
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
	outOfRange, err := pushproto.SealNotice(testDetailKey, testSettingsCluster, "settings", []byte(`{"v":3,"j":1,"m":9999}`))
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
	old, _ := pushproto.SealNotice(testDetailKey, testSettingsCluster, "settings", []byte(`{"v":1,"j":3,"m":30}`))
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
	blob, err := pushproto.SealNotice(keys.Detail, id, "settings", []byte(`{"v":3,"j":4,"m":45}`))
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
