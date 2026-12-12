package enroll

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

// realFixture wires the service to the real verifier and the test provider.
type realFixture struct {
	*svcFixture
	p *authtest.Provider
}

func newRealSvc(t *testing.T) *realFixture {
	t.Helper()
	f := newSvc(t)
	p := authtest.NewProvider(t)
	f.svc.verifier = auth.NewVerifier(context.Background(),
		[]auth.IssuerConfig{{Name: "kc", URL: p.URL(), Audience: "kube-pulse"}}, p.Client())
	f.svc.now = time.Now
	f.svc.signer.now = time.Now
	return &realFixture{svcFixture: f, p: p}
}

// access mints an access token of alice without auth_time, bound to the device key.
func (f *realFixture) access(t *testing.T, jti string) string {
	return f.p.Token(t, map[string]any{"sub": "alice", "aud": "kube-pulse", "jti": jti,
		"cnf": map[string]any{"jkt": auth.ThumbprintP256(&f.key.PublicKey)}})
}

func (f *realFixture) idToken(t *testing.T, atHash any, withHash bool) string {
	c := map[string]any{"sub": "alice", "aud": "kube-pulse", "auth_time": time.Now().Add(-time.Minute).Unix()}
	if withHash {
		c["at_hash"] = atHash
	}
	return f.p.Token(t, c)
}

func (f *realFixture) enrollWith(t *testing.T, access, idToken string) error {
	t.Helper()
	_, err := f.svc.EnrollDevice(callCtx(access, "192.0.2.1"),
		&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: idToken})
	return err
}

// independent at_hash computation (ES256 => SHA-256, left half, base64url)
func atHashES256(accessToken string) string {
	sum := sha256.Sum256([]byte(accessToken))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

func wantFreshLoginRequired(t *testing.T, err error) {
	t.Helper()
	if status.Code(err) != codes.Unauthenticated || !strings.Contains(status.Convert(err).Message(), "fresh login required") {
		t.Fatalf("expected 'fresh login required', got %v", err)
	}
}

// Verhalten (Ende zu Ende, echter Verifier): Ein ID-Token, dessen at_hash aus
// genau diesem Access-Token berechnet ist, belegt den frischen Login; mit
// einem anderen Access-Token derselben Person wird es abgewiesen.
func TestEnrollAtHashEndToEnd(t *testing.T) {
	f := newRealSvc(t)
	at1, at2 := f.access(t, "one"), f.access(t, "two")
	id := f.idToken(t, atHashES256(at1), true)
	if err := f.enrollWith(t, at1, id); err != nil {
		t.Fatalf("ID token of this very access token must satisfy the fresh login: %v", err)
	}
	wantFreshLoginRequired(t, f.enrollWith(t, at2, id))
	if !strings.Contains(f.logs.String(), "id token not bound to access token (at_hash)") {
		t.Errorf("audit must name the at_hash reason, got %q", f.logs.String())
	}
}

// Verhalten: Ein vorhandener, aber unbrauchbarer at_hash (null, Zahl, leer)
// zählt nicht als fehlend: der Login gilt als nicht belegt. Fehlt der Claim,
// bleibt alles wie bisher.
func TestEnrollMalformedAtHashRefused(t *testing.T) {
	f := newRealSvc(t)
	at := f.access(t, "one")
	for name, v := range map[string]any{"null": nil, "number": 123, "empty": "", "object": map[string]any{"a": 1}} {
		t.Run(name, func(t *testing.T) {
			wantFreshLoginRequired(t, f.enrollWith(t, at, f.idToken(t, v, true)))
		})
	}
	if err := f.enrollWith(t, at, f.idToken(t, nil, false)); err != nil {
		t.Fatalf("absent at_hash must stay accepted: %v", err)
	}
}
