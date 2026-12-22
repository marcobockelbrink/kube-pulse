package pulse

import (
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// updateQuiet is how long a platform update may go without activity before it
// counts as over. It is also the longest gap between two nodes of one update.
const updateQuiet = 15 * time.Minute

// PlatformUpdate is a rolling platform update: nodes are restarted or
// replaced one after the other. It never changes the traffic light.
type PlatformUpdate struct {
	Since time.Time
	// Done of Total nodes became ready again or were added since Since.
	Done, Total int
}

// nodeVersions are the versions a platform update changes.
type nodeVersions struct {
	osImage, kernel, kubelet, runtime string
}

func versionsOf(n *corev1.Node) nodeVersions {
	i := n.Status.NodeInfo
	return nodeVersions{osImage: i.OSImage, kernel: i.KernelVersion, kubelet: i.KubeletVersion, runtime: i.ContainerRuntimeVersion}
}

// changedFrom reports whether v differs from old. A node that reports no
// versions at all (it has not registered yet) says nothing about a change.
func (v nodeVersions) changedFrom(old nodeVersions) bool {
	return v != old && v != nodeVersions{} && old != nodeVersions{}
}

type updatePhase int

const (
	updateNone updatePhase = iota
	// updateNoted: one node had a planned change. A single restart is no
	// update; a new version or a second node makes it one.
	updateNoted
	updateRunning
)

// updateState is the tracker's memory of a platform update. It holds no list
// of nodes, so it does not grow with the cluster; progress is computed from
// the node list. The tracker's lock guards it.
type updateState struct {
	phase updatePhase
	since time.Time
	// active is the last activity. Pauses move it forward, so the quiet time
	// goes on after a pause instead of starting over.
	active time.Time
	// evaluated is the time up to which pauses are already part of active.
	evaluated time.Time
	// first is the node that was noted, so that its next restart does not
	// count as a second node.
	first string
	// gone are the versions of the noted node if it vanished, to compare its
	// replacement with.
	gone nodeVersions
	// removed counts the cordoned nodes from before since that vanished; see
	// replacementsOwed.
	removed int
	// derived: the state found at the agent's start has been used.
	derived bool
	// seenEnd: this process saw an update end, so nodes that became ready
	// before the next one belong to the old one.
	seenEnd bool
	// ended is when the last update seen ended, allDone whether because all
	// nodes were done.
	ended   time.Time
	allDone bool
	// grace is the one of the last round; events come without it.
	grace NodeGrace
}

// platformUpdate returns the platform update running at time now, nil if
// there is none. Before the watch has synced it says nothing.
func (t *NodeTracker) platformUpdate(nodes []corev1.Node, now time.Time, g NodeGrace) *PlatformUpdate {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.isSynced() {
		return nil
	}
	u := &t.upd
	u.grace = g
	t.advanceUpdate(now)
	if !u.derived {
		u.derived = true
		t.deriveUpdate(now)
		t.settleUpdate(now)
	}
	if u.phase != updateRunning {
		return nil
	}
	p := &PlatformUpdate{Since: u.since, Total: len(nodes)}
	for i := range nodes {
		if u.done(snapOf(&nodes[i])) {
			p.Done++
		}
	}
	// Only the tracker's own nodes end the update: this list may be older than
	// they are, or newer, and then the watch is about to show the end.
	if p.Done == p.Total && !t.replacementsOwed() {
		return nil
	}
	return p
}

// done reports whether the node is through with the running update.
func (u *updateState) done(s nodeSnap) bool {
	return s.ready && s.reason != NodeLeftMaintenance &&
		(!s.since.Before(u.since) || !s.created.Before(u.since))
}

func (u *updateState) end(at time.Time, allDone bool) {
	if u.phase == updateRunning {
		u.seenEnd, u.ended, u.allDone = true, at, allDone
	}
	u.phase, u.first, u.gone, u.removed = updateNone, "", nodeVersions{}, 0
}

// beforeEnd reports whether something that began at start belongs to the last
// update seen: the node list of a round may show the end before the watch
// delivers what led to it. Kubernetes times have whole seconds, so the second
// of the end counts as after it.
func (u *updateState) beforeEnd(start time.Time) bool {
	return !start.IsZero() && start.Before(u.ended.Truncate(time.Second))
}

// advanceUpdate brings the state up to now and ends it after the quiet time.
// It has to run before an event changes the remembered nodes: they tell
// whether the time since the last call was a pause. That keeps the result
// independent of how often rounds run.
func (t *NodeTracker) advanceUpdate(now time.Time) {
	u := &t.upd
	// A round may carry a time taken just before the last event.
	if !now.After(u.evaluated) {
		return
	}
	from := u.evaluated
	u.evaluated = now
	if u.phase == updateNone {
		return
	}
	// Every pause began at or before from, because its start is an event.
	if until := t.updatePausedUntil(); until.After(from) {
		if until.After(now) {
			until = now
		}
		u.active = u.active.Add(until.Sub(from))
	}
	// The end is when the time ran out, not when it is noticed.
	if quietAt := u.active.Add(updateQuiet); !now.Before(quietAt) {
		u.end(quietAt, false)
	}
}

// updatePausedUntil returns when the last pause ends: a node may be down as
// planned or be drained for the maintenance period each. The limit keeps a
// cordon that is never lifted from holding the update; one from before the
// update does not count at all. A node back from its planned outage is not
// being drained any more, even if it is still cordoned.
func (t *NodeTracker) updatePausedUntil() time.Time {
	var until time.Time
	for _, s := range t.seen {
		var start time.Time
		switch {
		case s.cordonDown:
			start = s.downSince
		case s.ready && !s.cordonSpent && !s.cordonSeen.Before(t.upd.since):
			start = s.cordonSeen
		}
		if start.IsZero() {
			continue
		}
		if e := start.Add(t.upd.grace.Maintenance); e.After(until) {
			until = e
		}
	}
	return until
}

// plannedChange records that a planned change of the node k began at start;
// at is the time of the event. The begin of the first node stays: the cordon
// of a second one may be days old.
func (t *NodeTracker) plannedChange(k string, start, at time.Time) {
	u := &t.upd
	u.active = at
	switch u.phase {
	case updateNone:
		u.phase, u.first, u.since = updateNoted, k, start
	case updateNoted:
		if k != u.first {
			t.startUpdate()
		}
	}
}

// startUpdate turns the noted change into a running update. The agent moves
// during an update as well; unless this process saw an update end, the nodes
// that became ready right before belong to this one.
func (t *NodeTracker) startUpdate() {
	u := &t.upd
	u.phase = updateRunning
	if u.seenEnd {
		return
	}
	if c := t.readyChain(u.since, updateQuiet); len(c) > 0 {
		if first := c[len(c)-1].at; first.Before(u.since) {
			u.since = first
		}
	}
}

// updateOnAdd follows a new state of the node k; old is the state before it
// if known. The new state is already remembered.
func (t *NodeTracker) updateOnAdd(k string, old nodeSnap, known bool, at time.Time) {
	s := t.seen[k]
	switch {
	case s.cordonDown && !old.cordonDown:
		start := s.downSince
		if start.IsZero() {
			start = at.Truncate(time.Second)
		}
		t.plannedChange(k, start, at)
	case known && old.cordonDown && s.ready && t.upd.phase != updateNone:
		t.upd.active = at
		if t.upd.phase == updateNoted && s.versions.changedFrom(old.before) {
			t.startUpdate()
		}
	}
	t.settleUpdate(at)
}

// updateOnDelete follows the removal of the cordoned node k in its last state.
// The node is already forgotten; the caller settles the update.
func (t *NodeTracker) updateOnDelete(k string, last nodeSnap, at time.Time) {
	start := last.cordonSeen
	if start.IsZero() {
		start = at.Truncate(time.Second)
	}
	// While this node was there and cordoned, not all nodes could be done: the
	// round that saw the end already knew it was gone.
	if t.upd.allDone && t.upd.beforeEnd(start) {
		return
	}
	// A node cordoned for days was not being replaced all that time.
	if limit := at.Add(-t.upd.grace.Maintenance).Truncate(time.Second); start.Before(limit) {
		start = limit
	}
	// GKE and Gardener add the new node before they cordon the old one.
	begin := start
	for _, s := range t.seen {
		if s.created.Before(begin) && !s.created.Before(start.Add(-updateQuiet)) {
			begin = s.created
		}
	}
	t.plannedChange(k, begin, at)
	// A replacement that vanishes is no longer counted as added either.
	if last.created.Before(t.upd.since) {
		t.upd.removed++
	}
	if t.upd.phase == updateNoted {
		t.upd.gone = last.versions
	}
}

// settleUpdate draws the conclusions that depend on all nodes: a replacement
// with other versions starts the update, the last finished node ends it. The
// end is also checked here and not only in a round, so that a node that goes
// down between two rounds is not added to an update that was over.
func (t *NodeTracker) settleUpdate(at time.Time) {
	u := &t.upd
	if u.phase == updateNoted {
		for _, s := range t.seen {
			if !s.created.Before(u.since) && s.versions.changedFrom(u.gone) {
				t.startUpdate()
				break
			}
		}
	}
	if u.phase != updateRunning {
		return
	}
	for _, s := range t.seen {
		if !u.done(s) {
			return
		}
	}
	if !t.replacementsOwed() {
		u.end(at, true)
	}
}

// replacementsOwed reports whether more cordoned nodes vanished than nodes
// were added since the begin. A cluster that removes the old node first is
// not done before the last replacement has joined; if none comes, the quiet
// time ends the update.
func (t *NodeTracker) replacementsOwed() bool {
	added := 0
	for _, s := range t.seen {
		if !s.created.Before(t.upd.since) {
			added++
		}
	}
	return t.upd.removed > added
}

// readyAgain is a node and when it became ready after a restart.
type readyAgain struct {
	key string
	at  time.Time
}

// readyChain returns the restarted nodes, latest first, that became ready
// within limit before from and then at most updateQuiet apart. A node that
// became ready within the join period after its creation is new, not
// restarted: scaling up is no update.
func (t *NodeTracker) readyChain(from time.Time, limit time.Duration) []readyAgain {
	var all []readyAgain
	for k, s := range t.seen {
		if s.ready && !s.since.IsZero() && s.since.Sub(s.created) > t.upd.grace.Join {
			all = append(all, readyAgain{k, s.since})
		}
	}
	slices.SortFunc(all, func(a, b readyAgain) int { return b.at.Compare(a.at) })
	for i, r := range all {
		if from.Sub(r.at) > limit {
			return all[:i]
		}
		// Nodes that became ready after from do not move it forward.
		if r.at.Before(from) {
			from = r.at
		}
		limit = updateQuiet
	}
	return all
}

// deriveUpdate concludes from the state found at the agent's start whether an
// update is running: draining a node moves the agent too, and its memory is
// gone then.
func (t *NodeTracker) deriveUpdate(now time.Time) {
	u := &t.upd
	if u.phase == updateRunning {
		return
	}
	chain := t.readyChain(now, updateQuiet)
	// The chains are prefixes of the same order, so the longest has them all.
	longer := func(c []readyAgain) {
		if len(c) > len(chain) {
			chain = c
		}
	}
	changed := map[string]bool{}
	var downSince time.Time
	draining, cordoned := map[string]bool{}, false
	for k, s := range t.seen {
		switch {
		case s.cordonDown && !s.downSince.IsZero() && now.Sub(s.downSince) < u.grace.Maintenance:
			changed[k] = true
			if downSince.IsZero() || s.downSince.Before(downSince) {
				downSince = s.downSince
			}
		case s.ready && s.reason == NodeLeftMaintenance:
			draining[k], cordoned = true, true
		}
	}
	if len(changed) > 0 {
		longer(t.readyChain(downSince, updateQuiet))
	}
	if len(draining) > 0 {
		longer(t.readyChain(now, u.grace.Maintenance))
	}

	since, active := downSince, time.Time{}
	if len(chain) > 0 {
		active = chain[0].at
		if first := chain[len(chain)-1].at; since.IsZero() || first.Before(since) {
			since = first
		}
	}
	for _, r := range chain {
		changed[r.key] = true
		// Back but still cordoned: it is no further node.
		delete(draining, r.key)
	}
	if u.phase == updateNoted {
		// An event before the first round.
		changed[u.first] = true
		if since.IsZero() || u.since.Before(since) {
			since = u.since
		}
		if u.active.After(active) {
			active = u.active
		}
	}
	if len(changed) == 0 {
		return
	}
	// A node that is down or cordoned has paused the quiet time; since when it
	// is cordoned is unknown.
	if !downSince.IsZero() || cordoned {
		active = now
	}
	u.since, u.active = since, active
	if len(changed) > 1 || len(chain) > 0 && len(draining) > 0 {
		u.phase = updateRunning
		return
	}
	u.phase = updateNoted
	for k := range changed {
		u.first = k
	}
}
