package pulse

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func TestCollectPulse(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "c", Namespace: "kube-system"}, Status: corev1.PodStatus{Phase: corev1.PodPending}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "kube-system"}, Status: corev1.PodStatus{Phase: corev1.PodFailed}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "e", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n2"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}}},
	)

	p, err := Collect(context.Background(), cs)
	if err != nil {
		t.Fatalf("collectPulse: %v", err)
	}
	if p.PodsTotal != 5 || p.PodsRunning != 2 || p.PodsPending != 1 || p.PodsFailed != 1 || p.PodsSucceeded != 1 || p.PodsUnknown != 0 {
		t.Errorf("unexpected pod counts: %+v", p)
	}
	if p.NodesTotal != 2 || p.NodesReady != 1 {
		t.Errorf("unexpected node counts: %+v", p)
	}
	if p.Timestamp.IsZero() {
		t.Error("timestamp not set")
	}
}

func readyNode(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
}

func crashPod(ns, name string, phase corev1.PodPhase, restarts int32, finished time.Time, init bool) *corev1.Pod {
	cs := corev1.ContainerStatus{
		Name:         "c",
		RestartCount: restarts,
		State:        corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
	}
	if !finished.IsZero() {
		cs.LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.NewTime(finished)}}
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Status: corev1.PodStatus{Phase: phase}}
	if init {
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{cs}
	} else {
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{cs}
	}
	return pod
}

func TestCollectStatus(t *testing.T) {
	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fin := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)

	t.Run("all green with failed and succeeded pods", func(t *testing.T) {
		objs := []runtime.Object{readyNode("n1")}
		for i := 0; i < 3; i++ {
			objs = append(objs, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("f%d", i), Namespace: "d"}, Status: corev1.PodStatus{Phase: corev1.PodFailed}})
		}
		for i := 0; i < 2; i++ {
			objs = append(objs, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("s%d", i), Namespace: "d"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}})
		}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(objs...))
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != StatusGreen || p.PodsCrashing != 0 {
			t.Errorf("want green/0, got %v/%d", p.Status, p.PodsCrashing)
		}
	})

	t.Run("not ready node with reason", func(t *testing.T) {
		n2 := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n2"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Reason: "KubeletNotReady", LastTransitionTime: metav1.NewTime(ts)}}}}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), n2))
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != StatusRed {
			t.Errorf("want red, got %v", p.Status)
		}
		if len(p.NotReadyNodes) != 1 || p.NotReadyNodes[0].Name != "n2" || !p.NotReadyNodes[0].Since.Equal(ts) || p.NotReadyNodes[0].Reason != "KubeletNotReady" {
			t.Errorf("unexpected NotReadyNodes: %+v", p.NotReadyNodes)
		}
	})

	t.Run("node without ready condition", func(t *testing.T) {
		p, err := Collect(context.Background(), fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n3"}}))
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != StatusRed || len(p.NotReadyNodes) != 1 || p.NotReadyNodes[0].Reason != "" || p.NotReadyNodes[0].Name != "n3" {
			t.Errorf("unexpected: %v %+v", p.Status, p.NotReadyNodes)
		}
	})

	t.Run("no nodes is red", func(t *testing.T) {
		p, err := Collect(context.Background(), fake.NewSimpleClientset())
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != StatusRed {
			t.Errorf("want red, got %v", p.Status)
		}
	})

	t.Run("crashing running pod is yellow", func(t *testing.T) {
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), crashPod("ns", "web", corev1.PodRunning, 14, fin, false)))
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != StatusYellow || p.PodsCrashing != 1 || len(p.CrashingPods) != 1 {
			t.Fatalf("unexpected: %v %d %+v", p.Status, p.PodsCrashing, p.CrashingPods)
		}
		c := p.CrashingPods[0]
		if c.Namespace != "ns" || c.Name != "web" || c.Restarts != 14 || !c.Since.Equal(fin) {
			t.Errorf("unexpected crashing pod: %+v", c)
		}
	})

	t.Run("init container crash in pending pod counts", func(t *testing.T) {
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), crashPod("ns", "job", corev1.PodPending, 3, time.Time{}, true)))
		if err != nil {
			t.Fatal(err)
		}
		if p.PodsCrashing != 1 || p.Status != StatusYellow {
			t.Fatalf("unexpected: %v %d", p.Status, p.PodsCrashing)
		}
		if !p.CrashingPods[0].Since.IsZero() || p.CrashingPods[0].Restarts != 3 {
			t.Errorf("unexpected: %+v", p.CrashingPods[0])
		}
	})

	t.Run("failed pod with crashloop remnant does not count", func(t *testing.T) {
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), crashPod("ns", "old", corev1.PodFailed, 9, fin, false)))
		if err != nil {
			t.Fatal(err)
		}
		if p.PodsCrashing != 0 || p.Status != StatusGreen {
			t.Errorf("unexpected: %v %d", p.Status, p.PodsCrashing)
		}
	})

	t.Run("not ready node and crash is red", func(t *testing.T) {
		bad := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "bad"}}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), bad, crashPod("ns", "web", corev1.PodRunning, 5, fin, false)))
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != StatusRed || p.PodsCrashing != 1 {
			t.Errorf("unexpected: %v %d", p.Status, p.PodsCrashing)
		}
	})

	t.Run("pod with several crashing containers counts once", func(t *testing.T) {
		pod := crashPod("ns", "multi", corev1.PodRunning, 4, fin, false)
		second := pod.Status.ContainerStatuses[0]
		second.Name = "d"
		second.RestartCount = 9
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, second)
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), pod))
		if err != nil {
			t.Fatal(err)
		}
		if p.PodsCrashing != 1 || len(p.CrashingPods) != 1 || p.CrashingPods[0].Restarts != 9 {
			t.Errorf("unexpected: %d %+v", p.PodsCrashing, p.CrashingPods)
		}
	})

	t.Run("25 crashing pods are capped and sorted", func(t *testing.T) {
		objs := []runtime.Object{readyNode("n1")}
		for i := 0; i < 25; i++ {
			objs = append(objs, crashPod("ns", fmt.Sprintf("p%02d", i), corev1.PodRunning, int32(i+1), fin, false))
		}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(objs...))
		if err != nil {
			t.Fatal(err)
		}
		if len(p.CrashingPods) != MaxListed || p.PodsCrashing != 25 {
			t.Fatalf("unexpected: %d listed, %d total", len(p.CrashingPods), p.PodsCrashing)
		}
		for i := 1; i < len(p.CrashingPods); i++ {
			if p.CrashingPods[i-1].Restarts < p.CrashingPods[i].Restarts {
				t.Errorf("not sorted descending at %d: %+v", i, p.CrashingPods)
			}
		}
		if p.CrashingPods[0].Restarts != 25 {
			t.Errorf("highest restarts should be first, got %d", p.CrashingPods[0].Restarts)
		}
	})

	t.Run("long name and reason are truncated", func(t *testing.T) {
		long := strings.Repeat("a", 300)
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Reason: strings.Repeat("r", 100)}}}}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(n, crashPod("ns", long, corev1.PodRunning, 1, fin, false)))
		if err != nil {
			t.Fatal(err)
		}
		if got := len(p.CrashingPods[0].Name); got != 253 {
			t.Errorf("pod name len = %d, want 253", got)
		}
		if got := len(p.NotReadyNodes[0].Reason); got != 64 {
			t.Errorf("reason len = %d, want 64", got)
		}
	})

	t.Run("control characters are stripped", func(t *testing.T) {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n\x1b[2J1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Reason: "a\x1b[2Jb\nc"}}}}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(n))
		if err != nil {
			t.Fatal(err)
		}
		if got := p.NotReadyNodes[0].Reason; got != "a[2Jbc" {
			t.Errorf("reason = %q", got)
		}
		if got := p.NotReadyNodes[0].Name; strings.ContainsRune(got, 0x1b) {
			t.Errorf("name keeps ESC: %q", got)
		}
	})

	t.Run("multibyte reason stays valid and bounded", func(t *testing.T) {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Reason: strings.Repeat("ä", 200)}}}}
		p, err := Collect(context.Background(), fake.NewSimpleClientset(n))
		if err != nil {
			t.Fatal(err)
		}
		r := p.NotReadyNodes[0].Reason
		if !utf8.ValidString(r) || len(r) > 64 || r == "" {
			t.Errorf("bad reason len=%d valid=%v", len(r), utf8.ValidString(r))
		}
	})
}

// termPod builds a pod whose single container is currently terminated.
func termPod(phase corev1.PodPhase, policy corev1.RestartPolicy, exit, restarts int32, init bool) *corev1.Pod {
	cs := corev1.ContainerStatus{
		Name:         "c",
		RestartCount: restarts,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			Reason: "Error", ExitCode: exit, FinishedAt: metav1.NewTime(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)),
		}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Spec:       corev1.PodSpec{RestartPolicy: policy},
		Status:     corev1.PodStatus{Phase: phase},
	}
	if init {
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{cs}
	} else {
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{cs}
	}
	return pod
}

func TestCrashDetectionTerminatedContainers(t *testing.T) {
	cases := []struct {
		name         string
		pod          *corev1.Pod
		wantCrashing bool
		wantRestarts int
	}{
		{"terminated exit 1, restarts 5", termPod(corev1.PodRunning, corev1.RestartPolicyAlways, 1, 5, false), true, 5},
		{"terminated exit 0, restarts 5", termPod(corev1.PodRunning, corev1.RestartPolicyAlways, 0, 5, false), false, 0},
		{"terminated exit 1, restarts 0", termPod(corev1.PodRunning, corev1.RestartPolicyAlways, 1, 0, false), false, 0},
		{"restartPolicy Never running", termPod(corev1.PodRunning, corev1.RestartPolicyNever, 1, 0, false), false, 0},
		{"restartPolicy Never failed", termPod(corev1.PodFailed, corev1.RestartPolicyNever, 1, 0, false), false, 0},
		{"init container terminated exit 1, pending", termPod(corev1.PodPending, corev1.RestartPolicyAlways, 1, 2, true), true, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), tc.pod))
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := StatusGreen
			if tc.wantCrashing {
				wantStatus = StatusYellow
			}
			if (p.PodsCrashing == 1) != tc.wantCrashing || p.Status != wantStatus {
				t.Fatalf("want crashing=%v status=%v, got %d/%v", tc.wantCrashing, wantStatus, p.PodsCrashing, p.Status)
			}
			if tc.wantCrashing {
				c := p.CrashingPods[0]
				if c.Restarts != tc.wantRestarts || !c.Since.Equal(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)) {
					t.Errorf("unexpected crashing pod: %+v", c)
				}
			}
		})
	}
}

func TestCrashTimeAndMixedContainers(t *testing.T) {
	older := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	healthy := corev1.ContainerStatus{Name: "ok", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	run := func(t *testing.T, pod *corev1.Pod) CrashingPod {
		t.Helper()
		p, err := Collect(context.Background(), fake.NewSimpleClientset(readyNode("n1"), pod))
		if err != nil {
			t.Fatal(err)
		}
		if p.PodsCrashing != 1 || p.Status != StatusYellow {
			t.Fatalf("want crashing, got %d/%v", p.PodsCrashing, p.Status)
		}
		return p.CrashingPods[0]
	}

	t.Run("terminated: Since is the current termination, not the older last one", func(t *testing.T) {
		pod := termPod(corev1.PodRunning, corev1.RestartPolicyAlways, 1, 3, false)
		pod.Status.ContainerStatuses[0].State.Terminated.FinishedAt = metav1.NewTime(newer)
		pod.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.NewTime(older)}}
		if c := run(t, pod); !c.Since.Equal(newer) {
			t.Errorf("Since = %v, want %v", c.Since, newer)
		}
	})

	t.Run("mixed pod: one healthy and one crashing container", func(t *testing.T) {
		pod := termPod(corev1.PodRunning, corev1.RestartPolicyAlways, 1, 4, false)
		pod.Status.ContainerStatuses = append([]corev1.ContainerStatus{healthy}, pod.Status.ContainerStatuses...)
		if c := run(t, pod); c.Restarts != 4 {
			t.Errorf("Restarts = %d, want 4", c.Restarts)
		}
	})

	t.Run("restarts is the max across terminated crashing containers", func(t *testing.T) {
		pod := termPod(corev1.PodRunning, corev1.RestartPolicyAlways, 1, 2, false)
		second := pod.Status.ContainerStatuses[0]
		second.Name, second.RestartCount = "c2", 9
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, second)
		if c := run(t, pod); c.Restarts != 9 {
			t.Errorf("Restarts = %d, want 9", c.Restarts)
		}
	})
}

// Verhalten: Der Puls zählt je Kubelet-Version, wie viele Nodes sie haben
// (Grundlage für den CVE-Abgleich). Nodes ohne Version zählen nicht mit.
func TestCollectFillsKubeletVersions(t *testing.T) {
	node := func(name, version string) *corev1.Node {
		n := readyNode(name)
		n.Status.NodeInfo.KubeletVersion = version
		return n
	}
	cs := fake.NewSimpleClientset(
		node("n1", "v1.31.2"),
		node("n2", "v1.31.2"),
		node("n3", "v1.30.9-gke.100"),
		node("n4", ""),
	)
	p, err := Collect(context.Background(), cs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"v1.31.2": 2, "v1.30.9-gke.100": 1}
	if len(p.KubeletVersions) != len(want) {
		t.Fatalf("KubeletVersions = %v, want %v", p.KubeletVersions, want)
	}
	for v, n := range want {
		if p.KubeletVersions[v] != n {
			t.Fatalf("KubeletVersions = %v, want %v", p.KubeletVersions, want)
		}
	}
}
