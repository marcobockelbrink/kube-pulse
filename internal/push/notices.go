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

// NoticeSource liefert die Hinweise einer Art für den Statusbericht. ok=false
// heißt: keine Aussage zu dieser Art, sie fehlt im Bericht (etwas anderes als
// eine leere Liste, die „nichts offen“ sagt).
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

// cveNotices builds the cve notices. Highest severity first, withdrawn ones
// after the open ones, then by ID; at most MaxNoticesPerKind. A finding that
// cannot be sealed is skipped (logged once per ID), never the whole kind.
func cveNotices(log *slog.Logger) NoticeSource {
	var mu sync.Mutex
	logged := map[string]bool{}
	return func(p pulse.Pulse, keys pushproto.Keys, clusterID string) (string, []pushproto.Notice, bool, error) {
		const kind = "cve"
		if p.CVE.State != pulse.CVEOK {
			return kind, nil, false, nil
		}
		fs := append([]cve.Finding(nil), p.CVE.Findings...)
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
			fs = fs[:pushproto.MaxNoticesPerKind]
		}
		list := make([]pushproto.Notice, 0, len(fs))
		for _, f := range fs {
			if pushproto.LevelRank(kind, string(f.Severity)) == 0 {
				continue // the relay would reject an unknown level
			}
			d, err := pushproto.SealCVE(keys.Detail, clusterID, pushproto.CVEDetails{
				ID: f.ID, Component: f.Component, Severity: string(f.Severity),
				Current: versionList(f.Current), Fixed: strings.Join(f.Fixed, ","),
			})
			if err != nil {
				mu.Lock()
				first := !logged[f.ID]
				logged[f.ID] = true
				mu.Unlock()
				if first && log != nil {
					log.Warn("cve notice skipped", slog.String("id", f.ID), slog.String("error_class", "seal"))
				}
				continue
			}
			list = append(list, pushproto.Notice{
				Tag: pushproto.NoticeTag(keys.Detail, kind, f.ID), Level: string(f.Severity), D: d, Withdrawn: f.Withdrawn,
			})
		}
		return kind, list, true, nil
	}
}

// buildNotices asks all sources. A failing source leaves its kind out. The
// fingerprint covers kinds, tags, levels and withdrawn flags (not the blobs,
// which change with every sealing), so it only changes with the findings.
func (r *Reporter) buildNotices(p pulse.Pulse) (map[string][]pushproto.Notice, string) {
	out := map[string][]pushproto.Notice{}
	for _, src := range r.cfg.Notices {
		kind, list, ok, err := src(p, r.cfg.Keys, r.cfg.ClusterID)
		if err != nil || !ok {
			continue
		}
		out[kind] = list
	}
	if len(out) == 0 {
		return nil, ""
	}
	kinds := make([]string, 0, len(out))
	for k := range out {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var b strings.Builder
	for _, k := range kinds {
		b.WriteString(k + "=")
		tags := make([]string, 0, len(out[k]))
		for _, n := range out[k] {
			tags = append(tags, fmt.Sprintf("%s/%s/%t", n.Tag, n.Level, n.Withdrawn))
		}
		sort.Strings(tags)
		b.WriteString(strings.Join(tags, ","))
		b.WriteString(";")
	}
	return out, b.String()
}
