//go:build e2e

package e2e

// CVE notice end to end: a relay (TLS, real store, notifier, push API and CVE
// list, all in this process) loads its list from a fake OSV and a fake
// official feed; an agent in this process watches docker-lab and fetches the
// list from that relay. Runs without Keycloak or a deployed agent:
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig with context admin@docker-lab> \
//	KUBE_PULSE_E2E_CERTS=<dir from hack/dev-certs.sh> \
//	go test -tags e2e -run TestCVENoticeEndToEnd -v ./test/e2e/
//
// The agent only reads the cluster (nodes, /version, revocations). The fake
// list carries one CVE for exactly the API-server version read from the
// cluster at run time, plus one that never matches (the relay keeps its old
// list when a fetch returns no entries). After the first notice the matching
// CVE is dropped from the fake source and the notice must resolve.
//
// Short intervals: relay list every 2 s, agent fetch every 2 s (test hook,
// see internal/agent/e2e_hooks.go), notifier cooldown 1 s. The replica window
// is 2 min: it must outlast the time between two agent reports (heartbeat
// 15 min, so here only changes report), and it is also the relay's start
// grace period in which notices are only added, never resolved. The notifier
// ticks every 15 s (notify.TickInterval). A run takes about 2.5 minutes.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/agent"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/notify"
	"github.com/kubemobadmin/kube-pulse/internal/relay/pushapi"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	e2eCVE    = "CVE-2099-0001" // matches the API-server version of docker-lab
	fillerCVE = "CVE-2099-0002" // never matches (fixed in 1.0.1)
)

// fakeOSV answers POST /v1/query with the filler and, while matching is set,
// the CVE for the API server.
type fakeOSV struct {
	fixed    string // first fixed API-server version
	matching atomic.Bool
}

func (f *fakeOSV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/query" {
		http.NotFound(w, r)
		return
	}
	vuln := func(id, importPath, severity, fixed string) map[string]any {
		return map[string]any{
			"id": "GHSA-" + id, "aliases": []string{id}, "summary": "e2e test entry",
			"database_specific": map[string]string{"severity": severity},
			"affected": []map[string]any{{
				"package":            map[string]string{"name": "k8s.io/kubernetes", "ecosystem": "Go"},
				"ranges":             []map[string]any{{"type": "SEMVER", "events": []map[string]string{{"introduced": "0"}, {"fixed": fixed}}}},
				"ecosystem_specific": map[string]any{"imports": []map[string]string{{"path": importPath}}},
			}},
		}
	}
	vulns := []map[string]any{vuln(fillerCVE, "k8s.io/kubernetes/pkg/kubelet", "LOW", "1.0.1")}
	if f.matching.Load() {
		vulns = append(vulns, vuln(e2eCVE, "k8s.io/apiserver/pkg/server", "HIGH", f.fixed))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"vulns": vulns})
}

// nextPatch turns "v1.36.2" (or "v1.36.2+k3s1") into "1.36.3".
func nextPatch(t *testing.T, gitVersion string) string {
	t.Helper()
	v := strings.TrimPrefix(gitVersion, "v")
	v, _, _ = strings.Cut(v, "+")
	v, _, _ = strings.Cut(v, "-")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		t.Fatalf("API-server version %q is not major.minor.patch", gitVersion)
	}
	p, err := strconv.Atoi(parts[2])
	if err != nil {
		t.Fatalf("API-server version %q: %v", gitVersion, err)
	}
	return fmt.Sprintf("%s.%s.%d", parts[0], parts[1], p+1)
}

// e2eRelay mirrors the wiring of internal/relay/server.New, with the short
// notifier times the test needs (server.Config does not expose them).
type e2eRelay struct {
	mux    *http.ServeMux
	st     *store.Store
	sender *deliver.Fake
	srv    *httptest.Server
}

func startRelay(ctx context.Context, t *testing.T, osvURL, feedURL string, log *slog.Logger) *e2eRelay {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	sender := &deliver.Fake{}
	senders := deliver.Router{"ios": sender}
	n := notify.New(notify.Config{Store: st, Sender: senders, Log: log,
		ReplicaWindow: 2 * time.Minute, GreenDelay: time.Second, Cooldown: time.Second})
	mux := http.NewServeMux()
	(&pushapi.Handler{Store: st, Notifier: n, Now: time.Now, Log: log,
		NewPerIP: ratelimit.NewDaily(10, 100, time.Now), MaxClusters: 10, MaxDevices: 5, Platforms: senders.Has}).Register(mux)
	feed := cvefeed.New(cvefeed.Merge(cvefeed.NewOSV(cvefeed.NewHTTPClient(), osvURL),
		cvefeed.NewOfficialFeed(cvefeed.NewHTTPClient(), feedURL), log), st, time.Now, log)
	mux.Handle(cvefeed.Route, &cvefeed.Handler{Feed: feed, PerIP: ratelimit.NewDaily(1000, 100, time.Now), Now: time.Now, Log: log})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); n.Run(ctx) }()
	go func() { defer wg.Done(); feed.Run(ctx, 2*time.Second) }()
	srv := httptest.NewUnstartedServer(mux)
	srv.StartTLS()
	t.Cleanup(func() { srv.Close(); wg.Wait(); _ = st.Close() })
	return &e2eRelay{mux: mux, st: st, sender: sender, srv: srv}
}

// subscribe registers an iOS device like the app does (signed with the
// subscribe key), for the notices in noticeMin with their short text, no status
// messages.
func (r *e2eRelay) subscribe(ctx context.Context, keys pushproto.Keys, clusterID, deviceID string, noticeMin map[string]string) (int, string) {
	body, _ := json.Marshal(pushproto.Subscription{Platform: "ios", Token: strings.Repeat("ab", 32), Environment: "production",
		Details: true, NoticeMin: noticeMin})
	path := "/v1/subscriptions/" + clusterID + "/" + deviceID
	ts := time.Now().Unix()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, r.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(pushproto.HeaderTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(pushproto.HeaderSignature, pushproto.Sign(keys.Subscribe[:], http.MethodPut, path, ts, body))
	resp, err := r.srv.Client().Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// noticeCalls returns the fake sender's notice messages with status st.
func (r *e2eRelay) noticeCalls(st string) []deliver.Call {
	var out []deliver.Call
	for _, c := range r.sender.Calls() {
		if c.Message.Status == st {
			out = append(out, c)
		}
	}
	return out
}

func waitFor(ctx context.Context, t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestCVENoticeEndToEnd(t *testing.T) {
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	// the version to hit, read from the cluster (never hard-coded)
	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	info, err := kubernetes.NewForConfigOrDie(restCfg).Discovery().ServerVersion()
	if err != nil {
		t.Fatalf("docker-lab /version: %v", err)
	}
	osv := &fakeOSV{fixed: nextPatch(t, info.GitVersion)}
	osv.matching.Store(true)
	t.Logf("docker-lab API server %s; fake %s fixed in %s", info.GitVersion, e2eCVE, osv.fixed)
	osvSrv := httptest.NewServer(osv)
	defer osvSrv.Close()
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/feed+json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer feedSrv.Close()

	relay := startRelay(ctx, t, osvSrv.URL, feedSrv.URL, log)

	// push key of the cluster; the app derives the same keys from the setup link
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

	cfg := config.Config{LogLevel: "warn", PulseInterval: time.Second, Kubeconfig: kubeconfig, GRPCAddr: freeAddr(t), Lang: "en",
		TLSCert: filepath.Join(certs, "tls.crt"), TLSKey: filepath.Join(certs, "tls.key"), ClientCA: filepath.Join(certs, "ca.crt"),
		OIDCConfig: issuers, MaxConnsPerIP: 64, EnrollRatePerIP: 30, PodNamespace: "kube-pulse",
		PushKeyFile: keyFile, RelayURL: relay.srv.URL}
	a, err := agent.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.SetRelayClientForE2E(relay.srv.Client())
	a.SetCVEEveryForE2E(2 * time.Second)
	agentDone := make(chan error, 1)
	go func() { agentDone <- a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-agentDone; err != nil {
			t.Errorf("agent: %v", err)
		}
	})

	// 1) the pulse carries the finding for the API server
	findings := func() []string {
		p, ok := a.PulseForE2E()
		if !ok || p.CVE.State != pulse.CVEOK {
			return nil
		}
		var ids []string
		for _, f := range p.CVE.Findings {
			ids = append(ids, f.ID)
		}
		return ids
	}
	waitFor(ctx, t, "pulse with "+e2eCVE, time.Minute, func() bool {
		ids := findings()
		return len(ids) == 1 && ids[0] == e2eCVE
	})
	p, _ := a.PulseForE2E()
	if f := p.CVE.Findings[0]; f.Component != "kube-apiserver" || f.Severity != "high" || len(f.Fixed) != 1 || f.Fixed[0] != osv.fixed {
		t.Fatalf("finding = %+v", f)
	}

	// 2) the agent's report reached the relay: one stored tag for kind cve
	wantTag := pushproto.NoticeTag(keys.Detail, "cve", e2eCVE)
	storedTags := func() []string {
		ns, err := relay.st.Notices(ctx, clusterID, "cve")
		if err != nil {
			return []string{"error: " + err.Error()}
		}
		var tags []string
		for _, n := range ns {
			tags = append(tags, n.Tag+"/"+n.Level)
		}
		return tags
	}
	waitFor(ctx, t, "relay storing the cve tag", time.Minute, func() bool {
		tags := storedTags()
		return len(tags) == 1 && tags[0] == wantTag+"/high"
	})

	// 3) a device subscribes (cve from low on) and gets notice_new
	device := strings.Repeat("0d", 16)
	if code, body := relay.subscribe(ctx, keys, clusterID, device, map[string]string{"cve": "low"}); code != http.StatusOK {
		t.Fatalf("subscribe: %d %s", code, body)
	}
	waitFor(ctx, t, "notice_new", time.Minute, func() bool { return len(relay.noticeCalls(pushproto.PushNoticeNew)) > 0 })
	newMsgs := relay.noticeCalls(pushproto.PushNoticeNew)
	if len(newMsgs) != 1 {
		t.Fatalf("notice_new sent %d times, want 1", len(newMsgs))
	}
	m := newMsgs[0].Message
	if m.Kind != "cve" || m.ClusterID != clusterID || m.Level != "high" || m.Count != 1 || deliver.CollapseID(m) != clusterID+"-cve" {
		t.Fatalf("notice_new = %+v", m)
	}
	plain, err := pushproto.OpenNotice(keys.Detail, clusterID, "cve", m.Details)
	if err != nil {
		t.Fatalf("open notice text: %v", err)
	}
	if !strings.Contains(string(plain), e2eCVE) {
		t.Fatalf("notice text does not name %s", e2eCVE)
	}

	// 4) the CVE leaves the source: pulse, relay and device follow
	osv.matching.Store(false)
	waitFor(ctx, t, "pulse without findings", time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && p.CVE.State == pulse.CVEOK && len(p.CVE.Findings) == 0
	})
	waitFor(ctx, t, "notice_resolved", 3*time.Minute, func() bool { return len(relay.noticeCalls(pushproto.PushNoticeResolved)) > 0 })
	res := relay.noticeCalls(pushproto.PushNoticeResolved)[0].Message
	if res.Kind != "cve" || res.ClusterID != clusterID || res.Count != 1 {
		t.Fatalf("notice_resolved = %+v", res)
	}
	waitFor(ctx, t, "relay dropping the cve tag", 30*time.Second, func() bool { return len(storedTags()) == 0 })
	if n := len(relay.noticeCalls(pushproto.PushNoticeNew)); n != 1 {
		t.Fatalf("notice_new sent %d times in total, want 1", n)
	}
}
