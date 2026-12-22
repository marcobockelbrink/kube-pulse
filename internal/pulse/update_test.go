package pulse

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func versioned(os string) nodeOpt {
	return func(n *corev1.Node) { n.Status.NodeInfo.OSImage = os }
}

// readySince sets when the Ready condition last changed.
func readySince(at time.Time) nodeOpt {
	return func(n *corev1.Node) { n.Status.Conditions[0].LastTransitionTime = metav1.NewTime(at) }
}

// after is the point in time d after nt0 (negative: before).
func after(d time.Duration) time.Time { return nt0.Add(d) }

// oldNode is a ready node with version v1, created 100 days ago.
func oldNode(name string, opts ...nodeOpt) *corev1.Node {
	return mkNode(name, 100*day, true, 0, append([]nodeOpt{versioned("v1")}, opts...)...)
}

// feed delivers one state of a node as the informer does and remembers it.
func (c *clockTracker) feed(n *corev1.Node) *corev1.Node {
	if c.last == nil {
		c.last = map[string]*corev1.Node{}
	}
	c.last[n.Name] = n
	c.OnAdd(n)
	return n
}

// change feeds a changed copy of the node's last state at time d.
func (c *clockTracker) change(name string, d time.Duration, opts ...nodeOpt) *corev1.Node {
	c.at(d)
	n := c.last[name].DeepCopy()
	for _, o := range opts {
		o(n)
	}
	return c.feed(n)
}

// remove deletes the node in its last state at time d.
func (c *clockTracker) remove(name string, d time.Duration) {
	c.at(d)
	c.OnDelete(c.last[name])
	delete(c.last, name)
}

// update is one round at the current time: the watch and the node list both
// show exactly these nodes.
func (c *clockTracker) update(nodes ...*corev1.Node) *PlatformUpdate {
	for _, n := range nodes {
		c.feed(n)
	}
	return c.round(nodes...)
}

// round is one round whose node list the watch need not have delivered yet.
func (c *clockTracker) round(nodes ...*corev1.Node) *PlatformUpdate {
	items := make([]corev1.Node, len(nodes))
	for i, n := range nodes {
		items[i] = *n
	}
	return c.platformUpdate(items, c.now, DefaultNodeGrace)
}

// down cordons the node at time d; it stops being ready right away.
func (c *clockTracker) down(name string, d time.Duration) *corev1.Node {
	c.change(name, d, cordoned)
	return c.change(name, d, notReadySince(after(d)))
}

// up brings the node back at time d: ready, no longer cordoned, version os.
func (c *clockTracker) up(name string, d time.Duration, os string) *corev1.Node {
	return c.change(name, d, versioned(os), readySince(after(d)), func(n *corev1.Node) {
		n.Spec.Unschedulable = false
		n.Status.Conditions[0].Status = corev1.ConditionTrue
	})
}

func notReadySince(at time.Time) nodeOpt {
	return func(n *corev1.Node) {
		n.Status.Conditions[0].Status = corev1.ConditionFalse
		readySince(at)(n)
	}
}

// reboot is a planned restart from start to end; the clock stands at end.
func (c *clockTracker) reboot(name string, start, end time.Duration, os string) *corev1.Node {
	c.down(name, start)
	return c.up(name, end, os)
}

// threeNodes returns a synced tracker that has done its first round over the
// old nodes a, b and c.
func threeNodes(t *testing.T) (tr *clockTracker, a, b, c *corev1.Node) {
	t.Helper()
	tr = newTr()
	a, b, c = oldNode("a"), oldNode("b"), oldNode("c")
	tr.base(a, b, c)
	wantNoUpdate(t, "first round", tr.update(a, b, c))
	return tr, a, b, c
}

// runningUpdate is threeNodes after a came back with v2 (0 to 2 min). That
// this starts an update is the statement of TestUpdateNewVersionStarts.
func runningUpdate(t *testing.T) (tr *clockTracker, a, b, c *corev1.Node) {
	t.Helper()
	tr, _, b, c = threeNodes(t)
	a = tr.reboot("a", 0, 2*time.Minute, "v2")
	tr.update(a, b, c)
	return tr, a, b, c
}

func wantNoUpdate(t *testing.T, step string, got *PlatformUpdate) {
	t.Helper()
	if got != nil {
		t.Fatalf("%s: update %+v, want none", step, *got)
	}
}

func wantRunning(t *testing.T, step string, got *PlatformUpdate) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: no update, want one running", step)
	}
}

// clockFormat shows fractions of a second if there are any.
const clockFormat = "15:04:05.999"

func wantUpdate(t *testing.T, step string, got *PlatformUpdate, since time.Time, done, total int) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: no update, want %d of %d since %s", step, done, total, since.Format(clockFormat))
	}
	if !got.Since.Equal(since) || got.Done != done || got.Total != total {
		t.Fatalf("%s: %d of %d since %s, want %d of %d since %s", step,
			got.Done, got.Total, got.Since.Format(clockFormat), done, total, since.Format(clockFormat))
	}
}

// Verhalten: Ein einzelner geplanter Neustart ohne neue Version ist kein
// Update, weder währenddessen noch danach.
func TestUpdateSingleRebootSameVersion(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.down("a", 0)
	tr.at(time.Minute)
	wantNoUpdate(t, "during the outage", tr.update(a, b, c))
	a = tr.up("a", 2*time.Minute, "v1")
	wantNoUpdate(t, "back", tr.update(a, b, c))
	for _, d := range []time.Duration{16 * time.Minute, 18 * time.Minute} {
		tr.at(d)
		wantNoUpdate(t, d.String(), tr.update(a, b, c))
	}
}

// Verhalten: Kommt ein Node nach dem geplanten Neustart mit neuer Version
// zurück, läuft ein Update; es begann mit dem Ausfall.
func TestUpdateNewVersionStarts(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.reboot("a", 0, 2*time.Minute, "v2")
	wantUpdate(t, "a is back with v2", tr.update(a, b, c), nt0, 1, 3)
}

// Verhalten: Auch ohne neue Version läuft ein Update, sobald ein zweiter Node
// geplant ausfällt; der erste zählt mit.
func TestUpdateSecondNodeStarts(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.reboot("a", 0, 2*time.Minute, "v1")
	wantNoUpdate(t, "only a", tr.update(a, b, c))
	b = tr.down("b", 10*time.Minute)
	wantUpdate(t, "b goes down", tr.update(a, b, c), nt0, 1, 3)
}

// Verhalten: Folgt der zweite Node erst nach mehr als 15 Minuten Ruhe, sind
// es zwei einzelne Neustarts.
func TestUpdateSecondNodeTooLate(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.reboot("a", 0, 2*time.Minute, "v1")
	wantNoUpdate(t, "only a", tr.update(a, b, c))
	b = tr.down("b", 22*time.Minute)
	wantNoUpdate(t, "b goes down", tr.update(a, b, c))
}

// Verhalten: Startet derselbe Node zweimal neu, ist er kein zweiter Node.
func TestUpdateFlappingNodeIsNotSecond(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.reboot("a", 0, 2*time.Minute, "v1")
	wantNoUpdate(t, "first restart", tr.update(a, b, c))
	a = tr.down("a", 6*time.Minute)
	wantNoUpdate(t, "second outage", tr.update(a, b, c))
	a = tr.up("a", 8*time.Minute, "v1")
	wantNoUpdate(t, "second restart", tr.update(a, b, c))
}

// Verhalten: Eine Pause von 8 Minuten zwischen zwei Nodes beendet das Update
// nicht.
func TestUpdateSurvivesPause(t *testing.T) {
	tr, a, b, c := runningUpdate(t)
	tr.at(10 * time.Minute)
	wantRunning(t, "8 min quiet", tr.update(a, b, c))
}

// Verhalten: Nach 15 Minuten ohne Aktivität ist das Update zu Ende.
func TestUpdateEndsAfterQuiet(t *testing.T) {
	tr, a, b, c := runningUpdate(t)
	tr.at(16*time.Minute + 59*time.Second)
	wantRunning(t, "14:59 quiet", tr.update(a, b, c))
	tr.at(17*time.Minute + time.Second)
	wantNoUpdate(t, "15:01 quiet", tr.update(a, b, c))
}

// Verhalten: Sind alle Nodes fertig, ist das Update sofort zu Ende.
func TestUpdateEndsWhenAllDone(t *testing.T) {
	tr, a, b, c := runningUpdate(t)
	b = tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
	wantUpdate(t, "b done", tr.update(a, b, c), nt0, 2, 3)
	c = tr.reboot("c", 6*time.Minute, 8*time.Minute, "v2")
	wantNoUpdate(t, "all done", tr.update(a, b, c))
}

// Verhalten: Eine Sperre ohne Neustart ist kein Update.
func TestUpdateCordonAloneIsNothing(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.change("a", 0, cordoned)
	for _, d := range []time.Duration{0, 20 * time.Minute, 60 * time.Minute} {
		tr.at(d)
		wantNoUpdate(t, d.String(), tr.update(a, b, c))
	}
}

// Verhalten: Baut der Autoscaler Nodes ab, ist das kein Update, auch wenn sie
// dabei gesperrt sind und ein neuer Node eine andere Version hat.
func TestUpdateAutoscalerRemovalIsNothing(t *testing.T) {
	tr, _, _, c := threeNodes(t)
	mark := tainted("ToBeDeletedByClusterAutoscaler")
	a, b := tr.change("a", 0, mark), tr.change("b", 0, mark, cordoned)
	wantNoUpdate(t, "marked", tr.update(a, b, c))
	tr.remove("a", 2*time.Minute)
	tr.remove("b", 3*time.Minute)
	wantNoUpdate(t, "removed", tr.update(c))
	tr.at(5 * time.Minute)
	d := mkNode("d", -4*time.Minute, true, 0, versioned("v2"), readySince(after(5*time.Minute)))
	wantNoUpdate(t, "new node", tr.update(c, d))
}

// Verhalten: Wird ein gesperrter Node durch einen neuen mit anderer Version
// ersetzt, läuft ein Update, und der neue zählt als fertig. Mit gleicher
// Version ist es keins.
func TestUpdateReplacement(t *testing.T) {
	replace := func(t *testing.T, os string) *PlatformUpdate {
		tr, _, b, c := threeNodes(t)
		a := tr.change("a", 0, cordoned)
		wantNoUpdate(t, "a cordoned", tr.update(a, b, c))
		tr.remove("a", 3*time.Minute)
		wantNoUpdate(t, "a gone", tr.update(b, c))
		tr.at(5 * time.Minute)
		d := mkNode("d", -4*time.Minute, true, 0, versioned(os), readySince(after(5*time.Minute)))
		return tr.update(b, c, d)
	}
	t.Run("new version", func(t *testing.T) {
		wantUpdate(t, "d is ready", replace(t, "v2"), nt0, 1, 3)
	})
	t.Run("same version", func(t *testing.T) {
		wantNoUpdate(t, "d is ready", replace(t, "v1"))
	})
}

// Verhalten: Wird der letzte alte Node gelöscht, bevor sein Ersatz da ist,
// läuft das Update weiter, bis der Ersatz bereit ist. Kommt keiner, endet es
// nach der Ruhezeit.
func TestUpdateWaitsForLastReplacement(t *testing.T) {
	start := func(t *testing.T) (*clockTracker, *corev1.Node, *corev1.Node) {
		tr, _, b, c := threeNodes(t)
		tr.change("a", 0, cordoned)
		tr.remove("a", time.Minute)
		tr.at(3 * time.Minute)
		d := mkNode("d", -2*time.Minute, true, 0, versioned("v2"), readySince(after(3*time.Minute)))
		wantUpdate(t, "d is ready", tr.update(b, c, d), nt0, 1, 3)
		tr.change("b", 4*time.Minute, cordoned)
		tr.remove("b", 5*time.Minute)
		tr.at(7 * time.Minute)
		e := mkNode("e", -6*time.Minute, true, 0, versioned("v2"), readySince(after(7*time.Minute)))
		wantUpdate(t, "e is ready", tr.update(c, d, e), nt0, 2, 3)
		tr.change("c", 8*time.Minute, cordoned)
		tr.remove("c", 9*time.Minute)
		wantUpdate(t, "c gone, no replacement yet", tr.update(d, e), nt0, 2, 2)
		return tr, d, e
	}
	t.Run("replacement joins", func(t *testing.T) {
		tr, d, e := start(t)
		tr.at(11 * time.Minute)
		f := mkNode("f", -10*time.Minute, false, -10*time.Minute, versioned("v2"))
		wantUpdate(t, "f is joining", tr.update(d, e, f), nt0, 2, 3)
		tr.at(12 * time.Minute)
		f = mkNode("f", -10*time.Minute, true, 0, versioned("v2"), readySince(after(12*time.Minute)))
		wantNoUpdate(t, "f is ready", tr.update(d, e, f))
	})
	t.Run("replacement is replaced", func(t *testing.T) {
		tr, d, _ := start(t)
		tr.change("e", 10*time.Minute, cordoned)
		tr.remove("e", 11*time.Minute)
		tr.at(13 * time.Minute)
		f := mkNode("f", -12*time.Minute, true, 0, versioned("v2"), readySince(after(13*time.Minute)))
		wantUpdate(t, "one is still missing", tr.update(d, f), nt0, 2, 2)
		tr.at(14 * time.Minute)
		g := mkNode("g", -13*time.Minute, true, 0, versioned("v2"), readySince(after(14*time.Minute)))
		wantNoUpdate(t, "all three replaced", tr.update(d, f, g))
	})
	t.Run("no replacement", func(t *testing.T) {
		tr, d, e := start(t)
		tr.at(23 * time.Minute)
		wantUpdate(t, "14 min quiet", tr.update(d, e), nt0, 2, 2)
		tr.at(24*time.Minute + time.Second)
		wantNoUpdate(t, "15 min quiet", tr.update(d, e))
	})
}

// Verhalten: Findet der Agent beim Start ein schon fertiges Update vor, ist es
// zu Ende; ein einzelner Neustart kurz danach gehört nicht mehr dazu.
func TestUpdateRestartAllDoneThenSingleReboot(t *testing.T) {
	tr := newTr()
	a, b := oldNode("a", readySince(after(-8*time.Minute))), oldNode("b", readySince(after(-4*time.Minute)))
	c := oldNode("c", readySince(after(-time.Minute)))
	tr.feed(a)
	tr.feed(b)
	tr.feed(c)
	tr.synced = true
	wantNoUpdate(t, "all done", tr.update(a, b, c))
	wantNoUpdate(t, "a down", tr.update(tr.down("a", 5*time.Minute), b, c))
	wantNoUpdate(t, "a back, same version", tr.update(tr.up("a", 7*time.Minute, "v1"), b, c))
}

// Verhalten: Eine Node-Liste, die älter ist als der Watch, beendet das Update
// nicht: Sie zeigt alle Nodes fertig, der Watch kennt schon den nächsten
// Ausfall oder den Ersatz, der noch beitritt. Die nächste Runde zeigt es wieder.
func TestUpdateOldListDoesNotEndIt(t *testing.T) {
	t.Run("replacement joins", func(t *testing.T) {
		tr, _, b, c := threeNodes(t)
		a := tr.reboot("a", 0, 2*time.Minute, "v2")
		tr.update(a, b, c)
		b = tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
		tr.update(a, b, c)
		tr.change("c", 6*time.Minute, cordoned)
		tr.remove("c", 7*time.Minute)
		d := mkNode("d", -8*time.Minute, false, -8*time.Minute, versioned("v2"))
		tr.at(8 * time.Minute)
		tr.feed(d)
		tr.platformUpdate([]corev1.Node{*a, *b}, tr.now, DefaultNodeGrace)
		tr.at(8*time.Minute + 30*time.Second)
		wantUpdate(t, "next round", tr.update(a, b, d), nt0, 2, 3)
	})
	t.Run("second node goes down", func(t *testing.T) {
		tr, _, _, _ := threeNodes(t)
		a := tr.reboot("a", 0, 2*time.Minute, "v1")
		unplanned := func(name string, d time.Duration) *corev1.Node {
			tr.change(name, d, notReadySince(after(d)))
			return tr.up(name, d+time.Minute, "v1")
		}
		b, c := unplanned("b", 3*time.Minute), unplanned("c", 5*time.Minute)
		wantNoUpdate(t, "only noted", tr.update(a, b, c))
		down := tr.down("b", 8*time.Minute)
		tr.platformUpdate([]corev1.Node{*a, *b, *c}, tr.now, DefaultNodeGrace)
		tr.at(8*time.Minute + 30*time.Second)
		wantUpdate(t, "next round", tr.update(a, down, c), nt0, 2, 3)
	})
}

// Verhalten: Steht der neue Node schon vor der Sperre des alten bereit (GKE,
// Gardener), beginnt das Update mit seiner Erstellung, und er zählt als fertig.
func TestUpdateSurgeNodeCounts(t *testing.T) {
	tr := newTr()
	a, b, c := oldNode("a"), oldNode("b"), oldNode("c")
	tr.at(-10 * time.Minute)
	tr.base(a, b, c)
	wantNoUpdate(t, "first round", tr.update(a, b, c))
	tr.at(-4 * time.Minute)
	d := mkNode("d", 5*time.Minute, true, 0, versioned("v2"), readySince(after(-4*time.Minute)))
	wantNoUpdate(t, "d joined", tr.update(a, b, c, d))
	a = tr.change("a", 0, cordoned)
	wantNoUpdate(t, "a cordoned", tr.update(a, b, c, d))
	tr.remove("a", 3*time.Minute)
	wantUpdate(t, "a gone", tr.update(b, c, d), after(-5*time.Minute), 1, 3)
}

// Verhalten: Kubernetes-Zeiten haben nur ganze Sekunden, die Uhr des Agenten
// nicht. Ein Node, der in derselben Sekunde wie die Sperre erstellt oder
// wieder bereit wurde, zählt trotzdem als fertig.
func TestUpdateSameSecondCounts(t *testing.T) {
	t.Run("created", func(t *testing.T) {
		tr, _, b, c := threeNodes(t)
		a := tr.change("a", 700*time.Millisecond, cordoned)
		wantNoUpdate(t, "a cordoned", tr.update(a, b, c))
		tr.at(time.Minute)
		d := mkNode("d", 0, true, 0, versioned("v2"), readySince(after(time.Minute)))
		wantNoUpdate(t, "d joined", tr.update(a, b, c, d))
		tr.remove("a", 3*time.Minute)
		wantUpdate(t, "a gone", tr.update(b, c, d), nt0, 1, 3)
	})
	// Here only whole seconds help: c is too old for the look-back at new
	// nodes, and after a seen end the begin is not extended backwards.
	t.Run("ready again", func(t *testing.T) {
		tr, a, b, c := runningUpdate(t)
		b = tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
		tr.update(a, b, c)
		c = tr.reboot("c", 6*time.Minute, 8*time.Minute, "v2")
		wantNoUpdate(t, "all done", tr.update(a, b, c))

		// c drops out unplanned and is back at 30:00, a is cordoned at 30:00.7.
		tr.change("c", 29*time.Minute, notReadySince(after(29*time.Minute)))
		c = tr.up("c", 30*time.Minute, "v2")
		a = tr.change("a", 30*time.Minute+700*time.Millisecond, cordoned)
		wantNoUpdate(t, "a cordoned", tr.update(a, b, c))
		tr.remove("a", 33*time.Minute)
		wantNoUpdate(t, "a gone", tr.update(b, c))
		tr.at(35 * time.Minute)
		d := mkNode("d", -34*time.Minute, true, 0, versioned("v3"), readySince(after(35*time.Minute)))
		wantUpdate(t, "d is ready", tr.update(b, c, d), after(30*time.Minute), 2, 3)
	})
}

// Verhalten: Meldet ein Node nach dem Neustart keine Versionen, gilt das nicht
// als neue Version.
func TestUpdateEmptyVersionsAreNoChange(t *testing.T) {
	tr, _, b, c := threeNodes(t)
	a := tr.reboot("a", 0, 2*time.Minute, "")
	wantNoUpdate(t, "a is back without versions", tr.update(a, b, c))
}

// Verhalten: Langes Leerräumen hält das Update, aber höchstens für die
// Wartungsfrist; danach laufen die 15 Minuten weiter.
func TestUpdateLongDrainHoldsOn(t *testing.T) {
	tr, a, _, c := runningUpdate(t)
	b := tr.change("b", 5*time.Minute, cordoned)
	tr.at(34 * time.Minute)
	wantRunning(t, "29 min of draining", tr.update(a, b, c))
	tr.at(60 * time.Minute)
	wantNoUpdate(t, "55 min of draining", tr.update(a, b, c))
}

// Verhalten: Fällt während des Updates ein Node ohne Sperre aus, ist die Ampel
// rot; das Update wird weiter gemeldet.
func TestUpdateUnplannedOutageStaysRed(t *testing.T) {
	tr, a, b, _ := runningUpdate(t)
	c := tr.change("c", 3*time.Minute, notReadySince(after(3*time.Minute)))
	tr.at(4 * time.Minute)
	p := collectNodes(t, Options{Nodes: tr.NodeTracker}, tr.now, a, b, c)
	if p.Status != StatusRed {
		t.Fatalf("status %v, want red", p.Status)
	}
	wantRunning(t, "c is down", p.PlatformUpdate)
}

// Verhalten: Das Update ändert die Ampel nicht; ein abstürzender Pod macht sie
// weiter gelb.
func TestUpdateLeavesLightAlone(t *testing.T) {
	tr, a, b, c := runningUpdate(t)
	tr.at(3 * time.Minute)
	cs := fake.NewSimpleClientset(a, b, c, crashPod("shop", "web", corev1.PodRunning, 5, tr.now, false))
	p, err := CollectWith(context.Background(), cs, Options{Nodes: tr.NodeTracker, Now: func() time.Time { return tr.now }})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusYellow {
		t.Fatalf("status %v, want yellow", p.Status)
	}
	wantRunning(t, "a pod crashes", p.PlatformUpdate)
}

// Verhalten: Ohne synchronen Watch gibt es kein Update.
func TestUpdateNeedsSyncedWatch(t *testing.T) {
	tr := newTr()
	a, b, c := oldNode("a"), oldNode("b"), oldNode("c")
	wantNoUpdate(t, "first round", tr.update(a, b, c))
	a = tr.reboot("a", 0, 2*time.Minute, "v2")
	wantNoUpdate(t, "a is back with v2", tr.update(a, b, c))
}

// restarted is a new agent at nt0 that finds these nodes; it returns the
// result of its first round.
func restarted(nodes ...*corev1.Node) (*clockTracker, *PlatformUpdate) {
	tr := newTr()
	tr.base(nodes...)
	return tr, tr.update(nodes...)
}

// longReady is an old node that has been ready for 90 days.
func longReady(name string, opts ...nodeOpt) *corev1.Node {
	return oldNode(name, append([]nodeOpt{readySince(after(-90 * day))}, opts...)...)
}

// backSince is an old node that became ready again at time d.
func backSince(name string, d time.Duration) *corev1.Node {
	return oldNode(name, readySince(after(d)))
}

// Verhalten: Zieht der Agent mitten im Update um, meldet er es weiter, mit dem
// richtigen Beginn und Stand.
func TestUpdateRestartMidway(t *testing.T) {
	_, u := restarted(backSince("a", -12*time.Minute), backSince("b", -4*time.Minute),
		longReady("c"), longReady("d"), longReady("e"))
	wantUpdate(t, "first round", u, after(-12*time.Minute), 2, 5)
}

// Verhalten: Findet der neue Agent nur einen neu gestarteten Node vor, ist das
// noch kein Update; der nächste geplante Ausfall macht eins daraus, das beim
// ersten Node begann.
func TestUpdateRestartOneRebooted(t *testing.T) {
	a, c := backSince("a", -4*time.Minute), longReady("c")
	tr, u := restarted(a, longReady("b"), c)
	wantNoUpdate(t, "first round", u)
	b := tr.down("b", 3*time.Minute)
	wantUpdate(t, "b goes down", tr.update(a, b, c), after(-4*time.Minute), 1, 3)
}

// Verhalten: Wird beim Start des Agenten gerade ein Node leergeräumt, genügt
// ein fertiger Node, auch wenn der schon 20 Minuten zurück ist.
func TestUpdateRestartWhileDraining(t *testing.T) {
	_, u := restarted(backSince("a", -20*time.Minute), longReady("b", cordoned), longReady("c"))
	wantUpdate(t, "first round", u, after(-20*time.Minute), 1, 3)
}

// Verhalten: Startet beim Start des Agenten gerade ein Node geplant neu, genügt
// ein fertiger Node davor.
func TestUpdateRestartWhileRebooting(t *testing.T) {
	_, u := restarted(backSince("a", -14*time.Minute),
		oldNode("b", cordoned, notReadySince(after(-2*time.Minute))), longReady("c"))
	wantUpdate(t, "first round", u, after(-14*time.Minute), 1, 3)
}

// Verhalten: Ist der vorgefundene Neustart der erste, ist es noch kein Update.
func TestUpdateRestartFirstNodeDown(t *testing.T) {
	_, u := restarted(longReady("a"), oldNode("b", cordoned, notReadySince(after(-2*time.Minute))), longReady("c"))
	wantNoUpdate(t, "first round", u)
}

// Verhalten: Neue Nodes nach einer Skalierung sind für einen neu gestarteten
// Agenten kein Update.
func TestUpdateRestartAfterScaleUp(t *testing.T) {
	fresh := func(name string) *corev1.Node {
		return mkNode(name, 6*time.Minute, true, 0, versioned("v1"), readySince(after(-5*time.Minute)))
	}
	_, u := restarted(longReady("a"), longReady("b"), longReady("c"), fresh("x"), fresh("y"))
	wantNoUpdate(t, "first round", u)
}

// Verhalten: Sind beim Start des Agenten schon alle Nodes durch, läuft kein
// Update mehr.
func TestUpdateRestartAllDone(t *testing.T) {
	_, u := restarted(backSince("a", -12*time.Minute), backSince("b", -8*time.Minute), backSince("c", -4*time.Minute))
	wantNoUpdate(t, "first round", u)
}

// Verhalten: Hat der Agent das Ende eines Updates gesehen, beginnt das nächste
// neu und wird nicht an das alte angehängt.
func TestUpdateNoChainAfterSeenEnd(t *testing.T) {
	tr, a, b, c := runningUpdate(t)
	b = tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
	tr.update(a, b, c)
	c = tr.reboot("c", 6*time.Minute, 8*time.Minute, "v2")
	wantNoUpdate(t, "all done", tr.update(a, b, c))

	a = tr.reboot("a", 13*time.Minute, 15*time.Minute, "v2")
	wantNoUpdate(t, "a again, same version", tr.update(a, b, c))
	b = tr.down("b", 16*time.Minute)
	wantUpdate(t, "b again", tr.update(a, b, c), after(13*time.Minute), 1, 3)
}

// flap lets the node fail from start to end; a cordon stays.
func (c *clockTracker) flap(name string, start, end time.Duration) *corev1.Node {
	c.change(name, start, notReadySince(after(start)))
	return c.back(name, end)
}

// back makes the node ready again at time d; a cordon stays.
func (c *clockTracker) back(name string, d time.Duration) *corev1.Node {
	return c.change(name, d, readySince(after(d)), func(n *corev1.Node) {
		n.Status.Conditions[0].Status = corev1.ConditionTrue
	})
}

// Verhalten: Verschwindet als zweiter ein seit Tagen gesperrter Node, bleibt
// der Beginn beim ersten; ein Neustart von vor Tagen zählt nicht als fertig.
func TestUpdateOldCordonOfSecondNodeKeepsBegin(t *testing.T) {
	tr, _, _, _ := threeNodes(t)
	tr.change("b", 0, cordoned)
	c := tr.flap("c", 2*day, 2*day+2*time.Minute)
	a := tr.reboot("a", 5*day, 5*day+2*time.Minute, "v1")
	wantNoUpdate(t, "only a", tr.update(a, tr.last["b"], c))
	tr.remove("b", 5*day+7*time.Minute)
	wantUpdate(t, "b gone", tr.update(a, c), after(5*day), 1, 2)
}

// Verhalten: Beim Ersatz zählt die Sperre höchstens für die Wartungsfrist vor
// dem Verschwinden. Ein Node, der lange davor dazukam, ist kein Ersatz.
func TestUpdateOldCordonOfFirstNodeIsCapped(t *testing.T) {
	t.Run("node added a day before", func(t *testing.T) {
		tr, _, b, c := threeNodes(t)
		tr.change("a", 0, cordoned)
		tr.at(4*day + time.Minute)
		d := tr.feed(mkNode("d", -4*day, true, 0, versioned("v2"), readySince(tr.now)))
		tr.remove("a", 5*day)
		wantNoUpdate(t, "a gone", tr.update(b, c, d))
	})
	t.Run("replaced afterwards", func(t *testing.T) {
		tr, _, b, c := threeNodes(t)
		tr.change("a", 0, cordoned)
		tr.remove("a", 5*time.Hour)
		tr.at(5*time.Hour + 2*time.Minute)
		d := mkNode("d", -5*time.Hour-time.Minute, true, 0, versioned("v2"), readySince(tr.now))
		wantUpdate(t, "d is ready", tr.update(b, c, d), after(4*time.Hour+30*time.Minute), 1, 3)
	})
}

// Verhalten: Ein dauerhaft gesperrter, defekter Node, der immer wieder
// ausfällt, macht aus dem Neustart eines anderen kein Update.
func TestUpdateFlappingCordonedNodeIsNotSecond(t *testing.T) {
	tr, _, _, c := threeNodes(t)
	tr.change("b", 0, cordoned)
	tr.flap("b", 10*time.Minute, 12*time.Minute)
	a := tr.reboot("a", 2*day, 2*day+2*time.Minute, "v1")
	for m := 5 * time.Minute; m < time.Hour; m += 10 * time.Minute {
		b := tr.change("b", 2*day+m, notReadySince(after(2*day+m)))
		wantNoUpdate(t, "b down after "+m.String(), tr.update(a, b, c))
		b = tr.back("b", 2*day+m+2*time.Minute)
		wantNoUpdate(t, "b back after "+m.String(), tr.update(a, b, c))
	}
}

// Verhalten: Je Sperre zählt nur der erste Ausfall. Fällt der Node danach
// weiter aus, hält er das Update weder als Aktivität noch als Pause fest.
func TestUpdateFlappingCordonedNodeDoesNotHoldOn(t *testing.T) {
	tr, a, _, c := runningUpdate(t)
	tr.change("b", 5*time.Minute, cordoned)
	tr.flap("b", 6*time.Minute, 8*time.Minute)
	tr.flap("b", 14*time.Minute, 16*time.Minute)
	b := tr.change("b", 20*time.Minute, notReadySince(after(20*time.Minute)))
	tr.at(22 * time.Minute)
	wantRunning(t, "14 min after the first outage", tr.update(a, b, c))
	tr.at(24 * time.Minute)
	wantNoUpdate(t, "16 min after the first outage", tr.update(a, b, c))
}

// Verhalten: Der Agent leitet das Update erst ab, wenn der Watch alle Nodes
// geliefert hat, nicht aus einem halben Stand.
func TestUpdateRestartWaitsForSyncedWatch(t *testing.T) {
	a, b, c := backSince("a", -12*time.Minute), backSince("b", -4*time.Minute), longReady("c")
	tr := newTr()
	tr.OnAdd(a)
	wantNoUpdate(t, "only a delivered", tr.round(a, b, c))
	tr.base(b, c)
	tr.at(10 * time.Second)
	wantUpdate(t, "synced", tr.round(a, b, c), after(-12*time.Minute), 2, 3)
}

// Verhalten: Ein vorgefundener Node, der zurück, aber noch gesperrt ist, hält
// das Update über die erste Runde hinaus.
func TestUpdateRestartBackButStillCordoned(t *testing.T) {
	a, b, c := backSince("a", -25*time.Minute), backSince("b", -20*time.Minute), longReady("c")
	cordoned(b)
	tr, u := restarted(a, b, c)
	wantUpdate(t, "first round", u, after(-25*time.Minute), 1, 3)
	tr.at(10 * time.Second)
	wantUpdate(t, "second round", tr.update(a, b, c), after(-25*time.Minute), 1, 3)
}

// Verhalten: Hat die Liste das Ende schon gezeigt, macht der nachhinkende
// Watch aus demselben Ausfall oder Ersatz kein neues Update.
func TestUpdateWatchBehindListAfterEnd(t *testing.T) {
	t.Run("restart", func(t *testing.T) {
		tr, a, _, _ := runningUpdate(t)
		b := tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
		tr.update(a, b, tr.last["c"])
		tr.at(8 * time.Minute)
		c := oldNode("c", versioned("v2"), readySince(after(8*time.Minute)))
		wantNoUpdate(t, "all done in the list", tr.round(a, b, c))

		late := 8*time.Minute + time.Second
		tr.change("c", late, cordoned)
		tr.change("c", late, notReadySince(after(6*time.Minute)))
		wantNoUpdate(t, "outage delivered", tr.round(a, b, c))
		tr.at(late + time.Second)
		wantNoUpdate(t, "return delivered", tr.update(a, b, c))
	})
	t.Run("replacement", func(t *testing.T) {
		tr, a, _, _ := runningUpdate(t)
		b := tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
		tr.change("c", 6*time.Minute, cordoned)
		tr.at(7 * time.Minute)
		d := tr.feed(mkNode("d", -6*time.Minute, true, 0, versioned("v2"), readySince(tr.now)))
		wantRunning(t, "c still there", tr.round(a, b, tr.last["c"], d))
		tr.at(8 * time.Minute)
		wantNoUpdate(t, "all done in the list", tr.round(a, b, d))
		tr.remove("c", 8*time.Minute+time.Second)
		wantNoUpdate(t, "removal delivered", tr.round(a, b, d))
	})
}

// Verhalten: Ein neuer Ausfall in derselben Sekunde wie das Ende gehört nicht
// zum alten Update und zählt.
func TestUpdateOutageInSecondOfEndCounts(t *testing.T) {
	tr, a, _, _ := runningUpdate(t)
	b := tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
	c := tr.reboot("c", 6*time.Minute, 8*time.Minute+700*time.Millisecond, "v2")
	wantNoUpdate(t, "all done", tr.update(a, b, c))

	tr.change("a", 8*time.Minute+900*time.Millisecond, cordoned, notReadySince(after(8*time.Minute)))
	a = tr.up("a", 10*time.Minute, "v2")
	wantNoUpdate(t, "a again, same version", tr.update(a, b, c))
	b = tr.down("b", 11*time.Minute)
	got := tr.update(a, b, c)
	wantRunning(t, "b again", got)
	if !got.Since.Equal(after(8 * time.Minute)) {
		t.Fatalf("since %s, want 12:08:00", got.Since.Format(clockFormat))
	}
}

// Verhalten: Verschwindet der letzte offene Node ungeplant, ist das Update
// sofort zu Ende, auch wenn bis zum nächsten Neustart keine Runde läuft.
func TestUpdateEndsWhenLastOpenNodeLeaves(t *testing.T) {
	tr, _, _, _ := runningUpdate(t)
	b := tr.reboot("b", 3*time.Minute, 5*time.Minute, "v2")
	tr.remove("c", 6*time.Minute)
	a := tr.down("a", 8*time.Minute)
	wantNoUpdate(t, "a restarts afterwards", tr.update(a, b))
}
