package feedback

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const installID = "3f2b8c1e-4d5a-4b6c-8d7e-9f0a1b2c3d4e"

type part struct {
	name, filename string
	data           []byte
}

func field(name, value string) part { return part{name: name, data: []byte(value)} }
func file(data []byte) part         { return part{name: "image", filename: "x.png", data: data} }

func baseParts(text string) []part {
	return []part{field("text", text), field("app_version", "1.0 (5)"), field("os_version", "27.2"), field("install_id", installID)}
}

func body(t *testing.T, parts []part) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		var pw interface{ Write([]byte) (int, error) }
		var err error
		if p.filename != "" {
			pw, err = w.CreateFormFile(p.name, p.filename)
		} else {
			pw, err = w.CreateFormField(p.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _ = pw.Write(p.data)
	}
	_ = w.Close()
	return &b, w.FormDataContentType()
}

func pngData(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 20, 10)))
	return b.Bytes()
}

type env struct {
	h     *Handler
	store *store.Store
	dir   string
	log   *bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	imgDir := filepath.Join(dir, "images")
	if err := os.Mkdir(imgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	now := func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }
	h := &Handler{
		Store: st, ImageDir: imgDir,
		PerInstall: ratelimit.NewDaily(5, 1000, now), PerIP: ratelimit.NewDaily(20, 1000, now),
		Now: now, Log: slog.New(slog.NewTextHandler(&logBuf, nil)),
	}
	return &env{h: h, store: st, dir: imgDir, log: &logBuf}
}

func (e *env) post(t *testing.T, parts []part) (int, string) {
	t.Helper()
	b, ct := body(t, parts)
	return e.postRaw(t, b, ct, "198.51.100.1:1234")
}

func (e *env) postRaw(t *testing.T, b *bytes.Buffer, ct, remote string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/feedback", b)
	r.Header.Set("Content-Type", ct)
	r.RemoteAddr = remote
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var resp struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	return w.Code, resp.Error
}

func (e *env) count(t *testing.T) int {
	t.Helper()
	l, err := e.store.ListFeedback(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(l)
}

func (e *env) files(t *testing.T) []os.DirEntry {
	t.Helper()
	f, err := os.ReadDir(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFeedbackAcceptsTextOnly(t *testing.T) {
	e := newEnv(t)
	if code, errc := e.post(t, append(baseParts("Tolle App"), field("email", "a@b.de"))); code != 201 {
		t.Fatalf("code=%d err=%s", code, errc)
	}
	l, _ := e.store.ListFeedback(context.Background())
	if len(l) != 1 || l[0].Text != "Tolle App" || l[0].Email != "a@b.de" || l[0].AppVersion != "1.0 (5)" || l[0].OSVersion != "27.2" || len(l[0].Images) != 0 {
		t.Fatalf("stored %+v", l)
	}
}

func TestFeedbackStoresImagesAsJPEG(t *testing.T) {
	e := newEnv(t)
	p := pngData(t)
	if code, errc := e.post(t, append(baseParts("mit Bild"), file(p), file(p))); code != 201 {
		t.Fatalf("code=%d err=%s", code, errc)
	}
	files := e.files(t)
	if len(files) != 2 {
		t.Fatalf("files=%d", len(files))
	}
	re := regexp.MustCompile(`^[0-9a-f]{32}\.jpg$`)
	for _, f := range files {
		info, _ := f.Info()
		if !re.MatchString(f.Name()) || info.Mode().Perm() != 0o600 {
			t.Fatalf("file %s mode %v", f.Name(), info.Mode().Perm())
		}
		data, _ := os.ReadFile(filepath.Join(e.dir, f.Name()))
		if data[0] != 0xFF || data[1] != 0xD8 {
			t.Fatal("not jpeg")
		}
	}
}

func TestFeedbackTooLarge(t *testing.T) {
	e := newEnv(t)
	big := bytes.Repeat([]byte("a"), 9<<20)
	if code, errc := e.post(t, append(baseParts("x"), part{name: "image", filename: "a", data: big})); code != 413 || errc != "too_large" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackInvalidText(t *testing.T) {
	e := newEnv(t)
	for name, txt := range map[string]string{"empty": "", "spaces": "   \n ", "long": strings.Repeat("ä", 4001), "utf8": "a\xffb"} {
		if code, errc := e.post(t, baseParts(txt)); code != 400 || errc != "invalid_text" {
			t.Errorf("%s: code=%d err=%s", name, code, errc)
		}
	}
	if code, errc := e.post(t, baseParts(strings.Repeat("ä", 4000))); code != 201 {
		t.Fatalf("4000 runes: code=%d err=%s", code, errc)
	}
}

func TestFeedbackInvalidEmail(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{"a b@c.de", "@x.de", "a@", "nomail", strings.Repeat("a", 250) + "@b.de"} {
		if code, errc := e.post(t, append(baseParts("x"), field("email", m))); code != 400 || errc != "invalid_email" {
			t.Errorf("%q: code=%d err=%s", m, code, errc)
		}
	}
}

func TestFeedbackInvalidField(t *testing.T) {
	e := newEnv(t)
	cases := map[string][]part{
		"unknown":     append(baseParts("x"), field("foo", "bar")),
		"dup text":    append(baseParts("x"), field("text", "y")),
		"install_id":  {field("text", "x"), field("app_version", "1"), field("os_version", "2"), field("install_id", "nope")},
		"missing id":  {field("text", "x"), field("app_version", "1"), field("os_version", "2")},
		"app_version": {field("text", "x"), field("app_version", strings.Repeat("1", 65)), field("os_version", "2"), field("install_id", installID)},
	}
	for name, parts := range cases {
		if code, errc := e.post(t, parts); code != 400 || errc != "invalid_field" {
			t.Errorf("%s: code=%d err=%s", name, code, errc)
		}
	}
}

func TestFeedbackTooManyImages(t *testing.T) {
	e := newEnv(t)
	p := pngData(t)
	if code, errc := e.post(t, append(baseParts("x"), file(p), file(p), file(p), file(p))); code != 400 || errc != "too_many_images" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackInvalidImage(t *testing.T) {
	e := newEnv(t)
	if code, errc := e.post(t, append(baseParts("x"), file(pngData(t)), file([]byte("kein Bild")))); code != 400 || errc != "invalid_image" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
	if e.count(t) != 0 || len(e.files(t)) != 0 {
		t.Fatal("something was stored")
	}
}

func TestFeedbackRateLimitPerInstall(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		if code, _ := e.post(t, baseParts("x")); code != 201 {
			t.Fatalf("call %d: %d", i+1, code)
		}
	}
	if code, errc := e.post(t, baseParts("x")); code != 429 || errc != "rate_limited" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackRateLimitPerIP(t *testing.T) {
	e := newEnv(t)
	ids := []string{"0", "1", "2", "3", "4", "5"}
	n := 0
	for i := 0; i < 21; i++ {
		id := strings.Replace(installID, "3f2b8c1e", "3f2b8c1"+ids[i%6], 1)
		id = strings.Replace(id, "4d5a", "4d"+ids[i/6]+"a", 1)
		parts := []part{field("text", "x"), field("app_version", "1"), field("os_version", "2"), field("install_id", id)}
		code, errc := e.post(t, parts)
		if code == 201 {
			n++
		} else if errc != "rate_limited" {
			t.Fatalf("call %d: %d %s", i+1, code, errc)
		}
	}
	if n != 20 {
		t.Fatalf("accepted %d, want 20", n)
	}
}

func TestFeedbackOrderTextBeforeImage(t *testing.T) {
	e := newEnv(t)
	if code, errc := e.post(t, append([]part{file([]byte("kaputt"))}, baseParts("")...)); code != 400 || errc != "invalid_text" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackWrongMethod(t *testing.T) {
	e := newEnv(t)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/feedback", nil))
	if w.Code != 405 {
		t.Fatalf("code=%d", w.Code)
	}
}

func TestFeedbackNotMultipart(t *testing.T) {
	e := newEnv(t)
	if code, errc := e.postRaw(t, bytes.NewBufferString("text=x"), "application/x-www-form-urlencoded", "198.51.100.1:1"); code != 400 || errc != "invalid_field" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackStoreFailureIsGeneric(t *testing.T) {
	e := newEnv(t)
	_ = e.store.Close()
	b, ct := body(t, append(baseParts("x"), file(pngData(t))))
	r := httptest.NewRequest(http.MethodPost, "/v1/feedback", b)
	r.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != 500 || strings.TrimSpace(w.Body.String()) != `{"type":"about:blank","title":"Internal Server Error","status":500,"error":"internal"}` {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	if len(e.files(t)) != 0 {
		t.Fatal("image file left behind")
	}
}

func TestFeedbackLogsNoContent(t *testing.T) {
	e := newEnv(t)
	_, _ = e.post(t, append(baseParts("geheimer Text"), field("email", "geheim@mail.de")))
	_, _ = e.post(t, append(baseParts(""), field("email", "geheim@mail.de")))
	out := e.log.String()
	for _, s := range []string{"geheimer Text", "geheim@mail.de", installID, "198.51.100.1"} {
		if strings.Contains(out, s) {
			t.Fatalf("log contains %q: %s", s, out)
		}
	}
}

func TestFeedbackExhaustedIPRejectedBeforeReading(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 20; i++ {
		e.h.PerIP.Allow("198.51.100.1")
	}
	// Kaputter Körper: würde gelesen, käme invalid_field; erwartet ist 429.
	if code, errc := e.postRaw(t, bytes.NewBufferString("garbage"), "multipart/form-data; boundary=x", "198.51.100.1:1"); code != 429 || errc != "rate_limited" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackBusyIs503(t *testing.T) {
	e := newEnv(t)
	e.h.setup()
	for i := 0; i < cap(e.h.reads); i++ {
		e.h.reads <- struct{}{}
	}
	if code, errc := e.post(t, baseParts("x")); code != 503 || errc != "busy" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestFeedbackInstallLimitDoesNotSpendIPQuota(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 21; i++ {
		e.post(t, baseParts("x")) // 5 ok, Rest an der Installationsgrenze
	}
	other := []part{field("text", "x"), field("app_version", "1"), field("os_version", "2"), field("install_id", "11111111-2222-4333-8444-555555555555")}
	if code, errc := e.post(t, other); code != 201 {
		t.Fatalf("other install from same IP: code=%d err=%s", code, errc)
	}
}

func TestFeedbackSpoofedXFFFromUntrustedIgnored(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 20; i++ {
		e.h.PerIP.Allow("198.51.100.1")
	}
	b, ct := body(t, baseParts("x"))
	r := httptest.NewRequest(http.MethodPost, "/v1/feedback", b)
	r.Header.Set("Content-Type", ct)
	r.Header.Set("X-Forwarded-For", "203.0.113.99")
	r.RemoteAddr = "198.51.100.1:1"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != 429 {
		t.Fatalf("spoofed XFF bypassed limit: %d", w.Code)
	}
}

func TestFeedbackTruncatedUploadLeavesNothing(t *testing.T) {
	e := newEnv(t)
	b, ct := body(t, append(baseParts("x"), file(pngData(t))))
	cut := bytes.NewBuffer(b.Bytes()[:b.Len()-40])
	if code, _ := e.postRaw(t, cut, ct, "198.51.100.1:1"); code < 400 {
		t.Fatalf("truncated upload accepted: %d", code)
	}
	if e.count(t) != 0 || len(e.files(t)) != 0 {
		t.Fatal("partial data stored")
	}
}

func TestFeedbackDecompressionBombRejected(t *testing.T) {
	e := newEnv(t)
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 5000, 10)))
	if code, errc := e.post(t, append(baseParts("x"), file(b.Bytes()))); code != 400 || errc != "invalid_image" {
		t.Fatalf("code=%d err=%s", code, errc)
	}
}

func TestClassifyTimeoutIsRetryable(t *testing.T) {
	err := fmt.Errorf("read: %w", os.ErrDeadlineExceeded)
	if got := classify(err); got.code != "timeout" || got.status != http.StatusRequestTimeout {
		t.Fatalf("got %+v", got)
	}
}

func TestInFlightPerIP(t *testing.T) {
	f := newInFlight(2)
	if !f.acquire("a") || !f.acquire("a") {
		t.Fatal("first two denied")
	}
	if f.acquire("a") {
		t.Fatal("third allowed")
	}
	if !f.acquire("b") {
		t.Fatal("other ip denied")
	}
	f.release("a")
	if !f.acquire("a") {
		t.Fatal("not released")
	}
}

func TestFeedbackErrorsAreProblemDetails(t *testing.T) {
	e := newEnv(t)
	r := httptest.NewRequest(http.MethodPost, "/v1/feedback", strings.NewReader("x"))
	r.Header.Set("Content-Type", "text/plain")
	r.RemoteAddr = "198.51.100.1:1"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type %q", ct)
	}
	var p struct {
		Type, Title, Error string
		Status             int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Type != "about:blank" ||
		p.Status != w.Code || p.Title != http.StatusText(w.Code) || p.Error == "" {
		t.Fatalf("body %s", w.Body.String())
	}
}

func TestFeedbackRateLimitHasRetryAfter(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		e.post(t, baseParts("x"))
	}
	b, ct := body(t, baseParts("x"))
	r := httptest.NewRequest(http.MethodPost, "/v1/feedback", b)
	r.Header.Set("Content-Type", ct)
	r.RemoteAddr = "198.51.100.1:1234"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	// Uhr steht auf 12:00 UTC: frei ab Mitternacht UTC, also in 12 h.
	if w.Code != 429 || w.Header().Get("Retry-After") != "43200" {
		t.Fatalf("code=%d Retry-After=%q", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestFeedbackBusyHasRetryAfter(t *testing.T) {
	e := newEnv(t)
	e.h.setup()
	for i := 0; i < cap(e.h.reads); i++ {
		e.h.reads <- struct{}{}
	}
	b, ct := body(t, baseParts("x"))
	r := httptest.NewRequest(http.MethodPost, "/v1/feedback", b)
	r.Header.Set("Content-Type", ct)
	r.RemoteAddr = "198.51.100.1:1234"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("code=%d Retry-After=%q", w.Code, w.Header().Get("Retry-After"))
	}
}
