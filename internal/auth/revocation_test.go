package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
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

// Verhalten: Ist der Sperr-Store nie geladen (CRD fehlt nach helm upgrade,
// Role fehlt), sperrt das niemanden aus: OIDC- und Einladungs-Geräte gehen
// durch (keine Sperren bekannt). Echter Store über einen Cluster ohne CRD.
func TestRevocationsNeverSyncedDoesNotBlock(t *testing.T) {
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{invite.RevocationsGVR: "RevocationList"})
	dyn.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(invite.RevocationsGVR.GroupResource(), "")
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := invite.NewRevocations(ctx, dyn, "kube-pulse", time.Now)
	if err := st.Ready(time.Now().Add(time.Hour)); !errors.Is(err, invite.ErrNotLoaded) {
		t.Fatalf("store must report never loaded, got %v", err)
	}

	f := newAuthFixture(t)
	f.a.UseRevocations(st)
	if _, err := f.a.Authenticate(context.Background(), "tok", f.cert, false); err != nil {
		t.Fatalf("OIDC device must not be blocked by an unloaded revocation store: %v", err)
	}
	fi := newInviteFixture(t)
	fi.a.UseRevocations(st)
	if _, err := fi.call(false); err != nil {
		t.Fatalf("invited device must not be blocked by an unloaded revocation store: %v", err)
	}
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
