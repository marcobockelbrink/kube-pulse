package agent

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Pulse is one collection round of cluster state.
type Pulse struct {
	Timestamp time.Time

	PodsTotal     int
	PodsRunning   int
	PodsPending   int
	PodsFailed    int
	PodsSucceeded int
	PodsUnknown   int

	NodesTotal int
	NodesReady int
}

// collectPulse lists pods and nodes across all namespaces and summarizes them.
func collectPulse(ctx context.Context, cs kubernetes.Interface) (Pulse, error) {
	pods, err := cs.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return Pulse{}, err
	}
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Pulse{}, err
	}

	p := Pulse{Timestamp: time.Now(), PodsTotal: len(pods.Items), NodesTotal: len(nodes.Items)}
	for _, pod := range pods.Items {
		switch pod.Status.Phase {
		case corev1.PodRunning:
			p.PodsRunning++
		case corev1.PodPending:
			p.PodsPending++
		case corev1.PodFailed:
			p.PodsFailed++
		case corev1.PodSucceeded:
			p.PodsSucceeded++
		default:
			p.PodsUnknown++
		}
	}
	for _, node := range nodes.Items {
		for _, cond := range node.Status.Conditions {
			if cond.Type == corev1.NodeReady && cond.Status == corev1.ConditionTrue {
				p.NodesReady++
				break
			}
		}
	}
	return p, nil
}
