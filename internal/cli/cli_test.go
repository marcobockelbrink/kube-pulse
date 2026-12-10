package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/enroll"
	"github.com/kubemobadmin/kube-pulse/internal/server"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// browserFor simulates the system browser: follows the IdP redirect back to
// the CLI's loopback server.
func browserFor(p *authtest.Provider) func(string) error {
	return func(u string) error {
		resp, err := p.Client().Get(u)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
}

func claims(t *testing.T, jwt string) map[string]any {
	t.Helper()
	parts := strings.Split(jwt, ".")
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	return c
}

func TestLoginPKCELoopback(t *testing.T) {
	p := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" {
		t.Fatalf("tokens missing: %+v", tok)
	}
	q := p.LastAuthorizeQuery()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Errorf("authorize request: %v", q)
	}
	if q.Get("prompt") != "" || q.Get("max_age") != "" {
		t.Errorf("normal login must not force re-authentication: %v", q)
	}
}

func TestLoginFreshForcesReauthentication(t *testing.T) {
	p := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Fresh: true, Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)}); err != nil {
		t.Fatal(err)
	}
	q := p.LastAuthorizeQuery()
	if q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Errorf("fresh login must send prompt=login&max_age=0, got %v", q)
	}
}

// Verhalten: Ein gefälschter Rückruf (falscher state, z. B. von einer
// Webseite, die den lokalen Port findet) wird verworfen und bricht den Login
// nicht ab; der echte Rückruf danach führt zum Erfolg.
func TestLoginIgnoresForgedCallback(t *testing.T) {
	p := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	real := browserFor(p)
	forgedThenReal := func(u string) error {
		redirect := strings.Split(strings.Split(u, "redirect_uri=")[1], "&")[0]
		r, _ := urlUnescape(redirect)
		resp, err := http.Get(r + "?code=x&state=forged")
		if err == nil {
			_ = resp.Body.Close()
		}
		return real(u)
	}
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: forgedThenReal}); err != nil {
		t.Fatalf("forged callback must be ignored, got %v", err)
	}
}

// Verhalten: Der Issuer muss https sein; die Login-URL aus der Discovery
// wird nur geöffnet, wenn sie https ist.
func TestLoginRequiresHTTPS(t *testing.T) {
	ctx := context.Background()
	opened := false
	if _, err := Login(ctx, LoginConfig{Issuer: "http://idp.example", ClientID: "c", Key: newKey(t), OpenBrowser: func(string) error { opened = true; return nil }}); err == nil || opened {
		t.Fatalf("http issuer must be rejected before anything is opened (err=%v opened=%v)", err, opened)
	}
	if err := checkAuthURL("file:///etc/passwd"); err == nil {
		t.Error("non-https authorization URL must be rejected")
	}
	if err := checkAuthURL("https://idp.example/auth?x=1"); err != nil {
		t.Errorf("https authorization URL: %v", err)
	}
}

func TestTokenRefreshedAfterExpiry(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetLoginSubject("alice", 2*time.Second)
	dir := t.TempDir()
	st := &Store{Dir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: key, HTTPClient: p.Client(), OpenBrowser: browserFor(p)}
	tok, err := Login(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(Session{Issuer: cfg.Issuer, ClientID: cfg.ClientID, Token: tok}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond) // token expired
	fresh, err := CurrentToken(ctx, st, p.Client())
	if err != nil {
		t.Fatal(err)
	}
	if fresh.AccessToken == tok.AccessToken {
		t.Fatal("expired token must be refreshed")
	}
	saved, err := st.LoadSession()
	if err != nil || saved.Token.AccessToken != fresh.AccessToken {
		t.Fatalf("refreshed token must be persisted: %v", err)
	}
	// refresh keeps the original auth_time -> not fresh for enrollment later
	if claims(t, fresh.AccessToken)["auth_time"] != claims(t, tok.AccessToken)["auth_time"] {
		t.Error("refresh must keep auth_time")
	}
	// the refresh carried a DPoP proof with the store key: still bound to it
	if cnf, _ := claims(t, fresh.AccessToken)["cnf"].(map[string]any); cnf["jkt"] != auth.ThumbprintP256(&key.PublicKey) {
		t.Errorf("refreshed token must stay bound to the store key, cnf=%v", cnf)
	}
}

func TestStoreFilePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kubepulse")
	st := &Store{Dir: dir}
	if err := st.SaveSession(Session{Issuer: "https://x", ClientID: "c"}); err != nil {
		t.Fatal(err)
	}
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDevice(key, selfSigned(t, key)); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode().Perm())
	}
	for _, f := range []string{"session.json", "device.pem", "device.key", "device-chain.pem"} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v err %v", f, fi.Mode().Perm(), err)
		}
	}
}

func TestNeedsFreshLogin(t *testing.T) {
	p := authtest.NewProvider(t)
	now := time.Now()
	recent := p.Token(t, map[string]any{"sub": "u", "auth_time": now.Add(-time.Minute).Unix()})
	old := p.Token(t, map[string]any{"sub": "u", "auth_time": now.Add(-10 * time.Minute).Unix()})
	none := p.Token(t, map[string]any{"sub": "u"})
	if NeedsFreshLogin(recent, now) {
		t.Error("1-minute-old login is fresh enough")
	}
	if !NeedsFreshLogin(old, now) || !NeedsFreshLogin(none, now) || !NeedsFreshLogin("garbage", now) {
		t.Error("old/missing auth_time must require a fresh login")
	}
}

func urlUnescape(s string) (string, error) { return url.QueryUnescape(s) }

// Verhalten: enroll nutzt den Schlüssel des Stores (an den das Token per
// DPoP gebunden ist), holt die Kette vom Agenten (dpop: required) und legt
// beides so ab, dass es als mTLS-Zertifikat nutzbar ist.
func TestEnrollStoresUsableDeviceCertificate(t *testing.T) {
	pki := authtest.NewPKI(t)
	p := authtest.NewProvider(t)
	caCert, caKey := pki.IntermediateCA()
	verifier := auth.NewVerifier(context.Background(), []auth.IssuerConfig{{Name: "kc", URL: p.URL(), Audience: "kube-pulse", GroupsClaim: "groups"}}, p.Client())
	svc := enroll.NewService(verifier, allowAll{}, enroll.NewSigner(caCert, caKey, nil), slog.New(slog.NewTextHandler(io.Discard, nil)), nil, 30)

	dir := t.TempDir()
	certFile, keyFile, caFile := pki.WriteFiles(t, dir)
	reloader, err := server.NewCertReloader(certFile, keyFile, caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		_ = server.ServeEnroll(ctx, lis, svc, reloader.ServerOnlyTLSConfig(), server.EnrollOptions{MaxConnsPerIP: 64})
	}()

	st := &Store{Dir: filepath.Join(dir, "store")}
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Fresh: true, Key: key, HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "server-ca.pem")
	if err := os.WriteFile(caPath, pemCert(pki), 0o600); err != nil {
		t.Fatal(err)
	}
	tlsCfg, err := ServerTLS(caPath, "localhost", nil)
	if err != nil {
		t.Fatal(err)
	}
	notAfter, err := Enroll(ctx, st, lis.Addr().String(), tlsCfg, tok.AccessToken, "")
	if err != nil {
		t.Fatal(err)
	}
	dev, err := st.LoadDevice()
	if err != nil || len(dev.Certificate) != 2 || notAfter.IsZero() {
		t.Fatalf("device: %v chain=%d notAfter=%v", err, len(dev.Certificate), notAfter)
	}
	leaf, _ := x509.ParseCertificate(dev.Certificate[0])
	if leaf.URIs[0].String() != "kubepulse://kc/alice" {
		t.Errorf("SAN %v", leaf.URIs)
	}
	if !leaf.PublicKey.(*ecdsa.PublicKey).Equal(&key.PublicKey) {
		t.Error("certificate must be issued for the store key")
	}
	// a token bound to a different key is refused (CSR from the store key)
	other, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Fresh: true, Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(ctx, st, lis.Addr().String(), tlsCfg, other.AccessToken, ""); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("token bound to another key: want PermissionDenied, got %v", err)
	}
}

type allowAll struct{}

func (allowAll) Allowed(context.Context, auth.TokenIdentity) error { return nil }

func pemCert(pki *authtest.PKI) []byte { return pki.ServerCAPEM() }

// fakePulse ends every stream with the given code after one pulse and
// records the tokens it saw.
type fakePulse struct {
	kubepulsev1.UnimplementedPulseServiceServer
	mu     sync.Mutex
	tokens []string
	end    codes.Code
}

func (f *fakePulse) WatchPulse(_ *kubepulsev1.WatchPulseRequest, s kubepulsev1.PulseService_WatchPulseServer) error {
	md, _ := metadata.FromIncomingContext(s.Context())
	f.mu.Lock()
	f.tokens = append(f.tokens, strings.TrimPrefix(md.Get("authorization")[0], "Bearer "))
	f.mu.Unlock()
	if err := s.Send(&kubepulsev1.Pulse{PodsTotal: 1}); err != nil {
		return err
	}
	return status.Error(f.end, "token expired")
}

// Verhalten: watch läuft weiter, wenn der Server den Stream wegen
// Token-Ablauf beendet: neues Token holen, neu verbinden.
func TestWatchReconnectsWithFreshToken(t *testing.T) {
	pki := authtest.NewPKI(t)
	dir := t.TempDir()
	certFile, keyFile, caFile := pki.WriteFiles(t, dir)
	reloader, err := server.NewCertReloader(certFile, keyFile, caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	fp := &fakePulse{end: codes.Unauthenticated}
	gs := grpc.NewServer(grpc.Creds(credentials.NewTLS(reloader.ServerOnlyTLSConfig())))
	kubepulsev1.RegisterPulseServiceServer(gs, fp)
	lis, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	caPath := filepath.Join(dir, "sca.pem")
	_ = os.WriteFile(caPath, pki.ServerCAPEM(), 0o600)
	tlsCfg, _ := ServerTLS(caPath, "localhost", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n := 0
	tokenFn := func(context.Context) (string, error) { n++; return fmt.Sprintf("tok-%d", n), nil }
	got := 0
	err = WatchWithRefresh(ctx, lis.Addr().String(), tlsCfg, tokenFn, func(*kubepulsev1.Pulse) {
		got++
		if got == 3 {
			cancel()
		}
	}, 10*time.Millisecond)
	if err != nil && ctx.Err() == nil {
		t.Fatalf("watch: %v", err)
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if got < 3 || len(fp.tokens) < 3 || fp.tokens[0] == fp.tokens[1] {
		t.Fatalf("expected reconnects with new tokens, got %d pulses, tokens %v", got, fp.tokens)
	}
}

// Verhalten: Bei einem Issuer wie Zitadel (RFC 9068: Access-Token ohne
// auth_time und azp, mit client_id und zweiter Audience) meldet enroll das
// Gerät trotzdem an: die CLI schickt das ID-Token des frischen Logins mit, und
// der Agent nimmt die Anmeldezeit von dort.
func TestEnrollWithRFC9068AccessToken(t *testing.T) {
	pki := authtest.NewPKI(t)
	p := authtest.NewProvider(t)
	p.SetRFC9068AccessTokens(true)
	p.SetTokenType("Bearer") // Zitadel binds no tokens (dpop: optional)
	caCert, caKey := pki.IntermediateCA()
	verifier := auth.NewVerifier(context.Background(), []auth.IssuerConfig{{Name: "zitadel", URL: p.URL(), Audience: "kube-pulse",
		GroupsClaim: "groups", DPoP: auth.DPoPOptional}}, p.Client())
	svc := enroll.NewService(verifier, allowAll{}, enroll.NewSigner(caCert, caKey, nil), slog.New(slog.NewTextHandler(io.Discard, nil)), nil, 30)

	dir := t.TempDir()
	certFile, keyFile, caFile := pki.WriteFiles(t, dir)
	reloader, err := server.NewCertReloader(certFile, keyFile, caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		_ = server.ServeEnroll(ctx, lis, svc, reloader.ServerOnlyTLSConfig(), server.EnrollOptions{MaxConnsPerIP: 64})
	}()

	st := &Store{Dir: filepath.Join(dir, "store")}
	access, idToken, err := FreshAccessToken(ctx, st, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", AllowUnbound: true,
		Warnings: io.Discard, HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "server-ca.pem")
	if err := os.WriteFile(caPath, pemCert(pki), 0o600); err != nil {
		t.Fatal(err)
	}
	tlsCfg, err := ServerTLS(caPath, "localhost", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(ctx, st, lis.Addr().String(), tlsCfg, access, idToken); err != nil {
		t.Fatalf("enroll with an RFC 9068 access token and the ID token: %v", err)
	}
	if dev, err := st.LoadDevice(); err != nil || len(dev.Certificate) != 2 {
		t.Fatalf("device certificate not stored: %v", err)
	}
}

// Verhalten: enroll startet den frischen Login selbst – bei veraltetem
// Login und auch ganz ohne gespeicherte Sitzung (dann mit --issuer).
func TestEnrollUsesFreshLogin(t *testing.T) {
	p := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := &Store{Dir: t.TempDir()}
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", HTTPClient: p.Client(), OpenBrowser: browserFor(p)}

	// no session at all
	tok, _, err := FreshAccessToken(ctx, st, cfg)
	if err != nil || tok == "" {
		t.Fatalf("no session: %v", err)
	}
	if q := p.LastAuthorizeQuery(); q.Get("prompt") != "login" {
		t.Fatalf("must force a fresh login, got %v", q)
	}
	// a stored, still fresh login is reused (no new authorize request)
	before := p.LastAuthorizeQuery().Get("state")
	if _, _, err := FreshAccessToken(ctx, st, cfg); err != nil {
		t.Fatal(err)
	}
	if p.LastAuthorizeQuery().Get("state") != before {
		t.Error("fresh session must be reused")
	}
	// without session and without issuer: clear error
	if _, _, err := FreshAccessToken(ctx, &Store{Dir: t.TempDir()}, LoginConfig{ClientID: "kube-pulse"}); err == nil {
		t.Error("missing issuer must be reported")
	}
}
