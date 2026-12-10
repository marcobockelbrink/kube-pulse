package cli

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Verhalten: Ein DPoP-Nachweis ist ein mit dem Geräteschlüssel signiertes
// JWT (ES256, typ dpop+jwt, öffentlicher Schlüssel im Header – nie der
// private), das Methode, Ziel-URL ohne Query/Fragment, Zeit und eine
// zufällige jti trägt; die Nonce nur, wenn eine verlangt wurde.
func TestProofStructure(t *testing.T) {
	key := newKey(t)
	now := time.Unix(1_800_000_000, 0)
	proof, err := Proof(key, "POST", "https://idp.example/realms/r/token?x=1#frag", "", now)
	if err != nil {
		t.Fatal(err)
	}

	jws, err := jose.ParseSigned(proof, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := jws.Verify(&key.PublicKey)
	if err != nil {
		t.Fatalf("signature must verify with the device public key: %v", err)
	}

	rawHeader, _ := base64.RawURLEncoding.DecodeString(strings.Split(proof, ".")[0])
	var h struct {
		Typ string            `json:"typ"`
		Alg string            `json:"alg"`
		JWK map[string]string `json:"jwk"`
	}
	if err := json.Unmarshal(rawHeader, &h); err != nil {
		t.Fatal(err)
	}
	if h.Typ != "dpop+jwt" || h.Alg != "ES256" {
		t.Errorf("header typ=%q alg=%q", h.Typ, h.Alg)
	}
	if len(h.JWK) != 4 || h.JWK["kty"] != "EC" || h.JWK["crv"] != "P-256" || h.JWK["x"] == "" || h.JWK["y"] == "" {
		t.Errorf("jwk must be exactly the public EC key, got %v", h.JWK)
	}
	jwk := jose.JSONWebKey{}
	_ = jwk.UnmarshalJSON(rawJWK(t, rawHeader))
	if tp, _ := jwk.Thumbprint(crypto.SHA256); base64.RawURLEncoding.EncodeToString(tp) != auth.ThumbprintP256(&key.PublicKey) {
		t.Error("jwk thumbprint must match the device key")
	}

	var c map[string]any
	if err := json.Unmarshal(payload, &c); err != nil {
		t.Fatal(err)
	}
	if c["htm"] != "POST" || c["htu"] != "https://idp.example/realms/r/token" || c["iat"] != float64(now.Unix()) {
		t.Errorf("claims %v", c)
	}
	if jti, _ := base64.RawURLEncoding.DecodeString(c["jti"].(string)); len(jti) != 16 {
		t.Errorf("jti must be 16 random bytes, got %q", c["jti"])
	}
	if _, ok := c["nonce"]; ok {
		t.Error("no nonce requested, none must be sent")
	}

	again, _ := Proof(key, "POST", "https://idp.example/realms/r/token", "n-1", now)
	jws2, _ := jose.ParseSigned(again, []jose.SignatureAlgorithm{jose.ES256})
	p2, _ := jws2.Verify(&key.PublicKey)
	var c2 map[string]any
	_ = json.Unmarshal(p2, &c2)
	if c2["nonce"] != "n-1" || c2["jti"] == c["jti"] {
		t.Errorf("second proof: nonce %v, jti must differ (%v)", c2["nonce"], c2["jti"])
	}
}

func rawJWK(t *testing.T, header []byte) []byte {
	t.Helper()
	var h map[string]json.RawMessage
	if err := json.Unmarshal(header, &h); err != nil {
		t.Fatal(err)
	}
	return h["jwk"]
}

// Verhalten: Login bindet das Token an den Geräteschlüssel: dpop_jkt in der
// Anmelde-URL, DPoP-Nachweis beim Code-Tausch, Token mit cnf.jkt.
func TestLoginBindsTokenToKey(t *testing.T) {
	p := authtest.NewProvider(t)
	key := newKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: key, HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
	if err != nil {
		t.Fatal(err)
	}
	jkt := auth.ThumbprintP256(&key.PublicKey)
	if got := p.LastAuthorizeQuery().Get("dpop_jkt"); got != jkt {
		t.Errorf("dpop_jkt = %q, want %q", got, jkt)
	}
	if cnf, _ := claims(t, tok.AccessToken)["cnf"].(map[string]any); cnf["jkt"] != jkt {
		t.Errorf("access token must be bound to the key, cnf=%v", cnf)
	}
	if !strings.EqualFold(tok.TokenType, "DPoP") {
		t.Errorf("token_type %q", tok.TokenType)
	}
}

// Verhalten: Login ohne Schlüssel wird abgelehnt, bevor der Browser aufgeht.
func TestLoginRequiresKey(t *testing.T) {
	p := authtest.NewProvider(t)
	opened := false
	_, err := Login(context.Background(), LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", HTTPClient: p.Client(),
		OpenBrowser: func(string) error { opened = true; return nil }})
	if err == nil || opened {
		t.Fatalf("missing key must fail before the browser opens (err=%v opened=%v)", err, opened)
	}
}

// Verhalten: Verlangt der Anmeldedienst eine Nonce (400 use_dpop_nonce mit
// DPoP-Nonce), wird genau einmal mit dieser Nonce wiederholt.
func TestTokenRequestRetriesOnceWithNonce(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetDPoPNonce("server-nonce", false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)}); err != nil {
		t.Fatal(err)
	}
	if n := p.TokenRequests(); n != 2 {
		t.Errorf("token requests = %d, want 2 (one retry)", n)
	}
	if p.LastDPoPProof()["nonce"] != "server-nonce" {
		t.Errorf("retry must carry the server nonce, got %v", p.LastDPoPProof())
	}
}

// Verhalten: Nicht endlos wiederholen – bei erneuter Nonce-Forderung ist
// nach dem einen Retry Schluss.
func TestTokenRequestNonceRetryOnlyOnce(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetDPoPNonce("first", true) // every answer demands a new nonce
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)}); err == nil {
		t.Fatal("login must fail when the nonce is never accepted")
	}
	if n := p.TokenRequests(); n != 2 {
		t.Errorf("token requests = %d, want exactly 2", n)
	}
}

// Verhalten: Liefert der Anmeldedienst kein DPoP-Token (token_type Bearer),
// ist das ein Fehler – ein ungebundenes Token wird nicht verwendet.
func TestLoginRejectsUnboundToken(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetTokenType("Bearer")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)})
	if err == nil || !strings.Contains(err.Error(), "DPoP") {
		t.Fatalf("Bearer token must be rejected with a DPoP hint, got %v", err)
	}
}

// Verhalten: Der Geräteschlüssel liegt 0600 im Store, entsteht einmal und
// bleibt gleich – auch über das Speichern einer Zertifikatskette hinweg.
func TestStoreKeyIsStableAndPrivate(t *testing.T) {
	st := &Store{Dir: filepath.Join(t.TempDir(), "kubepulse")}
	k1, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDevice(k1, selfSigned(t, k1)); err != nil {
		t.Fatal(err)
	}
	k2, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	if !k1.Equal(k2) {
		t.Fatal("key must stay the same")
	}
	fi, err := os.Stat(filepath.Join(st.Dir, "device.key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("device.key mode %v err %v", fi.Mode().Perm(), err)
	}
}

// Verhalten: Mit ausdrücklichem Opt-in (--allow-unbound-token) wird ein
// ungebundenes Token angenommen, aber laut gewarnt; die Sitzung merkt sich
// das, damit die Erneuerung nicht scheitert.
func TestLoginAllowUnboundWarnsAndRefreshes(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetTokenType("Bearer")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := &Store{Dir: t.TempDir()}
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	var warn strings.Builder
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: key, AllowUnbound: true, Warnings: &warn,
		HTTPClient: p.Client(), OpenBrowser: browserFor(p)}
	tok, err := Login(ctx, cfg)
	if err != nil {
		t.Fatalf("opt-in must accept an unbound token: %v", err)
	}
	if !strings.Contains(warn.String(), "NOT bound to this device key") {
		t.Errorf("missing prominent warning, got %q", warn.String())
	}
	sess := NewSession(cfg, tok)
	if !sess.Unbound {
		t.Fatal("session must remember the unbound choice")
	}
	sess.Token.Expiry = time.Now().Add(-time.Minute) // force a refresh
	if err := st.SaveSession(sess); err != nil {
		t.Fatal(err)
	}
	if _, err := CurrentToken(ctx, st, p.Client()); err != nil {
		t.Fatalf("refresh of an opted-in unbound session: %v", err)
	}
}

// Verhalten: Eine DPoP-gebundene Sitzung wird nie still herabgestuft:
// liefert der Anmeldedienst bei der Erneuerung plötzlich Bearer, ist das ein
// Fehler.
func TestDPoPSessionNeverDowngrades(t *testing.T) {
	p := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := &Store{Dir: t.TempDir()}
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: key, AllowUnbound: true, HTTPClient: p.Client(), OpenBrowser: browserFor(p)}
	tok, err := Login(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	sess := NewSession(cfg, tok)
	if sess.Unbound {
		t.Fatal("a DPoP token makes a bound session, even with the opt-in")
	}
	sess.Token.Expiry = time.Now().Add(-time.Minute)
	if err := st.SaveSession(sess); err != nil {
		t.Fatal(err)
	}
	p.SetTokenType("Bearer")
	if _, err := CurrentToken(ctx, st, p.Client()); err == nil || !strings.Contains(err.Error(), "DPoP") {
		t.Fatalf("bound session must not accept a Bearer refresh, got %v", err)
	}
}

// Verhalten: Nur Token-Anfragen tragen einen DPoP-Nachweis – Discovery und
// andere Anfragen nicht.
func TestDPoPOnlyOnTokenRequests(t *testing.T) {
	p := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Login(ctx, LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: newKey(t), HTTPClient: p.Client(), OpenBrowser: browserFor(p)}); err != nil {
		t.Fatal(err)
	}
	if p.DiscoveryRequests() == 0 {
		t.Fatal("discovery expected")
	}
	if n := p.DPoPOutsideToken(); n != 0 {
		t.Errorf("%d non-token requests carried a DPoP header", n)
	}
}

// selfSigned returns a PEM certificate for key.
func selfSigned(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// Verhalten: Eine Kette wird nur zusammen mit dem Schlüssel gespeichert, für
// den sie ausgestellt ist; das Ergebnis ist als mTLS-Zertifikat ladbar.
func TestSaveDeviceRequiresMatchingKey(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDevice(key, selfSigned(t, newKey(t))); err == nil {
		t.Fatal("chain for a different key must be refused")
	}
	if _, err := os.Stat(filepath.Join(st.Dir, "device.pem")); err == nil {
		t.Fatal("nothing must be written for a mismatched chain")
	}
	if err := st.SaveDevice(key, selfSigned(t, key)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadDevice(); err != nil {
		t.Fatalf("stored pair must load: %v", err)
	}
}

// Verhalten: Ein vorhandener device.key, den Gruppe/andere lesen dürfen, wird
// nicht benutzt (klarer Fehler statt stiller Nutzung).
func TestStoreRefusesExposedKey(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	if _, err := st.Key(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(st.Dir, "device.key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Key(); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("exposed key must be refused with a chmod hint, got %v", err)
	}
}

// loggedIn stores a fresh DPoP session for p in st.
func loggedIn(ctx context.Context, t *testing.T, p *authtest.Provider, st *Store) {
	t.Helper()
	key, err := st.Key()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Fresh: true, Key: key, HTTPClient: p.Client(), OpenBrowser: browserFor(p)}
	tok, err := Login(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(NewSession(cfg, tok)); err != nil {
		t.Fatal(err)
	}
}

// Verhalten: enroll --issuer X mit gespeicherter Sitzung für Y schickt nie
// Ys Token los, sondern meldet sich frisch bei X an.
func TestEnrollNeverUsesTokenOfOtherIssuer(t *testing.T) {
	y, x := authtest.NewProvider(t), authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := &Store{Dir: t.TempDir()}
	loggedIn(ctx, t, y, st) // fresh enough for enrollment
	yRequests := y.TokenRequests()

	tok, _, err := FreshAccessToken(ctx, st, LoginConfig{Issuer: x.URL(), ClientID: "kube-pulse", HTTPClient: x.Client(), OpenBrowser: browserFor(x)})
	if err != nil {
		t.Fatal(err)
	}
	if iss := claims(t, tok)["iss"]; iss != x.URL() {
		t.Fatalf("token for the enroll endpoint must come from X, got iss %v", iss)
	}
	if x.LastAuthorizeQuery().Get("prompt") != "login" {
		t.Error("a fresh login at X is expected")
	}
	if y.TokenRequests() != yRequests {
		t.Error("Y must not be contacted for a token")
	}
	if s, _ := st.LoadSession(); !sameIssuer(s.Issuer, x.URL()) {
		t.Errorf("session must now be for X, got %s", s.Issuer)
	}
}

// Verhalten: get/watch mit --issuer, das nicht zur Sitzung passt, schlägt
// mit klarer Meldung fehl, statt das Token zu senden oder zu erneuern.
func TestCurrentTokenRefusesOtherIssuer(t *testing.T) {
	y := authtest.NewProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := &Store{Dir: t.TempDir()}
	loggedIn(ctx, t, y, st)
	if _, err := CurrentTokenFor(ctx, st, y.Client(), "https://other.example/realms/x", nil); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("issuer mismatch must fail clearly, got %v", err)
	}
	if _, err := CurrentTokenFor(ctx, st, y.Client(), y.URL()+"/", nil); err != nil {
		t.Fatalf("matching issuer (trailing slash) must work: %v", err)
	}
}

// Verhalten: Jede Nutzung eines ungebundenen Tokens (gespeichertes Opt-in)
// wird mit einer Zeile auf stderr angezeigt.
func TestCurrentTokenWarnsOnUnbound(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetTokenType("Bearer")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := &Store{Dir: t.TempDir()}
	key, _ := st.Key()
	cfg := LoginConfig{Issuer: p.URL(), ClientID: "kube-pulse", Key: key, AllowUnbound: true, Warnings: io.Discard, HTTPClient: p.Client(), OpenBrowser: browserFor(p)}
	tok, err := Login(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SaveSession(NewSession(cfg, tok))
	host := strings.TrimPrefix(p.URL(), "https://")
	for i := 0; i < 2; i++ {
		var warn strings.Builder
		if _, err := CurrentTokenFor(ctx, st, p.Client(), "", &warn); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(warn.String(), "using an unbound token for "+host) || strings.Count(warn.String(), "\n") != 1 {
			t.Errorf("use %d: want one warning line naming %s, got %q", i, host, warn.String())
		}
	}
	// a bound session stays quiet
	st2 := &Store{Dir: t.TempDir()}
	p2 := authtest.NewProvider(t)
	loggedIn(ctx, t, p2, st2)
	var warn strings.Builder
	if _, err := CurrentTokenFor(ctx, st2, p2.Client(), "", &warn); err != nil || warn.Len() != 0 {
		t.Errorf("bound token: err %v, warning %q", err, warn.String())
	}
}
