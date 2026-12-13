package pulse

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

var testNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) metav1.Time { return metav1.NewTime(testNow.Add(-d)) }

func collectAt(t *testing.T, opts Options, objs ...any) Pulse {
	t.Helper()
	cs := fake.NewSimpleClientset()
	for _, o := range objs {
		switch v := o.(type) {
		case *corev1.Pod:
			if v.Namespace == "" {
				v.Namespace = "ns"
			}
			if _, err := cs.CoreV1().Pods(v.Namespace).Create(context.Background(), v, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		case *corev1.Node:
			if _, err := cs.CoreV1().Nodes().Create(context.Background(), v, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	opts.Now = func() time.Time { return testNow }
	p, err := CollectWith(context.Background(), cs, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func scheduled(at metav1.Time) corev1.PodCondition {
	return corev1.PodCondition{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: at}
}

// waitingPod is a scheduled pod whose single container waits with reason.
func waitingPod(name, reason string, phase corev1.PodPhase, since time.Duration) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: ago(since)},
		Status: corev1.PodStatus{
			Phase:      phase,
			Conditions: []corev1.PodCondition{scheduled(ago(since))},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Image: "registry.example/app:1.2",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: "secret-in-message"}},
			}},
		},
	}
}

func unschedulablePod(name, reason string, since time.Duration) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: ago(since)},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{{
				Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: reason,
				LastTransitionTime: ago(since), Message: "0/3 nodes are available",
			}},
		},
	}
}

func TestCrashingPodCarriesReasonExitCodeContainerAndImage(t *testing.T) {
	terminated := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "oom"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
			{Name: "sidecar", Image: "registry.example/sidecar:1", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			{Name: "registry", Image: "registry.example/app:1.2", RestartCount: 4, State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137, Message: "secret-in-message", FinishedAt: ago(time.Minute)}}},
		}},
	}
	backoff := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "backoff"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", Image: "registry.example/app:1.2", RestartCount: 2,
				State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0, FinishedAt: ago(time.Minute)}}},
		}},
	}
	p := collectAt(t, Options{}, terminated, backoff, readyNode("n1"))
	if len(p.CrashingPods) != 2 {
		t.Fatalf("crashing pods: %+v", p.CrashingPods)
	}
	got := p.CrashingPods[0]
	if got.Name != "oom" || got.Reason != "OOMKilled" || !got.HasExitCode || got.ExitCode != 137 || got.Container != "registry" || got.Image != "registry.example/app:1.2" {
		t.Errorf("terminated: %+v", got)
	}
	// Exit 0 in a crash loop is a real exit code, not "unknown".
	got = p.CrashingPods[1]
	if got.Reason != "Completed" || !got.HasExitCode || got.ExitCode != 0 || got.Container != "app" {
		t.Errorf("backoff: %+v", got)
	}
}

func TestPodsThatDoNotStartCountAsStuckAfterFiveMinutes(t *testing.T) {
	gated := unschedulablePod("gated", "SchedulingGated", time.Hour)
	deleting := waitingPod("deleting", "ImagePullBackOff", corev1.PodPending, time.Hour)
	deleting.DeletionTimestamp = &metav1.Time{Time: testNow}
	deleting.Finalizers = []string{"example.com/keep"}
	done := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "job-done", CreationTimestamp: ago(time.Hour)}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}

	p := collectAt(t, Options{},
		unschedulablePod("no-node", "Unschedulable", 6*time.Minute),
		unschedulablePod("no-node-yet", "Unschedulable", 4*time.Minute),
		waitingPod("bad-image", "ImagePullBackOff", corev1.PodPending, 7*time.Minute),
		waitingPod("bad-image-yet", "ErrImagePull", corev1.PodPending, 4*time.Minute),
		waitingPod("bad-config", "CreateContainerConfigError", corev1.PodPending, 8*time.Minute),
		waitingPod("no-volume", "ContainerCreating", corev1.PodPending, 9*time.Minute),
		waitingPod("init-running", "PodInitializing", corev1.PodPending, time.Hour),
		gated, deleting, done, readyNode("n1"))

	var got []string
	for _, s := range p.StuckPods {
		got = append(got, s.Name+"="+s.Reason)
	}
	// Oldest first.
	want := "no-volume=ContainerCreating bad-config=CreateContainerConfigError bad-image=ImagePullBackOff no-node=Unschedulable"
	if strings.Join(got, " ") != want {
		t.Errorf("stuck pods:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	if p.PodsStuck != 4 {
		t.Errorf("PodsStuck = %d, want 4", p.PodsStuck)
	}
	for _, s := range p.StuckPods {
		if s.Name == "bad-image" {
			if s.Container != "app" || s.Image != "registry.example/app:1.2" || !s.Since.Equal(testNow.Add(-7*time.Minute)) || s.Namespace != "ns" {
				t.Errorf("bad-image details: %+v", s)
			}
		}
	}
}

func TestStuckPodTurnsTheLightYellowOnlyAfterFiveMinutes(t *testing.T) {
	if p := collectAt(t, Options{}, waitingPod("a", "ImagePullBackOff", corev1.PodPending, 6*time.Minute), readyNode("n1")); p.Status != StatusYellow {
		t.Errorf("stuck for 6 minutes: status %v, want yellow", p.Status)
	}
	if p := collectAt(t, Options{}, waitingPod("a", "ImagePullBackOff", corev1.PodPending, 4*time.Minute), readyNode("n1")); p.Status != StatusGreen {
		t.Errorf("stuck for 4 minutes: status %v, want green", p.Status)
	}
}

func TestCrashingPodIsNotAlsoStuck(t *testing.T) {
	pod := crashPod("ns", "loop", corev1.PodPending, 3, testNow.Add(-time.Hour), false)
	pod.CreationTimestamp = ago(2 * time.Hour)
	p := collectAt(t, Options{}, pod, readyNode("n1"))
	if p.PodsCrashing != 1 || p.PodsStuck != 0 {
		t.Errorf("crashing %d, stuck %d", p.PodsCrashing, p.PodsStuck)
	}
}

func TestStuckPodsAreCappedButCounted(t *testing.T) {
	objs := []any{readyNode("n1")}
	for i := 0; i < MaxListed+5; i++ {
		objs = append(objs, waitingPod("p"+string(rune('a'+i)), "ImagePullBackOff", corev1.PodPending, time.Hour))
	}
	p := collectAt(t, Options{}, objs...)
	if len(p.StuckPods) != MaxListed || p.PodsStuck != MaxListed+5 {
		t.Errorf("listed %d, counted %d", len(p.StuckPods), p.PodsStuck)
	}
}

func TestNodeNoticesListPressureAndCordonWithoutChangingTheLight(t *testing.T) {
	pressed := readyNode("n2")
	pressed.Status.Conditions = append(pressed.Status.Conditions,
		corev1.NodeCondition{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionTrue},
		corev1.NodeCondition{Type: corev1.NodeDiskPressure, Status: corev1.ConditionFalse},
		corev1.NodeCondition{Type: corev1.NodePIDPressure, Status: corev1.ConditionTrue})
	cordoned := readyNode("n3")
	cordoned.Spec.Unschedulable = true
	disk := readyNode("n4")
	disk.Status.Conditions = append(disk.Status.Conditions, corev1.NodeCondition{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue})

	p := collectAt(t, Options{}, readyNode("n1"), pressed, cordoned, disk)
	if p.Status != StatusGreen {
		t.Errorf("status %v, want green", p.Status)
	}
	want := []NodeNotice{
		{Name: "n2", MemoryPressure: true, PIDPressure: true},
		{Name: "n3", Unschedulable: true},
		{Name: "n4", DiskPressure: true},
	}
	if len(p.NodeNotices) != len(want) {
		t.Fatalf("notices: %+v", p.NodeNotices)
	}
	for i := range want {
		if p.NodeNotices[i] != want[i] {
			t.Errorf("notice %d: got %+v, want %+v", i, p.NodeNotices[i], want[i])
		}
	}
	if p.NodesNoticed != 3 {
		t.Errorf("NodesNoticed = %d", p.NodesNoticed)
	}
}

func TestHideImagesLeavesImagesOut(t *testing.T) {
	crash := crashPod("ns", "loop", corev1.PodRunning, 3, testNow.Add(-time.Minute), false)
	crash.Status.ContainerStatuses[0].Image = "registry.example/app:1.2"
	p := collectAt(t, Options{HideImages: true}, crash, waitingPod("bad-image", "ImagePullBackOff", corev1.PodPending, time.Hour), readyNode("n1"))
	if len(p.CrashingPods) != 1 || len(p.StuckPods) != 1 {
		t.Fatalf("pulse: %+v", p)
	}
	if p.CrashingPods[0].Image != "" || p.StuckPods[0].Image != "" {
		t.Errorf("images present: %q %q", p.CrashingPods[0].Image, p.StuckPods[0].Image)
	}
	if p.CrashingPods[0].Container != "c" {
		t.Errorf("container name missing: %+v", p.CrashingPods[0])
	}
}

// A pod whose init container ran for a long time is not stuck the moment the
// main container starts to be created: the five minutes count from the end
// of the init phase.
func TestSlowInitContainerDoesNotMakeThePodStuck(t *testing.T) {
	pod := waitingPod("migrated", "ContainerCreating", corev1.PodPending, 30*time.Minute)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name:  "migrate",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, FinishedAt: ago(10 * time.Second)}},
	}}
	pod.Status.Conditions = append(pod.Status.Conditions,
		corev1.PodCondition{Type: corev1.PodInitialized, Status: corev1.ConditionTrue, LastTransitionTime: ago(10 * time.Second)})
	if p := collectAt(t, Options{}, pod, readyNode("n1")); p.PodsStuck != 0 || p.Status != StatusGreen {
		t.Errorf("init finished 10 s ago: stuck %d, status %v", p.PodsStuck, p.Status)
	}

	pod = waitingPod("migrated", "ContainerCreating", corev1.PodPending, 30*time.Minute)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name:  "migrate",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, FinishedAt: ago(6 * time.Minute)}},
	}}
	p := collectAt(t, Options{}, pod, readyNode("n1"))
	if p.PodsStuck != 1 || !p.StuckPods[0].Since.Equal(testNow.Add(-6*time.Minute)) {
		t.Errorf("init finished 6 min ago: %+v", p.StuckPods)
	}
}

func TestStuckInitContainerCounts(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "init-image", CreationTimestamp: ago(10 * time.Minute)},
		Status: corev1.PodStatus{
			Phase:      corev1.PodPending,
			Conditions: []corev1.PodCondition{scheduled(ago(10 * time.Minute))},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: "init", Image: "r/init:1",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}},
		},
	}
	p := collectAt(t, Options{}, pod, readyNode("n1"))
	if p.PodsStuck != 1 || p.StuckPods[0].Container != "init" || p.StuckPods[0].Reason != "ImagePullBackOff" {
		t.Errorf("stuck: %+v", p.StuckPods)
	}
}

func TestStuckBoundaryAndRunningPods(t *testing.T) {
	if p := collectAt(t, Options{}, waitingPod("a", "ImagePullBackOff", corev1.PodPending, StuckAfter), readyNode("n1")); p.PodsStuck != 1 {
		t.Errorf("exactly five minutes must count: %+v", p.StuckPods)
	}
	// A running pod whose container is being recreated is not stuck…
	if p := collectAt(t, Options{}, waitingPod("a", "ContainerCreating", corev1.PodRunning, time.Hour), readyNode("n1")); p.PodsStuck != 0 {
		t.Errorf("ContainerCreating in a running pod: %+v", p.StuckPods)
	}
	// …but one whose image vanished is, counted from its last termination.
	pod := waitingPod("a", "ImagePullBackOff", corev1.PodRunning, time.Hour)
	pod.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{FinishedAt: ago(7 * time.Minute)}}
	p := collectAt(t, Options{}, pod, readyNode("n1"))
	if p.PodsStuck != 1 || !p.StuckPods[0].Since.Equal(testNow.Add(-7*time.Minute)) {
		t.Errorf("running pod without image: %+v", p.StuckPods)
	}
}

// Free text from the cluster (termination, waiting and condition messages)
// never reaches the pulse.
func TestNoFreeTextMessagesInThePulse(t *testing.T) {
	crash := crashPod("ns", "loop", corev1.PodRunning, 3, testNow.Add(-time.Minute), false)
	crash.Status.ContainerStatuses[0].LastTerminationState.Terminated.Message = "secret-in-message"
	crash.Status.ContainerStatuses[0].State.Waiting.Message = "secret-in-message"
	p := collectAt(t, Options{}, crash,
		waitingPod("bad-image", "ImagePullBackOff", corev1.PodPending, time.Hour),
		unschedulablePod("no-node", "Unschedulable", time.Hour), readyNode("n1"))
	if s := fmt.Sprintf("%+v", p); strings.Contains(s, "secret-in-message") || strings.Contains(s, "nodes are available") {
		t.Errorf("pulse carries a free-text message: %s", s)
	}
}

// Events copy the stuck pods without container and image: the history needs
// the names only, and 200 events must stay small.
func TestEventCarriesStuckPodsWithoutContainerAndImage(t *testing.T) {
	p := Pulse{Timestamp: testNow.Add(time.Minute), Status: StatusYellow, PodsStuck: 3,
		StuckPods:    []StuckPod{{Namespace: "mon", Name: "loki-0", Reason: "ImagePullBackOff", Container: "loki", Image: "r/loki:9", Since: testNow}},
		CrashingPods: []CrashingPod{{Namespace: "prod", Name: "api-0", Reason: "OOMKilled", Container: "api", Image: "r/api:1"}}}
	e := newEvent(StatusGreen, p)
	if e.PodsStuck != 3 || len(e.StuckPods) != 1 {
		t.Fatalf("event: %+v", e)
	}
	if got := e.StuckPods[0]; got.Name != "loki-0" || got.Reason != "ImagePullBackOff" || got.Container != "" || got.Image != "" {
		t.Errorf("stuck pod in event: %+v", got)
	}
	if got := e.CrashingPods[0]; got.Name != "api-0" || got.Reason != "OOMKilled" || got.Container != "" || got.Image != "" {
		t.Errorf("crashing pod in event: %+v", got)
	}
	if p.StuckPods[0].Image == "" || p.CrashingPods[0].Image == "" {
		t.Error("the pulse itself must keep container and image")
	}
	other := newEvent(StatusGreen, Pulse{Timestamp: testNow.Add(time.Minute), Status: StatusYellow, PodsStuck: 3,
		StuckPods: []StuckPod{{Namespace: "mon", Name: "loki-1", Reason: "ImagePullBackOff", Since: testNow}}})
	if other.ID == e.ID {
		t.Error("event id must depend on the stuck pods")
	}
}
