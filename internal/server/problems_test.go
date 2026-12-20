package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// Verhalten: Grund, Exit-Code, Container und Image eines abstürzenden Pods,
// hängende Pods und Node-Hinweise kommen in der Antwort an. Ein Exit-Code 0
// bleibt von "unbekannt" unterscheidbar.
func TestToProtoCarriesProblemDetails(t *testing.T) {
	since := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	got := toProto(pulse.Pulse{
		CrashingPods: []pulse.CrashingPod{
			{Namespace: "prod", Name: "api-0", Reason: "OOMKilled", ExitCode: 137, HasExitCode: true, Container: "api", Image: "r/api:1"},
			{Namespace: "prod", Name: "api-1", Reason: "Completed", ExitCode: 0, HasExitCode: true},
			{Namespace: "prod", Name: "api-2"},
		},
		StuckPods:    []pulse.StuckPod{{Namespace: "mon", Name: "loki-0", Reason: "ImagePullBackOff", Container: "loki", Image: "r/loki:9", Since: since}, {Namespace: "a", Name: "b", Reason: pulse.ReasonUnschedulable}},
		PodsStuck:    7,
		NodeNotices:  []pulse.NodeNotice{{Name: "n1", MemoryPressure: true, Unschedulable: true}, {Name: "n2", DiskPressure: true, PIDPressure: true}},
		NodesNoticed: 3,
	}, time.Second)

	c := got.GetCrashingPods()
	if c[0].GetReason() != "OOMKilled" || c[0].ExitCode == nil || c[0].GetExitCode() != 137 || c[0].GetContainer() != "api" || c[0].GetImage() != "r/api:1" {
		t.Errorf("crashing[0]: %v", c[0])
	}
	if c[1].ExitCode == nil || c[1].GetExitCode() != 0 {
		t.Errorf("exit code 0 must be set: %v", c[1])
	}
	if c[2].ExitCode != nil {
		t.Errorf("unknown exit code must be unset: %v", c[2])
	}
	s := got.GetStuckPods()
	if len(s) != 2 || s[0].GetNamespace() != "mon" || s[0].GetName() != "loki-0" || s[0].GetReason() != "ImagePullBackOff" ||
		s[0].GetContainer() != "loki" || s[0].GetImage() != "r/loki:9" || !s[0].GetSince().AsTime().Equal(since) {
		t.Errorf("stuck: %v", s)
	}
	if s[1].GetSince() != nil {
		t.Errorf("zero Since must be nil: %v", s[1])
	}
	if got.GetPodsStuck() != 7 || got.GetNodesNoticed() != 3 {
		t.Errorf("counts: stuck %d noticed %d", got.GetPodsStuck(), got.GetNodesNoticed())
	}
	n := got.GetNodeNotices()
	if len(n) != 2 || n[0].GetName() != "n1" || !n[0].GetMemoryPressure() || !n[0].GetUnschedulable() || n[0].GetDiskPressure() ||
		!n[1].GetDiskPressure() || !n[1].GetPidPressure() {
		t.Errorf("notices: %v", n)
	}
}

// Verhalten: Auch mit allen Listen am Limit und längsten Namen bleibt ein Puls
// weit unter der Sendegrenze.
func TestFullPulseStaysSmall(t *testing.T) {
	long := strings.Repeat("x", 253)
	p := pulse.Pulse{Timestamp: time.Now()}
	for i := 0; i < pulse.MaxListed; i++ {
		p.NotReadyNodes = append(p.NotReadyNodes, pulse.NotReadyNode{Name: long, Reason: long[:64], Since: time.Now()})
		p.CrashingPods = append(p.CrashingPods, pulse.CrashingPod{Namespace: long, Name: long, Reason: long[:64], ExitCode: 137, HasExitCode: true, Container: long, Image: long, Since: time.Now()})
		p.StuckPods = append(p.StuckPods, pulse.StuckPod{Namespace: long, Name: long, Reason: long[:64], Container: long, Image: long, Since: time.Now()})
		p.NodeNotices = append(p.NodeNotices, pulse.NodeNotice{Name: long, MemoryPressure: true})
		p.StuckRollouts = append(p.StuckRollouts, pulse.StuckRollout{Namespace: long, Name: long, Kind: long[:64], Reason: long[:64],
			Ready: 1 << 20, Updated: 1 << 20, Desired: 1 << 20, Restarts: 1 << 20, Since: time.Now()})
		p.CrashingPods[i].Rollout = long
	}
	// 96 KiB: with 20 stuck rollouts and the rollout name on every crashing
	// pod the worst case is about 75 KB, still a hundredth of maxSendMsgSize.
	if size := proto.Size(toProto(p, time.Second)); size > 96<<10 {
		t.Errorf("full pulse is %d bytes, want at most 96 KiB", size)
	}
}

// Verhalten: Ein voller Verlauf (200 Wechsel, alle Listen am Limit, längste
// Namen) bleibt unter der Sendegrenze.
func TestFullHistoryStaysBelowSendLimit(t *testing.T) {
	long := strings.Repeat("x", 253)
	p := pulse.Pulse{Status: pulse.StatusYellow}
	for i := 0; i < pulse.MaxListed; i++ {
		p.NotReadyNodes = append(p.NotReadyNodes, pulse.NotReadyNode{Name: long, Reason: long[:64], Since: time.Now()})
		p.CrashingPods = append(p.CrashingPods, pulse.CrashingPod{Namespace: long, Name: long, Reason: long[:64], ExitCode: 137, HasExitCode: true, Container: long, Image: long, Since: time.Now()})
		p.StuckPods = append(p.StuckPods, pulse.StuckPod{Namespace: long, Name: long, Reason: long[:64], Container: long, Image: long, Since: time.Now()})
		p.CrashingPods[i].Rollout = long
	}
	p.StuckRollouts = []pulse.StuckRollout{{Namespace: long, Name: long}}
	p.RolloutsStuck = 1
	store := &pulse.Store{}
	for i := 0; i < pulse.MaxEvents+10; i++ {
		p.Timestamp = time.Now().Add(time.Duration(i-pulse.MaxEvents-10) * time.Second)
		p.Status = pulse.StatusYellow
		if i%2 == 1 {
			p.Status = pulse.StatusRed
		}
		store.Set(p)
	}
	resp, err := (&Server{store: store}).ListEvents(context.Background(), &kubepulsev1.ListEventsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.GetEvents()) != pulse.MaxEvents {
		t.Fatalf("events: %d", len(resp.GetEvents()))
	}
	// Rollouts are not part of the history.
	for _, e := range resp.GetEvents() {
		for _, c := range e.GetCrashingPods() {
			if c.GetRollout() != "" {
				t.Fatalf("history carries rollout %q", c.GetRollout())
			}
		}
	}
	if size := proto.Size(resp); size > maxSendMsgSize*3/4 {
		t.Errorf("full history is %d bytes, want at most %d (three quarters of the send limit)", size, maxSendMsgSize*3/4)
	}
}

// Verhalten: Kapazität, Reservierung und Verbrauch kommen an; ohne Messwerte
// bleibt der Verbrauch ungesetzt statt 0.
func TestToProtoCarriesResources(t *testing.T) {
	with := pulse.Resources{CPUCapacityMilli: 4000, CPURequestedMilli: 1800, CPUUsedMilli: 0, MemoryCapacity: 8 << 30,
		MemoryRequested: 2 << 30, MemoryUsed: 3 << 30, HasUsage: true, Pods: 12, PodsCapacity: 110}
	without := pulse.Resources{CPUCapacityMilli: 2000, MemoryCapacity: 4 << 30}
	got := toProto(pulse.Pulse{Resources: with, NodeResources: []pulse.NodeResources{{Name: "n1", Resources: with}, {Name: "n2", Resources: without}}}, time.Second)

	r := got.GetResources()
	if r.GetCpuCapacityMilli() != 4000 || r.GetCpuRequestedMilli() != 1800 || r.GetMemoryCapacityBytes() != 8<<30 ||
		r.GetMemoryRequestedBytes() != 2<<30 || r.GetPods() != 12 || r.GetPodsCapacity() != 110 {
		t.Errorf("cluster: %v", r)
	}
	if r.CpuUsedMilli == nil || r.GetCpuUsedMilli() != 0 || r.MemoryUsedBytes == nil || r.GetMemoryUsedBytes() != 3<<30 {
		t.Errorf("usage must be set, also when it is 0: %v", r)
	}
	n := got.GetNodeResources()
	if len(n) != 2 || n[0].GetName() != "n1" || n[0].GetResources().GetMemoryUsedBytes() != 3<<30 {
		t.Fatalf("nodes: %v", n)
	}
	if n[1].GetResources().CpuUsedMilli != nil || n[1].GetResources().MemoryUsedBytes != nil {
		t.Errorf("unknown usage must be unset: %v", n[1])
	}
}

// Verhalten: Hängende Rollouts kommen mit allen Feldern an; Zähler werden nie
// negativ, Texte aus dem Cluster gesäubert und gekürzt, die Liste höchstens
// MaxListed lang. Ein crashender Pod nennt seinen Rollout.
func TestToProtoCarriesStuckRollouts(t *testing.T) {
	since := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	p := pulse.Pulse{
		StuckRollouts: []pulse.StuckRollout{
			{Namespace: "shop", Name: "web", Kind: pulse.KindDeployment, Reason: pulse.RolloutNotReady,
				Ready: 1, Updated: 3, Desired: 3, Restarts: 5, Since: since},
			{Namespace: "s\x1b[31mhop", Name: "db\n" + strings.Repeat("x", 300), Kind: "Odd\x07Kind" + strings.Repeat("k", 100),
				Reason: "why\x1b]0;" + strings.Repeat("r", 100), Ready: -1, Updated: -2, Desired: -3, Restarts: -4},
		},
		RolloutsStuck: 2,
		CrashingPods: []pulse.CrashingPod{
			{Namespace: "shop", Name: "web-7d9f-abcde", Rollout: "web"},
			{Namespace: "shop", Name: "api-0"},
		},
	}
	got := toProto(p, time.Second)

	r := got.GetStuckRollouts()
	if len(r) != 2 || got.GetRolloutsStuck() != 2 {
		t.Fatalf("rollouts: %v, count %d", r, got.GetRolloutsStuck())
	}
	if r[0].GetNamespace() != "shop" || r[0].GetName() != "web" || r[0].GetKind() != "Deployment" || r[0].GetReason() != "not_ready" ||
		r[0].GetReady() != 1 || r[0].GetUpdated() != 3 || r[0].GetDesired() != 3 || r[0].GetRestarts() != 5 ||
		!r[0].GetSince().AsTime().Equal(since) {
		t.Errorf("rollout[0]: %v", r[0])
	}
	if r[1].GetReady() != 0 || r[1].GetUpdated() != 0 || r[1].GetDesired() != 0 || r[1].GetRestarts() != 0 {
		t.Errorf("negative counters must clamp to 0: %v", r[1])
	}
	if r[1].GetSince() != nil {
		t.Errorf("zero Since must be nil: %v", r[1])
	}
	if r[1].GetNamespace() != "s[31mhop" || strings.ContainsAny(r[1].GetName()+r[1].GetKind()+r[1].GetReason(), "\x1b\x07\n") {
		t.Errorf("texts not sanitised: %q %q %q %q", r[1].GetNamespace(), r[1].GetName(), r[1].GetKind(), r[1].GetReason())
	}
	if len(r[1].GetName()) != 253 || len(r[1].GetKind()) != 64 || len(r[1].GetReason()) != 64 {
		t.Errorf("lengths: name %d kind %d reason %d", len(r[1].GetName()), len(r[1].GetKind()), len(r[1].GetReason()))
	}
	if c := got.GetCrashingPods(); c[0].GetRollout() != "web" || c[1].GetRollout() != "" {
		t.Errorf("crashing pod rollout: %v", c)
	}

	// Liste gedeckelt, Zahl geklemmt
	var many pulse.Pulse
	for range pulse.MaxListed + 5 {
		many.StuckRollouts = append(many.StuckRollouts, pulse.StuckRollout{Namespace: "a", Name: "b"})
	}
	many.RolloutsStuck = -1
	g := toProto(many, time.Second)
	if len(g.GetStuckRollouts()) != pulse.MaxListed || g.GetRolloutsStuck() != int32(pulse.MaxListed+5) {
		t.Errorf("cap: %d entries, count %d", len(g.GetStuckRollouts()), g.GetRolloutsStuck())
	}
}
