package cli

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/certs"
)

// FormatPulse renders a pulse as one summary line (with the traffic light)
// followed by one indented line per reason.
func FormatPulse(p *kubepulsev1.Pulse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  Pods: %d (running %d, pending %d, failed %d, succeeded %d, unknown %d)  Nodes: %d/%d ready%s  status=%s",
		p.GetTimestamp().AsTime().Local().Format(time.TimeOnly), p.GetPodsTotal(), p.GetPodsRunning(), p.GetPodsPending(),
		p.GetPodsFailed(), p.GetPodsSucceeded(), p.GetPodsUnknown(), p.GetNodesReady(), p.GetNodesTotal(), nodeCounts(p), statusName(p.GetStatus()))
	if u := p.GetPlatformUpdate(); u != nil {
		fmt.Fprintf(&b, "\n  platform update: %d/%d nodes done", u.GetNodesDone(), u.GetNodesTotal())
		// The server sends the value as it is; a zero time is never shown.
		if t := u.GetSince().AsTime(); u.GetSince() != nil && t.Unix() > 0 {
			b.WriteString(", since " + t.Local().Format("15:04"))
		}
	}
	if r := p.GetResources(); r != nil {
		b.WriteString("\n  " + formatResources(r))
	}
	formatClusterInfo(&b, p.GetClusterInfo(), time.Now())
	for _, n := range p.GetNotReadyNodes() {
		switch n.GetState() {
		case kubepulsev1.NodeState_NODE_STATE_JOINING:
			fmt.Fprintf(&b, "\n  node %s joining", clean(n.GetName()))
		case kubepulsev1.NodeState_NODE_STATE_MAINTENANCE:
			fmt.Fprintf(&b, "\n  node %s in maintenance", clean(n.GetName()))
		default:
			fmt.Fprintf(&b, "\n  node %s not ready", clean(n.GetName()))
		}
		if clean(n.GetReason()) != "" {
			fmt.Fprintf(&b, " (%s)", clean(n.GetReason()))
		}
	}
	for _, c := range p.GetCrashingPods() {
		fmt.Fprintf(&b, "\n  %s/%s (%d×)", clean(c.GetNamespace()), clean(c.GetName()), c.GetRestarts())
		var d []string
		if r := clean(c.GetReason()); r != "" {
			d = append(d, r)
		}
		if c.ExitCode != nil {
			d = append(d, fmt.Sprintf("exit %d", c.GetExitCode()))
		}
		d = appendContainer(d, c.GetContainer(), c.GetImage())
		if ro := clean(c.GetRollout()); ro != "" {
			d = append(d, "rollout "+ro)
		}
		if len(d) > 0 {
			b.WriteString(": " + strings.Join(d, ", "))
		}
	}
	if more := int(p.GetPodsCrashing()) - len(p.GetCrashingPods()); more > 0 {
		fmt.Fprintf(&b, "\n  … and %d more crashing pods", more)
	}
	for _, s := range p.GetStuckPods() {
		d := appendContainer([]string{clean(s.GetReason())}, s.GetContainer(), s.GetImage())
		fmt.Fprintf(&b, "\n  %s/%s stuck: %s", clean(s.GetNamespace()), clean(s.GetName()), strings.Join(d, ", "))
	}
	if more := int(p.GetPodsStuck()) - len(p.GetStuckPods()); more > 0 {
		fmt.Fprintf(&b, "\n  … and %d more stuck pods", more)
	}
	for _, r := range p.GetStuckRollouts() {
		fmt.Fprintf(&b, "\n  %s/%s rollout stuck (%s): %s %d/%d", clean(r.GetNamespace()), clean(r.GetName()),
			clean(r.GetKind()), clean(r.GetReason()), r.GetReady(), r.GetDesired())
		if r.GetRestarts() > 0 {
			fmt.Fprintf(&b, ", %d restarts", r.GetRestarts())
		}
	}
	if more := int(p.GetRolloutsStuck()) - len(p.GetStuckRollouts()); more > 0 {
		fmt.Fprintf(&b, "\n  … and %d more stuck rollouts", more)
	}
	for _, n := range p.GetNodeNotices() {
		var d []string
		if n.GetMemoryPressure() {
			d = append(d, "memory pressure")
		}
		if n.GetDiskPressure() {
			d = append(d, "disk pressure")
		}
		if n.GetPidPressure() {
			d = append(d, "PID pressure")
		}
		if n.GetUnschedulable() {
			d = append(d, "cordoned")
		}
		fmt.Fprintf(&b, "\n  node %s: %s", clean(n.GetName()), strings.Join(d, ", "))
	}
	if more := int(p.GetNodesNoticed()) - len(p.GetNodeNotices()); more > 0 {
		fmt.Fprintf(&b, "\n  … and %d more nodes with notices", more)
	}
	formatCerts(&b, p.GetCerts(), time.Now())
	return b.String()
}

// maxReleaseListAge is how old the release list may be for "newest patch";
// patches come about once a month.
const maxReleaseListAge = 14 * 24 * time.Hour

// formatClusterInfo writes the versions of the cluster. The day support ends
// still counts as supported.
func formatClusterInfo(b *strings.Builder, c *kubepulsev1.ClusterInfo, now time.Time) {
	if v := clean(c.GetApiServerVersion()); v != "" {
		b.WriteString("\n  Kubernetes " + v)
		if ends := c.GetSupportEnds(); ends != nil {
			switch {
			case c.GetNewerPatch() != "":
				b.WriteString(", newer patch v" + clean(c.GetNewerPatch()))
			case !c.GetManaged() && now.Sub(c.GetListTime().AsTime()) <= maxReleaseListAge:
				b.WriteString(", newest patch")
			}
			project := ""
			if c.GetManaged() {
				project = "project "
			}
			verb := "until"
			if !now.Before(ends.AsTime().AddDate(0, 0, 1)) {
				verb = "ended"
			}
			fmt.Fprintf(b, ", %ssupport %s %s", project, verb, ends.AsTime().Format(time.DateOnly))
		}
	}
	formatCounts(b, "node versions", c.GetKubelets(), int(c.GetKubeletsTotal()))
	formatCounts(b, "systems", c.GetSystems(), int(c.GetSystemsTotal()))
}

func formatCounts(b *strings.Builder, label string, vs []*kubepulsev1.VersionCount, total int) {
	if len(vs) == 0 {
		return
	}
	parts := make([]string, len(vs), len(vs)+1)
	for i, v := range vs {
		parts[i] = fmt.Sprintf("%d × %s", v.GetNodes(), clean(v.GetVersion()))
	}
	if more := total - len(vs); more > 0 {
		parts = append(parts, fmt.Sprintf("+%d more", more))
	}
	fmt.Fprintf(b, "\n  %s: %s", label, strings.Join(parts, ", "))
}

// formatCerts lists the certificates at level d30 or worse, one line each,
// and the kubelet state when it is not OK. Nothing before the first check.
func formatCerts(b *strings.Builder, c *kubepulsev1.CertCheck, now time.Time) {
	if c == nil || c.GetCheckedTime() == nil {
		return
	}
	for _, ce := range c.GetCertificates() {
		if ce.GetNotAfter() == nil {
			continue
		}
		notAfter := ce.GetNotAfter().AsTime()
		if certs.LevelAt(notAfter, now) == certs.LevelOK {
			continue
		}
		where := "unknown"
		if s := ce.GetSources(); len(s) > 0 {
			where = clean(s[0].GetKind()) + " " + clean(s[0].GetName())
		}
		if left := notAfter.Sub(now); left <= 0 {
			fmt.Fprintf(b, "\n  certificate %s expired %s ago", where, humanSpan(-left))
		} else {
			fmt.Fprintf(b, "\n  certificate %s expires in %s", where, humanSpan(left))
		}
	}
	switch c.GetKubeletState() {
	case kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_OFF:
		b.WriteString("\n  kubelet certificates: not checked (switched off)")
	case kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_NO_ACCESS:
		b.WriteString("\n  kubelet certificates: no access (network policy)")
	case kubepulsev1.KubeletCertState_KUBELET_CERT_STATE_PARTIAL:
		fmt.Fprintf(b, "\n  kubelet certificates: %d kubelets unreachable", c.GetKubeletsUnreachable())
	}
}

// humanSpan renders a duration as whole days, else hours, else minutes.
func humanSpan(d time.Duration) string {
	unit := func(n int, name string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", name)
		}
		return fmt.Sprintf("%d %ss", n, name)
	}
	switch {
	case d >= 24*time.Hour:
		return unit(int(d/(24*time.Hour)), "day")
	case d >= time.Hour:
		return unit(int(d/time.Hour), "hour")
	}
	return unit(int(d/time.Minute), "minute")
}

// formatResources renders CPU, memory and pod slots as shares of the capacity.
func formatResources(r *kubepulsev1.Resources) string {
	share := func(part, whole int64) string {
		if whole <= 0 {
			return "?"
		}
		return fmt.Sprintf("%d%%", (part*100+whole/2)/whole)
	}
	one := func(name string, used *int64, requested, capacity int64) string {
		if used == nil {
			return fmt.Sprintf("%s: %s requested", name, share(requested, capacity))
		}
		return fmt.Sprintf("%s: %s used, %s requested", name, share(*used, capacity), share(requested, capacity))
	}
	return fmt.Sprintf("%s  %s  pods: %d/%d",
		one("cpu", r.CpuUsedMilli, r.GetCpuRequestedMilli(), r.GetCpuCapacityMilli()),
		one("memory", r.MemoryUsedBytes, r.GetMemoryRequestedBytes(), r.GetMemoryCapacityBytes()),
		r.GetPods(), r.GetPodsCapacity())
}

// appendContainer adds the container and image of a problem pod, if known.
func appendContainer(d []string, container, image string) []string {
	if c := clean(container); c != "" {
		d = append(d, "container "+c)
	}
	if i := clean(image); i != "" {
		d = append(d, "image "+i)
	}
	return d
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

// nodeCounts is the suffix after the ready count: ", 1 joining, 1 in maintenance".
func nodeCounts(p *kubepulsev1.Pulse) string {
	var s string
	if n := p.GetNodesJoining(); n > 0 {
		s += fmt.Sprintf(", %d joining", n)
	}
	if n := p.GetNodesMaintenance(); n > 0 {
		s += fmt.Sprintf(", %d in maintenance", n)
	}
	return s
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
		if ne := e.GetNodeEvent(); ne != nil {
			fmt.Fprintf(&b, "\n%s  %s", e.GetTime().AsTime().Local().Format(time.TimeOnly), nodeEventText(ne))
			continue
		}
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

// nodeEventText says what happened to a node; unknown kinds from newer
// agents are shown neutrally.
func nodeEventText(ne *kubepulsev1.NodeEvent) string {
	name := clean(ne.GetName())
	switch ne.GetKind() {
	case "lost":
		return name + " verschwunden (nicht vom Autoscaler entfernt)"
	case "removed":
		switch ne.GetReason() {
		case "autoscaler":
			return name + " entfernt (Autoscaler)"
		case "maintenance":
			return name + " entfernt (Wartung)"
		}
		return name + " entfernt"
	case "joined":
		return name + " beigetreten"
	}
	return name + ": " + clean(ne.GetKind())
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
	for _, s := range e.GetStuckPods() {
		parts = append(parts, fmt.Sprintf("%s/%s (hängt)", clean(s.GetNamespace()), clean(s.GetName())))
	}
	if more := int(e.GetPodsStuck()) - len(e.GetStuckPods()); more > 0 {
		parts = append(parts, fmt.Sprintf("+%d weitere hängend", more))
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
