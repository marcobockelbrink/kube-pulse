// Package authtest provides test helpers for internal/auth: an in-process
// OIDC provider and a small PKI. Never use it outside of tests.
package authtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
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

	login       loginState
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
	mux.HandleFunc("/auth", p.handleAuth(t))
	mux.HandleFunc("/token", p.handleToken(t))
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

// loginState simulates an IdP with an already logged-in user "alice".
type loginState struct {
	mu        sync.Mutex
	codes     map[string]codeGrant
	refresh   map[string]time.Time // refresh token -> original auth_time
	lastQuery url.Values
	Subject   string
	TokenTTL  time.Duration
}

type codeGrant struct {
	challenge, redirect string
	authTime            time.Time
}

// SetLoginSubject sets the sub of the simulated user and the access token TTL.
func (p *Provider) SetLoginSubject(sub string, ttl time.Duration) {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	p.login.Subject, p.login.TokenTTL = sub, ttl
}

// LastAuthorizeQuery returns the query of the last /auth request.
func (p *Provider) LastAuthorizeQuery() url.Values {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	return p.login.lastQuery
}

func (p *Provider) handleAuth(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p.login.mu.Lock()
		defer p.login.mu.Unlock()
		p.login.lastQuery = q
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("response_type") != "code" {
			http.Error(w, "pkce required", http.StatusBadRequest)
			return
		}
		redirect := q.Get("redirect_uri")
		u, err := url.Parse(redirect)
		port, perr := strconv.Atoi(u.Port())
		if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/callback" || perr != nil || port <= 0 || port > 65535 {
			http.Error(w, "redirect not allowed", http.StatusBadRequest)
			return
		}
		if p.login.codes == nil {
			p.login.codes = map[string]codeGrant{}
		}
		code := randomString()
		p.login.codes[code] = codeGrant{challenge: q.Get("code_challenge"), redirect: redirect, authTime: time.Now()}
		v := url.Values{"code": {code}, "state": {q.Get("state")}}
		// Like a real IdP: only the registered loopback form is allowed; the
		// target is rebuilt from fixed host/path and the numeric port.
		target := fmt.Sprintf("http://127.0.0.1:%d/callback?%s", port, v.Encode())
		http.Redirect(w, r, target, http.StatusFound)
	}
}

func (p *Provider) handleToken(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p.login.mu.Lock()
		sub, ttl := p.login.Subject, p.login.TokenTTL
		if sub == "" {
			sub = "alice"
		}
		if ttl == 0 {
			ttl = 5 * time.Minute
		}
		var authTime time.Time
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			g, ok := p.login.codes[r.Form.Get("code")]
			delete(p.login.codes, r.Form.Get("code"))
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if !ok || g.redirect != r.Form.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
				p.login.mu.Unlock()
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			authTime = g.authTime
		case "refresh_token":
			at, ok := p.login.refresh[r.Form.Get("refresh_token")]
			if !ok {
				p.login.mu.Unlock()
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			authTime = at // refresh keeps the original login time
		default:
			p.login.mu.Unlock()
			http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			return
		}
		if p.login.refresh == nil {
			p.login.refresh = map[string]time.Time{}
		}
		rt := randomString()
		p.login.refresh[rt] = authTime
		p.login.mu.Unlock()
		access := p.Token(t, map[string]any{"sub": sub, "aud": "kube-pulse", "azp": "kube-pulse",
			"auth_time": authTime.Unix(), "exp": time.Now().Add(ttl).Unix()})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": "Bearer",
			"expires_in": int(ttl.Seconds()), "refresh_token": rt, "id_token": access})
	}
}

func randomString() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
