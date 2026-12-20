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

// round runs one collection with the tracker at time now.
func round(t *testing.T, tr *NodeTracker, now time.Time, nodes ...*corev1.Node) Pulse {
	t.Helper()
	return collectNodes(t, Options{Nodes: tr}, now, nodes...)
}

func TestTrackerAutoscalerRemoval(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0, tainted("ToBeDeletedByClusterAutoscaler")))
	p := round(t, tr, nt0.Add(30*time.Second), readyNode("a"))
	if len(p.LostNodes) != 0 || len(p.NodeChanges) != 1 {
		t.Fatalf("%+v %+v", p.LostNodes, p.NodeChanges)
	}
	c := p.NodeChanges[0]
	if c.Kind != "removed" || c.Name != "n" || c.Reason != NodeLeftAutoscaler || !c.At.Equal(nt0.Add(30*time.Second)) {
		t.Fatalf("%+v", c)
	}
}

func TestTrackerKarpenterRemoval(t *testing.T) {
	for _, key := range []string{"karpenter.sh/disrupted", "karpenter.sh/disruption"} {
		tr := NewNodeTracker()
		round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0, tainted(key)))
		p := round(t, tr, nt0.Add(30*time.Second), readyNode("a"))
		if len(p.LostNodes) != 0 || len(p.NodeChanges) != 1 || p.NodeChanges[0].Reason != NodeLeftAutoscaler {
			t.Errorf("%s: %+v %+v", key, p.LostNodes, p.NodeChanges)
		}
	}
}

func TestTrackerCordonRemoval(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, false, time.Minute, cordoned))
	p := round(t, tr, nt0.Add(30*time.Second), readyNode("a"))
	if len(p.LostNodes) != 0 || len(p.NodeChanges) != 1 || p.NodeChanges[0].Kind != "removed" || p.NodeChanges[0].Reason != NodeLeftMaintenance {
		t.Fatalf("%+v %+v", p.LostNodes, p.NodeChanges)
	}
}

func TestTrackerCandidateTaintStaysUnplanned(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0, tainted("DeletionCandidateOfClusterAutoscaler")))
	p := round(t, tr, nt0.Add(30*time.Second), readyNode("a"))
	if len(p.LostNodes) != 1 {
		t.Fatalf("%+v", p.LostNodes)
	}
}

func TestTrackerUnplannedLoss(t *testing.T) {
	tr := NewNodeTracker()
	created := mkNode("n", day, true, 0)
	round(t, tr, nt0, readyNode("a"), created)
	at := nt0.Add(30 * time.Second)
	p := round(t, tr, at, readyNode("a"))
	if len(p.LostNodes) != 1 {
		t.Fatalf("%+v", p.LostNodes)
	}
	l := p.LostNodes[0]
	if l.Name != "n" || !l.WasReady || l.NotReadyFor != 0 || !l.At.Equal(at) || !l.Created.Equal(created.CreationTimestamp.Time) {
		t.Fatalf("%+v", l)
	}
	if len(p.NodeChanges) != 1 || p.NodeChanges[0].Kind != "lost" || p.NodeChanges[0].Reason != NodeLeftUnplanned {
		t.Fatalf("%+v", p.NodeChanges)
	}
	// The change is reported once; the finding stays open.
	p = round(t, tr, at.Add(30*time.Second), readyNode("a"))
	if len(p.NodeChanges) != 0 || len(p.LostNodes) != 1 {
		t.Fatalf("%+v %+v", p.NodeChanges, p.LostNodes)
	}
}

func TestTrackerLostAfterNotReady(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, false, 12*time.Minute))
	p := round(t, tr, nt0.Add(30*time.Second), readyNode("a"))
	if len(p.LostNodes) != 1 || p.LostNodes[0].WasReady || p.LostNodes[0].NotReadyFor != 12*time.Minute {
		t.Fatalf("%+v", p.LostNodes)
	}
}

func TestTrackerFirstRoundSilent(t *testing.T) {
	tr := NewNodeTracker()
	p := round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0))
	if len(p.NodeChanges) != 0 || len(p.LostNodes) != 0 {
		t.Fatalf("%+v %+v", p.NodeChanges, p.LostNodes)
	}
	// Joined nodes after the first round are reported.
	p = round(t, tr, nt0.Add(30*time.Second), readyNode("a"), mkNode("n", day, true, 0), mkNode("m", time.Minute, false, time.Minute))
	if len(p.NodeChanges) != 1 || p.NodeChanges[0].Kind != "joined" || p.NodeChanges[0].Name != "m" {
		t.Fatalf("%+v", p.NodeChanges)
	}
}

func TestTrackerListErrorSilent(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0))

	fail := true
	cs := fake.NewSimpleClientset(readyNode("a"))
	cs.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		if fail {
			return true, nil, errors.New("boom")
		}
		return false, nil, nil
	})
	opts := Options{Nodes: tr, Now: func() time.Time { return nt0.Add(30 * time.Second) }}
	if _, err := CollectWith(context.Background(), cs, opts); err == nil {
		t.Fatal("expected list error")
	}
	// Node n is missing from this list, but there is no base to compare to.
	fail = false
	p, err := CollectWith(context.Background(), cs, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.NodeChanges) != 0 || len(p.LostNodes) != 0 {
		t.Fatalf("%+v %+v", p.NodeChanges, p.LostNodes)
	}
}

func TestTrackerSameNameNewNode(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0))
	repl := mkNode("n", time.Minute, false, time.Minute)
	repl.UID = "uid-n-new"
	p := round(t, tr, nt0.Add(30*time.Second), readyNode("a"), repl)
	kinds := map[string]int{}
	for _, c := range p.NodeChanges {
		kinds[c.Kind]++
	}
	if len(p.LostNodes) != 1 || kinds["lost"] != 1 || kinds["joined"] != 1 {
		t.Fatalf("%+v %+v", p.LostNodes, p.NodeChanges)
	}
}

func TestTrackerLostWindow(t *testing.T) {
	tr := NewNodeTracker()
	round(t, tr, nt0, readyNode("a"), mkNode("n", day, true, 0))
	round(t, tr, nt0.Add(time.Minute), readyNode("a"))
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
		p := round(t, tr, nt0.Add(time.Minute+c.after), readyNode("a"))
		if len(p.LostNodes) != c.open || len(p.LostWithdrawn) != c.withdraw {
			t.Errorf("after %v: open %d withdrawn %d", c.after, len(p.LostNodes), len(p.LostWithdrawn))
		}
	}
}
