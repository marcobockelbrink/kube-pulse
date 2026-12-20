package pulse

import (
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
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

// nodeState classifies a node that is not ready: joining while it is
// younger than the join period, in maintenance while it is cordoned or marked
// by an autoscaler and has been not ready for less than the maintenance
// period, else not ready. Unknown times (zero) never count as within grace.
func nodeState(n *corev1.Node, since, now time.Time, g NodeGrace) NodeState {
	created := n.CreationTimestamp.Time
	if !created.IsZero() && now.Sub(created) < g.Join {
		return NodeJoining
	}
	if (n.Spec.Unschedulable || hasAutoscalerTaint(n)) && !since.IsZero() && now.Sub(since) < g.Maintenance {
		return NodeMaintenance
	}
	return NodeNotReady
}

// nodeSnap is what the tracker remembers of a node between rounds.
type nodeSnap struct {
	name    string
	created time.Time
	reason  NodeLeaveReason
	ready   bool
	since   time.Time
}

// NodeTracker compares the node list of each round with the one before and
// classifies nodes that vanished by their last seen state. It lives in memory
// only (an agent restart starts it over, nodes that vanish meanwhile are not
// reported) and is safe for concurrent use.
type NodeTracker struct {
	mu sync.Mutex
	// seen is the node list of the last successful round, nil without a base
	// (first round, or a failed node list since).
	seen map[string]nodeSnap
	// lastAt is the time of that round.
	lastAt time.Time
	lost   []LostNode
}

// NewNodeTracker returns an empty tracker.
func NewNodeTracker() *NodeTracker { return &NodeTracker{} }

// listFailed drops the base: after a failed node list the next list is not
// comparable (a node missing from it may only be missing from a partial
// answer, and nothing says what happened in between).
func (t *NodeTracker) listFailed() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen = nil
}

func nodeKey(n *corev1.Node) string {
	if n.UID != "" {
		return string(n.UID)
	}
	return n.Name + "/" + n.CreationTimestamp.UTC().Format(time.RFC3339)
}

// observe takes the node list of a round at time now and returns the open and
// the withdrawn lost nodes plus the changes since the round before.
func (t *NodeTracker) observe(nodes []corev1.Node, now time.Time) (open, withdrawn []LostNode, changes []NodeChange) {
	t.mu.Lock()
	defer t.mu.Unlock()

	cur := make(map[string]nodeSnap, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		snap := nodeSnap{name: truncate(n.Name, maxNameLen), created: n.CreationTimestamp.Time, reason: leaveReason(n)}
		snap.ready = true
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady {
				snap.ready = c.Status == corev1.ConditionTrue
				snap.since = c.LastTransitionTime.Time
				break
			}
		}
		if _, ok := t.seen[nodeKey(n)]; !ok && t.seen != nil {
			changes = append(changes, NodeChange{Kind: "joined", Name: snap.name, At: now})
		}
		cur[nodeKey(n)] = snap
	}
	if t.seen != nil {
		for k, old := range t.seen {
			if _, ok := cur[k]; ok {
				continue
			}
			if old.reason != NodeLeftUnplanned {
				changes = append(changes, NodeChange{Kind: "removed", Name: old.name, Reason: old.reason, At: now})
				continue
			}
			l := LostNode{Name: old.name, Created: old.created, At: now, WasReady: old.ready}
			if !old.ready && !old.since.IsZero() && t.lastAt.After(old.since) {
				l.NotReadyFor = t.lastAt.Sub(old.since)
			}
			t.lost = append(t.lost, l)
			changes = append(changes, NodeChange{Kind: "lost", Name: old.name, Reason: NodeLeftUnplanned, At: now})
		}
	}
	t.seen = cur
	t.lastAt = now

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
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].Name != changes[j].Name {
			return changes[i].Name < changes[j].Name
		}
		return changes[i].Kind < changes[j].Kind
	})
	return open, withdrawn, changes
}
