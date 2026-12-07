// Package cli implements the kubepulse command line client: OIDC login with
// PKCE (RFC 8252 loopback redirect), device enrollment and pulse queries.
// It is the reference client for the mobile apps.
package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
)

// freshLoginMaxAge mirrors the agent's requirement for enrollment (with a
// safety margin so the token is still fresh when it arrives).
const freshLoginMaxAge = 4 * time.Minute

// LoginConfig configures an interactive OIDC login.
type LoginConfig struct {
	Issuer, ClientID string
	// Fresh forces a new authentication at the IdP (prompt=login, max_age=0),
	// required for device enrollment.
	Fresh bool
	// Key is the device key the tokens are bound to (DPoP, RFC 9449); the
	// same key signs the enrollment CSR. Required.
	Key *ecdsa.PrivateKey
	// AllowUnbound accepts a token the issuer did not bind to Key (no DPoP,
	// e.g. Zitadel; agent issuer with dpop: optional), with a warning.
	// Explicit opt-in (--allow-unbound-token); default is to refuse.
	AllowUnbound bool
	Warnings     io.Writer          // destination of warnings (nil = os.Stderr)
	HTTPClient   *http.Client       // for discovery and token requests (nil = default)
	OpenBrowser  func(string) error // opens the authorization URL
}

// oauthConfig discovers the issuer and returns the OAuth2 config and a
// context whose HTTP client attaches DPoP proofs (signed with key) to token
// requests.
func oauthConfig(ctx context.Context, issuer, clientID, redirect string, client *http.Client, key *ecdsa.PrivateKey) (*oauth2.Config, context.Context, error) {
	if client != nil {
		ctx = oidc.ClientContext(ctx, client)
	}
	p, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, ctx, fmt.Errorf("discovery of %s: %w", issuer, err)
	}
	ep := p.Endpoint()
	ep.AuthStyle = oauth2.AuthStyleInParams // public client: client_id in the body, one request per grant
	dpopClient, err := newDPoPClient(client, key, ep.TokenURL)
	if err != nil {
		return nil, ctx, fmt.Errorf("token endpoint of %s: %w", issuer, err)
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, dpopClient)
	return &oauth2.Config{ClientID: clientID, Endpoint: ep, RedirectURL: redirect,
		Scopes: []string{oidc.ScopeOpenID}}, ctx, nil
}

func isDPoP(tok *oauth2.Token) bool { return strings.EqualFold(tok.TokenType, "DPoP") }

// checkDPoPToken rejects tokens the issuer did not bind to the device key.
func checkDPoPToken(tok *oauth2.Token) error {
	if !isDPoP(tok) {
		return fmt.Errorf("issuer returned token_type %q, not DPoP: tokens are not bound to the device key (enable \"Require DPoP bound tokens\" for the client)", tok.TokenType)
	}
	return nil
}

// Login runs the authorization code flow with PKCE (S256) through the system
// browser and a one-shot loopback server on 127.0.0.1.
func Login(ctx context.Context, cfg LoginConfig) (*oauth2.Token, error) {
	if !strings.HasPrefix(cfg.Issuer, "https://") {
		return nil, errors.New("issuer must be an https:// URL")
	}
	if cfg.Key == nil {
		return nil, errors.New("no device key for DPoP")
	}
	jkt := auth.ThumbprintP256(&cfg.Key.PublicKey)
	if jkt == "" {
		return nil, errors.New("device key must be EC P-256")
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer func() { _ = lis.Close() }()
	redirect := fmt.Sprintf("http://%s/callback", lis.Addr())
	oc, ctx, err := oauthConfig(ctx, cfg.Issuer, cfg.ClientID, redirect, cfg.HTTPClient, cfg.Key)
	if err != nil {
		return nil, err
	}

	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	// dpop_jkt binds the authorization code to the device key already.
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("dpop_jkt", jkt)}
	if cfg.Fresh {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}

	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		// A callback with a foreign state (e.g. a web page probing local
		// ports) is ignored; the login keeps waiting for the real one.
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "invalid login callback", http.StatusBadRequest)
			return
		}
		var res result
		switch {
		case q.Get("error") != "":
			res.err = fmt.Errorf("login failed: %s", q.Get("error"))
		default:
			res.code = q.Get("code")
		}
		msg := "Anmeldung empfangen – du kannst dieses Fenster schließen."
		if res.err != nil {
			msg = "Anmeldung fehlgeschlagen: " + res.err.Error()
		}
		_, _ = fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><p>%s</p>", html.EscapeString(msg))
		select {
		case results <- res:
		default:
		}
	})}
	go func() { _ = srv.Serve(lis) }()
	defer func() { _ = srv.Close() }()

	if cfg.OpenBrowser == nil {
		return nil, errors.New("no browser opener configured")
	}
	authURL := oc.AuthCodeURL(state, opts...)
	if err := checkAuthURL(authURL); err != nil {
		return nil, err
	}
	if err := cfg.OpenBrowser(authURL); err != nil {
		return nil, fmt.Errorf("open browser: %w", err)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-results:
		if res.err != nil {
			return nil, res.err
		}
		tok, err := oc.Exchange(ctx, res.code, oauth2.VerifierOption(verifier))
		if err != nil {
			return nil, fmt.Errorf("token exchange: %w", err)
		}
		if err := checkDPoPToken(tok); err != nil {
			if !cfg.AllowUnbound {
				return nil, fmt.Errorf("%w; for an issuer with dpop: optional use --allow-unbound-token", err)
			}
			_, _ = fmt.Fprintln(warnTo(cfg.Warnings), unboundWarning)
		}
		return tok, nil
	}
}

// checkAuthURL only lets https URLs (from the IdP discovery) reach the
// system browser.
func checkAuthURL(u string) error {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return errors.New("authorization endpoint must be an https URL")
	}
	return nil
}

// CurrentToken returns a valid access token of the stored session (any
// issuer); see CurrentTokenFor.
func CurrentToken(ctx context.Context, st *Store, client *http.Client) (*oauth2.Token, error) {
	return CurrentTokenFor(ctx, st, client, "", nil)
}

// CurrentTokenFor returns a valid access token of the stored session,
// refreshing (and persisting) it if needed; the refresh carries a DPoP proof
// with the store's device key. If issuer is set and the session belongs to a
// different issuer, it fails without using or refreshing the token, so a
// token never reaches an agent of another issuer. Each use of an unbound
// token (stored opt-in) is reported on warnings (nil = stderr).
func CurrentTokenFor(ctx context.Context, st *Store, client *http.Client, issuer string, warnings io.Writer) (*oauth2.Token, error) {
	s, err := st.LoadSession()
	if err != nil {
		return nil, fmt.Errorf("not logged in (kubepulse login): %w", err)
	}
	if issuer != "" && !sameIssuer(issuer, s.Issuer) {
		return nil, fmt.Errorf("stored login is for issuer %s, not %s: refusing to send its token (kubepulse login --issuer %s)", s.Issuer, issuer, issuer)
	}
	key, err := st.Key()
	if err != nil {
		return nil, err
	}
	oc, ctx, err := oauthConfig(ctx, s.Issuer, s.ClientID, "", client, key)
	if err != nil {
		return nil, err
	}
	tok, err := oc.TokenSource(ctx, s.Token).Token()
	if err != nil {
		return nil, fmt.Errorf("refresh token (kubepulse login): %w", err)
	}
	// An opted-in unbound session may refresh to unbound tokens; a bound
	// session must stay bound (no silent downgrade).
	if err := checkDPoPToken(tok); err != nil && !s.Unbound {
		return nil, fmt.Errorf("%w (kubepulse login)", err)
	}
	if tok.AccessToken != s.Token.AccessToken {
		s.Token = tok
		if isDPoP(tok) {
			s.Unbound = false // once bound, stays bound
		}
		if err := st.SaveSession(s); err != nil {
			return nil, err
		}
	}
	if !isDPoP(tok) {
		_, _ = fmt.Fprintf(warnTo(warnings), "WARNUNG / WARNING: using an unbound token for %s (not bound to this device key)\n", issuerHost(s.Issuer))
	}
	return tok, nil
}

// NeedsFreshLogin reports whether the access token's login (auth_time) is
// too old for device enrollment. The claim is read without verification,
// only to decide whether to log in again; the agent verifies the token.
func NeedsFreshLogin(accessToken string, now time.Time) bool {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return true
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return true
	}
	var c struct {
		AuthTime int64 `json:"auth_time"`
	}
	if json.Unmarshal(payload, &c) != nil || c.AuthTime == 0 {
		return true
	}
	return now.Sub(time.Unix(c.AuthTime, 0)) > freshLoginMaxAge
}

// NewSession returns the session to store for a login with cfg. It records
// whether the token is unbound (only possible with cfg.AllowUnbound), so
// refreshes of an opted-in session accept unbound tokens while a DPoP-bound
// session never downgrades.
func NewSession(cfg LoginConfig, tok *oauth2.Token) Session {
	return Session{Issuer: cfg.Issuer, ClientID: cfg.ClientID, Token: tok, Unbound: !isDPoP(tok)}
}

// unboundWarning is printed when an unbound token is accepted.
const unboundWarning = "WARNUNG / WARNING: token is NOT bound to this device key – a leaked token can be replayed; only for issuers configured dpop: optional"

// sameIssuer compares issuer URLs exactly after normalization: scheme and
// host case-insensitive, a trailing slash of the path ignored.
func sameIssuer(a, b string) bool {
	norm := func(s string) string {
		u, err := url.Parse(s)
		if err != nil {
			return s
		}
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		u.Path = strings.TrimSuffix(u.Path, "/")
		u.RawPath = ""
		return u.String()
	}
	return norm(a) == norm(b)
}

func warnTo(w io.Writer) io.Writer {
	if w == nil {
		return os.Stderr
	}
	return w
}

func issuerHost(issuer string) string {
	if u, err := url.Parse(issuer); err == nil && u.Host != "" {
		return u.Host
	}
	return issuer
}
