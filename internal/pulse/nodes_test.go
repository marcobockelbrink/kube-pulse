package pulse

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

var nt0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

type nodeOpt func(*corev1.Node)

func cordoned(n *corev1.Node) { n.Spec.Unschedulable = true }

func tainted(key string) nodeOpt {
	return func(n *corev1.Node) {
		n.Spec.Taints = append(n.Spec.Taints, corev1.Taint{Key: key, Effect: corev1.TaintEffectNoSchedule})
	}
}

// mkNode builds a node created `age` before nt0. A ready node needs no
// notReadyFor; otherwise Ready turned false `notReadyFor` before nt0.
func mkNode(name string, age time.Duration, ready bool, notReadyFor time.Duration, opts ...nodeOpt) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: name, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(nt0.Add(-age)),
	}}
	c := corev1.NodeCondition{Type: corev1.NodeReady, Status: corev1.ConditionTrue}
	if !ready {
		c.Status = corev1.ConditionFalse
		c.LastTransitionTime = metav1.NewTime(nt0.Add(-notReadyFor))
	}
	n.Status.Conditions = []corev1.NodeCondition{c}
	for _, o := range opts {
		o(n)
	}
	return n
}

func collectNodes(t *testing.T, opts Options, now time.Time, nodes ...*corev1.Node) Pulse {
	t.Helper()
	objs := make([]runtime.Object, len(nodes))
	for i, n := range nodes {
		objs[i] = n
	}
	opts.Now = func() time.Time { return now }
	p, err := CollectWith(context.Background(), fake.NewSimpleClientset(objs...), opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const day = 24 * time.Hour

func TestJoiningNodeGreen(t *testing.T) {
	p := collectNodes(t, Options{}, nt0, readyNode("a"), mkNode("n", 9*time.Minute, false, 9*time.Minute))
	if p.Status != StatusGreen || p.NodesJoining != 1 || p.NodesMaintenance != 0 {
		t.Fatalf("9 min: status %v joining %d maint %d", p.Status, p.NodesJoining, p.NodesMaintenance)
	}
	if len(p.NotReadyNodes) != 1 || p.NotReadyNodes[0].State != NodeJoining {
		t.Fatalf("state: %+v", p.NotReadyNodes)
	}
	if p.NodesTotal != 2 || p.NodesReady != 1 {
		t.Fatalf("counts changed: %d/%d", p.NodesReady, p.NodesTotal)
	}
	p = collectNodes(t, Options{}, nt0, readyNode("a"), mkNode("n", 11*time.Minute, false, 11*time.Minute))
	if p.Status != StatusRed || p.NodesJoining != 0 || p.NotReadyNodes[0].State != NodeNotReady {
		t.Fatalf("11 min: status %v joining %d %+v", p.Status, p.NodesJoining, p.NotReadyNodes)
	}
}

func TestCordonedNodeMaintenance(t *testing.T) {
	old := 100 * day
	p := collectNodes(t, Options{}, nt0, readyNode("a"), mkNode("n", old, false, 29*time.Minute, cordoned))
	if p.Status != StatusGreen || p.NodesMaintenance != 1 || p.NotReadyNodes[0].State != NodeMaintenance {
		t.Fatalf("29 min: %v maint %d %+v", p.Status, p.NodesMaintenance, p.NotReadyNodes)
	}
	p = collectNodes(t, Options{}, nt0, readyNode("a"), mkNode("n", old, false, 31*time.Minute, cordoned))
	if p.Status != StatusRed || p.NodesMaintenance != 0 || p.NotReadyNodes[0].State != NodeNotReady {
		t.Fatalf("31 min: %v maint %d %+v", p.Status, p.NodesMaintenance, p.NotReadyNodes)
	}
}

func TestAutoscalerTaintMaintenance(t *testing.T) {
	for _, key := range []string{"ToBeDeletedByClusterAutoscaler", "karpenter.sh/disrupted", "karpenter.sh/disruption"} {
		n := mkNode("n", 100*day, false, 5*time.Minute, tainted(key))
		p := collectNodes(t, Options{}, nt0, readyNode("a"), n)
		if p.Status != StatusGreen || p.NodesMaintenance != 1 {
			t.Errorf("%s: %v maint %d", key, p.Status, p.NodesMaintenance)
		}
	}
}

func TestPlainNotReadyRed(t *testing.T) {
	p := collectNodes(t, Options{}, nt0, readyNode("a"), mkNode("n", 100*day, false, 5*time.Minute))
	if p.Status != StatusRed || p.NotReadyNodes[0].State != NodeNotReady {
		t.Fatalf("%v %+v", p.Status, p.NotReadyNodes)
	}
}

func TestCandidateTaintNotMaintenance(t *testing.T) {
	n := mkNode("n", 100*day, false, 5*time.Minute, tainted("DeletionCandidateOfClusterAutoscaler"))
	p := collectNodes(t, Options{}, nt0, readyNode("a"), n)
	if p.Status != StatusRed || p.NodesMaintenance != 0 {
		t.Fatalf("%v maint %d", p.Status, p.NodesMaintenance)
	}
}

func TestNodeGraceFromOptions(t *testing.T) {
	opts := Options{NodeGrace: func() NodeGrace { return NodeGrace{Join: 2 * time.Minute, Maintenance: 5 * time.Minute} }}
	p := collectNodes(t, opts, nt0, readyNode("a"), mkNode("n", 3*time.Minute, false, 3*time.Minute))
	if p.Status != StatusRed {
		t.Fatalf("join 2 min, node 3 min old: %v", p.Status)
	}
	p = collectNodes(t, opts, nt0, readyNode("a"), mkNode("n", 100*day, false, 6*time.Minute, cordoned))
	if p.Status != StatusRed {
		t.Fatalf("maintenance 5 min, 6 min NotReady: %v", p.Status)
	}
}

// clockTracker is a synced tracker with a settable clock.
type clockTracker struct {
	*NodeTracker
	now    time.Time
	synced bool
	// last is the last state fed per node name (see feed in update_test.go).
	last map[string]*corev1.Node
}

// newTr returns a tracker whose watch has not synced yet; base adds the nodes
// of the initial list and syncs it.
func newTr() *clockTracker {
	c := &clockTracker{now: nt0}
	c.NodeTracker = NewNodeTracker(func() time.Time { return c.now })
	c.SetSynced(func() bool { return c.synced })
	return c
}

func (c *clockTracker) base(nodes ...*corev1.Node) {
	for _, n := range nodes {
		c.OnAdd(n)
	}
	c.synced = true
}

func (c *clockTracker) at(d time.Duration) { c.now = nt0.Add(d) }

func (c *clockTracker) drain() ([]LostNode, []LostNode, []NodeChange) { return c.Drain(c.now) }

// Verhalten: Ein geplanter Neustart färbt nicht rot, auch wenn die Sperre
// (oder die Autoscaler-Markierung) wegfällt, bevor der Node wieder bereit
// ist; so macht es Talos beim Upgrade.
func TestPlannedRebootStaysMaintenanceUntilReady(t *testing.T) {
	for name, mark := range map[string]nodeOpt{"cordon": cordoned, "autoscaler": tainted("ToBeDeletedByClusterAutoscaler")} {
		t.Run(name, func(t *testing.T) {
			tr := newTr()
			up := mkNode("n", 100*day, true, 0, mark)
			down := mkNode("n", 100*day, false, 2*time.Minute, mark)
			gap := mkNode("n", 100*day, false, 2*time.Minute)
			tr.base(up)
			tr.OnUpdate(up, down)
			tr.OnUpdate(down, gap)
			tr.OnUpdate(gap, gap) // a kubelet status update within the gap
			p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), gap)
			if p.Status != StatusGreen || p.NodesMaintenance != 1 || p.NotReadyNodes[0].State != NodeMaintenance {
				t.Fatalf("status %v maint %d %+v", p.Status, p.NodesMaintenance, p.NotReadyNodes)
			}
		})
	}
}

// Verhalten: Fasst der Watch Ausfall und Aufheben der Sperre zu einem
// Ereignis zusammen, zählt die Sperre direkt davor.
func TestPlannedRebootCordonJustBefore(t *testing.T) {
	tr := newTr()
	up := mkNode("n", 100*day, true, 0, cordoned)
	gap := mkNode("n", 100*day, false, time.Minute)
	tr.base(up)
	tr.OnUpdate(up, gap)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), gap)
	if p.Status != StatusGreen || p.NodesMaintenance != 1 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Kommt der Node innerhalb der Wartungsfrist nicht zurück, wird
// es rot, auch wenn der Neustart geplant war.
func TestPlannedRebootRedAfterGrace(t *testing.T) {
	tr := newTr()
	down := mkNode("n", 100*day, false, 31*time.Minute, cordoned)
	gap := mkNode("n", 100*day, false, 31*time.Minute)
	tr.base(down)
	tr.OnUpdate(down, gap)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), gap)
	if p.Status != StatusRed || p.NodesMaintenance != 0 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Wechselt Ready nach dem Neustart nur zwischen False und Unknown,
// beginnt die Frist nicht von vorn; sie zählt ab Beginn des Ausfalls.
func TestPlannedRebootGraceCountsFromOutageStart(t *testing.T) {
	tr := newTr()
	down := mkNode("n", 100*day, false, 31*time.Minute, cordoned)
	gap := mkNode("n", 100*day, false, 20*time.Minute)
	flip := mkNode("n", 100*day, false, time.Minute)
	tr.base(down)
	tr.OnUpdate(down, gap)
	tr.OnUpdate(gap, flip)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), flip)
	if p.Status != StatusRed || p.NodesMaintenance != 0 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Dasselbe gilt, solange der Node noch gesperrt ist.
func TestCordonedNodeGraceCountsFromOutageStart(t *testing.T) {
	tr := newTr()
	down := mkNode("n", 100*day, false, 31*time.Minute, cordoned)
	flip := mkNode("n", 100*day, false, time.Minute, cordoned)
	tr.base(down)
	tr.OnUpdate(down, flip)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), flip)
	if p.Status != StatusRed || p.NodesMaintenance != 0 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: „Nicht bereit seit“ nennt den Beginn des Ausfalls, auch wenn
// Ready zwischendurch zwischen False und Unknown wechselt. War der Node
// dazwischen bereit, zählt nur der neue Ausfall.
func TestNotReadySinceIsOutageStart(t *testing.T) {
	first := mkNode("n", 100*day, false, 40*time.Minute)
	flip := mkNode("n", 100*day, false, time.Minute)
	flip.Status.Conditions[0].Status = corev1.ConditionUnknown
	for name, tc := range map[string]struct {
		between []*corev1.Node
		want    time.Duration
	}{
		"flip":             {nil, 40 * time.Minute},
		"ready in between": {[]*corev1.Node{mkNode("n", 100*day, true, 0)}, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			tr := newTr()
			tr.base(first)
			prev := first
			for _, n := range append(tc.between, flip) {
				tr.OnUpdate(prev, n)
				prev = n
			}
			p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), flip)
			if p.Status != StatusRed || len(p.NotReadyNodes) != 1 {
				t.Fatalf("status %v %+v", p.Status, p.NotReadyNodes)
			}
			if got := nt0.Sub(p.NotReadyNodes[0].Since); got != tc.want {
				t.Errorf("not ready for %v, want %v", got, tc.want)
			}
		})
	}
}

// Verhalten: Kennt der Watch den Ausfall noch nicht oder ist er nicht
// synchron, gilt der Zeitpunkt aus der Liste.
func TestNotReadySinceWithoutWatchKnowledge(t *testing.T) {
	down := mkNode("n", 100*day, false, time.Minute)
	ready := mkNode("n", 100*day, true, 0)
	ready.Status.Conditions[0].LastTransitionTime = metav1.NewTime(nt0.Add(-50 * day))
	behind := newTr()
	behind.base(ready)
	unsynced := newTr()
	unsynced.OnAdd(mkNode("n", 100*day, false, 40*time.Minute))
	for name, tr := range map[string]*clockTracker{"watch behind": behind, "not synced": unsynced} {
		t.Run(name, func(t *testing.T) {
			p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), down)
			if got := nt0.Sub(p.NotReadyNodes[0].Since); got != time.Minute {
				t.Errorf("not ready for %v, want 1m", got)
			}
		})
	}
}

// Verhalten: Der angezeigte Beginn ändert die Farbe nicht. Der Watch kennt
// noch einen alten Ausfall, die Liste schon den neuen, geplanten: grün.
func TestNotReadySinceDoesNotChangeColour(t *testing.T) {
	tr := newTr()
	tr.base(mkNode("n", 100*day, false, 40*time.Minute))
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), mkNode("n", 100*day, false, time.Minute, cordoned))
	if p.Status != StatusGreen || p.NodesMaintenance != 1 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Hinkt der Watch der Liste hinterher und kennt den Node noch als
// gesperrt und bereit, gilt der Ausfall als geplant.
func TestPlannedRebootWatchBehindList(t *testing.T) {
	tr := newTr()
	tr.base(mkNode("n", 100*day, true, 0, cordoned))
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), mkNode("n", 100*day, false, time.Minute))
	if p.Status != StatusGreen || p.NodesMaintenance != 1 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Ohne synchronen Watch zählt das Gedächtnis nicht, es gilt die
// Regel nach dem aktuellen Zustand.
func TestPlannedRebootNeedsSyncedWatch(t *testing.T) {
	tr := newTr()
	down := mkNode("n", 100*day, false, 2*time.Minute, cordoned)
	gap := mkNode("n", 100*day, false, 2*time.Minute)
	tr.OnAdd(down)
	tr.OnUpdate(down, gap)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), gap)
	if p.Status != StatusRed || p.NodesMaintenance != 0 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Ein neu angelegter Node gleichen Namens erbt die Sperre nicht,
// und ein in der Lücke gelöschter Node gilt weiter als verloren.
func TestPlannedRebootMemoryIsPerNodeAndNotForRemovals(t *testing.T) {
	tr := newTr()
	down := mkNode("n", 100*day, false, 2*time.Minute, cordoned)
	gap := mkNode("n", 100*day, false, 2*time.Minute)
	again := mkNode("n", 20*time.Minute, false, time.Minute)
	again.UID = "uid-new"
	tr.base(down)
	tr.OnUpdate(down, gap)
	tr.OnUpdate(gap, again)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), again)
	if p.Status != StatusRed || p.NodesMaintenance != 0 || len(p.LostNodes) != 1 {
		t.Fatalf("status %v maint %d lost %+v", p.Status, p.NodesMaintenance, p.LostNodes)
	}
}

// Verhalten: Sobald der Node wieder bereit und entsperrt ist, ist die Sperre
// vergessen; der nächste Ausfall ohne Sperre ist sofort rot.
func TestPlannedRebootForgottenOnceReady(t *testing.T) {
	tr := newTr()
	down := mkNode("n", 100*day, false, 2*time.Minute, cordoned)
	gap := mkNode("n", 100*day, false, 2*time.Minute)
	up := mkNode("n", 100*day, true, 0)
	crash := mkNode("n", 100*day, false, 10*time.Second)
	tr.base(down)
	tr.OnUpdate(down, gap)
	tr.OnUpdate(gap, up)
	tr.OnUpdate(up, crash)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, nt0, readyNode("a"), crash)
	if p.Status != StatusRed || p.NodesMaintenance != 0 {
		t.Fatalf("status %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Ein Node, der nach Absperren oder Autoscaler-Markierung
// verschwindet, ist "removed", nicht "lost".
func TestTrackerAutoscalerRemoval(t *testing.T) {
	tr := newTr()
	tr.base(readyNode("a"), mkNode("n", day, true, 0, tainted("ToBeDeletedByClusterAutoscaler")))
	tr.at(30 * time.Second)
	tr.OnDelete(mkNode("n", day, true, 0, tainted("ToBeDeletedByClusterAutoscaler")))
	open, _, ch := tr.drain()
	if len(open) != 0 || len(ch) != 1 {
		t.Fatalf("%+v %+v", open, ch)
	}
	c := ch[0]
	if c.Kind != "removed" || c.Name != "n" || c.Reason != NodeLeftAutoscaler || !c.At.Equal(nt0.Add(30*time.Second)) {
		t.Fatalf("%+v", c)
	}
}

func TestTrackerKarpenterRemoval(t *testing.T) {
	for _, key := range []string{"karpenter.sh/disrupted", "karpenter.sh/disruption"} {
		tr := newTr()
		n := mkNode("n", day, true, 0, tainted(key))
		tr.base(n)
		tr.OnDelete(n)
		open, _, ch := tr.drain()
		if len(open) != 0 || len(ch) != 1 || ch[0].Reason != NodeLeftAutoscaler {
			t.Errorf("%s: %+v %+v", key, open, ch)
		}
	}
}

func TestTrackerCordonRemoval(t *testing.T) {
	tr := newTr()
	n := mkNode("n", day, false, time.Minute, cordoned)
	tr.base(n)
	tr.OnDelete(n)
	open, _, ch := tr.drain()
	if len(open) != 0 || len(ch) != 1 || ch[0].Kind != "removed" || ch[0].Reason != NodeLeftMaintenance {
		t.Fatalf("%+v %+v", open, ch)
	}
}

func TestTrackerCandidateTaintStaysUnplanned(t *testing.T) {
	tr := newTr()
	n := mkNode("n", day, true, 0, tainted("DeletionCandidateOfClusterAutoscaler"))
	tr.base(n)
	tr.OnDelete(n)
	if open, _, _ := tr.drain(); len(open) != 1 {
		t.Fatalf("%+v", open)
	}
}

// Verhalten: Wird ein Node innerhalb einer Runde markiert und gelöscht, ist
// es trotzdem ein geplantes Entfernen (die Runde sieht den Zwischenstand
// nie, der Watch schon).
func TestTrackerTaintThenDeleteBetweenRounds(t *testing.T) {
	tr := newTr()
	plain := mkNode("n", day, true, 0)
	tr.base(plain)
	marked := mkNode("n", day, true, 0, tainted("ToBeDeletedByClusterAutoscaler"))
	tr.at(10 * time.Second)
	tr.OnUpdate(plain, marked)
	tr.at(20 * time.Second)
	tr.OnDelete(marked)
	open, _, ch := tr.drain()
	if len(open) != 0 || len(ch) != 1 || ch[0].Kind != "removed" || ch[0].Reason != NodeLeftAutoscaler {
		t.Fatalf("%+v %+v", open, ch)
	}
}

// Verhalten: Der Zustand im Löschereignis ist neuer als der gemerkte und
// zählt, auch wenn das Update-Ereignis nie ankam.
func TestTrackerDeleteObjectBeatsSnapshot(t *testing.T) {
	tr := newTr()
	tr.base(mkNode("n", day, true, 0))
	tr.OnDelete(mkNode("n", day, true, 0, cordoned))
	_, _, ch := tr.drain()
	if len(ch) != 1 || ch[0].Kind != "removed" || ch[0].Reason != NodeLeftMaintenance {
		t.Fatalf("%+v", ch)
	}
}

// Verhalten: Ein verpasstes Löschen (DeletedFinalStateUnknown) wird mit dem
// letzten bekannten Zustand eingeordnet.
func TestTrackerDeletedFinalStateUnknown(t *testing.T) {
	tr := newTr()
	n := mkNode("n", day, true, 0, tainted("karpenter.sh/disrupted"))
	tr.base(n)
	tr.OnDelete(cache.DeletedFinalStateUnknown{Key: "n", Obj: n})
	open, _, ch := tr.drain()
	if len(open) != 0 || len(ch) != 1 || ch[0].Reason != NodeLeftAutoscaler {
		t.Fatalf("%+v %+v", open, ch)
	}
	// Without a usable object the snapshot decides.
	tr = newTr()
	tr.base(mkNode("m", day, true, 0, cordoned))
	tr.OnDelete(cache.DeletedFinalStateUnknown{Key: "m", Obj: "garbage"})
	if _, _, ch = tr.drain(); len(ch) != 1 || ch[0].Reason != NodeLeftMaintenance {
		t.Fatalf("%+v", ch)
	}
}

func TestTrackerUnplannedLoss(t *testing.T) {
	tr := newTr()
	created := mkNode("n", day, true, 0)
	tr.base(readyNode("a"), created)
	tr.at(30 * time.Second)
	tr.OnDelete(created)
	open, _, ch := tr.drain()
	if len(open) != 1 {
		t.Fatalf("%+v", open)
	}
	l := open[0]
	if l.Name != "n" || !l.WasReady || l.NotReadyFor != 0 || !l.At.Equal(nt0.Add(30*time.Second)) || !l.Created.Equal(created.CreationTimestamp.Time) {
		t.Fatalf("%+v", l)
	}
	if len(ch) != 1 || ch[0].Kind != "lost" || ch[0].Reason != NodeLeftUnplanned {
		t.Fatalf("%+v", ch)
	}
	// The change is reported once; the finding stays open.
	tr.at(60 * time.Second)
	open, _, ch = tr.drain()
	if len(ch) != 0 || len(open) != 1 {
		t.Fatalf("%+v %+v", ch, open)
	}
}

func TestTrackerLostAfterNotReady(t *testing.T) {
	tr := newTr()
	n := mkNode("n", day, false, 12*time.Minute)
	tr.base(n)
	tr.OnDelete(n)
	open, _, _ := tr.drain()
	if len(open) != 1 || open[0].WasReady || open[0].NotReadyFor != 12*time.Minute {
		t.Fatalf("%+v", open)
	}
}

// Verhalten: Ein Node ohne Ready-Bedingung gilt als nicht bereit.
func TestTrackerNodeWithoutConditionWasNotReady(t *testing.T) {
	tr := newTr()
	bare := mkNode("n", day, true, 0)
	bare.Status.Conditions = nil
	tr.base(bare)
	tr.OnDelete(bare)
	open, _, _ := tr.drain()
	if len(open) != 1 || open[0].WasReady {
		t.Fatalf("%+v", open)
	}
}

// Verhalten: Vor dem ersten Abgleich bauen Add-Ereignisse nur die Basis auf
// (kein "joined"), Löschungen davor sagen nichts, und die Runde meldet
// weder Änderungen noch verschwundene Nodes.
func TestTrackerSilentUntilSynced(t *testing.T) {
	synced := false
	tr := NewNodeTracker(func() time.Time { return nt0 })
	tr.SetSynced(func() bool { return synced })
	tr.OnAdd(readyNode("a"))
	n := mkNode("n", day, true, 0)
	tr.OnAdd(n)
	tr.OnDelete(n)
	if open, w, ch := tr.Drain(nt0); len(open)+len(w)+len(ch) != 0 {
		t.Fatalf("%+v %+v %+v", open, w, ch)
	}
	synced = true
	if open, w, ch := tr.Drain(nt0); len(open)+len(w)+len(ch) != 0 {
		t.Fatalf("after sync: %+v %+v %+v", open, w, ch)
	}
	// Joined nodes after the sync are reported.
	tr.OnAdd(mkNode("m", time.Minute, false, time.Minute))
	_, _, ch := tr.Drain(nt0)
	if len(ch) != 1 || ch[0].Kind != "joined" || ch[0].Name != "m" {
		t.Fatalf("%+v", ch)
	}
}

// Verhalten: Ohne SetSynced (kein Watch, etwa verboten) sagt der Tracker nichts.
func TestTrackerNeverSyncedSilent(t *testing.T) {
	tr := NewNodeTracker(nil)
	n := mkNode("n", day, true, 0)
	tr.OnAdd(n)
	tr.OnAdd(mkNode("m", day, true, 0))
	tr.OnDelete(n)
	if open, w, ch := tr.Drain(nt0); len(open)+len(w)+len(ch) != 0 {
		t.Fatalf("%+v %+v %+v", open, w, ch)
	}
}

// Verhalten: Änderungen gehen zwischen den Runden nicht verloren und werden
// genau einmal abgeholt.
func TestTrackerChangesDrainedOnce(t *testing.T) {
	tr := newTr()
	a, b := mkNode("a", day, true, 0), mkNode("b", day, true, 0)
	tr.base(a, b)
	tr.OnDelete(a)
	tr.OnDelete(b)
	tr.OnAdd(mkNode("c", time.Minute, true, 0))
	_, _, ch := tr.drain()
	if len(ch) != 3 {
		t.Fatalf("%+v", ch)
	}
	if _, _, ch = tr.drain(); len(ch) != 0 {
		t.Fatalf("second drain: %+v", ch)
	}
}

func TestTrackerSameNameNewNode(t *testing.T) {
	tr := newTr()
	old := mkNode("n", day, true, 0)
	tr.base(old)
	tr.OnDelete(old)
	repl := mkNode("n", time.Minute, false, time.Minute)
	repl.UID = "uid-n-new"
	tr.OnAdd(repl)
	open, _, ch := tr.drain()
	kinds := map[string]int{}
	for _, c := range ch {
		kinds[c.Kind]++
	}
	if len(open) != 1 || kinds["lost"] != 1 || kinds["joined"] != 1 {
		t.Fatalf("%+v %+v", open, ch)
	}
}

func TestTrackerLostWindow(t *testing.T) {
	tr := newTr()
	n := mkNode("n", day, true, 0)
	tr.base(n)
	tr.at(time.Minute)
	tr.OnDelete(n)
	cases := []struct {
		after          time.Duration
		open, withdraw int
	}{
		{23 * time.Hour, 1, 0},
		{25 * time.Hour, 0, 1},
		{47 * time.Hour, 0, 1},
		{49 * time.Hour, 0, 0},
	}
	for _, c := range cases {
		tr.at(time.Minute + c.after)
		open, w, _ := tr.drain()
		if len(open) != c.open || len(w) != c.withdraw {
			t.Errorf("after %v: open %d withdrawn %d", c.after, len(open), len(w))
		}
	}
}

// Verhalten: Mehrere verschwundene Nodes stehen in fester Reihenfolge
// (neueste zuerst, bei gleicher Zeit nach Name).
func TestTrackerLostOrderDeterministic(t *testing.T) {
	for i := 0; i < 20; i++ {
		tr := newTr()
		var nodes []*corev1.Node
		for _, n := range []string{"d", "b", "e", "a", "c"} {
			nodes = append(nodes, mkNode(n, day, true, 0))
		}
		tr.base(nodes...)
		tr.at(30 * time.Second)
		for _, n := range nodes {
			tr.OnDelete(n)
		}
		tr.at(time.Minute)
		tr.OnAdd(mkNode("z", day, true, 0))
		tr.OnDelete(mkNode("z", day, true, 0))
		open, _, _ := tr.drain()
		got := ""
		for _, l := range open {
			got += l.Name
		}
		if got != "zabcde" {
			t.Fatalf("order %q", got)
		}
	}
}

// Verhalten: Die Runde holt die Änderungen des Trackers ab; schlägt die
// Node-Liste fehl, bleiben sie für die nächste Runde stehen.
func TestCollectDrainsTrackerAndKeepsChangesOnListError(t *testing.T) {
	tr := newTr()
	n := mkNode("n", day, true, 0)
	tr.base(n)
	tr.OnDelete(n)

	fail := true
	cs := fake.NewSimpleClientset(readyNode("a"))
	cs.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		if fail {
			return true, nil, errors.New("boom")
		}
		return false, nil, nil
	})
	opts := Options{Nodes: tr.NodeTracker, Now: func() time.Time { return nt0.Add(30 * time.Second) }}
	if _, err := CollectWith(context.Background(), cs, opts); err == nil {
		t.Fatal("expected list error")
	}
	fail = false
	p, err := CollectWith(context.Background(), cs, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.LostNodes) != 1 || len(p.NodeChanges) != 1 || p.NodeChanges[0].Kind != "lost" {
		t.Fatalf("%+v %+v", p.LostNodes, p.NodeChanges)
	}
	p, err = CollectWith(context.Background(), cs, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.NodeChanges) != 0 || len(p.LostNodes) != 1 {
		t.Fatalf("second round: %+v %+v", p.NodeChanges, p.LostNodes)
	}
}

// Verhalten: Eine verlängerte Anlauf- und Wartungsfrist gilt.
func TestNodeGraceExtends(t *testing.T) {
	opts := Options{NodeGrace: func() NodeGrace { return NodeGrace{Join: 60 * time.Minute, Maintenance: 240 * time.Minute} }}
	p := collectNodes(t, opts, nt0, readyNode("a"), mkNode("n", 20*time.Minute, false, 20*time.Minute))
	if p.Status != StatusGreen || p.NodesJoining != 1 {
		t.Fatalf("join 60 min, node 20 min old: %v joining %d", p.Status, p.NodesJoining)
	}
	p = collectNodes(t, opts, nt0, readyNode("a"), mkNode("n", 100*day, false, 100*time.Minute, cordoned))
	if p.Status != StatusGreen || p.NodesMaintenance != 1 {
		t.Fatalf("maintenance 240 min, 100 min NotReady: %v maint %d", p.Status, p.NodesMaintenance)
	}
}

// Verhalten: Ein junger, abgesperrter, nicht bereiter Node zählt als Anlauf,
// nicht als Wartung.
func TestJoiningBeatsMaintenance(t *testing.T) {
	p := collectNodes(t, Options{}, nt0, readyNode("a"), mkNode("n", 2*time.Minute, false, 2*time.Minute, cordoned))
	if p.NodesJoining != 1 || p.NodesMaintenance != 0 || p.NotReadyNodes[0].State != NodeJoining {
		t.Fatalf("joining %d maint %d %+v", p.NodesJoining, p.NodesMaintenance, p.NotReadyNodes)
	}
}

// Verhalten: Ein Erstellzeitpunkt in der Zukunft (Uhrenabweichung) zählt als
// Alter 0, der Node läuft also an.
func TestFutureCreationCountsAsJoining(t *testing.T) {
	n := mkNode("n", -5*time.Minute, false, time.Minute)
	p := collectNodes(t, Options{}, nt0, readyNode("a"), n)
	if p.Status != StatusGreen || p.NodesJoining != 1 {
		t.Fatalf("%v joining %d", p.Status, p.NodesJoining)
	}
}

// Verhalten: CollectWith meldet, ob der Tracker eine Vergleichsbasis hat
// (NodesSynced); ohne Tracker oder vor dem Sync ist es false.
func TestCollectNodesSynced(t *testing.T) {
	if p := collectNodes(t, Options{}, nt0, readyNode("a")); p.NodesSynced {
		t.Fatal("ohne Tracker darf NodesSynced nicht gesetzt sein")
	}
	synced := false
	tr := NewNodeTracker(func() time.Time { return nt0 })
	tr.SetSynced(func() bool { return synced })
	if p := collectNodes(t, Options{Nodes: tr}, nt0, readyNode("a")); p.NodesSynced {
		t.Fatal("vor dem Sync darf NodesSynced nicht gesetzt sein")
	}
	synced = true
	if p := collectNodes(t, Options{Nodes: tr}, nt0, readyNode("a")); !p.NodesSynced {
		t.Fatal("nach dem Sync muss NodesSynced gesetzt sein")
	}
}

// Verhalten: Ein Relist liefert Löschen und Neuanlegen unter gleichem Namen
// als Update(alt, neu); das zählt als Verlust plus Beitritt.
func TestTrackerUpdateWithNewUIDReplacesNode(t *testing.T) {
	tr := newTr()
	old := mkNode("n", day, true, 0)
	tr.base(old)
	repl := mkNode("n", time.Minute, false, time.Minute)
	repl.UID = "uid-n-new"
	tr.OnUpdate(old, repl)
	open, _, ch := tr.drain()
	kinds := map[string]int{}
	for _, c := range ch {
		kinds[c.Kind]++
	}
	if len(open) != 1 || kinds["lost"] != 1 || kinds["joined"] != 1 {
		t.Fatalf("%+v %+v", open, ch)
	}
	if len(tr.seen) != 1 {
		t.Fatalf("seen = %+v", tr.seen)
	}
	if _, ok := tr.seen["uid-n-new"]; !ok {
		t.Fatalf("seen = %+v", tr.seen)
	}
}

func TestTrackerUpdateWithNewUIDOfCordonedNodeIsRemoved(t *testing.T) {
	tr := newTr()
	old := mkNode("n", day, true, 0, cordoned)
	tr.base(old)
	repl := mkNode("n", time.Minute, true, 0)
	repl.UID = "uid-n-new"
	tr.OnUpdate(old, repl)
	open, _, ch := tr.drain()
	kinds := map[string]int{}
	for _, c := range ch {
		kinds[c.Kind]++
	}
	if len(open) != 0 || kinds["removed"] != 1 || kinds["joined"] != 1 {
		t.Fatalf("%+v %+v", open, ch)
	}
}

// Verhalten: Gleiche UID im Update bleibt ein normales Update.
func TestTrackerUpdateSameUIDNoChange(t *testing.T) {
	tr := newTr()
	old := mkNode("n", day, true, 0)
	tr.base(old)
	tr.OnUpdate(old, mkNode("n", day, false, time.Minute))
	_, _, ch := tr.drain()
	if len(ch) != 0 {
		t.Fatalf("%+v", ch)
	}
}

// Verhalten: Der Informer-Cache hält keine Images und ManagedFields, aber
// alles, was der Tracker braucht.
func TestTrimNodeForCache(t *testing.T) {
	n := mkNode("n", day, false, time.Minute, cordoned, tainted("ToBeDeletedByClusterAutoscaler"))
	n.Status.Images = []corev1.ContainerImage{{Names: []string{"x"}}}
	n.ManagedFields = []metav1.ManagedFieldsEntry{{Manager: "kubelet"}}
	out, err := trimNode(n)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(*corev1.Node)
	if len(got.Status.Images) != 0 || len(got.ManagedFields) != 0 {
		t.Fatalf("not trimmed: %+v", got)
	}
	if got.Name != "n" || got.UID != n.UID || !got.Spec.Unschedulable || len(got.Spec.Taints) != 1 ||
		len(got.Status.Conditions) != 1 || got.CreationTimestamp.IsZero() {
		t.Fatalf("lost data: %+v", got)
	}
	// Other types (tombstones) pass through.
	d := cache.DeletedFinalStateUnknown{Key: "k"}
	if o, _ := trimNode(d); o != any(d) {
		t.Fatalf("tombstone changed: %v", o)
	}
}

// Verhalten: Ein Fehler beim Registrieren des Handlers kommt beim Aufrufer an.
func TestWatchReturnsHandlerError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tr := NewNodeTracker(nil)
	if err := tr.Watch(ctx, fake.NewSimpleClientset()); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
}

// Verhalten: Änderungen mit gleicher Zeit behalten ihre Einfügereihenfolge.
func TestTrackerChangesKeepInsertionOrderAtSameTime(t *testing.T) {
	tr := newTr()
	a, b := mkNode("zeta", day, true, 0), mkNode("alpha", day, true, 0)
	tr.base()
	tr.OnAdd(a)
	tr.OnAdd(b)
	_, _, ch := tr.drain()
	if len(ch) != 2 || ch[0].Name != "zeta" || ch[1].Name != "alpha" {
		t.Fatalf("%+v", ch)
	}
}
