package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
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

func (f *fakeAuthorizer) Allowed(context.Context, TokenIdentity) error { f.calls.Add(1); return f.err }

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
	f.a = NewAuthenticator(f.v, f.z, func() time.Time { return f.now })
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
	a := NewAuthenticator(v, &fakeAuthorizer{}, nil)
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
