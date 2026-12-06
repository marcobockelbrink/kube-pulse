package agent

import (
	"context"
	"net"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/i18n"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

func TestPulseLoopStoresPulse(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	a := &Agent{
		cfg:    config.Config{PulseInterval: 20 * time.Millisecond},
		logger: newLogger("error"),
		tr:     tr,
		store:  &pulse.Store{},
	}
	a.setClientset(cs)

	ctx, cancel := context.WithCancel(context.Background())
	go a.pulseLoop(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := a.store.Get(); ok && p.PodsTotal == 1 && p.PodsRunning == 1 {
			cancel()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	t.Fatal("pulse was not stored")
}

// newTestAgent builds an Agent with an already connected fake clientset.
func newTestAgent(t *testing.T, cs *fake.Clientset, cfg config.Config) *Agent {
	t.Helper()
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	a := &Agent{
		cfg:    cfg,
		logger: newLogger("error"),
		tr:     tr,
		store:  &pulse.Store{},
	}
	a.setClientset(cs)
	return a
}

// waitFor polls cond until it is true or the timeout expires.
func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// Verhalten: Jede Replika sammelt selbst und braucht dafür keine Lease
// (keine Leader Election, keine Schreibrechte im Cluster).
func TestRunCollectsWithoutLease(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	// pick a free port, then let the agent bind it
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	a := newTestAgent(t, cs, config.Config{PulseInterval: 50 * time.Millisecond, GRPCAddr: addr})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	client := kubepulsev1.NewPulseServiceClient(conn)
	if !waitFor(3*time.Second, func() bool {
		p, err := client.GetPulse(ctx, &kubepulsev1.GetPulseRequest{})
		return err == nil && p.PodsRunning == 1
	}) {
		t.Fatal("replica does not serve its own pulse over gRPC")
	}
	cancel()
	<-done
	for _, act := range cs.Actions() {
		if act.GetVerb() != "list" {
			t.Errorf("agent must only list resources, got %s %s", act.GetVerb(), act.GetResource().Resource)
		}
	}
}

// Verhalten: Ist der gRPC-Port belegt, startet der Agent nicht stillschweigend
// ohne API, sondern Run endet mit einem Fehler.
func TestRunFailsWhenGRPCPortIsTaken(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = busy.Close() }()

	a := newTestAgent(t, fake.NewSimpleClientset(), config.Config{
		PulseInterval: 50 * time.Millisecond,
		GRPCAddr:      busy.Addr().String(),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := a.Run(ctx); err == nil {
		t.Fatal("expected Run to fail because the gRPC port is taken, got nil")
	}
	if ctx.Err() != nil {
		t.Fatal("Run only returned after the timeout; it should fail right away")
	}
}
