package enroll

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

// fakeStore is an in-memory invite.Store with optimistic locking.
type fakeStore struct {
	mu        sync.Mutex
	invs      map[string]invite.Invitation
	readyErr  error
	updateErr error // returned by UpdateStatus instead of writing
	updates   int   // UpdateStatus calls
}

func (f *fakeStore) Get(id string) (invite.Invitation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	inv, ok := f.invs[id]
	return inv, ok
}
func (f *fakeStore) ByDevice(string) (invite.Invitation, bool) { return invite.Invitation{}, false }
func (f *fakeStore) Ready(time.Time) error                     { return f.readyErr }
func (f *fakeStore) OnDelete(func(string))                     {}
func (f *fakeStore) OnCertChange(func(string, string))         {}
func (f *fakeStore) UpdateStatus(_ context.Context, inv invite.Invitation) (invite.Invitation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates++
	if f.updateErr != nil {
		return invite.Invitation{}, f.updateErr
	}
	cur, ok := f.invs[inv.ID]
	if !ok {
		return invite.Invitation{}, errors.New("not found")
	}
	if cur.ResourceVersion != inv.ResourceVersion {
		return invite.Invitation{}, invite.ErrConflict
	}
	n, _ := strconv.Atoi(cur.ResourceVersion)
	cur.ResourceVersion = strconv.Itoa(n + 1)
	cur.RedeemedAt, cur.DeviceID, cur.CertSHA256, cur.CertNotAfter = inv.RedeemedAt, inv.DeviceID, inv.CertSHA256, inv.CertNotAfter
	f.invs[inv.ID] = cur
	return cur, nil
}

type redeemFixture struct {
	*svcFixture
	store *fakeStore
	code  []byte
}

const invID = "inv-1"

func newCode(t *testing.T) []byte {
	t.Helper()
	c := make([]byte, 32)
	if _, err := rand.Read(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func newRedeem(t *testing.T) *redeemFixture {
	t.Helper()
	f := &redeemFixture{svcFixture: newSvc(t), code: newCode(t)}
	f.store = &fakeStore{invs: map[string]invite.Invitation{invID: {
		ID: invID, ResourceVersion: "1", Person: "anna", CodeHash: sha256.Sum256(f.code),
		CreatedAt: f.now.Add(-time.Minute), ExpiresAt: f.now.Add(14 * time.Minute),
	}}}
	f.svc.EnableInvites(f.store)
	return f
}

func (f *redeemFixture) redeemWith(t *testing.T, ip, id string, code []byte) (*kubepulsev1.RedeemInvitationResponse, error) {
	t.Helper()
	return f.svc.RedeemInvitation(callCtx("", ip), &kubepulsev1.RedeemInvitationRequest{
		CsrDer: csrFor(t, f.key, nil), InvitationId: id, Code: code})
}

func (f *redeemFixture) redeem(t *testing.T) (*kubepulsev1.RedeemInvitationResponse, error) {
	t.Helper()
	return f.redeemWith(t, "192.0.2.1", invID, f.code)
}

func (f *redeemFixture) inv() invite.Invitation {
	inv, _ := f.store.Get(invID)
	return inv
}

var hexDeviceRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// requireInviteInvalid checks the one answer every invitation rejection gets.
func requireInviteInvalid(t *testing.T, resp *kubepulsev1.RedeemInvitationResponse, err error) {
	t.Helper()
	if status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "invite_invalid" || resp != nil {
		t.Fatalf("expected PermissionDenied 'invite_invalid' and no response, got %v / %v", resp, err)
	}
}

// Verhalten: Mit gültiger Einladung und passendem Code gibt der Agent ein
// Zertifikat kubepulse-invite://invite/anna/<neue Kennung> (30 Tage) heraus,
// fragt RBAC für invite:anna ohne Gruppen und hat vorher den Status
// (Einlösezeit, Kennung, Fingerabdruck, Ablauf) geschrieben.
func TestRedeemHappyPath(t *testing.T) {
	f := newRedeem(t)
	resp, err := f.redeem(t)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, resp.CertificateChainDer)
	if resp.Person != "anna" || !hexDeviceRE.MatchString(resp.DeviceId) {
		t.Fatalf("person %q device %q", resp.Person, resp.DeviceId)
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "kubepulse-invite://invite/anna/"+resp.DeviceId {
		t.Errorf("SAN: %v", leaf.URIs)
	}
	if d := leaf.NotAfter.Sub(f.now); d < 30*24*time.Hour-time.Minute || d > 30*24*time.Hour+time.Minute || !resp.NotAfter.AsTime().Equal(leaf.NotAfter) {
		t.Errorf("lifetime %s, notAfter %s", d, resp.NotAfter.AsTime())
	}
	sum := sha256.Sum256(resp.CertificateChainDer[0])
	inv := f.inv()
	if !inv.RedeemedAt.Equal(f.now) || inv.DeviceID != resp.DeviceId || inv.CertSHA256 != hex.EncodeToString(sum[:]) || !inv.CertNotAfter.Equal(leaf.NotAfter) {
		t.Errorf("status not written as expected: %+v", inv)
	}
	if len(f.z.got) != 1 || f.z.got[0].User != "invite:anna" || len(f.z.got[0].Groups) != 0 {
		t.Errorf("RBAC asked for %+v, want invite:anna without groups", f.z.got)
	}
}

// Verhalten: Jede Einlösung bekommt eine eigene, vom Server gewählte Kennung.
func TestRedeemDeviceIDIsFresh(t *testing.T) {
	a, b := newRedeem(t), newRedeem(t)
	ra, err := a.redeem(t)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := b.redeem(t)
	if err != nil {
		t.Fatal(err)
	}
	if ra.DeviceId == rb.DeviceId {
		t.Fatal("two redemptions got the same device id")
	}
}

// Verhalten: Ein falscher Code sieht für das Telefon genauso aus wie eine
// unbekannte Einladung (gleicher Status, gleicher Text).
func TestRedeemWrongCodeLooksLikeUnknown(t *testing.T) {
	f := newRedeem(t)
	wrong, errWrong := f.redeemWith(t, "192.0.2.1", invID, newCode(t))
	unknown, errUnknown := f.redeemWith(t, "192.0.2.1", "inv-unknown", f.code)
	requireInviteInvalid(t, wrong, errWrong)
	requireInviteInvalid(t, unknown, errUnknown)
	if status.Convert(errWrong).Proto().String() != status.Convert(errUnknown).Proto().String() {
		t.Fatalf("wrong code and unknown id differ: %v vs %v", errWrong, errUnknown)
	}
	if !f.inv().RedeemedAt.IsZero() || f.store.updates != 0 {
		t.Error("a rejected redemption must not touch the invitation")
	}
}

// Verhalten: Unbekannte, leere oder ungültige Kennungen und Codes falscher
// Länge ergeben dieselbe Antwort wie ein falscher Code.
func TestRedeemUnknownIDLooksLikeWrongCode(t *testing.T) {
	f := newRedeem(t)
	_, ref := f.redeemWith(t, "192.0.2.1", invID, newCode(t))
	for name, c := range map[string]struct {
		id   string
		code []byte
	}{
		"unknown id":   {"inv-2", f.code},
		"empty id":     {"", f.code},
		"not a label":  {"Inv_1/../x", f.code},
		"too long id":  {strings.Repeat("a", 64), f.code},
		"short code":   {invID, f.code[:16]},
		"long code":    {invID, append(append([]byte{}, f.code...), 0)},
		"empty code":   {invID, nil},
		"hash as code": {invID, func() []byte { h := sha256.Sum256(f.code); return h[:] }()},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := f.redeemWith(t, "192.0.2.1", c.id, c.code)
			requireInviteInvalid(t, resp, err)
			if status.Convert(err).Proto().String() != status.Convert(ref).Proto().String() {
				t.Fatalf("differs from wrong code: %v vs %v", err, ref)
			}
		})
	}
	if f.store.updates != 0 {
		t.Error("no rejected redemption may write the status")
	}
}

// Verhalten: Eine abgelaufene Einladung wird wie ein falscher Code abgelehnt.
func TestRedeemExpired(t *testing.T) {
	f := newRedeem(t)
	f.now = f.now.Add(15 * time.Minute)
	resp, err := f.redeem(t)
	requireInviteInvalid(t, resp, err)
	if f.store.updates != 0 {
		t.Error("expired invitation must not be written")
	}
}

// Verhalten: Zu lange Gültigkeit, ungültiger Personenname und fehlende
// Erstellungszeit lehnt der Agent selbst ab (nicht nur CRD/CLI): für das
// Telefon invite_invalid, im Audit der genaue Grund; kein Status.
func TestRedeemRejectsUnusableInvitations(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(*invite.Invitation)
		reason string
	}{
		"too long validity": {func(i *invite.Invitation) { i.ExpiresAt = i.CreatedAt.Add(invite.MaxValidity + time.Minute) }, "validity exceeds maximum"},
		"invalid person":    {func(i *invite.Invitation) { i.Person = "Anna/../root" }, "invalid person"},
		"no creation time":  {func(i *invite.Invitation) { i.CreatedAt = time.Time{} }, "no creation time"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRedeem(t)
			inv := f.inv()
			tc.mutate(&inv)
			f.store.invs[invID] = inv
			resp, err := f.redeem(t)
			requireInviteInvalid(t, resp, err)
			if f.store.updates != 0 || len(f.z.got) != 0 {
				t.Error("unusable invitation must not reach RBAC or the status write")
			}
			if logs := f.logs.String(); !strings.Contains(logs, `reason="invite: invitation not usable: `+tc.reason+`"`) {
				t.Errorf("audit misses reason %q:\n%s", tc.reason, logs)
			}
		})
	}
}

// Verhalten: Eine Einladung lässt sich genau einmal einlösen.
func TestRedeemTwice(t *testing.T) {
	f := newRedeem(t)
	if _, err := f.redeem(t); err != nil {
		t.Fatal(err)
	}
	resp, err := f.redeem(t)
	requireInviteInvalid(t, resp, err)
}

// Verhalten: Ohne RBAC-Bindung für invite:<person> heißt die Antwort
// access_denied, und die Einladung bleibt offen (kein Status geschrieben);
// kommt die Bindung dazu, gelingt das Einlösen.
func TestRedeemWithoutBinding(t *testing.T) {
	f := newRedeem(t)
	f.z.err = auth.ErrPermissionDenied
	resp, err := f.redeem(t)
	if status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "access_denied" || resp != nil {
		t.Fatalf("expected PermissionDenied 'access_denied', got %v / %v", resp, err)
	}
	if f.store.updates != 0 || !f.inv().RedeemedAt.IsZero() {
		t.Fatal("invitation must stay open without a binding")
	}
	f.z.err = nil
	if _, err := f.redeem(t); err != nil {
		t.Fatalf("with binding the open invitation must be redeemable: %v", err)
	}
}

// Verhalten: Ist der Watch nicht geladen oder zu lange getrennt, oder ist
// die RBAC-Prüfung nicht erreichbar, heißt die Antwort Unavailable, nie
// PermissionDenied; die Einladung bleibt offen.
func TestRedeemStoreUnavailable(t *testing.T) {
	t.Run("store", func(t *testing.T) {
		f := newRedeem(t)
		f.store.readyErr = invite.ErrUnavailable
		resp, err := f.redeem(t)
		if status.Code(err) != codes.Unavailable || resp != nil {
			t.Fatalf("expected Unavailable, got %v / %v", resp, err)
		}
		// also for ids the store does not know: no "invalid" while not ready
		if _, err := f.redeemWith(t, "192.0.2.1", "inv-unknown", f.code); status.Code(err) != codes.Unavailable {
			t.Fatalf("unknown id while not ready: expected Unavailable, got %v", err)
		}
		if f.store.updates != 0 {
			t.Error("no write while unavailable")
		}
		if logs := f.logs.String(); !strings.Contains(logs, `reason="invite: store unavailable"`) ||
			strings.Contains(logs, "unavailable: invite: store unavailable") {
			t.Errorf("audit reason must name the store outage exactly once:\n%s", logs)
		}
	})
	t.Run("rbac", func(t *testing.T) {
		f := newRedeem(t)
		f.z.err = fmt.Errorf("%w: sar", auth.ErrUnavailable)
		if _, err := f.redeem(t); status.Code(err) != codes.Unavailable {
			t.Fatalf("expected Unavailable, got %v", err)
		}
		if f.store.updates != 0 {
			t.Error("no write while RBAC is unavailable")
		}
	})
}

// Verhalten: Scheitert das Schreiben an einem Konflikt (ein anderes Replikat
// war schneller), sieht die Antwort aus wie bei einer schon eingelösten
// Einladung; kein Zertifikat, kein zweiter Versuch.
func TestRedeemConflictLooksLikeRedeemed(t *testing.T) {
	f := newRedeem(t)
	f.store.updateErr = invite.ErrConflict
	resp, err := f.redeem(t)
	requireInviteInvalid(t, resp, err)
	if f.store.updates != 1 {
		t.Fatalf("UpdateStatus called %d times, want exactly 1 (no retry)", f.store.updates)
	}
	g := newRedeem(t)
	_, _ = g.redeem(t)
	_, errTwice := g.redeem(t)
	if status.Convert(err).Proto().String() != status.Convert(errTwice).Proto().String() {
		t.Fatalf("conflict %v differs from redeemed twice %v", err, errTwice)
	}
}

// Verhalten: Scheitert das Schreiben aus anderem Grund, heißt die Antwort
// Unavailable; das schon unterschriebene Zertifikat wird verworfen.
func TestRedeemWriteFailureReturnsNoCertificate(t *testing.T) {
	f := newRedeem(t)
	f.store.updateErr = apierrors.NewInternalError(errors.New("etcd down"))
	resp, err := f.redeem(t)
	if status.Code(err) != codes.Unavailable || resp != nil {
		t.Fatalf("expected Unavailable and no response, got %v / %v", resp, err)
	}
	if f.store.updates != 1 {
		t.Fatalf("UpdateStatus called %d times, want exactly 1", f.store.updates)
	}
	if inv := f.inv(); !inv.RedeemedAt.IsZero() || inv.DeviceID != "" {
		t.Errorf("invitation marked although the write failed: %+v", inv)
	}
	if strings.Contains(f.logs.String(), "fingerprint=") {
		t.Error("audit must not report a certificate that was never handed out")
	}
}

// Verhalten: Das Einlösen hat eine eigene Rate-Grenze je IP (gleiche Rate wie
// EnrollDevice); ist sie erschöpft, bleibt EnrollDevice von derselben IP
// möglich, und umgekehrt.
func TestRedeemRateLimitedSeparately(t *testing.T) {
	t.Run("redeem exhausted", func(t *testing.T) {
		f := newRedeem(t)
		var err error
		for i := 0; i < 31; i++ {
			_, err = f.redeemWith(t, "203.0.113.9", "inv-unknown", f.code)
		}
		if status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("31st redeem from one IP within a minute: expected ResourceExhausted, got %v", err)
		}
		if _, err := f.enroll(t, "tok", "203.0.113.9"); err != nil {
			t.Fatalf("EnrollDevice must not share the redeem limit: %v", err)
		}
		if _, err := f.redeemWith(t, "203.0.113.10", invID, f.code); err != nil {
			t.Fatalf("other IP must not be limited: %v", err)
		}
	})
	t.Run("enroll exhausted", func(t *testing.T) {
		f := newRedeem(t)
		f.z.err = auth.ErrPermissionDenied
		var err error
		for i := 0; i < 31; i++ {
			_, err = f.enroll(t, "tok", "203.0.113.9")
		}
		if status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("31st enroll: expected ResourceExhausted, got %v", err)
		}
		f.z.err = nil
		if _, err := f.redeemWith(t, "203.0.113.9", invID, f.code); err != nil {
			t.Fatalf("RedeemInvitation must not share the enroll limit: %v", err)
		}
	})
}

// Verhalten: Ohne --invites (keine Einladungen eingeschaltet) antwortet der
// Aufruf Unimplemented.
func TestRedeemDisabledWithoutInvites(t *testing.T) {
	f := newSvc(t)
	_, err := f.svc.RedeemInvitation(callCtx("", "192.0.2.1"), &kubepulsev1.RedeemInvitationRequest{
		CsrDer: csrFor(t, f.key, nil), InvitationId: invID, Code: newCode(t)})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected Unimplemented, got %v", err)
	}
}

// Verhalten: Eine kaputte CSR ergibt InvalidArgument; die Einladung bleibt offen.
func TestRedeemRejectsMalformedCSR(t *testing.T) {
	f := newRedeem(t)
	resp, err := f.svc.RedeemInvitation(callCtx("", "192.0.2.1"), &kubepulsev1.RedeemInvitationRequest{
		CsrDer: []byte("junk"), InvitationId: invID, Code: f.code})
	if status.Code(err) != codes.InvalidArgument || resp != nil {
		t.Fatalf("expected InvalidArgument, got %v / %v", resp, err)
	}
	if f.store.updates != 0 {
		t.Error("malformed CSR must not consume the invitation")
	}
	if _, err := f.redeem(t); err != nil {
		t.Fatalf("invitation must still be redeemable: %v", err)
	}
}

// Verhalten: Namen und URIs, die die CSR verlangt, landen nicht im
// Zertifikat; es trägt nur die vom Server gewählte URI.
func TestRedeemIgnoresCSRNames(t *testing.T) {
	f := newRedeem(t)
	csr := csrFor(t, f.key, &x509.CertificateRequest{
		DNSNames: []string{"kube-pulse.example"},
		URIs: []*url.URL{{Scheme: "kubepulse-invite", Host: "invite", Path: "/root/" + testDeviceID},
			{Scheme: "kubepulse", Host: "kc", Path: "/admin"}},
	})
	resp, err := f.svc.RedeemInvitation(callCtx("", "192.0.2.1"), &kubepulsev1.RedeemInvitationRequest{
		CsrDer: csr, InvitationId: invID, Code: f.code})
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, resp.CertificateChainDer)
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "kubepulse-invite://invite/anna/"+resp.DeviceId || len(leaf.DNSNames) != 0 ||
		resp.DeviceId == testDeviceID {
		t.Fatalf("CSR names leaked: %v %v", leaf.URIs, leaf.DNSNames)
	}
}

// Verhalten: Das Audit-Log nennt Person, die ersten 8 Zeichen der Kennung und
// den genauen Ablehnungsgrund, aber nie Code, Code-Hash oder die ganze Kennung.
func TestRedeemAuditCarriesReasonNotCode(t *testing.T) {
	f := newRedeem(t)
	_, _ = f.redeemWith(t, "192.0.2.1", invID, newCode(t)) // wrong code
	_, _ = f.redeemWith(t, "192.0.2.1", "inv-2", f.code)   // unknown
	resp, err := f.redeem(t)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.redeem(t) // already redeemed
	g := newRedeem(t)
	g.now = g.now.Add(time.Hour)
	_, _ = g.redeem(t) // expired
	logs := f.logs.String() + g.logs.String()
	for _, want := range []string{
		"audit=true", "method=" + kubepulsev1.EnrollService_RedeemInvitation_FullMethodName, "peer=192.0.2.1",
		"person=anna", "device=" + resp.DeviceId[:8], "result=OK", "result=PermissionDenied",
		`reason="wrong code"`, `reason="unknown invitation"`, "already redeemed", "expired", "fingerprint=",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit log misses %q:\n%s", want, logs)
		}
	}
	sum := sha256.Sum256(f.code)
	for name, secret := range map[string]string{
		"code hex": hex.EncodeToString(f.code), "code b64": base64.StdEncoding.EncodeToString(f.code),
		"code raw": string(f.code), "code hash": hex.EncodeToString(sum[:]), "full device id": resp.DeviceId,
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("audit log contains the %s", name)
		}
	}
}

// --- concurrency over the real store ---------------------------------------

var invGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

// optimisticLocking makes the dynamic fake behave like the API server on
// UpdateStatus (copied from internal/invite/store_test.go): Conflict for a
// stale resourceVersion, otherwise bump it.
func optimisticLocking(c *dynfake.FakeDynamicClient) {
	var mu sync.Mutex
	c.PrependReactor("update", "invitations", func(a clienttesting.Action) (bool, runtime.Object, error) {
		ua := a.(clienttesting.UpdateAction)
		if ua.GetSubresource() != "status" {
			return false, nil, nil
		}
		mu.Lock()
		defer mu.Unlock()
		in := ua.GetObject().(*unstructured.Unstructured).DeepCopy()
		cur, err := c.Tracker().Get(invGVR, ua.GetNamespace(), in.GetName())
		if err != nil {
			return true, nil, err
		}
		curU := cur.(*unstructured.Unstructured)
		if in.GetResourceVersion() != curU.GetResourceVersion() {
			return true, nil, apierrors.NewConflict(invGVR.GroupResource(), in.GetName(), errors.New("stale resourceVersion"))
		}
		n, _ := strconv.Atoi(curU.GetResourceVersion())
		in.SetResourceVersion(strconv.Itoa(n + 1))
		if err := c.Tracker().Update(invGVR, in, ua.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, in, nil
	})
}

// Verhalten: Zwei Replikate (je eigener Dienst und eigener Watch auf
// denselben Cluster) lösen dieselbe Einladung gleichzeitig ein: genau eines
// bekommt das Zertifikat, das andere invite_invalid.
func TestRedeemConcurrentOnlyOneWins(t *testing.T) {
	base := newRedeem(t)
	sum := sha256.Sum256(base.code)
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Invitation",
		"metadata": map[string]any{"name": invID, "namespace": "kube-pulse", "resourceVersion": "1",
			"creationTimestamp": base.now.Add(-time.Minute).UTC().Format(time.RFC3339)},
		"spec": map[string]any{"person": "anna", "codeHash": hex.EncodeToString(sum[:]),
			"expiresAt": base.now.Add(14 * time.Minute).UTC().Format(time.RFC3339)},
	}}
	client := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{invGVR: "InvitationList"}, obj)
	optimisticLocking(client)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Both services must have read the invitation before either writes, so
	// that the loser deterministically takes the conflict path.
	barrier := newBarrier(2)
	var svcs []*Service
	var logs []*syncBuf
	for i := 0; i < 2; i++ {
		st := invite.NewStore(ctx, client, "kube-pulse", time.Now)
		deadline := time.Now().Add(5 * time.Second)
		for st.Ready(time.Now()) != nil || func() bool { _, ok := st.Get(invID); return !ok }() {
			if time.Now().After(deadline) {
				t.Fatal("store never became ready")
			}
			time.Sleep(2 * time.Millisecond)
		}
		f := newSvc(t)
		f.now = base.now
		f.svc.EnableInvites(&barrierStore{Store: st, b: barrier})
		svcs = append(svcs, f.svc)
		logs = append(logs, f.logs)
	}

	type result struct {
		resp *kubepulsev1.RedeemInvitationResponse
		err  error
	}
	results := make([]result, 2)
	csr := csrFor(t, base.key, nil)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, s := range svcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := s.RedeemInvitation(callCtx("", "192.0.2.1"), &kubepulsev1.RedeemInvitationRequest{
				CsrDer: csr, InvitationId: invID, Code: base.code})
			results[i] = result{r, err}
		}()
	}
	close(start)
	wg.Wait()

	wins, invalid := 0, 0
	for _, r := range results {
		switch {
		case r.err == nil && r.resp != nil && len(r.resp.CertificateChainDer) > 0:
			wins++
		case status.Code(r.err) == codes.PermissionDenied && status.Convert(r.err).Message() == "invite_invalid" && r.resp == nil:
			invalid++
		default:
			t.Errorf("unexpected result: %v / %v", r.resp, r.err)
		}
	}
	if wins != 1 || invalid != 1 {
		t.Fatalf("want exactly one success and one invite_invalid, got %d / %d", wins, invalid)
	}
	if all := logs[0].String() + logs[1].String(); !strings.Contains(all, "conflict: redeemed concurrently") {
		t.Fatalf("the loser must have hit the write conflict:\n%s", all)
	}
}

// barrier releases all n waiters once n have arrived (or after a timeout, so
// a broken test fails instead of hanging).
type barrier struct {
	wg   sync.WaitGroup
	done chan struct{}
}

func newBarrier(n int) *barrier {
	b := &barrier{done: make(chan struct{})}
	b.wg.Add(n)
	go func() { b.wg.Wait(); close(b.done) }()
	return b
}

func (b *barrier) arrive() {
	b.wg.Done()
	select {
	case <-b.done:
	case <-time.After(5 * time.Second):
	}
}

// barrierStore holds UpdateStatus until every replica has reached it (and so
// has already read the invitation).
type barrierStore struct {
	invite.Store
	b *barrier
}

func (s *barrierStore) UpdateStatus(ctx context.Context, inv invite.Invitation) (invite.Invitation, error) {
	s.b.arrive()
	return s.Store.UpdateStatus(ctx, inv)
}
