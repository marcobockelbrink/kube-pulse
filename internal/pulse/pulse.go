package pulse

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

// Status is the traffic-light state of a cluster. The values match the proto enum.
type Status int

const (
	StatusGreen  Status = 1
	StatusYellow Status = 2
	StatusRed    Status = 3
)

const (
	// MaxListed caps the number of listed not-ready nodes, crashing pods and
	// other problem lists.
	MaxListed = 20
	// maxNameLen is the Kubernetes object name limit.
	maxNameLen = 253
	// maxReasonLen caps free-text reasons coming from the cluster.
	maxReasonLen = 64
	// maxVersionLen caps version strings coming from the cluster.
	maxVersionLen = 64
	// maxOSImageLen caps the OS image name of a node.
	maxOSImageLen = 96
	// StuckAfter is how long a pod may fail to start before it counts as
	// stuck: a normal rollout must not turn the light yellow.
	StuckAfter = 5 * time.Minute
)

// ReasonUnschedulable is the reason of a stuck pod that fits on no node; all
// other reasons are container waiting reasons (see stuckWaiting).
const ReasonUnschedulable = "Unschedulable"

// stuckWaiting lists the container waiting reasons that mean "does not
// start". ContainerCreating only counts for a pod that never started (a
// missing volume shows up as nothing else).
var stuckWaiting = map[string]bool{
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"ErrImageNeverPull":          true,
	"InvalidImageName":           true,
	"CreateContainerConfigError": true,
	"CreateContainerError":       true,
	"RunContainerError":          true,
	"ContainerCreating":          true,
}

// Options tune a collection round.
type Options struct {
	// HideImages leaves container images out of the pulse.
	HideImages bool
	// Now replaces time.Now (tests).
	Now func() time.Time
	// NodeUsage reads the current usage per node name from the metrics API;
	// nil leaves the usage out.
	NodeUsage func(context.Context) (map[string]NodeUsage, error)
	// UsageTimeout bounds NodeUsage (default DefaultUsageTimeout).
	UsageTimeout time.Duration
	// Rollouts times waiting StatefulSets and DaemonSets across rounds; nil
	// uses a fresh clock for this call only, so only Deployments can be
	// stuck then.
	Rollouts *RolloutClock
	// NodeGrace returns the current join and maintenance periods; nil uses
	// DefaultNodeGrace.
	NodeGrace func() NodeGrace
	// Nodes follows the nodes through a watch (see NodeTracker.Watch) to find
	// vanished and joined nodes; nil reports none.
	Nodes *NodeTracker
}

// NotReadyNode is a node whose Ready condition is not True.
type NotReadyNode struct {
	Name string
	// Since is the start of the outage (see NodeTracker.outageStart).
	Since  time.Time
	Reason string
	State  NodeState
}

// CrashingPod is a pod with a crash-looping container (see crashLooping).
type CrashingPod struct {
	Namespace string
	Name      string
	Restarts  int
	Since     time.Time
	// Details of the first crashing container (init containers first).
	// Reason is the termination reason (e.g. OOMKilled, Error), never the
	// free-text termination message: applications write secrets there.
	Reason      string
	ExitCode    int
	HasExitCode bool
	Container   string
	Image       string
	// Rollout is the name of the stuck rollout in the same namespace whose
	// new pod this is, or "".
	Rollout string
}

// StuckPod is a pod that has not been able to start for StuckAfter: it fits
// on no node, or a container waits with one of the stuckWaiting reasons.
type StuckPod struct {
	Namespace string
	Name      string
	Reason    string
	Container string
	Image     string
	Since     time.Time
}

// NodeNotice is a node that works but needs attention. It never changes the
// traffic light.
type NodeNotice struct {
	Name           string
	MemoryPressure bool
	DiskPressure   bool
	PIDPressure    bool
	Unschedulable  bool
}

// CVEState says whether the CVE check of a pulse has a result.
type CVEState int

const (
	// CVENoPush: push is not set up, so the agent has no CVE list.
	CVENoPush CVEState = 1
	// CVEPending: push is set up, the first list has not arrived yet.
	CVEPending CVEState = 2
	// CVEOK: the versions were matched against a list.
	CVEOK CVEState = 3
)

// CVECheck is the result of matching the cluster's Kubernetes versions
// against the relay's CVE list.
type CVECheck struct {
	State CVEState
	// ListTime is the time stamp of the list (zero without a list). It
	// stays when a later fetch fails, so the app can tell a stale list.
	ListTime time.Time
	// Findings is fresh for every pulse (never shared between pulses).
	Findings []cve.Finding
}

// ClusterInfo is what the agent knows about the version of the cluster beyond
// the nodes. NewerPatch and SupportEnds are zero without a release list or if
// the version is not in it.
type ClusterInfo struct {
	APIServer   string // raw version, empty if unknown
	NewerPatch  string
	SupportEnds time.Time
	Managed     bool
	ListTime    time.Time // when the release list was built, zero without one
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
	// NodesJoining and NodesMaintenance count the nodes that are not ready
	// but within their grace period (see NodeState).
	NodesJoining     int
	NodesMaintenance int
	// PlatformUpdate is the rolling platform update that is running, nil if
	// there is none. It never changes Status.
	PlatformUpdate *PlatformUpdate

	Status        Status
	NotReadyNodes []NotReadyNode
	// LostNodes are nodes that vanished unplanned less than 24 h ago,
	// LostWithdrawn those 24 to 48 h ago, NodeChanges the changes of this
	// round only. Agent-internal: they reach the app through notices and
	// events.
	LostNodes     []LostNode
	LostWithdrawn []LostNode
	// NodesSynced: the node tracker has a base to compare against, so empty
	// LostNodes mean "nothing lost" (false: no statement, e.g. first round or
	// no watch).
	NodesSynced  bool
	NodeChanges  []NodeChange
	CrashingPods []CrashingPod
	PodsCrashing int
	// At most MaxListed entries, longest stuck first; PodsStuck is the full number.
	StuckPods []StuckPod
	PodsStuck int
	// At most MaxListed entries by name; NodesNoticed is the full number.
	NodeNotices  []NodeNotice
	NodesNoticed int

	// Resources of the whole cluster and of at most MaxListed nodes, most
	// loaded first.
	Resources     Resources
	NodeResources []NodeResources
	// KubeletVersions counts the nodes per raw kubelet version; built fresh
	// for every pulse and only read afterwards.
	KubeletVersions map[string]int
	// Systems counts the nodes per OS image, like KubeletVersions.
	Systems map[string]int
	// ClusterInfo is set by the agent after the collection (zero from
	// CollectWith).
	ClusterInfo ClusterInfo
	// CVE is set by the agent after the collection (zero from CollectWith).
	CVE CVECheck
	// Certs is set by the agent after the collection (zero from CollectWith).
	Certs CertCheck
	// NodeNames lists every node of the round. It is for the agent only
	// and is never sent.
	NodeNames []string

	// UsageError is why the usage is missing although Options.NodeUsage was
	// set. It is for the agent's log and is never sent.
	UsageError error

	// At most MaxListed entries, longest stuck first; RolloutsStuck is the
	// full number.
	StuckRollouts []StuckRollout
	RolloutsStuck int
	// RolloutError is why the rollouts are missing (e.g. an older chart
	// without the RBAC rule). It is for the agent's log and is never sent.
	RolloutError error
}

// Truncate is truncate for cluster-supplied text outside this package.
func Truncate(s string, max int) string { return truncate(s, max) }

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
			last := cs.LastTerminationState.Terminated
			if terminated {
				last = term
			}
			if last != nil {
				c.Since = last.FinishedAt.Time
				c.Reason = truncate(last.Reason, maxReasonLen)
				c.ExitCode = int(last.ExitCode)
				c.HasExitCode = true
			}
			c.Container = truncate(cs.Name, maxNameLen)
			c.Image = truncate(cs.Image, maxNameLen)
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

// stuck reports whether a pod has failed to start for StuckAfter. Pods being
// deleted, finished pods and pods held back on purpose (scheduling gates) do
// not count. Waiting states carry no timestamp, so Since is the latest of:
// creation, scheduling, the end of the init phase (for a regular container)
// and the last termination of that container. A long-running init container
// therefore never makes the pod stuck the moment it finishes.
func stuck(pod *corev1.Pod, now time.Time) (StuckPod, bool) {
	if pod.DeletionTimestamp != nil {
		return StuckPod{}, false
	}
	if pod.Status.Phase != corev1.PodPending && pod.Status.Phase != corev1.PodRunning {
		return StuckPod{}, false
	}
	s := StuckPod{Since: pod.CreationTimestamp.Time}
	found := false
	for _, cond := range pod.Status.Conditions {
		if cond.Type != corev1.PodScheduled {
			continue
		}
		if cond.LastTransitionTime.After(s.Since) {
			s.Since = cond.LastTransitionTime.Time
		}
		if cond.Status == corev1.ConditionFalse && cond.Reason == corev1.PodReasonUnschedulable {
			s.Reason = ReasonUnschedulable
			found = true
		}
	}
	if !found {
		// End of the init phase: the Initialized condition and the last init
		// container to finish, whichever is later.
		initDone := time.Time{}
		for _, cond := range pod.Status.Conditions {
			if cond.Type == corev1.PodInitialized && cond.Status == corev1.ConditionTrue {
				initDone = cond.LastTransitionTime.Time
			}
		}
		for _, cs := range pod.Status.InitContainerStatuses {
			if t := cs.State.Terminated; t != nil && t.FinishedAt.After(initDone) {
				initDone = t.FinishedAt.Time
			}
		}
		inits := len(pod.Status.InitContainerStatuses)
		statuses := append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
		for i, cs := range statuses {
			w := cs.State.Waiting
			if w == nil || !stuckWaiting[w.Reason] {
				continue
			}
			if w.Reason == "ContainerCreating" && pod.Status.Phase != corev1.PodPending {
				continue
			}
			if i >= inits && initDone.After(s.Since) {
				s.Since = initDone
			}
			if t := cs.LastTerminationState.Terminated; t != nil && t.FinishedAt.After(s.Since) {
				s.Since = t.FinishedAt.Time
			}
			s.Reason = w.Reason
			s.Container = truncate(cs.Name, maxNameLen)
			s.Image = truncate(cs.Image, maxNameLen)
			found = true
			break
		}
	}
	if !found || now.Sub(s.Since) < StuckAfter {
		return StuckPod{}, false
	}
	s.Namespace = truncate(pod.Namespace, maxNameLen)
	s.Name = truncate(pod.Name, maxNameLen)
	return s, true
}

// notice reports what needs attention on a node (see NodeNotice).
func notice(node *corev1.Node) (NodeNotice, bool) {
	n := NodeNotice{Unschedulable: node.Spec.Unschedulable}
	for _, c := range node.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case corev1.NodeMemoryPressure:
			n.MemoryPressure = true
		case corev1.NodeDiskPressure:
			n.DiskPressure = true
		case corev1.NodePIDPressure:
			n.PIDPressure = true
		}
	}
	if n == (NodeNotice{}) {
		return NodeNotice{}, false
	}
	n.Name = truncate(node.Name, maxNameLen)
	return n, true
}

// Collect lists pods and nodes across all namespaces and summarizes them.
func Collect(ctx context.Context, cs kubernetes.Interface) (Pulse, error) {
	return CollectWith(ctx, cs, Options{})
}

// CollectWith is Collect with options.
func CollectWith(ctx context.Context, cs kubernetes.Interface, opts Options) (Pulse, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	// Buffered and bounded by its own timeout: if a list below fails, the
	// reader finishes on its own and its result is dropped.
	usage := startUsage(ctx, opts)
	pods, err := cs.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return Pulse{}, err
	}
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Pulse{}, err
	}
	grace := DefaultNodeGrace
	if opts.NodeGrace != nil {
		grace = opts.NodeGrace()
	}

	p := Pulse{Timestamp: now(), PodsTotal: len(pods.Items), NodesTotal: len(nodes.Items),
		KubeletVersions: map[string]int{}, Systems: map[string]int{}}
	// UIDs of p.CrashingPods, index for index (the UID is never sent).
	var crashUIDs []types.UID
	// Full names of the nodes that are not ready (NotReadyNodes truncates).
	notReady := make(map[string]bool)
	// Not ready nodes that are neither joining nor in maintenance.
	redNodes := 0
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
			if opts.HideImages {
				c.Image = ""
			}
			p.CrashingPods = append(p.CrashingPods, c)
			crashUIDs = append(crashUIDs, pod.UID)
		} else if s, ok := stuck(pod, p.Timestamp); ok {
			p.PodsStuck++
			if opts.HideImages {
				s.Image = ""
			}
			p.StuckPods = append(p.StuckPods, s)
		}
	}
	for i := range nodes.Items {
		node := nodes.Items[i]
		p.NodeNames = append(p.NodeNames, node.Name)
		if v := truncate(node.Status.NodeInfo.KubeletVersion, maxVersionLen); v != "" {
			p.KubeletVersions[v]++
		}
		if v := truncate(node.Status.NodeInfo.OSImage, maxOSImageLen); v != "" {
			p.Systems[v]++
		}
		if n, ok := notice(&node); ok {
			p.NodesNoticed++
			p.NodeNotices = append(p.NodeNotices, n)
		}
		cond, _ := readyCondition(&node)
		if nodeReady(&node) {
			p.NodesReady++
			continue
		}
		notReady[node.Name] = true
		// since is only shown; the colour does not depend on it.
		since := cond.LastTransitionTime.Time
		var plannedSince time.Time
		if opts.Nodes != nil {
			since = opts.Nodes.outageStart(&node)
			plannedSince = opts.Nodes.plannedSince(&node)
		}
		state := nodeState(&node, plannedSince, cond.LastTransitionTime.Time, p.Timestamp, grace)
		switch state {
		case NodeJoining:
			p.NodesJoining++
		case NodeMaintenance:
			p.NodesMaintenance++
		default:
			redNodes++
		}
		p.NotReadyNodes = append(p.NotReadyNodes, NotReadyNode{
			Name:   truncate(node.Name, maxNameLen),
			Since:  since,
			Reason: truncate(cond.Reason, maxReasonLen),
			State:  state,
		})
	}
	if opts.Nodes != nil {
		p.LostNodes, p.LostWithdrawn, p.NodeChanges = opts.Nodes.Drain(p.Timestamp)
		p.NodesSynced = opts.Nodes.Synced()
		p.PlatformUpdate = opts.Nodes.platformUpdate(nodes.Items, p.Timestamp, grace)
	}

	collectResources(&p, pods.Items, nodes.Items, usage)

	clock := opts.Rollouts
	if clock == nil {
		clock = NewRolloutClock()
	}
	// Without the RBAC rule (older chart) the round goes on without rollouts;
	// after a single failed round the last result stands in.
	stuckRollouts, podRollout, err := collectRollouts(ctx, cs, pods.Items, notReady, p.Timestamp, clock)
	if err != nil {
		p.RolloutError = err
		stuckRollouts, podRollout = clock.fallback()
	} else {
		clock.remember(stuckRollouts, podRollout)
	}
	p.StuckRollouts, p.RolloutsStuck = stuckRollouts, len(stuckRollouts)
	for i, uid := range crashUIDs {
		p.CrashingPods[i].Rollout = podRollout[uid]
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
	sort.SliceStable(p.StuckPods, func(i, j int) bool {
		a, b := p.StuckPods[i], p.StuckPods[j]
		if !a.Since.Equal(b.Since) {
			return a.Since.Before(b.Since)
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	if len(p.StuckPods) > MaxListed {
		p.StuckPods = p.StuckPods[:MaxListed]
	}
	sort.SliceStable(p.StuckRollouts, func(i, j int) bool {
		a, b := p.StuckRollouts[i], p.StuckRollouts[j]
		if !a.Since.Equal(b.Since) {
			return a.Since.Before(b.Since)
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Kind < b.Kind
	})
	if len(p.StuckRollouts) > MaxListed {
		p.StuckRollouts = p.StuckRollouts[:MaxListed]
	}
	sort.SliceStable(p.NodeNotices, func(i, j int) bool { return p.NodeNotices[i].Name < p.NodeNotices[j].Name })
	if len(p.NodeNotices) > MaxListed {
		p.NodeNotices = p.NodeNotices[:MaxListed]
	}
	sort.SliceStable(p.NotReadyNodes, func(i, j int) bool { return p.NotReadyNodes[i].Name < p.NotReadyNodes[j].Name })
	if len(p.NotReadyNodes) > MaxListed {
		p.NotReadyNodes = p.NotReadyNodes[:MaxListed]
	}

	switch {
	case p.NodesTotal == 0 || redNodes > 0:
		p.Status = StatusRed
	case p.PodsCrashing > 0 || p.PodsStuck > 0 || p.RolloutsStuck > 0:
		p.Status = StatusYellow
	default:
		p.Status = StatusGreen
	}
	return p, nil
}
