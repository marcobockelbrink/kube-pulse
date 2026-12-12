package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

var invitationsGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

func newDynamic(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{invitationsGVR: "InvitationList", invite.RevocationsGVR: "RevocationList"}, objs...)
}

func runQuick(t *testing.T, a *Agent) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := a.Run(ctx)
	if ctx.Err() != nil {
		t.Fatal("Run only returned after the timeout; it must refuse right away")
	}
	return err
}

// Verhalten: Mit --invites startet der Agent nicht, wenn die URI-Constraints
// seiner Enrollment-CA den Host "invite" nicht erlauben (Konfigurationsfehler,
// der Enrollment-CA und invite nennt). Eine CA ohne URI-Constraints oder mit
// "invite" startet.
func TestAgentInvitesRequireCAPermittingInvite(t *testing.T) {
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: freeAddr(t),
		EnrollAddr: freeAddr(t), EnrollRatePerIP: 30, Invites: true, PodNamespace: "kube-pulse"})
	a.dyn = newDynamic()
	cert, key := sec.pki.NewIntermediateWithURIConstraints(t, authtest.PermittedIssuers)
	a.cfg.EnrollCACert, a.cfg.EnrollCAKey = authtest.WriteCA(t, t.TempDir(), cert, key)
	err := runQuick(t, a)
	if err == nil || !strings.Contains(err.Error(), "enrollment CA") || !strings.Contains(err.Error(), `"invite"`) {
		t.Fatalf("expected a configuration error naming the enrollment CA and \"invite\", got %v", err)
	}

	for name, permitted := range map[string][]string{"no URI constraints": nil, "with invite": {"kc", "invite"}} {
		t.Run(name, func(t *testing.T) {
			a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: freeAddr(t),
				EnrollAddr: freeAddr(t), EnrollRatePerIP: 30, Invites: true, PodNamespace: "kube-pulse"})
			a.dyn = newDynamic()
			cert, key := sec.pki.NewIntermediateWithURIConstraints(t, permitted)
			a.cfg.EnrollCACert, a.cfg.EnrollCAKey = authtest.WriteCA(t, t.TempDir(), cert, key)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if err := a.Run(ctx); err != nil {
				t.Fatalf("agent must start: %v", err)
			}
		})
	}
}

// Verhalten: Ohne --invites prüft der Agent die CA nicht auf "invite"; alte
// CAs laufen weiter.
func TestAgentWithoutInvitesAcceptsCAWithoutInvite(t *testing.T) {
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: freeAddr(t),
		EnrollAddr: freeAddr(t), EnrollRatePerIP: 30})
	cert, key := sec.pki.NewIntermediateWithURIConstraints(t, authtest.PermittedIssuers)
	a.cfg.EnrollCACert, a.cfg.EnrollCAKey = authtest.WriteCA(t, t.TempDir(), cert, key)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := a.Run(ctx); err != nil {
		t.Fatalf("agent must start: %v", err)
	}
}

// Verhalten: Mit --invites braucht der Agent seinen Namespace (POD_NAMESPACE);
// ohne startet er nicht.
func TestAgentInvitesRequireNamespace(t *testing.T) {
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: freeAddr(t),
		EnrollAddr: freeAddr(t), EnrollRatePerIP: 30, Invites: true})
	a.dyn = newDynamic()
	a.cfg.PodNamespace = "" // newTestAgent sets the chart's default
	a.cfg.EnrollCACert, a.cfg.EnrollCAKey = sec.pki.WriteIntermediate(t, t.TempDir())
	if err := runQuick(t, a); err == nil || !strings.Contains(err.Error(), "POD_NAMESPACE") {
		t.Fatalf("expected an error naming POD_NAMESPACE, got %v", err)
	}
}

// Verhalten (Ende zu Ende im Prozess): Mit --invites löst ein Telefon am
// Anmelde-Port eine Einladung aus dem eigenen Namespace ein und bekommt ein
// Einladungs-Zertifikat; der Status steht danach im Cluster.
func TestAgentRedeemEndToEnd(t *testing.T) {
	code := make([]byte, 32)
	_, _ = rand.Read(code)
	sum := sha256.Sum256(code)
	now := time.Now()
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Invitation",
		"metadata": map[string]any{"name": "inv-1", "namespace": "kube-pulse", "resourceVersion": "1",
			"creationTimestamp": now.Add(-time.Minute).UTC().Format(time.RFC3339)},
		"spec": map[string]any{"person": "anna", "codeHash": hex.EncodeToString(sum[:]),
			"expiresAt": now.Add(14 * time.Minute).UTC().Format(time.RFC3339)},
	}}
	enrollAddr := freeAddr(t)
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: freeAddr(t),
		EnrollAddr: enrollAddr, EnrollRatePerIP: 30, Invites: true, PodNamespace: "kube-pulse"})
	dyn := newDynamic(obj)
	a.dyn = dyn
	a.cfg.EnrollCACert, a.cfg.EnrollCAKey = sec.pki.WriteIntermediate(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	econn, err := grpc.NewClient(enrollAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: sec.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13})))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = econn.Close() }()
	var resp *kubepulsev1.RedeemInvitationResponse
	if !waitFor(3*time.Second, func() bool {
		c, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		resp, err = kubepulsev1.NewEnrollServiceClient(econn).RedeemInvitation(c,
			&kubepulsev1.RedeemInvitationRequest{CsrDer: csr, InvitationId: "inv-1", Code: code})
		return err == nil
	}) {
		t.Fatalf("redeem: %v", err)
	}
	leaf, err := x509.ParseCertificate(resp.CertificateChainDer[0])
	if err != nil {
		t.Fatal(err)
	}
	id, err := auth.IdentityFromCert(leaf)
	if err != nil || id.Kind != auth.KindInvite || id.Person != "anna" || id.DeviceID != resp.DeviceId {
		t.Fatalf("identity: %+v %v", id, err)
	}
	got, err := dyn.Resource(invitationsGVR).Namespace("kube-pulse").Get(context.Background(), "inv-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if dev, _, _ := unstructured.NestedString(got.Object, "status", "deviceID"); dev != resp.DeviceId {
		t.Fatalf("status.deviceID = %q, want %q", dev, resp.DeviceId)
	}
	cancel()
	<-done
}

// readyStore is an invite.Store whose Ready answer the test controls.
type readyStore struct {
	mu  sync.Mutex
	err error
}

func (r *readyStore) Get(string) (invite.Invitation, bool)      { return invite.Invitation{}, false }
func (r *readyStore) ByDevice(string) (invite.Invitation, bool) { return invite.Invitation{}, false }
func (r *readyStore) OnDelete(func(string))                     {}
func (r *readyStore) OnCertChange(func(string, string))         {}
func (r *readyStore) UpdateStatus(context.Context, invite.Invitation) (invite.Invitation, error) {
	return invite.Invitation{}, errors.New("not used")
}
func (r *readyStore) Ready(time.Time) error { r.mu.Lock(); defer r.mu.Unlock(); return r.err }
func (r *readyStore) set(err error)         { r.mu.Lock(); r.err = err; r.mu.Unlock() }

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

const unreadableMsg = "invitations unavailable"

func warnAgent(t *testing.T, grace, every time.Duration) (*Agent, *lockedBuf) {
	t.Helper()
	buf := &lockedBuf{}
	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PodNamespace: "kube-pulse"})
	a.logger = slog.New(slog.NewTextHandler(buf, nil))
	a.inviteWarnGrace, a.inviteWarnEvery = grace, every
	return a, buf
}

// Verhalten: Lässt sich der Watch auf Invitations nicht laden (CRD fehlt,
// Role fehlt), warnt der Agent nach der Schonfrist genau einmal je Intervall,
// mit Hinweis auf CRD und Role und ohne Objektdaten; vor der Schonfrist nicht.
func TestInviteStoreUnreadableWarnsAfterGrace(t *testing.T) {
	a, buf := warnAgent(t, time.Second, time.Hour)
	st := &readyStore{err: invite.ErrUnavailable}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.warnInvitesUnreadable(ctx, st)

	time.Sleep(100 * time.Millisecond)
	if strings.Contains(buf.String(), unreadableMsg) {
		t.Fatal("warned before the grace period")
	}
	if !waitFor(5*time.Second, func() bool { return strings.Contains(buf.String(), unreadableMsg) }) {
		t.Fatal("no warning after the grace period")
	}
	time.Sleep(200 * time.Millisecond)
	logs := buf.String()
	if n := strings.Count(logs, unreadableMsg); n != 1 {
		t.Fatalf("want exactly one warning per interval, got %d:\n%s", n, logs)
	}
	for _, want := range []string{"level=WARN", "CRD", "Role", "namespace=kube-pulse"} {
		if !strings.Contains(logs, want) {
			t.Errorf("warning misses %q:\n%s", want, logs)
		}
	}
}

// Verhalten: Solange der Watch nicht geladen ist, wiederholt sich die Warnung
// je Intervall; ist er geladen, kommt keine mehr; Ende mit ctx.
func TestInviteStoreUnreadableRepeatsUntilReady(t *testing.T) {
	a, buf := warnAgent(t, 10*time.Millisecond, 40*time.Millisecond)
	st := &readyStore{err: invite.ErrUnavailable}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.warnInvitesUnreadable(ctx, st); close(done) }()
	if !waitFor(2*time.Second, func() bool { return strings.Count(buf.String(), unreadableMsg) >= 2 }) {
		t.Fatalf("warning must repeat while not ready:\n%s", buf.String())
	}
	st.set(nil)
	time.Sleep(500 * time.Millisecond) // let a pending tick pass
	n := strings.Count(buf.String(), unreadableMsg)
	time.Sleep(150 * time.Millisecond)
	if m := strings.Count(buf.String(), unreadableMsg); m != n {
		t.Fatalf("warned while ready: %d -> %d", n, m)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("loop does not stop with ctx")
	}
}

// Verhalten: Mit dem echten Store über einen Cluster ohne Invitation-CRD
// (List liefert NotFound) kommt die Warnung.
func TestInviteStoreWithoutCRDWarns(t *testing.T) {
	a, buf := warnAgent(t, 50*time.Millisecond, time.Hour)
	dyn := newDynamic()
	dyn.PrependReactor("list", "invitations", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(invitationsGVR.GroupResource(), "")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.warnInvitesUnreadable(ctx, invite.NewStore(ctx, dyn, "kube-pulse", time.Now))
	if !waitFor(3*time.Second, func() bool { return strings.Contains(buf.String(), unreadableMsg) }) {
		t.Fatal("no warning although invitations cannot be listed")
	}
}

// inviteAgent is a running agent with --invites and one open invitation
// "inv-1" for anna in the fake cluster.
type inviteAgent struct {
	sec        *testSecurity
	dyn        *dynfake.FakeDynamicClient
	grpcAddr   string
	enrollAddr string
	code       []byte
	// clockOffset shifts the agent's clock for invite authentication and
	// RenewDevice (20-day rule, certificate age); TLS stays on real time.
	clockOffset *atomic.Int64
}

// setup, if given, runs on the fake cluster before the agent starts (fake
// reactors must not be added while the informer runs).
func startInviteAgent(t *testing.T, setup ...func(*dynfake.FakeDynamicClient)) *inviteAgent {
	t.Helper()
	ia := &inviteAgent{code: make([]byte, 32), grpcAddr: freeAddr(t), enrollAddr: freeAddr(t), clockOffset: &atomic.Int64{}}
	_, _ = rand.Read(ia.code)
	sum := sha256.Sum256(ia.code)
	now := time.Now()
	ia.dyn = newDynamic(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Invitation",
		"metadata": map[string]any{"name": "inv-1", "namespace": "kube-pulse", "resourceVersion": "1",
			"creationTimestamp": now.Add(-time.Minute).UTC().Format(time.RFC3339)},
		"spec": map[string]any{"person": "anna", "codeHash": hex.EncodeToString(sum[:]),
			"expiresAt": now.Add(14 * time.Minute).UTC().Format(time.RFC3339)},
	}})
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: ia.grpcAddr,
		EnrollAddr: ia.enrollAddr, EnrollRatePerIP: 30, Invites: true, PodNamespace: "kube-pulse"})
	ia.sec = sec
	for _, f := range setup {
		f(ia.dyn)
	}
	a.dyn = ia.dyn
	a.clock = func() time.Time { return time.Now().Add(time.Duration(ia.clockOffset.Load())) }
	// 60 days, so that device certificates get their full 30 days.
	caCert, caKey := sec.pki.NewIntermediate(t, now.Add(-time.Hour), now.Add(60*24*time.Hour))
	a.cfg.EnrollCACert, a.cfg.EnrollCAKey = authtest.WriteCA(t, t.TempDir(), caCert, caKey)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return ia
}

// redeem redeems inv-1 and returns the device certificate (with key).
func (ia *inviteAgent) redeem(t *testing.T) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	econn, err := grpc.NewClient(ia.enrollAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: ia.sec.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13})))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = econn.Close() }()
	var resp *kubepulsev1.RedeemInvitationResponse
	if !waitFor(5*time.Second, func() bool {
		c, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		resp, err = kubepulsev1.NewEnrollServiceClient(econn).RedeemInvitation(c,
			&kubepulsev1.RedeemInvitationRequest{CsrDer: csr, InvitationId: "inv-1", Code: ia.code})
		return err == nil
	}) {
		t.Fatalf("redeem: %v", err)
	}
	leaf, err := x509.ParseCertificate(resp.CertificateChainDer[0])
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: resp.CertificateChainDer, PrivateKey: key, Leaf: leaf}
}

// pulseClient dials the pulse API with cert and no token.
func (ia *inviteAgent) pulseClient(t *testing.T, cert tls.Certificate) kubepulsev1.PulseServiceClient {
	t.Helper()
	conn, err := grpc.NewClient(ia.grpcAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: ia.sec.pki.ServerCAPool(), ServerName: "localhost", Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return kubepulsev1.NewPulseServiceClient(conn)
}

// Verhalten (Ende zu Ende im Prozess): Ein Telefon, das eine Einladung
// eingelöst hat, bekommt mit dem Einladungs-Zertifikat ohne Token den Puls.
func TestAgentInvitedDeviceGetsPulseWithoutToken(t *testing.T) {
	ia := startInviteAgent(t)
	cl := ia.pulseClient(t, ia.redeem(t))
	var err error
	if !waitFor(5*time.Second, func() bool {
		c, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, err = cl.GetPulse(c, &kubepulsev1.GetPulseRequest{})
		return err == nil
	}) {
		t.Fatalf("invited device does not get the pulse: %v", err)
	}
}

// Verhalten (Ende zu Ende im Prozess): Löscht jemand die Invitation im
// Cluster, beendet der Agent den offenen Stream des Geräts sofort mit
// PermissionDenied „revoked“ (Store → OnDelete → EndDevice), nicht erst bei
// der Nachprüfung nach 5 Minuten.
func TestAgentDeleteInvitationEndsStream(t *testing.T) {
	ia := startInviteAgent(t)
	cl := ia.pulseClient(t, ia.redeem(t))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stream kubepulsev1.PulseService_WatchPulseClient
	var err error
	if !waitFor(10*time.Second, func() bool {
		if stream, err = cl.WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{}); err != nil {
			return false
		}
		_, err = stream.Recv()
		return err == nil
	}) {
		t.Fatalf("invited device does not get a stream: %v", err)
	}
	if err := ia.dyn.Resource(invitationsGVR).Namespace("kube-pulse").Delete(context.Background(), "inv-1", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "revoked" {
		t.Fatalf("expected PermissionDenied 'revoked' after deleting the invitation, got %v", err)
	}
}

// optimisticLocking makes the fake cluster check and bump resourceVersion
// on status updates like the API server (dynamic/fake does neither).
func optimisticLocking(c *dynfake.FakeDynamicClient) {
	c.PrependReactor("update", "invitations", func(act clienttesting.Action) (bool, runtime.Object, error) {
		ua := act.(clienttesting.UpdateAction)
		if ua.GetSubresource() != "status" {
			return false, nil, nil
		}
		in := ua.GetObject().(*unstructured.Unstructured).DeepCopy()
		cur, err := c.Tracker().Get(invitationsGVR, ua.GetNamespace(), in.GetName())
		if err != nil {
			return true, nil, err
		}
		curU := cur.(*unstructured.Unstructured)
		if in.GetResourceVersion() != curU.GetResourceVersion() {
			return true, nil, apierrors.NewConflict(invitationsGVR.GroupResource(), in.GetName(), errors.New("stale resourceVersion"))
		}
		n, _ := strconv.Atoi(curU.GetResourceVersion())
		in.SetResourceVersion(strconv.Itoa(n + 1))
		if err := c.Tracker().Update(invitationsGVR, in, ua.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, in, nil
	})
}

func (ia *inviteAgent) status(t *testing.T) map[string]any {
	t.Helper()
	got, err := ia.dyn.Resource(invitationsGVR).Namespace("kube-pulse").Get(context.Background(), "inv-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	st, _, _ := unstructured.NestedMap(got.Object, "status")
	return st
}

func leafSHA256(c tls.Certificate) string {
	sum := sha256.Sum256(c.Leaf.Raw)
	return hex.EncodeToString(sum[:])
}

// Verhalten (Ende zu Ende im Prozess, echter Store über Fake-Cluster):
// einlösen -> Aufruf -> nach Tag 10 verlängern -> das alte Zertifikat gilt
// weiter -> das neue wird benutzt und übernommen -> das alte wird abgelehnt
// (revoked), sein offener Stream endet; Einlösezeit und Geräte-Kennung
// bleiben, wie das Einlösen sie geschrieben hat.
func TestAgentRenewEndToEnd(t *testing.T) {
	ia := startInviteAgent(t, optimisticLocking)
	old := ia.redeem(t)
	oldCl := ia.pulseClient(t, old)
	get := func(cl kubepulsev1.PulseServiceClient) error {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := cl.GetPulse(c, &kubepulsev1.GetPulseRequest{})
		return err
	}
	var err error
	if !waitFor(10*time.Second, func() bool { err = get(oldCl); return err == nil }) {
		t.Fatalf("redeemed device does not get the pulse: %v", err)
	}
	redeemed := ia.status(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	oldStream, err := oldCl.WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldStream.Recv(); err != nil {
		t.Fatal(err)
	}

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer rcancel()
	if _, err := oldCl.RenewDevice(rctx, &kubepulsev1.RenewDeviceRequest{CsrDer: csr}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("renewal right after redeeming (30 days left): want FailedPrecondition, got %v", err)
	}
	ia.clockOffset.Store(int64(10*24*time.Hour + time.Hour))
	resp, err := oldCl.RenewDevice(rctx, &kubepulsev1.RenewDeviceRequest{CsrDer: csr})
	if err != nil {
		t.Fatalf("RenewDevice: %v", err)
	}
	leaf, err := x509.ParseCertificate(resp.CertificateChainDer[0])
	if err != nil {
		t.Fatal(err)
	}
	renewed := tls.Certificate{Certificate: resp.CertificateChainDer, PrivateKey: key, Leaf: leaf}
	st := ia.status(t)
	if st["pendingCertSHA256"] != leafSHA256(renewed) || st["certSHA256"] != leafSHA256(old) {
		t.Fatalf("after renewal the cluster must hold the new certificate as pending only: %v", st)
	}
	if err := get(oldCl); err != nil {
		t.Fatalf("old certificate must keep working before the new one is used: %v", err)
	}

	newCl := ia.pulseClient(t, renewed)
	// The store sees the pending fingerprint only once its watch delivers
	// the renewal. With the clock 10 days ahead the new certificate is not
	// "fresh", so each refusal until then is revoked and counts as a failed
	// attempt (10 per minute lock the certificate out): at most 9 attempts,
	// 1 s apart.
	attempts := 0
	if !waitForEvery(8500*time.Millisecond, time.Second, func() bool {
		attempts++
		err = get(newCl)
		return err == nil
	}) {
		t.Fatalf("renewed certificate is not accepted after %d attempts: %v", attempts, err)
	}
	st = ia.status(t)
	if st["certSHA256"] != leafSHA256(renewed) || st["pendingCertSHA256"] != nil ||
		st["certNotAfter"] != leaf.NotAfter.UTC().Format(time.RFC3339) {
		t.Fatalf("first use must promote the new certificate: %v", st)
	}
	if st["redeemedAt"] != redeemed["redeemedAt"] || st["deviceID"] != redeemed["deviceID"] {
		t.Fatalf("renewal must not touch redeemedAt or deviceID: %v -> %v", redeemed, st)
	}

	for err == nil {
		_, err = oldStream.Recv()
	}
	if status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "revoked" {
		t.Fatalf("old certificate's stream: want PermissionDenied 'revoked', got %v", err)
	}
	if !waitForEvery(10*time.Second, 200*time.Millisecond, func() bool {
		err = get(oldCl)
		return status.Code(err) == codes.PermissionDenied
	}) || status.Convert(err).Message() != "revoked" {
		t.Fatalf("old certificate after promotion: want PermissionDenied 'revoked', got %v", err)
	}
	if err := get(newCl); err != nil {
		t.Fatalf("new certificate must keep working: %v", err)
	}
}

// waitForEvery is waitFor with a chosen poll interval.
func waitForEvery(timeout, every time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(every)
	}
	return cond()
}
