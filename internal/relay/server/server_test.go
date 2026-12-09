package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if w.Code != 404 || strings.TrimSpace(w.Body.String()) != `{"error":"not_found"}` {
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
