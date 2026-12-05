package agent

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestCollectPulse(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "c", Namespace: "kube-system"}, Status: corev1.PodStatus{Phase: corev1.PodPending}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "kube-system"}, Status: corev1.PodStatus{Phase: corev1.PodFailed}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "e", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n2"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}}},
	)

	p, err := collectPulse(context.Background(), cs)
	if err != nil {
		t.Fatalf("collectPulse: %v", err)
	}
	if p.PodsTotal != 5 || p.PodsRunning != 2 || p.PodsPending != 1 || p.PodsFailed != 1 || p.PodsSucceeded != 1 || p.PodsUnknown != 0 {
		t.Errorf("unexpected pod counts: %+v", p)
	}
	if p.NodesTotal != 2 || p.NodesReady != 1 {
		t.Errorf("unexpected node counts: %+v", p)
	}
	if p.Timestamp.IsZero() {
		t.Error("timestamp not set")
	}
}
