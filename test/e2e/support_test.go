//go:build e2e

package e2e

// End of support end to end: a relay (TLS, real store, notifier and push API,
// all in this process) serves the list of Kubernetes releases; an agent in this
// process watches docker-lab, looks its version up in that list and reports the
// notice; a subscribed device gets exactly one message whose sealed text names
// version and day. Runs without Keycloak or a deployed agent:
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig with context admin@docker-lab> \
//	KUBE_PULSE_E2E_CERTS=<dir from hack/dev-certs.sh> \
//	go test -tags e2e -run TestSupportNoticeEndToEnd -v ./test/e2e/
//
// The agent only reads the cluster. The list is the official one from the test
// data of internal/relay/releasefeed; only the last day with support of
// docker-lab's own minor version is moved to ten days from today.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/agent"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/k8srelease"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/releasefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// scheduleEnding returns the official schedule with the support of minor ending
// on day.
func scheduleEnding(t *testing.T, minor, day string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../internal/relay/releasefeed/testdata/schedule.yaml")
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(string(raw), "\n- endOfLifeDate: ")
	found := false
	for i, b := range blocks {
		if i > 0 && strings.Contains(b, "\n  release: \""+minor+"\"\n") {
			_, rest, _ := strings.Cut(b, "\n")
			blocks[i], found = fmt.Sprintf("%q\n%s", day, rest), true
		}
	}
	if !found {
		t.Fatalf("docker-lab runs %s, which the test data does not list as supported: refresh internal/relay/releasefeed/testdata", minor)
	}
	return []byte(strings.Join(blocks, "\n- endOfLifeDate: "))
}

// withPath returns r with another path.
func withPath(r *http.Request, path string) *http.Request {
	c := r.Clone(r.Context())
	c.URL.Path = path
	return c
}

func TestSupportNoticeEndToEnd(t *testing.T) {
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	info, err := kubernetes.NewForConfigOrDie(restCfg).Discovery().ServerVersion()
	if err != nil {
		t.Fatalf("docker-lab /version: %v", err)
	}
	minor, ok := k8srelease.Minor(info.GitVersion)
	if !ok {
		t.Fatalf("API-server version %q", info.GitVersion)
	}
	day := time.Now().UTC().AddDate(0, 0, 10).Format(time.DateOnly)

	// Release list: the official files, served by a local source.
	sched := scheduleEnding(t, minor, day)
	eol, err := os.ReadFile("../../internal/relay/releasefeed/testdata/eol.yaml")
	if err != nil {
		t.Fatal(err)
	}
	osv := &fakeOSV{} // never matches; the relay needs some CVE source
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/schedule.yaml":
			http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(sched))
		case "/eol.yaml":
			http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(eol))
		case "/osv/v1/query":
			osv.ServeHTTP(w, withPath(r, "/v1/query"))
		case "/feed":
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer src.Close()

	relay := startRelay(ctx, t, src.URL+"/osv", src.URL+"/feed", log)
	feed := releasefeed.New(cvefeed.NewHTTPClient(), src.URL+"/schedule.yaml", src.URL+"/eol.yaml", store.ReleaseLists{S: relay.st}, time.Now, log)
	relay.mux.Handle(releasefeed.Route, &cvefeed.Handler{Feed: feed, PerIP: ratelimit.NewDaily(1000, 100, time.Now), Now: time.Now, Log: log,
		Unavailable: releasefeed.ErrorCode})
	feedDone := make(chan struct{})
	go func() { defer close(feedDone); feed.Run(ctx, time.Hour) }()
	t.Cleanup(func() { cancel(); <-feedDone })
	waitFor(ctx, t, "relay release list", 30*time.Second, func() bool {
		resp, err := relay.srv.Client().Get(relay.srv.URL + releasefeed.Route)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	work := t.TempDir()
	var pk [32]byte
	if _, err := rand.Read(pk[:]); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(work, "push.key")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(pk[:])), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := pushproto.Derive(pk)
	clusterID := pushproto.ClusterID(keys.Report, keys.Subscribe)
	issuers := filepath.Join(work, "issuers.yaml")
	if err := os.WriteFile(issuers, []byte(fmt.Sprintf("issuers:\n  - name: keycloak\n    url: %s\n    audience: kube-pulse\n", issuerURL())), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(config.Config{LogLevel: "warn", PulseInterval: time.Second, Kubeconfig: kubeconfig, GRPCAddr: freeAddr(t), Lang: "en",
		TLSCert: filepath.Join(certs, "tls.crt"), TLSKey: filepath.Join(certs, "tls.key"), ClientCA: filepath.Join(certs, "ca.crt"),
		OIDCConfig: issuers, MaxConnsPerIP: 64, EnrollRatePerIP: 30, PodNamespace: "kube-pulse",
		PushKeyFile: keyFile, RelayURL: relay.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	a.SetRelayClientForE2E(relay.srv.Client())
	agentDone := make(chan error, 1)
	go func() { agentDone <- a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-agentDone; err != nil {
			t.Errorf("agent: %v", err)
		}
	})

	// 1) The pulse carries what the list says about docker-lab's version.
	var ci pulse.ClusterInfo
	waitFor(ctx, t, "pulse with the end of support", time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		ci = p.ClusterInfo
		return ok && !ci.SupportEnds.IsZero()
	})
	if ci.APIServer != info.GitVersion || ci.Managed || ci.SupportEnds.Format(time.DateOnly) != day {
		t.Fatalf("cluster info = %+v, want %s ending %s", ci, info.GitVersion, day)
	}
	if ci.NewerPatch != "" && !strings.HasPrefix(ci.NewerPatch, minor+".") {
		t.Fatalf("newer patch %q is of another minor version than %s", ci.NewerPatch, minor)
	}
	t.Logf("docker-lab %s, newer patch %q, support ends %s", ci.APIServer, ci.NewerPatch, day)

	// 2) The report reaches the relay: one tag, of the 14-day step.
	want := pushproto.NoticeTag(keys.Detail, "support", minor+"/14")
	waitFor(ctx, t, "relay storing the support tag", time.Minute, func() bool {
		ns, err := relay.st.Notices(ctx, clusterID, "support")
		return err == nil && len(ns) == 1 && ns[0].Tag == want && ns[0].Level == "due"
	})

	// 3) A subscribed device gets it once, without version or day in plain text.
	subscribe := func() {
		t.Helper()
		if code, body := relay.subscribe(ctx, keys, clusterID, strings.Repeat("0e", 16), map[string]string{"support": "due"}); code != http.StatusOK {
			t.Fatalf("subscribe: %d %s", code, body)
		}
	}
	subscribe()
	waitFor(ctx, t, "notice_new", time.Minute, func() bool { return len(relay.noticeCalls(pushproto.PushNoticeNew)) > 0 })
	// Subscribing again makes the relay evaluate the notice anew; the record of
	// the first message must keep it from sending a second one. The pause avoids
	// the same signature within one second (replay protection).
	time.Sleep(1500 * time.Millisecond)
	subscribe()
	time.Sleep(20 * time.Second) // more than one notifier tick
	calls := relay.sender.Calls()
	if len(calls) != 1 {
		t.Fatalf("%d messages, want exactly one: %+v", len(calls), calls)
	}
	m := calls[0].Message
	if m.Kind != "support" || m.Level != "due" || m.Count != 1 || m.ClusterID != clusterID || deliver.CollapseID(m) != clusterID+"-support" {
		t.Fatalf("message = %+v", m)
	}
	plain, err := pushproto.OpenNotice(keys.Detail, clusterID, "support", m.Details)
	if err != nil {
		t.Fatalf("open notice text: %v", err)
	}
	var d pushproto.SupportDetails
	if err := json.Unmarshal(plain, &d); err != nil || d != (pushproto.SupportDetails{Version: minor, Ends: day}) {
		t.Fatalf("notice text = %s, %v", plain, err)
	}
	sent, _ := json.Marshal(m)
	if regexp.MustCompile(regexp.QuoteMeta(minor) + "|" + day).Match(sent) {
		t.Fatalf("version or day in plain text: %s", sent)
	}
}
