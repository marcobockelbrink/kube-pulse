package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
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

// Verhalten: Lassen sich Revocations nicht lesen (CRD fehlt nach helm
// upgrade), warnt der Agent nach der Schonfrist, mit Hinweis auf CRD und
// Role und darauf, dass Sperren bis dahin nicht greifen.
func TestRevocationsUnreadableWarns(t *testing.T) {
	a, buf := warnAgent(t, 50*time.Millisecond, time.Hour)
	dyn := newDynamic()
	dyn.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(invite.RevocationsGVR.GroupResource(), "")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.warnRevocationsUnreadable(ctx, invite.NewRevocations(ctx, dyn, "kube-pulse", time.Now))
	const msg = "device revocations unavailable"
	if !waitFor(3*time.Second, func() bool { return strings.Contains(buf.String(), msg) }) {
		t.Fatal("no warning although revocations cannot be listed")
	}
	for _, want := range []string{"Revocation CRD", "Role", "not blocked", "namespace=kube-pulse"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("warning misses %q:\n%s", want, buf.String())
		}
	}
}
