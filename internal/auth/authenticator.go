package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/invite"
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
// token -> binding (person, then DPoP key) -> RBAC for OIDC devices, and rate
// limit -> device certificate -> no token -> live entry -> RBAC for invited
// devices. Positive results are cached briefly (for invited devices only
// the RBAC answer; the entry is read on every call).
type Authenticator struct {
	verifier   TokenVerifier
	authorizer Authorizer
	entries    DeviceEntries // nil: invitations off, invite certificates are refused
	now        func() time.Time

	mu        sync.Mutex
	cache     map[string]cacheEntry // key: sha256(token)|cert fingerprint, or invite|cert fingerprint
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

// DeviceEntries is the agent's view of the entries of invited devices
// (implemented by invite.Store).
type DeviceEntries interface {
	Ready(now time.Time) error
	ByDevice(deviceID string) (invite.Invitation, bool)
	UpdateStatus(ctx context.Context, inv invite.Invitation) (invite.Invitation, error)
}

// Call is what a caller presented.
type Call struct {
	Cert       *x509.Certificate
	Token      string // bearer token; "" if none or not of scheme Bearer
	AuthHeader bool   // an authorization header was sent at all (even empty)
}

// NewAuthenticator wires the checks; d may be nil (no invited devices), now
// may be nil (time.Now).
func NewAuthenticator(v TokenVerifier, a Authorizer, d DeviceEntries, now func() time.Time) *Authenticator {
	if now == nil {
		now = time.Now
	}
	return &Authenticator{verifier: v, authorizer: a, entries: d, now: now,
		cache: map[string]cacheEntry{}, failures: map[string]*failureWindowState{}}
}

// Authenticate checks a call that carries rawToken (an authorization header
// is assumed present iff rawToken is not empty). Prefer AuthenticateCall.
func (a *Authenticator) Authenticate(ctx context.Context, rawToken string, cert *x509.Certificate, useCache bool) (Identity, error) {
	return a.AuthenticateCall(ctx, Call{Cert: cert, Token: rawToken, AuthHeader: rawToken != ""}, useCache)
}

// AuthenticateCall checks a call. useCache=false forces a full check (used
// for the periodic re-check of long streams). The certificate alone decides
// the path: OIDC certificates need a token of the same person, invite
// certificates must come without any authorization header and need their
// live entry (see checkInvite).
func (a *Authenticator) AuthenticateCall(ctx context.Context, c Call, useCache bool) (Identity, error) {
	cert := c.Cert
	if cert == nil {
		return Identity{}, fmt.Errorf("%w: no client certificate", ErrPermissionDenied)
	}
	// Rate limit and cache are keyed by the exact certificate (fingerprint),
	// not the serial: serials are only unique per CA. Invite and OIDC
	// certificates are different certificates, so their failures never
	// count against each other.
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
	if certID.Kind == KindInvite {
		id, err := a.checkInvite(ctx, c, certID, fp, useCache)
		if err == nil || errors.Is(err, ErrUnavailable) {
			counted = false // success, or an outage that is not the caller's fault
		}
		return id, err
	}
	rawToken := c.Token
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

// checkInvite authenticates an invited device: no authorization header, a
// store that is loaded and current, a redeemed entry for the device id of
// the same person that names exactly this certificate, then RBAC for
// invite:<person> without groups. The entry is read on every call (an
// in-memory informer read), so a deleted entry is refused on the very next
// call; only the RBAC answer is cached, keyed by the certificate
// fingerprint alone.
func (a *Authenticator) checkInvite(ctx context.Context, c Call, certID CertIdentity, fp string, useCache bool) (Identity, error) {
	if c.AuthHeader {
		return Identity{}, fmt.Errorf("%w: invite certificate with authorization header", ErrPermissionDenied)
	}
	if a.entries == nil {
		return Identity{}, fmt.Errorf("%w: invitations not enabled", ErrPermissionDenied)
	}
	if err := a.entries.Ready(a.now()); err != nil {
		return Identity{}, fmt.Errorf("%w: invitation store: %v", ErrUnavailable, err)
	}
	inv, ok := a.entries.ByDevice(certID.DeviceID)
	switch {
	case !ok && a.now().Sub(c.Cert.NotBefore) < freshCertWindow:
		// Just redeemed: this replica's watch may not show the entry yet.
		// Refused either way, but as an outage (not final for the app, not
		// a failed attempt) instead of revoked.
		return Identity{}, fmt.Errorf("%w: entry not yet visible", ErrUnavailable)
	case !ok:
		return Identity{}, fmt.Errorf("%w: no entry for device", ErrRevoked)
	case inv.RedeemedAt.IsZero():
		return Identity{}, fmt.Errorf("%w: entry not redeemed", ErrRevoked)
	case inv.Person != certID.Person:
		return Identity{}, fmt.Errorf("%w: entry belongs to another person", ErrRevoked)
	case subtle.ConstantTimeCompare([]byte(fp), []byte(inv.CertSHA256)) != 1:
		// Seam for Task 8 (RenewDevice): PendingCertSHA256 will be accepted
		// here as well and then promoted. Until then only CertSHA256 counts.
		return Identity{}, fmt.Errorf("%w: certificate does not match entry", ErrRevoked)
	}

	id := Identity{Cert: certID}
	key := inviteCacheKey(fp)
	if useCache {
		if _, ok := a.cached(key); ok {
			return id, nil
		}
	}
	if err := a.authorizer.Allowed(ctx, Principal{User: InviteUserPrefix + certID.Person}); err != nil {
		if errors.Is(err, ErrPermissionDenied) {
			return Identity{}, fmt.Errorf("%w: %v", ErrAccessDenied, err)
		}
		return Identity{}, err
	}
	a.store(key, id)
	return id, nil
}

// freshCertWindow: a device certificate younger than this (now - NotBefore)
// whose entry is missing gets Unavailable instead of revoked. A redemption
// writes the entry and hands out the certificate at once, but each replica
// sees the entry only once its watch delivers it. The signer backdates
// NotBefore by 1 minute, so this leaves about 2 minutes for the watch.
const freshCertWindow = 3 * time.Minute

// InviteUserPrefix prefixes the person of an invitation to form the RBAC
// user ("invite:anna"); "invite" is a reserved issuer name, so no OIDC user
// can look the same.
const InviteUserPrefix = inviteHost + ":"

// inviteCacheKey keys cached RBAC answers of invited devices: the
// certificate alone is the credential.
func inviteCacheKey(certFingerprint string) string { return "invite|" + certFingerprint }

// ForgetDevice drops the cached RBAC answer of an invited device (called
// when its entry is deleted). The entry check itself is never cached, so
// this only frees memory early.
func (a *Authenticator) ForgetDevice(deviceID string) {
	if deviceID == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, e := range a.cache {
		if e.id.Cert.Kind == KindInvite && e.id.Cert.DeviceID == deviceID {
			delete(a.cache, k)
		}
	}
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
	if err := a.authorizer.Allowed(ctx, tokID.Principal()); err != nil {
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
