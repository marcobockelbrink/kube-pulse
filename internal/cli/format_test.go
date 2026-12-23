package cli

import (
	"google.golang.org/protobuf/proto"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

func TestFormatPulse(t *testing.T) {
	p := &kubepulsev1.Pulse{
		Timestamp:  timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		PodsTotal:  10,
		NodesTotal: 3,
		NodesReady: 1,
		Status:     kubepulsev1.Status_STATUS_YELLOW,
		NotReadyNodes: []*kubepulsev1.NotReadyNode{
			{Name: "n1", Reason: "KubeletNotReady"},
			{Name: "n2"},
		},
		CrashingPods: []*kubepulsev1.CrashingPod{
			{Namespace: "prod", Name: "api-0", Restarts: 14},
			{Namespace: "prod", Name: "api-1", Restarts: 2, Reason: "OOMKilled", ExitCode: proto.Int32(137), Container: "api", Image: "r/api:1\x1b[0m"},
		},
		PodsCrashing: 4,
		StuckPods: []*kubepulsev1.StuckPod{
			{Namespace: "mon", Name: "loki-0", Reason: "ImagePullBackOff", Container: "loki", Image: "r/loki:9"},
			{Namespace: "mon", Name: "big-0", Reason: "Unschedulable"},
		},
		PodsStuck: 5,
		NodeNotices: []*kubepulsev1.NodeNotice{
			{Name: "n3", MemoryPressure: true, DiskPressure: true},
			{Name: "n4", Unschedulable: true, PidPressure: true},
		},
		NodesNoticed: 3,
	}
	out := FormatPulse(p)
	for _, want := range []string{
		"status=yellow",
		"\n  node n1 not ready (KubeletNotReady)",
		"\n  node n2 not ready\n",
		"\n  prod/api-0 (14×)\n",
		"\n  prod/api-1 (2×): OOMKilled, exit 137, container api, image r/api:1[0m\n",
		"\n  … and 2 more crashing pods",
		"\n  mon/loki-0 stuck: ImagePullBackOff, container loki, image r/loki:9\n",
		"\n  mon/big-0 stuck: Unschedulable\n",
		"\n  … and 3 more stuck pods",
		"\n  node n3: memory pressure, disk pressure\n",
		"\n  node n4: PID pressure, cordoned\n",
		"\n  … and 1 more nodes with notices",
	} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if got := FormatPulse(&kubepulsev1.Pulse{}); !strings.Contains(got, "status=unknown") {
		t.Errorf("unspecified status should print unknown: %s", got)
	}
}

func TestFormatPulseStripsControlChars(t *testing.T) {
	p := &kubepulsev1.Pulse{
		NotReadyNodes: []*kubepulsev1.NotReadyNode{{Name: "n\x1b[31m1", Reason: "bad\x1b[2J\nreason"}},
		CrashingPods:  []*kubepulsev1.CrashingPod{{Namespace: "ns\x1b[0m", Name: "p\x07\x1b]0;x", Restarts: 1}},
	}
	out := FormatPulse(p)
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 7) {
		t.Errorf("control characters in output: %q", out)
	}
	if strings.Count(out, "\n") != 2 {
		t.Errorf("injected newline survived: %q", out)
	}
}

func TestFormatEvents(t *testing.T) {
	at := func(h, m, s int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(2026, 1, 2, h, m, s, 0, time.Local))
	}
	resp := &kubepulsev1.ListEventsResponse{
		RecordingSince: at(1, 0, 0),
		Events: []*kubepulsev1.PulseEvent{
			{
				Time: at(3, 4, 5), From: kubepulsev1.Status_STATUS_GREEN, To: kubepulsev1.Status_STATUS_YELLOW,
				NotReadyNodes: []*kubepulsev1.NotReadyNode{{Name: "n1"}, {Name: "n\x1b[31m2"}},
				CrashingPods:  []*kubepulsev1.CrashingPod{{Namespace: "prod", Name: "api-0\n", Restarts: 14}},
				PodsCrashing:  3,
			},
			{Time: at(1, 0, 0), From: kubepulsev1.Status_STATUS_UNSPECIFIED, To: kubepulsev1.Status_STATUS_GREEN},
		},
	}
	out := FormatEvents(resp)
	for _, want := range []string{
		"Verlauf seit 2026-01-02 01:00:00 (diese Replika)",
		"03:04:05  grün → gelb  n1, n[31m2 nicht bereit, prod/api-0 (14×), +2 weitere",
		"01:00:00  Start: grün",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.ContainsAny(out, "\x1b") || strings.Count(out, "\n") != 2 {
		t.Errorf("control characters not stripped or wrong line count:\n%q", out)
	}
	if got := FormatEvents(&kubepulsev1.ListEventsResponse{RecordingSince: at(1, 0, 0)}); !strings.Contains(got, "Keine Wechsel") {
		t.Errorf("empty history: %q", got)
	}
}

// Verhalten: Hängende Pods stehen im Verlauf als Grund für Gelb.
func TestEventReasonsListStuckPods(t *testing.T) {
	got := eventReasons(&kubepulsev1.PulseEvent{
		StuckPods: []*kubepulsev1.StuckPod{{Namespace: "mon", Name: "loki-0", Reason: "ImagePullBackOff"}},
		PodsStuck: 3,
	})
	if want := "mon/loki-0 (hängt), +2 weitere hängend"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Verhalten: Die Zusammenfassung nennt Verbrauch und Reservierung in Prozent;
// ohne Messwerte nur die Reservierung, ohne Kapazität ein Fragezeichen.
func TestFormatResources(t *testing.T) {
	used := func(v int64) *int64 { return &v }
	for want, r := range map[string]*kubepulsev1.Resources{
		"cpu: 42% used, 63% requested  memory: 71% used, 80% requested  pods: 212/550": {
			CpuCapacityMilli: 10000, CpuRequestedMilli: 6300, CpuUsedMilli: used(4200),
			MemoryCapacityBytes: 1000, MemoryRequestedBytes: 800, MemoryUsedBytes: used(705), Pods: 212, PodsCapacity: 550},
		"cpu: 50% requested  memory: ? requested  pods: 0/0": {CpuCapacityMilli: 2000, CpuRequestedMilli: 1000},
	} {
		if got := formatResources(r); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if out := FormatPulse(&kubepulsev1.Pulse{}); strings.Contains(out, "cpu:") {
		t.Errorf("an old agent sends no resources, so no line: %s", out)
	}
}

// Verhalten: Hängende Rollouts stehen je mit Art, Grund und bereit/gewünscht
// in der Ausgabe, der Rest als Zahl; ein crashender Pod nennt seinen Rollout.
func TestFormatPulseStuckRollouts(t *testing.T) {
	p := &kubepulsev1.Pulse{
		Status: kubepulsev1.Status_STATUS_YELLOW,
		CrashingPods: []*kubepulsev1.CrashingPod{
			{Namespace: "shop", Name: "web-7d9f-abcde", Restarts: 5, Rollout: "web"},
		},
		PodsCrashing: 1,
		StuckRollouts: []*kubepulsev1.StuckRollout{
			{Namespace: "shop", Name: "web", Kind: "Deployment", Reason: "not_ready", Ready: 1, Updated: 3, Desired: 3},
			{Namespace: "db", Name: "pg", Kind: "StatefulSet", Reason: "crashing", Ready: 0, Updated: 1, Desired: 3, Restarts: 7},
			{Namespace: "x\x1b[2J", Name: "y\n", Kind: "Rollout", Reason: "odd", Desired: 2},
		},
		RolloutsStuck: 5,
	}
	out := FormatPulse(p)
	for _, want := range []string{
		"\n  shop/web-7d9f-abcde (5×): rollout web\n",
		"\n  shop/web rollout stuck (Deployment): not_ready 1/3\n",
		"\n  db/pg rollout stuck (StatefulSet): crashing 0/3, 7 restarts\n",
		"\n  x[2J/y rollout stuck (Rollout): odd 0/2\n",
		"\n  … and 2 more stuck rollouts",
	} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

// Verhalten: Zertifikate ab d30 stehen je in einer Zeile mit Ablauf; der
// Kubelet-Zustand erscheint, wenn er nicht OK ist. Ohne Prüfung bleibt die
// Ausgabe leer.
func TestFormatPulseCerts(t *testing.T) {
	now := time.Now()
	cert := func(kind, name string, in time.Duration) *kubepulsev1.Certificate {
		return &kubepulsev1.Certificate{Sources: []*kubepulsev1.CertSource{{Kind: kind, Name: name}}, NotAfter: timestamppb.New(now.Add(in))}
	}
	p := &kubepulsev1.Pulse{Certs: &kubepulsev1.CertCheck{
		CheckedTime: timestamppb.New(now),
		Certificates: []*kubepulsev1.Certificate{
			cert("kubelet", "node-3", -48*time.Hour-time.Minute),
			cert("kubelet", "node-4", 5*24*time.Hour+time.Hour),
			cert("apiserver", "x\x1b[2J", 12*time.Hour+time.Minute),
			cert("cluster-ca", "ca", 200*24*time.Hour),
		},
		KubeletState:        kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_PARTIAL,
		KubeletsUnreachable: 2,
	}}
	out := FormatPulse(p) + "\n"
	for _, want := range []string{
		"\n  certificate kubelet node-3 expired 2 days ago\n",
		"\n  certificate kubelet node-4 expires in 5 days\n",
		"\n  certificate apiserver x[2J expires in 12 hours\n",
		"\n  kubelet certificates: 2 kubelets unreachable\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "cluster-ca") {
		t.Errorf("certificate far from expiry must not be listed:\n%s", out)
	}

	p.Certs.KubeletState = kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_OK
	p.Certs.KubeletsUnreachable = 0
	if strings.Contains(FormatPulse(p), "kubelet certificates") {
		t.Errorf("state OK must print nothing")
	}
	p.Certs.KubeletState = kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_NO_ACCESS
	if !strings.Contains(FormatPulse(p), "kubelet certificates: no access") {
		t.Errorf("no access missing")
	}
	p.Certs.KubeletState = kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_OFF
	if !strings.Contains(FormatPulse(p), "kubelet certificates: not checked (switched off)") {
		t.Errorf("off missing")
	}

	// nie geprüft: nichts ausgeben
	p.Certs.CheckedTime = nil
	if out := FormatPulse(p); strings.Contains(out, "certificate") || strings.Contains(out, "kubelet certificates") {
		t.Errorf("never checked must print nothing:\n%s", out)
	}
	if out := FormatPulse(&kubepulsev1.Pulse{}); strings.Contains(out, "certificate") {
		t.Errorf("old agent must print nothing:\n%s", out)
	}
}

// Verhalten: Beitretende und gewartete Nodes stehen hinter der Bereit-Zahl und
// in ihrer eigenen Zeile, nur echte Ausfälle heißen "not ready".
func TestFormatPulseNodeStates(t *testing.T) {
	p := &kubepulsev1.Pulse{
		NodesTotal: 5, NodesReady: 2, NodesJoining: 1, NodesMaintenance: 1,
		NotReadyNodes: []*kubepulsev1.NotReadyNode{
			{Name: "n3", State: kubepulsev1.NodeState_NODE_STATE_JOINING},
			{Name: "n4", State: kubepulsev1.NodeState_NODE_STATE_MAINTENANCE},
			{Name: "n5", State: kubepulsev1.NodeState_NODE_STATE_NOT_READY},
		},
	}
	out := FormatPulse(p)
	for _, want := range []string{
		"Nodes: 2/5 ready, 1 joining, 1 in maintenance",
		"\n  node n3 joining\n", "\n  node n4 in maintenance\n", "\n  node n5 not ready",
	} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if got := FormatPulse(&kubepulsev1.Pulse{NodesTotal: 3, NodesReady: 3}); !strings.Contains(got, "Nodes: 3/3 ready ") {
		t.Errorf("no suffix without joining/maintenance: %s", got)
	}
}

// Verhalten: Node-Einträge im Verlauf sagen in Worten, was passiert ist.
func TestFormatEventsNodeEntries(t *testing.T) {
	at := timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local))
	ev := func(kind, reason string) *kubepulsev1.PulseEvent {
		return &kubepulsev1.PulseEvent{Time: at, From: kubepulsev1.Status_STATUS_GREEN, To: kubepulsev1.Status_STATUS_GREEN,
			NodeEvent: &kubepulsev1.NodeEvent{Kind: kind, Name: "node-3\x1b[0m", Reason: reason}}
	}
	out := FormatEvents(&kubepulsev1.ListEventsResponse{RecordingSince: at, Events: []*kubepulsev1.PulseEvent{
		ev("lost", "unplanned"), ev("removed", "autoscaler"), ev("removed", "maintenance"), ev("joined", ""), ev("neu", ""),
	}})
	for _, want := range []string{
		"03:04:05  node-3[0m verschwunden (nicht vom Autoscaler entfernt)",
		"03:04:05  node-3[0m entfernt (Autoscaler)",
		"03:04:05  node-3[0m entfernt (Wartung)",
		"03:04:05  node-3[0m beigetreten",
		"03:04:05  node-3[0m: neu",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "grün → grün") || strings.ContainsAny(out, "\x1b") {
		t.Errorf("node entries must not show a colour change or control chars:\n%q", out)
	}
}

// Verhalten: Die CLI fordert Node-Einträge im Verlauf ausdrücklich an.
func TestEventsRequestAsksForNodeEvents(t *testing.T) {
	req := eventsRequest(time.Time{})
	if !req.GetIncludeNodeEvents() || req.GetSince() != nil {
		t.Fatalf("want node events and no since, got %v", req)
	}
	if req := eventsRequest(time.Unix(100, 0)); req.GetSince().AsTime().Unix() != 100 {
		t.Fatalf("since not set: %v", req)
	}
}

// Verhalten: Die Puls-Ausgabe nennt ein laufendes Plattform-Update in einer
// Zeile direkt nach der Zusammenfassung; ohne Beginn entfällt die Uhrzeit.
func TestFormatPulsePlatformUpdate(t *testing.T) {
	since := time.Date(2026, 12, 22, 17, 21, 0, 0, time.Local)
	p := &kubepulsev1.Pulse{NodesTotal: 14, NodesReady: 14, PlatformUpdate: &kubepulsev1.PlatformUpdate{
		Since: timestamppb.New(since), NodesDone: 3, NodesTotal: 14}}
	lines := strings.Split(FormatPulse(p), "\n")
	if len(lines) < 2 || lines[1] != "  platform update: 3/14 nodes done, since 17:21" {
		t.Errorf("want platform line right after summary, got %q", lines)
	}
	p.PlatformUpdate.Since = nil
	lines = strings.Split(FormatPulse(p), "\n")
	if len(lines) < 2 || lines[1] != "  platform update: 3/14 nodes done" {
		t.Errorf("without since: got %q", lines)
	}
	for _, zero := range []*timestamppb.Timestamp{{}, timestamppb.New(time.Time{})} {
		p.PlatformUpdate.Since = zero
		lines = strings.Split(FormatPulse(p), "\n")
		if len(lines) < 2 || lines[1] != "  platform update: 3/14 nodes done" {
			t.Errorf("zero since %v must not print a time: %q", zero, lines)
		}
	}
	if got := FormatPulse(&kubepulsev1.Pulse{NodesTotal: 3, NodesReady: 3}); strings.Contains(got, "platform update") {
		t.Errorf("no line without the field: %s", got)
	}
}

// Verhalten: get zeigt Version, neueren Patch, Support-Ende und die Versionen
// der Nodes; was der Agent nicht weiß, fehlt.
func TestFormatClusterInfo(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	day := func(s string) *timestamppb.Timestamp {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return timestamppb.New(d)
	}
	nodes := []*kubepulsev1.VersionCount{{Version: "v1.35.6", Nodes: 12}, {Version: "v1.35.4", Nodes: 3}}
	for name, tc := range map[string]struct {
		in   *kubepulsev1.ClusterInfo
		want string
	}{
		"older agent": {nil, ""},
		"no list":     {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1.35.6"}, "\n  Kubernetes v1.35.6"},
		"newer patch": {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1.35.6", NewerPatch: "1.35.12", SupportEnds: day("2027-02-28"),
			Kubelets: nodes, KubeletsTotal: 12, Systems: []*kubepulsev1.VersionCount{{Version: "Talos (v1.13.1)", Nodes: 15}}, SystemsTotal: 1},
			"\n  Kubernetes v1.35.6, newer patch v1.35.12, support until 2027-02-28" +
				"\n  node versions: 12 × v1.35.6, 3 × v1.35.4, +10 more\n  systems: 15 × Talos (v1.13.1)"},
		"last day of support": {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1.35.12", SupportEnds: day("2026-12-23"), ListTime: day("2026-12-23")},
			"\n  Kubernetes v1.35.12, newest patch, support until 2026-12-23"},
		"support over": {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1.34.13", SupportEnds: day("2026-10-27"), ListTime: day("2026-12-23")},
			"\n  Kubernetes v1.34.13, newest patch, support ended 2026-10-27"},
		"old list": {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1.35.12", SupportEnds: day("2027-02-28"), ListTime: day("2026-12-01")},
			"\n  Kubernetes v1.35.12, support until 2027-02-28"},
		"managed": {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1.35.6-gke.1", SupportEnds: day("2027-02-28"), Managed: true},
			"\n  Kubernetes v1.35.6-gke.1, project support until 2027-02-28"},
		"control characters": {&kubepulsev1.ClusterInfo{ApiServerVersion: "v1\x1b[31m"}, "\n  Kubernetes v1[31m"},
	} {
		var b strings.Builder
		formatClusterInfo(&b, tc.in, now)
		if b.String() != tc.want {
			t.Errorf("%s: %q, want %q", name, b.String(), tc.want)
		}
	}
	if out := FormatPulse(&kubepulsev1.Pulse{ClusterInfo: &kubepulsev1.ClusterInfo{ApiServerVersion: "v1.35.6"}}); !strings.Contains(out, "Kubernetes v1.35.6") {
		t.Errorf("get does not show the version: %q", out)
	}
}
