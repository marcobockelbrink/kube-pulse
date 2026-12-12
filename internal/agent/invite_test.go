package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
	"github.com/kubemobadmin/kube-pulse/internal/config"
)

var invitationsGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

func newDynamic(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{invitationsGVR: "InvitationList"}, objs...)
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
