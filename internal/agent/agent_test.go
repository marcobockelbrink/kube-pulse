package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/i18n"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

func TestPulseLoopStoresPulse(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	a := &Agent{
		cfg:    config.Config{PulseInterval: 20 * time.Millisecond},
		logger: newLogger("error"),
		tr:     tr,
		store:  &pulse.Store{},
	}
	a.setClientset(cs)

	ctx, cancel := context.WithCancel(context.Background())
	go a.pulseLoop(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := a.store.Get(); ok && p.PodsTotal == 1 && p.PodsRunning == 1 {
			cancel()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	t.Fatal("pulse was not stored")
}

// testSecurity is the security material of a test agent (PKI + OIDC provider).
type testSecurity struct {
	pki *authtest.PKI
	idp *authtest.Provider
}

// newTestAgent builds an Agent with an already connected fake clientset and a
// complete security configuration (mTLS files, OIDC issuer, RBAC allows).
func newTestAgent(t *testing.T, cs *fake.Clientset, cfg config.Config) (*Agent, *testSecurity) {
	t.Helper()
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	sec := &testSecurity{pki: authtest.NewPKI(t), idp: authtest.NewProvider(t)}
	dir := t.TempDir()
	certFile, keyFile, caFile := sec.pki.WriteFiles(t, dir)
	oidcFile := filepath.Join(dir, "issuers.yaml")
	if err := os.WriteFile(oidcFile, []byte("issuers:\n  - name: kc\n    url: "+sec.idp.URL()+"\n    audience: kube-pulse\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg.TLSCert == "" {
		cfg.TLSCert, cfg.TLSKey, cfg.ClientCA, cfg.OIDCConfig = certFile, keyFile, caFile, oidcFile
	}
	if cfg.PodNamespace == "" {
		cfg.PodNamespace = "kube-pulse" // as the chart sets it; revocations need it
	}
	cs.PrependReactor("create", "subjectaccessreviews", func(act k8stesting.Action) (bool, runtime.Object, error) {
		sar := act.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status.Allowed = true
		return true, sar, nil
	})
	a := &Agent{
		cfg:        cfg,
		logger:     newLogger("error"),
		tr:         tr,
		store:      &pulse.Store{},
		oidcClient: sec.idp.Client(),
		dyn:        newDynamic(), // an empty cluster: revocations load at once
	}
	a.setClientset(cs)
	return a, sec
}

// client dials addr with a device certificate and token for "alice".
func (s *testSecurity) client(t *testing.T, addr string) (kubepulsev1.PulseServiceClient, context.Context) {
	t.Helper()
	cert := s.pki.ClientCert(t, "kc", "alice")
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: s.pki.ServerCAPool(), ServerName: "localhost", Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13,
	})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// issuers.yaml has no dpop key, so the default (required) applies: the
	// token is DPoP-bound to the device key.
	tok := s.idp.Token(t, map[string]any{"sub": "alice", "aud": "kube-pulse",
		"cnf": map[string]any{"jkt": auth.ThumbprintP256(cert.Leaf.PublicKey.(*ecdsa.PublicKey))}})
	return kubepulsev1.NewPulseServiceClient(conn), metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+tok)
}

// waitFor polls cond until it is true or the timeout expires.
func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// Verhalten: Jede Replika sammelt selbst und braucht dafür keine Lease
// (keine Leader Election, keine Schreibrechte im Cluster).
func TestRunCollectsWithoutLease(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	// pick a free port, then let the agent bind it
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	a, sec := newTestAgent(t, cs, config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: addr})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	client, callCtx := sec.client(t, addr)
	if !waitFor(3*time.Second, func() bool {
		p, err := client.GetPulse(callCtx, &kubepulsev1.GetPulseRequest{})
		return err == nil && p.PodsRunning == 1
	}) {
		t.Fatal("replica does not serve its own pulse over gRPC")
	}
	cancel()
	<-done
	for _, act := range cs.Actions() {
		// The node watch (tracker for vanished nodes) is the one read-only
		// exception: it needs get/list/watch on nodes, which exist already.
		nodeWatch := act.GetVerb() == "watch" && act.GetResource().Resource == "nodes"
		// /version is readable by every account and needs no RBAC.
		version := act.GetVerb() == "get" && act.GetResource().Resource == "version"
		if act.GetVerb() != "list" && act.GetResource().Resource != "subjectaccessreviews" && !nodeWatch && !version {
			t.Errorf("agent must only list resources (and ask RBAC), got %s %s", act.GetVerb(), act.GetResource().Resource)
		}
	}
}

// Verhalten: Ist der gRPC-Port belegt, startet der Agent nicht stillschweigend
// ohne API, sondern Run endet mit einem Fehler.
func TestRunFailsWhenGRPCPortIsTaken(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = busy.Close() }()

	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{
		PulseInterval: 50 * time.Millisecond,
		GRPCAddr:      busy.Addr().String(),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := a.Run(ctx); err == nil {
		t.Fatal("expected Run to fail because the gRPC port is taken, got nil")
	}
	if ctx.Err() != nil {
		t.Fatal("Run only returned after the timeout; it should fail right away")
	}
}

// Verhalten: Ohne vollständige Sicherheitskonfiguration (Server-Zertifikat,
// Client-CA, OIDC-Issuer) startet der Agent nicht – es gibt keinen
// Klartext- oder Ohne-Anmeldung-Betrieb.
func TestAgentRefusesToStartWithoutSecurityConfig(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.yaml")
	if err := os.WriteFile(empty, []byte("issuers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	cases := map[string]func(c *config.Config){
		"no server cert":  func(c *config.Config) { c.TLSCert = missing },
		"no server key":   func(c *config.Config) { c.TLSKey = missing },
		"no client CA":    func(c *config.Config) { c.ClientCA = missing },
		"no OIDC config":  func(c *config.Config) { c.OIDCConfig = missing },
		"no OIDC issuers": func(c *config.Config) { c.OIDCConfig = empty },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: "127.0.0.1:0"})
			mutate(&a.cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := a.Run(ctx); err == nil {
				t.Fatal("expected Run to refuse to start, got nil")
			}
			if ctx.Err() != nil {
				t.Fatal("Run only returned after the timeout; it must refuse right away")
			}
		})
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// Verhalten: Ohne Enrollment-CA startet der Agent normal, aber ohne
// Anmelde-Port.
func TestAgentWithoutEnrollCAHasNoEnrollListener(t *testing.T) {
	pulseAddr, enrollAddr := freeAddr(t), freeAddr(t)
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: pulseAddr, EnrollAddr: enrollAddr})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	client, callCtx := sec.client(t, pulseAddr)
	if !waitFor(3*time.Second, func() bool { _, err := client.GetPulse(callCtx, &kubepulsev1.GetPulseRequest{}); return err == nil }) {
		t.Fatal("pulse API must work without enrollment CA")
	}
	if c, err := net.DialTimeout("tcp", enrollAddr, 300*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatal("enroll port must not be open without enrollment CA")
	}
	cancel()
	<-done
}

// Verhalten (Ende zu Ende im Prozess): frischer Login → Gerät anmelden →
// mit dem neuen Zertifikat den Puls lesen.
func TestAgentEnrollEndToEnd(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	pulseAddr, enrollAddr := freeAddr(t), freeAddr(t)
	a, sec := newTestAgent(t, cs, config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: pulseAddr, EnrollAddr: enrollAddr, EnrollRatePerIP: 30})
	a.cfg.EnrollCACert, a.cfg.EnrollCAKey = sec.pki.WriteIntermediate(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	// default policy (required): the token is DPoP-bound to the device key
	tok := sec.idp.Token(t, map[string]any{"sub": "alice", "aud": "kube-pulse", "auth_time": time.Now().Unix(),
		"cnf": map[string]any{"jkt": auth.ThumbprintP256(&key.PublicKey)}})
	authCtx := func() context.Context {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		t.Cleanup(cancel)
		return metadata.AppendToOutgoingContext(c, "authorization", "Bearer "+tok)
	}
	econn, err := grpc.NewClient(enrollAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: sec.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13})))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = econn.Close() }()
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	var resp *kubepulsev1.EnrollDeviceResponse
	if !waitFor(3*time.Second, func() bool {
		resp, err = kubepulsev1.NewEnrollServiceClient(econn).EnrollDevice(authCtx(), &kubepulsev1.EnrollDeviceRequest{CsrDer: csr})
		return err == nil
	}) {
		t.Fatalf("enroll: %v", err)
	}

	device := tls.Certificate{Certificate: resp.CertificateChainDer, PrivateKey: key}
	pconn, err := grpc.NewClient(pulseAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: sec.pki.ServerCAPool(), ServerName: "localhost", Certificates: []tls.Certificate{device}, MinVersion: tls.VersionTLS13})))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pconn.Close() }()
	if !waitFor(3*time.Second, func() bool {
		p, err := kubepulsev1.NewPulseServiceClient(pconn).GetPulse(authCtx(), &kubepulsev1.GetPulseRequest{})
		return err == nil && p.PodsRunning == 1
	}) {
		t.Fatal("enrolled device cannot read the pulse")
	}
	cancel()
	<-done
}

func peerPod(name, ns string, labels map[string]string, started time.Time) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: pulse.AgentContainerName,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(started)}},
			}},
		},
	}
}

func peerAgent(t *testing.T, cs *fake.Clientset, cfg config.Config, logs *bytes.Buffer) *Agent {
	t.Helper()
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{cfg: cfg, logger: slog.New(slog.NewTextHandler(logs, nil)), tr: tr, store: &pulse.Store{}}
	a.setClientset(cs)
	return a
}

func isPeerList(act k8stesting.Action) bool {
	la, ok := act.(k8stesting.ListAction)
	return ok && !la.GetListRestrictions().Labels.Empty()
}

// Verhalten: Die Abdeckung reicht bis zum Start des ältesten bereiten
// Geschwister-Pods im eigenen Namespace; fremde Namespaces zählen nicht.
func TestCollectSetsPeersSinceFromOwnPods(t *testing.T) {
	lbl := map[string]string{"app": "kp"}
	now := time.Now()
	cs := fake.NewSimpleClientset(
		peerPod("kp-a", "kp", lbl, now.Add(-1*time.Hour)),
		peerPod("kp-b", "kp", lbl, now.Add(-2*time.Hour)),
		peerPod("other", "elsewhere", lbl, now.Add(-5*time.Hour)),
	)
	a := peerAgent(t, cs, config.Config{PodNamespace: "kp", PeerSelector: "app=kp"}, &bytes.Buffer{})
	a.collect(context.Background())
	got := a.store.History(time.Time{}).CoveredSince
	if want := now.Add(-2 * time.Hour); !got.Equal(want) {
		t.Errorf("CoveredSince = %v, want %v", got, want)
	}
}

// Verhalten: Schlägt die Geschwister-Abfrage fehl, gilt der eigene Start,
// der Puls wird trotzdem gespeichert und nur der Übergang wird gewarnt.
func TestCollectPeerListErrorKeepsOwnStart(t *testing.T) {
	lbl := map[string]string{"app": "kp"}
	cs := fake.NewSimpleClientset(peerPod("kp-a", "kp", lbl, time.Now().Add(-time.Hour)))
	cs.PrependReactor("list", "pods", func(act k8stesting.Action) (bool, runtime.Object, error) {
		if isPeerList(act) {
			return true, nil, errors.New("boom")
		}
		return false, nil, nil
	})
	var logs bytes.Buffer
	a := peerAgent(t, cs, config.Config{PodNamespace: "kp", PeerSelector: "app=kp"}, &logs)
	a.collect(context.Background())
	a.collect(context.Background())
	a.collect(context.Background())
	if _, ok := a.store.Get(); !ok {
		t.Fatal("pulse not stored")
	}
	h := a.store.History(time.Time{})
	if !h.CoveredSince.Equal(h.RecordingSince) || h.CoveredSince.IsZero() {
		t.Errorf("CoveredSince = %v, want own start %v", h.CoveredSince, h.RecordingSince)
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Errorf("want 1 warning for 3 failing pulses, got %d:\n%s", n, logs.String())
	}
}

// Verhalten: Ohne Namespace oder Selector fragt der Agent keine Geschwister ab.
func TestCollectWithoutNamespaceSkipsPeers(t *testing.T) {
	for name, cfg := range map[string]config.Config{
		"no namespace": {PeerSelector: "app=kp"},
		"no selector":  {PodNamespace: "kp"},
	} {
		t.Run(name, func(t *testing.T) {
			cs := fake.NewSimpleClientset(peerPod("kp-a", "kp", map[string]string{"app": "kp"}, time.Now()))
			peerCalls := 0
			cs.PrependReactor("list", "pods", func(act k8stesting.Action) (bool, runtime.Object, error) {
				if isPeerList(act) {
					peerCalls++
				}
				return false, nil, nil
			})
			a := peerAgent(t, cs, cfg, &bytes.Buffer{})
			a.collect(context.Background())
			if peerCalls != 0 {
				t.Errorf("got %d peer list calls, want 0", peerCalls)
			}
		})
	}
}

// Verhalten: Fehler, Erholung, Fehler warnt zweimal (je Übergang ok->Fehler).
func TestCollectPeerListRecoveryWarnsAgain(t *testing.T) {
	lbl := map[string]string{"app": "kp"}
	cs := fake.NewSimpleClientset(peerPod("kp-a", "kp", lbl, time.Now().Add(-time.Hour)))
	calls := 0
	cs.PrependReactor("list", "pods", func(act k8stesting.Action) (bool, runtime.Object, error) {
		if !isPeerList(act) {
			return false, nil, nil
		}
		calls++
		if calls == 2 {
			return false, nil, nil
		}
		return true, nil, errors.New("boom")
	})
	var logs bytes.Buffer
	a := peerAgent(t, cs, config.Config{PodNamespace: "kp", PeerSelector: "app=kp"}, &logs)
	for i := 0; i < 4; i++ { // fail, ok, fail, fail
		a.collect(context.Background())
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 2 {
		t.Errorf("want 2 warnings (fail, ok, fail, fail), got %d:\n%s", n, logs.String())
	}
}

// Verhalten: Hängt der API-Server, kehrt collect nach dem Timeout zurück und
// blockiert den Pulsloop nicht.
func TestCollectReturnsWhenAPIServerHangs(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	t.Cleanup(func() { close(done); srv.Close() })
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	a := peerAgent(t, nil, config.Config{PodNamespace: "kp", PeerSelector: "app=kp"}, &bytes.Buffer{})
	a.setClientset(cs)
	a.apiTimeout = 100 * time.Millisecond
	finished := make(chan struct{})
	go func() { a.collect(context.Background()); close(finished) }()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("collect did not return although the API server hangs")
	}
}

// Behavior: the per-call limit follows the pulse interval (two thirds, at
// least 10 s); the test override wins.
func TestCallTimeoutFollowsPulseInterval(t *testing.T) {
	cases := []struct {
		interval time.Duration
		want     time.Duration
	}{
		{5 * time.Second, 10 * time.Second},
		{15 * time.Second, 10 * time.Second},
		{60 * time.Second, 40 * time.Second},
	}
	for _, c := range cases {
		a := &Agent{cfg: config.Config{PulseInterval: c.interval}}
		if got := a.callTimeout(); got != c.want {
			t.Errorf("interval %v: callTimeout = %v, want %v", c.interval, got, c.want)
		}
	}
	a := &Agent{cfg: config.Config{PulseInterval: time.Minute}, apiTimeout: time.Second}
	if got := a.callTimeout(); got != time.Second {
		t.Errorf("override: callTimeout = %v, want 1s", got)
	}
}

// Verhalten: Ohne Push-Konfiguration gibt es keinen Reporter, keinen
// HTTP-Client für den Relay und keine ausgehende Verbindung.
func TestAgentWithoutPushHasNoReporter(t *testing.T) {
	addr := freeAddr(t)
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: addr})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	client, callCtx := sec.client(t, addr)
	if !waitFor(3*time.Second, func() bool { _, err := client.GetPulse(callCtx, &kubepulsev1.GetPulseRequest{}); return err == nil }) {
		t.Fatal("agent does not serve")
	}
	cancel()
	<-done
	if a.reporter != nil {
		t.Fatal("push is off: no reporter may exist")
	}
}

// Verhalten: Ein ungültiger Push-Schlüssel verhindert den Start; der Schlüssel
// steht nicht in der Fehlermeldung.
func TestAgentRefusesInvalidPushKey(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "push_key")
	if err := os.WriteFile(keyFile, []byte("not-a-key-SECRETCONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: "127.0.0.1:0",
		PushKeyFile: keyFile, RelayURL: "https://relay.example.test"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := a.Run(ctx)
	if err == nil {
		t.Fatal("expected Run to refuse an invalid push key")
	}
	if ctx.Err() != nil {
		t.Fatal("Run must refuse right away")
	}
	if strings.Contains(err.Error(), "SECRETCONTENT") {
		t.Fatalf("error leaks key content: %v", err)
	}
}

// Verhalten: Mit Push meldet der Agent den Status mit gültiger Unterschrift
// an den Relay.
func TestAgentReportsStatusToRelay(t *testing.T) {
	hexKey := strings.Repeat("0f", 32)
	keyFile := filepath.Join(t.TempDir(), "push_key")
	if err := os.WriteFile(keyFile, []byte(hexKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pk, err := pushproto.ParsePushKey(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	keys := pushproto.Derive(pk)
	id := pushproto.ClusterID(keys.Report, keys.Subscribe)

	type seen struct {
		path, ts, sig string
		body          []byte
	}
	reqs := make(chan seen, 4)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { // the CVE list fetch (GET) is not a status report
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		reqs <- seen{r.URL.EscapedPath(), r.Header.Get(pushproto.HeaderTimestamp), r.Header.Get(pushproto.HeaderSignature), b}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	addr := freeAddr(t)
	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: addr,
		PushKeyFile: keyFile, RelayURL: srv.URL})
	a.relayClient = srv.Client()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	select {
	case s := <-reqs:
		if s.path != "/v1/clusters/"+id+"/status" {
			t.Fatalf("path = %s", s.path)
		}
		if err := pushproto.Verify(keys.Report[:], http.MethodPost, s.path, s.ts, s.sig, s.body, time.Now()); err != nil {
			t.Fatalf("signature: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not report to the relay")
	}
	cancel()
	<-done
}

// Verhalten: Beim Beenden meldet sich der Agent beim Relay ab, und Run kehrt
// erst zurück, wenn die Abmeldung angekommen ist.
func TestAgentWaitsForSignOff(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "push_key")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("0f", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	statuses := make(chan string, 16)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { // the CVE list fetch (GET) is not a status report
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var rep pushproto.StatusReport
		_ = json.NewDecoder(r.Body).Decode(&rep)
		if rep.Status == "bye" {
			time.Sleep(150 * time.Millisecond) // langsamer Relay: Run muss warten
		}
		statuses <- rep.Status
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: freeAddr(t),
		PushKeyFile: keyFile, RelayURL: srv.URL})
	a.relayClient = srv.Client()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	select {
	case <-statuses:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not report to the relay")
	}
	time.Sleep(500 * time.Millisecond) // der Reporter hat die Antwort verarbeitet
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not stop")
	}
	var got []string
	for {
		select {
		case s := <-statuses:
			got = append(got, s)
			continue
		default:
		}
		break
	}
	if len(got) == 0 || got[len(got)-1] != "bye" {
		t.Fatalf("statuses after shutdown = %v, want the sign-off to have arrived before Run returned", got)
	}
}
