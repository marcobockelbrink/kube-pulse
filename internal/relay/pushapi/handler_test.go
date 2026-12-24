package pushapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/notify"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	device  = "00112233445566778899aabbccddeeff"
	device2 = "ffeeddccbbaa99887766554433221100"
	replica = "0123456789abcdef"
	token   = "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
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

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type env struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	clock *clock
	fake  *deliver.Fake
	n     *notify.Notifier
	h     *Handler
	logs  *syncBuf
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	logs := &syncBuf{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	fake := &deliver.Fake{}
	n := notify.New(notify.Config{Store: st, Sender: fake, Now: c.Now, Log: log})
	h := &Handler{
		Store: st, Notifier: n, Now: c.Now, Log: log,
		NewPerIP:    ratelimit.NewDaily(10, 1000, c.Now),
		MaxClusters: 100000, MaxDevices: 50,
	}
	return &env{t: t, ctx: context.Background(), st: st, clock: c, fake: fake, n: n, h: h, logs: logs}
}

// keysFor leitet die Schlüssel eines Clusters aus einem Test-push_key ab.
func keysFor(seed byte) (pushproto.Keys, string) {
	var pk [32]byte
	for i := range pk {
		pk[i] = seed + byte(i)
	}
	k := pushproto.Derive(pk)
	return k, pushproto.ClusterID(k.Report, k.Subscribe)
}

type req struct {
	method, path string
	body         []byte
	key          []byte // nil: keine Unterschrift
	signedPath   string // "" = path
	ts           time.Time
	ip           string
	contentType  string
	headers      map[string]string // zusätzliche Kopfzeilen (nicht unterschrieben)
}

func (e *env) do(r req) *httptest.ResponseRecorder {
	e.t.Helper()
	hr := httptest.NewRequest(r.method, r.path, bytes.NewReader(r.body))
	if r.contentType == "" {
		r.contentType = "application/json"
	}
	hr.Header.Set("Content-Type", r.contentType)
	for k, v := range r.headers {
		hr.Header.Set(k, v)
	}
	if r.ip == "" {
		r.ip = "192.0.2.1"
	}
	hr.RemoteAddr = r.ip + ":40000"
	if r.key != nil {
		ts := r.ts
		if ts.IsZero() {
			ts = e.clock.Now()
		}
		sp := r.signedPath
		if sp == "" {
			sp = r.path
		}
		hr.Header.Set(pushproto.HeaderTimestamp, strconv.FormatInt(ts.Unix(), 10))
		hr.Header.Set(pushproto.HeaderSignature, pushproto.Sign(r.key, r.method, sp, ts.Unix(), r.body))
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, hr)
	return w
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func statusBody(t *testing.T, status string, k *pushproto.Keys) []byte {
	r := pushproto.StatusReport{Replica: replica, Status: status, Time: "2026-12-09T10:00:00Z"}
	if k != nil {
		r.Keys = &pushproto.ReportKeys{
			Report:    base64.StdEncoding.EncodeToString(k.Report[:]),
			Subscribe: base64.StdEncoding.EncodeToString(k.Subscribe[:]),
		}
	}
	return mustJSON(t, r)
}

func statusPath(cid string) string { return "/v1/clusters/" + cid + "/status" }
func subPath(cid, dev string) string {
	return "/v1/subscriptions/" + cid + "/" + dev
}

func subBody(t *testing.T, env string) []byte {
	return mustJSON(t, pushproto.Subscription{Platform: "ios", Token: token, Environment: env, Red: true, Details: true})
}

// register legt den Cluster per Erstkontakt an.
func (e *env) register(seed byte, ip string) (pushproto.Keys, string) {
	e.t.Helper()
	k, cid := keysFor(seed)
	w := e.do(req{method: "POST", path: statusPath(cid), body: statusBody(e.t, "green", &k), key: k.Report[:], ip: ip})
	if w.Code != 200 {
		e.t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	return k, cid
}

func wantErr(t *testing.T, w *httptest.ResponseRecorder, code int, errCode string) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("code=%d want %d body=%s", w.Code, code, w.Body.String())
	}
	// RFC 9457 Problem Details; "error" bleibt als Erweiterung für bestehende Clients.
	var got struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Status int    `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Error != errCode {
		t.Fatalf("body=%s want error %q", w.Body.String(), errCode)
	}
	if got.Type != "about:blank" || got.Title != http.StatusText(code) || got.Status != code {
		t.Fatalf("not a problem document: %s", w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type %q", ct)
	}
}

func wantOK(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}

func (e *env) subs(cid string) []store.Subscription {
	e.t.Helper()
	l, err := e.st.ListSubscriptions(e.ctx, cid)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

func TestSubscribeNeedsValidSignature(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	p := subPath(cid, device)
	wantErr(t, e.do(req{method: "PUT", path: p, body: subBody(t, "production")}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "PUT", path: p, body: subBody(t, "production"), key: k.Report[:]}), 401, "bad_signature")
	other, _ := keysFor(9)
	wantErr(t, e.do(req{method: "PUT", path: p, body: subBody(t, "production"), key: other.Subscribe[:]}), 401, "bad_signature")
	if n := len(e.subs(cid)); n != 0 {
		t.Fatalf("subscriptions after bad signatures: %d", n)
	}
	wantOK(t, e.do(req{method: "PUT", path: p, body: subBody(t, "production"), key: k.Subscribe[:]}))
	l := e.subs(cid)
	if len(l) != 1 || l[0].DeviceID != device || l[0].Token != token || l[0].Platform != "ios" || !l[0].Red || l[0].Yellow || !l[0].Details {
		t.Fatalf("stored %+v", l)
	}
	// DELETE: unterschrieben, idempotent.
	wantErr(t, e.do(req{method: "DELETE", path: p}), 401, "bad_signature")
	wantOK(t, e.do(req{method: "DELETE", path: p, key: k.Subscribe[:]}))
	e.clock.Add(time.Second) // neue Anfrage, keine Wiederholung derselben
	wantOK(t, e.do(req{method: "DELETE", path: p, key: k.Subscribe[:]}))
	if n := len(e.subs(cid)); n != 0 {
		t.Fatalf("subscriptions after delete: %d", n)
	}
}

func TestSubscribeReplayAfter6MinRejected(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	signedAt := e.clock.Now()
	r := req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:], ts: signedAt}
	wantOK(t, e.do(r))
	e.clock.Add(4 * time.Minute)
	wantErr(t, e.do(r), 409, "replayed") // innerhalb ±300 s: schon verbraucht
	e.clock.Add(2 * time.Minute)
	wantErr(t, e.do(r), 401, "bad_signature")
	// Zukunft ebenso
	r.ts = e.clock.Now().Add(6 * time.Minute)
	wantErr(t, e.do(r), 401, "bad_signature")
}

func TestSubscribeSignatureBoundToDevicePath(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device2), signedPath: subPath(cid, device),
		body: subBody(t, "production"), key: k.Subscribe[:]}), 401, "bad_signature")
	// DELETE-Unterschrift gilt nicht für PUT
	wantErr(t, e.do(req{method: "DELETE", path: subPath(cid, device2), signedPath: subPath(cid, device), key: k.Subscribe[:]}), 401, "bad_signature")
	if n := len(e.subs(cid)); n != 0 {
		t.Fatalf("stored %d", n)
	}
}

func TestSubscribeOnlyProduction(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for _, env := range []string{"sandbox", "development", ""} {
		wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, env), key: k.Subscribe[:]}), 400, "unsupported_environment")
	}
	if n := len(e.subs(cid)); n != 0 {
		t.Fatalf("stored %d", n)
	}
}

func TestSubscribeUnknownCluster404(t *testing.T) {
	e := newEnv(t)
	k, cid := keysFor(1)
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}), 404, "unknown_cluster")
	wantErr(t, e.do(req{method: "DELETE", path: subPath(cid, device), key: k.Subscribe[:]}), 404, "unknown_cluster")
}

func TestSubscribeValidation(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	put := func(body []byte) *httptest.ResponseRecorder {
		return e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]})
	}
	for name, body := range map[string]string{
		"platform":   `{"platform":"windows","token":"` + token + `","environment":"production"}`,
		"short":      `{"platform":"ios","token":"abcd","environment":"production"}`,
		"long":       `{"platform":"ios","token":"` + strings.Repeat("a", 202) + `","environment":"production"}`,
		"nothex":     `{"platform":"ios","token":"` + strings.Repeat("z", 64) + `","environment":"production"}`,
		"unknown":    `{"platform":"ios","token":"` + token + `","environment":"production","x":1}`,
		"two":        `{"platform":"ios","token":"` + token + `","environment":"production"}{}`,
		"wrong type": `{"platform":"ios","token":"` + token + `","environment":"production","red":"yes"}`,
		"not json":   `nope`,
	} {
		w := put([]byte(body))
		if w.Code != 400 {
			t.Fatalf("%s: code=%d %s", name, w.Code, w.Body.String())
		}
	}
	// Pfad
	for _, p := range []string{subPath(strings.ToUpper(cid), device), subPath(cid, "xyz"), subPath(cid[:30], device)} {
		wantErr(t, e.do(req{method: "PUT", path: p, body: subBody(t, "production"), key: k.Subscribe[:]}), 400, "invalid_field")
	}
	// Content-Type
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:], contentType: "text/plain"}), 400, "invalid_field")
	// zu groß
	big := []byte(`{"platform":"ios","token":"` + token + `","environment":"production","pad":"` + strings.Repeat("x", 5000) + `"}`)
	wantErr(t, put(big), 413, "too_large")
}

func TestSubscribeTooManyDevices(t *testing.T) {
	e := newEnv(t)
	e.h.MaxDevices = 2
	k, cid := e.register(1, "")
	for i := 0; i < 2; i++ {
		wantOK(t, e.do(req{method: "PUT", path: subPath(cid, fmt.Sprintf("%032x", i)), body: subBody(t, "production"), key: k.Subscribe[:]}))
	}
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, fmt.Sprintf("%032x", 7)), body: subBody(t, "production"), key: k.Subscribe[:]}), 409, "too_many_devices")
	// Vorhandenes Gerät darf sich weiter aktualisieren.
	e.clock.Add(time.Second)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, fmt.Sprintf("%032x", 1)), body: subBody(t, "production"), key: k.Subscribe[:]}))
}

func TestStatusFirstContactWithKeys(t *testing.T) {
	e := newEnv(t)
	k, cid := keysFor(1)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", nil), key: k.Report[:]}), 404, "unknown_cluster")
	if _, err := e.st.GetCluster(e.ctx, cid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cluster created without keys: %v", err)
	}
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", &k), key: k.Report[:]}))
	c, err := e.st.GetCluster(e.ctx, cid)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.ReportKey, k.Report[:]) || !bytes.Equal(c.SubscribeKey, k.Subscribe[:]) || !c.LastReport.Equal(e.clock.Now()) {
		t.Fatalf("stored %+v", c)
	}
	// Folgemeldungen ohne keys
	e.clock.Add(time.Minute)
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", nil), key: k.Report[:]}))
	if c, _ := e.st.GetCluster(e.ctx, cid); !c.LastReport.Equal(e.clock.Now()) {
		t.Fatalf("not touched: %v", c.LastReport)
	}
	// Meldung erreicht den Notifier: Gerät anmelden, auswerten → Push rot.
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
	e.n.Tick(e.ctx)
	if calls := e.fake.Calls(); len(calls) != 1 || calls[0].Token != token || calls[0].Message.Status != "red" {
		t.Fatalf("calls %+v", calls)
	}
	// Unterschrift mit falschem Schlüssel beim Erstkontakt
	k2, cid2 := keysFor(2)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid2), body: statusBody(t, "red", &k2), key: k2.Subscribe[:]}), 401, "bad_signature")
	if _, err := e.st.GetCluster(e.ctx, cid2); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cluster created with bad signature")
	}
}

func TestStatusForeignIDWithOwnKeysRejected(t *testing.T) {
	e := newEnv(t)
	own, ownID := keysFor(1)
	_, foreignID := keysFor(2)
	w := e.do(req{method: "POST", path: statusPath(foreignID), body: statusBody(t, "red", &own), key: own.Report[:]})
	wantErr(t, w, 401, "bad_signature")
	for _, id := range []string{foreignID, ownID} {
		if _, err := e.st.GetCluster(e.ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("cluster %s created: %v", id[:8], err)
		}
	}
	// Auch wenn der fremde Cluster existiert, zählen nur seine Schlüssel.
	_, fid := e.register(2, "")
	wantErr(t, e.do(req{method: "POST", path: statusPath(fid), body: statusBody(t, "red", &own), key: own.Report[:]}), 401, "bad_signature")
	// Ungültige keys (falsche Länge / kein Base64)
	bad := []byte(`{"replica":"` + replica + `","status":"red","time":"2026-12-09T10:00:00Z","keys":{"report":"AAAA","subscribe":"AAAA"}}`)
	wantErr(t, e.do(req{method: "POST", path: statusPath(ownID), body: bad, key: own.Report[:]}), 401, "bad_signature")
}

func TestStatusIgnoresKeysForKnownCluster(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	evil, _ := keysFor(7)
	// richtig unterschrieben, aber mit fremden keys: angenommen, keys ignoriert
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", &evil), key: k.Report[:]}))
	// mit fremdem Schlüssel unterschrieben und fremden keys: abgelehnt
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", &evil), key: evil.Report[:]}), 401, "bad_signature")
	c, err := e.st.GetCluster(e.ctx, cid)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.ReportKey, k.Report[:]) || !bytes.Equal(c.SubscribeKey, k.Subscribe[:]) {
		t.Fatal("stored keys replaced")
	}
}

func TestStatusValidation(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for name, body := range map[string]string{
		"status":  `{"replica":"` + replica + `","status":"blue","time":"2026-12-09T10:00:00Z"}`,
		"replica": `{"replica":"0123","status":"red","time":"2026-12-09T10:00:00Z"}`,
		"upper":   `{"replica":"0123456789ABCDEF","status":"red","time":"2026-12-09T10:00:00Z"}`,
		"time":    `{"replica":"` + replica + `","status":"red","time":"gestern"}`,
		"details": `{"replica":"` + replica + `","status":"red","time":"2026-12-09T10:00:00Z","details":"%%%"}`,
		"unknown": `{"replica":"` + replica + `","status":"red","time":"2026-12-09T10:00:00Z","x":1}`,
	} {
		wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: []byte(body), key: k.Report[:]}), 400, "invalid_field")
		_ = name
	}
	wantErr(t, e.do(req{method: "POST", path: statusPath("nothex"), body: statusBody(t, "red", nil), key: k.Report[:]}), 400, "invalid_field")
}

func TestStatusDetailsTooLong(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	mk := func(n int) []byte {
		d := base64.StdEncoding.EncodeToString(make([]byte, n))
		return mustJSON(t, pushproto.StatusReport{Replica: replica, Status: "red", Time: "2026-12-09T10:00:00Z", Details: d})
	}
	// 1536 Byte → 2048 Zeichen: gerade erlaubt; 1539 → 2052: zu lang
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: mk(1536), key: k.Report[:]}))
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: mk(1539), key: k.Report[:]}), 400, "invalid_field")
}

func TestStatusRateLimitPerCluster(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "") // Meldung 1
	send := func() *httptest.ResponseRecorder {
		return e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", nil), key: k.Report[:]})
	}
	for i := 2; i <= 60; i++ {
		e.clock.Add(30 * time.Second)
		wantOK(t, send())
	}
	e.clock.Add(30 * time.Second)
	w := send()
	wantErr(t, w, 429, "rate_limited")
	// Die älteste Meldung (Erstkontakt) fällt in 30 Minuten aus dem Fenster.
	if ra := w.Header().Get("Retry-After"); ra != "1800" {
		t.Fatalf("Retry-After %q, want 1800", ra)
	}
	// Fremde ohne gültige Unterschrift verbrauchen kein Kontingent – und
	// bekommen 401, nicht 429.
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", nil)}), 401, "bad_signature")
	// Rollierend: nach Ablauf der ersten Meldung (vor 1 h) wieder frei.
	e.clock.Add(30 * time.Minute) // jetzt genau 1 h nach Meldung 1
	wantOK(t, send())
	e.clock.Add(time.Second)
	wantErr(t, send(), 429, "rate_limited")
	// anderer Cluster unberührt
	k2, cid2 := e.register(2, "")
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid2), body: statusBody(t, "green", nil), key: k2.Report[:]}))
	if !strings.Contains(e.logs.String(), "rate limited") {
		t.Fatalf("drop not logged: %s", e.logs.String())
	}
}

func TestNewClustersPerIPLimit(t *testing.T) {
	e := newEnv(t)
	// ungültige Versuche verbrauchen nichts
	for i := 0; i < 20; i++ {
		k, _ := keysFor(byte(100 + i))
		_, foreign := keysFor(byte(200 - i))
		wantErr(t, e.do(req{method: "POST", path: statusPath(foreign), body: statusBody(t, "green", &k), key: k.Report[:], ip: "198.51.100.7"}), 401, "bad_signature")
	}
	for i := 0; i < 10; i++ {
		e.register(byte(i*3), "198.51.100.7")
	}
	k, cid := keysFor(77)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", &k), key: k.Report[:], ip: "198.51.100.7"}), 429, "rate_limited")
	if _, err := e.st.GetCluster(e.ctx, cid); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cluster created over limit")
	}
	// Bekannte Cluster derselben Adresse melden weiter.
	k0, cid0 := keysFor(0)
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid0), body: statusBody(t, "red", nil), key: k0.Report[:], ip: "198.51.100.7"}))
	// andere Adresse: erlaubt
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", &k), key: k.Report[:], ip: "198.51.100.8"}))
	// nächster Tag: wieder frei
	e.clock.Add(24 * time.Hour)
	e.register(78, "198.51.100.7")
}

func TestNewClustersGlobalLimit(t *testing.T) {
	e := newEnv(t)
	e.h.MaxClusters = 1
	e.register(1, "")
	k, cid := keysFor(2)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", &k), key: k.Report[:]}), 503, "push_unavailable")
}

func TestWakeAfterSubscribe(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", nil), key: k.Report[:]}))
	e.n.Tick(e.ctx)
	if n := len(e.fake.Calls()); n != 0 {
		t.Fatalf("pushed without subscriber: %d", n)
	}
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
	e.n.Tick(e.ctx) // keine neue Meldung – nur das Wecken der Anmeldung
	if calls := e.fake.Calls(); len(calls) != 1 || calls[0].Message.Status != "red" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestPushEndpointsUnavailable(t *testing.T) {
	mux := http.NewServeMux()
	Unavailable(mux)
	_, cid := keysFor(1)
	for _, m := range []struct{ method, path string }{
		{"PUT", subPath(cid, device)}, {"DELETE", subPath(cid, device)}, {"POST", statusPath(cid)},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(m.method, m.path, strings.NewReader("{}")))
		wantErr(t, w, 503, "push_unavailable")
	}
}

func TestPushLogsWithoutSecrets(t *testing.T) {
	e := newEnv(t)
	e.h.MaxDevices = 1
	k, cid := e.register(1, "")
	ts := e.clock.Now().Unix()
	body := subBody(t, "production")
	sig := pushproto.Sign(k.Subscribe[:], "PUT", subPath(cid, device), ts, body)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]}))
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device2), body: body, key: k.Subscribe[:]}), 409, "too_many_devices")
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device2), body: body}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "sandbox"), key: k.Subscribe[:]}), 400, "unsupported_environment")
	details := base64.StdEncoding.EncodeToString([]byte("geheime-details-xyz"))
	rb := mustJSON(t, pushproto.StatusReport{Replica: replica, Status: "red", Time: "2026-12-09T10:00:00Z", Details: details})
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: rb, key: k.Report[:]}))
	_, foreign := keysFor(5)
	wantErr(t, e.do(req{method: "POST", path: statusPath(foreign), body: statusBody(t, "red", &k), key: k.Report[:]}), 401, "bad_signature")
	e.n.Tick(e.ctx)

	logs := e.logs.String()
	if logs == "" {
		t.Fatal("no logs at all")
	}
	for name, secret := range map[string]string{
		"token":             token,
		"cluster_id":        cid,
		"foreign id":        foreign,
		"device":            device,
		"device2":           device2,
		"signature":         sig,
		"report key hex":    hex.EncodeToString(k.Report[:]),
		"report key b64":    base64.StdEncoding.EncodeToString(k.Report[:]),
		"subscribe key":     base64.StdEncoding.EncodeToString(k.Subscribe[:]),
		"subscribe hex":     hex.EncodeToString(k.Subscribe[:]),
		"details":           details,
		"replica":           replica,
		"token prefix (16)": token[:16],
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("log contains %s:\n%s", name, logs)
		}
	}
	if !strings.Contains(logs, cid[:8]) {
		t.Errorf("log lacks short cluster id:\n%s", logs)
	}
}

// manualTimer ersetzt time.AfterFunc: der Test löst die Sammelzeile selbst aus.
type manualTimer struct {
	mu    sync.Mutex
	armed []func()
}

func (m *manualTimer) afterFunc(_ time.Duration, f func()) {
	m.mu.Lock()
	m.armed = append(m.armed, f)
	m.mu.Unlock()
}

func (m *manualTimer) fire(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	fs := m.armed
	m.armed = nil
	m.mu.Unlock()
	if len(fs) != 1 {
		t.Fatalf("armed timers = %d, want 1", len(fs))
	}
	fs[0]()
}

func countLines(logs, substr string) int {
	n := 0
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, substr) {
			n++
		}
	}
	return n
}

// Verhalten: Eine Flut abgewiesener Anfragen erzeugt keine Info-Zeile je
// Anfrage, sondern höchstens eine Sammelzeile je Code und Minute; die letzte
// Sammelzeile kommt auch ohne weitere Anfrage (Timer).
func TestRejectionsLoggedAggregated(t *testing.T) {
	e := newEnv(t)
	timer := &manualTimer{}
	e.h.rejects.afterFunc = timer.afterFunc
	k, cid := e.register(1, "")
	for i := 0; i < 50; i++ {
		wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Report[:], ip: "198.51.100.1"}), 401, "bad_signature")
		wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: []byte("{"), key: k.Subscribe[:], ip: "198.51.100.2"}), 400, "invalid_field")
	}
	if n := countLines(e.logs.String(), "push rejected"); n != 0 {
		t.Fatalf("%d rejection lines before the summary:\n%s", n, e.logs.String())
	}
	timer.fire(t)
	logs := e.logs.String()
	if countLines(logs, "push rejected") != 2 ||
		countLines(logs, "code=bad_signature count=50") != 1 || countLines(logs, "code=invalid_field count=50") != 1 {
		t.Fatalf("want one summary line per code:\n%s", logs)
	}
	// Nächste Runde: wieder genau ein Timer, wieder eine Zeile.
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Report[:], ip: "198.51.100.1"}), 401, "bad_signature")
	timer.fire(t)
	if n := countLines(e.logs.String(), "code=bad_signature count=1"); n != 1 {
		t.Fatalf("second summary missing:\n%s", e.logs.String())
	}
}

// Verhalten: Eine Flut abgewiesener Anfragen von einer Adresse sperrt die
// Adresse nicht – hinter demselben NAT (oder /56) melden Agents und Apps mit
// gültiger Unterschrift weiter.
func TestRejectedBurstDoesNotBlockValidRequests(t *testing.T) {
	e := newEnv(t)
	e.h.rejects.afterFunc = (&manualTimer{}).afterFunc
	k, cid := e.register(1, "")
	bad := req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Report[:], ip: "198.51.100.9"}
	for i := 0; i < 500; i++ {
		wantErr(t, e.do(bad), 401, "bad_signature")
	}
	good := bad
	good.key = k.Subscribe[:]
	wantOK(t, e.do(good))
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", nil), key: k.Report[:], ip: "198.51.100.9"}))
}

// Verhalten: Ist die Obergrenze aller Cluster erreicht, meldet der Relay das
// als Error, höchstens einmal je Minute.
func TestClusterLimitLoggedAsErrorOncePerMinute(t *testing.T) {
	e := newEnv(t)
	e.h.MaxClusters = 1
	e.register(1, "")
	for i := 0; i < 3; i++ {
		k, cid := keysFor(byte(2 + i))
		wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", &k), key: k.Report[:]}), 503, "push_unavailable")
	}
	if n := countLines(e.logs.String(), `level=ERROR msg="push: cluster limit reached"`); n != 1 {
		t.Fatalf("error lines = %d, want 1:\n%s", n, e.logs.String())
	}
	e.clock.Add(time.Minute)
	k, cid := keysFor(9)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", &k), key: k.Report[:]}), 503, "push_unavailable")
	if n := countLines(e.logs.String(), `level=ERROR msg="push: cluster limit reached"`); n != 2 {
		t.Fatalf("error lines = %d, want 2:\n%s", n, e.logs.String())
	}
}

// Eine mitgeschnittene, gültig unterschriebene Anfrage darf innerhalb des
// Zeitfensters nicht noch einmal wirken (409 replayed).
func TestReplayedRequestRejected(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	sub := req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}
	wantOK(t, e.do(sub))
	e.clock.Add(10 * time.Second)
	unsub := req{method: "DELETE", path: subPath(cid, device), key: k.Subscribe[:], ts: e.clock.Now()}
	wantOK(t, e.do(unsub))
	e.clock.Add(10 * time.Second)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
	// Angreifer spielt die alte Abmeldung erneut ein.
	e.clock.Add(10 * time.Second)
	wantErr(t, e.do(unsub), 409, "replayed")
	if n := len(e.subs(cid)); n != 1 {
		t.Fatalf("subscription lost by replay: %d", n)
	}
	// Auch eine Statusmeldung wirkt nur einmal.
	st := req{method: "POST", path: statusPath(cid), body: statusBody(t, "red", nil), key: k.Report[:], ts: e.clock.Now()}
	wantOK(t, e.do(st))
	wantErr(t, e.do(st), 409, "replayed")
}

// Nur erfolgreich ausgeführte Anfragen gelten als verbraucht: Eine abgelehnte
// darf unverändert wiederholt werden.
func TestRejectedRequestMayBeRetriedIdentically(t *testing.T) {
	e := newEnv(t)
	e.h.MaxDevices = 1
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device2), body: subBody(t, "production"), key: k.Subscribe[:]}))
	r := req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:], ts: e.clock.Now()}
	wantErr(t, e.do(r), 409, "too_many_devices")
	wantOK(t, e.do(req{method: "DELETE", path: subPath(cid, device2), key: k.Subscribe[:]}))
	wantOK(t, e.do(r))
}

// Ist die Tabelle gesehener Anfragen voll, wird abgelehnt statt ungeschützt
// ausgeführt (fail closed), mit Retry-After.
func TestReplayCacheFullFailsClosed(t *testing.T) {
	e := newEnv(t)
	e.h.MaxReplayPerCluster = 1
	k, cid := e.register(1, "") // belegt den einzigen Platz dieses Clusters
	w := e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]})
	wantErr(t, w, 503, "busy")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("503 busy without Retry-After")
	}
	// Nach Ablauf des Zeitfensters ist wieder Platz.
	e.clock.Add(11 * time.Minute)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
}

func TestNewClustersPerIPLimitHasRetryAfter(t *testing.T) {
	e := newEnv(t)
	e.h.NewPerIP = ratelimit.NewDaily(1, 1000, e.clock.Now)
	e.register(1, "198.51.100.7")
	k, cid := keysFor(2)
	w := e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", &k), key: k.Report[:], ip: "198.51.100.7"})
	wantErr(t, w, 429, "rate_limited")
	// Uhr steht auf 10:00 UTC: frei ab Mitternacht UTC, also in 14 h.
	if ra := w.Header().Get("Retry-After"); ra != "50400" {
		t.Fatalf("Retry-After %q, want 50400", ra)
	}
}

// Eine Wiederholung mit anders geschriebenem, aber gleichwertigem Zeitstempel
// ("0" davor) ist dieselbe Anfrage.
func TestReplayWithRewrittenTimestampRejected(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	ts := e.clock.Now()
	body := statusBody(t, "red", nil)
	send := func(tsHeader string) *httptest.ResponseRecorder {
		hr := httptest.NewRequest("POST", statusPath(cid), bytes.NewReader(body))
		hr.Header.Set("Content-Type", "application/json")
		hr.RemoteAddr = "192.0.2.1:40000"
		hr.Header.Set(pushproto.HeaderTimestamp, tsHeader)
		hr.Header.Set(pushproto.HeaderSignature, pushproto.Sign(k.Report[:], "POST", statusPath(cid), ts.Unix(), body))
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, hr)
		return w
	}
	wantOK(t, send(strconv.FormatInt(ts.Unix(), 10)))
	wantErr(t, send("0"+strconv.FormatInt(ts.Unix(), 10)), 409, "replayed")
}

// An- und Abmeldungen sind je Cluster begrenzt wie Statusmeldungen, damit ein
// Cluster mit eigenen Schlüsseln den Relay nicht beliebig beschäftigt.
func TestSubscriptionsRateLimitedPerCluster(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for i := 0; i < subscriptionsPerHour; i++ {
		e.clock.Add(time.Second)
		wantOK(t, e.do(req{method: "DELETE", path: subPath(cid, device), key: k.Subscribe[:]}))
	}
	e.clock.Add(time.Second)
	w := e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]})
	wantErr(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
	// Ohne gültige Unterschrift zählt nichts und es bleibt 401.
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production")}), 401, "bad_signature")
}

// Wiederholte (eingespielte) Anfragen verbrauchen kein Kontingent: Wer eine
// mitgeschnittene Anmeldung oft einspielt, sperrt den Cluster nicht aus.
func TestReplaysDoNotConsumeSubscriptionQuota(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	r := req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:], ts: e.clock.Now()}
	wantOK(t, e.do(r))
	for i := 0; i < subscriptionsPerHour+5; i++ {
		wantErr(t, e.do(r), 409, "replayed")
	}
	e.clock.Add(time.Second)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
}

// androidToken hat die Form eines FCM-Registrierungstokens.
var androidToken = "dKq3:APA91b" + strings.Repeat("Ab0_-", 30)

func androidBody(t *testing.T, tok string) []byte {
	return mustJSON(t, pushproto.Subscription{Platform: "android", Token: tok, Environment: "production", Red: true})
}

func bothPlatforms(p string) bool { return p == "ios" || p == "android" }

func TestSubscribeAndroidAccepted(t *testing.T) {
	e := newEnv(t)
	e.h.Platforms = bothPlatforms
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: androidBody(t, androidToken), key: k.Subscribe[:]}))
	l, err := e.st.ListSubscriptions(e.ctx, cid)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 || l[0].Platform != "android" || l[0].Token != androidToken || !l[0].Red {
		t.Fatalf("subscriptions = %+v", l)
	}
}

func TestSubscribeAndroidBadTokenRejected(t *testing.T) {
	e := newEnv(t)
	e.h.Platforms = bothPlatforms
	k, cid := e.register(1, "")
	for name, tok := range map[string]string{
		"slash":     androidToken + "/x",
		"space":     androidToken + " x",
		"umlaut":    androidToken + "ä",
		"short":     strings.Repeat("a", 99),
		"long":      strings.Repeat("a", 1025),
		"ios token": token,
	} {
		e.clock.Add(time.Second)
		w := e.do(req{method: "PUT", path: subPath(cid, device), body: androidBody(t, tok), key: k.Subscribe[:]})
		if w.Code != 400 {
			t.Errorf("%s: code=%d %s", name, w.Code, w.Body.String())
		}
	}
}

func TestSubscribeIOSWithAndroidTokenRejected(t *testing.T) {
	e := newEnv(t)
	e.h.Platforms = bothPlatforms
	k, cid := e.register(1, "")
	body := mustJSON(t, pushproto.Subscription{Platform: "ios", Token: androidToken, Environment: "production", Red: true})
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]}), 400, "invalid_field")
}

func TestSubscribeAndroidWithoutFCMUnavailable(t *testing.T) {
	e := newEnv(t) // Platforms nil: nur APNs eingerichtet
	k, cid := e.register(1, "")
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: androidBody(t, androidToken), key: k.Subscribe[:]}), 503, "push_unavailable")
	e.clock.Add(time.Second)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
}

func TestSubscribeIOSWithoutAPNsUnavailable(t *testing.T) {
	e := newEnv(t)
	e.h.Platforms = func(p string) bool { return p == "android" }
	k, cid := e.register(1, "")
	wantErr(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}), 503, "push_unavailable")
	e.clock.Add(time.Second)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: androidBody(t, androidToken), key: k.Subscribe[:]}))
}

// noticeRec zählt ReportNotices-Aufrufe, der Rest geht an den echten Notifier.
type noticeRec struct {
	*notify.Notifier
	calls []map[string][]pushproto.Notice
}

func (r *noticeRec) ReportNotices(c, rep string, m map[string][]pushproto.Notice) {
	r.calls = append(r.calls, m)
	r.Notifier.ReportNotices(c, rep, m)
}

const noticeTag = "0123456789abcdef0123456789abcdef"

func noticeStatus(t *testing.T, status string, n map[string][]pushproto.Notice) []byte {
	return mustJSON(t, pushproto.StatusReport{Replica: replica, Status: status, Time: "2026-12-09T10:00:00Z", Notices: n})
}

func TestStatusAcceptsNotices(t *testing.T) {
	e := newEnv(t)
	rec := &noticeRec{Notifier: e.n}
	e.h.Notifier = rec
	k, cid := e.register(1, "")
	n := map[string][]pushproto.Notice{"cve": {
		{Tag: noticeTag, Level: "high", D: "YWJj"},
		{Tag: strings.Repeat("a", 32), Level: "", D: "", Withdrawn: true},
	}}
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: noticeStatus(t, "green", n), key: k.Report[:]}))
	if len(rec.calls) != 1 || len(rec.calls[0]["cve"]) != 2 {
		t.Fatalf("calls %+v", rec.calls)
	}
	// erneuert: nur Tag genügt wie bei zurückgezogen
	rn := map[string][]pushproto.Notice{"cert": {{Tag: noticeTag, Renewed: true}}}
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: noticeStatus(t, "green", rn), key: k.Report[:]}))
	if len(rec.calls) != 2 || !rec.calls[1]["cert"][0].Renewed {
		t.Fatalf("renewed not passed on: %+v", rec.calls)
	}
	rec.calls = rec.calls[:1]
	// leere Liste = „keine offen“ wird ebenfalls weitergereicht
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: noticeStatus(t, "green", map[string][]pushproto.Notice{"cve": {}}), key: k.Report[:]}))
	if len(rec.calls) != 2 {
		t.Fatalf("calls %d", len(rec.calls))
	}
}

func TestStatusWithoutNoticesDoesNotCallReportNotices(t *testing.T) {
	e := newEnv(t)
	rec := &noticeRec{Notifier: e.n}
	e.h.Notifier = rec
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "green", nil), key: k.Report[:]}))
	if len(rec.calls) != 0 {
		t.Fatalf("calls %+v", rec.calls)
	}
}

func TestStatusRejectsBadNotices(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	ok := pushproto.Notice{Tag: noticeTag, Level: "high", D: "YWJj"}
	with := func(f func(n *pushproto.Notice)) map[string][]pushproto.Notice {
		n := ok
		f(&n)
		return map[string][]pushproto.Notice{"cve": {n}}
	}
	many := make([]pushproto.Notice, pushproto.MaxNoticesPerKind+1)
	for i := range many {
		many[i] = pushproto.Notice{Tag: fmt.Sprintf("%032x", i), Level: "low", D: "YWJj"}
	}
	for name, c := range map[string]struct {
		status string
		n      map[string][]pushproto.Notice
	}{
		"short tag":             {"green", with(func(n *pushproto.Notice) { n.Tag = "abcd" })},
		"upper tag":             {"green", with(func(n *pushproto.Notice) { n.Tag = strings.ToUpper(noticeTag) })},
		"nothex tag":            {"green", with(func(n *pushproto.Notice) { n.Tag = strings.Repeat("z", 32) })},
		"level":                 {"green", with(func(n *pushproto.Notice) { n.Level = "urgent" })},
		"empty level":           {"green", with(func(n *pushproto.Notice) { n.Level = "" })},
		"blob long":             {"green", with(func(n *pushproto.Notice) { n.D = strings.Repeat("A", pushproto.MaxNoticeBlob+4) })},
		"blob b64":              {"green", with(func(n *pushproto.Notice) { n.D = "%%%" })},
		"empty blob":            {"green", with(func(n *pushproto.Notice) { n.D = "" })},
		"too many":              {"green", map[string][]pushproto.Notice{"cve": many}},
		"duplicate":             {"green", map[string][]pushproto.Notice{"cve": {ok, ok}}},
		"bye":                   {pushproto.StatusBye, map[string][]pushproto.Notice{"cve": {ok}}},
		"withdrawn and renewed": {"green", with(func(n *pushproto.Notice) { n.Withdrawn, n.Renewed = true, true })},
		"renewed with level":    {"green", with(func(n *pushproto.Notice) { n.D = ""; n.Renewed = true })},
		"renewed with blob":     {"green", with(func(n *pushproto.Notice) { n.Level = ""; n.Renewed = true })},
		"renewed with both":     {"green", with(func(n *pushproto.Notice) { n.Renewed = true })},
		"renewed for cve":       {"green", map[string][]pushproto.Notice{"cve": {{Tag: noticeTag, Renewed: true}}}},
	} {
		w := e.do(req{method: "POST", path: statusPath(cid), body: noticeStatus(t, c.status, c.n), key: k.Report[:]})
		if w.Code != 400 {
			t.Fatalf("%s: code=%d %s", name, w.Code, w.Body.String())
		}
	}
}

func TestSubscribeStoresNoticeMin(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := mustJSON(t, pushproto.Subscription{Platform: "ios", Token: token, Environment: "production", Red: true, NoticeMin: map[string]string{"cve": "high"}})
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]}))
	subs, err := e.st.ListSubscriptions(e.ctx, cid)
	if err != nil || len(subs) != 1 || subs[0].NoticeMin["cve"] != "high" {
		t.Fatalf("subs %+v err %v", subs, err)
	}
	// ältere App ohne Feld: keine Schwelle
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
	subs, _ = e.st.ListSubscriptions(e.ctx, cid)
	if len(subs) != 1 || len(subs[0].NoticeMin) != 0 {
		t.Fatalf("subs %+v", subs)
	}
}

// Verhalten: Eine App kann sich für Hinweise zum Support-Ende anmelden.
func TestSubscribeAcceptsSupport(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	put := func(level string) *httptest.ResponseRecorder {
		body := mustJSON(t, pushproto.Subscription{Platform: "ios", Token: token, Environment: "production", NoticeMin: map[string]string{"support": level}})
		return e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]})
	}
	wantOK(t, put("due"))
	if w := put("lost"); w.Code != 400 {
		t.Errorf("support=lost: %d, want 400", w.Code)
	}
}

func TestSubscribeRejectsBadNoticeMin(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for name, m := range map[string]map[string]string{
		"kind":  {"gpu": "high"},
		"level": {"cve": "urgent"},
		"empty": {"cve": ""},
	} {
		body := mustJSON(t, pushproto.Subscription{Platform: "ios", Token: token, Environment: "production", NoticeMin: m})
		w := e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]})
		if w.Code != 400 {
			t.Fatalf("%s: code=%d", name, w.Code)
		}
	}
}

// maxNoticeReport baut den größten gültigen Bericht über alle bekannten Arten.
func maxNoticeReport(t *testing.T) []byte {
	n := map[string][]pushproto.Notice{}
	for kind, levels := range pushproto.NoticeKinds {
		for i := 0; i < pushproto.MaxNoticesPerKind; i++ {
			n[kind] = append(n[kind], pushproto.Notice{
				Tag: fmt.Sprintf("%032x", i), Level: levels[len(levels)-1],
				D: strings.Repeat("A", pushproto.MaxNoticeBlob), Withdrawn: true,
			})
		}
	}
	r := pushproto.StatusReport{Replica: replica, Status: "green", Time: "2026-12-09T10:00:00Z",
		Details: strings.Repeat("A", pushproto.MaxDetails), Notices: n}
	return mustJSON(t, r)
}

func TestStatusLimitFitsAllNoticeKinds(t *testing.T) {
	// zweite Art, wie sie später kommt (cert, node …)
	pushproto.NoticeKinds["node"] = []string{"low", "critical"}
	t.Cleanup(func() { delete(pushproto.NoticeKinds, "node") })
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := maxNoticeReport(t)
	if len(body) > StatusBodyLimit() {
		t.Fatalf("largest valid report %d > limit %d", len(body), StatusBodyLimit())
	}
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: body, key: k.Report[:]}))
}

func TestStatusBodyOneByteOverLimit(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	base := statusBody(t, "green", nil)
	at := append(append([]byte{}, base...), bytes.Repeat([]byte(" "), StatusBodyLimit()-len(base))...)
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: at, key: k.Report[:]}))
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: append(at, ' '), key: k.Report[:]}), 413, "too_large")
}

// Eine unbekannte Hinweisart (neuerer Agent, älteres Relay) darf den
// Statusbericht nicht kippen: Sie wird verworfen, die bekannte Art
// ausgewertet, Rot löst weiter seinen Push aus.
func TestStatusIgnoresUnknownNoticeKind(t *testing.T) {
	e := newEnv(t)
	rec := &noticeRec{Notifier: e.n}
	e.h.Notifier = rec
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
	e.clock.Add(time.Second)
	// Die unbekannte Art hat eigene Stufen und ein Feld, das das Relay nicht kennt.
	body := []byte(`{"replica":"` + replica + `","status":"red","time":"2026-12-09T10:00:00Z","notices":{` +
		`"cve":[{"tag":"` + noticeTag + `","level":"high","d":"YWJj"}],` +
		`"other":[{"tag":"xyz","level":"d7","d":"","future":1}],"node":{"x":1}}}`)
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: body, key: k.Report[:]}))
	if len(rec.calls) != 1 || len(rec.calls[0]) != 1 || len(rec.calls[0]["cve"]) != 1 {
		t.Fatalf("calls %+v", rec.calls)
	}
	e.n.Tick(e.ctx)
	var red bool
	for _, c := range e.fake.Calls() {
		red = red || c.Message.Status == "red"
	}
	if !red {
		t.Fatalf("no red push: %+v", e.fake.Calls())
	}
}

// Bleibt nach dem Verwerfen unbekannter Arten nichts übrig, wird ReportNotices
// nicht gerufen: Der Bericht sagt über keine bekannte Art etwas.
func TestStatusOnlyUnknownNoticeKind(t *testing.T) {
	e := newEnv(t)
	rec := &noticeRec{Notifier: e.n}
	e.h.Notifier = rec
	k, cid := e.register(1, "")
	body := []byte(`{"replica":"` + replica + `","status":"green","time":"2026-12-09T10:00:00Z","notices":{"other":[]}}`)
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: body, key: k.Report[:]}))
	if len(rec.calls) != 0 {
		t.Fatalf("calls %+v", rec.calls)
	}
}

// Ein Bericht mit voll ausgeschöpfter bekannter Art und einer unbekannten Art
// derselben Größe passt noch ins Budget (allgemeiner Zuschlag).
func TestStatusLimitAllowsOneUnknownKind(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	var rep map[string]any
	if err := json.Unmarshal(maxNoticeReport(t), &rep); err != nil {
		t.Fatal(err)
	}
	notices := rep["notices"].(map[string]any)
	notices["future"] = notices["cve"]
	body := mustJSON(t, rep)
	wantOK(t, e.do(req{method: "POST", path: statusPath(cid), body: body, key: k.Report[:]}))
}
