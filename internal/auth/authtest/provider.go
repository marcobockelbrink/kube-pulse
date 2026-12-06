// Package authtest provides test helpers for internal/auth: an in-process
// OIDC provider and a small PKI. Never use it outside of tests.
package authtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Provider is a minimal OIDC issuer (discovery + JWKS) signing ES256 tokens.
type Provider struct {
	srv *httptest.Server
	key *ecdsa.PrivateKey
	kid string

	failing     atomic.Bool
	keysFailing atomic.Bool
	discovery   atomic.Int64
	keys        atomic.Int64
}

// NewProvider starts an HTTPS OIDC provider; it is stopped on test cleanup.
func NewProvider(t *testing.T) *Provider {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	p := &Provider{key: key, kid: "test-key"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		p.discovery.Add(1)
		if p.failing.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                p.URL(),
			"jwks_uri":                              p.URL() + "/keys",
			"authorization_endpoint":                p.URL() + "/auth",
			"token_endpoint":                        p.URL() + "/token",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		p.keys.Add(1)
		if p.keysFailing.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &p.key.PublicKey, KeyID: p.kid, Algorithm: "ES256", Use: "sig"},
		}})
	})
	p.srv = httptest.NewTLSServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

// URL is the issuer URL (https).
func (p *Provider) URL() string { return p.srv.URL }

// Client trusts the provider's TLS certificate.
func (p *Provider) Client() *http.Client { return p.srv.Client() }

// SetFailing makes discovery answer 503 (true) or work again (false).
func (p *Provider) SetFailing(f bool) { p.failing.Store(f) }

// SetKeysFailing makes the JWKS endpoint answer 503.
func (p *Provider) SetKeysFailing(f bool) { p.keysFailing.Store(f) }

// KeysRequests counts requests to the JWKS endpoint.
func (p *Provider) KeysRequests() int64 { return p.keys.Load() }

// DiscoveryRequests counts requests to the discovery document.
func (p *Provider) DiscoveryRequests() int64 { return p.discovery.Load() }

// Stop shuts the provider down (simulates an unreachable issuer).
func (p *Provider) Stop() { p.srv.Close() }

// Token signs claims with the provider key. Missing iss/iat/exp are filled
// with the provider URL, now and now+1h.
func (p *Provider) Token(t *testing.T, claims map[string]any) string {
	t.Helper()
	c := map[string]any{"iss": p.URL(), "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range claims {
		c[k] = v
	}
	return signWith(t, jose.SigningKey{Algorithm: jose.ES256, Key: p.key}, p.kid, c)
}

// TokenWithKey signs claims (iss etc. as given) with an arbitrary key/alg,
// e.g. a foreign ECDSA key or an HMAC secret.
func (p *Provider) TokenWithKey(t *testing.T, key jose.SigningKey, claims map[string]any) string {
	t.Helper()
	return signWith(t, key, p.kid, claims)
}

// TokenWithKeyID signs claims with key and an explicit kid header.
func (p *Provider) TokenWithKeyID(t *testing.T, key jose.SigningKey, kid string, claims map[string]any) string {
	t.Helper()
	return signWith(t, key, kid, claims)
}

func signWith(t *testing.T, key jose.SigningKey, kid string, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(key, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid))
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return raw
}
