package enroll

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
)

type fakeVerifier struct {
	id      auth.TokenIdentity
	err     error
	issuers map[string]auth.IssuerConfig
	// other tokens (e.g. ID tokens) by their raw value; unknown ones other
	// than "tok" are invalid.
	byToken map[string]auth.TokenIdentity
}

func (f *fakeVerifier) Verify(_ context.Context, tok string) (auth.TokenIdentity, error) {
	if tok == "" {
		return auth.TokenIdentity{}, auth.ErrUnauthenticated
	}
	if id, ok := f.byToken[tok]; ok {
		return id, nil
	}
	if tok != "tok" && f.byToken != nil {
		return auth.TokenIdentity{}, auth.ErrUnauthenticated
	}
	return f.id, f.err
}
func (f *fakeVerifier) Issuer(n string) (auth.IssuerConfig, bool) {
	c, ok := f.issuers[n]
	return c, ok
}

type fakeAuthz struct {
	mu  sync.Mutex
	err error
	got []auth.Principal // principals asked about
}

func (f *fakeAuthz) Allowed(_ context.Context, id auth.Principal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, id)
	return f.err
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type svcFixture struct {
	key  *ecdsa.PrivateKey // device key in the CSR; the token is bound to it
	svc  *Service
	v    *fakeVerifier
	z    *fakeAuthz
	now  time.Time
	logs *syncBuf
}

func newSvc(t *testing.T) *svcFixture {
	t.Helper()
	signer, _, now := newTestSigner(t)
	f := &svcFixture{now: now, logs: &syncBuf{}, z: &fakeAuthz{}, key: p256(t)}
	f.v = &fakeVerifier{
		id: auth.TokenIdentity{Issuer: "kc", Subject: "alice", AuthTime: now.Add(-time.Minute), Expiry: now.Add(time.Hour),
			JKT: auth.ThumbprintP256(&f.key.PublicKey)},
		issuers: map[string]auth.IssuerConfig{"kc": {Name: "kc"}},
	}
	signer.now = func() time.Time { return f.now }
	f.svc = NewService(f.v, f.z, signer, slog.New(slog.NewTextHandler(f.logs, nil)), func() time.Time { return f.now }, 30)
	return f
}

func callCtx(token, ip string) context.Context {
	ctx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}})
	if token != "" {
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+token))
	}
	return ctx
}

func (f *svcFixture) enroll(t *testing.T, token, ip string) (*kubepulsev1.EnrollDeviceResponse, error) {
	t.Helper()
	return f.svc.EnrollDevice(callCtx(token, ip), &kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil)})
}

func TestEnrollIssuesCertificate(t *testing.T) {
	f := newSvc(t)
	resp, err := f.enroll(t, "tok", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, resp.CertificateChainDer)
	if leaf.URIs[0].String() != "kubepulse://kc/alice" || !resp.NotAfter.AsTime().Equal(leaf.NotAfter) {
		t.Errorf("unexpected cert/notAfter: %v %v", leaf.URIs, resp.NotAfter.AsTime())
	}
}

func TestEnrollRejectsStaleLogin(t *testing.T) {
	f := newSvc(t)
	for name, at := range map[string]time.Time{"old": f.now.Add(-10 * time.Minute), "missing": {}} {
		t.Run(name, func(t *testing.T) {
			f.v.id.AuthTime = at
			_, err := f.enroll(t, "tok", "192.0.2.1")
			if status.Code(err) != codes.Unauthenticated || !strings.Contains(status.Convert(err).Message(), "fresh login required") {
				t.Fatalf("expected Unauthenticated 'fresh login required', got %v", err)
			}
		})
	}
}

func TestEnrollACR(t *testing.T) {
	f := newSvc(t)
	f.v.issuers["kc"] = auth.IssuerConfig{Name: "kc", EnrollACR: []string{"mfa"}}
	if _, err := f.enroll(t, "tok", "192.0.2.1"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing acr: expected PermissionDenied, got %v", err)
	}
	f.v.id.ACR = "mfa"
	if _, err := f.enroll(t, "tok", "192.0.2.1"); err != nil {
		t.Fatalf("matching acr: %v", err)
	}
}

func TestEnrollNoTokenOrBadToken(t *testing.T) {
	f := newSvc(t)
	if _, err := f.enroll(t, "", "192.0.2.1"); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no token: %v", err)
	}
	f.v.err = auth.ErrUnauthenticated
	if _, err := f.enroll(t, "bad", "192.0.2.1"); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bad token: %v", err)
	}
}

func TestEnrollRBACDenied(t *testing.T) {
	f := newSvc(t)
	f.z.err = auth.ErrPermissionDenied
	if _, err := f.enroll(t, "tok", "192.0.2.1"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied, got %v", err)
	}
}

func TestEnrollPerPersonLimit(t *testing.T) {
	f := newSvc(t)
	for i := 0; i < 10; i++ {
		if _, err := f.enroll(t, "tok", "192.0.2."+string(rune('1'+i%5))); err != nil {
			t.Fatalf("enrollment %d: %v", i+1, err)
		}
	}
	if _, err := f.enroll(t, "tok", "198.51.100.7"); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("11th enrollment in an hour: expected ResourceExhausted, got %v", err)
	}
	f.now = f.now.Add(61 * time.Minute)
	f.v.id.AuthTime = f.now
	if _, err := f.enroll(t, "tok", "198.51.100.7"); err != nil {
		t.Fatalf("after an hour: %v", err)
	}
}

func TestEnrollPerIPLimit(t *testing.T) {
	f := newSvc(t)
	f.z.err = auth.ErrPermissionDenied // cheap failing calls
	var err error
	for i := 0; i < 31; i++ {
		_, err = f.enroll(t, "tok", "203.0.113.9")
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("31st call from one IP within a minute: expected ResourceExhausted, got %v", err)
	}
	f.z.err = nil
	if _, err := f.enroll(t, "tok", "203.0.113.10"); err != nil {
		t.Fatalf("other IP must not be limited: %v", err)
	}
}

func TestEnrollInvalidCSR(t *testing.T) {
	f := newSvc(t)
	_, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"), &kubepulsev1.EnrollDeviceRequest{CsrDer: []byte("junk")})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
}

func TestEnrollUnavailable(t *testing.T) {
	f := newSvc(t)
	f.z.err = auth.ErrUnavailable
	if _, err := f.enroll(t, "tok", "192.0.2.1"); status.Code(err) != codes.Unavailable {
		t.Fatalf("RBAC down: %v", err)
	}
	f.z.err, f.v.err = nil, auth.ErrUnavailable
	if _, err := f.enroll(t, "tok", "192.0.2.1"); status.Code(err) != codes.Unavailable {
		t.Fatalf("IdP down: %v", err)
	}
}

func TestEnrollAuditNoSecrets(t *testing.T) {
	f := newSvc(t)
	if _, err := f.enroll(t, "very-secret-token", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	f.z.err = auth.ErrPermissionDenied
	_, _ = f.enroll(t, "very-secret-token", "192.0.2.1")
	logs := f.logs.String()
	for _, want := range []string{"audit=true", "sub=alice", "issuer=kc", "serial=", "result=OK", "result=PermissionDenied", "peer=192.0.2.1"} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit log misses %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "very-secret-token") || strings.Contains(logs, "PRIVATE KEY") {
		t.Error("audit log must not contain token or keys")
	}
}

// Verhalten: Auch wenn ein Angreifer die Tabelle des IP-Limits füllt, kommen
// neue Clients weiter durch (Platz wird geräumt statt neue abzulehnen).
func TestEnrollIPLimiterFullStillServesNewClients(t *testing.T) {
	f := newSvc(t)
	f.svc.maxTracked = 50
	f.z.err = auth.ErrPermissionDenied // cheap failing calls
	for i := 0; i < 50; i++ {
		_, _ = f.enroll(t, "tok", fmt.Sprintf("10.0.%d.%d", i/250, i%250))
	}
	f.z.err = nil
	if _, err := f.enroll(t, "tok", "192.0.2.200"); err != nil {
		t.Fatalf("new client must be served when the limiter table is full, got %v", err)
	}
}

// Verhalten: IPv6-Adressen zählen fürs Anmelde-Limit je /48 (ein Angreifer
// bekommt meist mindestens ein /48), IPv4 je Adresse.
func TestEnrollLimitKeyIPv6Per48(t *testing.T) {
	if enrollLimitKey("2001:db8:1:2::1") != enrollLimitKey("2001:db8:1:ffff::1") {
		t.Error("same /48 must share the limit")
	}
	if enrollLimitKey("2001:db8:1::1") == enrollLimitKey("2001:db8:2::1") {
		t.Error("different /48 must have separate limits")
	}
	if enrollLimitKey("192.0.2.1") == enrollLimitKey("192.0.2.2") {
		t.Error("IPv4 per address")
	}
}

// Verhalten: Bei dpop: required (Standard) braucht die Registrierung ein Token,
// dessen cnf.jkt zum Schlüssel der CSR passt; bei optional geht ein Token ohne
// cnf durch, ein unpassendes cnf aber nicht. Das Audit vermerkt dpop.
func TestEnrollDPoPBinding(t *testing.T) {
	notBound := func(t *testing.T, err error) {
		t.Helper()
		if status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "token not bound to device key" {
			t.Fatalf("expected PermissionDenied 'token not bound to device key', got %v", err)
		}
	}
	t.Run("required bound", func(t *testing.T) {
		f := newSvc(t)
		if _, err := f.enroll(t, "tok", "192.0.2.1"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.logs.String(), "dpop=bound") {
			t.Errorf("audit misses dpop=bound:\n%s", f.logs)
		}
	})
	t.Run("required without cnf", func(t *testing.T) {
		f := newSvc(t)
		f.v.id.JKT = ""
		_, err := f.enroll(t, "tok", "192.0.2.1")
		notBound(t, err)
		if !strings.Contains(f.logs.String(), "dpop=unbound") {
			t.Errorf("audit misses dpop=unbound:\n%s", f.logs)
		}
	})
	t.Run("required other key", func(t *testing.T) {
		f := newSvc(t)
		f.v.id.JKT = auth.ThumbprintP256(&p256(t).PublicKey)
		_, err := f.enroll(t, "tok", "192.0.2.1")
		notBound(t, err)
	})
	t.Run("optional without cnf", func(t *testing.T) {
		f := newSvc(t)
		f.v.id.JKT, f.v.id.DPoPOptional = "", true
		if _, err := f.enroll(t, "tok", "192.0.2.1"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.logs.String(), "dpop=unbound") {
			t.Errorf("audit misses dpop=unbound:\n%s", f.logs)
		}
	})
	t.Run("optional wrong cnf", func(t *testing.T) {
		f := newSvc(t)
		f.v.id.JKT, f.v.id.DPoPOptional = auth.ThumbprintP256(&p256(t).PublicKey), true
		_, err := f.enroll(t, "tok", "192.0.2.1")
		notBound(t, err)
	})
}

// Verhalten: Wird eine Registrierung abgelehnt, bevor die DPoP-Prüfung lief,
// vermerkt das Audit dpop=unchecked statt bound/unbound.
func TestEnrollAuditDPoPUnchecked(t *testing.T) {
	f := newSvc(t)
	f.v.err = auth.ErrUnauthenticated
	if _, err := f.enroll(t, "bad", "192.0.2.1"); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bad token: %v", err)
	}
	if logs := f.logs.String(); !strings.Contains(logs, "dpop=unchecked") || strings.Contains(logs, "dpop=unbound") {
		t.Errorf("rejected before the binding check must log dpop=unchecked:\n%s", logs)
	}
}

// Verhalten: Zitadel (RFC 9068) schreibt kein auth_time ins Access-Token.
// Dann gilt die Anmeldezeit aus dem mitgeschickten ID-Token derselben Person
// beim selben Issuer; fehlt es, passt es nicht oder ist es zu alt, bleibt die
// Anmeldung abgelehnt.
func TestEnrollFreshLoginFromIDToken(t *testing.T) {
	f := newSvc(t)
	f.v.id.AuthTime = time.Time{} // access token without auth_time
	fresh := auth.TokenIdentity{Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-time.Minute)}
	f.v.byToken = map[string]auth.TokenIdentity{
		"id-fresh":        fresh,
		"id-old":          {Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-10 * time.Minute)},
		"id-other-person": {Issuer: "kc", Subject: "mallory", AuthTime: f.now.Add(-time.Minute)},
		"id-other-issuer": {Issuer: "kc2", Subject: "alice", AuthTime: f.now.Add(-time.Minute)},
		"id-no-auth-time": {Issuer: "kc", Subject: "alice"},
	}
	enroll := func(idToken string) error {
		_, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"),
			&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: idToken})
		return err
	}

	if err := enroll("id-fresh"); err != nil {
		t.Fatalf("fresh ID token of the same person must allow enrollment: %v", err)
	}
	for _, idToken := range []string{"", "id-old", "id-other-person", "id-other-issuer", "id-no-auth-time", "id-invalid"} {
		t.Run("rejects "+idToken, func(t *testing.T) {
			err := enroll(idToken)
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("expected Unauthenticated, got %v", err)
			}
		})
	}
}

// Verhalten: Hat das Access-Token selbst auth_time, entscheidet es allein; ein
// mitgeschicktes ID-Token macht eine alte Anmeldung nicht frisch.
func TestEnrollAccessTokenAuthTimeWins(t *testing.T) {
	f := newSvc(t)
	f.v.id.AuthTime = f.now.Add(-10 * time.Minute)
	f.v.byToken = map[string]auth.TokenIdentity{
		"id-fresh": {Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-time.Minute)},
	}
	_, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"),
		&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: "id-fresh"})
	if status.Code(err) != codes.Unauthenticated || !strings.Contains(status.Convert(err).Message(), "fresh login required") {
		t.Fatalf("stale access token must stay stale, got %v", err)
	}
}

// at_hash des Access-Tokens "tok" für ES256 (SHA-256, linke Hälfte, base64url),
// mit openssl berechnet.
const atHashOfTok = "GnZ0607njffhrEOak8P6jg"

// Verhalten: Ein ID-Token derselben Person mit frischem auth_time, dessen
// at_hash zu einem ANDEREN Access-Token gehört, zählt nicht als Login-Beleg:
// die Anmeldung wird wie bei einem fremden ID-Token abgewiesen (frischer Login
// nötig), mit eigenem Grund im Audit.
func TestLoginEventRejectsForeignIDToken(t *testing.T) {
	f := newSvc(t)
	f.v.id.AuthTime = time.Time{}
	f.v.byToken = map[string]auth.TokenIdentity{"id": {Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-time.Minute), AtHash: "77QmUPtjPfzWtF2AnpK9RQ", Alg: "ES256"}}
	_, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"),
		&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: "id"})
	if status.Code(err) != codes.Unauthenticated || !strings.Contains(status.Convert(err).Message(), "fresh login required") {
		t.Fatalf("foreign at_hash must end in 'fresh login required', got %v", err)
	}
	if !strings.Contains(f.logs.String(), "id token not bound to access token (at_hash)") {
		t.Errorf("audit must name the at_hash reason, got %q", f.logs.String())
	}
}

// Verhalten: Ohne at_hash im ID-Token bleibt alles wie bisher.
func TestLoginEventWithoutAtHashUnchanged(t *testing.T) {
	f := newSvc(t)
	f.v.id.AuthTime = time.Time{}
	f.v.byToken = map[string]auth.TokenIdentity{"id": {Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-time.Minute), Alg: "ES256"}}
	if _, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"),
		&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: "id"}); err != nil {
		t.Fatalf("ID token without at_hash must still be accepted: %v", err)
	}
	if strings.Contains(f.logs.String(), "at_hash") {
		t.Errorf("no at_hash reason expected, got %q", f.logs.String())
	}
}

// Verhalten: Passt der at_hash zum Bearer-Access-Token, gilt das ID-Token.
func TestLoginEventWithMatchingAtHashAccepted(t *testing.T) {
	f := newSvc(t)
	f.v.id.AuthTime = time.Time{}
	f.v.byToken = map[string]auth.TokenIdentity{"id": {Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-time.Minute), AtHash: atHashOfTok, Alg: "ES256"}}
	if _, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"),
		&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: "id"}); err != nil {
		t.Fatalf("matching at_hash must be accepted: %v", err)
	}
}

// Verhalten: Hat das Access-Token selbst auth_time, wird das ID-Token gar
// nicht angesehen; ein fremder at_hash ändert nichts (Abkürzung bleibt).
func TestLoginEventAtHashIgnoredWhenAccessTokenHasAuthTime(t *testing.T) {
	f := newSvc(t) // access token has a fresh auth_time
	f.v.byToken = map[string]auth.TokenIdentity{"id": {Issuer: "kc", Subject: "alice", AuthTime: f.now.Add(-time.Minute), AtHash: "77QmUPtjPfzWtF2AnpK9RQ", Alg: "ES256"}}
	if _, err := f.svc.EnrollDevice(callCtx("tok", "192.0.2.1"),
		&kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil), IdToken: "id"}); err != nil {
		t.Fatalf("access token auth_time shortcut must stay: %v", err)
	}
	if strings.Contains(f.logs.String(), "at_hash") {
		t.Errorf("no at_hash reason expected, got %q", f.logs.String())
	}
}

// Verhalten: Mehrere authorization-Header am Anmeldeport werden wie bisher
// mit Unauthenticated abgewiesen, der Audit-Grund nennt jetzt die Ursache.
func TestEnrollAuditReasonMultipleAuthorization(t *testing.T) {
	f := newSvc(t)
	ctx := metadata.NewIncomingContext(callCtx("", "192.0.2.1"),
		metadata.Pairs("authorization", "Bearer tok", "authorization", "Bearer tok"))
	_, err := f.svc.EnrollDevice(ctx, &kubepulsev1.EnrollDeviceRequest{CsrDer: csrFor(t, f.key, nil)})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", err)
	}
	if !strings.Contains(f.logs.String(), `reason="multiple authorization headers"`) {
		t.Errorf("audit must say 'multiple authorization headers', got %q", f.logs.String())
	}
}
