package agent

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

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

// newTestAgent builds an Agent with short leader-election timings and an
// already connected fake clientset.
func newTestAgent(t *testing.T, cs *fake.Clientset, cfg config.Config) *Agent {
	t.Helper()
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	a := &Agent{
		cfg:           cfg,
		logger:        newLogger("error"),
		tr:            tr,
		store:         &pulse.Store{},
		leaseDuration: 600 * time.Millisecond,
		renewDeadline: 400 * time.Millisecond,
		retryPeriod:   100 * time.Millisecond,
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

// Verhalten: Verliert eine Replika die Leader-Rolle (z. B. weil die Lease kurz
// nicht erneuert werden konnte), bewirbt sie sich danach wieder und sammelt
// weiter, sobald sie die Lease zurückbekommt.
func TestAgentCampaignsAgainAfterLosingLeadership(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
	)
	var failLeaseUpdates atomic.Bool
	cs.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failLeaseUpdates.Load() {
			return true, nil, errors.New("simulated API outage")
		}
		return false, nil, nil
	})
	a := newTestAgent(t, cs, config.Config{
		PulseInterval:  50 * time.Millisecond,
		GRPCAddr:       "127.0.0.1:0",
		Namespace:      "kube-pulse",
		LeaderElection: true,
		Identity:       "replica-1",
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	lastTimestamp := func() time.Time { p, _ := a.store.Get(); return p.Timestamp }
	if !waitFor(3*time.Second, func() bool { return !lastTimestamp().IsZero() }) {
		t.Fatal("agent never became leader / collected a pulse")
	}

	// Lease kann nicht mehr erneuert werden -> Leader-Rolle geht verloren,
	// die Sammlung stoppt.
	failLeaseUpdates.Store(true)
	var frozen time.Time
	if !waitFor(3*time.Second, func() bool {
		before := lastTimestamp()
		time.Sleep(200 * time.Millisecond)
		frozen = lastTimestamp()
		return before.Equal(frozen)
	}) {
		t.Fatal("agent did not lose leadership while lease updates failed")
	}

	// API wieder erreichbar -> die Replika muss die Lease zurückholen und
	// weiter sammeln.
	failLeaseUpdates.Store(false)
	if !waitFor(3*time.Second, func() bool { return lastTimestamp().After(frozen) }) {
		t.Fatal("agent did not campaign again after losing leadership; no new pulse collected")
	}

	cancel()
	<-done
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
