package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

type fakeVerifier struct {
	id  TokenIdentity
	err error
}

func (f *fakeVerifier) Verify(context.Context, string) (TokenIdentity, error) { return f.id, f.err }

type fakeAuthorizer struct {
	calls atomic.Int64
	err   error
}

func (f *fakeAuthorizer) Allowed(context.Context, Principal) error { f.calls.Add(1); return f.err }

type authFixture struct {
	a    *Authenticator
	v    *fakeVerifier
	z    *fakeAuthorizer
	now  time.Time
	cert *x509.Certificate
}

func newAuthFixture(t *testing.T) *authFixture {
	t.Helper()
	f := &authFixture{
		v:   &fakeVerifier{id: TokenIdentity{Issuer: "kc", Subject: "alice", Expiry: time.Now().Add(time.Hour)}},
		z:   &fakeAuthorizer{},
		now: time.Now(),
	}
	f.cert = authtest.NewPKI(t).ClientCert(t, "kc", "alice").Leaf
	f.v.id.JKT = ThumbprintP256(f.cert.PublicKey.(*ecdsa.PublicKey)) // bound to the device key
	f.a = NewAuthenticator(f.v, f.z, nil, func() time.Time { return f.now })
	return f
}

func TestAuthenticateOrderAndSuccess(t *testing.T) {
	f := newAuthFixture(t)
	id, err := f.a.Authenticate(context.Background(), "tok", f.cert, true)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if id.Cert.Subject != "alice" || id.Token.Subject != "alice" {
		t.Errorf("unexpected identity: %+v", id)
	}

	// token of another person -> denied before RBAC is asked
	f.v.id.Subject = "bob"
	calls := f.z.calls.Load()
	if _, err := f.a.Authenticate(context.Background(), "tok-bob", f.cert, true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	if f.z.calls.Load() != calls {
		t.Error("RBAC must not be asked when certificate and token do not match")
	}
}

func TestAuthenticateRateLimit(t *testing.T) {
	f := newAuthFixture(t)
	f.v.err = ErrUnauthenticated
	for i := 0; i < 10; i++ {
		if _, err := f.a.Authenticate(context.Background(), "bad", f.cert, true); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	f.v.err = nil // even a good token is refused now
	if _, err := f.a.Authenticate(context.Background(), "good", f.cert, true); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	f.now = f.now.Add(61 * time.Second)
	if _, err := f.a.Authenticate(context.Background(), "good", f.cert, true); err != nil {
		t.Fatalf("after the window access must work again: %v", err)
	}
}

func TestAuthenticateUnavailableNotCounted(t *testing.T) {
	f := newAuthFixture(t)
	f.z.err = ErrUnavailable
	for i := 0; i < 20; i++ {
		if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("attempt %d: expected ErrUnavailable, got %v", i, err)
		}
	}
	f.z.err = nil
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); err != nil {
		t.Fatalf("outages must not count as failed attempts: %v", err)
	}
}

func TestAuthenticateCache(t *testing.T) {
	f := newAuthFixture(t)
	auth := func(useCache bool) {
		t.Helper()
		if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, useCache); err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
	}
	auth(true)
	auth(true)
	if n := f.z.calls.Load(); n != 1 {
		t.Fatalf("second call within 60s must be cached, RBAC asked %d times", n)
	}
	auth(false)
	if n := f.z.calls.Load(); n != 2 {
		t.Fatalf("useCache=false must ask RBAC, asked %d times", n)
	}
	f.now = f.now.Add(61 * time.Second)
	auth(true)
	if n := f.z.calls.Load(); n != 3 {
		t.Fatalf("cache entry must expire after 60s, asked %d times", n)
	}

	// never cached beyond token expiry
	f.v.id.Expiry = f.now.Add(10 * time.Second)
	auth(false) // fresh entry with short expiry
	f.now = f.now.Add(11 * time.Second)
	f.v.err = ErrUnauthenticated // the token is expired now
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("cache must not outlive the token, got %v", err)
	}

	// denials are not cached
	f.v.err = nil
	f.z.err = ErrPermissionDenied
	_, _ = f.a.Authenticate(context.Background(), "tok2", f.cert, true)
	f.z.err = nil
	if _, err := f.a.Authenticate(context.Background(), "tok2", f.cert, true); err != nil {
		t.Fatalf("a denial must not be cached: %v", err)
	}
}

func TestAuthenticateCacheBoundToCertificate(t *testing.T) {
	f := newAuthFixture(t)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); err != nil {
		t.Fatal(err)
	}
	// same token presented with a certificate of another person
	other := authtest.NewPKI(t).ClientCert(t, "kc", "mallory").Leaf
	if _, err := f.a.Authenticate(context.Background(), "tok", other, true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("cached result must not apply to another certificate, got %v", err)
	}
}

// Verhalten: Ein abgelaufenes Geräte-Zertifikat wird auch auf einer noch
// offenen Verbindung abgelehnt (TLS prüft nur beim Handshake).
func TestAuthenticateRejectsExpiredDeviceCert(t *testing.T) {
	f := newAuthFixture(t)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); err != nil {
		t.Fatal(err)
	}
	f.now = f.cert.NotAfter.Add(time.Second)
	f.v.id.Expiry = f.now.Add(time.Hour)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expired device certificate must be rejected, got %v", err)
	}
}

type slowFailingVerifier struct{ calls atomic.Int64 }

func (s *slowFailingVerifier) Verify(context.Context, string) (TokenIdentity, error) {
	s.calls.Add(1)
	time.Sleep(20 * time.Millisecond)
	return TokenIdentity{}, ErrUnauthenticated
}

// Verhalten: Auch viele parallele Fehlversuche desselben Geräts kommen nicht
// über das Limit von 10 je Minute hinaus.
func TestAuthenticateRateLimitUnderConcurrency(t *testing.T) {
	v := &slowFailingVerifier{}
	cert := authtest.NewPKI(t).ClientCert(t, "kc", "alice").Leaf
	a := NewAuthenticator(v, &fakeAuthorizer{}, nil, nil)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = a.Authenticate(context.Background(), "bad", cert, true) }()
	}
	wg.Wait()
	if n := v.calls.Load(); n > 10 {
		t.Fatalf("at most 10 attempts may reach token verification, got %d", n)
	}
}

// Verhalten: Bei dpop: required muss cnf.jkt zum Schlüssel des
// Client-Zertifikats passen; bei optional geht ein Token ohne cnf durch.
func TestAuthenticateDPoPBinding(t *testing.T) {
	f := newAuthFixture(t)
	id, err := f.a.Authenticate(context.Background(), "tok", f.cert, true)
	if err != nil || !id.DPoPBound {
		t.Fatalf("bound token: id=%+v err=%v", id, err)
	}

	other := authtest.NewPKI(t).ClientCert(t, "kc", "alice").Leaf // same person, other key
	if _, err := f.a.Authenticate(context.Background(), "tok", other, true); !errors.Is(err, ErrNotBound) {
		t.Fatalf("token bound to another key: expected ErrNotBound, got %v", err)
	}

	f.v.id.JKT = ""
	if _, err := f.a.Authenticate(context.Background(), "tok-unbound", f.cert, true); !errors.Is(err, ErrNotBound) {
		t.Fatalf("required issuer, token without cnf: expected ErrNotBound, got %v", err)
	}

	f.v.id.DPoPOptional = true
	id, err = f.a.Authenticate(context.Background(), "tok-unbound", f.cert, true)
	if err != nil || id.DPoPBound {
		t.Fatalf("optional issuer, token without cnf: id=%+v err=%v", id, err)
	}
}

// Verhalten: Auch die Nachprüfung langer Streams (ohne Cache) prüft die
// DPoP-Bindung erneut.
func TestAuthenticateRecheckEnforcesDPoP(t *testing.T) {
	f := newAuthFixture(t)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); err != nil {
		t.Fatal(err)
	}
	f.v.id.JKT = ThumbprintP256(f.cert.PublicKey.(*ecdsa.PublicKey))[:42] + "A"
	if f.v.id.JKT == ThumbprintP256(f.cert.PublicKey.(*ecdsa.PublicKey)) {
		f.v.id.JKT = ThumbprintP256(f.cert.PublicKey.(*ecdsa.PublicKey))[:42] + "B"
	}
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, false); !errors.Is(err, ErrNotBound) {
		t.Fatalf("re-check with unbound token: expected ErrNotBound, got %v", err)
	}
}

// --- invited devices (certificate + live entry, no token) ---

// fakeEntries is an in-memory DeviceEntries. UpdateStatus behaves like the
// API server with an instant watch: a stale resourceVersion is ErrConflict,
// otherwise the version is bumped and the entry replaced. updErr, if set, is
// returned instead (after onUpdate ran), without writing. A missing entry is
// a plain error (not ErrConflict), as from the real store.
type fakeEntries struct {
	mu       sync.Mutex
	ready    error
	byDev    map[string]invite.Invitation
	lookups  int
	updates  []invite.Invitation // every UpdateStatus call, written or not
	updErr   error
	onUpdate func(f *fakeEntries) // runs before the write decision, without f.mu held
}

func (f *fakeEntries) Ready(time.Time) error { f.mu.Lock(); defer f.mu.Unlock(); return f.ready }
func (f *fakeEntries) ByDevice(id string) (invite.Invitation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	inv, ok := f.byDev[id]
	return inv, ok
}
func (f *fakeEntries) UpdateStatus(_ context.Context, inv invite.Invitation) (invite.Invitation, error) {
	f.mu.Lock()
	f.updates = append(f.updates, inv)
	hook := f.onUpdate
	f.mu.Unlock()
	if hook != nil {
		hook(f)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updErr != nil {
		return invite.Invitation{}, f.updErr
	}
	cur, ok := f.byDev[inv.DeviceID]
	if !ok { // like the real store: a missing object is not a conflict
		return invite.Invitation{}, fmt.Errorf("invite: invitation %q not found", inv.ID)
	}
	if cur.ResourceVersion != inv.ResourceVersion {
		return invite.Invitation{}, invite.ErrConflict
	}
	inv.ResourceVersion = bumpRV(cur.ResourceVersion)
	f.byDev[inv.DeviceID] = inv
	return inv, nil
}
func (f *fakeEntries) writes() []invite.Invitation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]invite.Invitation(nil), f.updates...)
}

func bumpRV(rv string) string {
	var n int
	_, _ = fmt.Sscan(rv, &n)
	return fmt.Sprint(n + 1)
}
func (f *fakeEntries) set(inv invite.Invitation) {
	f.mu.Lock()
	f.byDev[inv.DeviceID] = inv
	f.mu.Unlock()
}
func (f *fakeEntries) remove(id string) { f.mu.Lock(); delete(f.byDev, id); f.mu.Unlock() }

// recordingAuthorizer records the principals it is asked about.
type recordingAuthorizer struct {
	mu  sync.Mutex
	err error
	got []Principal
}

func (r *recordingAuthorizer) Allowed(_ context.Context, p Principal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, p)
	return r.err
}
func (r *recordingAuthorizer) calls() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.got) }

type countingVerifier struct{ calls atomic.Int64 }

func (c *countingVerifier) Verify(context.Context, string) (TokenIdentity, error) {
	c.calls.Add(1)
	return TokenIdentity{}, ErrUnauthenticated
}

type inviteFixture struct {
	a    *Authenticator
	v    *countingVerifier
	z    *recordingAuthorizer
	e    *fakeEntries
	now  time.Time
	pki  *authtest.PKI
	cert *x509.Certificate
}

func newInviteFixture(t *testing.T) *inviteFixture {
	t.Helper()
	f := &inviteFixture{v: &countingVerifier{}, z: &recordingAuthorizer{}, now: time.Now(), pki: authtest.NewPKI(t),
		e: &fakeEntries{byDev: map[string]invite.Invitation{}}}
	f.cert = f.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf
	f.e.set(invite.Invitation{ID: "inv-1", ResourceVersion: "1", Person: "anna", RedeemedAt: f.now.Add(-time.Hour), DeviceID: testDeviceID,
		CertSHA256: fingerprint(f.cert), CertNotAfter: f.cert.NotAfter})
	f.a = NewAuthenticator(f.v, f.z, f.e, func() time.Time { return f.now })
	return f
}

func (f *inviteFixture) call(useCache bool) (Identity, error) {
	return f.a.AuthenticateCall(context.Background(), Call{Cert: f.cert}, useCache)
}

func (f *inviteFixture) entry() invite.Invitation {
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	return f.e.byDev[testDeviceID]
}

// Verhalten: Ein eingeladenes Gerät mit gültigem Zertifikat und eingelöstem
// Eintrag wird ohne Token bedient; RBAC fragt nach invite:anna ohne Gruppen,
// ein Token wird nie geprüft.
func TestInviteCallAllowed(t *testing.T) {
	f := newInviteFixture(t)
	id, err := f.call(true)
	if err != nil {
		t.Fatalf("invited call: %v", err)
	}
	if id.Cert.Kind != KindInvite || id.Cert.Person != "anna" || id.Cert.DeviceID != testDeviceID {
		t.Errorf("identity: %+v", id)
	}
	if len(f.z.got) != 1 || f.z.got[0].User != "invite:anna" || len(f.z.got[0].Groups) != 0 {
		t.Errorf("RBAC asked for %+v, want invite:anna without groups", f.z.got)
	}
	if f.v.calls.Load() != 0 {
		t.Error("no token must be verified for an invited device")
	}
}

// Verhalten: Ein Einladungs-Zertifikat mit Token wird abgelehnt
// (PermissionDenied), ohne Eintrag oder RBAC anzusehen.
func TestInviteCertWithTokenRejected(t *testing.T) {
	f := newInviteFixture(t)
	_, err := f.a.AuthenticateCall(context.Background(), Call{Cert: f.cert, Token: "tok", AuthHeader: true}, true)
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	if f.z.calls() != 0 || f.v.calls.Load() != 0 {
		t.Error("neither token nor RBAC may be checked")
	}
}

// Verhalten: Schon ein leerer authorization-Header reicht für die Ablehnung.
func TestInviteCertWithEmptyAuthorizationHeaderRejected(t *testing.T) {
	f := newInviteFixture(t)
	_, err := f.a.AuthenticateCall(context.Background(), Call{Cert: f.cert, AuthHeader: true}, true)
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

// Verhalten: Fehlt der Eintrag des Geräts, wird abgelehnt (revoked).
func TestInviteEntryMissingDenied(t *testing.T) {
	f := newInviteFixture(t)
	f.e.remove(testDeviceID)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) || !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrRevoked (a PermissionDenied), got %v", err)
	}
	if f.z.calls() != 0 {
		t.Error("RBAC must not be asked without an entry")
	}
}

// Verhalten: Nennt der Eintrag ein anderes Zertifikat, wird abgelehnt (revoked).
func TestInviteFingerprintMismatchDenied(t *testing.T) {
	f := newInviteFixture(t)
	inv := f.entry()
	inv.CertSHA256 = fingerprint(f.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf)
	f.e.set(inv)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked, got %v", err)
	}
}

// Verhalten: Gehört der Eintrag einer anderen Person als das Zertifikat,
// wird abgelehnt (revoked).
func TestInvitePersonMismatchDenied(t *testing.T) {
	f := newInviteFixture(t)
	inv := f.entry()
	inv.Person = "bob"
	f.e.set(inv)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked, got %v", err)
	}
}

// Verhalten: Ein nicht eingelöster Eintrag berechtigt nicht (revoked).
func TestInviteUnredeemedEntryDenied(t *testing.T) {
	f := newInviteFixture(t)
	inv := f.entry()
	inv.RedeemedAt = time.Time{}
	f.e.set(inv)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked, got %v", err)
	}
}

// Verhalten: Ist der Store nie geladen oder zu lange getrennt, heißt die
// Antwort Unavailable, nie PermissionDenied, und zählt nicht als Fehlversuch.
func TestStaleStoreIsUnavailable(t *testing.T) {
	f := newInviteFixture(t)
	f.e.ready = invite.ErrUnavailable
	for i := 0; i < 20; i++ {
		_, err := f.call(true)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("attempt %d: expected only ErrUnavailable, got %v", i, err)
		}
	}
	f.e.ready = nil
	if _, err := f.call(true); err != nil {
		t.Fatalf("an outage must not count as failed attempts: %v", err)
	}
}

// Verhalten: Ohne Store (Einladungen aus) wird ein Einladungs-Zertifikat abgelehnt.
func TestInviteWithoutStoreDenied(t *testing.T) {
	f := newInviteFixture(t)
	a := NewAuthenticator(f.v, f.z, nil, func() time.Time { return f.now })
	if _, err := a.AuthenticateCall(context.Background(), Call{Cert: f.cert}, true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	if f.z.calls() != 0 {
		t.Error("RBAC must not be asked")
	}
}

// Verhalten: Erlaubt, dann Eintrag gelöscht: schon der nächste Aufruf wird
// abgelehnt, auch mit Cache.
func TestInviteEntryDeletedDeniedOnNextCall(t *testing.T) {
	f := newInviteFixture(t)
	if _, err := f.call(true); err != nil {
		t.Fatal(err)
	}
	f.e.remove(testDeviceID)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("a deleted entry must be refused on the very next call, got %v", err)
	}
}

// Verhalten: Der Eintrag wird bei jedem Aufruf gelesen, das RBAC-Ergebnis
// dagegen wie bei OIDC 60 s zwischengespeichert.
func TestInviteEntryLiveRBACCached(t *testing.T) {
	f := newInviteFixture(t)
	for i := 0; i < 3; i++ {
		if _, err := f.call(true); err != nil {
			t.Fatal(err)
		}
	}
	if f.e.lookups != 3 || f.z.calls() != 1 {
		t.Fatalf("want 3 entry lookups and 1 RBAC call, got %d and %d", f.e.lookups, f.z.calls())
	}
	if _, err := f.call(false); err != nil || f.z.calls() != 2 {
		t.Fatalf("useCache=false must ask RBAC again: err=%v calls=%d", err, f.z.calls())
	}
}

// Verhalten: Fehlende RBAC-Rechte heißen access_denied (nicht revoked).
func TestInviteRBACDenied(t *testing.T) {
	f := newInviteFixture(t)
	f.z.err = fmt.Errorf("%w: RBAC does not allow", ErrPermissionDenied)
	_, err := f.call(true)
	if !errors.Is(err, ErrAccessDenied) || errors.Is(err, ErrRevoked) || !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrAccessDenied, got %v", err)
	}
}

// Verhalten: Fehlversuche eines Einladungs-Geräts zählen nur für dieses
// Zertifikat: nach 10 ist es gesperrt, ein OIDC-Gerät nicht, und umgekehrt.
func TestInviteAndOIDCFailuresCountedSeparately(t *testing.T) {
	f := newInviteFixture(t)
	f.e.remove(testDeviceID)
	for i := 0; i < 10; i++ {
		if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := f.call(true); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("a deleted device hammering the API must be rate limited, got %v", err)
	}
	oidc := f.pki.ClientCert(t, "kc", "alice").Leaf
	if _, err := f.a.AuthenticateCall(context.Background(), Call{Cert: oidc, Token: "bad", AuthHeader: true}, true); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("OIDC device must not be locked out by invite failures, got %v", err)
	}

	g := newInviteFixture(t)
	oidc = g.pki.ClientCert(t, "kc", "alice").Leaf
	for i := 0; i < 11; i++ {
		_, _ = g.a.AuthenticateCall(context.Background(), Call{Cert: oidc, Token: "bad", AuthHeader: true}, true)
	}
	if _, err := g.call(true); err != nil {
		t.Fatalf("invited device must not be locked out by OIDC failures, got %v", err)
	}
}

// Verhalten: ForgetDevice verwirft das zwischengespeicherte Ergebnis des Geräts.
func TestForgetDeviceDropsCachedResult(t *testing.T) {
	f := newInviteFixture(t)
	if _, err := f.call(true); err != nil {
		t.Fatal(err)
	}
	f.a.ForgetDevice(testDeviceID)
	if _, err := f.call(true); err != nil || f.z.calls() != 2 {
		t.Fatalf("after ForgetDevice RBAC must be asked again: err=%v calls=%d", err, f.z.calls())
	}
}

// Verhalten: Der OIDC-Weg bleibt wie er war, auch mit eingeschalteten
// Einladungen: leeres Token bei OIDC-Zertifikat wird abgelehnt
// (Unauthenticated), der Eintrags-Store wird nie gefragt, ein gültiges
// Token geht durch.
func TestOIDCPathUnchanged(t *testing.T) {
	f := newAuthFixture(t)
	e := &fakeEntries{byDev: map[string]invite.Invitation{}}
	f.a = NewAuthenticator(f.v, f.z, e, func() time.Time { return f.now })
	for _, c := range []Call{{Cert: f.cert}, {Cert: f.cert, AuthHeader: true}} {
		if _, err := f.a.AuthenticateCall(context.Background(), c, true); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("OIDC certificate without token (%+v): expected ErrUnauthenticated, got %v", c, err)
		}
	}
	if _, err := f.a.AuthenticateCall(context.Background(), Call{Cert: f.cert, Token: "tok", AuthHeader: true}, true); err != nil {
		t.Fatalf("OIDC call: %v", err)
	}
	if e.lookups != 0 {
		t.Error("the entry store must never be asked for OIDC devices")
	}
}

// --- fix round 1: entry not yet visible for a just-redeemed device ---

// Verhalten: Fehlt der Eintrag, ist das Zertifikat aber ganz frisch (der
// Watch hat die Einlösung evtl. noch nicht gesehen), heißt die Antwort
// Unavailable statt revoked und zählt nicht als Fehlversuch: auch 12 solche
// Aufrufe sperren nicht; taucht der Eintrag auf, geht der Aufruf durch.
func TestInviteFreshCertWithoutEntryIsUnavailable(t *testing.T) {
	f := newInviteFixture(t)
	inv := f.entry()
	f.e.remove(testDeviceID)
	f.now = f.cert.NotBefore.Add(time.Minute) // as just signed (backdated 1 min)
	for i := 0; i < 12; i++ {
		_, err := f.call(true)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("attempt %d: expected only ErrUnavailable, got %v", i, err)
		}
	}
	f.e.set(inv)
	if _, err := f.call(true); err != nil {
		t.Fatalf("once the entry is visible the call must pass (no lockout): %v", err)
	}
}

// Verhalten: Ab 3 Minuten nach NotBefore ist ein fehlender Eintrag wieder
// revoked (und zählt).
func TestInviteOldCertWithoutEntryIsRevoked(t *testing.T) {
	f := newInviteFixture(t)
	f.e.remove(testDeviceID)
	f.now = f.cert.NotBefore.Add(freshCertWindow)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked at the end of the window, got %v", err)
	}
}

// Verhalten: Ein gefundener Eintrag, der ein ganz frisches Zertifikat weder
// als gültiges noch als ausstehendes nennt (der Watch zeigt ein gerade
// geschriebenes Verlängern evtl. noch nicht), heißt Unavailable statt revoked
// und zählt nicht: auch 12 solche Aufrufe sperren nicht; erscheint der
// Fingerabdruck, geht der Aufruf durch. Nie wird so ein Aufruf zugelassen.
// Eine andere Person bleibt auch bei frischem Zertifikat revoked.
func TestInviteFreshCertFingerprintMismatchIsUnavailable(t *testing.T) {
	f := newInviteFixture(t)
	f.now = f.cert.NotBefore.Add(time.Minute)
	inv := f.entry()
	inv.CertSHA256 = fingerprint(f.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf)
	f.e.set(inv)
	for i := 0; i < 12; i++ {
		_, err := f.call(true)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("attempt %d, fingerprint mismatch on a fresh certificate: want only ErrUnavailable, got %v", i, err)
		}
	}
	if f.z.calls() != 0 {
		t.Error("RBAC must not be asked for a certificate the entry does not name")
	}
	inv = f.entry()
	inv.PendingCertSHA256 = fingerprint(f.cert)
	f.e.set(inv)
	if _, err := f.call(true); err != nil {
		t.Fatalf("once the entry names it the call must pass (no lockout): %v", err)
	}
	inv = f.entry()
	inv.CertSHA256, inv.Person = fingerprint(f.cert), "bob"
	f.e.set(inv)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("person mismatch on a fresh certificate: expected ErrRevoked, got %v", err)
	}
}

// Verhalten: Ab 3 Minuten nach NotBefore ist ein nicht genannter
// Fingerabdruck wieder revoked und zählt (nach 10 Fehlversuchen gesperrt).
func TestInviteOldCertFingerprintMismatchIsRevoked(t *testing.T) {
	f := newInviteFixture(t)
	f.now = f.cert.NotBefore.Add(freshCertWindow)
	inv := f.entry()
	inv.CertSHA256 = fingerprint(f.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf)
	f.e.set(inv)
	for i := 0; i < 10; i++ {
		if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
			t.Fatalf("attempt %d at the end of the window: expected ErrRevoked, got %v", i, err)
		}
	}
	if _, err := f.call(true); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("revoked attempts must count, got %v", err)
	}
}

// Verhalten: Ein Eintrag ohne Fingerabdruck berechtigt nicht.
func TestInviteEntryWithEmptyFingerprintDenied(t *testing.T) {
	f := newInviteFixture(t)
	inv := f.entry()
	inv.CertSHA256 = ""
	f.e.set(inv)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked, got %v", err)
	}
}

// Verhalten: Der Fingerabdruck wird nicht normalisiert: derselbe Wert in
// Großbuchstaben passt nicht.
func TestInviteEntryWithUppercaseFingerprintDenied(t *testing.T) {
	f := newInviteFixture(t)
	inv := f.entry()
	inv.CertSHA256 = strings.ToUpper(inv.CertSHA256)
	f.e.set(inv)
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked, got %v", err)
	}
}

var testInvitationsGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

func redeemedInvitation(name, deviceID, certSHA string) *unstructured.Unstructured {
	now := time.Now()
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Invitation",
		"metadata": map[string]any{"name": name, "namespace": "kube-pulse", "resourceVersion": "1",
			"creationTimestamp": now.Add(-2 * time.Hour).UTC().Format(time.RFC3339)},
		"spec": map[string]any{"person": "anna", "codeHash": strings.Repeat("ab", 32),
			"expiresAt": now.Add(-time.Hour).UTC().Format(time.RFC3339)},
		"status": map[string]any{"redeemedAt": now.Add(-90 * time.Minute).UTC().Format(time.RFC3339),
			"deviceID": deviceID, "certSHA256": certSHA},
	}}
}

// realStoreAuthenticator runs the real invitation store over a fake cluster
// holding objs and waits until it is loaded.
func realStoreAuthenticator(t *testing.T, f *inviteFixture, objs ...runtime.Object) *Authenticator {
	t.Helper()
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{testInvitationsGVR: "InvitationList"}, objs...)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := invite.NewStore(ctx, dyn, "kube-pulse", time.Now)
	deadline := time.Now().Add(10 * time.Second)
	for st.Ready(time.Now()) != nil {
		if time.Now().After(deadline) {
			t.Fatal("store did not load")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return NewAuthenticator(f.v, f.z, st, nil)
}

// Verhalten (echter Store über Fake-Cluster): Beanspruchen zwei Einträge
// dieselbe Geräte-Kennung, wird abgelehnt; mit nur einem geht es.
func TestInviteDuplicateDeviceIDDenied(t *testing.T) {
	f := newInviteFixture(t)
	fp := fingerprint(f.cert)
	one := realStoreAuthenticator(t, f, redeemedInvitation("inv-1", testDeviceID, fp))
	if _, err := one.AuthenticateCall(context.Background(), Call{Cert: f.cert}, true); err != nil {
		t.Fatalf("single entry: %v", err)
	}
	two := realStoreAuthenticator(t, f, redeemedInvitation("inv-1", testDeviceID, fp), redeemedInvitation("inv-2", testDeviceID, fp))
	if _, err := two.AuthenticateCall(context.Background(), Call{Cert: f.cert}, true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("two entries with the same device id: expected ErrRevoked, got %v", err)
	}
}

// --- renewal in two steps (Task 8): accepting and promoting the pending certificate ---

// renewed issues a second certificate for the fixture's device (the
// renewed one) and records it as pending in the entry; it returns it.
func (f *inviteFixture) renewed(t *testing.T) *x509.Certificate {
	t.Helper()
	n := f.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf
	inv := f.entry()
	inv.PendingCertSHA256 = fingerprint(n)
	f.e.set(inv)
	return n
}

func (f *inviteFixture) callWith(c *x509.Certificate) (Identity, error) {
	return f.a.AuthenticateCall(context.Background(), Call{Cert: c}, true)
}

// Verhalten: Der erste Aufruf mit dem ausstehenden Zertifikat macht es zum
// gültigen, bevor er durchgeht: genau ein Status-Schreiben mit der gelesenen
// Version, certSHA256 = neu, pending leer, certNotAfter = Ablauf des neuen
// Zertifikats; Geräte-Kennung und Einlösezeit bleiben.
func TestRenewPendingPromotedOnFirstUse(t *testing.T) {
	f := newInviteFixture(t)
	before := f.entry()
	n := f.renewed(t)
	id, err := f.callWith(n)
	if err != nil {
		t.Fatalf("first call with the pending certificate: %v", err)
	}
	if !id.Promoted || id.Cert.DeviceID != testDeviceID {
		t.Errorf("identity must say the call promoted the pending certificate: %+v", id)
	}
	w := f.e.writes()
	if len(w) != 1 {
		t.Fatalf("want exactly one status write, got %d", len(w))
	}
	got := w[0]
	if got.CertSHA256 != fingerprint(n) || got.PendingCertSHA256 != "" || !got.CertNotAfter.Equal(n.NotAfter) {
		t.Errorf("promotion wrote %+v", got)
	}
	if got.ResourceVersion != before.ResourceVersion || got.DeviceID != before.DeviceID ||
		!got.RedeemedAt.Equal(before.RedeemedAt) || got.Person != before.Person || got.ID != before.ID {
		t.Errorf("promotion must keep id, version read, device id, person and redeemedAt: %+v", got)
	}
	if _, err := f.callWith(n); err != nil || len(f.e.writes()) != 1 {
		t.Fatalf("later calls with the now current certificate pass without writing: err=%v writes=%d", err, len(f.e.writes()))
	}
}

// Verhalten: Nach der Übernahme gilt das alte Zertifikat nicht mehr (revoked).
func TestOldCertRejectedAfterPromotion(t *testing.T) {
	f := newInviteFixture(t)
	n := f.renewed(t)
	if _, err := f.callWith(n); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("old certificate after promotion: expected ErrRevoked, got %v", err)
	}
}

// Verhalten: Solange das ausstehende Zertifikat nicht benutzt wurde, gilt das
// alte weiter (verlorene Antwort sperrt niemanden aus).
func TestOldCertStillValidBeforePromotion(t *testing.T) {
	f := newInviteFixture(t)
	f.renewed(t)
	for i := 0; i < 3; i++ {
		if id, err := f.call(true); err != nil || id.Promoted {
			t.Fatalf("call %d with the current certificate while one is pending: id=%+v err=%v", i, id, err)
		}
	}
}

// Verhalten: Ein ausstehendes Zertifikat, das nie benutzt wird, verdrängt das
// gültige nie: kein Schreiben, der Eintrag bleibt, wie er ist.
func TestPendingNeverUsedKeepsCurrent(t *testing.T) {
	f := newInviteFixture(t)
	f.renewed(t)
	want := f.entry()
	for i := 0; i < 5; i++ {
		if _, err := f.call(i%2 == 0); err != nil {
			t.Fatal(err)
		}
	}
	if w := f.e.writes(); len(w) != 0 {
		t.Fatalf("calls with the current certificate must never write, got %d writes", len(w))
	}
	if got := f.entry(); got != want {
		t.Errorf("entry changed: %+v -> %+v", want, got)
	}
}

// Verhalten: Konflikt beim Übernehmen: Der Eintrag wird einmal neu gelesen.
// Hat eine andere Replika dasselbe ausstehende Zertifikat übernommen, geht
// der Aufruf durch; hat sie ein anderes eingetragen, heißt es revoked; zeigt
// der Store noch den alten Stand, heißt es Unavailable (ungezählt), nie
// erlaubt.
func TestPromotionConflictReReads(t *testing.T) {
	type result struct {
		allowed bool
		err     error
	}
	run := func(t *testing.T, meanwhile func(f *inviteFixture, n *x509.Certificate)) result {
		f := newInviteFixture(t)
		n := f.renewed(t)
		f.e.onUpdate = func(e *fakeEntries) {
			e.mu.Lock()
			e.updErr = invite.ErrConflict
			e.onUpdate = nil
			e.mu.Unlock()
			meanwhile(f, n)
		}
		_, err := f.callWith(n)
		return result{allowed: err == nil, err: err}
	}
	t.Run("same pending promoted elsewhere", func(t *testing.T) {
		r := run(t, func(f *inviteFixture, n *x509.Certificate) {
			inv := f.entry()
			inv.CertSHA256, inv.PendingCertSHA256, inv.ResourceVersion = fingerprint(n), "", "2"
			f.e.set(inv)
		})
		if !r.allowed {
			t.Fatalf("promoted by another replica: want allowed, got %v", r.err)
		}
	})
	t.Run("other certificate promoted elsewhere", func(t *testing.T) {
		r := run(t, func(f *inviteFixture, _ *x509.Certificate) {
			inv := f.entry()
			inv.CertSHA256 = fingerprint(f.pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf)
			inv.PendingCertSHA256, inv.ResourceVersion = "", "2"
			f.e.set(inv)
		})
		if !errors.Is(r.err, ErrRevoked) {
			t.Fatalf("another certificate promoted: want ErrRevoked, got %v", r.err)
		}
	})
	t.Run("store not caught up", func(t *testing.T) {
		r := run(t, func(*inviteFixture, *x509.Certificate) {})
		if !errors.Is(r.err, ErrUnavailable) || errors.Is(r.err, ErrPermissionDenied) {
			t.Fatalf("store still shows the old version: want only ErrUnavailable, got %v", r.err)
		}
	})
	t.Run("entry deleted meanwhile", func(t *testing.T) {
		r := run(t, func(f *inviteFixture, _ *x509.Certificate) { f.e.remove(testDeviceID) })
		if !errors.Is(r.err, ErrRevoked) {
			t.Fatalf("entry gone after the conflict: want ErrRevoked, got %v", r.err)
		}
	})
}

// Verhalten: Schlägt das Schreiben aus einem anderen Grund fehl, wird der
// Aufruf nicht zugelassen (Unavailable, ungezählt); das alte Zertifikat gilt
// weiter, ein späterer Versuch übernimmt.
func TestPromotionWriteFailureIsUnavailable(t *testing.T) {
	f := newInviteFixture(t)
	n := f.renewed(t)
	f.e.updErr = errors.New("connection refused")
	for i := 0; i < 12; i++ {
		_, err := f.callWith(n)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("attempt %d: want only ErrUnavailable, got %v", i, err)
		}
	}
	if _, err := f.call(true); err != nil {
		t.Fatalf("old certificate must keep working while promotion fails: %v", err)
	}
	f.e.mu.Lock()
	f.e.updErr = nil
	f.e.mu.Unlock()
	if _, err := f.callWith(n); err != nil {
		t.Fatalf("an outage must not count as failed attempts; later promotion: %v", err)
	}
}

// Verhalten: Für ein Zertifikat, das weder dem gültigen noch dem ausstehenden
// Fingerabdruck entspricht, wird nie geschrieben; frisch heißt es
// Unavailable, danach revoked, zugelassen wird es nie.
func TestNoPromotionForUnknownCert(t *testing.T) {
	f := newInviteFixture(t)
	f.renewed(t)
	stranger := f.pki.FreshClientCertWithURIs(t, f.now.Add(-time.Minute), authtest.InviteURIs("anna", testDeviceID)...).Leaf
	if _, err := f.callWith(stranger); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("fresh certificate matching neither field: want ErrUnavailable (not yet visible), got %v", err)
	}
	f.now = stranger.NotBefore.Add(freshCertWindow)
	if _, err := f.callWith(stranger); !errors.Is(err, ErrRevoked) {
		t.Fatalf("older certificate matching neither field: want ErrRevoked, got %v", err)
	}
	if w := f.e.writes(); len(w) != 0 {
		t.Fatalf("no status write for an unknown certificate, got %d", len(w))
	}
}

// Verhalten: Ist das gültige Zertifikat schon abgelaufen, wird das
// ausstehende trotzdem übernommen (es zählt dessen eigene Gültigkeit).
func TestPromotionAfterCurrentExpired(t *testing.T) {
	f := newInviteFixture(t)
	n := f.pki.ClientCertWithURIsValidity(t, f.now.Add(-time.Minute), f.cert.NotAfter.Add(30*24*time.Hour),
		authtest.InviteURIs("anna", testDeviceID)...).Leaf
	inv := f.entry()
	inv.PendingCertSHA256 = fingerprint(n)
	f.e.set(inv)
	f.now = f.cert.NotAfter.Add(time.Minute)
	if !f.now.Before(n.NotAfter) {
		t.Fatal("test setup: the pending certificate must still be valid")
	}
	if _, err := f.call(true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expired current certificate must be refused, got %v", err)
	}
	if _, err := f.callWith(n); err != nil {
		t.Fatalf("pending certificate after the current one expired: %v", err)
	}
	if got := f.entry(); got.CertSHA256 != fingerprint(n) || got.PendingCertSHA256 != "" {
		t.Errorf("not promoted: %+v", got)
	}
}

// Verhalten: Fehlen der Person die Rechte, wird das ausstehende Zertifikat
// nicht übernommen (access_denied, kein Schreiben).
func TestPromotionNeedsRBAC(t *testing.T) {
	f := newInviteFixture(t)
	n := f.renewed(t)
	f.z.err = fmt.Errorf("%w: RBAC does not allow", ErrPermissionDenied)
	if _, err := f.callWith(n); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("want ErrAccessDenied, got %v", err)
	}
	if w := f.e.writes(); len(w) != 0 {
		t.Fatalf("no promotion without RBAC, got %d writes", len(w))
	}
}

// Verhalten: Jede Übernahme meldet sich genau einmal beim Audit-Empfänger:
// Person, Geräte-Kennung und Ergebnis, erfolgreich wie gescheitert.
func TestPromotionReportsAuditEvent(t *testing.T) {
	f := newInviteFixture(t)
	var mu sync.Mutex
	var got []PromotionEvent
	f.a.OnPromotion(func(ev PromotionEvent) { mu.Lock(); got = append(got, ev); mu.Unlock() })
	n := f.renewed(t)
	f.e.updErr = errors.New("boom")
	_, _ = f.callWith(n)
	f.e.mu.Lock()
	f.e.updErr = nil
	f.e.mu.Unlock()
	if _, err := f.callWith(n); err != nil {
		t.Fatal(err)
	}
	_, _ = f.callWith(n) // already current: no promotion, no event
	_, _ = f.call(true)  // old certificate: refused, no promotion, no event
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("want 2 promotion events (failed, done), got %+v", got)
	}
	if got[0].Err == nil || !errors.Is(got[0].Err, ErrUnavailable) || got[1].Err != nil {
		t.Errorf("outcomes: %+v", got)
	}
	for _, ev := range got {
		if ev.Person != "anna" || ev.DeviceID != testDeviceID {
			t.Errorf("event names %q/%q", ev.Person, ev.DeviceID)
		}
	}
}

// --- fix round 1: existing behavior, pinned ---

// Verhalten: N gleichzeitige erste Aufrufe mit demselben ausstehenden
// Zertifikat auf einer Replika: genau ein Übernahme-Schreiben gelingt, kein
// Aufruf heißt revoked, jeder ist zugelassen oder Unavailable.
func TestParallelFirstUsesPromoteOnce(t *testing.T) {
	f := newInviteFixture(t)
	n := f.renewed(t)
	// At most maxFailures: the failure limiter counts attempts in flight per
	// certificate (reserved up front), so more parallel calls would get
	// ErrRateLimited regardless of promotion.
	const calls = maxFailures
	var wg sync.WaitGroup
	errs := make([]error, calls)
	start := make(chan struct{})
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = f.callWith(n)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil && (!errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied)) {
			t.Errorf("call %d: want allowed or Unavailable, got %v", i, err)
		}
	}
	// Every attempt wrote against version 1; the fake bumps once per
	// successful write, so version 2 means exactly one promotion succeeded.
	if got := f.entry(); got.CertSHA256 != fingerprint(n) || got.PendingCertSHA256 != "" || got.ResourceVersion != "2" {
		t.Fatalf("exactly one promotion must have been written: %+v (%d attempts)", got, len(f.e.writes()))
	}
}

// Verhalten: Ist der Eintrag beim Übernahme-Schreiben weg (NotFound, kein
// Konflikt), wird der Aufruf nicht zugelassen (Unavailable).
func TestPromotionWriteNotFoundIsUnavailable(t *testing.T) {
	f := newInviteFixture(t)
	n := f.renewed(t)
	f.e.onUpdate = func(e *fakeEntries) { e.onUpdate = nil; e.remove(testDeviceID) }
	_, err := f.callWith(n)
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("entry deleted during promotion: want only ErrUnavailable, got %v", err)
	}
}

// Verhalten: Konflikt, weil ein fremdes Schreiben die Version erhöht hat, das
// vorgezeigte Zertifikat aber noch ausstehend ist: Unavailable, ungezählt
// (auch 12-mal keine Sperre); ohne Konflikt wird danach übernommen.
func TestPromotionConflictUnrelatedWriteIsUnavailable(t *testing.T) {
	f := newInviteFixture(t)
	n := f.renewed(t)
	f.e.onUpdate = func(e *fakeEntries) {
		e.mu.Lock()
		defer e.mu.Unlock()
		inv := e.byDev[testDeviceID]
		inv.ResourceVersion = bumpRV(inv.ResourceVersion) // e.g. the CLI touched the object
		e.byDev[testDeviceID] = inv
		e.updErr = invite.ErrConflict
	}
	for i := 0; i < 12; i++ {
		_, err := f.callWith(n)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("attempt %d: want only ErrUnavailable, got %v", i, err)
		}
	}
	f.e.mu.Lock()
	f.e.onUpdate, f.e.updErr = nil, nil
	f.e.mu.Unlock()
	if _, err := f.callWith(n); err != nil {
		t.Fatalf("uncounted: the next promotion must go through, got %v", err)
	}
}
