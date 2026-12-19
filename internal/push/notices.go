package push

import (
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

// NoticeSource liefert die Hinweise einer Art für den Statusbericht. ok=false
// heißt: keine Aussage zu dieser Art, sie fehlt im Bericht (etwas anderes als
// eine leere Liste, die „nichts offen“ sagt).
// sealCVE is a variable so tests can force a seal error.
var sealCVE = pushproto.SealCVE

type NoticeSource func(p pulse.Pulse, keys pushproto.Keys, clusterID string) (kind string, list []pushproto.Notice, ok bool, err error)

// versionList formats "1.31.2×3,1.30.9"; the API server (0 nodes) is the bare version.
func versionList(vs []cve.VersionCount) string {
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		if v.Nodes > 0 {
			parts = append(parts, fmt.Sprintf("%s×%d", v.Version, v.Nodes))
		} else {
			parts = append(parts, v.Version)
		}
	}
	return strings.Join(parts, ",")
}

// cveFindings returns the findings to report: highest severity first,
// withdrawn after the open ones, then by ID, at most MaxNoticesPerKind (whole
// levels only).
// ok=false when the kind cannot be stated: no result yet, or a finding has a
// level the relay does not know (reporting without it could claim "nothing open").
func cveFindings(p pulse.Pulse) (fs []cve.Finding, ok bool, bad []string) {
	if p.CVE.State != pulse.CVEOK {
		return nil, false, nil
	}
	for _, f := range p.CVE.Findings {
		if pushproto.LevelRank("cve", string(f.Severity)) == 0 {
			bad = append(bad, f.ID)
		}
	}
	if len(bad) > 0 {
		return nil, false, bad
	}
	fs = append([]cve.Finding(nil), p.CVE.Findings...)
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Withdrawn != b.Withdrawn {
			return !a.Withdrawn
		}
		if a.Severity.Rank() != b.Severity.Rank() {
			return a.Severity.Rank() > b.Severity.Rank()
		}
		return a.ID < b.ID
	})
	if len(fs) > pushproto.MaxNoticesPerKind {
		// Drop whole groups from the bottom (withdrawn, then the lowest
		// level), never part of one: a cut finding of a reported level would
		// read as "resolved". If even the highest group does not fit, there
		// is no statement.
		group := func(f cve.Finding) string { return fmt.Sprintf("%t/%s", f.Withdrawn, f.Severity) }
		end := 0
		for i := 1; i <= len(fs); i++ {
			if i == len(fs) || group(fs[i]) != group(fs[i-1]) {
				if i > pushproto.MaxNoticesPerKind {
					break
				}
				end = i
			}
		}
		if end == 0 {
			return nil, false, nil
		}
		fs = fs[:end]
	}
	return fs, true, nil
}

// cveNotices builds the cve notices. If any finding cannot be represented
// (unknown level or seal error) the kind is left out for this cycle (no
// statement), never reported as a shorter list: that would read as "resolved".
// Logged once per ID, class only.
func cveNotices(log *slog.Logger) NoticeSource {
	var mu sync.Mutex
	logged := map[string]bool{}
	note := func(id, class string) {
		mu.Lock()
		first := !logged[id]
		logged[id] = true
		mu.Unlock()
		if first && log != nil {
			log.Warn("cve notices left out of the report", slog.String("id", id), slog.String("error_class", class))
		}
	}
	return func(p pulse.Pulse, keys pushproto.Keys, clusterID string) (string, []pushproto.Notice, bool, error) {
		const kind = "cve"
		fs, ok, bad := cveFindings(p)
		for _, id := range bad {
			note(id, "level")
		}
		if !ok {
			return kind, nil, false, nil
		}
		list := make([]pushproto.Notice, 0, len(fs))
		for _, f := range fs {
			d, err := sealCVE(keys.Detail, clusterID, pushproto.CVEDetails{
				ID: f.ID, Component: f.Component, Severity: string(f.Severity),
				Current: versionList(f.Current), Fixed: strings.Join(f.Fixed, ","),
			})
			if err != nil {
				note(f.ID, "seal")
				return kind, nil, false, nil
			}
			list = append(list, pushproto.Notice{
				Tag: pushproto.NoticeTag(keys.Detail, kind, f.ID), Level: string(f.Severity), D: d, Withdrawn: f.Withdrawn,
			})
		}
		return kind, list, true, nil
	}
}

// fingerprint covers kinds, tags, levels and withdrawn flags (not the blobs,
// which change with every sealing), so it only changes with the findings. It
// does no sealing, so Run can call it on every wake.
//
// It also covers the stuck rollouts of a non-green pulse (count and names), so
// a rollout that gets stuck while the status stays yellow is reported and the
// relay holds current details. Other detail changes (e.g. which pods crash)
// still wait for the next status change or heartbeat.
func (r *Reporter) fingerprint(p pulse.Pulse) string {
	return rolloutsFingerprint(p) + r.noticesFingerprint(p)
}

func rolloutsFingerprint(p pulse.Pulse) string {
	if p.Status == pulse.StatusGreen {
		return ""
	}
	n := max(p.RolloutsStuck, len(p.StuckRollouts))
	if n == 0 {
		return ""
	}
	names := make([]string, 0, len(p.StuckRollouts))
	for _, ro := range p.StuckRollouts {
		names = append(names, ro.Namespace+"/"+ro.Name)
	}
	return "rollouts=" + strconv.Itoa(n) + ":" + strings.Join(names, ",") + ";"
}

func (r *Reporter) noticesFingerprint(p pulse.Pulse) string {
	if len(r.cfg.Notices) == 0 {
		return ""
	}
	fs, ok, _ := cveFindings(p)
	if !ok {
		return ""
	}
	tags := make([]string, 0, len(fs))
	for _, f := range fs {
		tags = append(tags, fmt.Sprintf("%s/%s/%t", pushproto.NoticeTag(r.cfg.Keys.Detail, "cve", f.ID), f.Severity, f.Withdrawn))
	}
	sort.Strings(tags)
	return "cve=" + strings.Join(tags, ",") + ";"
}

// buildNotices asks all sources. A failing source leaves its kind out.
func (r *Reporter) buildNotices(p pulse.Pulse) map[string][]pushproto.Notice {
	out := map[string][]pushproto.Notice{}
	for _, src := range r.cfg.Notices {
		kind, list, ok, err := src(p, r.cfg.Keys, r.cfg.ClusterID)
		if err != nil || !ok {
			continue
		}
		out[kind] = list
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
