package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

type settingsReq struct {
	method, path string
	ts           string
	ifNoneMatch  string
	body         []byte
	sigOK        bool
}

// fakeSettingsRelay follows the relay contract: signed requests, PUT with
// {"version","blob"} (409 with the stored version unless higher), GET with
// ETag and 304, 404 without stored settings.
type fakeSettingsRelay struct {
	t    *testing.T
	srv  *httptest.Server
	key  [32]byte
	mu   sync.Mutex
	ver  int64
	blob string
	reqs []settingsReq
	// notFound answers every request with 404 (older relay).
	notFound bool
}

func newFakeSettingsRelay(t *testing.T, key [32]byte) *fakeSettingsRelay {
	f := &fakeSettingsRelay{t: t, key: key}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSettingsRelay) handle(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	rq := settingsReq{method: r.Method, path: r.URL.EscapedPath(), ts: r.Header.Get(pushproto.HeaderTimestamp),
		ifNoneMatch: r.Header.Get("If-None-Match"), body: b}
	rq.sigOK = pushproto.Verify(f.key[:], r.Method, rq.path, rq.ts, r.Header.Get(pushproto.HeaderSignature), b, time.Now()) == nil
	f.reqs = append(f.reqs, rq)
	if !rq.sigOK {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.notFound {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found"}`))
		return
	}
	switch r.Method {
	case http.MethodPut:
		var in struct {
			Version int64  `json:"version"`
			Blob    string `json:"blob"`
		}
		if json.Unmarshal(b, &in) != nil || in.Version < 1 || in.Blob == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if in.Version <= f.ver {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"conflict","version":` + strconv.FormatInt(f.ver, 10) + `}`))
			return
		}
		f.ver, f.blob = in.Version, in.Blob
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		if f.ver == 0 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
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
}

func (f *fakeSettingsRelay) requests() []settingsReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]settingsReq(nil), f.reqs...)
}

func testSettingsClient(t *testing.T, f *fakeSettingsRelay) *SettingsClient {
	return NewSettingsClient(SettingsConfig{RelayURL: f.srv.URL, ClusterID: "c1", Report: f.key, Client: f.srv.Client()})
}

// Verhalten: PUT geht signiert mit dem Report-Schlüssel an /settings, mit
// Version und Blob im Rumpf; der Relay behält beides.
func TestSettingsPutSigned(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	c := testSettingsClient(t, f)
	if err := c.Put(context.Background(), 3, "YWJj"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	rs := f.requests()
	if len(rs) != 1 || rs[0].method != "PUT" || rs[0].path != "/v1/clusters/c1/settings" || !rs[0].sigOK {
		t.Fatalf("requests = %+v", rs)
	}
	if f.ver != 3 || f.blob != "YWJj" {
		t.Fatalf("relay holds %d %q", f.ver, f.blob)
	}
}

// Verhalten: Ist beim Relay eine gleich hohe oder höhere Version, kommt ein
// Fehler mit dem gespeicherten Stand.
func TestSettingsPutConflictCarriesStoredVersion(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	f.ver, f.blob = 5, "YWJj"
	err := testSettingsClient(t, f).Put(context.Background(), 4, "ZGVm")
	var ce *SettingsConflict
	if !errors.As(err, &ce) || ce.Version != 5 {
		t.Fatalf("err = %v, want conflict with version 5", err)
	}
}

// Verhalten: 404 beim PUT (älterer Relay) ist ein eigener Fehler.
func TestSettingsPutOldRelay(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	f.notFound = true
	if err := testSettingsClient(t, f).Put(context.Background(), 1, "YWJj"); !errors.Is(err, ErrSettingsNotFound) {
		t.Fatalf("err = %v, want ErrSettingsNotFound", err)
	}
}

// Verhalten: GET liefert Version und Blob; mit bekannter Version kommt 304
// (If-None-Match), ohne Ablage 404.
func TestSettingsGet(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	c := testSettingsClient(t, f)
	if _, _, err := c.Get(context.Background(), 0); !errors.Is(err, ErrSettingsNotFound) {
		t.Fatalf("nothing stored: err = %v", err)
	}
	f.ver, f.blob = 2, "YWJj"
	v, blob, err := c.Get(context.Background(), 0)
	if err != nil || v != 2 || blob != "YWJj" {
		t.Fatalf("Get = %d %q %v", v, blob, err)
	}
	if _, _, err := c.Get(context.Background(), 2); !errors.Is(err, ErrSettingsNotModified) {
		t.Fatalf("known version: err = %v, want not modified", err)
	}
	rs := f.requests()
	if last := rs[len(rs)-1]; last.ifNoneMatch != `"2"` || last.method != "GET" || !last.sigOK {
		t.Fatalf("last request = %+v", last)
	}
}

// Verhalten: Der Relay nimmt jede Unterschrift nur einmal. Zwei Anfragen
// derselben Sekunde (gleicher Pfad, gleicher Rumpf) tragen deshalb
// verschiedene Zeitstempel.
func TestSettingsSignaturesNeverRepeat(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	f.ver, f.blob = 2, "YWJj"
	frozen := time.Now()
	c := NewSettingsClient(SettingsConfig{RelayURL: f.srv.URL, ClusterID: "c1", Report: f.key, Client: f.srv.Client(),
		Now: func() time.Time { return frozen }})
	for range 3 {
		_, _, _ = c.Get(context.Background(), 0)
	}
	if n := len(f.requests()); n != 3 {
		t.Fatalf("relay saw %d requests, want 3", n)
	}
	seen := map[string]bool{}
	for _, r := range f.requests() {
		if seen[r.ts] {
			t.Fatalf("timestamp %s used twice", r.ts)
		}
		seen[r.ts] = true
		if !r.sigOK {
			t.Fatalf("signature of %s rejected", r.ts)
		}
	}
}

// Verhalten: Ein 409 gilt nur mit dem Fehlercode "conflict" als Versionsstreit;
// "replayed" (Unterschrift schon benutzt) ist ein anderer Fehler, auch wenn er
// eine Version trägt.
func TestSettingsPut409DecidedByErrorCode(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"replayed","version":2}`))
	}))
	defer srv.Close()
	c := NewSettingsClient(SettingsConfig{RelayURL: srv.URL, ClusterID: "c1", Client: srv.Client()})
	err := c.Put(context.Background(), 1, "YWJj")
	var ce *SettingsConflict
	if err == nil || errors.As(err, &ce) || !errors.Is(err, ErrSettingsReplayed) {
		t.Fatalf("err = %v, want ErrSettingsReplayed and no conflict", err)
	}
}

// Verhalten: Auch beim GET ist ein 409 nur mit dem Fehlercode "replayed" eine
// Wiederholung (genau ein zweiter Versuch); jedes andere 409 bleibt ein Fehler
// mit Statuscode, ohne zweiten Versuch.
func TestSettingsGet409DecidedByErrorCode(t *testing.T) {
	for body, replayed := range map[string]bool{
		`{"error":"replayed"}`: true,
		`{"error":"conflict"}`: false,
		`not json`:             false,
	} {
		var calls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			http.Error(w, body, http.StatusConflict)
		}))
		c := NewSettingsClient(SettingsConfig{RelayURL: srv.URL, ClusterID: "c1", Client: srv.Client()})
		_, _, err := c.Get(context.Background(), 0)
		srv.Close()
		var hs interface{ StatusCode() int }
		if errors.Is(err, ErrSettingsReplayed) != replayed || errors.As(err, &hs) == replayed {
			t.Errorf("409 %s: err = %v, want replayed = %v", body, err, replayed)
		}
		want := int32(1)
		if replayed {
			want = 2
		}
		if n := calls.Load(); n != want {
			t.Errorf("409 %s: %d requests, want %d", body, n, want)
		}
	}
}

// Verhalten: Meldet der Relay beim Versionsstreit eine Version über der Grenze
// (2^53), ist das ein Fehler, kein Konflikt, dem der Agent folgen würde.
func TestSettingsPutRejectsConflictVersionAboveLimit(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"conflict","version":` + strconv.FormatInt(MaxSettingsVersion+1, 10) + `}`))
	}))
	defer srv.Close()
	c := NewSettingsClient(SettingsConfig{RelayURL: srv.URL, ClusterID: "c1", Client: srv.Client()})
	err := c.Put(context.Background(), 1, "YWJj")
	var ce *SettingsConflict
	if err == nil || errors.As(err, &ce) {
		t.Fatalf("err = %v, want a plain error and no conflict", err)
	}
}

// Verhalten: Ein PUT trägt immer die aktuelle Uhrzeit (der Rumpf ist durch den
// Zufall im Blob einmalig); nur GET weicht für eine neue Unterschrift aus.
func TestSettingsPutKeepsWallClockTimestamp(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	frozen := time.Now()
	c := NewSettingsClient(SettingsConfig{RelayURL: f.srv.URL, ClusterID: "c1", Report: f.key, Client: f.srv.Client(),
		Now: func() time.Time { return frozen }})
	for i := 1; i <= 3; i++ {
		if err := c.Put(context.Background(), int64(i), "YWJj"+strconv.Itoa(i)); err != nil {
			t.Fatalf("Put %d: %v", i, err)
		}
	}
	for _, r := range f.requests() {
		if r.ts != strconv.FormatInt(frozen.Unix(), 10) || !r.sigOK {
			t.Fatalf("PUT timestamp %s (want %d), sigOK %v", r.ts, frozen.Unix(), r.sigOK)
		}
	}
}

// Verhalten: GET weicht bei gleicher Sekunde aus, aber höchstens 60 s vor die
// Uhr; danach gibt es einen Fehler und nichts wird gesendet.
func TestSettingsGetTimestampBounded(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	f.ver, f.blob = 2, "YWJj"
	frozen := time.Now()
	c := NewSettingsClient(SettingsConfig{RelayURL: f.srv.URL, ClusterID: "c1", Report: f.key, Client: f.srv.Client(),
		Now: func() time.Time { return frozen }})
	fails := 0
	for range 100 {
		if _, _, err := c.Get(context.Background(), 0); err != nil {
			fails++
		}
	}
	for _, r := range f.requests() {
		ts, _ := strconv.ParseInt(r.ts, 10, 64)
		if ts > frozen.Unix()+60 {
			t.Fatalf("timestamp %d is more than 60 s ahead of %d", ts, frozen.Unix())
		}
	}
	if n := len(f.requests()); n != 61 || fails != 39 {
		t.Fatalf("relay saw %d requests, %d failed; want 61 and 39", n, fails)
	}
}

// Verhalten: Eine Version über 2^53 vom Relay ist ein Fehler, keine Antwort.
func TestSettingsGetRejectsVersionAboveLimit(t *testing.T) {
	f := newFakeSettingsRelay(t, [32]byte{1})
	c := testSettingsClient(t, f)
	f.ver, f.blob = MaxSettingsVersion+1, "YWJj"
	if v, _, err := c.Get(context.Background(), 0); err == nil {
		t.Fatalf("Get accepted version %d above the limit", v)
	}
}
