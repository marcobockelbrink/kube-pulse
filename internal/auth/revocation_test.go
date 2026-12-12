package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

// fakeRevocations answers Revoked from a set of normalised serials.
type fakeRevocations struct {
	mu      sync.Mutex
	serials map[string]bool
	ready   error
}

func (f *fakeRevocations) Revoked(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.serials[s]
}
func (f *fakeRevocations) Ready(time.Time) error { f.mu.Lock(); defer f.mu.Unlock(); return f.ready }
func (f *fakeRevocations) revoke(s string) {
	f.mu.Lock()
	if f.serials == nil {
		f.serials = map[string]bool{}
	}
	f.serials[s] = true
	f.mu.Unlock()
}

// Verhalten: Ein OIDC-Gerät mit gesperrter Seriennummer wird abgelehnt
// (PermissionDenied „revoked“), bevor das Token geprüft wird; der
// Audit-Grund nennt die Sperre, und die Ablehnung zählt wie andere.
func TestRevokedSerialDenied(t *testing.T) {
	f := newAuthFixture(t)
	rev := &fakeRevocations{}
	rev.revoke(f.cert.SerialNumber.Text(16))
	f.a.UseRevocations(rev)
	f.v.err = ErrUnavailable // would win if the token were verified first
	for i := 0; i < maxFailures; i++ {
		_, err := f.a.Authenticate(context.Background(), "tok", f.cert, true)
		if !errors.Is(err, ErrRevoked) || !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("attempt %d: expected ErrRevoked, got %v", i, err)
		}
		if !strings.Contains(err.Error(), "certificate serial revoked") {
			t.Fatalf("audit reason %q must name the revocation", err)
		}
	}
	if f.z.calls.Load() != 0 {
		t.Error("RBAC must not be asked for a revoked certificate")
	}
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("revoked attempts must count like other denials, got %v", err)
	}
}

// Verhalten: Auch ein gerade erfolgreicher, zwischengespeicherter Aufruf
// schützt nicht: die Sperre wird vor dem Cache geprüft.
func TestRevokedSerialDeniedDespiteCache(t *testing.T) {
	f := newAuthFixture(t)
	rev := &fakeRevocations{}
	f.a.UseRevocations(rev)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); err != nil {
		t.Fatal(err)
	}
	rev.revoke(f.cert.SerialNumber.Text(16))
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("cached identity must not survive a revocation, got %v", err)
	}
}

// Verhalten: Die Sperre gilt auch für Einladungs-Zertifikate (vor Eintrag
// und RBAC).
func TestRevokedInviteCertDenied(t *testing.T) {
	f := newInviteFixture(t)
	rev := &fakeRevocations{}
	f.a.UseRevocations(rev)
	if _, err := f.call(true); err != nil {
		t.Fatal(err)
	}
	rev.revoke(f.cert.SerialNumber.Text(16))
	calls := f.z.calls()
	if _, err := f.call(true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expected ErrRevoked, got %v", err)
	}
	if f.z.calls() != calls {
		t.Error("RBAC must not be asked for a revoked certificate")
	}
}

// revocationStore runs the real revocation store over a fake cluster whose
// list answers with answer (nil: block until the test ends). The counter
// is the number of list attempts begun; attempt n+1 beginning proves that
// attempt n completed.
func revocationStore(t *testing.T, answer error) (invite.Revocations, *atomic.Int32) {
	t.Helper()
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{invite.RevocationsGVR: "RevocationList"})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var lists atomic.Int32
	dyn.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		lists.Add(1)
		if answer == nil {
			<-release
			return true, nil, errors.New("test ended")
		}
		return true, nil, answer
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return invite.NewRevocations(ctx, dyn, "kube-pulse", time.Now), &lists
}

// waitAttempts waits (past the reflector's retry backoff) until at least
// n list attempts have begun.
func waitAttempts(t *testing.T, lists *atomic.Int32, n int32) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for lists.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("only %d list attempts", lists.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitReady(t *testing.T, st invite.Revocations, want error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(st.Ready(time.Now()), want) {
		if time.Now().After(deadline) {
			t.Fatalf("store never reported %v, last %v", want, st.Ready(time.Now()))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Verhalten: Fehlt die Revocation-CRD nachweislich (Listen liefert NotFound,
// etwa nach helm upgrade), sperrt das niemanden aus: OIDC- und
// Einladungs-Geräte gehen durch (keine Sperren bekannt).
func TestRevocationsAbsentCRDDoesNotBlock(t *testing.T) {
	st, _ := revocationStore(t, apierrors.NewNotFound(invite.RevocationsGVR.GroupResource(), ""))
	waitReady(t, st, invite.ErrAbsent)

	f := newAuthFixture(t)
	f.a.UseRevocations(st)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, false); err != nil {
		t.Fatalf("OIDC device must not be blocked when the CRD is absent: %v", err)
	}
	fi := newInviteFixture(t)
	fi.a.UseRevocations(st)
	if _, err := fi.call(false); err != nil {
		t.Fatalf("invited device must not be blocked when the CRD is absent: %v", err)
	}
}

// wantUnavailableUncounted checks that every call is Unavailable and that
// none counts as a failed attempt.
func wantUnavailableUncounted(t *testing.T, st invite.Revocations) {
	t.Helper()
	f := newAuthFixture(t)
	f.a.UseRevocations(st)
	for i := 0; i < maxFailures+2; i++ {
		if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("OIDC attempt %d: expected ErrUnavailable, got %v", i, err)
		}
	}
	fi := newInviteFixture(t)
	fi.a.UseRevocations(st)
	if _, err := fi.call(true); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("invite: expected ErrUnavailable, got %v", err)
	}
}

// Verhalten: Darf der Agent Revocations nicht lesen (Forbidden: Role fehlt),
// ist das kein Beleg für „keine Sperren“: jeder Aufruf ist Unavailable und
// zählt nicht als Fehlversuch.
func TestRevocationsForbiddenIsUnavailable(t *testing.T) {
	st, lists := revocationStore(t, apierrors.NewForbidden(invite.RevocationsGVR.GroupResource(), "", errors.New("no role")))
	waitAttempts(t, lists, 3) // two Forbidden answers completed
	wantUnavailableUncounted(t, st)
}

// Verhalten: Solange das erste Listen läuft (noch keine Antwort), ist jeder
// Aufruf Unavailable.
func TestRevocationsFirstListBlockedIsUnavailable(t *testing.T) {
	st, lists := revocationStore(t, nil)
	waitAttempts(t, lists, 1) // in flight
	wantUnavailableUncounted(t, st)
}

// Verhalten: War der Sperr-Store geladen und ist jetzt länger als 5 Minuten
// getrennt, ist jeder Aufruf Unavailable (fail closed), nie Zugriff und nie
// PermissionDenied; das zählt nicht als Fehlversuch.
func TestRevocationsStaleAfterSyncIsUnavailable(t *testing.T) {
	stale := &fakeRevocations{ready: invite.ErrUnavailable}
	f := newAuthFixture(t)
	f.a.UseRevocations(stale)
	for i := 0; i < maxFailures+2; i++ {
		if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("OIDC attempt %d: expected ErrUnavailable, got %v", i, err)
		}
	}
	fi := newInviteFixture(t)
	fi.a.UseRevocations(stale)
	if _, err := fi.call(true); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("invite: expected ErrUnavailable, got %v", err)
	}
	stale.mu.Lock()
	stale.ready = nil
	stale.mu.Unlock()
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, true); err != nil {
		t.Fatalf("outage attempts must not count: %v", err)
	}
}
