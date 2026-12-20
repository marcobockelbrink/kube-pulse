package pushapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/push"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/apns"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/notify"
	"github.com/kubemobadmin/kube-pulse/internal/relay/pushapi"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// recorder merkt die Antwortcodes der Statusmeldungen.
type recorder struct{ ch chan int }

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) { w.code = c; w.ResponseWriter.WriteHeader(c) }

func (rec *recorder) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, code: 200}
		h.ServeHTTP(sw, r)
		if r.Method == http.MethodPost {
			rec.ch <- sw.code
		}
	})
}

func (rec *recorder) next(t *testing.T) int {
	t.Helper()
	select {
	case c := <-rec.ch:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("no status report reached the relay")
		return 0
	}
}

// Verhalten (Ende zu Ende): Der echte Reporter des Agents meldet sich beim
// echten Relay-Handler an (404 unknown_cluster, dann mit Schlüsseln 200); ein
// mit subscribe_key angemeldetes Gerät bekommt danach den roten Push mit
// cluster_id, Status, entschlüsselbaren Details und collapse-id.
func TestEndToEndAgentToPush(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now } // Agent und Relay teilen die Uhr
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	fake := &deliver.Fake{}
	n := notify.New(notify.Config{Store: st, Sender: fake, Now: clock, Log: log})
	h := &pushapi.Handler{
		Store: st, Notifier: n, Now: clock, Log: log,
		NewPerIP:    ratelimit.NewDaily(10, 1000, clock),
		MaxClusters: 100, MaxDevices: 50,
	}
	rec := &recorder{ch: make(chan int, 8)}
	srv := httptest.NewTLSServer(rec.wrap(h))
	t.Cleanup(srv.Close)

	var pk [32]byte
	for i := range pk {
		pk[i] = byte(i + 1)
	}
	keys := pushproto.Derive(pk)
	cid := pushproto.ClusterID(keys.Report, keys.Subscribe)

	rep := push.NewReporter(push.ReporterConfig{
		RelayURL: srv.URL, ClusterID: cid, Keys: keys, Replica: push.Replica("pod-0"),
		Client: srv.Client(), Now: clock, Heartbeat: time.Hour, Log: log,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rep.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	rep.Observe(pulse.Pulse{Status: pulse.StatusRed, NodesTotal: 3, NodesReady: 2,
		NotReadyNodes: []pulse.NotReadyNode{{Name: "node-a", State: pulse.NodeNotReady}}})
	if c := rec.next(t); c != http.StatusNotFound {
		t.Fatalf("first report: %d, want 404 unknown_cluster", c)
	}
	if c := rec.next(t); c != http.StatusOK {
		t.Fatalf("report with keys: %d, want 200", c)
	}
	if _, err := st.GetCluster(ctx, cid); err != nil {
		t.Fatalf("cluster not registered: %v", err)
	}

	// Anmeldung wie die App: PUT, unterschrieben mit subscribe_key.
	devToken := "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
	body, _ := json.Marshal(pushproto.Subscription{Platform: "ios", Token: devToken, Environment: "production", Red: true, Details: true})
	path := "/v1/subscriptions/" + cid + "/00112233445566778899aabbccddeeff"
	req, _ := http.NewRequest(http.MethodPut, srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(pushproto.HeaderTimestamp, strconv.FormatInt(now.Unix(), 10))
	req.Header.Set(pushproto.HeaderSignature, pushproto.Sign(keys.Subscribe[:], http.MethodPut, path, now.Unix(), body))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe: %d", resp.StatusCode)
	}

	n.Tick(ctx) // wertet den geweckten Cluster aus (wie Run)
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("pushes = %d, want 1", len(calls))
	}
	c := calls[0]
	if c.Platform != "ios" || c.Token != devToken || c.Message.ClusterID != cid {
		t.Fatalf("call = %+v", c)
	}
	var p struct {
		APS struct {
			Alert struct {
				LocKey string `json:"loc-key"`
			} `json:"alert"`
			Mutable int `json:"mutable-content"`
		} `json:"aps"`
		CID string `json:"cid"`
		ST  string `json:"st"`
		D   string `json:"d"`
	}
	if err := json.Unmarshal(apns.Payload(c.Message.ClusterID, c.Message.Status, c.Message.Details), &p); err != nil {
		t.Fatal(err)
	}
	if p.CID != cid || p.ST != "red" || p.APS.Alert.LocKey != "push.generic" || p.APS.Mutable != 1 {
		t.Fatalf("message = %+v", c.Message)
	}
	d, err := pushproto.OpenDetails(keys.Detail, cid, p.D)
	if err != nil {
		t.Fatalf("details: %v", err)
	}
	if d.NodesNotReady != 1 || len(d.Names) != 1 || d.Names[0] != "node-a" {
		t.Fatalf("details = %+v", d)
	}
}

// Verhalten (Ende zu Ende): Der echte Reporter meldet sich beim Beenden beim
// echten Relay-Handler ab; der Cluster gilt danach als abgemeldet, die letzte
// Meldung bleibt stehen.
func TestEndToEndAgentSignsOff(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	n := notify.New(notify.Config{Store: st, Sender: &deliver.Fake{}, Now: clock, Log: log})
	h := &pushapi.Handler{
		Store: st, Notifier: n, Now: clock, Log: log,
		NewPerIP:    ratelimit.NewDaily(10, 1000, clock),
		MaxClusters: 100, MaxDevices: 50,
	}
	rec := &recorder{ch: make(chan int, 8)}
	srv := httptest.NewTLSServer(rec.wrap(h))
	t.Cleanup(srv.Close)

	var pk [32]byte
	for i := range pk {
		pk[i] = byte(i + 7)
	}
	keys := pushproto.Derive(pk)
	cid := pushproto.ClusterID(keys.Report, keys.Subscribe)
	rep := push.NewReporter(push.ReporterConfig{
		RelayURL: srv.URL, ClusterID: cid, Keys: keys, Replica: push.Replica("pod-0"),
		Client: srv.Client(), Now: clock, Heartbeat: time.Hour, Log: log,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rep.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	rep.Observe(pulse.Pulse{Status: pulse.StatusGreen})
	for _, want := range []int{http.StatusNotFound, http.StatusOK} { // Erstkontakt
		if c := rec.next(t); c != want {
			t.Fatalf("report: %d, want %d", c, want)
		}
	}
	rep.Observe(pulse.Pulse{Status: pulse.StatusYellow}) // kommt an: die erste Meldung ist bestätigt
	if c := rec.next(t); c != http.StatusOK {
		t.Fatalf("second report: %d", c)
	}
	cancel()
	if c := rec.next(t); c != http.StatusOK {
		t.Fatalf("sign-off: %d, want 200", c)
	}
	<-done
	c, err := st.GetCluster(context.Background(), cid)
	if err != nil || !c.SignedOff.Equal(now) || !c.LastReport.Equal(now) {
		t.Fatalf("cluster = %+v, %v; want signed off", c, err)
	}
}
