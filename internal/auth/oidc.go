package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// TokenIdentity is the verified identity from an OIDC token.
type TokenIdentity struct {
	Issuer   string // issuer short name (IssuerConfig.Name)
	Subject  string // immutable "sub" claim
	Username string // preferred_username, audit only (mutable, never used for decisions)
	Groups   []string
	Expiry   time.Time
	AuthTime time.Time // when the person actually logged in (auth_time); zero if absent
	ACR      string    // authentication context class (e.g. MFA level)
	// JKT is cnf.jkt (RFC 9449): the thumbprint of the key the token is
	// bound to; "" only if the token has no cnf. A malformed cnf is kept as
	// an invalid value so that CheckDPoP rejects it instead of treating it as
	// unbound.
	JKT string
	// DPoPOptional is the issuer's policy (IssuerConfig.DPoP == "optional").
	// The zero value means required (fail closed).
	DPoPOptional bool
	// AtHash is the at_hash claim (OIDC Core 3.1.3.6) of an ID token; "" if
	// the token has none.
	AtHash string
	// Alg is the JWS algorithm the signature was verified with, taken from
	// the verified token's own header.
	Alg string
}

// Verifier verifies OIDC tokens of several issuers. Discovery runs lazily
// and is retried on failure, so an unreachable issuer never blocks startup
// or the other issuers.
type Verifier struct {
	client  *http.Client
	issuers map[string]*issuer // keyed by issuer URL
	now     func() time.Time
}

type issuer struct {
	cfg IssuerConfig

	mu          sync.Mutex
	verifier    *oidc.IDTokenVerifier
	keys        *keySet
	lastFailure time.Time // last failed discovery
	lastErr     error
	now         func() time.Time
}

// discoveryBackoff limits discovery attempts for an unreachable issuer.
const discoveryBackoff = 30 * time.Second

// NewVerifier creates a verifier for the given issuers. httpClient is used for
// discovery and JWKS (nil = http.DefaultClient).
func NewVerifier(_ context.Context, issuers []IssuerConfig, httpClient *http.Client) *Verifier {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	v := &Verifier{client: httpClient, issuers: map[string]*issuer{}, now: time.Now}
	for _, c := range issuers {
		is := &issuer{cfg: c}
		is.now = func() time.Time { return v.now() }
		v.issuers[c.URL] = is
	}
	return v
}

// Verify checks signature, issuer, audience, expiry and not-before of rawToken.
func (v *Verifier) Verify(ctx context.Context, rawToken string) (TokenIdentity, error) {
	iss, err := unverifiedIssuer(rawToken)
	if err != nil {
		return TokenIdentity{}, ErrUnauthenticated
	}
	is, ok := v.issuers[iss]
	if !ok {
		return TokenIdentity{}, ErrUnauthenticated
	}
	ctx = oidc.ClientContext(ctx, v.client)
	verifier, err := is.get(ctx, v.client, v.now())
	if err != nil {
		return TokenIdentity{}, ErrUnavailable
	}
	// Check the signature first with our key set: go-oidc wraps key set errors
	// with %v, which would lose the typed outage error. Only a JWKS transport
	// failure counts as an outage; everything else is a bad token.
	_, alg, err := is.keys.verify(rawToken)
	if err != nil {
		if errors.Is(err, errKeysUnavailable) {
			return TokenIdentity{}, ErrUnavailable
		}
		return TokenIdentity{}, ErrUnauthenticated
	}
	tok, err := verifier.Verify(ctx, rawToken)
	if err != nil {
		return TokenIdentity{}, ErrUnauthenticated
	}
	if tok.Subject == "" {
		return TokenIdentity{}, ErrUnauthenticated
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return TokenIdentity{}, ErrUnauthenticated
	}
	if nbf, ok := claims["nbf"].(float64); ok && time.Unix(int64(nbf), 0).After(v.now().Add(30*time.Second)) {
		return TokenIdentity{}, fmt.Errorf("%w: token not yet valid", ErrUnauthenticated)
	}
	// A token with several audiences must have been issued to kube-pulse
	// (azp), not to another app that merely lists us as an audience. JWT
	// access tokens after RFC 9068 (Zitadel) name the client in client_id
	// instead; it counts only when there is no azp.
	if auds, ok := claims["aud"].([]any); ok && len(auds) > 1 {
		// A present but unusable azp (null, no string) stays "" and is
		// refused: no fallback to client_id (fail closed).
		var azp string
		if raw, present := claims["azp"]; present {
			azp, _ = raw.(string)
		} else {
			azp, _ = claims["client_id"].(string)
		}
		if azp != is.cfg.Audience {
			return TokenIdentity{}, fmt.Errorf("%w: token issued to another client", ErrUnauthenticated)
		}
	}
	username, _ := claims["preferred_username"].(string)
	acr, _ := claims["acr"].(string)
	// A present but unusable at_hash (null, no string, empty) is kept as an
	// invalid value that never matches: it must not count as absent.
	var atHash string
	if raw, present := claims["at_hash"]; present {
		if h, ok := raw.(string); ok && h != "" {
			atHash = h
		} else {
			atHash = invalidAtHash
		}
	}
	var authTime time.Time
	if at, ok := claims["auth_time"].(float64); ok && at > 0 {
		authTime = time.Unix(int64(at), 0)
	}
	return TokenIdentity{
		Issuer:       is.cfg.Name,
		Subject:      tok.Subject,
		Username:     username,
		Groups:       groupsFrom(claims[is.cfg.GroupsClaim]),
		Expiry:       tok.Expiry,
		AuthTime:     authTime,
		ACR:          acr,
		JKT:          jktFrom(claims),
		DPoPOptional: is.cfg.DPoP == DPoPOptional,
		AtHash:       atHash,
		Alg:          alg,
	}, nil
}

// invalidAtHash marks a present but unusable at_hash claim. It is shorter than
// any real at_hash (22, 32 or 43 characters), so AtHashMatches never accepts it.
const invalidAtHash = "invalid-at-hash"

// invalidJKT marks a present but unusable cnf; it never passes CheckDPoP's
// format check, so such a token is rejected on required and optional issuers.
const invalidJKT = "invalid-cnf"

// jktFrom returns cnf.jkt: "" only if the token has no cnf at all (unbound).
// Any present cnf must be an object carrying a non-empty string jkt;
// everything else (no object, null, no jkt, e.g. only an mTLS "x5t#S256",
// non-string or empty jkt) yields invalidJKT - no silent downgrade to unbound.
func jktFrom(claims map[string]any) string {
	cnf, present := claims["cnf"]
	if !present {
		return ""
	}
	obj, ok := cnf.(map[string]any)
	if !ok {
		return invalidJKT
	}
	if jkt, ok := obj["jkt"].(string); ok && jkt != "" {
		return jkt
	}
	return invalidJKT
}

func (is *issuer) get(ctx context.Context, client *http.Client, now time.Time) (*oidc.IDTokenVerifier, error) {
	is.mu.Lock()
	defer is.mu.Unlock()
	if is.verifier != nil {
		return is.verifier, nil
	}
	if !is.lastFailure.IsZero() && now.Sub(is.lastFailure) < discoveryBackoff {
		return nil, is.lastErr
	}
	// Own context (with the HTTP client): a caller that cancels its request
	// must not trigger the backoff for everyone.
	dctx, cancel := context.WithTimeout(oidc.ClientContext(context.Background(), client), 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(dctx, is.cfg.URL)
	if err != nil {
		is.lastFailure, is.lastErr = now, err
		return nil, err
	}
	jwks := providerJWKS(p)
	if jwks == "" {
		err := errors.New("discovery document has no jwks_uri")
		is.lastFailure, is.lastErr = now, err
		return nil, err
	}
	is.keys = newKeySet(jwks, client, is.now)
	is.keys.name = is.cfg.Name
	is.verifier = oidc.NewVerifier(is.cfg.URL, is.keys, &oidc.Config{
		ClientID:             is.cfg.Audience,
		SupportedSigningAlgs: []string{oidc.RS256, oidc.ES256},
		Now:                  is.now,
	})
	return is.verifier, nil
}

func providerJWKS(p *oidc.Provider) string {
	var meta struct {
		JWKSURI string `json:"jwks_uri"`
	}
	_ = p.Claims(&meta)
	return meta.JWKSURI
}

// Issuer returns the configuration of the issuer with the given short name.
func (v *Verifier) Issuer(name string) (IssuerConfig, bool) {
	for _, is := range v.issuers {
		if is.cfg.Name == name {
			return is.cfg, true
		}
	}
	return IssuerConfig{}, false
}

// unverifiedIssuer reads "iss" from the payload only to select the verifier.
// It is verified afterwards by go-oidc.
func unverifiedIssuer(raw string) (string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("not a JWS")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return "", err
	}
	return c.Iss, nil
}

// groupsFrom accepts a list of strings (Keycloak "groups") or a map whose keys
// are role names (Zitadel project roles).
func groupsFrom(v any) []string {
	var out []string
	switch g := v.(type) {
	case []any:
		for _, x := range g {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s) // keep full group paths ("/team/x")
			}
		}
	case map[string]any:
		for k := range g {
			out = append(out, k)
		}
		sort.Strings(out)
	}
	return out
}
