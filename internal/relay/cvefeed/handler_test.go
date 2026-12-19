package cvefeed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
)

func handlerWithList(t *testing.T, perIP int) (*Handler, *Feed) {
	t.Helper()
	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	src := &stubSource{entries: [][]cve.Entry{{{ID: "CVE-1", Component: cve.ComponentKubelet, Severity: cve.High}}}, errs: []error{nil}}
	f := New(src, &memStore{}, clock(now), quiet)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &Handler{Feed: f, PerIP: ratelimit.NewDaily(perIP, 100, clock(now)), Now: clock(now), Log: quiet}, f
}

func TestHandlerServesList(t *testing.T) {
	h, f := handlerWithList(t, 10)
	body, etag, _ := f.Current()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/cve/kubernetes", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != string(body) {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
	hd := rec.Header()
	if hd.Get("Content-Type") != "application/json" || hd.Get("ETag") != `"`+etag+`"` || hd.Get("Cache-Control") != "public, max-age=3600" {
		t.Fatalf("headers = %v", hd)
	}
}

func TestHandlerETag304(t *testing.T) {
	h, f := handlerWithList(t, 10)
	_, etag, _ := f.Current()
	for _, inm := range []string{`"` + etag + `"`, `"other", W/"` + etag + `"`, `*`} {
		req := httptest.NewRequest(http.MethodGet, "/v1/cve/kubernetes", nil)
		req.Header.Set("If-None-Match", inm)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != `"`+etag+`"` {
			t.Fatalf("If-None-Match %s: status %d, body %d bytes, etag %q", inm, rec.Code, rec.Body.Len(), rec.Header().Get("ETag"))
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/cve/kubernetes", nil)
	req.Header.Set("If-None-Match", `"stale"`)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stale etag: status %d; want 200", rec.Code)
	}
}

func TestHandler503BeforeFirstList(t *testing.T) {
	f := New(&stubSource{}, &memStore{}, time.Now, quiet)
	h := &Handler{Feed: f, PerIP: ratelimit.NewDaily(10, 100, time.Now), Now: time.Now, Log: quiet}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/cve/kubernetes", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Content-Type") != "application/problem+json" ||
		!strings.Contains(rec.Body.String(), `"error":"cve_list_unavailable"`) {
		t.Fatalf("status %d, type %q, body %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

func TestHandlerRateLimitPerIP(t *testing.T) {
	h, _ := handlerWithList(t, 2)
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/cve/kubernetes", nil))
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("request %d: status %d; want %d", i+1, rec.Code, want)
		}
		if i == 2 && (rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), `"rate_limited"`)) {
			t.Fatalf("429 without Retry-After or code: %v %s", rec.Header(), rec.Body.String())
		}
	}
}

func TestHandlerRejectsOtherMethods(t *testing.T) {
	h, _ := handlerWithList(t, 10)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/cve/kubernetes", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST: status %d allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}
