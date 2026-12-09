package pulse

import (
	"time"

	corev1 "k8s.io/api/core/v1"
)

// AgentContainerName is the name of the agent container in the chart's
// deployment (deploy/helm/kube-pulse/templates/deployment.yaml).
const AgentContainerName = "agent"

// PeersSince returns the earliest start of the agent container among the
// pods whose Ready condition is True. It returns the zero time if no such
// pod has a running container.
func PeersSince(pods []corev1.Pod) time.Time {
	var earliest time.Time
	for i := range pods {
		p := &pods[i]
		if !podReady(p) {
			continue
		}
		var run *corev1.ContainerStateRunning
		for j := range p.Status.ContainerStatuses {
			if cs := &p.Status.ContainerStatuses[j]; cs.Name == AgentContainerName {
				run = cs.State.Running
				break
			}
		}
		if run == nil || run.StartedAt.IsZero() {
			continue
		}
		if t := run.StartedAt.Time; earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	return earliest
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
