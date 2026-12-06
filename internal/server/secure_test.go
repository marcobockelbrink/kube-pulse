package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type secureEnv struct {
	addr     string
	pki      *authtest.PKI
	idp      *authtest.Provider
	allowed  atomic.Bool
	sarDown  atomic.Bool
	logs     *syncBuffer
	certFile string
	keyFile  string
}

type envOpts struct {
	recheck, maxStream, reload time.Duration
}

func newSecureEnv(t *testing.T, o envOpts) *secureEnv {
	t.Helper()
	if o.recheck == 0 {
		o.recheck = time.Minute
	}
	if o.maxStream == 0 {
		o.maxStream = time.Hour
	}
	if o.reload == 0 {
		o.reload = time.Hour
	}
	e := &secureEnv{pki: authtest.NewPKI(t), idp: authtest.NewProvider(t), logs: &syncBuffer{}}
	e.allowed.Store(true)

	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "subjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if e.sarDown.Load() {
			return true, nil, io.ErrUnexpectedEOF
		}
		sar := a.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status.Allowed = e.allowed.Load()
		return true, sar, nil
	})
	verifier := auth.NewVerifier(context.Background(),
		[]auth.IssuerConfig{{Name: "kc", URL: e.idp.URL(), Audience: "kube-pulse", GroupsClaim: "groups"}}, e.idp.Client())
	authn := auth.NewAuthenticator(verifier, auth.NewSARAuthorizer(cs), nil)

	dir := t.TempDir()
	var caFile string
	e.certFile, e.keyFile, caFile = e.pki.WriteFiles(t, dir)
	logger := slog.New(slog.NewTextHandler(e.logs, nil))
	reloader, err := NewCertReloader(e.certFile, e.keyFile, caFile, logger)
	if err != nil {
		t.Fatalf("NewCertReloader: %v", err)
	}

	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 7})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.addr = lis.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go reloader.Run(ctx, o.reload)
	go func() {
		_ = Serve(ctx, lis, New(store, 50*time.Millisecond), Security{
			TLS: reloader.TLSConfig(), Auth: authn, Logger: logger,
			RecheckEvery: o.recheck, MaxStream: o.maxStream,
		})
	}()
	return e
}

func (e *secureEnv) token(t *testing.T, sub string, ttl time.Duration) string {
	t.Helper()
	return e.idp.Token(t, map[string]any{"sub": sub, "aud": "kube-pulse", "preferred_username": sub,
		"exp": time.Now().Add(ttl).Unix()})
}

func (e *secureEnv) client(t *testing.T, cert *tls.Certificate) kubepulsev1.PulseServiceClient {
	t.Helper()
	cfg := &tls.Config{RootCAs: e.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	conn, err := grpc.NewClient(e.addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return kubepulsev1.NewPulseServiceClient(conn)
}

func withToken(tok string) context.Context {
	// the deadline bounds each call; tests are short-lived, so no cancel needed
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = cancel
	if tok == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
}

func code(err error) codes.Code { return status.Code(err) }

func TestHandshakeFailsWithoutClientCert(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	_, err := e.client(t, nil).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if err == nil || code(err) != codes.Unavailable {
		t.Fatalf("expected handshake failure (Unavailable), got %v", err)
	}
}

func TestHandshakeFailsWithForeignCA(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ForeignClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if err == nil || code(err) != codes.Unavailable {
		t.Fatalf("expected handshake failure (Unavailable), got %v", err)
	}
}

func TestNoTokenUnauthenticated(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(""), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", err)
	}
}

func TestTokenOtherPersonPermissionDenied(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "bob", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied, got %v", err)
	}
}

func TestNoRBACPermissionDenied(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	e.allowed.Store(false)
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied, got %v", err)
	}
}

func TestSARUnavailable(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	e.sarDown.Store(true)
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable, got %v", err)
	}
	if strings.Contains(status.Convert(err).Message(), "EOF") {
		t.Errorf("internal error details leaked to client: %q", status.Convert(err).Message())
	}
}

func TestAuthorizedUnaryAndStream(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	cl := e.client(t, &c)
	tok := e.token(t, "alice", time.Hour)

	p, err := cl.GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{})
	if err != nil || p.PodsTotal != 7 {
		t.Fatalf("GetPulse: %v %+v", err, p)
	}
	stream, err := cl.WatchPulse(withToken(tok), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := stream.Recv(); err != nil || p.PodsTotal != 7 {
		t.Fatalf("Recv: %v %+v", err, p)
	}
}

func TestStreamEndsWhenPermissionRevoked(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: 100 * time.Millisecond})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	e.allowed.Store(false)
	for {
		if _, err = stream.Recv(); err != nil {
			break
		}
	}
	if code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied after revocation, got %v", err)
	}
}

func TestStreamEndsAtTokenExpiry(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withToken(e.token(t, "alice", 1500*time.Millisecond)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for {
		if _, err = stream.Recv(); err != nil {
			break
		}
	}
	if code(err) != codes.Unauthenticated || time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("expected Unauthenticated at token expiry, got %v after %s", err, time.Since(start))
	}
}

func TestCertReloadPicksUpNewServerCert(t *testing.T) {
	e := newSecureEnv(t, envOpts{reload: 50 * time.Millisecond})
	serialOf := func() string {
		conn, err := tls.Dial("tcp", e.addr, &tls.Config{RootCAs: e.pki.ServerCAPool(), ServerName: "localhost",
			Certificates: []tls.Certificate{e.pki.ClientCert(t, "kc", "alice")}, NextProtos: []string{"h2"}})
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer func() { _ = conn.Close() }()
		return conn.ConnectionState().PeerCertificates[0].SerialNumber.String()
	}
	before := serialOf()
	cert, key := e.pki.NewServerCert(t)
	// write key first, then cert (cert-manager writes both; reloader must cope)
	if err := os.WriteFile(e.keyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.certFile, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if serialOf() != before {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("server certificate was not reloaded")
}

func TestAuditLogHasIdentityButNoToken(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	tok := e.token(t, "alice", time.Hour)
	if _, err := e.client(t, &c).GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatal(err)
	}
	_, _ = e.client(t, &c).GetPulse(withToken(e.token(t, "bob", time.Hour)), &kubepulsev1.GetPulseRequest{})

	logs := e.logs.String()
	for _, want := range []string{"audit=true", "sub=alice", "issuer=kc", "result=OK", "result=PermissionDenied", "method=/kubepulse.v1.PulseService/GetPulse"} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit log misses %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, tok) || strings.Contains(logs, "Bearer") {
		t.Error("audit log must never contain the token")
	}
}
