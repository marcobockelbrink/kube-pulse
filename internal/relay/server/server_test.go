package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/releasefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/selfcheck"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

func newTest(t *testing.T) (*http.Server, string) {
	t.Helper()
	dir := t.TempDir()
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	return srv, dir
}

func TestHealthz(t *testing.T) {
	srv, _ := newTest(t)
	w := httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Fatalf("code=%d body=%q", w.Code, w.Body.String())
	}
}

func TestUnknownRouteIs404JSON(t *testing.T) {
	srv, _ := newTest(t)
	w := httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/images/x.jpg", nil))
	if w.Code != 404 || strings.TrimSpace(w.Body.String()) != `{"type":"about:blank","title":"Not Found","status":404,"error":"not_found"}` ||
		w.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("code=%d body=%q", w.Code, w.Body.String())
	}
}

func TestFeedbackRouteIsWired(t *testing.T) {
	srv, _ := newTest(t)
	w := httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/v1/feedback", nil))
	if w.Code != 405 {
		t.Fatalf("code=%d", w.Code)
	}
}

func TestServerTimeouts(t *testing.T) {
	srv, _ := newTest(t)
	if srv.ReadHeaderTimeout != 10*time.Second || srv.ReadTimeout != 60*time.Second || srv.WriteTimeout != 30*time.Second || srv.IdleTimeout != 60*time.Second {
		t.Fatalf("timeouts %v %v %v %v", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout)
	}
}

func TestCleanupRemovesOldFeedbackAndFiles(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	imgDir := filepath.Join(dir, "images")
	_ = os.Mkdir(imgDir, 0o700)
	_ = os.WriteFile(filepath.Join(imgDir, "old.jpg"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(imgDir, "new.jpg"), []byte("x"), 0o600)
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	_, _ = st.InsertFeedback(ctx, store.Feedback{CreatedAt: now.AddDate(0, 0, -366), Text: "alt", Images: []string{"old.jpg"}})
	_, _ = st.InsertFeedback(ctx, store.Feedback{CreatedAt: now.AddDate(0, 0, -1), Text: "neu", Images: []string{"new.jpg"}})
	if err := Cleanup(ctx, st, imgDir, now, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(imgDir, "old.jpg")); !os.IsNotExist(err) {
		t.Fatal("old image still there")
	}
	if _, err := os.Stat(filepath.Join(imgDir, "new.jpg")); err != nil {
		t.Fatal("new image removed")
	}
	l, _ := st.ListFeedback(ctx)
	if len(l) != 1 || l[0].Text != "neu" {
		t.Fatalf("left %+v", l)
	}
}

func TestNewFailsWithoutWritableData(t *testing.T) {
	ro := filepath.Join(t.TempDir(), "ro")
	_ = os.Mkdir(ro, 0o500)
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if _, _, err := New(Config{Listen: "127.0.0.1:0", DataDir: ro, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}); err == nil {
		t.Fatal("started on read-only data dir")
	}
	if _, _, err := New(Config{Listen: "127.0.0.1:0", DataDir: filepath.Join(ro, "missing"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}); err == nil {
		t.Fatal("started on missing data dir")
	}
}

func TestCleanupPurgesExportsAndOrphans(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	imgDir := filepath.Join(dir, "images")
	_ = os.Mkdir(imgDir, 0o700)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	old := now.Add(-2 * time.Hour)
	for _, n := range []string{"kept.jpg", "orphan-old.jpg", "orphan-new.jpg"} {
		_ = os.WriteFile(filepath.Join(imgDir, n), []byte("x"), 0o600)
	}
	_ = os.Chtimes(filepath.Join(imgDir, "orphan-old.jpg"), old, old)
	_ = os.Chtimes(filepath.Join(imgDir, "kept.jpg"), old, old)
	_ = os.Chtimes(filepath.Join(imgDir, "orphan-new.jpg"), now, now)
	_, _ = st.InsertFeedback(context.Background(), store.Feedback{CreatedAt: now, Text: "x", Images: []string{"kept.jpg"}})
	exp := filepath.Join(dir, "export", "7")
	_ = os.MkdirAll(exp, 0o700)
	_ = os.WriteFile(filepath.Join(exp, "a.jpg"), []byte("x"), 0o600)

	if err := Cleanup(context.Background(), st, imgDir, now, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(imgDir, "kept.jpg")); err != nil {
		t.Fatal("referenced image removed")
	}
	if _, err := os.Stat(filepath.Join(imgDir, "orphan-old.jpg")); !os.IsNotExist(err) {
		t.Fatal("old orphan kept")
	}
	if _, err := os.Stat(filepath.Join(imgDir, "orphan-new.jpg")); err != nil {
		t.Fatal("fresh orphan removed (could be an upload in flight)")
	}
	if _, err := os.Stat(filepath.Join(dir, "export", "7")); !os.IsNotExist(err) {
		t.Fatal("export not purged")
	}
}

func feedbackRequest(t *testing.T) *http.Request {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range map[string]string{"text": "hallo", "app_version": "1.0 (5)", "os_version": "27.2", "install_id": "3f2b8c1e-4d5a-4b6c-8d7e-9f0a1b2c3d4e"} {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	r := httptest.NewRequest("POST", "/v1/feedback", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.RemoteAddr = "192.0.2.9:1234"
	return r
}

const testCID = "0123456789abcdef0123456789abcdef"

func TestPushEndpointsUnavailableWithoutAPNs(t *testing.T) {
	var logs bytes.Buffer
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	for _, m := range []struct{ method, path string }{
		{"PUT", "/v1/subscriptions/" + testCID + "/" + testCID},
		{"DELETE", "/v1/subscriptions/" + testCID + "/" + testCID},
		{"POST", "/v1/clusters/" + testCID + "/status"},
	} {
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, httptest.NewRequest(m.method, m.path, strings.NewReader("{}")))
		if w.Code != 503 || strings.TrimSpace(w.Body.String()) != `{"type":"about:blank","title":"Service Unavailable","status":503,"error":"push_unavailable"}` {
			t.Fatalf("%s %s: code=%d body=%q", m.method, m.path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, feedbackRequest(t))
	if w.Code != 201 {
		t.Fatalf("feedback code=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(logs.String(), "push disabled: neither APNs nor FCM configured") {
		t.Fatalf("missing startup line: %s", logs.String())
	}
}

func TestPushRoutesWiredWithSender(t *testing.T) {
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Senders: deliver.Router{"ios": &deliver.Fake{}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/clusters/"+testCID+"/status", strings.NewReader(`{"replica":"0123456789abcdef","status":"red","time":"2026-12-09T10:00:00Z"}`))
	r.Header.Set("Content-Type", "application/json")
	srv.Handler.ServeHTTP(w, r)
	if w.Code != 404 || strings.TrimSpace(w.Body.String()) != `{"type":"about:blank","title":"Not Found","status":404,"error":"unknown_cluster"}` {
		t.Fatalf("code=%d body=%q", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, feedbackRequest(t))
	if w.Code != 201 {
		t.Fatalf("feedback code=%d", w.Code)
	}
}

func TestCleanupRemovesStaleClusters(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	imgDir := filepath.Join(dir, "images")
	_ = os.Mkdir(imgDir, 0o700)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	stale := strings.Repeat("a", 32)
	fresh := strings.Repeat("b", 32)
	for id, last := range map[string]time.Time{stale: now.AddDate(0, 0, -91), fresh: now.AddDate(0, 0, -89)} {
		if err := st.CreateCluster(ctx, store.Cluster{ID: id, ReportKey: []byte("r"), SubscribeKey: []byte("s"), LastReport: last}, 10); err != nil {
			t.Fatal(err)
		}
		if err := st.PutSubscription(ctx, store.Subscription{ClusterID: id, DeviceID: "d", Platform: "ios", Token: "aa"}, 50); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	if err := Cleanup(ctx, st, imgDir, now, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetCluster(ctx, stale); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale cluster kept: %v", err)
	}
	if l, _ := st.ListSubscriptions(ctx, stale); len(l) != 0 {
		t.Fatalf("stale subscriptions kept: %d", len(l))
	}
	if _, err := st.GetCluster(ctx, fresh); err != nil {
		t.Fatalf("fresh cluster removed: %v", err)
	}
	if strings.Contains(logs.String(), stale[:8]) {
		t.Fatalf("cleanup logged cluster id: %s", logs.String())
	}
}

func TestPushRoutesWiredWithOnlyFCM(t *testing.T) {
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Senders: deliver.Router{"android": &deliver.Fake{}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/clusters/"+testCID+"/status", strings.NewReader(`{"replica":"0123456789abcdef","status":"red","time":"2026-12-09T10:00:00Z"}`))
	r.Header.Set("Content-Type", "application/json")
	srv.Handler.ServeHTTP(w, r)
	if w.Code != 404 || !strings.Contains(w.Body.String(), `"error":"unknown_cluster"`) {
		t.Fatalf("push routes not wired with FCM only: code=%d body=%q", w.Code, w.Body.String())
	}
}

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *lockedBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *lockedBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// Mit öffentlicher Adresse prüft der Relay sich über diese Adresse selbst: Die
// Prüfung kommt über /healthz an und wird als eigene erkannt.
func TestSelfCheckReachesRelayThroughPublicURL(t *testing.T) {
	var handler atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := handler.Load().(http.Handler); ok {
			h.ServeHTTP(w, r)
			return
		}
		http.Error(w, "starting", http.StatusServiceUnavailable)
	}))
	t.Cleanup(ts.Close)
	var logs lockedBuf
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), PublicURL: ts.URL, selfCheckInterval: 20 * time.Millisecond,
		Senders: deliver.Router{"ios": &deliver.Fake{}}, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	handler.Store(srv.Handler)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(logs.String(), "relay reaches its own public address") {
		if time.Now().After(deadline) {
			t.Fatalf("self-check never succeeded:\n%s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(logs.String(), ts.URL) {
		t.Fatalf("log names the address:\n%s", logs.String())
	}
}

// Ohne öffentliche Adresse gibt /healthz auf eine Prüfung keinen Beleg.
func TestHealthzWithoutPublicURLDoesNotAnswerProbes(t *testing.T) {
	srv, _ := newTest(t)
	r := httptest.NewRequest("GET", "/healthz", nil)
	r.Header.Set("KP-Probe", strings.Repeat("a", 32))
	w := httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("KP-Probe-Reply") != "" {
		t.Fatalf("code=%d reply=%q", w.Code, w.Header().Get("KP-Probe-Reply"))
	}
}

func TestNewRejectsBadPublicURL(t *testing.T) {
	_, _, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), PublicURL: "relay.geheim.example",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err == nil {
		t.Fatal("accepted a public URL without scheme")
	}
	if strings.Contains(err.Error(), "geheim") {
		t.Fatalf("error names the value: %v", err)
	}
}

// Die Selbstprüfung muss beim Notifier ankommen: Ohne diese Verdrahtung liefe
// sie nur fürs Log und hielte keine Mitteilung zurück.
func TestNotifierIsToldWhenTheRelayIsBlind(t *testing.T) {
	self, err := selfcheck.New(selfcheck.Config{URL: "https://relay.example"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if c := notifierConfig(cfg, nil, time.Now, self); c.Blind == nil {
		t.Fatal("notifier does not ask the self-check")
	}
	if c := notifierConfig(cfg, nil, time.Now, nil); c.Blind != nil {
		t.Fatal("notifier asks a self-check that does not exist")
	}
}

func TestCVERouteOffIs404(t *testing.T) {
	srv, _ := newTest(t) // CVEEvery 0 = aus
	w := httptest.NewRecorder()
	srv.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/v1/cve/kubernetes", nil))
	if w.Code != 404 || !strings.Contains(w.Body.String(), `"not_found"`) {
		t.Fatalf("code=%d body=%q", w.Code, w.Body.String())
	}
}

func TestCVERouteServesMergedList(t *testing.T) {
	osv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"vulns":[{"id":"GHSA-x","aliases":["CVE-2030-0001"],"summary":"kubelet bug",
			"affected":[{"package":{"name":"k8s.io/kubernetes","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.30.1"}]}]}]}]}`))
	}))
	defer osv.Close()
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"CVE-2030-0002","summary":"kube-apiserver bug","content_text":"#### Affected Versions\n- kube-apiserver <= v1.30.4\n"}]}`))
	}))
	defer feed.Close()
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		CVEEvery: time.Hour, CVEOSVURL: osv.URL, CVEFeedURL: feed.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	deadline := time.Now().Add(5 * time.Second)
	for {
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/v1/cve/kubernetes", nil))
		if w.Code == 200 {
			b := w.Body.String()
			if !strings.Contains(b, `"CVE-2030-0001"`) || !strings.Contains(b, `"CVE-2030-0002"`) ||
				w.Header().Get("Cache-Control") != "public, max-age=3600" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("body=%s headers=%v", b, w.Header())
			}
			return
		}
		if w.Code != 503 || time.Now().After(deadline) {
			t.Fatalf("code=%d body=%q", w.Code, w.Body.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNewRejectsBadCVEURL(t *testing.T) {
	for _, u := range []string{"ftp://x", "api.osv.dev", "", "http://api.osv.dev/v1", "http://10.0.0.1/x", "http://localhost.evil.example/"} {
		_, _, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			CVEEvery: time.Hour, CVEOSVURL: u, CVEFeedURL: "https://kubernetes.io/feed.json"})
		if err == nil {
			t.Fatalf("osv url %q accepted", u)
		}
	}
}

// Verhalten: Quellen gehen nur über https; http nur an die eigene Maschine
// (Tests, lokaler Spiegel).
func TestCheckSourceURL(t *testing.T) {
	for _, u := range []string{"https://api.osv.dev/v1/query", "http://127.0.0.1:8080/x", "http://[::1]:9/x", "http://localhost:1/feed.json"} {
		if err := checkSourceURL(u); err != nil {
			t.Errorf("%q rejected: %v", u, err)
		}
	}
	for _, u := range []string{"http://api.osv.dev/v1", "http://10.0.0.1/x", "http://localhost.evil.example/", "http://127.0.0.1.nip.io/", "https://", "ftp://x"} {
		if err := checkSourceURL(u); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}

// Verhalten: Der Relay liefert die Versionsliste aus; ausgeschaltet 404, vor
// dem ersten Abruf 503 mit eigenem Fehlercode.
func TestReleasesRoute(t *testing.T) {
	get := func(h http.Handler) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", releasefeed.Route, nil))
		return w
	}
	off, _ := newTest(t)
	if w := get(off.Handler); w.Code != 404 {
		t.Fatalf("off: code=%d", w.Code)
	}
	var ready atomic.Bool
	release := make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			<-release
		}
		http.ServeFile(w, r, "../releasefeed/testdata"+r.URL.Path)
	}))
	defer src.Close()
	defer open() // sonst wartet src.Close nach einem Fehlschlag
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ReleasesEvery: time.Hour, ReleaseScheduleURL: src.URL + "/schedule.yaml", ReleaseEOLURL: src.URL + "/eol.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	if w := get(srv.Handler); w.Code != 503 || !strings.Contains(w.Body.String(), releasefeed.ErrorCode) {
		t.Fatalf("before the first list: code=%d body=%q", w.Code, w.Body.String())
	}
	ready.Store(true)
	open()
	deadline := time.Now().Add(5 * time.Second)
	w := get(srv.Handler)
	for ; w.Code == 503 && time.Now().Before(deadline); w = get(srv.Handler) {
		time.Sleep(20 * time.Millisecond)
	}
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"release":"1.34","latest":"1.34.13","eol":"2026-10-27"`) || w.Header().Get("ETag") == "" {
		t.Fatalf("code=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}
}

func TestNewRejectsBadReleaseURL(t *testing.T) {
	if _, _, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ReleasesEvery: time.Hour, ReleaseScheduleURL: "http://example.org/s.yaml", ReleaseEOLURL: releasefeed.DefaultEOLURL}); err == nil {
		t.Fatal("http source accepted")
	}
}
