package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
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
	"github.com/kubemobadmin/kube-pulse/internal/enroll"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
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
	caFile   string
	stop     context.CancelFunc
	served   chan struct{}
	store    *pulse.Store
	// entries are the entries of invited devices the authenticator reads.
	entries *deviceEntries
	// sec is the Security the server runs with (for EndDevice).
	sec Security
	// clockOffset shifts the renewal clock (RenewDevice's 20-day rule).
	clockOffset atomic.Int64
	// signer signs renewed (and test) invite certificates with a 60-day
	// enrollment CA below the client root (renew only).
	signer *enroll.Signer
	// signs counts SignInvite calls made by RenewDevice.
	signs atomic.Int64
	// signGate, if set, holds signatures back (see countingSigner).
	signGate atomic.Pointer[chan struct{}]
}

// countingSigner counts the signatures RenewDevice asks for. If gate is
// set, each signature waits until gate is closed or 300 ms passed (to let
// parallel renewals overlap).
type countingSigner struct {
	s    *enroll.Signer
	n    *atomic.Int64
	gate *atomic.Pointer[chan struct{}]
}

func (c countingSigner) SignInvite(csr []byte, person, deviceID string) ([][]byte, time.Time, error) {
	c.n.Add(1)
	if g := c.gate.Load(); g != nil {
		select {
		case <-*g:
		case <-time.After(300 * time.Millisecond):
		}
	}
	return c.s.SignInvite(csr, person, deviceID)
}

type envOpts struct {
	recheck, maxStream, reload time.Duration
	// dpop is the issuer's DPoP policy; empty = "optional", so the tests
	// that predate DPoP keep using unbound tokens.
	dpop string
	// push is the push setup handed to New; nil = push off.
	push *PushInfo
	// minApp is Security.MinAppLevel; 0 = the default version.MinAppLevel.
	minApp int
	// renew enables RenewDevice with a signer over the test PKI.
	renew bool
	// settings enables the cluster settings RPCs; nil = off.
	settings ClusterSettings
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
	if o.dpop == "" {
		o.dpop = "optional"
	}
	e := &secureEnv{pki: authtest.NewPKI(t), idp: authtest.NewProvider(t), logs: &syncBuffer{},
		entries: &deviceEntries{byDev: map[string]invite.Invitation{}}}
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
		[]auth.IssuerConfig{{Name: "kc", URL: e.idp.URL(), Audience: "kube-pulse", GroupsClaim: "groups", DPoP: o.dpop}}, e.idp.Client())
	authn := auth.NewAuthenticator(verifier, auth.NewSARAuthorizer(cs), e.entries, nil)

	dir := t.TempDir()
	e.certFile, e.keyFile, e.caFile = e.pki.WriteFiles(t, dir)
	logger := slog.New(slog.NewTextHandler(e.logs, nil))
	reloader, err := NewCertReloader(e.certFile, e.keyFile, e.caFile, logger)
	if err != nil {
		t.Fatalf("NewCertReloader: %v", err)
	}

	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 7})
	e.store = store
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.addr = lis.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.stop, e.served = cancel, make(chan struct{})
	go reloader.Run(ctx, o.reload)
	e.sec = Security{
		TLS: reloader.TLSConfig(), Auth: authn, Logger: logger,
		RecheckEvery: o.recheck, MaxStream: o.maxStream, MinAppLevel: o.minApp,
		Streams: NewDeviceStreams(),
	}
	srv := New(store, 50*time.Millisecond, o.push)
	if o.renew {
		caCert, caKey := e.pki.NewIntermediate(t, time.Now().Add(-time.Hour), time.Now().Add(60*24*time.Hour))
		e.signer = enroll.NewSigner(caCert, caKey, nil)
		srv.EnableRenew(Renewal{Signer: countingSigner{s: e.signer, n: &e.signs, gate: &e.signGate}, Entries: e.entries, Logger: logger,
			Now: func() time.Time { return time.Now().Add(time.Duration(e.clockOffset.Load())) }})
	}
	if o.settings != nil {
		srv.EnableSettings(o.settings)
	}
	go func() {
		defer close(e.served)
		_ = Serve(ctx, lis, srv, e.sec)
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

// markNewer gives a rotated file a clearly newer time. Linux stamps files with
// a coarse clock (a few ms): without this the new file can carry the same time
// as the first ones and count as unchanged.
func markNewer(t *testing.T, file string) {
	t.Helper()
	newer := time.Now().Add(time.Second)
	if err := os.Chtimes(file, newer, newer); err != nil {
		t.Fatal(err)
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
	markNewer(t, e.certFile)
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

// Verhalten: Übergroße Header (z. B. ein 64-KiB-"Token") werden abgewiesen,
// bevor ein Token dekodiert wird.
func TestOversizedHeadersRejected(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(strings.Repeat("a", 64<<10)), &kubepulsev1.GetPulseRequest{})
	if err == nil || code(err) == codes.Unauthenticated {
		t.Fatalf("oversized headers must be rejected by the transport, got %v", err)
	}
}

// Verhalten: Das Audit-Log nennt bei Ablehnungen den Grund (für
// Missbrauchserkennung), der Client bekommt ihn nicht.
func TestAuditLogHasDenialReason(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "bob", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if strings.Contains(status.Convert(err).Message(), "different persons") {
		t.Error("reason must not be sent to the client")
	}
	if !strings.Contains(e.logs.String(), "different persons") {
		t.Errorf("audit log misses the denial reason:\n%s", e.logs.String())
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "bearer "+e.token(t, "alice", time.Hour))
	if _, err := e.client(t, &c).GetPulse(ctx, &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatalf("RFC 6750: scheme is case-insensitive, got %v", err)
	}
}

func TestStreamEndsWithUnavailableWhenRBACUnreachable(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: 100 * time.Millisecond})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	e.sarDown.Store(true)
	for {
		if _, err = stream.Recv(); err != nil {
			break
		}
	}
	if code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable, got %v", err)
	}
}

func TestStreamEndsAfterMaxLifetime(t *testing.T) {
	e := newSecureEnv(t, envOpts{maxStream: 300 * time.Millisecond})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err = stream.Recv(); err != nil {
			break
		}
	}
	if code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable at max lifetime, got %v", err)
	}
}

func TestRateLimitedReturnsResourceExhausted(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	cl := e.client(t, &c)
	var err error
	for i := 0; i < 11; i++ {
		_, err = cl.GetPulse(withToken("not-a-token"), &kubepulsev1.GetPulseRequest{})
	}
	if code(err) != codes.ResourceExhausted {
		t.Fatalf("expected ResourceExhausted after 10 failures, got %v", err)
	}
}

func TestClientCARotation(t *testing.T) {
	e := newSecureEnv(t, envOpts{reload: 50 * time.Millisecond})
	old := e.pki.ClientCert(t, "kc", "alice")
	e.pki.RotateClientCA(t)
	if err := os.WriteFile(e.caFile, e.pki.ClientCA(), 0o600); err != nil {
		t.Fatal(err)
	}
	markNewer(t, e.caFile)
	fresh := e.pki.ClientCert(t, "kc", "alice")
	tok := e.token(t, "alice", time.Hour)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, errNew := e.client(t, &fresh).GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{})
		_, errOld := e.client(t, &old).GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{})
		if errNew == nil && errOld != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("after rotation the new CA must be trusted and the old one rejected")
}

// Verhalten: Beim Herunterfahren hängt der Server nicht an offenen Streams.
func TestShutdownWithOpenStream(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.stop()
	select {
	case <-e.served:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return within 10s with an open stream")
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("shutdown took %s", time.Since(start))
	}
}

// Verhalten: Geräte-Zertifikate müssen über eine Zwischen-CA ausgestellt sein;
// direkt von der Root-CA signierte werden im Handshake abgelehnt.
func TestDirectRootSignedDeviceCertRejected(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCertFromRoot(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.Unavailable {
		t.Fatalf("certificate signed directly by the root must fail the handshake, got %v", err)
	}
}

// Verhalten: Die Zwischen-CA darf nur Identitäten der konfigurierten Issuer
// ausstellen (Name-Constraints); ein Zertifikat für einen fremden Issuer-Namen
// scheitert schon im Handshake.
func TestNameConstraintsRejectForeignIssuer(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "evil", "alice")
	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	if err == nil || code(err) != codes.Unavailable {
		t.Fatalf("certificate outside the name constraints must fail the handshake, got %v", err)
	}
}

// Verhalten: Ein Einladungs-Zertifikat der Zwischen-CA
// (kubepulse-invite://invite/<person>/<gerät>) besteht den mTLS-Handshake, weil
// die CA den Host "invite" erlaubt; mit einem anderen Host (hier der Person,
// die frühere Form) scheitert schon der Handshake. Ob die Puls-API das Gerät
// danach bedient, ist nicht Teil dieses Tests.
func TestInviteCertHandshake(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	ok := e.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", "0123456789abcdef0123456789abcdef")...)
	if _, err := e.client(t, &ok).GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{}); code(err) == codes.Unavailable {
		t.Fatalf("invite certificate must pass the handshake, got %v", err)
	}
	other := e.pki.ClientCertWithURIs(t, &url.URL{Scheme: "kubepulse-invite", Host: "anna", Path: "/0123456789abcdef0123456789abcdef"})
	if _, err := e.client(t, &other).GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{}); code(err) != codes.Unavailable {
		t.Fatalf("invite URI with host other than invite must fail the handshake, got %v", err)
	}
}

// Verhalten: Ein Einladungs-Zertifikat bekommt an der Puls-API
// PermissionDenied, wenn es mit einem sonst gültigen, an den
// Geräteschlüssel gebundenen OIDC-Token kommt, obwohl sein Eintrag gültig
// ist (ein Einladungs-Gerät sendet nie ein Token), unär wie im Stream.
func TestInviteCertWithOIDCTokenDenied(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.inviteCert(t, "anna", testDevice)
	tok := e.boundToken(t, "anna", c)
	cl := e.client(t, &c)
	if _, err := cl.GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{}); code(err) != codes.PermissionDenied {
		t.Fatalf("GetPulse: expected PermissionDenied, got %v", err)
	}
	stream, err := cl.WatchPulse(withToken(tok), &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	if code(err) != codes.PermissionDenied {
		t.Fatalf("WatchPulse: expected PermissionDenied, got %v", err)
	}
}

// Verhalten: Für die Puls-API selbst reicht ein Token mit altem auth_time
// (z. B. per Refresh erneuert); die Frische gilt nur fürs Geräte-Anmelden.
func TestPulseAcceptsOldAuthTime(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	tok := e.idp.Token(t, map[string]any{"sub": "alice", "aud": "kube-pulse", "auth_time": time.Now().Add(-24 * time.Hour).Unix()})
	if _, err := e.client(t, &c).GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatalf("pulse API must accept an old login: %v", err)
	}
}

// boundToken is a token of sub whose cnf.jkt names the key of cert.
func (e *secureEnv) boundToken(t *testing.T, sub string, cert tls.Certificate) string {
	t.Helper()
	return e.idp.Token(t, map[string]any{"sub": sub, "aud": "kube-pulse", "preferred_username": sub,
		"cnf": map[string]any{"jkt": auth.ThumbprintP256(cert.Leaf.PublicKey.(*ecdsa.PublicKey))}})
}

// Verhalten: Bei dpop: required muss cnf.jkt des Tokens zum Schlüssel des
// Client-Zertifikats passen; sonst Unauthenticated „token not bound to device
// key“. Das Audit vermerkt dpop=bound bzw. dpop=unbound.
func TestPulseRequiresDPoPBoundToken(t *testing.T) {
	e := newSecureEnv(t, envOpts{dpop: "required"})
	c := e.pki.ClientCert(t, "kc", "alice")
	other := e.pki.ClientCert(t, "kc", "alice") // same person, other device key
	notBound := func(t *testing.T, err error) {
		t.Helper()
		if code(err) != codes.Unauthenticated || status.Convert(err).Message() != "token not bound to device key" {
			t.Fatalf("expected Unauthenticated 'token not bound to device key', got %v", err)
		}
	}

	_, err := e.client(t, &c).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{})
	notBound(t, err)
	_, err = e.client(t, &c).GetPulse(withToken(e.boundToken(t, "alice", other)), &kubepulsev1.GetPulseRequest{})
	notBound(t, err)
	if !strings.Contains(e.logs.String(), "dpop=unbound") {
		t.Errorf("audit misses dpop=unbound:\n%s", e.logs)
	}

	if _, err := e.client(t, &c).GetPulse(withToken(e.boundToken(t, "alice", c)), &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatalf("bound token: %v", err)
	}
	if !strings.Contains(e.logs.String(), "dpop=bound") {
		t.Errorf("audit misses dpop=bound:\n%s", e.logs)
	}
}

// Verhalten: Auch ein Stream (WatchPulse) startet bei dpop: required nicht
// mit einem ungebundenen Token.
func TestWatchPulseRequiresDPoPBoundToken(t *testing.T) {
	e := newSecureEnv(t, envOpts{dpop: "required"})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	if code(err) != codes.Unauthenticated || status.Convert(err).Message() != "token not bound to device key" {
		t.Fatalf("expected Unauthenticated 'token not bound to device key', got %v", err)
	}
	stream, err = e.client(t, &c).WatchPulse(withToken(e.boundToken(t, "alice", c)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("bound token: %v", err)
	}
}

// Verhalten: Das Audit vermerkt dpop=unchecked, wenn der Aufruf vor der
// DPoP-Prüfung abgelehnt wurde (hier: Token einer anderen Person).
func TestAuditDPoPUnchecked(t *testing.T) {
	e := newSecureEnv(t, envOpts{dpop: "required"})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, _ = e.client(t, &c).GetPulse(withToken(e.boundToken(t, "bob", c)), &kubepulsev1.GetPulseRequest{})
	for _, line := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(line, "different persons") && !strings.Contains(line, "dpop=unchecked") {
			t.Errorf("person mismatch is rejected before the binding check, want dpop=unchecked:\n%s", line)
		}
	}
	if !strings.Contains(e.logs.String(), "different persons") {
		t.Fatalf("no denial logged:\n%s", e.logs)
	}
}

// Verhalten: ListEvents ist genauso abgesichert wie GetPulse: ungebundenes
// Token, Token zum Schlüssel eines fremden Geräts, Token einer anderen Person
// und fehlendes RBAC werden abgelehnt; der erlaubte Aufruf steht im Audit.
func TestListEventsSecuredLikeGetPulse(t *testing.T) {
	e := newSecureEnv(t, envOpts{dpop: "required"})
	c := e.pki.ClientCert(t, "kc", "alice")
	other := e.pki.ClientCert(t, "kc", "alice") // same person, other device key
	req := &kubepulsev1.ListEventsRequest{}

	if _, err := e.client(t, &c).ListEvents(withToken(""), req); code(err) != codes.Unauthenticated {
		t.Errorf("no token: want Unauthenticated, got %v", err)
	}
	if _, err := e.client(t, &c).ListEvents(withToken(e.token(t, "alice", time.Hour)), req); code(err) != codes.Unauthenticated ||
		status.Convert(err).Message() != "token not bound to device key" {
		t.Errorf("unbound token: want 'token not bound to device key', got %v", err)
	}
	if _, err := e.client(t, &c).ListEvents(withToken(e.boundToken(t, "alice", other)), req); code(err) != codes.Unauthenticated ||
		status.Convert(err).Message() != "token not bound to device key" {
		t.Errorf("token bound to other device: want 'token not bound to device key', got %v", err)
	}
	if _, err := e.client(t, &c).ListEvents(withToken(e.boundToken(t, "bob", c)), req); code(err) != codes.PermissionDenied {
		t.Errorf("token of other person: want PermissionDenied, got %v", err)
	}
	foreign := e.pki.ForeignClientCert(t, "kc", "alice")
	if _, err := e.client(t, &foreign).ListEvents(withToken(e.boundToken(t, "alice", foreign)), req); code(err) != codes.Unavailable {
		t.Errorf("certificate of foreign CA: want handshake failure, got %v", err)
	}
	if _, err := e.client(t, nil).ListEvents(withToken(e.boundToken(t, "alice", c)), req); code(err) != codes.Unavailable {
		t.Errorf("no client certificate: want handshake failure, got %v", err)
	}
	e.allowed.Store(false)
	if _, err := e.client(t, &c).ListEvents(withToken(e.boundToken(t, "alice", c)), req); code(err) != codes.PermissionDenied {
		t.Errorf("no RBAC: want PermissionDenied, got %v", err)
	}
	e.allowed.Store(true)
	resp, err := e.client(t, &c).ListEvents(withToken(e.boundToken(t, "alice", c)), req)
	if err != nil || len(resp.GetEvents()) != 1 || resp.GetRecordingSince() == nil {
		t.Fatalf("bound token: want the start entry, got %v err=%v", resp, err)
	}

	logs := e.logs.String()
	var ok, denied bool
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "method=/kubepulse.v1.PulseService/ListEvents") || !strings.Contains(line, "audit=true") {
			continue
		}
		ok = ok || (strings.Contains(line, "result=OK") && strings.Contains(line, "sub=alice") && strings.Contains(line, "dpop=bound"))
		denied = denied || strings.Contains(line, "result=PermissionDenied")
	}
	if !ok || !denied {
		t.Errorf("audit misses ListEvents lines (ok=%v denied=%v):\n%s", ok, denied, logs)
	}
}

// Verhalten: GetPushConfig ist genauso abgesichert wie GetPulse (mTLS, an das
// Gerät gebundenes Token, RBAC) und liefert nur dem berechtigten Aufrufer die
// Schlüssel; der erlaubte Aufruf steht im Audit.
func TestGetPushConfigRequiresAuth(t *testing.T) {
	e := newSecureEnv(t, envOpts{dpop: "required", push: testPushInfo(t)})
	c := e.pki.ClientCert(t, "kc", "alice")
	other := e.pki.ClientCert(t, "kc", "alice")
	req := &kubepulsev1.GetPushConfigRequest{}

	if _, err := e.client(t, &c).GetPushConfig(withToken(""), req); code(err) != codes.Unauthenticated {
		t.Errorf("no token: want Unauthenticated, got %v", err)
	}
	if _, err := e.client(t, &c).GetPushConfig(withToken(e.token(t, "alice", time.Hour)), req); code(err) != codes.Unauthenticated ||
		status.Convert(err).Message() != "token not bound to device key" {
		t.Errorf("unbound token: want 'token not bound to device key', got %v", err)
	}
	if _, err := e.client(t, &c).GetPushConfig(withToken(e.boundToken(t, "alice", other)), req); code(err) != codes.Unauthenticated {
		t.Errorf("token bound to other device: want Unauthenticated, got %v", err)
	}
	if _, err := e.client(t, &c).GetPushConfig(withToken(e.boundToken(t, "bob", c)), req); code(err) != codes.PermissionDenied {
		t.Errorf("token of other person: want PermissionDenied, got %v", err)
	}
	if _, err := e.client(t, nil).GetPushConfig(withToken(e.boundToken(t, "alice", c)), req); code(err) != codes.Unavailable {
		t.Errorf("no client certificate: want handshake failure, got %v", err)
	}
	e.allowed.Store(false)
	if _, err := e.client(t, &c).GetPushConfig(withToken(e.boundToken(t, "alice", c)), req); code(err) != codes.PermissionDenied {
		t.Errorf("no RBAC: want PermissionDenied, got %v", err)
	}
	e.allowed.Store(true)
	resp, err := e.client(t, &c).GetPushConfig(withToken(e.boundToken(t, "alice", c)), req)
	if err != nil || resp.GetClusterId() == "" || len(resp.GetSubscribeKey()) != 32 {
		t.Fatalf("bound token: want push config, got %v err=%v", resp, err)
	}

	var ok, denied bool
	for _, line := range strings.Split(e.logs.String(), "\n") {
		if !strings.Contains(line, "method=/kubepulse.v1.PulseService/GetPushConfig") || !strings.Contains(line, "audit=true") {
			continue
		}
		ok = ok || (strings.Contains(line, "result=OK") && strings.Contains(line, "sub=alice"))
		denied = denied || strings.Contains(line, "result=PermissionDenied")
	}
	if !ok || !denied {
		t.Errorf("audit misses GetPushConfig lines (ok=%v denied=%v)", ok, denied)
	}
}

// --- invited devices ---

const (
	testDevice  = "0123456789abcdef0123456789abcdef"
	otherDevice = "fedcba9876543210fedcba9876543210"
)

// deviceEntries is an in-memory auth.DeviceEntries. onLookup, if set, runs
// inside ByDevice after the answer was read (to interleave a delete).
// UpdateStatus behaves like the API server with an instant watch (stale
// resourceVersion: ErrConflict; else bump and replace) unless updErr is set.
type deviceEntries struct {
	mu       sync.Mutex
	ready    error
	byDev    map[string]invite.Invitation
	onLookup func()
	updErr   error
	updates  []invite.Invitation
	// beforeUpdate, if set, runs at the start of UpdateStatus without the lock.
	beforeUpdate func()
}

func (d *deviceEntries) Ready(time.Time) error { d.mu.Lock(); defer d.mu.Unlock(); return d.ready }
func (d *deviceEntries) ByDevice(id string) (invite.Invitation, bool) {
	d.mu.Lock()
	inv, ok := d.byDev[id]
	hook := d.onLookup
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	return inv, ok
}
func (d *deviceEntries) UpdateStatus(_ context.Context, inv invite.Invitation) (invite.Invitation, error) {
	d.mu.Lock()
	hook := d.beforeUpdate
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.updates = append(d.updates, inv)
	if d.updErr != nil {
		return invite.Invitation{}, d.updErr
	}
	cur, ok := d.byDev[inv.DeviceID]
	if !ok { // like the real store: a missing object is not a conflict
		return invite.Invitation{}, fmt.Errorf("invite: invitation %q not found", inv.ID)
	}
	if cur.ResourceVersion != inv.ResourceVersion {
		return invite.Invitation{}, invite.ErrConflict
	}
	n, _ := strconv.Atoi(cur.ResourceVersion)
	inv.ResourceVersion = strconv.Itoa(n + 1)
	d.byDev[inv.DeviceID] = inv
	return inv, nil
}
func (d *deviceEntries) get(id string) invite.Invitation {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.byDev[id]
}
func (d *deviceEntries) writes() int         { d.mu.Lock(); defer d.mu.Unlock(); return len(d.updates) }
func (d *deviceEntries) setUpdErr(err error) { d.mu.Lock(); d.updErr = err; d.mu.Unlock() }
func (d *deviceEntries) setReady(err error)  { d.mu.Lock(); d.ready = err; d.mu.Unlock() }
func (d *deviceEntries) remove(id string)    { d.mu.Lock(); delete(d.byDev, id); d.mu.Unlock() }
func (d *deviceEntries) set(inv invite.Invitation) {
	d.mu.Lock()
	d.byDev[inv.DeviceID] = inv
	d.mu.Unlock()
}

func certSHA256(c tls.Certificate) string {
	sum := sha256.Sum256(c.Leaf.Raw)
	return hex.EncodeToString(sum[:])
}

// inviteCert issues an invite certificate for person/device and records a
// redeemed entry naming it.
func (e *secureEnv) inviteCert(t *testing.T, person, device string) tls.Certificate {
	t.Helper()
	c := e.pki.ClientCertWithURIs(t, authtest.InviteURIs(person, device)...)
	e.entries.set(invite.Invitation{ID: "inv-" + device[:4], ResourceVersion: "1", Person: person, RedeemedAt: time.Now().Add(-time.Hour),
		DeviceID: device, CertSHA256: certSHA256(c), CertNotAfter: c.Leaf.NotAfter})
	return c
}

// recvUntilError reads the stream until it fails (bounded by the call deadline).
func recvUntilError(stream kubepulsev1.PulseService_WatchPulseClient) error {
	for {
		if _, err := stream.Recv(); err != nil {
			return err
		}
	}
}

func noToken(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// Verhalten (Ende zu Ende über mTLS): Ein Einladungs-Zertifikat mit
// gültigem Eintrag bekommt ohne Token den Puls, unär wie im Stream.
func TestInviteCertWithoutTokenGetsPulse(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.inviteCert(t, "anna", testDevice)
	cl := e.client(t, &c)
	if p, err := cl.GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{}); err != nil || p.PodsTotal != 7 {
		t.Fatalf("GetPulse: %v %+v", err, p)
	}
	stream, err := cl.WatchPulse(noToken(t), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := stream.Recv(); err != nil || p.PodsTotal != 7 {
		t.Fatalf("Recv: %v %+v", err, p)
	}
}

// Verhalten: Schon ein leerer oder doppelter authorization-Header führt bei
// einem Einladungs-Zertifikat zu PermissionDenied.
func TestInviteCertWithEmptyOrMultipleAuthHeadersDenied(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.inviteCert(t, "anna", testDevice)
	cl := e.client(t, &c)
	for name, md := range map[string][]string{"empty": {"authorization", ""}, "multiple": {"authorization", "", "authorization", ""}} {
		ctx := metadata.AppendToOutgoingContext(noToken(t), md...)
		if _, err := cl.GetPulse(ctx, &kubepulsev1.GetPulseRequest{}); code(err) != codes.PermissionDenied {
			t.Errorf("%s header: expected PermissionDenied, got %v", name, err)
		}
	}
}

// Verhalten: Fehlender Eintrag und falscher Fingerabdruck sehen für das
// Telefon gleich aus (PermissionDenied „revoked“); das Audit nennt den
// genauen Grund.
func TestInviteDenialsLookAlike(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	missing := e.inviteCert(t, "anna", testDevice)
	e.entries.remove(testDevice)
	mismatch := e.inviteCert(t, "anna", otherDevice)
	inv := e.entries.byDev[otherDevice]
	inv.CertSHA256 = certSHA256(e.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", otherDevice)...))
	e.entries.set(inv)

	_, errMissing := e.client(t, &missing).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{})
	_, errMismatch := e.client(t, &mismatch).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{})
	for _, err := range []error{errMissing, errMismatch} {
		if code(err) != codes.PermissionDenied || status.Convert(err).Message() != "revoked" {
			t.Fatalf("expected PermissionDenied 'revoked', got %v", err)
		}
	}
	if status.Convert(errMissing).Message() != status.Convert(errMismatch).Message() {
		t.Error("missing entry and fingerprint mismatch must look alike")
	}
	var reasons []string
	for _, line := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(line, "result=PermissionDenied") {
			_, r, _ := strings.Cut(line, "reason=")
			reasons = append(reasons, r)
		}
	}
	if len(reasons) != 2 || reasons[0] == reasons[1] || reasons[0] == "" {
		t.Errorf("audit must carry the exact, distinct reasons, got %q:\n%s", reasons, e.logs)
	}
}

// Verhalten: Fehlen der eingeladenen Person die RBAC-Rechte, heißt die
// Antwort PermissionDenied „access_denied“.
func TestInviteRBACDeniedMessage(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	e.allowed.Store(false)
	c := e.inviteCert(t, "anna", testDevice)
	_, err := e.client(t, &c).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.PermissionDenied || status.Convert(err).Message() != "access_denied" {
		t.Fatalf("expected PermissionDenied 'access_denied', got %v", err)
	}
}

// Verhalten: Die regelmäßige Nachprüfung beendet einen Stream eines
// eingeladenen Geräts, sobald sein Eintrag fehlt (auch ohne OnDelete).
func TestInviteStreamEndsAtRecheckWhenEntryGone(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: 100 * time.Millisecond})
	c := e.inviteCert(t, "anna", testDevice)
	stream, err := e.client(t, &c).WatchPulse(noToken(t), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	e.entries.remove(testDevice)
	err = recvUntilError(stream)
	if code(err) != codes.PermissionDenied || status.Convert(err).Message() != "revoked" {
		t.Fatalf("expected PermissionDenied 'revoked' at the recheck, got %v", err)
	}
}

// Verhalten: Ist der Store bei der Nachprüfung veraltet, endet der Stream
// mit Unavailable (die App zeigt „nicht erreichbar“ und verbindet neu),
// nicht mit PermissionDenied.
func TestInviteStreamStaleStoreUnavailable(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: 100 * time.Millisecond})
	c := e.inviteCert(t, "anna", testDevice)
	stream, err := e.client(t, &c).WatchPulse(noToken(t), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	e.entries.setReady(invite.ErrUnavailable)
	if err := recvUntilError(stream); code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable with a stale store, got %v", err)
	}
}

// Verhalten: Das Audit nennt bei eingeladenen Geräten user=invite:<person>
// und nur die ersten 8 Zeichen der Geräte-Kennung, nie die ganze Kennung
// oder den Fingerabdruck; erlaubt wie abgelehnt.
func TestInviteAuditFields(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.inviteCert(t, "anna", testDevice)
	if _, err := e.client(t, &c).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatal(err)
	}
	e.entries.remove(testDevice)
	_, _ = e.client(t, &c).GetPulse(noToken(t), &kubepulsev1.GetPulseRequest{})
	logs := e.logs.String()
	var ok, denied bool
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "audit=true") {
			continue
		}
		has := strings.Contains(line, "user=invite:anna") && strings.Contains(line, "device="+testDevice[:8])
		ok = ok || (has && strings.Contains(line, "result=OK"))
		denied = denied || (has && strings.Contains(line, "result=PermissionDenied"))
	}
	if !ok || !denied {
		t.Errorf("audit misses user/device (ok=%v denied=%v):\n%s", ok, denied, logs)
	}
	if strings.Contains(logs, testDevice) || strings.Contains(logs, certSHA256(c)) {
		t.Errorf("audit must not contain the full device id or fingerprint:\n%s", logs)
	}
}

// --- ending streams when an entry is deleted (Task 7) ---

// openInviteStream opens WatchPulse for cert (no token) and reads the first pulse.
func (e *secureEnv) openInviteStream(t *testing.T, cert tls.Certificate, ctx context.Context) kubepulsev1.PulseService_WatchPulseClient {
	t.Helper()
	stream, err := e.client(t, &cert).WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("first pulse: %v", err)
	}
	return stream
}

func longCtx(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx, cancel
}

func wantRevoked(t *testing.T, err error) {
	t.Helper()
	if code(err) != codes.PermissionDenied || status.Convert(err).Message() != "revoked" {
		t.Fatalf("expected PermissionDenied 'revoked', got %v", err)
	}
}

// receives reads n more pulses from stream.
func receives(t *testing.T, stream kubepulsev1.PulseService_WatchPulseClient, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := stream.Recv(); err != nil {
			t.Fatalf("stream must stay open, pulse %d: %v", i, err)
		}
	}
}

// Verhalten: Wird der Eintrag gelöscht, beendet EndDevice die offenen
// Streams des Geräts sofort (nicht erst bei der Nachprüfung) mit
// PermissionDenied „revoked“.
func TestStreamEndsWhenEntryDeleted(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c := e.inviteCert(t, "anna", testDevice)
	ctx, _ := longCtx(t)
	stream := e.openInviteStream(t, c, ctx)
	e.entries.remove(testDevice)
	e.sec.EndDevice(testDevice)
	wantRevoked(t, recvUntilError(stream))
}

// Verhalten: EndSerial beendet auch den offenen Stream eines eingeladenen
// Geräts, dessen Zertifikat diese Seriennummer hat (in jeder angenommenen
// Schreibweise); ein Stream mit anderer Seriennummer läuft weiter.
func TestEndSerialEndsInvitedDeviceStream(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c1 := e.inviteCert(t, "anna", testDevice)
	c2 := e.inviteCert(t, "anna", otherDevice)
	ctx, _ := longCtx(t)
	s1 := e.openInviteStream(t, c1, ctx)
	s2 := e.openInviteStream(t, c2, ctx)
	e.sec.EndSerial("0x" + strings.ToUpper(c1.Leaf.SerialNumber.Text(16)))
	wantRevoked(t, recvUntilError(s1))
	receives(t, s2, 3)
}

// Verhalten: Der Stream eines anderen Geräts (auch derselben Person) läuft weiter.
func TestOtherDeviceStreamSurvives(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c1 := e.inviteCert(t, "anna", testDevice)
	c2 := e.inviteCert(t, "anna", otherDevice)
	ctx, _ := longCtx(t)
	s1 := e.openInviteStream(t, c1, ctx)
	s2 := e.openInviteStream(t, c2, ctx)
	e.entries.remove(testDevice)
	e.sec.EndDevice(testDevice)
	wantRevoked(t, recvUntilError(s1))
	receives(t, s2, 3)
}

// Verhalten: EndDevice ohne offene Streams tut nichts und hinterlässt nichts;
// ein danach geöffneter Stream des (noch eingetragenen) Geräts läuft.
func TestEndDeviceWithNoStreamsIsNoop(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c := e.inviteCert(t, "anna", testDevice)
	e.sec.EndDevice("unknown")
	e.sec.EndDevice(testDevice)
	e.sec.EndDevice("")
	if n := e.sec.Streams.devices(); n != 0 {
		t.Fatalf("EndDevice without streams must leave no entries, got %d", n)
	}
	ctx, _ := longCtx(t)
	receives(t, e.openInviteStream(t, c, ctx), 3)
}

// Verhalten: Nach dem Ende der Streams (Client bricht ab, Ablehnung beim
// Öffnen) bleibt kein Eintrag in der Stream-Liste zurück.
func TestStreamRegistrationCleanedUp(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c1 := e.inviteCert(t, "anna", testDevice)
	c2 := e.inviteCert(t, "anna", otherDevice)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.openInviteStream(t, c1, ctx)
	e.openInviteStream(t, c1, ctx)
	e.openInviteStream(t, c2, ctx)
	if n, d := e.sec.Streams.count(), e.sec.Streams.devices(); n != 3 || d != 2 {
		t.Fatalf("want 3 streams of 2 devices registered, got %d of %d", n, d)
	}
	cancel()
	if !waitUntil(10*time.Second, func() bool { return e.sec.Streams.count() == 0 && e.sec.Streams.devices() == 0 }) {
		t.Fatalf("registrations left after the streams ended: %d streams, %d devices", e.sec.Streams.count(), e.sec.Streams.devices())
	}

	gone := e.inviteCert(t, "bob", "00000000000000000000000000000000")
	e.entries.remove("00000000000000000000000000000000")
	stream, err := e.client(t, &gone).WatchPulse(noToken(t), &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	wantRevoked(t, err)
	if !waitUntil(10*time.Second, func() bool { return e.sec.Streams.devices() == 0 }) {
		t.Fatalf("a refused stream must not stay registered: %d devices", e.sec.Streams.devices())
	}
}

// Verhalten: OIDC-Streams werden nur über ihre Seriennummer registriert
// (keine Geräte-Kennung) und von EndDevice nicht beendet.
func TestOIDCStreamsUnaffectedByEndDevice(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c := e.pki.ClientCert(t, "kc", "alice")
	ctx, _ := longCtx(t)
	stream, err := e.client(t, &c).WatchPulse(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+e.token(t, "alice", time.Hour)),
		&kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	receives(t, stream, 1)
	if n, d := e.sec.Streams.count(), e.sec.Streams.devices(); n != 1 || d != 0 {
		t.Fatalf("OIDC stream must be registered without device id, got %d streams of %d devices", n, d)
	}
	e.sec.EndDevice("")
	e.sec.EndDevice(testDevice)
	receives(t, stream, 3)
}

// Verhalten: Ein Stream, der im selben Augenblick geöffnet wird, in dem der
// Eintrag gelöscht wird, überlebt nicht: Hier liest die Eintragsprüfung den
// Eintrag noch, Löschen und EndDevice laufen danach, aber bevor der Stream
// startet. Weil der Stream vor der Prüfung registriert wird, beendet
// EndDevice ihn.
func TestStreamOpenedDuringDeleteDoesNotSurvive(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c := e.inviteCert(t, "anna", testDevice)
	var once sync.Once
	e.entries.mu.Lock()
	e.entries.onLookup = func() {
		once.Do(func() {
			e.entries.remove(testDevice)
			e.sec.EndDevice(testDevice)
		})
	}
	e.entries.mu.Unlock()
	ctx, _ := longCtx(t)
	stream, err := e.client(t, &c).WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		err = recvUntilError(stream)
	}
	wantRevoked(t, err)
}

// waitUntil polls cond until it is true or the timeout expires.
func waitUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

// freshInviteCert is a just-issued invite certificate (NotBefore one minute
// ago, as the signer backdates it) with a redeemed entry naming it.
func (e *secureEnv) freshInviteCert(t *testing.T, person, device string) tls.Certificate {
	t.Helper()
	c := e.pki.FreshClientCertWithURIs(t, time.Now().Add(-time.Minute), authtest.InviteURIs(person, device)...)
	e.entries.set(invite.Invitation{ID: "inv-" + device[:4], Person: person, RedeemedAt: time.Now(),
		DeviceID: device, CertSHA256: certSHA256(c), CertNotAfter: c.Leaf.NotAfter})
	return c
}

// Verhalten: Ein frisch eingelöstes Gerät, dessen Eintrag diese Replika noch
// nicht sieht, bekommt beim Öffnen eines Streams Unavailable (nicht revoked);
// das Audit nennt den eigenen Grund.
func TestInviteFreshCertStreamOpenWithoutEntryUnavailable(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: time.Hour})
	c := e.freshInviteCert(t, "anna", testDevice)
	e.entries.remove(testDevice)
	stream, err := e.client(t, &c).WatchPulse(noToken(t), &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	if code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable, got %v", err)
	}
	if !strings.Contains(e.logs.String(), "entry not yet visible") {
		t.Errorf("audit misses the reason:\n%s", e.logs)
	}
}

// Verhalten: Fehlt der Eintrag bei der Nachprüfung und ist das Zertifikat
// noch frisch, endet der Stream mit Unavailable.
func TestInviteFreshCertRecheckWithoutEntryUnavailable(t *testing.T) {
	e := newSecureEnv(t, envOpts{recheck: 100 * time.Millisecond})
	c := e.freshInviteCert(t, "anna", testDevice)
	ctx, _ := longCtx(t)
	stream := e.openInviteStream(t, c, ctx)
	e.entries.remove(testDevice)
	if err := recvUntilError(stream); code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable at the recheck, got %v", err)
	}
}

// Verhalten: Ein Metadaten-Schlüssel authorization-bin allein zählt nicht als
// authorization-Header: ein Einladungs-Gerät wird weiter bedient, ein
// OIDC-Gerät bleibt ohne Token (Unauthenticated), auch wenn dort ein
// gültiges Bearer-Token steht.
func TestAuthorizationBinIsNotAnAuthHeader(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	inv := e.inviteCert(t, "anna", testDevice)
	bin := metadata.AppendToOutgoingContext(noToken(t), "authorization-bin", "Bearer "+e.token(t, "alice", time.Hour))
	if _, err := e.client(t, &inv).GetPulse(bin, &kubepulsev1.GetPulseRequest{}); err != nil {
		t.Fatalf("invite call with only authorization-bin must be served: %v", err)
	}
	oidc := e.pki.ClientCert(t, "kc", "alice")
	if _, err := e.client(t, &oidc).GetPulse(bin, &kubepulsev1.GetPulseRequest{}); code(err) != codes.Unauthenticated {
		t.Fatalf("OIDC call with only authorization-bin: expected Unauthenticated, got %v", err)
	}
}
