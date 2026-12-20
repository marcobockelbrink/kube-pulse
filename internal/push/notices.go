package push

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

// sealCVE is a variable so tests can force a seal error.
var sealCVE = pushproto.SealCVE

// NoticeSource is one notice kind of the status report. Build returns the
// notices of the kind; ok=false means no statement about this kind, so it is
// left out of the report (something else than an empty list, which says
// "nothing open"). Fingerprint covers what makes a new report necessary (tags,
// levels, withdrawn flags, not the sealed blobs); ok=false leaves the kind out
// of the fingerprint. It does no sealing, so Run can call it on every wake.
type NoticeSource struct {
	Kind        string
	Build       func(p pulse.Pulse, keys pushproto.Keys, clusterID string) (list []pushproto.Notice, ok bool, err error)
	Fingerprint func(p pulse.Pulse, keys pushproto.Keys) (fp string, ok bool)
}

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
	const kind = "cve"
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
	build := func(p pulse.Pulse, keys pushproto.Keys, clusterID string) ([]pushproto.Notice, bool, error) {
		fs, ok, bad := cveFindings(p)
		for _, id := range bad {
			note(id, "level")
		}
		if !ok {
			return nil, false, nil
		}
		list := make([]pushproto.Notice, 0, len(fs))
		for _, f := range fs {
			d, err := sealCVE(keys.Detail, clusterID, pushproto.CVEDetails{
				ID: f.ID, Component: f.Component, Severity: string(f.Severity),
				Current: versionList(f.Current), Fixed: strings.Join(f.Fixed, ","),
			})
			if err != nil {
				note(f.ID, "seal")
				return nil, false, nil
			}
			list = append(list, pushproto.Notice{
				Tag: pushproto.NoticeTag(keys.Detail, kind, f.ID), Level: string(f.Severity), D: d, Withdrawn: f.Withdrawn,
			})
		}
		return list, true, nil
	}
	return NoticeSource{Kind: kind, Build: build, Fingerprint: cveFingerprint}
}

// cveFingerprint covers tags, levels and withdrawn flags of the findings.
func cveFingerprint(p pulse.Pulse, keys pushproto.Keys) (string, bool) {
	fs, ok, _ := cveFindings(p)
	if !ok {
		return "", false
	}
	tags := make([]string, 0, len(fs))
	for _, f := range fs {
		tags = append(tags, fmt.Sprintf("%s/%s/%t", pushproto.NoticeTag(keys.Detail, "cve", f.ID), f.Severity, f.Withdrawn))
	}
	sort.Strings(tags)
	return strings.Join(tags, ","), true
}

// fingerprint covers all sources: per source with a statement
// "<kind>=<fp>;", sorted by kind. Blobs are not part of it (they change with
// every sealing), so it only changes with the findings.
//
// Details (e.g. stuck rollouts) are left out on purpose: the relay never
// notifies yellow→yellow, so extra reports would only spend its rate limit.
// New details go out with the next status change or heartbeat.
func (r *Reporter) fingerprint(p pulse.Pulse) string {
	srcs := append([]NoticeSource(nil), r.cfg.Notices...)
	sort.SliceStable(srcs, func(i, j int) bool { return srcs[i].Kind < srcs[j].Kind })
	var b strings.Builder
	for _, src := range srcs {
		if src.Fingerprint == nil {
			continue
		}
		if fp, ok := src.Fingerprint(p, r.cfg.Keys); ok {
			b.WriteString(src.Kind + "=" + fp + ";")
		}
	}
	return b.String()
}

// buildNotices asks all sources. A failing source leaves its kind out.
func (r *Reporter) buildNotices(p pulse.Pulse) map[string][]pushproto.Notice {
	out := map[string][]pushproto.Notice{}
	for _, src := range r.cfg.Notices {
		list, ok, err := src.Build(p, r.cfg.Keys, r.cfg.ClusterID)
		if err != nil || !ok {
			continue
		}
		out[src.Kind] = list
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
