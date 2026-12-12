package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

// oidcAgent is a running agent without invitations whose fake cluster
// signals when the agent's revocation watch is registered.
type oidcAgent struct {
	sec     *testSecurity
	dyn     *dynfake.FakeDynamicClient
	addr    string
	watched chan struct{}
}

func startOIDCAgent(t *testing.T) *oidcAgent {
	t.Helper()
	oa := &oidcAgent{dyn: newDynamic(), addr: freeAddr(t), watched: make(chan struct{})}
	var once bool
	oa.dyn.PrependWatchReactor("revocations", func(act clienttesting.Action) (bool, watch.Interface, error) {
		w, err := oa.dyn.Tracker().Watch(invite.RevocationsGVR, act.GetNamespace())
		if err == nil && !once {
			once = true
			close(oa.watched)
		}
		return true, w, err
	})
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: oa.addr,
		PodNamespace: "kube-pulse"})
	oa.sec = sec
	a.dyn = oa.dyn
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-oa.watched:
	case <-time.After(5 * time.Second):
		t.Fatal("agent never watched revocations")
	}
	return oa
}

// client dials with an OIDC device certificate of alice and her token.
func (oa *oidcAgent) client(t *testing.T) (kubepulsev1.PulseServiceClient, context.Context, tls.Certificate) {
	t.Helper()
	cert := oa.sec.pki.ClientCert(t, "kc", "alice")
	conn, err := grpc.NewClient(oa.addr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs: oa.sec.pki.ServerCAPool(), ServerName: "localhost", Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13,
	})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	tok := oa.sec.idp.Token(t, map[string]any{"sub": "alice", "aud": "kube-pulse",
		"cnf": map[string]any{"jkt": auth.ThumbprintP256(cert.Leaf.PublicKey.(*ecdsa.PublicKey))}})
	return kubepulsev1.NewPulseServiceClient(conn), metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+tok), cert
}

func (oa *oidcAgent) revoke(t *testing.T, cert tls.Certificate) {
	t.Helper()
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Revocation",
		"metadata": map[string]any{"name": "rev-x", "namespace": "kube-pulse"},
		"spec": map[string]any{"serial": cert.Leaf.SerialNumber.Text(16),
			"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)},
	}}
	if _, err := oa.dyn.Resource(invite.RevocationsGVR).Namespace("kube-pulse").Create(context.Background(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func isRevoked(err error) bool {
	return status.Code(err) == codes.PermissionDenied && status.Convert(err).Message() == "revoked"
}

// Verhalten (Ende zu Ende im Prozess): Legt jemand im Cluster eine
// Revocation für die Seriennummer eines OIDC-Geräts an, lehnt der Agent den
// nächsten Aufruf dieses Zertifikats mit PermissionDenied „revoked“ ab,
// obwohl Token und RBAC stimmen und der Aufruf davor zwischengespeichert war.
func TestAgentRevocationDeniesNextCall(t *testing.T) {
	oa := startOIDCAgent(t)
	cl, ctx, cert := oa.client(t)
	var err error
	if !waitFor(5*time.Second, func() bool {
		c, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err = cl.GetPulse(c, &kubepulsev1.GetPulseRequest{})
		return err == nil
	}) {
		t.Fatalf("device does not get the pulse: %v", err)
	}
	oa.revoke(t, cert)
	if !waitFor(5*time.Second, func() bool {
		c, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err = cl.GetPulse(c, &kubepulsev1.GetPulseRequest{})
		return isRevoked(err)
	}) {
		t.Fatalf("expected PermissionDenied 'revoked' after the revocation, got %v", err)
	}
}

// Verhalten (Ende zu Ende im Prozess): Ein offener Stream eines OIDC-Geräts
// endet sofort, wenn seine Seriennummer gesperrt wird (Store → OnRevoke →
// EndSerial), nicht erst bei der Nachprüfung nach 5 Minuten.
func TestRevokedSerialEndsOpenStream(t *testing.T) {
	oa := startOIDCAgent(t)
	cl, ctx, cert := oa.client(t)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
		t.Fatalf("device does not get a stream: %v", err)
	}
	oa.revoke(t, cert)
	for err == nil {
		_, err = stream.Recv()
	}
	if !isRevoked(err) {
		t.Fatalf("expected PermissionDenied 'revoked' on the open stream, got %v", err)
	}
}

// warnFor runs the revocation warning over a real store whose list answers
// with err and returns the log once want appears.
// The grace period outlasts the reflector's retry, so an absent CRD is
// confirmed (two NotFound) when the warning fires, as with the default 30s.
func warnFor(t *testing.T, err error, want string) string {
	t.Helper()
	a, buf := warnAgent(t, 4*time.Second, time.Hour)
	dyn := newDynamic()
	dyn.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.warnRevocationsUnreadable(ctx, invite.NewRevocations(ctx, dyn, "kube-pulse", time.Now))
	if !waitFor(8*time.Second, func() bool { return strings.Contains(buf.String(), want) }) {
		t.Fatalf("no warning %q:\n%s", want, buf.String())
	}
	return buf.String()
}

// Verhalten: Fehlt die Revocation-CRD (nach helm upgrade), warnt der Agent
// nach der Schonfrist eigens: Sperren greifen erst, wenn die CRD installiert
// ist.
func TestRevocationsUnreadableWarns(t *testing.T) {
	logs := warnFor(t, apierrors.NewNotFound(invite.RevocationsGVR.GroupResource(), ""), "device revocations not enforced")
	for _, want := range []string{"Revocation CRD is not installed", "level=WARN", "namespace=kube-pulse"} {
		if !strings.Contains(logs, want) {
			t.Errorf("warning misses %q:\n%s", want, logs)
		}
	}
}

// Verhalten: Darf der Agent Revocations nicht lesen (Forbidden), lautet die
// Warnung anders: Role prüfen, alle Aufrufe sind bis dahin nicht verfügbar.
func TestRevocationsForbiddenWarns(t *testing.T) {
	logs := warnFor(t, apierrors.NewForbidden(invite.RevocationsGVR.GroupResource(), "", errors.New("no role")), "device revocations unavailable")
	for _, want := range []string{"Role", "refused as unavailable"} {
		if !strings.Contains(logs, want) {
			t.Errorf("warning misses %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "not enforced") {
		t.Errorf("Forbidden must not read as an absent CRD:\n%s", logs)
	}
}

// Verhalten: Ohne den eigenen Namespace (POD_NAMESPACE) startet der Agent
// nicht: ohne ihn gäbe es keine Gerätesperren.
func TestAgentWithoutNamespaceRefusesToStart(t *testing.T) {
	a, _ := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: time.Second, GRPCAddr: freeAddr(t)})
	a.cfg.PodNamespace = ""
	if err := runQuick(t, a); err == nil || !strings.Contains(err.Error(), "POD_NAMESPACE") || !strings.Contains(err.Error(), "revocation") {
		t.Fatalf("expected a startup error naming POD_NAMESPACE and revocations, got %v", err)
	}
}

// Verhalten: Hängt das erste Listen der Revocations, wartet der Agent nur
// begrenzt, bedient dann und antwortet Unavailable, bis die Sperren bekannt
// sind.
func TestAgentServesUnavailableWhileRevocationsUnknown(t *testing.T) {
	dyn := newDynamic()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	dyn.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		<-release
		return true, nil, errors.New("test ended")
	})
	addr := freeAddr(t)
	a, sec := newTestAgent(t, fake.NewSimpleClientset(), config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: addr})
	a.dyn = dyn
	a.revocationsWait = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	// Wait until the agent has collected a pulse, so an Unavailable can
	// only come from the revocation gate, not from "no pulse collected yet".
	if !waitFor(5*time.Second, func() bool { _, ok := a.store.Get(); return ok }) {
		t.Fatal("agent collected no pulse")
	}
	cl, cctx := sec.client(t, addr)
	var err error
	if !waitFor(5*time.Second, func() bool {
		c, cancel := context.WithTimeout(cctx, time.Second)
		defer cancel()
		_, err = cl.GetPulse(c, &kubepulsev1.GetPulseRequest{})
		return status.Code(err) == codes.Unavailable
	}) {
		t.Fatalf("expected Unavailable while revocations are unknown, got %v", err)
	}
	if msg := status.Convert(err).Message(); msg != "authentication temporarily unavailable, try again later" {
		t.Fatalf("Unavailable must come from the authentication gate, got %q", msg)
	}
}
