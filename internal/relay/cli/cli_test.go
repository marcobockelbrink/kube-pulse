package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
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

func TestCLIStripsControlChars(t *testing.T) {
	data := t.TempDir()
	st, err := store.Open(filepath.Join(data, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.InsertFeedback(context.Background(), store.Feedback{CreatedAt: time.Now(), Text: "hi\x1b]52;c;QUJD\a\x1b[2J\u009bX\nzeile2\tok", Email: "a\x1b[31m@b.de", AppVersion: "1", OSVersion: "2"})
	_ = st.Close()
	for _, args := range [][]string{{"feedback", "list", "--data", data}, {"feedback", "show", "1", "--data", data}} {
		var out, errb bytes.Buffer
		if rc := Run(args, &out, &errb); rc != 0 {
			t.Fatalf("%v rc=%d %s", args, rc, errb.String())
		}
		s := out.String()
		if strings.ContainsAny(s, "\x1b\a\u009b") {
			t.Fatalf("%v: control chars in output %q", args, s)
		}
	}
	var out, errb bytes.Buffer
	Run([]string{"feedback", "show", "1", "--data", data}, &out, &errb)
	if !strings.Contains(out.String(), "zeile2\tok") {
		t.Fatalf("newline/tab lost: %q", out.String())
	}
}

func TestCLIDeleteRemovesExport(t *testing.T) {
	data := t.TempDir()
	imgDir := filepath.Join(data, "images")
	_ = os.Mkdir(imgDir, 0o700)
	_ = os.WriteFile(filepath.Join(imgDir, "abc.jpg"), []byte("j"), 0o600)
	st, _ := store.Open(filepath.Join(data, "relay.db"))
	_, _ = st.InsertFeedback(context.Background(), store.Feedback{CreatedAt: time.Now(), Text: "x", AppVersion: "1", OSVersion: "2", Images: []string{"abc.jpg"}})
	_ = st.Close()
	var out, errb bytes.Buffer
	if rc := Run([]string{"feedback", "show", "1", "--data", data}, &out, &errb); rc != 0 {
		t.Fatalf("show: %s", errb.String())
	}
	if _, err := os.Stat(filepath.Join(data, "export", "1", "abc.jpg")); err != nil {
		t.Fatal("export missing")
	}
	if rc := Run([]string{"feedback", "delete", "1", "--data", data}, &out, &errb); rc != 0 {
		t.Fatalf("delete: %s", errb.String())
	}
	if _, err := os.Stat(filepath.Join(data, "export", "1")); !os.IsNotExist(err) {
		t.Fatal("export dir survived delete")
	}
}

func TestPartialAPNsConfigRefusesStart(t *testing.T) {
	for _, k := range []string{"RELAY_APNS_KEY_FILE", "RELAY_APNS_KEY_ID", "RELAY_APNS_TEAM_ID", "RELAY_APNS_TOPIC"} {
		t.Setenv(k, "")
	}
	t.Setenv("RELAY_APNS_KEY_FILE", "/secret/AuthKey-geheim.p8")
	t.Setenv("RELAY_APNS_KEY_ID", "KEYID-GEHEIM")
	var out, errb bytes.Buffer
	if rc := Run([]string{"serve", "--data", t.TempDir(), "--listen", "127.0.0.1:0"}, &out, &errb); rc != 1 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	s := errb.String()
	if !strings.HasPrefix(s, "kube-pulse-relay:") || !strings.Contains(s, "RELAY_APNS_TEAM_ID") || !strings.Contains(s, "RELAY_APNS_TOPIC") {
		t.Fatalf("stderr %q", s)
	}
	if strings.Contains(s, "RELAY_APNS_KEY_ID") || strings.Contains(s, "geheim") || strings.Contains(s, "GEHEIM") {
		t.Fatalf("stderr names set variables or values: %q", s)
	}
}

func TestAPNsConfigWithBadKeyRefusesStart(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key.p8")
	_ = os.WriteFile(key, []byte("not a key"), 0o600)
	t.Setenv("RELAY_APNS_KEY_FILE", key)
	t.Setenv("RELAY_APNS_KEY_ID", "K")
	t.Setenv("RELAY_APNS_TEAM_ID", "T")
	t.Setenv("RELAY_APNS_TOPIC", "io.example")
	var out, errb bytes.Buffer
	if rc := Run([]string{"serve", "--data", t.TempDir(), "--listen", "127.0.0.1:0"}, &out, &errb); rc != 1 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	if !strings.HasPrefix(errb.String(), "kube-pulse-relay:") {
		t.Fatalf("stderr %q", errb.String())
	}
}

func clearPushEnv(t *testing.T) {
	for _, k := range append([]string{"RELAY_FCM_CREDENTIALS_FILE"}, apnsVars...) {
		t.Setenv(k, "")
	}
}

func TestSendersFromEnvNone(t *testing.T) {
	clearPushEnv(t)
	r, err := sendersFromEnv()
	if err != nil || r.Has("ios") || r.Has("android") {
		t.Fatalf("router=%v err=%v, want empty", r, err)
	}
}

func TestSendersFromEnvFCMOnly(t *testing.T) {
	clearPushEnv(t)
	t.Setenv("RELAY_FCM_CREDENTIALS_FILE", fcmCredentials(t))
	r, err := sendersFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !r.Has("android") || r.Has("ios") {
		t.Fatalf("router=%v, want android only", r)
	}
}

func TestBadFCMCredentialsRefuseStart(t *testing.T) {
	clearPushEnv(t)
	p := filepath.Join(t.TempDir(), "fcm.json")
	_ = os.WriteFile(p, []byte(`{"type":"service_account","project_id":"kube-puls","private_key":"GEHEIM-SCHLUESSEL","client_email":"a@b","token_uri":"https://oauth2.googleapis.com/token"}`), 0o600)
	t.Setenv("RELAY_FCM_CREDENTIALS_FILE", p)
	var out, errb bytes.Buffer
	if rc := Run([]string{"serve", "--data", t.TempDir(), "--listen", "127.0.0.1:0"}, &out, &errb); rc != 1 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	s := errb.String()
	if !strings.HasPrefix(s, "kube-pulse-relay:") || strings.Contains(s, "GEHEIM") {
		t.Fatalf("stderr %q", s)
	}
}

// fcmCredentials schreibt eine gültige Dienstkonto-Datei mit frischem Schlüssel.
func fcmCredentials(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	b, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "kube-puls",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email": "kube-puls-relay@kube-puls.iam.gserviceaccount.com",
		"token_uri":    "https://oauth2.googleapis.com/token",
	})
	p := filepath.Join(t.TempDir(), "fcm.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBadPublicURLRefusesStart(t *testing.T) {
	clearPushEnv(t)
	t.Setenv("RELAY_PUBLIC_URL", "relay.geheim.example")
	var out, errb bytes.Buffer
	if rc := Run([]string{"serve", "--data", t.TempDir(), "--listen", "127.0.0.1:0"}, &out, &errb); rc != 1 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	s := errb.String()
	if !strings.HasPrefix(s, "kube-pulse-relay:") || !strings.Contains(s, "public URL") || strings.Contains(s, "geheim") {
		t.Fatalf("stderr %q", s)
	}
}

func TestBadCVEEveryRefusesStart(t *testing.T) {
	clearPushEnv(t)
	for _, v := range []string{"abc", "-1h"} {
		t.Setenv("RELAY_CVE_EVERY", v)
		var out, errb bytes.Buffer
		if rc := Run([]string{"serve", "--data", t.TempDir(), "--listen", "127.0.0.1:0"}, &out, &errb); rc != 1 || !strings.Contains(errb.String(), "cve-every") {
			t.Fatalf("%s: rc=%d stderr=%s", v, rc, errb.String())
		}
	}
}

func TestBadCVEURLRefusesStart(t *testing.T) {
	clearPushEnv(t)
	var out, errb bytes.Buffer
	if rc := Run([]string{"serve", "--data", t.TempDir(), "--listen", "127.0.0.1:0", "--cve-osv-url", "ftp://x"}, &out, &errb); rc != 1 || !strings.Contains(errb.String(), "cve") {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
}
