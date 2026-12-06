package auth

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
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
}

// Authenticator runs all checks in order: rate limit -> device certificate ->
// token -> binding -> RBAC. Positive results are cached briefly.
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
	certID, err := IdentityFromCert(cert)
	if err != nil {
		// no usable identity in the certificate: count against its serial
		if cert != nil && cert.SerialNumber != nil {
			a.recordFailure(cert.SerialNumber.Text(16))
		}
		return Identity{}, err
	}
	if a.rateLimited(certID.Serial) {
		return Identity{}, ErrRateLimited
	}
	if rawToken == "" {
		a.recordFailure(certID.Serial)
		return Identity{}, ErrUnauthenticated
	}

	key := cacheKey(rawToken, certID.Serial)
	if useCache {
		if id, ok := a.cached(key); ok {
			return id, nil
		}
	}

	id, err := a.check(ctx, rawToken, certID)
	if err != nil {
		if !errors.Is(err, ErrUnavailable) {
			a.recordFailure(certID.Serial)
		}
		return Identity{}, err
	}
	a.store(key, id)
	return id, nil
}

func (a *Authenticator) check(ctx context.Context, rawToken string, certID CertIdentity) (Identity, error) {
	tokID, err := a.verifier.Verify(ctx, rawToken)
	if err != nil {
		return Identity{}, err
	}
	if err := Bind(certID, tokID); err != nil {
		return Identity{}, err
	}
	if err := a.authorizer.Allowed(ctx, tokID); err != nil {
		return Identity{}, err
	}
	return Identity{Cert: certID, Token: tokID}, nil
}

func cacheKey(rawToken, serial string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:]) + "|" + serial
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

func (a *Authenticator) rateLimited(serial string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.failures[serial]
	if !ok {
		return false
	}
	if a.now().Sub(f.start) >= failureWindow {
		delete(a.failures, serial)
		return false
	}
	return f.count >= maxFailures
}

func (a *Authenticator) recordFailure(serial string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	f, ok := a.failures[serial]
	if !ok || now.Sub(f.start) >= failureWindow {
		a.failures[serial] = &failureWindowState{start: now, count: 1}
		return
	}
	f.count++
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
