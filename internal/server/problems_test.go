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
	}
	if size := proto.Size(toProto(p, time.Second)); size > 64<<10 {
		t.Errorf("full pulse is %d bytes, want at most 64 KiB", size)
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
	}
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
