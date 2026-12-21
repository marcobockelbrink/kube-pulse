package push

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kubemobadmin/kube-pulse/internal/certs"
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

// sealCert is a variable so tests can force a seal error.
var sealCert = pushproto.SealCert

// certItem is one certificate notice before sealing. withdrawn and renewed
// items have no certificate and no level.
type certItem struct {
	fp        string
	level     certs.Level
	cert      certs.Cert
	withdrawn bool
	renewed   bool
}

// certItems returns the cert notices: open ones (level d30 or worse, judged at
// now, not at check time) highest level first, then by expiry, then by
// fingerprint; then renewed ones, then withdrawn ones, each sorted. At most
// MaxNoticesPerKind, cut plainly from the end.
//
// The cut needs no whole-group logic: for cert the relay resolves a notice
// only on an explicit renewed entry (Ruling H), so a notice that is cut, like
// any other tag that is missing, stays silent. Open ones come first so the
// most urgent are kept. ok=false only when the check is not complete.
func certItems(p pulse.Pulse, now time.Time) ([]certItem, bool) {
	if !p.Certs.Complete {
		return nil, false
	}
	var items []certItem
	open := map[string]bool{}
	for _, c := range p.Certs.Certs {
		if lv := certs.LevelAt(c.NotAfter, now); lv != certs.LevelOK {
			items = append(items, certItem{fp: c.Fingerprint, level: lv, cert: c})
			open[c.Fingerprint] = true
		}
	}
	rank := func(lv certs.Level) int { return pushproto.LevelRank("cert", string(lv)) }
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if rank(a.level) != rank(b.level) {
			return rank(a.level) > rank(b.level)
		}
		if !a.cert.NotAfter.Equal(b.cert.NotAfter) {
			return a.cert.NotAfter.Before(b.cert.NotAfter)
		}
		return a.fp < b.fp
	})
	// A fingerprint counts once: open before renewed before withdrawn.
	seen := map[string]bool{}
	for fp := range open {
		seen[fp] = true
	}
	group := func(fps []string, mk func(fp string) certItem) {
		var list []string
		for _, fp := range fps {
			if !seen[fp] {
				seen[fp] = true
				list = append(list, fp)
			}
		}
		sort.Strings(list)
		for _, fp := range list {
			items = append(items, mk(fp))
		}
	}
	group(p.Certs.Renewed, func(fp string) certItem { return certItem{fp: fp, renewed: true} })
	group(p.Certs.Withdrawn, func(fp string) certItem { return certItem{fp: fp, withdrawn: true} })
	if len(items) > pushproto.MaxNoticesPerKind {
		items = items[:pushproto.MaxNoticesPerKind]
	}
	return items, true
}

// certNotices builds the cert notices. now is the reporter clock, so a level
// change through time alone changes the fingerprint. A seal error leaves the
// kind out (no statement), logged once per fingerprint, class only.
func certNotices(log *slog.Logger, now func() time.Time) NoticeSource {
	const kind = "cert"
	var mu sync.Mutex
	logged := map[string]bool{}
	note := func(fp string) {
		mu.Lock()
		first := !logged[fp]
		logged[fp] = true
		mu.Unlock()
		if first && log != nil {
			log.Warn("cert notices left out of the report", slog.String("error_class", "seal"))
		}
	}
	build := func(p pulse.Pulse, keys pushproto.Keys, clusterID string) ([]pushproto.Notice, bool, error) {
		items, ok := certItems(p, now())
		if !ok {
			return nil, false, nil
		}
		list := make([]pushproto.Notice, 0, len(items))
		for _, it := range items {
			n := pushproto.Notice{Tag: pushproto.NoticeTag(keys.Detail, kind, it.fp), Withdrawn: it.withdrawn, Renewed: it.renewed}
			if !it.withdrawn && !it.renewed {
				n.Level = string(it.level)
				d := pushproto.CertDetails{CN: it.cert.Subject, NotAfter: it.cert.NotAfter.UTC().Format("2006-01-02")}
				if len(it.cert.Sources) > 0 {
					d.Kind, d.Name = it.cert.Sources[0].Kind, it.cert.Sources[0].Name
				}
				blob, err := sealCert(keys.Detail, clusterID, d)
				if err != nil {
					note(it.fp)
					return nil, false, nil
				}
				n.D = blob
			}
			list = append(list, n)
		}
		return list, true, nil
	}
	fingerprint := func(p pulse.Pulse, keys pushproto.Keys) (string, bool) {
		items, ok := certItems(p, now())
		if !ok {
			return "", false
		}
		tags := make([]string, 0, len(items))
		for _, it := range items {
			tags = append(tags, fmt.Sprintf("%s/%s/%t/%t", pushproto.NoticeTag(keys.Detail, kind, it.fp), it.level, it.withdrawn, it.renewed))
		}
		sort.Strings(tags)
		return strings.Join(tags, ","), true
	}
	return NoticeSource{Kind: kind, Build: build, Fingerprint: fingerprint}
}

// sealNode is a variable so tests can force a seal error.
var sealNode = pushproto.SealNode

// maxNodeName bounds the node name in a notice (runes); SealNode cuts more if
// the blob does not fit.
const maxNodeName = 63

// nodeTagKey is the tag key of a lost node: name and creation time, so a node
// of the same name that is replaced counts as a new one.
func nodeTagKey(n pulse.LostNode) string {
	return n.Name + ":" + n.Created.UTC().Format(time.RFC3339)
}

// sanitizeNodeName drops invalid UTF-8 and control characters and cuts the
// name to maxNodeName runes (foreign text, as for cert subjects).
func sanitizeNodeName(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxNodeName {
		s = string(r[:maxNodeName])
	}
	return s
}

// nodeItem is one node notice before sealing.
type nodeItem struct {
	node      pulse.LostNode
	withdrawn bool
}

// nodeItems returns the node notices: open nodes (newest first), then
// withdrawn ones (newest first), at most MaxNoticesPerKind, cut plainly from
// the end. The kind is explicitResolve at the relay, so a cut or vanished tag
// stays silent there. ok=false while the tracker has no base.
func nodeItems(p pulse.Pulse) ([]nodeItem, bool) {
	if !p.NodesSynced {
		return nil, false
	}
	newestFirst := func(l []pulse.LostNode) []pulse.LostNode {
		l = append([]pulse.LostNode(nil), l...)
		sort.SliceStable(l, func(i, j int) bool {
			if !l[i].At.Equal(l[j].At) {
				return l[i].At.After(l[j].At)
			}
			return l[i].Name < l[j].Name
		})
		return l
	}
	var items []nodeItem
	seen := map[string]bool{}
	for _, n := range newestFirst(p.LostNodes) {
		seen[nodeTagKey(n)] = true
		items = append(items, nodeItem{node: n})
	}
	for _, n := range newestFirst(p.LostWithdrawn) {
		if !seen[nodeTagKey(n)] {
			items = append(items, nodeItem{node: n, withdrawn: true})
		}
	}
	if len(items) > pushproto.MaxNoticesPerKind {
		items = items[:pushproto.MaxNoticesPerKind]
	}
	return items, true
}

// nodeNotices builds the node notices (kind "node", level "lost"). A seal
// error leaves the kind out (no statement), logged once per node, class only.
func nodeNotices(log *slog.Logger) NoticeSource {
	const kind = "node"
	var mu sync.Mutex
	logged := map[string]bool{}
	note := func(key string) {
		mu.Lock()
		first := !logged[key]
		logged[key] = true
		mu.Unlock()
		if first && log != nil {
			log.Warn("node notices left out of the report", slog.String("error_class", "seal"))
		}
	}
	build := func(p pulse.Pulse, keys pushproto.Keys, clusterID string) ([]pushproto.Notice, bool, error) {
		items, ok := nodeItems(p)
		if !ok {
			return nil, false, nil
		}
		list := make([]pushproto.Notice, 0, len(items))
		for _, it := range items {
			n := pushproto.Notice{Tag: pushproto.NoticeTag(keys.Detail, kind, nodeTagKey(it.node)), Withdrawn: it.withdrawn}
			if !it.withdrawn {
				n.Level = "lost"
				d := pushproto.NodeDetails{
					Name: sanitizeNodeName(it.node.Name), At: it.node.At.UTC().Format(time.RFC3339),
					State: "notready", Unplanned: true,
				}
				if it.node.WasReady {
					d.State = "ready"
				} else {
					d.Minutes = int(it.node.NotReadyFor / time.Minute)
				}
				blob, err := sealNode(keys.Detail, clusterID, d)
				if err != nil {
					note(nodeTagKey(it.node))
					return nil, false, nil
				}
				n.D = blob
			}
			list = append(list, n)
		}
		return list, true, nil
	}
	fingerprint := func(p pulse.Pulse, keys pushproto.Keys) (string, bool) {
		items, ok := nodeItems(p)
		if !ok {
			return "", false
		}
		tags := make([]string, 0, len(items))
		for _, it := range items {
			tags = append(tags, fmt.Sprintf("%s/%t", pushproto.NoticeTag(keys.Detail, kind, nodeTagKey(it.node)), it.withdrawn))
		}
		sort.Strings(tags)
		return strings.Join(tags, ","), true
	}
	return NoticeSource{Kind: kind, Build: build, Fingerprint: fingerprint}
}
