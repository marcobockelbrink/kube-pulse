package server

import (
	"bufio"
	"io"
	"io/fs"
	"log/slog"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/pushapi"
	"github.com/kubemobadmin/kube-pulse/internal/relay/releasefeed"
)

// caddyPaths liest alle Pfade aus `@name path …`-Matchern der Beispiel-Site.
func caddyPaths(t *testing.T, name string) []string {
	t.Helper()
	f, err := os.DirFS("../../../deploy/relay").Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 3 && strings.HasPrefix(fields[0], "@") && fields[1] == "path" {
			out = append(out, fields[2:]...)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// caddyMatch bildet Caddys path-Matcher nach: `*` am Ende = Präfix, sonst exakt.
func caddyMatch(pattern, path string) bool {
	if p, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(path, p)
	}
	return pattern == path
}

// Verhalten: Jede Route, die der Relay bedient, reicht die Beispiel-Site von
// Caddy durch – sonst bekommt der Agent 404 und meldet sich nie an.
func TestCaddyfileExampleCoversAllRoutes(t *testing.T) {
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Senders: deliver.Router{"ios": &deliver.Fake{}},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	paths := caddyPaths(t, "Caddyfile.example")
	for _, r := range []struct{ method, path string }{
		{"POST", "/v1/feedback"},
		{"GET", "/healthz"},
		{"PUT", "/v1/subscriptions/" + testCID + "/" + testCID},
		{"DELETE", "/v1/subscriptions/" + testCID + "/" + testCID},
		{"POST", "/v1/clusters/" + testCID + "/status"},
	} {
		// Der Relay bedient die Route (nicht die Sammel-404).
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, httptest.NewRequest(r.method, r.path, strings.NewReader("{}")))
		if strings.Contains(w.Body.String(), `"not_found"`) {
			t.Fatalf("%s %s: relay does not serve this route", r.method, r.path)
		}
		covered := false
		for _, p := range paths {
			if caddyMatch(p, r.path) {
				covered = true
			}
		}
		if !covered {
			t.Errorf("Caddyfile.example does not forward %s %s (matcher paths %v)", r.method, r.path, paths)
		}
	}
}

// caddyLimit liest die Größengrenze, die eine Site für einen Pfad setzt: die
// erste `max_size` nach dem Matcher, der auf den Pfad passt.
func caddyLimit(t *testing.T, file, path string) int64 {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("../../../deploy/relay"), file)
	if err != nil {
		t.Fatal(err)
	}
	matched := false
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		switch {
		case len(f) >= 3 && strings.HasPrefix(f[0], "@") && f[1] == "path":
			matched = slices.ContainsFunc(f[2:], func(p string) bool { return caddyMatch(p, path) })
		case matched && len(f) == 2 && f[0] == "max_size":
			num, unit := strings.TrimRight(f[1], "KMiB"), int64(1)
			switch f[1][len(num):] {
			case "KiB":
				unit = 1 << 10
			case "MiB":
				unit = 1 << 20
			default:
				t.Fatalf("%s: unknown unit in %q", file, f[1])
			}
			n, err := strconv.ParseInt(num, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n * unit
		}
	}
	t.Fatalf("%s: no max_size for %s", file, path)
	return 0
}

// Verhalten: Caddy lässt jeden Statusbericht durch, den der Relay annimmt.
// Sonst bekäme der Agent bei vielen Hinweisen 413 und ließe sie eine Stunde weg.
func TestCaddyfilesAllowLargestStatusReport(t *testing.T) {
	for _, file := range []string{"Caddyfile.example", "kube-puls-relay.caddy"} {
		t.Run(file, func(t *testing.T) {
			got := caddyLimit(t, file, "/v1/clusters/"+testCID+"/status")
			if want := int64(pushapi.StatusBodyLimit()); got < want {
				t.Errorf("max_size %d bytes, relay accepts %d", got, want)
			}
		})
	}
}

// Verhalten: Beide Caddy-Dateien reichen auch die Listen für die Agenten durch.
func TestCaddyfilesForwardLists(t *testing.T) {
	for _, file := range []string{"Caddyfile.example", "kube-puls-relay.caddy"} {
		paths := caddyPaths(t, file)
		for _, route := range []string{cvefeed.Route, releasefeed.Route} {
			if !slices.ContainsFunc(paths, func(p string) bool { return caddyMatch(p, route) }) {
				t.Errorf("%s does not forward %s (matcher paths %v)", file, route, paths)
			}
		}
	}
}
