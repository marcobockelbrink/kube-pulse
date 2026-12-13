package pulse

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func sizedNode(name, cpu, mem, pods string) *corev1.Node {
	n := readyNode(name)
	n.Status.Allocatable = corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem), corev1.ResourcePods: resource.MustParse(pods)}
	return n
}

func req(cpu, mem string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem)}}
}

func requestingPod(name, node string, phase corev1.PodPhase, containers ...corev1.ResourceRequirements) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{NodeName: node}, Status: corev1.PodStatus{Phase: phase}}
	for _, r := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "c", Resources: r})
	}
	return pod
}

func usage(m map[string]NodeUsage) func(context.Context) (map[string]NodeUsage, error) {
	return func(context.Context) (map[string]NodeUsage, error) { return m, nil }
}

func TestResourcesSumRequestsPerNodeAndCluster(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	withInit := requestingPod("init", "n1", corev1.PodRunning, req("100m", "100Mi"))
	withInit.Spec.InitContainers = []corev1.Container{
		{Name: "big-init", Resources: req("1", "50Mi")},                           // runs alone: max(1, 100m+200m) = 1 CPU
		{Name: "sidecar", RestartPolicy: &always, Resources: req("200m", "28Mi")}, // keeps running: adds up
	}
	withInit.Spec.Overhead = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")}

	p := collectAt(t, Options{},
		sizedNode("n1", "4", "8Gi", "110"), sizedNode("n2", "2", "4Gi", "110"),
		requestingPod("a", "n1", corev1.PodRunning, req("500m", "1Gi"), req("250m", "512Mi")),
		withInit,
		requestingPod("b", "n2", corev1.PodPending, req("1", "1Gi")),
		requestingPod("done", "n2", corev1.PodSucceeded, req("1", "1Gi")), // finished: frees its requests
		requestingPod("failed", "n2", corev1.PodFailed, req("1", "1Gi")),
		requestingPod("unassigned", "", corev1.PodPending, req("1", "1Gi")), // on no node yet
	)
	mi := int64(1 << 20)
	wantN1 := NodeResources{Name: "n1", Resources: Resources{
		CPUCapacityMilli: 4000, CPURequestedMilli: 750 + 1050, MemoryCapacity: 8 << 30, MemoryRequested: (1024+512)*mi + 128*mi, Pods: 2, PodsCapacity: 110}}
	wantN2 := NodeResources{Name: "n2", Resources: Resources{
		CPUCapacityMilli: 2000, CPURequestedMilli: 1000, MemoryCapacity: 4 << 30, MemoryRequested: 1 << 30, Pods: 1, PodsCapacity: 110}}
	if len(p.NodeResources) != 2 {
		t.Fatalf("node resources: %+v", p.NodeResources)
	}
	// Most loaded first: n2 requests 50 % CPU, n1 45 %.
	if p.NodeResources[0] != wantN2 || p.NodeResources[1] != wantN1 {
		t.Errorf("nodes:\n got %+v\nwant %+v", p.NodeResources, []NodeResources{wantN2, wantN1})
	}
	want := Resources{CPUCapacityMilli: 6000, CPURequestedMilli: 2800, MemoryCapacity: 12 << 30,
		MemoryRequested: wantN1.MemoryRequested + wantN2.MemoryRequested, Pods: 3, PodsCapacity: 220}
	if p.Resources != want {
		t.Errorf("cluster:\n got %+v\nwant %+v", p.Resources, want)
	}
}

func TestResourcesCarryUsageWhenTheClusterReportsIt(t *testing.T) {
	p := collectAt(t, Options{NodeUsage: usage(map[string]NodeUsage{
		"n1":      {CPUMilli: 1000, Memory: 2 << 30},
		"n2":      {CPUMilli: 1800, Memory: 1 << 30},
		"unknown": {CPUMilli: 9999, Memory: 9 << 30}, // not a node of this cluster: ignored
	})}, sizedNode("n1", "4", "8Gi", "110"), sizedNode("n2", "2", "4Gi", "110"), sizedNode("n3", "2", "4Gi", "110"))

	// n3 is ready but reports nothing: no cluster-wide usage (see TestClusterUsageNeedsEveryReadyNode).
	if p.Resources.HasUsage {
		t.Errorf("cluster usage: %+v", p.Resources)
	}
	// Most loaded first by the highest share: n2 uses 90 % CPU, n1 25 %, n3 unknown.
	names := []string{p.NodeResources[0].Name, p.NodeResources[1].Name, p.NodeResources[2].Name}
	if names[0] != "n2" || names[1] != "n1" || names[2] != "n3" {
		t.Errorf("order: %v", names)
	}
	if n := p.NodeResources[0]; !n.HasUsage || n.CPUUsedMilli != 1800 || n.MemoryUsed != 1<<30 {
		t.Errorf("n2: %+v", n)
	}
	if n := p.NodeResources[2]; n.HasUsage || n.CPUUsedMilli != 0 {
		t.Errorf("n3 must have no usage: %+v", n)
	}
}

func TestResourcesWithoutUsageWhenMetricsFailOrAreOff(t *testing.T) {
	failing := func(context.Context) (map[string]NodeUsage, error) {
		return nil, errors.New("metrics API not available")
	}
	for name, opts := range map[string]Options{"off": {}, "failing": {NodeUsage: failing}} {
		p := collectAt(t, opts, sizedNode("n1", "4", "8Gi", "110"), requestingPod("a", "n1", corev1.PodRunning, req("1", "1Gi")))
		if p.Resources.HasUsage || p.Resources.CPURequestedMilli != 1000 || p.Status != StatusGreen {
			t.Errorf("%s: %+v status %v", name, p.Resources, p.Status)
		}
	}
	p := collectAt(t, Options{NodeUsage: failing}, sizedNode("n1", "4", "8Gi", "110"))
	if p.UsageError == nil {
		t.Error("the failure must be reported so the agent can log it")
	}
}

func TestSlowMetricsDoNotBlockThePulse(t *testing.T) {
	slow := func(ctx context.Context) (map[string]NodeUsage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	start := time.Now()
	p := collectAt(t, Options{NodeUsage: slow, UsageTimeout: 50 * time.Millisecond}, sizedNode("n1", "4", "8Gi", "110"))
	if time.Since(start) > 2*time.Second {
		t.Errorf("collect took %s", time.Since(start))
	}
	if p.Resources.HasUsage || p.Resources.CPUCapacityMilli != 4000 {
		t.Errorf("resources: %+v", p.Resources)
	}
}

func TestNodeResourcesAreCappedButTheClusterCountsAll(t *testing.T) {
	var objs []any
	for i := 0; i < MaxListed+5; i++ {
		objs = append(objs, sizedNode("n"+string(rune('a'+i)), "1", "1Gi", "10"))
	}
	p := collectAt(t, Options{}, objs...)
	if len(p.NodeResources) != MaxListed || p.Resources.CPUCapacityMilli != int64(MaxListed+5)*1000 {
		t.Errorf("listed %d, capacity %d", len(p.NodeResources), p.Resources.CPUCapacityMilli)
	}
}

func TestPodRequestsFollowTheScheduler(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	// A sidecar declared before an init container is already running while
	// that init container runs: both count together.
	sidecarFirst := requestingPod("a", "n1", corev1.PodRunning, req("100m", "100Mi"))
	sidecarFirst.Spec.InitContainers = []corev1.Container{
		{Name: "sidecar", RestartPolicy: &always, Resources: req("1", "1Gi")},
		{Name: "init", Resources: req("2", "2Gi")},
	}
	if cpu, mem := podRequests(sidecarFirst); cpu != 3000 || mem != 3<<30 {
		t.Errorf("sidecar before init: %dm %d, want 3000m 3Gi", cpu, mem)
	}
	// Pod-level requests replace the container sum, per resource.
	podLevel := requestingPod("b", "n1", corev1.PodRunning, req("100m", "100Mi"))
	podLevel.Spec.Resources = &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}}
	if cpu, mem := podRequests(podLevel); cpu != 2000 || mem != 100<<20 {
		t.Errorf("pod-level: %dm %d, want 2000m 100Mi", cpu, mem)
	}
	if cpu, mem := podRequests(requestingPod("c", "n1", corev1.PodRunning)); cpu != 0 || mem != 0 {
		t.Errorf("no requests: %dm %d", cpu, mem)
	}
}

// The cluster-wide usage is only shown when every ready node reports: a sum
// over some nodes against the capacity of all would look far too low.
func TestClusterUsageNeedsEveryReadyNode(t *testing.T) {
	notReady := sizedNode("n3", "4", "8Gi", "110")
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse
	nodes := []any{sizedNode("n1", "4", "8Gi", "110"), sizedNode("n2", "4", "8Gi", "110"), notReady}

	partial := collectAt(t, Options{NodeUsage: usage(map[string]NodeUsage{"n1": {CPUMilli: 3600, Memory: 1 << 30}})}, nodes...)
	if partial.Resources.HasUsage || partial.Resources.CPUUsedMilli != 0 {
		t.Errorf("partial: cluster must have no usage: %+v", partial.Resources)
	}
	var n1 NodeResources
	for _, n := range partial.NodeResources {
		if n.Name == "n1" {
			n1 = n
		}
	}
	if !n1.HasUsage || n1.CPUUsedMilli != 3600 {
		t.Errorf("partial: the reporting node keeps its usage: %+v", n1)
	}
	// A node that is not ready reports nothing and does not hide the rest.
	full := collectAt(t, Options{NodeUsage: usage(map[string]NodeUsage{"n1": {CPUMilli: 3600, Memory: 1 << 30}, "n2": {CPUMilli: 400, Memory: 1 << 30}})}, nodes...)
	if !full.Resources.HasUsage || full.Resources.CPUUsedMilli != 4000 {
		t.Errorf("all ready nodes report: %+v", full.Resources)
	}
}

// Odd or hostile values from the API never turn into negative or wrapped figures.
func TestResourcesClampOddValues(t *testing.T) {
	huge := sizedNode("n1", "4", "8Gi", "5000000000")
	bare := readyNode("n2") // no allocatable at all
	p := collectAt(t, Options{NodeUsage: usage(map[string]NodeUsage{"n1": {CPUMilli: -5, Memory: 1}})},
		huge, bare,
		requestingPod("a", "n1", corev1.PodRunning, req("4e15", "1Gi")),
		requestingPod("b", "n1", corev1.PodRunning, req("4e15", "1Gi")),
		requestingPod("c", "n1", corev1.PodRunning, req("4e15", "1Gi")),
		requestingPod("gone", "deleted-node", corev1.PodRunning, req("1", "1Gi")))
	r := p.Resources
	if r.CPURequestedMilli < 0 || r.CPURequestedMilli > maxFigure || r.PodsCapacity < 0 || r.PodsCapacity > maxPods || r.HasUsage || r.Pods != 3 {
		t.Errorf("cluster: %+v", r)
	}
	for _, n := range p.NodeResources {
		if n.CPURequestedMilli < 0 || n.CPURequestedMilli > maxFigure || n.PodsCapacity > maxPods || n.HasUsage {
			t.Errorf("node: %+v", n)
		}
	}
}
