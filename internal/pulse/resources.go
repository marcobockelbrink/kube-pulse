package pulse

import (
	"context"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	// maxFigure bounds every CPU and memory figure, so sums over many nodes
	// and odd values from the API can never wrap an int64.
	maxFigure = int64(1) << 53
	// maxPods bounds pod counts (they travel as int32).
	maxPods = 1 << 30
)

// clamp limits v to 0..maxFigure.
func clamp(v int64) int64 { return min(max(v, 0), maxFigure) }

// add sums two clamped figures without leaving 0..maxFigure.
func add(a, b int64) int64 { return clamp(clamp(a) + clamp(b)) }

// DefaultUsageTimeout bounds the metrics request of one collection round: a
// slow metrics API must not delay the traffic light.
const DefaultUsageTimeout = 5 * time.Second

// NodeUsage is what a node currently uses, as the metrics API reports it.
type NodeUsage struct {
	CPUMilli int64
	Memory   int64
}

// Resources are capacity, requests and (if the cluster reports it) usage of
// CPU, memory and pod slots. Capacity is what pods may use (allocatable).
// They never change the traffic light.
type Resources struct {
	CPUCapacityMilli  int64
	CPURequestedMilli int64
	CPUUsedMilli      int64
	// Memory in bytes.
	MemoryCapacity  int64
	MemoryRequested int64
	MemoryUsed      int64
	// HasUsage is false without a metrics API (or without metrics for this
	// node); the Used fields are then zero and mean "unknown".
	HasUsage bool
	// Pods counts the pods on the node that still hold their requests
	// (not Succeeded or Failed).
	Pods         int
	PodsCapacity int
}

// NodeResources are the resources of one node.
type NodeResources struct {
	Name string
	Resources
}

// load is the highest known share (0..1 and above) of a resource in use or
// requested; it orders the node list.
func (r Resources) load() float64 {
	share := func(part, whole int64) float64 {
		if whole <= 0 {
			return 0
		}
		return float64(part) / float64(whole)
	}
	return max(share(r.CPUUsedMilli, r.CPUCapacityMilli), share(r.MemoryUsed, r.MemoryCapacity),
		share(r.CPURequestedMilli, r.CPUCapacityMilli), share(r.MemoryRequested, r.MemoryCapacity))
}

// podRequests returns what the scheduler reserves for a pod: the larger of
// all long-running containers together (regular containers and sidecars)
// and the peak of the init phase (an init container plus the sidecars
// declared before it, which are already running), plus the pod overhead.
// Pod-level requests, where set, replace that figure per resource.
func podRequests(pod *corev1.Pod) (cpuMilli, memory int64) {
	get := func(r corev1.ResourceRequirements) (int64, int64) {
		return clamp(r.Requests.Cpu().MilliValue()), clamp(r.Requests.Memory().Value())
	}
	for _, c := range pod.Spec.Containers {
		cpu, mem := get(c.Resources)
		cpuMilli, memory = add(cpuMilli, cpu), add(memory, mem)
	}
	var sideCPU, sideMem, initCPU, initMem int64
	for _, c := range pod.Spec.InitContainers {
		cpu, mem := get(c.Resources)
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			sideCPU, sideMem = add(sideCPU, cpu), add(sideMem, mem)
			initCPU, initMem = max(initCPU, sideCPU), max(initMem, sideMem)
			continue
		}
		initCPU, initMem = max(initCPU, add(cpu, sideCPU)), max(initMem, add(mem, sideMem))
	}
	cpuMilli, memory = max(add(cpuMilli, sideCPU), initCPU), max(add(memory, sideMem), initMem)
	if pod.Spec.Resources != nil {
		if q, ok := pod.Spec.Resources.Requests[corev1.ResourceCPU]; ok {
			cpuMilli = clamp(q.MilliValue())
		}
		if q, ok := pod.Spec.Resources.Requests[corev1.ResourceMemory]; ok {
			memory = clamp(q.Value())
		}
	}
	return add(cpuMilli, pod.Spec.Overhead.Cpu().MilliValue()), add(memory, pod.Spec.Overhead.Memory().Value())
}

// usageResult is the outcome of one metrics read.
type usageResult struct {
	byNode map[string]NodeUsage
	err    error
}

// startUsage reads the node usage in the background, so a slow metrics API
// runs alongside the pod and node lists instead of after them. It returns
// nil if opts has no reader. The channel always receives exactly one result.
func startUsage(ctx context.Context, opts Options) <-chan usageResult {
	if opts.NodeUsage == nil {
		return nil
	}
	timeout := opts.UsageTimeout
	if timeout <= 0 {
		timeout = DefaultUsageTimeout
	}
	out := make(chan usageResult, 1)
	go func() {
		uctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		used, err := opts.NodeUsage(uctx)
		out <- usageResult{used, err}
	}()
	return out
}

// collectResources fills p.Resources and p.NodeResources. A failing or slow
// metrics API only leaves the usage out and is reported in p.UsageError.
func collectResources(p *Pulse, pods []corev1.Pod, nodes []corev1.Node, usage <-chan usageResult) {
	byNode := make(map[string]*NodeResources, len(nodes))
	list := make([]*NodeResources, 0, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		n := &NodeResources{Name: truncate(node.Name, maxNameLen)}
		n.CPUCapacityMilli = clamp(node.Status.Allocatable.Cpu().MilliValue())
		n.MemoryCapacity = clamp(node.Status.Allocatable.Memory().Value())
		n.PodsCapacity = int(min(max(node.Status.Allocatable.Pods().Value(), 0), maxPods))
		byNode[node.Name] = n
		list = append(list, n)
	}
	for i := range pods {
		pod := &pods[i]
		n := byNode[pod.Spec.NodeName]
		if n == nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		cpu, mem := podRequests(pod)
		n.CPURequestedMilli = add(n.CPURequestedMilli, cpu)
		n.MemoryRequested = add(n.MemoryRequested, mem)
		n.Pods = min(n.Pods+1, maxPods)
	}
	if usage != nil {
		u := <-usage
		p.UsageError = u.err
		if u.err == nil {
			for name, v := range u.byNode {
				if n := byNode[name]; n != nil && v.CPUMilli >= 0 && v.Memory >= 0 {
					n.CPUUsedMilli, n.MemoryUsed, n.HasUsage = clamp(v.CPUMilli), clamp(v.Memory), true
				}
			}
		}
	}
	// The cluster-wide usage needs every ready node: a sum over some nodes
	// against the capacity of all would look far too low. Nodes that are not
	// ready report nothing and are not required.
	ready := make(map[string]bool, len(nodes))
	for i := range nodes {
		for _, c := range nodes[i].Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				ready[nodes[i].Name] = true
			}
		}
	}
	complete, reporting := true, 0
	for i, n := range list {
		p.Resources.CPUCapacityMilli = add(p.Resources.CPUCapacityMilli, n.CPUCapacityMilli)
		p.Resources.CPURequestedMilli = add(p.Resources.CPURequestedMilli, n.CPURequestedMilli)
		p.Resources.CPUUsedMilli = add(p.Resources.CPUUsedMilli, n.CPUUsedMilli)
		p.Resources.MemoryCapacity = add(p.Resources.MemoryCapacity, n.MemoryCapacity)
		p.Resources.MemoryRequested = add(p.Resources.MemoryRequested, n.MemoryRequested)
		p.Resources.MemoryUsed = add(p.Resources.MemoryUsed, n.MemoryUsed)
		p.Resources.Pods = min(p.Resources.Pods+n.Pods, maxPods)
		p.Resources.PodsCapacity = min(p.Resources.PodsCapacity+n.PodsCapacity, maxPods)
		if n.HasUsage {
			reporting++
		} else if ready[nodes[i].Name] {
			complete = false
		}
	}
	if complete && reporting > 0 {
		p.Resources.HasUsage = true
	} else {
		p.Resources.CPUUsedMilli, p.Resources.MemoryUsed = 0, 0
	}
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := list[i].load(), list[j].load(); a != b {
			return a > b
		}
		return list[i].Name < list[j].Name
	})
	if len(list) > MaxListed {
		list = list[:MaxListed]
	}
	for _, n := range list {
		p.NodeResources = append(p.NodeResources, *n)
	}
}
