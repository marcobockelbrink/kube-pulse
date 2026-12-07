package cli

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
	if err := st.SaveDevice([]byte("CHAIN")); err != nil {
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
