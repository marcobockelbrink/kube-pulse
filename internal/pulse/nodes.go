package pulse

import (
	"context"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// NodeState says why a node that is not ready is listed (wire values equal
// the proto enum).
type NodeState int

const (
	NodeNotReady    NodeState = 1
	NodeJoining     NodeState = 2
	NodeMaintenance NodeState = 3
)

// NodeGrace are the periods in which a node that is not ready does not turn
// the traffic light red.
type NodeGrace struct {
	// Join is how long a new node may take to become ready.
	Join time.Duration
	// Maintenance is how long a cordoned or autoscaler-marked node may stay
	// not ready.
	Maintenance time.Duration
}

// DefaultNodeGrace applies when Options.NodeGrace is nil.
var DefaultNodeGrace = NodeGrace{Join: 10 * time.Minute, Maintenance: 30 * time.Minute}

// NodeLeaveReason is how a vanished node is classified.
type NodeLeaveReason string

const (
	NodeLeftAutoscaler  NodeLeaveReason = "autoscaler"
	NodeLeftMaintenance NodeLeaveReason = "maintenance"
	NodeLeftUnplanned   NodeLeaveReason = "unplanned"
)

// LostNode is a node that vanished without being cordoned or marked by an
// autoscaler.
type LostNode struct {
	Name        string
	Created     time.Time
	At          time.Time
	WasReady    bool
	NotReadyFor time.Duration
}

// NodeChange is a change of the node list in one round (event log).
type NodeChange struct {
	// Kind is "lost", "removed" or "joined".
	Kind   string
	Name   string
	Reason NodeLeaveReason
	At     time.Time
}

// Taints that mark a node as being removed by an autoscaler. The soft
// DeletionCandidateOfClusterAutoscaler is no sign of removal: the autoscaler
// also sets it when it ends up not deleting.
var autoscalerTaints = map[string]bool{
	"ToBeDeletedByClusterAutoscaler": true,
	"karpenter.sh/disrupted":         true,
	"karpenter.sh/disruption":        true,
}

const (
	// lostOpenFor is how long a vanished node stays an open finding; after
	// that it is reported as withdrawn for the same time and then forgotten.
	lostOpenFor      = 24 * time.Hour
	lostWithdrawnFor = 24 * time.Hour
)

func hasAutoscalerTaint(n *corev1.Node) bool {
	for _, t := range n.Spec.Taints {
		if autoscalerTaints[t.Key] {
			return true
		}
	}
	return false
}

// leaveReason classifies a node by its last seen state.
func leaveReason(n *corev1.Node) NodeLeaveReason {
	switch {
	case hasAutoscalerTaint(n):
		return NodeLeftAutoscaler
	case n.Spec.Unschedulable:
		return NodeLeftMaintenance
	}
	return NodeLeftUnplanned
}

// readyCondition returns the Ready condition of a node; found is false if
// the node reports none (a node that says nothing is not ready).
func readyCondition(n *corev1.Node) (cond corev1.NodeCondition, found bool) {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c, true
		}
	}
	return corev1.NodeCondition{}, false
}

// nodeReady reports whether the node says it is ready.
func nodeReady(n *corev1.Node) bool {
	c, ok := readyCondition(n)
	return ok && c.Status == corev1.ConditionTrue
}

// nodeState classifies a node that is not ready: joining while it is
// younger than the join period (a creation time in the future, from clock
// skew, counts as age 0), in maintenance while it is cordoned or marked by
// an autoscaler and has been not ready for less than the maintenance period,
// else not ready. The period counts from plannedSince, the start of a planned
// outage (see NodeTracker.plannedSince), which also covers a mark that is gone
// by now; if it is zero, a marked node counts from since. Joining wins over
// maintenance. Unknown times (zero) never count as within grace.
func nodeState(n *corev1.Node, plannedSince, since, now time.Time, g NodeGrace) NodeState {
	created := n.CreationTimestamp.Time
	if !created.IsZero() {
		age := now.Sub(created)
		if age < 0 {
			age = 0
		}
		if age < g.Join {
			return NodeJoining
		}
	}
	if leaveReason(n) == NodeLeftUnplanned || !plannedSince.IsZero() {
		since = plannedSince
	}
	if !since.IsZero() && now.Sub(since) < g.Maintenance {
		return NodeMaintenance
	}
	return NodeNotReady
}

// nodeSnap is what the tracker remembers of a node.
type nodeSnap struct {
	name    string
	created time.Time
	reason  NodeLeaveReason
	ready   bool
	since   time.Time
	// planned: the node is not ready and was cordoned or marked by an
	// autoscaler at some point of this outage or right before it.
	planned bool
	// downSince is the start of the outage. Unlike since it does not move
	// when Ready changes between False and Unknown.
	downSince time.Time
	// cordonDown: the node was cordoned when it stopped being ready. Unlike
	// planned this leaves out autoscaler nodes and nodes that were cordoned
	// only after they had failed; neither is a platform update.
	cordonDown bool
	// cordonSpent: an outage under this cordon has counted. A broken node that
	// stays cordoned and fails again and again is no platform update.
	cordonSpent bool
	// versions are the current ones, before those from before the outage. The
	// new versions show up while the node is still not ready.
	versions, before nodeVersions
	// cordonSeen is when the agent first saw the cordon, zero without one and
	// for autoscaler nodes. Kubernetes times have whole seconds, so it is cut
	// to them to compare with those.
	cordonSeen time.Time
}

func snapOf(n *corev1.Node) nodeSnap {
	s := nodeSnap{name: truncate(n.Name, maxNameLen), created: n.CreationTimestamp.Time, reason: leaveReason(n), versions: versionsOf(n)}
	c, _ := readyCondition(n)
	s.ready = nodeReady(n)
	s.since = c.LastTransitionTime.Time
	return s
}

// NodeTracker follows the nodes of the cluster through a watch and
// classifies nodes that vanish by their last seen state, so a node that is
// tainted and deleted within one pulse round still counts as removed, not
// lost. The event handlers feed it; the pulse round drains it. It keeps no
// statement before the watch has synced (or if it never does, e.g. watch is
// forbidden). It lives in memory only (an agent restart starts it over,
// nodes that vanish meanwhile are not reported) and is safe for concurrent
// use.
type NodeTracker struct {
	mu    sync.Mutex
	clock func() time.Time
	// synced reports whether the initial list has been handled; nil until
	// set, which counts as not synced.
	synced func() bool
	seen   map[string]nodeSnap
	// pending are the changes not yet drained by a round.
	pending []NodeChange
	lost    []LostNode
	upd     updateState
}

// NewNodeTracker returns an empty tracker; now stamps events (nil uses
// time.Now).
func NewNodeTracker(now func() time.Time) *NodeTracker {
	if now == nil {
		now = time.Now
	}
	return &NodeTracker{clock: now, seen: map[string]nodeSnap{},
		upd: updateState{grace: DefaultNodeGrace}}
}

// SetSynced sets the function that tells whether the watch has delivered its
// initial list. Until it returns true, added nodes only build the base and
// deletions and joins are not reported.
func (t *NodeTracker) SetSynced(fn func() bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.synced = fn
}

// Synced reports whether the watch has delivered its initial list.
func (t *NodeTracker) Synced() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.isSynced()
}

func (t *NodeTracker) isSynced() bool { return t.synced != nil && t.synced() }

func nodeKey(n *corev1.Node) string {
	if n.UID != "" {
		return string(n.UID)
	}
	return n.Name + "/" + n.CreationTimestamp.UTC().Format(time.RFC3339)
}

// OnAdd is the informer's add handler.
func (t *NodeTracker) OnAdd(obj any) {
	n, ok := obj.(*corev1.Node)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	k := nodeKey(n)
	snap := snapOf(n)
	old, known := t.seen[k]
	// Talos lifts the cordon seconds before the node is ready again, so the
	// mark is kept until then.
	snap.planned = !snap.ready && (snap.reason != NodeLeftUnplanned ||
		known && (old.planned || old.reason != NodeLeftUnplanned))
	snap.downSince = snap.since
	if known && !old.ready && !old.downSince.IsZero() {
		snap.downSince = old.downSince
	}
	at, synced := t.clock(), t.isSynced()
	if synced {
		t.advanceUpdate(at)
	}
	snap.cordonSpent = old.cordonSpent && (!snap.ready || snap.reason != NodeLeftUnplanned)
	switch {
	case snap.ready || snap.reason == NodeLeftAutoscaler:
	case !known:
		// A node that joins cordoned was never ready; only in the initial list
		// it is one that went down.
		snap.cordonDown = !synced && snap.reason == NodeLeftMaintenance
	case old.ready:
		snap.cordonDown = !old.cordonSpent && !t.upd.beforeEnd(snap.downSince) &&
			(snap.reason == NodeLeftMaintenance || old.reason == NodeLeftMaintenance)
	default:
		snap.cordonDown = old.cordonDown
	}
	if snap.cordonDown {
		snap.cordonSpent = true
	}
	snap.before = snap.versions
	if known && !snap.ready {
		snap.before = old.before
	}
	if snap.reason == NodeLeftMaintenance {
		snap.cordonSeen = old.cordonSeen
		if snap.cordonSeen.IsZero() {
			snap.cordonSeen = at.Truncate(time.Second)
		}
	}
	if !synced {
		t.seen[k] = snap
		return
	}
	if !known {
		t.pending = append(t.pending, NodeChange{Kind: "joined", Name: snap.name, At: at})
	}
	t.seen[k] = snap
	t.updateOnAdd(k, old, known, at)
}

// plannedSince returns the start of the outage of a node that is not ready if
// it was cordoned or marked by an autoscaler during the outage or right
// before it, even if the mark is gone by now; else, and before the watch has
// synced, zero.
func (t *NodeTracker) plannedSince(n *corev1.Node) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, known := t.seen[nodeKey(n)]
	switch {
	case !known || !t.isSynced():
		return time.Time{}
	case s.planned:
		return s.downSince
	case s.ready && s.reason != NodeLeftUnplanned:
		// The watch has not seen the outage yet.
		c, _ := readyCondition(n)
		return c.LastTransitionTime.Time
	}
	return time.Time{}
}

// outageStart returns the start of the outage of a node that is not ready.
// Unlike the transition time of the Ready condition it does not move when
// Ready changes between False and Unknown. Without a synced watch, or if the
// watch has not seen the outage yet, it is that transition time. If the watch
// missed that the node was ready in between, the older start stays.
func (t *NodeTracker) outageStart(n *corev1.Node) time.Time {
	c, _ := readyCondition(n)
	since := c.LastTransitionTime.Time
	t.mu.Lock()
	defer t.mu.Unlock()
	s, known := t.seen[nodeKey(n)]
	if known && t.isSynced() && !s.ready && !s.downSince.IsZero() && s.downSince.Before(since) {
		return s.downSince
	}
	return since
}

// OnUpdate is the informer's update handler. During a relist client-go
// delivers a node that was deleted and recreated under the same name as one
// update from the old to the new object; that is a departure plus a join.
func (t *NodeTracker) OnUpdate(oldObj, obj any) {
	o, okOld := oldObj.(*corev1.Node)
	n, okNew := obj.(*corev1.Node)
	if okOld && okNew && nodeKey(o) != nodeKey(n) {
		t.OnDelete(o)
	}
	t.OnAdd(obj)
}

// OnDelete is the informer's delete handler. The node in the event is the
// last state the watch knew and is newer than the remembered one; a
// DeletedFinalStateUnknown without a usable node falls back to the
// remembered snapshot of the node with that name.
func (t *NodeTracker) OnDelete(obj any) {
	var key string
	if d, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		key, obj = d.Key, d.Obj
	}
	n, _ := obj.(*corev1.Node)
	t.mu.Lock()
	defer t.mu.Unlock()
	var k string
	var old nodeSnap
	var known bool
	if n != nil {
		k = nodeKey(n)
		old, known = t.seen[k]
		if known {
			// The object in the event beats the snapshot.
			cordonSeen := old.cordonSeen
			old = snapOf(n)
			old.cordonSeen = cordonSeen
		}
	} else {
		for sk, sn := range t.seen {
			if key != "" && sn.name == truncate(key, maxNameLen) {
				k, old, known = sk, sn, true
				break
			}
		}
	}
	if !known || !t.isSynced() {
		delete(t.seen, k)
		return
	}
	at := t.clock()
	t.advanceUpdate(at)
	delete(t.seen, k)
	if old.reason == NodeLeftMaintenance {
		t.updateOnDelete(k, old, at)
	}
	t.settleUpdate(at)
	if old.reason != NodeLeftUnplanned {
		t.pending = append(t.pending, NodeChange{Kind: "removed", Name: old.name, Reason: old.reason, At: at})
		return
	}
	l := LostNode{Name: old.name, Created: old.created, At: at, WasReady: old.ready}
	if !old.ready && !old.since.IsZero() && at.After(old.since) {
		l.NotReadyFor = at.Sub(old.since)
	}
	t.lost = append(t.lost, l)
	t.pending = append(t.pending, NodeChange{Kind: "lost", Name: old.name, Reason: NodeLeftUnplanned, At: at})
}

// Drain returns the open and the withdrawn lost nodes at time now plus the
// changes since the last call (each change exactly once). Before the watch
// has synced it says nothing.
func (t *NodeTracker) Drain(now time.Time) (open, withdrawn []LostNode, changes []NodeChange) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.isSynced() {
		return nil, nil, nil
	}
	changes, t.pending = t.pending, nil
	kept := t.lost[:0]
	for _, l := range t.lost {
		age := now.Sub(l.At)
		switch {
		case age < lostOpenFor:
			open = append(open, l)
		case age < lostOpenFor+lostWithdrawnFor:
			withdrawn = append(withdrawn, l)
		default:
			continue
		}
		kept = append(kept, l)
	}
	t.lost = kept
	byTimeThenName := func(l []LostNode) {
		sort.SliceStable(l, func(i, j int) bool {
			if !l[i].At.Equal(l[j].At) {
				return l[i].At.After(l[j].At)
			}
			return l[i].Name < l[j].Name
		})
	}
	byTimeThenName(open)
	byTimeThenName(withdrawn)
	// Stable on the time only: changes of one instant keep their order.
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].At.Before(changes[j].At) })
	return open, withdrawn, changes
}

// Watch starts a node informer that feeds the tracker until ctx is
// cancelled. It needs no more than list and watch on nodes; without them
// the tracker stays silent. An error means the handler could not be
// registered; the caller should log it.
func (t *NodeTracker) Watch(ctx context.Context, cs kubernetes.Interface) error {
	inf := informers.NewSharedInformerFactory(cs, 0).Core().V1().Nodes().Informer()
	if err := inf.SetTransform(trimNode); err != nil {
		return err
	}
	reg, err := inf.AddEventHandler(cache.ResourceEventHandlerFuncs{AddFunc: t.OnAdd, UpdateFunc: t.OnUpdate, DeleteFunc: t.OnDelete})
	if err != nil {
		return err
	}
	t.SetSynced(reg.HasSynced)
	go inf.Run(ctx.Done())
	return nil
}

// trimNode keeps the informer cache small: the image list and the managed
// fields are the bulk of a node and the tracker needs neither. Anything that
// is not a node (a tombstone) passes unchanged.
func trimNode(obj any) (any, error) {
	n, ok := obj.(*corev1.Node)
	if !ok {
		return obj, nil
	}
	n.Status.Images = nil
	n.ManagedFields = nil
	return n, nil
}
