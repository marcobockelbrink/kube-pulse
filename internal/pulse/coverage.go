package pulse

import (
	"time"

	corev1 "k8s.io/api/core/v1"
)

// PeersSince returns the earliest start of the first container among the
// pods whose Ready condition is True. It returns the zero time if no such
// pod has a running container.
func PeersSince(pods []corev1.Pod) time.Time {
	var earliest time.Time
	for i := range pods {
		p := &pods[i]
		if !podReady(p) || len(p.Status.ContainerStatuses) == 0 {
			continue
		}
		run := p.Status.ContainerStatuses[0].State.Running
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
