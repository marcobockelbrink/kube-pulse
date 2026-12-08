package cli

import (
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
		},
		PodsCrashing: 3,
	}
	out := FormatPulse(p)
	for _, want := range []string{
		"status=yellow",
		"\n  node n1 not ready (KubeletNotReady)",
		"\n  node n2 not ready\n",
		"\n  prod/api-0 (14×)",
		"\n  … and 2 more crashing pods",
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
