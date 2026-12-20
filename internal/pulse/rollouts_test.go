package pulse

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// len is the number of objects the clock currently times (tests only).
func (c *RolloutClock) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func i32(v int32) *int32 { return &v }

func controllerRef(kind, name string, uid types.UID) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: kind, Name: name, UID: uid, Controller: &yes}}
}

func deadlineExceeded(since time.Duration) appsv1.DeploymentCondition {
	return appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse,
		Reason: "ProgressDeadlineExceeded", LastTransitionTime: ago(since)}
}

func deployment(name string, replicas *int32, conds ...appsv1.DeploymentCondition) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID("dep-" + name)},
		Spec: appsv1.DeploymentSpec{Replicas: replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}}},
		Status: appsv1.DeploymentStatus{Conditions: conds},
	}
}

func replicaSet(d *appsv1.Deployment, name, revision string) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
		Namespace: d.Namespace, Name: name, UID: types.UID("rs-" + name),
		Labels:          map[string]string{"app": d.Name},
		Annotations:     map[string]string{"deployment.kubernetes.io/revision": revision},
		OwnerReferences: controllerRef("Deployment", d.Name, d.UID),
	}}
}

// ownedPod is a running pod controlled by owner; ready sets its Ready condition.
func ownedPod(name string, owner []metav1.OwnerReference, labels map[string]string, ready bool) *corev1.Pod {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID("pod-" + name),
			Labels: labels, OwnerReferences: owner},
		Status: corev1.PodStatus{
			Phase:             corev1.PodRunning,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: status}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
		},
	}
}

func rsPod(name string, rs *appsv1.ReplicaSet, ready bool) *corev1.Pod {
	return ownedPod(name, controllerRef("ReplicaSet", rs.Name, rs.UID), nil, ready)
}

// crashLoop turns pod into a crash-looping pod with restarts restarts.
func crashLoop(pod *corev1.Pod, restarts int32) *corev1.Pod {
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", RestartCount: restarts,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}
	return pod
}

func statefulSet(name string, replicas int32, current, update string, ready, updated int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID("sts-" + name)},
		Spec: appsv1.StatefulSetSpec{Replicas: i32(replicas),
			UpdateStrategy: appsv1.StatefulSetUpdateStrategy{Type: appsv1.RollingUpdateStatefulSetStrategyType}},
		Status: appsv1.StatefulSetStatus{Replicas: replicas, CurrentRevision: current, UpdateRevision: update,
			ReadyReplicas: ready, UpdatedReplicas: updated},
	}
}

func stsPod(name string, sts *appsv1.StatefulSet, revision string, ready bool) *corev1.Pod {
	return ownedPod(name, controllerRef("StatefulSet", sts.Name, sts.UID),
		map[string]string{"controller-revision-hash": revision}, ready)
}

func daemonSet(name string, generation, observed int64, desired, updated, unavailable int32) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID("ds-" + name), Generation: generation},
		Spec:       appsv1.DaemonSetSpec{UpdateStrategy: appsv1.DaemonSetUpdateStrategy{Type: appsv1.RollingUpdateDaemonSetStrategyType}},
		Status: appsv1.DaemonSetStatus{ObservedGeneration: observed, DesiredNumberScheduled: desired,
			UpdatedNumberScheduled: updated, NumberUnavailable: unavailable},
	}
}

func dsPod(name string, ds *appsv1.DaemonSet, generation int64, ready bool) *corev1.Pod {
	return ownedPod(name, controllerRef("DaemonSet", ds.Name, ds.UID),
		map[string]string{"pod-template-generation": fmt.Sprint(generation)}, ready)
}

func rolloutCluster(objs ...runtime.Object) *fake.Clientset {
	return fake.NewSimpleClientset(append(objs, readyNode("n1"))...)
}

// roundAt runs one collection at testNow+offset with clock.
func roundAt(t *testing.T, cs *fake.Clientset, clock *RolloutClock, offset time.Duration) Pulse {
	t.Helper()
	at := testNow.Add(offset)
	p, err := CollectWith(context.Background(), cs, Options{Rollouts: clock, Now: func() time.Time { return at }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDeploymentDeadlineNotReady(t *testing.T) {
	d := deployment("web", i32(3), deadlineExceeded(15*time.Minute))
	// Revision 10 is newer than 9: compared as numbers, not as text.
	oldRS, newRS := replicaSet(d, "web-old", "9"), replicaSet(d, "web-new", "10")
	notController := rsPod("web-new-stray", newRS, false)
	notController.OwnerReferences[0].Controller = nil
	cs := rolloutCluster(d, oldRS, newRS,
		rsPod("web-old-a", oldRS, true), rsPod("web-old-b", oldRS, true), rsPod("web-old-c", oldRS, true),
		rsPod("web-new-a", newRS, true), rsPod("web-new-b", newRS, false), rsPod("web-new-c", newRS, false),
		notController)

	p := roundAt(t, cs, NewRolloutClock(), 0)
	if p.Status != StatusYellow || p.RolloutsStuck != 1 || len(p.StuckRollouts) != 1 {
		t.Fatalf("status %v, stuck %d: %+v", p.Status, p.RolloutsStuck, p.StuckRollouts)
	}
	want := StuckRollout{Namespace: "ns", Name: "web", Kind: KindDeployment, Reason: RolloutNotReady,
		Ready: 1, Updated: 3, Desired: 3, Since: testNow.Add(-15 * time.Minute)}
	if got := p.StuckRollouts[0]; got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestDeploymentDeadlineCrashing(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(12*time.Minute))
	oldRS, newRS := replicaSet(d, "web-old", "1"), replicaSet(d, "web-new", "2")
	cs := rolloutCluster(d, oldRS, newRS, rsPod("web-old-a", oldRS, true),
		crashLoop(rsPod("web-new-a", newRS, false), 5))

	p := roundAt(t, cs, NewRolloutClock(), 0)
	if p.Status != StatusYellow || len(p.StuckRollouts) != 1 {
		t.Fatalf("status %v: %+v", p.Status, p.StuckRollouts)
	}
	if got := p.StuckRollouts[0]; got.Reason != RolloutCrashing || got.Restarts != 5 || got.Updated != 1 || got.Ready != 0 {
		t.Errorf("rollout: %+v", got)
	}
	if p.PodsCrashing != 1 || len(p.CrashingPods) != 1 || p.CrashingPods[0].Rollout != "web" {
		t.Errorf("crashing pods %d: %+v", p.PodsCrashing, p.CrashingPods)
	}
}

func TestDeploymentDeadlineNoNewPods(t *testing.T) {
	scaledDown := deployment("zero", i32(0), deadlineExceeded(20*time.Minute))
	noReplicas := deployment("nil", nil, deadlineExceeded(20*time.Minute))
	cs := rolloutCluster(scaledDown, replicaSet(scaledDown, "zero-new", "3"), noReplicas)

	p := roundAt(t, cs, NewRolloutClock(), 0)
	if len(p.StuckRollouts) != 2 {
		t.Fatalf("stuck: %+v", p.StuckRollouts)
	}
	got := map[string]StuckRollout{}
	for _, r := range p.StuckRollouts {
		got[r.Name] = r
	}
	if r := got["zero"]; r.Reason != RolloutDeadline || r.Desired != 0 || r.Updated != 0 {
		t.Errorf("scaled down: %+v", r)
	}
	if r := got["nil"]; r.Reason != RolloutDeadline || r.Desired != 1 || r.Updated != 0 {
		t.Errorf("nil replicas: %+v", r)
	}
}

func TestDeploymentPausedNotStuck(t *testing.T) {
	d := deployment("web", i32(2), deadlineExceeded(time.Hour))
	d.Spec.Paused = true
	p := roundAt(t, rolloutCluster(d), NewRolloutClock(), 0)
	if p.Status != StatusGreen || p.RolloutsStuck != 0 || len(p.StuckRollouts) != 0 {
		t.Errorf("status %v: %+v", p.Status, p.StuckRollouts)
	}
}

func TestDeploymentProgressingNotStuck(t *testing.T) {
	d := deployment("web", i32(2), appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing,
		Status: corev1.ConditionTrue, Reason: "ReplicaSetUpdated", LastTransitionTime: ago(time.Hour)})
	newRS := replicaSet(d, "web-new", "2")
	p := roundAt(t, rolloutCluster(d, newRS, rsPod("web-new-a", newRS, false)), NewRolloutClock(), 0)
	if p.Status != StatusGreen || p.RolloutsStuck != 0 || len(p.StuckRollouts) != 0 {
		t.Errorf("status %v: %+v", p.Status, p.StuckRollouts)
	}
}

func TestOldReplicaSetCrashIgnored(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	oldRS, newRS := replicaSet(d, "web-old", "1"), replicaSet(d, "web-new", "2")
	cs := rolloutCluster(d, oldRS, newRS,
		crashLoop(rsPod("web-old-a", oldRS, false), 7), rsPod("web-new-a", newRS, false))

	p := roundAt(t, cs, NewRolloutClock(), 0)
	if len(p.CrashingPods) != 1 || p.CrashingPods[0].Rollout != "" {
		t.Errorf("crashing pods: %+v", p.CrashingPods)
	}
	if len(p.StuckRollouts) != 1 || p.StuckRollouts[0].Reason != RolloutNotReady || p.StuckRollouts[0].Restarts != 0 {
		t.Errorf("stuck: %+v", p.StuckRollouts)
	}
}

func TestStatefulSetStuckAfterTenMinutes(t *testing.T) {
	sts := statefulSet("db", 3, "db-1", "db-2", 2, 1)
	cs := rolloutCluster(sts, stsPod("db-0", sts, "db-1", true), stsPod("db-1", sts, "db-1", true),
		stsPod("db-2", sts, "db-2", false))
	clock := NewRolloutClock()

	for _, at := range []time.Duration{0, 9 * time.Minute} {
		if p := roundAt(t, cs, clock, at); p.Status != StatusGreen || len(p.StuckRollouts) != 0 {
			t.Fatalf("+%v: status %v: %+v", at, p.Status, p.StuckRollouts)
		}
	}
	p := roundAt(t, cs, clock, 10*time.Minute)
	if p.Status != StatusYellow || p.RolloutsStuck != 1 {
		t.Fatalf("+10m: status %v: %+v", p.Status, p.StuckRollouts)
	}
	want := StuckRollout{Namespace: "ns", Name: "db", Kind: KindStatefulSet, Reason: RolloutNotReady,
		Ready: 0, Updated: 1, Desired: 3, Since: testNow}
	if got := p.StuckRollouts[0]; got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}

	// The rollout finishes.
	sts.Status.CurrentRevision, sts.Status.ReadyReplicas, sts.Status.UpdatedReplicas = "db-2", 3, 3
	if _, err := cs.AppsV1().StatefulSets("ns").UpdateStatus(context.Background(), sts, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if p := roundAt(t, cs, clock, 11*time.Minute); p.Status != StatusGreen || len(p.StuckRollouts) != 0 {
		t.Errorf("done: status %v: %+v", p.Status, p.StuckRollouts)
	}
	if n := clock.len(); n != 0 {
		t.Errorf("clock keeps %d entries after the rollout finished", n)
	}
}

func TestStatefulSetNewRevisionRestartsClock(t *testing.T) {
	sts := statefulSet("db", 1, "db-1", "db-2", 0, 0)
	cs := rolloutCluster(sts)
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)

	sts.Status.UpdateRevision = "db-3"
	if _, err := cs.AppsV1().StatefulSets("ns").UpdateStatus(context.Background(), sts, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	roundAt(t, cs, clock, 8*time.Minute)
	if p := roundAt(t, cs, clock, 12*time.Minute); p.Status != StatusGreen || len(p.StuckRollouts) != 0 {
		t.Fatalf("+12m: status %v: %+v", p.Status, p.StuckRollouts)
	}
	p := roundAt(t, cs, clock, 18*time.Minute)
	if len(p.StuckRollouts) != 1 || !p.StuckRollouts[0].Since.Equal(testNow.Add(8*time.Minute)) {
		t.Errorf("+18m: %+v", p.StuckRollouts)
	}
}

func TestStatefulSetPartitionNotStuck(t *testing.T) {
	staged := statefulSet("staged", 3, "s-1", "s-2", 3, 1)
	staged.Spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{Partition: i32(2)}
	// Same partition, but not even the one pod above it is updated: stuck.
	behind := statefulSet("behind", 3, "b-1", "b-2", 3, 0)
	behind.Spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{Partition: i32(2)}
	cs := rolloutCluster(staged, behind)
	clock := NewRolloutClock()

	roundAt(t, cs, clock, 0)
	p := roundAt(t, cs, clock, 30*time.Minute)
	if len(p.StuckRollouts) != 1 || p.StuckRollouts[0].Name != "behind" {
		t.Errorf("stuck: %+v", p.StuckRollouts)
	}
}

func TestOnDeleteNeverStuck(t *testing.T) {
	sts := statefulSet("db", 3, "db-1", "db-2", 1, 0)
	sts.Spec.UpdateStrategy = appsv1.StatefulSetUpdateStrategy{Type: appsv1.OnDeleteStatefulSetStrategyType}
	ds := daemonSet("agent", 2, 2, 3, 0, 2)
	ds.Spec.UpdateStrategy = appsv1.DaemonSetUpdateStrategy{Type: appsv1.OnDeleteDaemonSetStrategyType}
	cs := rolloutCluster(sts, ds)
	clock := NewRolloutClock()

	for _, at := range []time.Duration{0, 30 * time.Minute, 60 * time.Minute} {
		if p := roundAt(t, cs, clock, at); p.Status != StatusGreen || len(p.StuckRollouts) != 0 {
			t.Fatalf("+%v: status %v: %+v", at, p.Status, p.StuckRollouts)
		}
	}
	if n := clock.len(); n != 0 {
		t.Errorf("clock times %d OnDelete objects", n)
	}
}

func TestDaemonSetUnavailableTenMinutes(t *testing.T) {
	ds := daemonSet("agent", 4, 4, 3, 3, 1)
	pending := daemonSet("pending", 5, 4, 3, 0, 3) // controller has not seen generation 5 yet
	cs := rolloutCluster(ds, pending,
		dsPod("agent-a", ds, 4, true), dsPod("agent-b", ds, 4, true), dsPod("agent-c", ds, 4, false),
		dsPod("agent-old", ds, 3, false))
	clock := NewRolloutClock()

	if p := roundAt(t, cs, clock, 0); len(p.StuckRollouts) != 0 {
		t.Fatalf("+0: %+v", p.StuckRollouts)
	}
	p := roundAt(t, cs, clock, 10*time.Minute)
	if p.Status != StatusYellow || p.RolloutsStuck != 1 || len(p.StuckRollouts) != 1 {
		t.Fatalf("+10m: status %v: %+v", p.Status, p.StuckRollouts)
	}
	want := StuckRollout{Namespace: "ns", Name: "agent", Kind: KindDaemonSet, Reason: RolloutNotReady,
		Ready: 2, Updated: 3, Desired: 3, Since: testNow}
	if got := p.StuckRollouts[0]; got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if p := roundAt(t, cs, clock, time.Hour); p.RolloutsStuck != 1 {
		t.Errorf("+1h: %+v", p.StuckRollouts)
	}
}

func TestRolloutClockForgetsVanished(t *testing.T) {
	sts := statefulSet("db", 1, "db-1", "db-2", 0, 0)
	cs := rolloutCluster(sts)
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)
	if n := clock.len(); n != 1 {
		t.Fatalf("clock times %d objects, want 1", n)
	}
	if err := cs.AppsV1().StatefulSets("ns").Delete(context.Background(), "db", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	roundAt(t, cs, clock, time.Minute)
	if n := clock.len(); n != 0 {
		t.Errorf("clock keeps %d entries for a deleted object", n)
	}
}

func TestRolloutsWithoutClockOnlyDeployments(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	sts := statefulSet("db", 1, "db-1", "db-2", 0, 0)
	cs := rolloutCluster(d, sts)
	for _, at := range []time.Duration{0, time.Hour} {
		p := roundAt(t, cs, nil, at)
		if len(p.StuckRollouts) != 1 || p.StuckRollouts[0].Kind != KindDeployment {
			t.Errorf("+%v: %+v", at, p.StuckRollouts)
		}
	}
}

func TestRolloutsListForbidden(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	cs := rolloutCluster(d)
	cs.PrependReactor("list", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "", fmt.Errorf("no RBAC"))
	})
	p, err := CollectWith(context.Background(), cs, Options{Rollouts: NewRolloutClock(), Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatalf("collect failed: %v", err)
	}
	if p.RolloutError == nil || !apierrors.IsForbidden(p.RolloutError) {
		t.Errorf("rollout error: %v", p.RolloutError)
	}
	if p.Status != StatusGreen || p.RolloutsStuck != 0 || len(p.StuckRollouts) != 0 {
		t.Errorf("status %v: %+v", p.Status, p.StuckRollouts)
	}
}

func TestStuckRolloutsCapAndOrder(t *testing.T) {
	var objs []runtime.Object
	for i := 0; i < 25; i++ {
		objs = append(objs, deployment(fmt.Sprintf("dep-%02d", i), i32(1), deadlineExceeded(time.Duration(i+11)*time.Minute)))
	}
	p := roundAt(t, rolloutCluster(objs...), NewRolloutClock(), 0)
	if p.RolloutsStuck != 25 || len(p.StuckRollouts) != MaxListed {
		t.Fatalf("stuck %d, listed %d", p.RolloutsStuck, len(p.StuckRollouts))
	}
	if first, last := p.StuckRollouts[0].Name, p.StuckRollouts[MaxListed-1].Name; first != "dep-24" || last != "dep-05" {
		t.Errorf("order: first %s, last %s", first, last)
	}
}

func TestRolloutTextSanitised(t *testing.T) {
	name := "web\x1b[31m\n" + strings.Repeat("x", 300)
	d := deployment(name, i32(1), deadlineExceeded(15*time.Minute))
	d.Spec.Selector.MatchLabels["app"] = "web" // the name is no valid label value
	newRS := replicaSet(d, "web-new", "1")
	newRS.Labels["app"] = "web"
	cs := rolloutCluster(d, newRS, crashLoop(rsPod("web-new-a", newRS, false), 3))

	p := roundAt(t, cs, NewRolloutClock(), 0)
	if len(p.StuckRollouts) != 1 || len(p.CrashingPods) != 1 {
		t.Fatalf("stuck %+v, crashing %+v", p.StuckRollouts, p.CrashingPods)
	}
	for _, got := range []string{p.StuckRollouts[0].Name, p.CrashingPods[0].Rollout} {
		if strings.ContainsAny(got, "\x1b\n") || len(got) > maxNameLen || !strings.HasPrefix(got, "web[31m") {
			t.Errorf("not sanitised: %q", got)
		}
	}
}

func updateSTS(t *testing.T, cs *fake.Clientset, sts *appsv1.StatefulSet) {
	t.Helper()
	if _, err := cs.AppsV1().StatefulSets("ns").UpdateStatus(context.Background(), sts, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func updateDS(t *testing.T, cs *fake.Clientset, ds *appsv1.DaemonSet) {
	t.Helper()
	if _, err := cs.AppsV1().DaemonSets("ns").UpdateStatus(context.Background(), ds, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestStatefulSetProgressRestartsClock(t *testing.T) {
	sts := statefulSet("db", 3, "db-1", "db-2", 2, 1)
	cs := rolloutCluster(sts)
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)

	sts.Status.UpdatedReplicas = 2 // one more pod updated: progress
	updateSTS(t, cs, sts)
	roundAt(t, cs, clock, 8*time.Minute)
	if p := roundAt(t, cs, clock, 12*time.Minute); len(p.StuckRollouts) != 0 {
		t.Fatalf("+12m: %+v", p.StuckRollouts)
	}
	p := roundAt(t, cs, clock, 18*time.Minute)
	if len(p.StuckRollouts) != 1 || !p.StuckRollouts[0].Since.Equal(testNow.Add(8*time.Minute)) {
		t.Errorf("+18m: %+v", p.StuckRollouts)
	}
}

func TestDaemonSetProgressRestartsClock(t *testing.T) {
	ds := daemonSet("agent", 2, 2, 4, 1, 3)
	cs := rolloutCluster(ds)
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)

	ds.Status.NumberAvailable = 1 // progress
	updateDS(t, cs, ds)
	roundAt(t, cs, clock, 8*time.Minute)
	// A pod drops out again: no progress, the clock keeps running.
	ds.Status.NumberAvailable = 0
	updateDS(t, cs, ds)
	if p := roundAt(t, cs, clock, 12*time.Minute); len(p.StuckRollouts) != 0 {
		t.Fatalf("+12m: %+v", p.StuckRollouts)
	}
	// Back to one available pod: not more than before, still no progress.
	ds.Status.NumberAvailable = 1
	updateDS(t, cs, ds)
	p := roundAt(t, cs, clock, 18*time.Minute)
	if len(p.StuckRollouts) != 1 || !p.StuckRollouts[0].Since.Equal(testNow.Add(8*time.Minute)) {
		t.Errorf("+18m: %+v", p.StuckRollouts)
	}
}

func TestStatefulSetSlowScaleUpNeverStuck(t *testing.T) {
	sts := statefulSet("db", 12, "db-1", "db-1", 1, 1)
	cs := rolloutCluster(sts)
	clock := NewRolloutClock()
	for m := 0; m <= 30; m += 3 {
		if p := roundAt(t, cs, clock, time.Duration(m)*time.Minute); len(p.StuckRollouts) != 0 {
			t.Fatalf("+%dm: %+v", m, p.StuckRollouts)
		}
		sts.Status.ReadyReplicas++
		sts.Status.UpdatedReplicas++
		updateSTS(t, cs, sts)
	}
}

func TestStatefulSetUnobservedGenerationNotStuck(t *testing.T) {
	sts := statefulSet("db", 1, "db-1", "db-2", 0, 0)
	sts.Generation, sts.Status.ObservedGeneration = 3, 2
	cs := rolloutCluster(sts)
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)
	if p := roundAt(t, cs, clock, 30*time.Minute); len(p.StuckRollouts) != 0 {
		t.Errorf("stuck: %+v", p.StuckRollouts)
	}
	if n := clock.len(); n != 0 {
		t.Errorf("clock times %d objects", n)
	}
}

func TestDeletingPodsNotCounted(t *testing.T) {
	d := deployment("web", i32(2), deadlineExceeded(15*time.Minute))
	newRS := replicaSet(d, "web-new", "2")
	leaving := rsPod("web-new-b", newRS, false)
	leaving.DeletionTimestamp = &metav1.Time{Time: testNow}
	leaving.Finalizers = []string{"example.com/keep"}
	cs := rolloutCluster(d, newRS, rsPod("web-new-a", newRS, true), leaving)

	p := roundAt(t, cs, NewRolloutClock(), 0)
	if len(p.StuckRollouts) != 1 {
		t.Fatalf("stuck: %+v", p.StuckRollouts)
	}
	if r := p.StuckRollouts[0]; r.Updated != 1 || r.Ready != 1 || r.Reason != RolloutDeadline {
		t.Errorf("rollout: %+v", r)
	}
}

func TestRolloutListErrorKeepsLastResultOneRound(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	cs := rolloutCluster(d)
	failing := false
	cs.PrependReactor("list", "statefulsets", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failing {
			return true, nil, apierrors.NewServiceUnavailable("api server restarting")
		}
		return false, nil, nil
	})
	clock := NewRolloutClock()
	steps := []struct {
		failing bool
		want    Status
	}{
		{false, StatusYellow}, {true, StatusYellow}, {true, StatusGreen}, {true, StatusGreen}, {false, StatusYellow},
	}
	for i, s := range steps {
		failing = s.failing
		p := roundAt(t, cs, clock, time.Duration(i)*time.Minute)
		if p.Status != s.want || (p.RolloutsStuck > 0) != (s.want == StatusYellow) || len(p.StuckRollouts) != p.RolloutsStuck {
			t.Errorf("round %d: status %v, stuck %d: %+v", i, p.Status, p.RolloutsStuck, p.StuckRollouts)
		}
		if (p.RolloutError != nil) != s.failing {
			t.Errorf("round %d: rollout error %v", i, p.RolloutError)
		}
	}
}

func appsLists(cs *fake.Clientset) map[string]int {
	n := map[string]int{}
	for _, a := range cs.Actions() {
		if _, ok := a.(k8stesting.ListAction); ok && a.GetResource().Group == "apps" {
			n[a.GetResource().Resource]++
		}
	}
	return n
}

func TestReplicaSetsListedOnlyForStuckDeployments(t *testing.T) {
	d := deployment("web", i32(1), appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing,
		Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable"})
	cs := rolloutCluster(d, replicaSet(d, "web-new", "1"))
	roundAt(t, cs, NewRolloutClock(), 0)
	if n := appsLists(cs); n["replicasets"] != 0 || n["deployments"] != 1 || n["statefulsets"] != 1 || n["daemonsets"] != 1 {
		t.Errorf("lists without a stuck deployment: %v", n)
	}
	for _, a := range cs.Actions() {
		if l, ok := a.(k8stesting.ListActionImpl); ok && l.GetResource().Group == "apps" && l.ListOptions.ResourceVersion != "0" {
			t.Errorf("%s listed with resourceVersion %q, want 0 (watch cache)", l.GetResource().Resource, l.ListOptions.ResourceVersion)
		}
	}

	stuckDep := deployment("api", i32(1), deadlineExceeded(15*time.Minute))
	cs = rolloutCluster(stuckDep)
	roundAt(t, cs, NewRolloutClock(), 0)
	if n := appsLists(cs); n["replicasets"] != 1 {
		t.Errorf("lists with a stuck deployment: %v", n)
	}
}

func downNode(name string, since time.Duration) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{
		{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, Reason: "NodeStatusUnknown", LastTransitionTime: ago(since)}}}}
}

func onNode(pod *corev1.Pod, node string) *corev1.Pod {
	pod.Spec.NodeName = node
	return pod
}

// Verhalten: Ein DaemonSet, dessen einziger nicht bereiter Pod auf einem
// ausgefallenen Node liegt, hängt nicht; die Ampel ist ohnehin rot wegen
// des Nodes, ein zweiter Grund wäre nur Rauschen.
func TestDaemonSetOnDownNodeNotStuck(t *testing.T) {
	ds := daemonSet("agent", 4, 4, 2, 2, 1)
	cs := rolloutCluster(ds, downNode("n2", 20*time.Minute),
		onNode(dsPod("agent-a", ds, 4, true), "n1"), onNode(dsPod("agent-b", ds, 4, false), "n2"))
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)
	p := roundAt(t, cs, clock, 10*time.Minute)
	if p.Status != StatusRed || len(p.StuckRollouts) != 0 || p.RolloutsStuck != 0 {
		t.Errorf("status %v, stuck %+v", p.Status, p.StuckRollouts)
	}
}

// Verhalten: Liegt der nicht bereite Pod auf einem bereiten Node, hängt das
// DaemonSet nach zehn Minuten weiterhin, auch wenn ein anderer Node ausfällt.
func TestDaemonSetOnReadyNodeStillStuck(t *testing.T) {
	ds := daemonSet("agent", 4, 4, 3, 3, 2)
	cs := rolloutCluster(ds, readyNode("n2"), downNode("n3", 20*time.Minute),
		onNode(dsPod("agent-a", ds, 4, true), "n1"), onNode(dsPod("agent-b", ds, 4, false), "n2"),
		onNode(dsPod("agent-c", ds, 4, false), "n3"))
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)
	p := roundAt(t, cs, clock, 10*time.Minute)
	if len(p.StuckRollouts) != 1 || p.StuckRollouts[0].Name != "agent" || p.StuckRollouts[0].Reason != RolloutNotReady {
		t.Errorf("stuck %+v", p.StuckRollouts)
	}
}

// inNS moves a test object into namespace ns.
func inNS[T metav1.Object](obj T, ns string) T {
	obj.SetNamespace(ns)
	return obj
}

func rsLists(t *testing.T, cs *fake.Clientset) string {
	t.Helper()
	var lists []string
	for _, a := range cs.Actions() {
		l, ok := a.(k8stesting.ListActionImpl)
		if !ok || l.GetResource().Resource != "replicasets" {
			continue
		}
		lists = append(lists, l.GetNamespace()+"?"+l.ListOptions.LabelSelector)
		if l.ListOptions.ResourceVersion != "0" {
			t.Errorf("replicasets listed with resourceVersion %q", l.ListOptions.ResourceVersion)
		}
	}
	sort.Strings(lists)
	return strings.Join(lists, " ")
}

func rolloutReasons(p Pulse) string {
	reasons := map[string]string{}
	for _, r := range p.StuckRollouts {
		reasons[r.Namespace+"/"+r.Name] = r.Reason
	}
	return fmt.Sprint(reasons)
}

// Verhalten: ReplicaSets werden je Namespace mit hängenden Deployments
// gelesen, mit Selektor, wenn dort nur eines hängt; ein ungültiger Selektor
// führt ohne Absturz zum Grund „Frist“.
func TestReplicaSetsListedPerDeploymentSelector(t *testing.T) {
	web := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	webRS := replicaSet(web, "web-new", "2")
	api := inNS(deployment("api", i32(1), deadlineExceeded(15*time.Minute)), "other")
	apiRS := replicaSet(api, "api-new", "1")
	jobs := inNS(deployment("jobs", i32(1), deadlineExceeded(15*time.Minute)), "other")
	jobsRS := replicaSet(jobs, "jobs-new", "1")
	broken := inNS(deployment("broken", i32(1), deadlineExceeded(15*time.Minute)), "bad")
	broken.Spec.Selector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
		{Key: "app", Operator: "Bogus", Values: []string{"x"}}}}
	brokenRS := replicaSet(broken, "broken-new", "1")
	cs := rolloutCluster(web, webRS, rsPod("web-a", webRS, false),
		api, apiRS, inNS(crashLoop(rsPod("api-a", apiRS, false), 2), "other"),
		jobs, jobsRS, inNS(rsPod("jobs-a", jobsRS, false), "other"),
		broken, brokenRS, inNS(crashLoop(rsPod("broken-a", brokenRS, false), 3), "bad"))

	p := roundAt(t, cs, NewRolloutClock(), 0)

	if got := rsLists(t, cs); got != "ns?app=web other?" {
		t.Errorf("replicaset lists: %s", got)
	}
	want := map[string]string{"ns/web": RolloutNotReady, "other/api": RolloutCrashing,
		"other/jobs": RolloutNotReady, "bad/broken": RolloutDeadline}
	if got := rolloutReasons(p); got != fmt.Sprint(want) {
		t.Errorf("reasons %s, want %v", got, want)
	}
}

// Verhalten: Hängen Deployments in mehr als MaxListed Namespaces, liest der
// Agent die ReplicaSets einmal clusterweit statt je Namespace.
func TestReplicaSetsClusterWideBeyondMaxListed(t *testing.T) {
	var objs []runtime.Object
	for i := range 25 {
		d := inNS(deployment("web", i32(1), deadlineExceeded(15*time.Minute)), fmt.Sprintf("ns%02d", i))
		d.UID = types.UID(fmt.Sprintf("dep-%d", i))
		rs := replicaSet(d, "web-new", "1")
		rs.UID = types.UID(fmt.Sprintf("rs-%d", i))
		objs = append(objs, d, rs, inNS(crashLoop(rsPod("web-a", rs, false), 1), d.Namespace))
	}
	cs := rolloutCluster(objs...)
	p := roundAt(t, cs, NewRolloutClock(), 0)
	if got := rsLists(t, cs); got != "?" {
		t.Errorf("replicaset lists: %s, want one cluster-wide list", got)
	}
	if p.RolloutsStuck != 25 {
		t.Fatalf("stuck %d", p.RolloutsStuck)
	}
	for _, r := range p.StuckRollouts {
		if r.Reason != RolloutCrashing {
			t.Errorf("%s/%s: reason %s", r.Namespace, r.Name, r.Reason)
		}
	}
}

// Verhalten: Scheitert das Lesen der ReplicaSets, hängen die Deployments mit
// Grund „Frist“; StatefulSets zählen weiter, die Runde gilt nicht als
// Fehler.
func TestReplicaSetListErrorKeepsRound(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	rs := replicaSet(d, "web-new", "1")
	sts := statefulSet("db", 1, "db-1", "db-2", 0, 0)
	cs := rolloutCluster(d, rs, crashLoop(rsPod("web-a", rs, false), 2), sts)
	cs.PrependReactor("list", "replicasets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("etcd timeout")
	})
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)
	p := roundAt(t, cs, clock, 10*time.Minute)
	if p.RolloutError != nil {
		t.Errorf("rollout error %v", p.RolloutError)
	}
	want := map[string]string{"ns/web": RolloutDeadline, "ns/db": RolloutDeadline}
	if got := rolloutReasons(p); got != fmt.Sprint(want) {
		t.Errorf("reasons %s, want %v", got, want)
	}
}

// Verhalten: Steht nach einer fehlgeschlagenen Runde das letzte Ergebnis
// ein, behält der crashende Pod seinen Rollout-Vermerk; ab der zweiten
// Fehlrunde fallen Rollout und Vermerk zusammen weg.
func TestRolloutFallbackKeepsPodMark(t *testing.T) {
	d := deployment("web", i32(1), deadlineExceeded(15*time.Minute))
	newRS := replicaSet(d, "web-new", "1")
	cs := rolloutCluster(d, newRS, crashLoop(rsPod("web-new-a", newRS, false), 3))
	failing := false
	cs.PrependReactor("list", "statefulsets", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failing {
			return true, nil, apierrors.NewServiceUnavailable("api server restarting")
		}
		return false, nil, nil
	})
	clock := NewRolloutClock()
	for i, want := range []string{"web", "web", ""} {
		failing = i > 0
		p := roundAt(t, cs, clock, time.Duration(i)*time.Minute)
		if len(p.CrashingPods) != 1 || p.CrashingPods[0].Rollout != want {
			t.Errorf("round %d: crashing %+v, want rollout %q", i, p.CrashingPods, want)
		}
	}
}

// Verhalten: Ein ReplicaSet in einem fremden Namespace, das die UID eines
// Deployments als Besitzer einträgt, wird diesem nicht zugeordnet – auch
// nicht bei der clusterweiten Abfrage. (Besitzerverweise gelten nur im
// eigenen Namespace.)
func TestForeignNamespaceReplicaSetIgnored(t *testing.T) {
	var objs []runtime.Object
	for i := range 25 {
		d := inNS(deployment("web", i32(1), deadlineExceeded(15*time.Minute)), fmt.Sprintf("ns%02d", i))
		d.UID = types.UID(fmt.Sprintf("dep-%d", i))
		rs := replicaSet(d, "web-new", "1")
		rs.UID = types.UID(fmt.Sprintf("rs-%d", i))
		objs = append(objs, d, rs, inNS(rsPod("web-a", rs, false), d.Namespace))
	}
	// In "evil": ein ReplicaSet mit höherer Revision, das dep-0 (ns00)
	// beansprucht, und ein crashender Pod daran.
	victim := inNS(deployment("web", i32(1)), "ns00")
	victim.UID = "dep-0"
	fake := replicaSet(victim, "fake", "99")
	fake.Namespace, fake.UID = "evil", "rs-fake"
	objs = append(objs, fake, inNS(crashLoop(rsPod("fake-a", fake, false), 7), "evil"))
	cs := rolloutCluster(objs...)

	p := roundAt(t, cs, NewRolloutClock(), 0)
	for _, r := range p.StuckRollouts {
		if r.Namespace == "ns00" && (r.Reason != RolloutNotReady || r.Restarts != 0) {
			t.Errorf("ns00/web: %+v, want not_ready without the foreign crash", r)
		}
	}
	for _, c := range p.CrashingPods {
		if c.Rollout != "" {
			t.Errorf("foreign pod %s/%s marked as part of rollout %q", c.Namespace, c.Name, c.Rollout)
		}
	}
}

// Verhalten: Ein Pod in einem fremden Namespace, der die UID eines
// DaemonSets als Besitzer einträgt, zählt nicht zu dessen Pods.
func TestForeignNamespacePodIgnoredForDaemonSet(t *testing.T) {
	ds := daemonSet("agent", 2, 2, 1, 1, 1)
	foreign := inNS(crashLoop(dsPod("agent-x", ds, 2, false), 4), "evil")
	cs := rolloutCluster(ds, foreign)
	clock := NewRolloutClock()
	roundAt(t, cs, clock, 0)
	p := roundAt(t, cs, clock, 11*time.Minute)
	if len(p.StuckRollouts) != 1 {
		t.Fatalf("stuck %+v", p.StuckRollouts)
	}
	if r := p.StuckRollouts[0]; r.Reason == RolloutCrashing || r.Restarts != 0 || r.Updated != 0 {
		t.Errorf("foreign pod counted: %+v", r)
	}
	if p.CrashingPods[0].Rollout != "" {
		t.Errorf("foreign pod marked: %q", p.CrashingPods[0].Rollout)
	}
}

// The controller counts the partition from spec.ordinals.start: with start 1,
// partition 2 and pods 1, 2, 3 only pod 3 is updated. One updated pod is a
// finished staged rollout, none is stuck.
func TestStatefulSetPartitionWithStartOrdinal(t *testing.T) {
	staged := statefulSet("staged", 3, "s-1", "s-2", 3, 1)
	behind := statefulSet("behind", 3, "b-1", "b-2", 3, 0)
	for _, s := range []*appsv1.StatefulSet{staged, behind} {
		s.Spec.Ordinals = &appsv1.StatefulSetOrdinals{Start: 1}
		s.Spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{Partition: i32(2)}
	}
	cs := rolloutCluster(staged, behind)
	clock := NewRolloutClock()

	roundAt(t, cs, clock, 0)
	p := roundAt(t, cs, clock, 30*time.Minute)
	if len(p.StuckRollouts) != 1 || p.StuckRollouts[0].Name != "behind" {
		t.Errorf("stuck: %+v", p.StuckRollouts)
	}
}

// Updated and ready take turns going up and down without ever passing
// their own best: that is no progress, the clock keeps running.
func TestRolloutClockAlternatingCountersNoProgress(t *testing.T) {
	sts := statefulSet("db", 3, "db-1", "db-2", 2, 1) // ready 2, updated 1
	cs := rolloutCluster(sts)
	clock := NewRolloutClock()
	set := func(updated, ready int32) {
		t.Helper()
		s, err := cs.AppsV1().StatefulSets("ns").Get(context.Background(), "db", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s.Status.UpdatedReplicas, s.Status.ReadyReplicas = updated, ready
		if _, err := cs.AppsV1().StatefulSets("ns").Update(context.Background(), s, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	roundAt(t, cs, clock, 0) // best (1, 2)
	set(2, 1)
	p := roundAt(t, cs, clock, 5*time.Minute) // updated passes its best: progress, best (2, 2)
	for i, at := range []time.Duration{10 * time.Minute, 15 * time.Minute, 20 * time.Minute} {
		if i%2 == 0 {
			set(1, 2)
		} else {
			set(2, 1)
		}
		p = roundAt(t, cs, clock, at)
	}
	if len(p.StuckRollouts) != 1 || !p.StuckRollouts[0].Since.Equal(testNow.Add(5*time.Minute)) {
		t.Errorf("+20m: %+v", p.StuckRollouts)
	}
}
