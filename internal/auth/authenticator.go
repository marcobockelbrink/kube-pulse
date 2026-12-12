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
	// Promoted: an invited device called with its entry's pending
	// (renewed) certificate, which is now the entry's current one.
	Promoted bool
}

// PromotionEvent reports one attempt to make an invited device's pending
// certificate the current one (for the audit log).
type PromotionEvent struct {
	Person, DeviceID string
	// Err is nil if the pending certificate is now the current one.
	Err error
}

// OnPromotion sets fn, called once per promotion attempt, synchronously in
// the call (nil: none). Set it before serving.
func (a *Authenticator) OnPromotion(fn func(PromotionEvent)) {
	a.mu.Lock()
	a.onPromotion = fn
	a.mu.Unlock()
}

// Authenticator runs all checks in order: rate limit -> device certificate ->
// revocation -> token -> binding (person, then DPoP key) -> RBAC for OIDC
// devices, and rate limit -> device certificate -> revocation -> no token ->
// live entry -> RBAC for invited devices. Positive results are cached briefly (for invited devices only
// the RBAC answer; the entry is read on every call).
type Authenticator struct {
	verifier   TokenVerifier
	authorizer Authorizer
	entries    DeviceEntries // nil: invitations off, invite certificates are refused
	now        func() time.Time

	mu          sync.Mutex
	revocations Revocations           // nil: no revocation check
	cache       map[string]cacheEntry // key: sha256(token)|cert fingerprint, or invite|cert fingerprint
	failures    map[string]*failureWindowState
	lastPrune   time.Time
	onPromotion func(PromotionEvent)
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

// Revocations is the agent's view of revoked device certificates
// (implemented by invite.Revocations): Revoked gets the serial as lowercase
// hex without leading zeros; Ready returns invite.ErrAbsent if the
// Revocation CRD does not exist, another error if the store is not usable.
type Revocations interface {
	Revoked(serial string) bool
	Ready(now time.Time) error
}

// UseRevocations sets the revocation store (nil: none). Set it before
// serving. Every call then checks the serial of the presented certificate,
// of both kinds, before any cache lookup and before the token is verified.
//
// Only one outage state lets calls through:
//   - CRD positively absent (invite.ErrAbsent: never loaded, and the last
//     list/watch was answered NotFound): there can be no revocation, so none
//     applies. Helm does not install CRDs on upgrade, so a cluster may lack
//     the Revocation CRD; that must not lock every existing user out. The
//     agent warns that revocations are not enforced.
//   - anything else is fail closed, Unavailable and not counted: never
//     loaded for another reason (first list in flight, Forbidden, timeout,
//     429, 5xx), or loaded once and disconnected for more than 5 minutes
//     (also when a relist finds the CRD deleted): a revocation could exist
//     that this replica does not know.
func (a *Authenticator) UseRevocations(r Revocations) {
	a.mu.Lock()
	a.revocations = r
	a.mu.Unlock()
}

// checkRevoked applies the revocation store (see UseRevocations).
func (a *Authenticator) checkRevoked(cert *x509.Certificate) error {
	a.mu.Lock()
	r := a.revocations
	a.mu.Unlock()
	if r == nil {
		return nil
	}
	if err := r.Ready(a.now()); err != nil && !errors.Is(err, invite.ErrAbsent) {
		return fmt.Errorf("%w: revocation store: %v", ErrUnavailable, err)
	}
	if r.Revoked(cert.SerialNumber.Text(16)) {
		return fmt.Errorf("%w: certificate serial revoked", ErrRevoked)
	}
	return nil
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
	// Before the cache and the token: a revoked certificate gets nothing.
	if err := a.checkRevoked(cert); err != nil {
		if errors.Is(err, ErrUnavailable) {
			counted = false // an outage is not the caller's fault
		}
		return Identity{}, err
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
// the same person that names exactly this certificate (as current, or as
// pending after a renewal), then RBAC for invite:<person> without groups.
// A pending certificate is promoted to the current one before the call is
// allowed (see promote). The entry is read on every call (an in-memory
// informer read), so a deleted entry is refused on the very next call; only
// the RBAC answer is cached, keyed by the certificate fingerprint alone.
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
	current := ok && subtle.ConstantTimeCompare([]byte(fp), []byte(inv.CertSHA256)) == 1
	pending := ok && !current && inv.PendingCertSHA256 != "" &&
		subtle.ConstantTimeCompare([]byte(fp), []byte(inv.PendingCertSHA256)) == 1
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
	case !current && !pending && a.now().Sub(c.Cert.NotBefore) < freshCertWindow:
		// Just renewed: this replica's watch may not show the new pending
		// fingerprint yet. Refused either way, but as an outage (not final
		// for the app, not a failed attempt) instead of revoked.
		return Identity{}, fmt.Errorf("%w: certificate not yet visible", ErrUnavailable)
	case !current && !pending:
		return Identity{}, fmt.Errorf("%w: certificate does not match entry", ErrRevoked)
	}

	id := Identity{Cert: certID}
	if err := a.allowInvite(ctx, certID, fp, useCache && !pending); err != nil {
		return Identity{}, err
	}
	if pending {
		if err := a.promote(ctx, inv, c.Cert, fp); err != nil {
			return Identity{}, err
		}
		id.Promoted = true
	}
	return id, nil
}

// allowInvite asks RBAC for invite:<person> (answer cached by fingerprint).
func (a *Authenticator) allowInvite(ctx context.Context, certID CertIdentity, fp string, useCache bool) error {
	key := inviteCacheKey(fp)
	if useCache {
		if _, ok := a.cached(key); ok {
			return nil
		}
	}
	if err := a.authorizer.Allowed(ctx, Principal{User: InviteUserPrefix + certID.Person}); err != nil {
		if errors.Is(err, ErrPermissionDenied) {
			return fmt.Errorf("%w: %v", ErrAccessDenied, err)
		}
		return err
	}
	a.store(key, Identity{Cert: certID})
	return nil
}

// promoteTimeout bounds the status write of a promotion.
const promoteTimeout = 10 * time.Second

// promote makes the presented pending certificate the entry's current one:
// UpdateStatus with the read resourceVersion (certSHA256 = presented,
// pendingCertSHA256 cleared, certNotAfter = presented NotAfter; everything
// else as read), no retry. The call is allowed only once that is confirmed:
//   - written: allowed;
//   - conflict: the entry is read once more from the store. Shows it this
//     certificate as current (another replica or a parallel call promoted
//     it), allowed; still the version that was read, or still this
//     certificate as pending (the store has not caught up, or an unrelated
//     change raced), Unavailable; anything else (gone, other certificate),
//     revoked;
//   - any other write error: Unavailable.
//
// Each attempt reports one PromotionEvent.
func (a *Authenticator) promote(ctx context.Context, inv invite.Invitation, cert *x509.Certificate, fp string) (err error) {
	defer func() { a.reportPromotion(inv.Person, inv.DeviceID, err) }()
	upd := inv
	upd.CertSHA256, upd.PendingCertSHA256, upd.CertNotAfter = fp, "", cert.NotAfter
	wctx, cancel := context.WithTimeout(ctx, promoteTimeout)
	defer cancel()
	_, werr := a.entries.UpdateStatus(wctx, upd)
	switch {
	case werr == nil:
		return nil
	case !errors.Is(werr, invite.ErrConflict):
		return fmt.Errorf("%w: promote pending certificate: write failed", ErrUnavailable)
	}
	cur, ok := a.entries.ByDevice(inv.DeviceID)
	switch {
	case !ok || cur.Person != inv.Person:
		return fmt.Errorf("%w: entry gone after promotion conflict", ErrRevoked)
	case subtle.ConstantTimeCompare([]byte(fp), []byte(cur.CertSHA256)) == 1:
		return nil // promoted concurrently
	case cur.ResourceVersion == inv.ResourceVersion,
		cur.PendingCertSHA256 != "" && subtle.ConstantTimeCompare([]byte(fp), []byte(cur.PendingCertSHA256)) == 1:
		return fmt.Errorf("%w: promotion conflict, entry not current yet", ErrUnavailable)
	default:
		return fmt.Errorf("%w: another certificate became current", ErrRevoked)
	}
}

func (a *Authenticator) reportPromotion(person, deviceID string, err error) {
	a.mu.Lock()
	fn := a.onPromotion
	a.mu.Unlock()
	if fn != nil {
		fn(PromotionEvent{Person: person, DeviceID: deviceID, Err: err})
	}
}

// freshCertWindow: a device certificate younger than this (now - NotBefore)
// whose entry is missing, or whose found entry names it neither as current
// nor as pending, gets Unavailable instead of revoked. A redemption or
// renewal writes the entry and hands out the certificate at once, but each
// replica sees the write only once its watch delivers it. The signer
// backdates NotBefore by 1 minute, so this leaves about 2 minutes for the
// watch. It never lets a call through.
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
