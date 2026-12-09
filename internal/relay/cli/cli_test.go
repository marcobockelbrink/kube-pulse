package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

func TestCLIListShowDelete(t *testing.T) {
	data := t.TempDir()
	imgDir := filepath.Join(data, "images")
	_ = os.Mkdir(imgDir, 0o700)
	_ = os.WriteFile(filepath.Join(imgDir, "abc.jpg"), []byte("jpegdata"), 0o600)
	st, err := store.Open(filepath.Join(data, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 70) + "\nzweite Zeile"
	id, _ := st.InsertFeedback(context.Background(), store.Feedback{CreatedAt: time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC), Text: long, Email: "a@b.de", AppVersion: "1.0 (5)", OSVersion: "27.2", Images: []string{"abc.jpg"}})
	_ = st.Close()

	var out, errb bytes.Buffer
	if rc := Run([]string{"feedback", "list", "--data", data}, &out, &errb); rc != 0 {
		t.Fatalf("list rc=%d err=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "#1") || !strings.Contains(out.String(), strings.Repeat("x", 60)) || strings.Contains(out.String(), strings.Repeat("x", 61)) {
		t.Fatalf("list output: %q", out.String())
	}

	out.Reset()
	exp := t.TempDir()
	if rc := Run([]string{"feedback", "show", "1", "--data", data, "--out", exp}, &out, &errb); rc != 0 {
		t.Fatalf("show rc=%d err=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "zweite Zeile") || !strings.Contains(out.String(), "a@b.de") || !strings.Contains(out.String(), "1.0 (5)") {
		t.Fatalf("show output: %q", out.String())
	}
	if b, err := os.ReadFile(filepath.Join(exp, "1", "abc.jpg")); err != nil || string(b) != "jpegdata" {
		t.Fatalf("exported image: %v", err)
	}

	out.Reset()
	if rc := Run([]string{"feedback", "delete", "1", "--data", data}, &out, &errb); rc != 0 {
		t.Fatalf("delete rc=%d err=%s", rc, errb.String())
	}
	if _, err := os.Stat(filepath.Join(imgDir, "abc.jpg")); !os.IsNotExist(err) {
		t.Fatal("image not removed")
	}
	if rc := Run([]string{"feedback", "show", "1", "--data", data}, &out, &errb); rc == 0 {
		t.Fatal("show after delete succeeded")
	}
	_ = id
}

func TestCLIUnknownCommand(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := Run([]string{"bogus"}, &out, &errb); rc != 2 {
		t.Fatalf("rc=%d", rc)
	}
	if !strings.HasPrefix(errb.String(), "kube-pulse-relay:") {
		t.Fatalf("stderr %q", errb.String())
	}
}

func TestCLIServeFailsWithoutData(t *testing.T) {
	var out, errb bytes.Buffer
	missing := filepath.Join(t.TempDir(), "nope")
	if rc := Run([]string{"serve", "--data", missing, "--listen", "127.0.0.1:0"}, &out, &errb); rc != 1 {
		t.Fatalf("rc=%d", rc)
	}
	if !strings.HasPrefix(errb.String(), "kube-pulse-relay:") {
		t.Fatalf("stderr %q", errb.String())
	}
}
