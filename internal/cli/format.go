package cli

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

// FormatPulse renders a pulse as one summary line (with the traffic light)
// followed by one indented line per reason.
func FormatPulse(p *kubepulsev1.Pulse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  Pods: %d (running %d, pending %d, failed %d, succeeded %d, unknown %d)  Nodes: %d/%d ready  status=%s",
		p.GetTimestamp().AsTime().Local().Format(time.TimeOnly), p.GetPodsTotal(), p.GetPodsRunning(), p.GetPodsPending(),
		p.GetPodsFailed(), p.GetPodsSucceeded(), p.GetPodsUnknown(), p.GetNodesReady(), p.GetNodesTotal(), statusName(p.GetStatus()))
	for _, n := range p.GetNotReadyNodes() {
		fmt.Fprintf(&b, "\n  node %s not ready", clean(n.GetName()))
		if clean(n.GetReason()) != "" {
			fmt.Fprintf(&b, " (%s)", clean(n.GetReason()))
		}
	}
	for _, c := range p.GetCrashingPods() {
		fmt.Fprintf(&b, "\n  %s/%s (%d×)", clean(c.GetNamespace()), clean(c.GetName()), c.GetRestarts())
	}
	if more := int(p.GetPodsCrashing()) - len(p.GetCrashingPods()); more > 0 {
		fmt.Fprintf(&b, "\n  … and %d more crashing pods", more)
	}
	return b.String()
}

func statusName(s kubepulsev1.Status) string {
	switch s {
	case kubepulsev1.Status_STATUS_GREEN:
		return "green"
	case kubepulsev1.Status_STATUS_YELLOW:
		return "yellow"
	case kubepulsev1.Status_STATUS_RED:
		return "red"
	}
	return "unknown"
}

// clean drops non-printable runes (ESC, other control characters, newlines)
// from cluster-supplied text so it cannot manipulate the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}

// FormatEvents renders the traffic-light history: a header with the start of
// the recording, then one line per change (newest first, as delivered).
func FormatEvents(resp *kubepulsev1.ListEventsResponse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Verlauf seit %s (diese Replika)", resp.GetRecordingSince().AsTime().Local().Format(time.DateTime))
	if len(resp.GetEvents()) == 0 {
		b.WriteString("\nKeine Wechsel.")
		return b.String()
	}
	for _, e := range resp.GetEvents() {
		change := statusDE(e.GetFrom()) + " → " + statusDE(e.GetTo())
		if e.GetFrom() == kubepulsev1.Status_STATUS_UNSPECIFIED {
			change = "Start: " + statusDE(e.GetTo())
		}
		fmt.Fprintf(&b, "\n%s  %s", e.GetTime().AsTime().Local().Format(time.TimeOnly), change)
		if r := eventReasons(e); r != "" {
			b.WriteString("  " + r)
		}
	}
	return b.String()
}

func eventReasons(e *kubepulsev1.PulseEvent) string {
	var parts []string
	var nodes []string
	for _, n := range e.GetNotReadyNodes() {
		nodes = append(nodes, clean(n.GetName()))
	}
	if len(nodes) > 0 {
		parts = append(parts, strings.Join(nodes, ", ")+" nicht bereit")
	}
	for _, c := range e.GetCrashingPods() {
		parts = append(parts, fmt.Sprintf("%s/%s (%d×)", clean(c.GetNamespace()), clean(c.GetName()), c.GetRestarts()))
	}
	if more := int(e.GetPodsCrashing()) - len(e.GetCrashingPods()); more > 0 {
		parts = append(parts, fmt.Sprintf("+%d weitere", more))
	}
	return strings.Join(parts, ", ")
}

func statusDE(s kubepulsev1.Status) string {
	switch s {
	case kubepulsev1.Status_STATUS_GREEN:
		return "grün"
	case kubepulsev1.Status_STATUS_YELLOW:
		return "gelb"
	case kubepulsev1.Status_STATUS_RED:
		return "rot"
	}
	return "unbekannt"
}
