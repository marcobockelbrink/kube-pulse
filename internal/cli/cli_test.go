package cli

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/enroll"
	"github.com/kubemobadmin/kube-pulse/internal/server"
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
	tok, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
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
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Fresh: true, HTTPClient: p.Client(), OpenBrowser: browserFor(p)}); err != nil {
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
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", HTTPClient: p.Client(), OpenBrowser: forgedThenReal}); err != nil {
		t.Fatalf("forged callback must be ignored, got %v", err)
	}
}

// Verhalten: Der Issuer muss https sein; die Login-URL aus der Discovery
// wird nur geöffnet, wenn sie https ist.
func TestLoginRequiresHTTPS(t *testing.T) {
	ctx := context.Background()
	opened := false
	if _, err := Login(ctx, LoginConfig{Issuer: "http://idp.example", ClientID: "c", OpenBrowser: func(string) error { opened = true; return nil }}); err == nil || opened {
		t.Fatalf("http issuer must be rejected before anything is opened (err=%v opened=%v)", err, opened)
	}
	if err := checkAuthURL("file:///etc/passwd"); err == nil {
		t.Error("non-https authorization URL must be rejected")
	}
	if err := checkAuthURL("https://idp.example/auth?x=1"); err != nil {
		t.Errorf("https authorization URL: %v", err)
	}
}

func TestTokenRefreshBeforeExpiry(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetLoginSubject("alice", 2*time.Second)
	dir := t.TempDir()
	st := &Store{Dir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", HTTPClient: p.Client(), OpenBrowser: browserFor(p)}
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
}

func TestStoreFilePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kubepulse")
	st := &Store{Dir: dir}
	if err := st.SaveSession(Session{Issuer: "https://x", ClientID: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDevice([]byte("KEY"), []byte("CHAIN")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode().Perm())
	}
	for _, f := range []string{"session.json", "device.key", "device-chain.pem"} {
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

// Verhalten: enroll erzeugt einen Schlüssel, holt die Kette vom Agenten und
// legt beides so ab, dass es als mTLS-Zertifikat nutzbar ist.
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
	go func() { _ = server.ServeEnroll(ctx, lis, svc, reloader.ServerOnlyTLSConfig(), 64) }()

	tok, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Fresh: true, HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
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
	st := &Store{Dir: filepath.Join(dir, "store")}
	notAfter, err := Enroll(ctx, st, lis.Addr().String(), tlsCfg, tok.AccessToken)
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
}

type allowAll struct{}

func (allowAll) Allowed(context.Context, auth.TokenIdentity) error { return nil }

func pemCert(pki *authtest.PKI) []byte { return pki.ServerCAPEM() }
