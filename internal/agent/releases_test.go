package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/k8srelease"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

func releaseServer(t *testing.T, body any) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/kubernetes/releases" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func collectInfo(t *testing.T, apiServer string, tr *releaseTracker, nodes ...*corev1.Node) pulse.Pulse {
	t.Helper()
	cs := fake.NewSimpleClientset()
	for _, n := range nodes {
		if err := cs.Tracker().Add(n); err != nil {
			t.Fatal(err)
		}
	}
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: apiServer}
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	a.releases = tr
	a.collect(context.Background())
	p, ok := a.store.Get()
	if !ok {
		t.Fatal("no pulse")
	}
	return p
}

// Verhalten: Mit Liste nennt der Puls neueren Patch und Support-Ende, ohne
// Liste (kein Relay, noch nicht geladen, Relay kennt sie nicht) nur die
// eigenen Versionen und ob sie von einem Anbieter stammen. Die Ampel bleibt in jedem Fall grün.
func TestCollectClusterInfo(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	list := k8srelease.List{Generated: time.Now(), Releases: []k8srelease.Release{{Release: "1.35", Latest: "1.35.12", EOL: "2020-02-28"}}}
	srv := releaseServer(t, list)
	loaded := newReleaseTracker(srv.URL+releaseListPath, srv.Client(), time.Now, quiet)
	if err := loaded.fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	old := newReleaseTracker(srv.URL+"/old-relay", srv.Client(), time.Now, quiet)
	if err := old.fetch(context.Background()); err == nil {
		t.Fatal("404 accepted")
	}
	const gke, gkeNew = "v1.35.6-gke.100", "v1.36.0-gke.1"
	eol := time.Date(2020, 2, 28, 0, 0, 0, 0, time.UTC)
	node := readyNodeWithKubelet("n1", "v1.35.4")
	node.Status.NodeInfo.OSImage = "Talos (v1.13.1)"
	for name, tc := range map[string]struct {
		version string
		tr      *releaseTracker
		want    pulse.ClusterInfo
	}{
		"newer patch, support over": {"v1.35.6", loaded, pulse.ClusterInfo{APIServer: "v1.35.6", NewerPatch: "1.35.12", SupportEnds: eol}},
		"newest patch":              {"v1.35.12", loaded, pulse.ClusterInfo{APIServer: "v1.35.12", SupportEnds: eol}},
		"managed":                   {gke, loaded, pulse.ClusterInfo{APIServer: gke, SupportEnds: eol, Managed: true}},
		"managed, no relay":         {gke, nil, pulse.ClusterInfo{APIServer: gke, Managed: true}},
		"not in the list":           {"v1.36.0", loaded, pulse.ClusterInfo{APIServer: "v1.36.0"}},
		"managed, not in the list":  {gkeNew, loaded, pulse.ClusterInfo{APIServer: gkeNew, Managed: true}},
		"no relay":                  {"v1.35.6", nil, pulse.ClusterInfo{APIServer: "v1.35.6"}},
		"older relay":               {"v1.35.6", old, pulse.ClusterInfo{APIServer: "v1.35.6"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := collectInfo(t, tc.version, tc.tr, node.DeepCopy())
			if got := p.ClusterInfo.ListTime; got.IsZero() != (tc.tr != loaded) {
				t.Errorf("list time %v", got)
			}
			p.ClusterInfo.ListTime = time.Time{}
			if p.ClusterInfo != tc.want {
				t.Errorf("%+v, want %+v", p.ClusterInfo, tc.want)
			}
			if p.KubeletVersions["v1.35.4"] != 1 || p.Systems["Talos (v1.13.1)"] != 1 {
				t.Errorf("nodes: %v %v", p.KubeletVersions, p.Systems)
			}
			if p.Status != pulse.StatusGreen {
				t.Errorf("status %v, want green", p.Status)
			}
		})
	}
}

// Verhalten: Eine leere oder kaputte Antwort verdrängt die gute Liste nicht.
func TestReleaseTrackerKeepsLastList(t *testing.T) {
	var body any = k8srelease.List{Generated: time.Now(), Releases: []k8srelease.Release{{Release: "1.35", Latest: "1.35.12", EOL: "2027-02-28"}}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(body) }))
	defer srv.Close()
	tr := newReleaseTracker(srv.URL, srv.Client(), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := tr.fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{map[string]any{}, nil, "x", k8srelease.List{Generated: time.Now().Add(48 * time.Hour)}} {
		body = bad
		if err := tr.fetch(context.Background()); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if got := tr.Info("v1.35.6"); got.NewerPatch != "1.35.12" {
		t.Fatalf("list lost: %+v", got)
	}
}

// Verhalten: Ein mit Push gestarteter Agent holt die Liste selbst und nennt
// den neueren Patch im Puls.
func TestRunFetchesReleases(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "push_key")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("0f", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := releaseServer(t, k8srelease.List{Generated: time.Now(), Releases: []k8srelease.Release{{Release: "1.35", Latest: "1.35.12", EOL: "2027-02-28"}}})
	cs := fake.NewSimpleClientset()
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.35.6"}
	a, _ := newTestAgent(t, cs, config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: freeAddr(t), PushKeyFile: keyFile, RelayURL: srv.URL})
	a.relayClient = srv.Client()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	if !waitFor(5*time.Second, func() bool { p, ok := a.store.Get(); return ok && p.ClusterInfo.NewerPatch == "1.35.12" }) {
		t.Fatal("the running agent does not use the release list")
	}
}
