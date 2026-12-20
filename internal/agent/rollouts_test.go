package agent

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// waitingStatefulSet is a StatefulSet on a new revision whose only new pod
// never becomes ready, plus a ready node.
func waitingStatefulSet() []runtime.Object {
	yes := true
	one := int32(1)
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "db", UID: types.UID("sts-db")},
		Spec: appsv1.StatefulSetSpec{Replicas: &one,
			UpdateStrategy: appsv1.StatefulSetUpdateStrategy{Type: appsv1.RollingUpdateStatefulSetStrategyType}},
		Status: appsv1.StatefulSetStatus{Replicas: 1, CurrentRevision: "db-1", UpdateRevision: "db-2", UpdatedReplicas: 1},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "db-0", UID: types.UID("pod-db-0"),
			Labels: map[string]string{"controller-revision-hash": "db-2"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet",
				Name: sts.Name, UID: sts.UID, Controller: &yes}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}}},
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
	return []runtime.Object{sts, pod, node}
}

// Verhalten: Der Agent behält die Rollout-Uhr über die Runden; ein wartendes
// StatefulSet wird nach 10 Minuten gelb.
func TestCollectKeepsRolloutClockAcrossRounds(t *testing.T) {
	cs := fake.NewSimpleClientset(waitingStatefulSet()...)
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	a.clock = func() time.Time { return now }

	a.collect(context.Background())
	if p, _ := a.store.Get(); p.Status != pulse.StatusGreen || p.RolloutsStuck != 0 {
		t.Fatalf("first round: status %v, stuck %d", p.Status, p.RolloutsStuck)
	}
	now = now.Add(pulse.RolloutStuckAfter)
	a.collect(context.Background())
	p, _ := a.store.Get()
	if p.Status != pulse.StatusYellow || p.RolloutsStuck != 1 || len(p.StuckRollouts) != 1 ||
		p.StuckRollouts[0].Kind != pulse.KindStatefulSet || p.StuckRollouts[0].Name != "db" {
		t.Errorf("after 10 min: status %v, stuck %d: %+v", p.Status, p.RolloutsStuck, p.StuckRollouts)
	}
}

// Verhalten: Fehlt das Leserecht auf apps (altes Chart), warnt der Agent
// einmal statt bei jeder Runde und meldet einmal, wenn es wieder geht.
func TestCollectLogsRolloutErrorOncePerChange(t *testing.T) {
	cs := fake.NewSimpleClientset(waitingStatefulSet()...)
	forbidden := true
	cs.PrependReactor("list", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		if forbidden {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "", fmt.Errorf("no RBAC"))
		}
		return false, nil, nil
	})
	var logs bytes.Buffer
	a := peerAgent(t, cs, config.Config{}, &logs)

	a.collect(context.Background())
	a.collect(context.Background())
	if _, ok := a.store.Get(); !ok {
		t.Fatal("pulse not stored")
	}
	if n := strings.Count(logs.String(), "rollouts not readable"); n != 1 {
		t.Errorf("want one warning over two rounds, got %d:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "level=WARN msg=\"rollouts not readable") {
		t.Errorf("warning must be logged at WARN:\n%s", logs.String())
	}
	forbidden = false
	a.collect(context.Background())
	a.collect(context.Background())
	if n := strings.Count(logs.String(), "rollouts readable again"); n != 1 {
		t.Errorf("want one recovery line, got %d:\n%s", n, logs.String())
	}
}

// Verhalten: Der Agent behält den Node-Beobachter über die Runden; verschwindet
// ein vom Autoscaler markierter Node, steht das im Ereignis-Log und die Ampel
// bleibt grün.
func TestCollectKeepsNodeTrackerAcrossRounds(t *testing.T) {
	ready := []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	keep := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1", UID: "u1"}, Status: corev1.NodeStatus{Conditions: ready}}
	gone := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n2", UID: "u2"},
		Spec:   corev1.NodeSpec{Taints: []corev1.Taint{{Key: "ToBeDeletedByClusterAutoscaler"}}},
		Status: corev1.NodeStatus{Conditions: ready}}
	cs := fake.NewSimpleClientset(keep, gone)
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	start := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	// The watch goroutine reads the clock too.
	var offset atomic.Int64
	a.clock = func() time.Time { return start.Add(time.Duration(offset.Load())) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.watchNodes(ctx)
	for deadline := time.Now().Add(5 * time.Second); !a.nodes.Synced(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("node watch did not sync")
		}
	}

	a.collect(ctx)
	if err := cs.CoreV1().Nodes().Delete(ctx, "n2", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	offset.Store(int64(time.Minute))
	var found bool
	for deadline := time.Now().Add(5 * time.Second); !found && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		a.collect(ctx)
		for _, e := range a.store.History(time.Time{}).Events {
			if e.Node != nil && e.Node.Kind == "removed" && e.Node.Name == "n2" && e.Node.Reason == pulse.NodeLeftAutoscaler {
				found = true
			}
		}
	}
	if p, _ := a.store.Get(); p.Status != pulse.StatusGreen {
		t.Errorf("status %v, want green", p.Status)
	}
	if !found {
		t.Errorf("no removed entry for n2 in %+v", a.store.History(time.Time{}).Events)
	}
}
