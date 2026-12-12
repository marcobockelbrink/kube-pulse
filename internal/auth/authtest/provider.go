// Package authtest provides test helpers for internal/auth: an in-process
// OIDC provider and a small PKI. Never use it outside of tests.
package authtest

import (
	"crypto"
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
	dpopOutside atomic.Int64 // DPoP headers on non-token requests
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
	p.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" && r.Header.Get("DPoP") != "" {
			p.dpopOutside.Add(1)
		}
		mux.ServeHTTP(w, r)
	}))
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

// DPoPOutsideToken counts requests other than to the token endpoint that
// carried a DPoP header (should be none).
func (p *Provider) DPoPOutsideToken() int64 { return p.dpopOutside.Load() }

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

// IDTokenWithAtHash signs an ID token carrying the given at_hash claim
// (verbatim; compute it from an access token or pass a foreign value). An
// empty atHash leaves the claim out.
func (p *Provider) IDTokenWithAtHash(t *testing.T, claims map[string]any, atHash string) string {
	t.Helper()
	c := map[string]any{}
	for k, v := range claims {
		c[k] = v
	}
	if atHash != "" {
		c["at_hash"] = atHash
	}
	return p.Token(t, c)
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
	refresh   map[string]refreshGrant // refresh token -> original login
	lastQuery url.Values
	Subject   string
	TokenTTL  time.Duration

	// DPoP (RFC 9449), like Keycloak with "Require DPoP bound tokens".
	dpopNonce     string // required nonce ("" = none)
	dpopRotate    bool   // issue a new nonce on every use_dpop_nonce answer
	tokenType     string // overrides token_type in responses
	tokenRequests int

	// rfc9068: access tokens like Zitadel's (RFC 9068): client in client_id,
	// a second audience, no azp and no auth_time; the login time is only in
	// the separate ID token.
	rfc9068   bool
	lastProof map[string]any
}

type codeGrant struct {
	challenge, redirect string
	authTime            time.Time
	jkt                 string // dpop_jkt of the authorization request
}

type refreshGrant struct {
	authTime time.Time
	jkt      string // key the refresh token is bound to ("" = unbound)
}

// SetDPoPNonce makes the token endpoint require nonce in DPoP proofs
// (answering 400 use_dpop_nonce with a DPoP-Nonce header otherwise). With
// rotate, the nonce changes right after each such answer, so a retry with
// it never matches.
func (p *Provider) SetDPoPNonce(nonce string, rotate bool) {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	p.login.dpopNonce, p.login.dpopRotate = nonce, rotate
}

// SetTokenType overrides the token_type of token responses (e.g. "Bearer"
// for an IdP that does not bind tokens).
func (p *Provider) SetTokenType(tt string) {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	p.login.tokenType = tt
}

// SetRFC9068AccessTokens makes the token endpoint issue access tokens like
// Zitadel (RFC 9068): aud [kube-pulse, project], client_id instead of azp and
// no auth_time. The ID token is separate and carries azp and auth_time.
func (p *Provider) SetRFC9068AccessTokens(on bool) {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	p.login.rfc9068 = on
}

// TokenRequests counts requests to the token endpoint.
func (p *Provider) TokenRequests() int {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	return p.login.tokenRequests
}

// LastDPoPProof returns the claims of the last accepted DPoP proof (nil if
// none).
func (p *Provider) LastDPoPProof() map[string]any {
	p.login.mu.Lock()
	defer p.login.mu.Unlock()
	return p.login.lastProof
}

// verifyDPoPProof checks a DPoP proof for a POST to htu and returns the RFC
// 7638 thumbprint of its key and its claims.
func verifyDPoPProof(proof, htu string) (string, map[string]any, error) {
	jws, err := jose.ParseSigned(proof, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		return "", nil, err
	}
	if len(jws.Signatures) != 1 {
		return "", nil, fmt.Errorf("want one signature")
	}
	h := jws.Signatures[0].Protected
	if h.JSONWebKey == nil || !h.JSONWebKey.IsPublic() || h.ExtraHeaders[jose.HeaderType] != "dpop+jwt" {
		return "", nil, fmt.Errorf("bad proof header")
	}
	payload, err := jws.Verify(h.JSONWebKey)
	if err != nil {
		return "", nil, err
	}
	var c map[string]any
	if err := json.Unmarshal(payload, &c); err != nil {
		return "", nil, err
	}
	iat, _ := c["iat"].(float64)
	if c["htm"] != "POST" || c["htu"] != htu || c["jti"] == "" || c["jti"] == nil ||
		time.Since(time.Unix(int64(iat), 0)).Abs() > time.Minute {
		return "", nil, fmt.Errorf("bad proof claims")
	}
	tp, err := h.JSONWebKey.Thumbprint(crypto.SHA256)
	if err != nil {
		return "", nil, err
	}
	return base64.RawURLEncoding.EncodeToString(tp), c, nil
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
		p.login.codes[code] = codeGrant{challenge: q.Get("code_challenge"), redirect: redirect, authTime: time.Now(), jkt: q.Get("dpop_jkt")}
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
		p.login.tokenRequests++
		var jkt string
		if proof := r.Header.Get("DPoP"); proof != "" {
			tp, c, err := verifyDPoPProof(proof, p.URL()+"/token")
			if err != nil {
				p.login.mu.Unlock()
				http.Error(w, `{"error":"invalid_dpop_proof"}`, http.StatusBadRequest)
				return
			}
			if p.login.dpopNonce != "" && c["nonce"] != p.login.dpopNonce {
				w.Header().Set("DPoP-Nonce", p.login.dpopNonce)
				if p.login.dpopRotate { // the nonce just handed out is already stale
					p.login.dpopNonce = randomString()
				}
				p.login.mu.Unlock()
				http.Error(w, `{"error":"use_dpop_nonce"}`, http.StatusBadRequest)
				return
			}
			jkt, p.login.lastProof = tp, c
		}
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
			if !ok || g.redirect != r.Form.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge ||
				(g.jkt != "" && g.jkt != jkt) {
				p.login.mu.Unlock()
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			authTime = g.authTime
		case "refresh_token":
			rg, ok := p.login.refresh[r.Form.Get("refresh_token")]
			if !ok || rg.jkt != jkt { // a bound refresh token needs a proof with its key
				p.login.mu.Unlock()
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			authTime = rg.authTime // refresh keeps the original login time
		default:
			p.login.mu.Unlock()
			http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			return
		}
		if p.login.refresh == nil {
			p.login.refresh = map[string]refreshGrant{}
		}
		rt := randomString()
		p.login.refresh[rt] = refreshGrant{authTime: authTime, jkt: jkt}
		tokenType := "Bearer"
		if jkt != "" {
			tokenType = "DPoP"
		}
		if p.login.tokenType != "" {
			tokenType = p.login.tokenType
		}
		rfc9068 := p.login.rfc9068
		p.login.mu.Unlock()
		claims := map[string]any{"sub": sub, "aud": "kube-pulse", "azp": "kube-pulse",
			"auth_time": authTime.Unix(), "exp": time.Now().Add(ttl).Unix()}
		idToken := ""
		if rfc9068 {
			idToken = p.Token(t, claims)
			claims = map[string]any{"sub": sub, "aud": []string{"kube-pulse", "project-1"}, "client_id": "kube-pulse",
				"exp": time.Now().Add(ttl).Unix()}
		}
		if jkt != "" {
			claims["cnf"] = map[string]any{"jkt": jkt}
		}
		access := p.Token(t, claims)
		if idToken == "" {
			idToken = access
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": tokenType,
			"expires_in": int(ttl.Seconds()), "refresh_token": rt, "id_token": idToken})
	}
}

func randomString() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
