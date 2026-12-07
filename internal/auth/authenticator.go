package auth

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Limits from the design (docs/superpowers/specs/2026-12-06-grpc-security-design.md).
const (
	cacheTTL        = 60 * time.Second
	failureWindow   = time.Minute
	maxFailures     = 10
	maxCacheEntries = 10000
	cachePruneEvery = time.Minute
)

// TokenVerifier verifies a raw OIDC token (implemented by *Verifier).
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (TokenIdentity, error)
}

// Identity is an authenticated and authorized caller.
type Identity struct {
	Cert  CertIdentity
	Token TokenIdentity
	// DPoPBound: the token is DPoP-bound to the client certificate's key.
	DPoPBound bool
}

// Authenticator runs all checks in order: rate limit -> device certificate ->
// token -> binding (person, then DPoP key) -> RBAC. Positive results are cached briefly.
type Authenticator struct {
	verifier   TokenVerifier
	authorizer Authorizer
	now        func() time.Time

	mu        sync.Mutex
	cache     map[string]cacheEntry // key: sha256(token)|cert serial
	failures  map[string]*failureWindowState
	lastPrune time.Time
}

type cacheEntry struct {
	id      Identity
	expires time.Time
}

type failureWindowState struct {
	start time.Time
	count int
}

// NewAuthenticator wires the checks; now may be nil (time.Now).
func NewAuthenticator(v TokenVerifier, a Authorizer, now func() time.Time) *Authenticator {
	if now == nil {
		now = time.Now
	}
	return &Authenticator{verifier: v, authorizer: a, now: now,
		cache: map[string]cacheEntry{}, failures: map[string]*failureWindowState{}}
}

// Authenticate checks a call. useCache=false forces a full check (used for
// the periodic re-check of long streams).
func (a *Authenticator) Authenticate(ctx context.Context, rawToken string, cert *x509.Certificate, useCache bool) (Identity, error) {
	if cert == nil {
		return Identity{}, fmt.Errorf("%w: no client certificate", ErrPermissionDenied)
	}
	// Rate limit and cache are keyed by the exact certificate (fingerprint),
	// not the serial: serials are only unique per CA.
	fp := fingerprint(cert)
	// Reserve an attempt atomically (check + count under one lock), so
	// parallel calls cannot overrun the limit. Successful and outage results
	// give the reservation back.
	if !a.reserve(fp) {
		return Identity{}, ErrRateLimited
	}
	counted := true
	defer func() {
		if !counted {
			a.release(fp)
		}
	}()
	certID, err := IdentityFromCert(cert)
	if err != nil {
		return Identity{}, err
	}
	// TLS checks validity only at the handshake; connections can outlive
	// the certificate.
	if now := a.now(); now.After(cert.NotAfter) || now.Before(cert.NotBefore) {
		return Identity{}, fmt.Errorf("%w: device certificate expired or not yet valid", ErrPermissionDenied)
	}
	if rawToken == "" {
		return Identity{}, fmt.Errorf("%w: no token", ErrUnauthenticated)
	}

	key := cacheKey(rawToken, fp)
	if useCache {
		if id, ok := a.cached(key); ok {
			counted = false
			return id, nil
		}
	}

	id, err := a.check(ctx, rawToken, certID, cert)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			counted = false // outages are not the caller's fault
		}
		return Identity{}, err
	}
	counted = false
	a.store(key, id)
	return id, nil
}

func (a *Authenticator) check(ctx context.Context, rawToken string, certID CertIdentity, cert *x509.Certificate) (Identity, error) {
	tokID, err := a.verifier.Verify(ctx, rawToken)
	if err != nil {
		return Identity{}, err
	}
	if err := Bind(certID, tokID); err != nil {
		return Identity{}, err
	}
	// The mTLS handshake proved possession of the certificate key.
	bound, err := CheckDPoP(tokID, cert.PublicKey)
	if err != nil {
		return Identity{}, err
	}
	if err := a.authorizer.Allowed(ctx, tokID); err != nil {
		return Identity{}, err
	}
	return Identity{Cert: certID, Token: tokID, DPoPBound: bound}, nil
}

func cacheKey(rawToken, certFingerprint string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:]) + "|" + certFingerprint
}

func fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

func (a *Authenticator) cached(key string) (Identity, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.cache[key]
	if !ok || !a.now().Before(e.expires) {
		delete(a.cache, key)
		return Identity{}, false
	}
	return e.id, true
}

func (a *Authenticator) store(key string, id Identity) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	expires := now.Add(cacheTTL)
	if !id.Token.Expiry.IsZero() && id.Token.Expiry.Before(expires) {
		expires = id.Token.Expiry
	}
	a.pruneLocked(now)
	if len(a.cache) >= maxCacheEntries {
		return // bounded memory; the call itself still succeeds
	}
	a.cache[key] = cacheEntry{id: id, expires: expires}
}

// reserve counts one attempt for the certificate if the limit allows it.
func (a *Authenticator) reserve(fp string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	f, ok := a.failures[fp]
	if !ok || now.Sub(f.start) >= failureWindow {
		a.failures[fp] = &failureWindowState{start: now, count: 1}
		return true
	}
	if f.count >= maxFailures {
		return false
	}
	f.count++
	return true
}

// release gives a reserved attempt back (success or backend outage).
func (a *Authenticator) release(fp string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if f, ok := a.failures[fp]; ok && f.count > 0 {
		f.count--
	}
}

// pruneLocked drops expired cache entries and old failure windows.
func (a *Authenticator) pruneLocked(now time.Time) {
	if now.Sub(a.lastPrune) < cachePruneEvery {
		return
	}
	a.lastPrune = now
	for k, e := range a.cache {
		if !now.Before(e.expires) {
			delete(a.cache, k)
		}
	}
	for k, f := range a.failures {
		if now.Sub(f.start) >= failureWindow {
			delete(a.failures, k)
		}
	}
}
