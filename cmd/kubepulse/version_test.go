package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/version"
)

// captureStdout runs f and returns what it wrote to os.Stdout.
func captureStdout(t *testing.T, f func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old; _ = r.Close() })
	runErr := f()
	os.Stdout = old
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out), runErr
}

// `kubepulse --version` (also -version and version) prints the build version
// and succeeds without reading or creating the credential store.
func TestVersionPrintsBuildVersion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(cfg, "kubepulse") // where cli.DefaultStore keeps credentials
	old := version.Version
	version.Version = "9.8.7"
	t.Cleanup(func() { version.Version = old })

	for _, cmd := range []string{"--version", "-version", "version"} {
		out, err := captureStdout(t, func() error { return run(context.Background(), cmd, nil) })
		if err != nil {
			t.Fatalf("%s: error %v", cmd, err)
		}
		if out != "kubepulse 9.8.7\n" {
			t.Fatalf("%s: output %q, want %q", cmd, out, "kubepulse 9.8.7\n")
		}
	}
	if _, err := os.Stat(store); !os.IsNotExist(err) {
		t.Fatalf("credential store %s was touched: %v", store, err)
	}
}
