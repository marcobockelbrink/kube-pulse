package pulse

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Status is the traffic-light state of a cluster. The values match the proto enum.
type Status int

const (
	StatusGreen  Status = 1
	StatusYellow Status = 2
	StatusRed    Status = 3
)

const (
	// MaxListed caps the number of listed not-ready nodes and crashing pods.
	MaxListed = 20
	// maxNameLen is the Kubernetes object name limit.
	maxNameLen = 253
	// maxReasonLen caps free-text reasons coming from the cluster.
	maxReasonLen = 64
)

// NotReadyNode is a node whose Ready condition is not True.
type NotReadyNode struct {
	Name   string
	Since  time.Time
	Reason string
}

// CrashingPod is a pod with a crash-looping container (see crashLooping).
type CrashingPod struct {
	Namespace string
	Name      string
	Restarts  int
	Since     time.Time
}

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

	Status        Status
	NotReadyNodes []NotReadyNode
	CrashingPods  []CrashingPod
	PodsCrashing  int
}

// truncate drops non-printable runes (ESC, other control characters,
// newlines) from cluster-supplied text and limits it to max bytes.
func truncate(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	// Runes may still exceed max bytes for multi-byte input; trim to the byte limit.
	for len(string(r)) > max {
		r = r[:len(r)-1]
	}
	return string(r)
}

// crashLooping reports whether a pod counts as crashing: it is Running or
// Pending, its restartPolicy is not Never, and a container (init containers
// included) is either waiting in CrashLoopBackOff or currently terminated with
// a non-zero exit code after at least one restart (between restarts current
// Kubernetes shows state.terminated, not CrashLoopBackOff). Restarts is the
// highest restart count among the crashing containers; Since is the finish
// time of the first such container (init containers first): the current
// termination if it is terminated, else the last termination.
func crashLooping(pod *corev1.Pod) (CrashingPod, bool) {
	if pod.Status.Phase != corev1.PodRunning && pod.Status.Phase != corev1.PodPending {
		return CrashingPod{}, false
	}
	if pod.Spec.RestartPolicy == corev1.RestartPolicyNever {
		return CrashingPod{}, false
	}
	var c CrashingPod
	found := false
	statuses := append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
	for _, cs := range statuses {
		waiting := cs.State.Waiting != nil && cs.State.Waiting.Reason == "CrashLoopBackOff"
		term := cs.State.Terminated
		terminated := term != nil && term.ExitCode != 0 && cs.RestartCount >= 1
		if !waiting && !terminated {
			continue
		}
		if !found {
			found = true
			if terminated {
				c.Since = term.FinishedAt.Time
			} else if t := cs.LastTerminationState.Terminated; t != nil {
				c.Since = t.FinishedAt.Time
			}
		}
		if int(cs.RestartCount) > c.Restarts {
			c.Restarts = int(cs.RestartCount)
		}
	}
	if !found {
		return CrashingPod{}, false
	}
	c.Namespace = truncate(pod.Namespace, maxNameLen)
	c.Name = truncate(pod.Name, maxNameLen)
	return c, true
}

// Collect lists pods and nodes across all namespaces and summarizes them.
func Collect(ctx context.Context, cs kubernetes.Interface) (Pulse, error) {
	pods, err := cs.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return Pulse{}, err
	}
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Pulse{}, err
	}

	p := Pulse{Timestamp: time.Now(), PodsTotal: len(pods.Items), NodesTotal: len(nodes.Items)}
	for i := range pods.Items {
		pod := &pods.Items[i]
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
		if c, ok := crashLooping(pod); ok {
			p.PodsCrashing++
			p.CrashingPods = append(p.CrashingPods, c)
		}
	}
	for _, node := range nodes.Items {
		ready := false
		var cond corev1.NodeCondition
		for _, c := range node.Status.Conditions {
			if c.Type == corev1.NodeReady {
				cond = c
				ready = c.Status == corev1.ConditionTrue
				break
			}
		}
		if ready {
			p.NodesReady++
			continue
		}
		p.NotReadyNodes = append(p.NotReadyNodes, NotReadyNode{
			Name:   truncate(node.Name, maxNameLen),
			Since:  cond.LastTransitionTime.Time,
			Reason: truncate(cond.Reason, maxReasonLen),
		})
	}

	sort.SliceStable(p.CrashingPods, func(i, j int) bool {
		a, b := p.CrashingPods[i], p.CrashingPods[j]
		if a.Restarts != b.Restarts {
			return a.Restarts > b.Restarts
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	if len(p.CrashingPods) > MaxListed {
		p.CrashingPods = p.CrashingPods[:MaxListed]
	}
	sort.SliceStable(p.NotReadyNodes, func(i, j int) bool { return p.NotReadyNodes[i].Name < p.NotReadyNodes[j].Name })
	if len(p.NotReadyNodes) > MaxListed {
		p.NotReadyNodes = p.NotReadyNodes[:MaxListed]
	}

	switch {
	case p.NodesTotal == 0 || p.NodesReady < p.NodesTotal:
		p.Status = StatusRed
	case p.PodsCrashing > 0:
		p.Status = StatusYellow
	default:
		p.Status = StatusGreen
	}
	return p, nil
}
