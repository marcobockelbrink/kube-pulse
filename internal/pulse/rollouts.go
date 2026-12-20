package pulse

import (
	"context"
	"maps"
	"strconv"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// RolloutStuckAfter is how long a StatefulSet or DaemonSet may wait on the
// same revision or generation before its rollout counts as stuck.
// Deployments use their own progress deadline instead.
const RolloutStuckAfter = 10 * time.Minute

// Reasons of a stuck rollout (wire values).
const (
	// RolloutCrashing: at least one new pod is crash-looping.
	RolloutCrashing = "crashing"
	// RolloutNotReady: new pods exist and at least one is not ready.
	RolloutNotReady = "not_ready"
	// RolloutDeadline: stuck without a finding on the new pods.
	RolloutDeadline = "deadline"
)

// Kinds of a stuck rollout (wire values).
const (
	KindDeployment  = "Deployment"
	KindStatefulSet = "StatefulSet"
	KindDaemonSet   = "DaemonSet"
)

const (
	revisionAnnotation    = "deployment.kubernetes.io/revision"
	revisionHashLabel     = "controller-revision-hash"
	templateGenerationKey = "pod-template-generation"
)

// StuckRollout is a Deployment, StatefulSet or DaemonSet whose rollout does
// not finish. Ready and Updated count the new pods, Restarts sums their
// container restarts, Desired is the wanted number of pods.
type StuckRollout struct {
	Namespace string
	Name      string
	Kind      string
	Reason    string
	Ready     int
	Updated   int
	Desired   int
	Restarts  int
	Since     time.Time
}

// progress holds the counters that grow while a rollout moves on:
// StatefulSet updatedReplicas and readyReplicas, DaemonSet
// updatedNumberScheduled and numberAvailable.
type progress [2]int32

type clockEntry struct {
	revision string
	since    time.Time
	// best is the highest value seen per counter since the last reset, so a
	// pod that flaps between ready and not ready does not count as progress.
	best progress
}

// RolloutClock remembers since when a StatefulSet or DaemonSet has been
// waiting without progress on its current revision or generation, and the
// last successful result for one failed round. It lives in memory only (an
// agent restart starts it over) and is safe for concurrent use.
type RolloutClock struct {
	mu      sync.Mutex
	entries map[string]clockEntry
	// last is the result of the last successful round with its rollout
	// name per new pod UID; failures counts the failed rounds since then.
	last        []StuckRollout
	lastPodRoll map[types.UID]string
	failures    int
}

// NewRolloutClock returns an empty clock.
func NewRolloutClock() *RolloutClock {
	return &RolloutClock{entries: map[string]clockEntry{}}
}

// waitingObject is an object seen waiting in one round.
type waitingObject struct {
	key      string
	revision string
	progress progress
}

// observe records one round: a waiting object keeps its start time while
// its revision is unchanged and none of its progress counters rises above
// its best value; otherwise it starts at now. All other entries (finished,
// deleted, OnDelete) are dropped. It returns the start time per key.
func (c *RolloutClock) observe(waiting []waitingObject, now time.Time) map[string]time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := make(map[string]clockEntry, len(waiting))
	since := make(map[string]time.Time, len(waiting))
	for _, w := range waiting {
		e, ok := c.entries[w.key]
		switch {
		case !ok || e.revision != w.revision:
			e = clockEntry{revision: w.revision, since: now, best: w.progress}
		case w.progress[0] > e.best[0] || w.progress[1] > e.best[1]:
			// Each counter keeps its own best, so counters taking turns
			// going up and down are no progress.
			e.since = now
			e.best = progress{max(e.best[0], w.progress[0]), max(e.best[1], w.progress[1])}
		}
		next[w.key] = e
		since[w.key] = e.since
	}
	c.entries = next
	return since
}

// remember stores the result of a successful round.
func (c *RolloutClock) remember(stuck []StuckRollout, podRollout map[types.UID]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = 0
	c.last = append([]StuckRollout(nil), stuck...)
	c.lastPodRoll = maps.Clone(podRollout)
}

// fallback is the result for a failed round: the last successful result for
// the first failed round in a row (a single API hiccup does not flip the
// light), nothing from the second one on. The rollout name per pod UID
// comes along, so the crashing pods keep their marks.
func (c *RolloutClock) fallback() ([]StuckRollout, map[types.UID]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	if c.failures > 1 {
		c.last, c.lastPodRoll = nil, nil
	}
	return append([]StuckRollout(nil), c.last...), maps.Clone(c.lastPodRoll)
}

// controllerUID is the UID of the object's controller, or "".
func controllerUID(m *metav1.ObjectMeta) types.UID {
	if ref := metav1.GetControllerOfNoCopy(m); ref != nil {
		return ref.UID
	}
	return ""
}

func nonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// ownerKey names a controller by namespace and UID: owner references only
// count within their own namespace (Kubernetes ignores others), so an object
// in another namespace cannot attach itself to a rollout by naming its UID.
type ownerKey struct {
	namespace string
	uid       types.UID
}

// candidate is a rollout that counts as stuck before its new pods are read.
type candidate struct {
	r StuckRollout
	// newPod reports whether a pod controlled by the rollout's controller
	// UID (the new ReplicaSet for a Deployment) is one of the new pods.
	owner  ownerKey
	newPod func(*corev1.Pod) bool
	// namespace and selector of a stuck Deployment (untruncated), to list
	// only its ReplicaSets.
	namespace string
	selector  *metav1.LabelSelector
}

// collectRollouts lists Deployments, ReplicaSets, StatefulSets and
// DaemonSets (list only) and returns the stuck rollouts, unsorted, plus the
// name of the stuck rollout per new pod UID. clock times StatefulSets and
// DaemonSets; on an error its timers are left untouched. notReadyNodes holds
// the names of the nodes whose Ready condition is not True.
func collectRollouts(ctx context.Context, cs kubernetes.Interface, pods []corev1.Pod, notReadyNodes map[string]bool,
	now time.Time, clock *RolloutClock) ([]StuckRollout, map[types.UID]string, error) {
	apps := cs.AppsV1()
	// ResourceVersion "0" lets the API server answer from its watch cache.
	list := metav1.ListOptions{ResourceVersion: "0"}
	deps, err := apps.Deployments(metav1.NamespaceAll).List(ctx, list)
	if err != nil {
		return nil, nil, err
	}
	stss, err := apps.StatefulSets(metav1.NamespaceAll).List(ctx, list)
	if err != nil {
		return nil, nil, err
	}
	dss, err := apps.DaemonSets(metav1.NamespaceAll).List(ctx, list)
	if err != nil {
		return nil, nil, err
	}
	cands := stuckDeployments(deps.Items)
	resolveNewReplicaSets(ctx, cs, cands)

	// Pods per controller UID.
	byOwner := make(map[ownerKey][]*corev1.Pod)
	for i := range pods {
		// A pod being deleted is no longer part of the rollout.
		if pods[i].DeletionTimestamp != nil {
			continue
		}
		if uid := controllerUID(&pods[i].ObjectMeta); uid != "" {
			k := ownerKey{pods[i].Namespace, uid}
			byOwner[k] = append(byOwner[k], &pods[i])
		}
	}

	var waiting []waitingObject
	var timed []candidate
	for i := range stss.Items {
		if c, w, ok := waitingStatefulSet(&stss.Items[i]); ok {
			waiting = append(waiting, w)
			timed = append(timed, c)
		}
	}
	for i := range dss.Items {
		ds := &dss.Items[i]
		if c, w, ok := waitingDaemonSet(ds, byOwner[ownerKey{ds.Namespace, ds.UID}], notReadyNodes); ok {
			waiting = append(waiting, w)
			timed = append(timed, c)
		}
	}
	since := clock.observe(waiting, now)
	for i, c := range timed {
		s := since[waiting[i].key]
		if now.Sub(s) < RolloutStuckAfter {
			continue
		}
		c.r.Since = s
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return nil, nil, nil
	}

	stuck := make([]StuckRollout, 0, len(cands))
	podRollout := make(map[types.UID]string)
	for _, c := range cands {
		r := c.r
		crashing := false
		for _, pod := range byOwner[c.owner] {
			if c.newPod != nil && !c.newPod(pod) {
				continue
			}
			r.Updated++
			if podReady(pod) {
				r.Ready++
			}
			for _, st := range pod.Status.InitContainerStatuses {
				r.Restarts += nonNegative(int(st.RestartCount))
			}
			for _, st := range pod.Status.ContainerStatuses {
				r.Restarts += nonNegative(int(st.RestartCount))
			}
			if _, ok := crashLooping(pod); ok {
				crashing = true
			}
			podRollout[pod.UID] = r.Name
		}
		switch {
		case crashing:
			r.Reason = RolloutCrashing
		case r.Updated > r.Ready:
			r.Reason = RolloutNotReady
		default:
			r.Reason = RolloutDeadline
		}
		stuck = append(stuck, r)
	}
	return stuck, podRollout, nil
}

// resolveNewReplicaSets replaces the owner of each stuck Deployment (its
// UID) with the UID of its newest ReplicaSet, or "" when that stays unknown;
// the reason is then the deadline. ReplicaSets are listed once per namespace
// with stuck Deployments, with the selector if the namespace has only one;
// beyond MaxListed namespaces one cluster-wide list replaces them, so the
// number of requests stays bounded. A failed list is no round error: only
// the new pods of its Deployments stay unknown.
func resolveNewReplicaSets(ctx context.Context, cs kubernetes.Interface, cands []candidate) {
	byNS := make(map[string][]*candidate)
	var order []string
	for i := range cands {
		c := &cands[i]
		if _, ok := byNS[c.namespace]; !ok {
			order = append(order, c.namespace)
		}
		byNS[c.namespace] = append(byNS[c.namespace], c)
	}
	resolve := func(ns, selector string, group []*candidate) {
		// ResourceVersion "0" lets the API server answer from its watch cache.
		rss, err := cs.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{ResourceVersion: "0", LabelSelector: selector})
		newRS := map[ownerKey]types.UID{}
		if err == nil {
			newRS = newestReplicaSets(rss.Items)
		}
		for _, c := range group {
			c.owner = ownerKey{c.namespace, newRS[c.owner]}
		}
	}
	if len(order) > MaxListed {
		all := make([]*candidate, 0, len(cands))
		for i := range cands {
			all = append(all, &cands[i])
		}
		resolve(metav1.NamespaceAll, "", all)
		return
	}
	for _, ns := range order {
		group := byNS[ns]
		selector := ""
		if len(group) == 1 && group[0].selector != nil {
			sel, err := metav1.LabelSelectorAsSelector(group[0].selector)
			if err != nil {
				// The API server rejects such a selector; without one the
				// new pods stay unknown.
				group[0].owner = ownerKey{}
				continue
			}
			selector = sel.String()
		}
		resolve(ns, selector, group)
	}
}

// newestReplicaSets maps a Deployment (namespace + UID) to the UID of its ReplicaSet with
// the highest revision.
func newestReplicaSets(rss []appsv1.ReplicaSet) map[ownerKey]types.UID {
	type newest struct {
		uid      types.UID
		revision int64
	}
	newRS := make(map[ownerKey]newest)
	for i := range rss {
		rs := &rss[i]
		uid := controllerUID(&rs.ObjectMeta)
		if uid == "" {
			continue
		}
		rev, err := strconv.ParseInt(rs.Annotations[revisionAnnotation], 10, 64)
		if err != nil {
			continue
		}
		owner := ownerKey{rs.Namespace, uid}
		if cur, ok := newRS[owner]; !ok || rev > cur.revision {
			newRS[owner] = newest{uid: rs.UID, revision: rev}
		}
	}
	out := make(map[ownerKey]types.UID, len(newRS))
	for dep, rs := range newRS {
		out[dep] = rs.uid
	}
	return out
}

// stuckDeployments returns the Deployments whose progress deadline is
// exceeded and that are not paused. Their owner is the Deployment UID until
// the caller replaces it with the newest ReplicaSet's UID.
func stuckDeployments(deps []appsv1.Deployment) []candidate {
	var out []candidate
	for i := range deps {
		d := &deps[i]
		if d.Spec.Paused {
			continue
		}
		var since time.Time
		exceeded := false
		for _, c := range d.Status.Conditions {
			if c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse && c.Reason == "ProgressDeadlineExceeded" {
				exceeded = true
				since = c.LastTransitionTime.Time
				break
			}
		}
		if !exceeded {
			continue
		}
		desired := 1
		if d.Spec.Replicas != nil {
			desired = nonNegative(int(*d.Spec.Replicas))
		}
		out = append(out, candidate{
			r: StuckRollout{Namespace: truncate(d.Namespace, maxNameLen), Name: truncate(d.Name, maxNameLen),
				Kind: KindDeployment, Desired: desired, Since: since},
			owner:     ownerKey{d.Namespace, d.UID},
			namespace: d.Namespace,
			selector:  d.Spec.Selector,
		})
	}
	return out
}

// waitingStatefulSet reports whether a RollingUpdate StatefulSet whose
// current generation the controller has seen has not finished its rollout;
// the clock decides whether it is stuck.
func waitingStatefulSet(s *appsv1.StatefulSet) (candidate, waitingObject, bool) {
	if s.Spec.UpdateStrategy.Type == appsv1.OnDeleteStatefulSetStrategyType {
		return candidate{}, waitingObject{}, false
	}
	if s.Status.ObservedGeneration != s.Generation {
		return candidate{}, waitingObject{}, false
	}
	replicas := int32(1)
	if s.Spec.Replicas != nil {
		replicas = *s.Spec.Replicas
	}
	var partition int32
	if ru := s.Spec.UpdateStrategy.RollingUpdate; ru != nil && ru.Partition != nil && *ru.Partition > 0 {
		partition = *ru.Partition
	}
	st := s.Status
	behind := st.UpdateRevision != st.CurrentRevision
	if partition > 0 {
		// A staged rollout keeps two revisions on purpose. The controller
		// counts the partition from spec.ordinals.start (position, not
		// ordinal), so the start ordinal does not matter here.
		behind = st.UpdatedReplicas < replicas-min(partition, replicas)
	}
	if !behind && st.ReadyReplicas >= replicas {
		return candidate{}, waitingObject{}, false
	}
	revision := st.UpdateRevision
	c := candidate{
		r: StuckRollout{Namespace: truncate(s.Namespace, maxNameLen), Name: truncate(s.Name, maxNameLen),
			Kind: KindStatefulSet, Desired: nonNegative(int(replicas))},
		owner:  ownerKey{s.Namespace, s.UID},
		newPod: func(p *corev1.Pod) bool { return revision != "" && p.Labels[revisionHashLabel] == revision },
	}
	return c, waitingObject{key: KindStatefulSet + "/" + s.Namespace + "/" + s.Name, revision: revision,
		progress: progress{st.UpdatedReplicas, st.ReadyReplicas}}, true
}

// waitingDaemonSet reports whether a RollingUpdate DaemonSet whose current
// generation the controller has seen has not finished its rollout; the clock
// decides whether it is stuck. pods are the DaemonSet's own pods (not being
// deleted). A DaemonSet whose pods are all scheduled and whose only not-ready
// pods run on not-ready nodes is not waiting: the node already turns the
// light red, and its pods cannot become ready before the node does.
func waitingDaemonSet(d *appsv1.DaemonSet, pods []*corev1.Pod, notReadyNodes map[string]bool) (candidate, waitingObject, bool) {
	if d.Spec.UpdateStrategy.Type == appsv1.OnDeleteDaemonSetStrategyType {
		return candidate{}, waitingObject{}, false
	}
	st := d.Status
	if st.ObservedGeneration != d.Generation {
		return candidate{}, waitingObject{}, false
	}
	if st.UpdatedNumberScheduled >= st.DesiredNumberScheduled {
		if st.NumberUnavailable <= 0 || onlyDownNodes(pods, notReadyNodes) {
			return candidate{}, waitingObject{}, false
		}
	}
	generation := strconv.FormatInt(d.Generation, 10)
	c := candidate{
		r: StuckRollout{Namespace: truncate(d.Namespace, maxNameLen), Name: truncate(d.Name, maxNameLen),
			Kind: KindDaemonSet, Desired: nonNegative(int(st.DesiredNumberScheduled))},
		owner:  ownerKey{d.Namespace, d.UID},
		newPod: func(p *corev1.Pod) bool { return p.Labels[templateGenerationKey] == generation },
	}
	return c, waitingObject{key: KindDaemonSet + "/" + d.Namespace + "/" + d.Name, revision: generation,
		progress: progress{st.UpdatedNumberScheduled, st.NumberAvailable}}, true
}

// onlyDownNodes reports whether at least one of pods is not ready and every
// not-ready one runs on a node in notReadyNodes.
func onlyDownNodes(pods []*corev1.Pod, notReadyNodes map[string]bool) bool {
	found := false
	for _, pod := range pods {
		if podReady(pod) {
			continue
		}
		if !notReadyNodes[pod.Spec.NodeName] {
			return false
		}
		found = true
	}
	return found
}
