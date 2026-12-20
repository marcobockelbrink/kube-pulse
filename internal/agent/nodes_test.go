package agent

import (
	"bytes"
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubemobadmin/kube-pulse/internal/config"
)

func watchedNode(name string, taint bool) *corev1.Node {
	n := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name),
			CreationTimestamp: metav1.NewTime(time.Now().Add(-48 * time.Hour))},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
	}
	if taint {
		n.Spec.Taints = []corev1.Taint{{Key: "ToBeDeletedByClusterAutoscaler", Effect: corev1.TaintEffectNoSchedule}}
	}
	return n
}

// Verhalten: Wird ein Node zwischen zwei Runden markiert und gelöscht, meldet
// der Agent ein geplantes Entfernen (Autoscaler), keinen Verlust.
func TestAgentNodeTaintedThenDeletedIsRemovedNotLost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cs := fake.NewSimpleClientset(watchedNode("a", false), watchedNode("n", false))
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	a.watchNodes(ctx)

	// Round 1 once the watch has synced: no statement about changes.
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.collect(ctx)
		if a.nodes.Synced() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("node watch did not sync")
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.collect(ctx)
	if p, _ := a.store.Get(); len(p.NodeChanges) != 0 || len(p.LostNodes) != 0 {
		t.Fatalf("before change: %+v %+v", p.NodeChanges, p.LostNodes)
	}

	// Taint and delete, both before the next round.
	if _, err := cs.CoreV1().Nodes().Update(ctx, watchedNode("n", true), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := cs.CoreV1().Nodes().Delete(ctx, "n", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	for deadline = time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		a.collect(ctx)
		p, _ := a.store.Get()
		if len(p.LostNodes) != 0 {
			t.Fatalf("planned removal reported as lost: %+v", p.LostNodes)
		}
		for _, c := range p.NodeChanges {
			if c.Kind == "lost" {
				t.Fatalf("lost change: %+v", c)
			}
			if c.Kind == "removed" && c.Name == "n" {
				if c.Reason != "autoscaler" {
					t.Fatalf("reason %q", c.Reason)
				}
				return
			}
		}
	}
	t.Fatal("no removed change")
}
