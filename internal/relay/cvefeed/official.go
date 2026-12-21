package cvefeed

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

// DefaultFeedURL ist der offizielle CVE-Feed von Kubernetes (JSON Feed).
const DefaultFeedURL = "https://kubernetes.io/docs/reference/issues-security/official-cve-feed/index.json"

type officialFeed struct {
	client *http.Client
	url    string
}

// NewOfficialFeed liest den offiziellen Kubernetes-CVE-Feed. Schweregrad,
// Komponente und Versionen stehen dort nur im Markdown-Text und werden
// herausgelesen; nicht lesbare Bereiche ergeben einen Eintrag ohne Bereiche
// (trifft nie).
func NewOfficialFeed(client *http.Client, url string) Source {
	return &officialFeed{client: client, url: url}
}

type feedItem struct {
	ID            string `json:"id"`
	Summary       string `json:"summary"`
	ContentText   string `json:"content_text"`
	URL           string `json:"url"`
	DatePublished string `json:"date_published"`
}

func (s *officialFeed) Fetch(ctx context.Context) ([]cve.Entry, error) {
	cs, err := s.candidates(ctx)
	if err != nil {
		return nil, err
	}
	return coreOnly(cs), nil
}

func (s *officialFeed) candidates(ctx context.Context) ([]candidate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, fmt.Errorf("cve feed: %w", err)
	}
	var doc struct {
		Items []feedItem `json:"items"`
	}
	budget := maxBody
	if err := doJSON(s.client, req, &doc, &budget); err != nil {
		return nil, fmt.Errorf("cve feed: %w", err)
	}
	out := []candidate{}
	for _, it := range doc.Items {
		if c, ok := parseFeedCandidate(it); ok {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].e.ID < out[j].e.ID })
	return out, nil
}

var (
	cvssRE = regexp.MustCompile(`CVSS:3\.\d/[A-Z:/]+`)
	// verRE: eine dreiteilige Version, wahlweise mit v und Vorabkennung.
	verPart = `v?(\d+\.\d+\.\d+(?:-(?:alpha|beta|rc)\.\d+)?)`
	// Zeile ohne Aufzählungszeichen: optional Komponente, dann der Rest.
	lineRE = regexp.MustCompile(`^(?:[-*•]\s*)?(?:(kube-[a-z-]+|kubelet|kubectl|kubeadm)\b\s*:?\s*)?(.*)$`)
	// Betroffen: "<= V", "= V", "V", "V - V", "V V", "V to V".
	affectedRE = regexp.MustCompile(`^(<=|=)?\s*` + verPart + `(?:\s*(?:-|–|to)?\s*` + verPart + `)?$`)
	// Behoben: ">= V" oder "V …" (z. B. "v1.32.2 - fixed by #130010").
	fixedRE = regexp.MustCompile(`^(?:>=\s*)?` + verPart + `(?:\s.*)?$`)
)

var coreComponents = map[string]bool{
	cve.ComponentAPIServer: true, cve.ComponentKubelet: true, cve.ComponentKubeProxy: true,
}

// versionLine ist eine gelesene Versionszeile.
type versionLine struct {
	upTo     bool   // "<= b": alles bis b
	from, to string // Bereich from..to (beide gesetzt) oder behoben ab from
}

// parseFeedItem wandelt einen Feed-Eintrag; ok ist false, wenn es keine
// CVE-Nummer hat oder keine Kern-Komponente betrifft.
func parseFeedItem(it feedItem) (cve.Entry, bool) {
	c, ok := parseFeedCandidate(it)
	return c.e, ok
}

func parseFeedCandidate(it feedItem) (candidate, bool) {
	if !cveIDRE.MatchString(it.ID) {
		return candidate{}, false
	}
	var affected, fixed []versionLine
	comps := map[string]bool{}
	otherComps := false
	section := ""
	for _, raw := range strings.Split(it.ContentText, "\n") {
		line := strings.TrimSpace(raw)
		head := strings.ToLower(strings.Trim(line, "#*: "))
		switch {
		case head == "affected versions":
			section = "affected"
			continue
		case head == "fixed versions":
			section = "fixed"
			continue
		case strings.HasPrefix(line, "#"):
			section = ""
			continue
		case section == "" || line == "":
			continue
		}
		m := lineRE.FindStringSubmatch(line)
		comp, rest := m[1], strings.TrimSpace(m[2])
		var vl versionLine
		switch section {
		case "affected":
			a := affectedRE.FindStringSubmatch(rest)
			if a == nil {
				continue
			}
			switch {
			case a[1] == "<=":
				vl = versionLine{upTo: true, from: a[2], to: a[2]}
			case a[3] != "":
				vl = versionLine{from: a[2], to: a[3]}
			default:
				vl = versionLine{from: a[2], to: a[2]}
			}
		case "fixed":
			f := fixedRE.FindStringSubmatch(rest)
			if f == nil {
				continue
			}
			vl = versionLine{from: f[1]}
		}
		if comp != "" && !coreComponents[comp] {
			otherComps = true
			continue
		}
		if comp != "" {
			comps[comp] = true
		}
		if section == "affected" {
			affected = append(affected, vl)
		} else {
			fixed = append(fixed, vl)
		}
	}

	e := cve.Entry{ID: it.ID, URL: it.URL, Severity: cve.Medium}
	level := levelLines
	switch {
	case len(comps) == 1:
		for c := range comps {
			e.Component = c
		}
	case len(comps) > 1:
		e.Component = cve.ComponentKubernetes
	case otherComps:
		return candidate{}, false // nennt nur andere Komponenten
	default:
		level = levelKeyword
		e.Component = component(it.Summary + "\n" + it.ContentText)
		if e.Component == "" {
			return candidate{}, false
		}
	}
	sevKnown := false
	if v := cvssRE.FindString(it.ContentText); v != "" {
		if score, ok := cve.FromVector(strings.TrimRight(v, "/")); ok {
			e.Severity, sevKnown = cve.FromCVSS(score), true
		}
	}
	if p, err := time.Parse(time.RFC3339, it.DatePublished); err == nil {
		e.Published = p.UTC()
	}
	e.Ranges = feedRanges(affected, fixed)
	return candidate{e: e, level: level, sevKnown: sevKnown}, true
}

// feedRanges baut je Minor-Linie einen Bereich. Bevorzugt aus „Affected
// Versions“ (bis einschließlich), sonst aus „Fixed Versions“ (behoben ab).
// Die Zeile mit der niedrigsten Minor-Linie beginnt bei „0“, wenn sie nach
// unten offen ist („<= v1.29.12“ oder nur eine behobene Version): ältere,
// nicht mehr gepflegte Linien sind dann mit betroffen.
func feedRanges(affected, fixed []versionLine) []cve.Range {
	out := []cve.Range{}
	add := func(r cve.Range) {
		for _, have := range out {
			if have == r {
				return
			}
		}
		out = append(out, r)
	}
	if len(affected) > 0 {
		low := lowest(affected)
		for i, l := range affected {
			r := cve.Range{Introduced: l.from, LastAffected: l.to}
			if l.upTo {
				r.Introduced = minorStart(l.to)
				if i == low {
					r.Introduced = "0"
				}
			}
			add(r)
		}
		return out
	}
	low := lowest(fixed)
	for i, l := range fixed {
		r := cve.Range{Introduced: minorStart(l.from), Fixed: l.from}
		if i == low {
			r.Introduced = "0"
		}
		add(r)
	}
	return out
}

// lowest ist der Index der Zeile mit der niedrigsten Minor-Linie (-1 bei
// keiner Zeile).
func lowest(ls []versionLine) int {
	low := -1
	for i, l := range ls {
		if low < 0 || minorLess(l.from, ls[low].from) {
			low = i
		}
	}
	return low
}

func majorMinor(v string) (int, int) {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return 0, 0
	}
	ma, _ := strconv.Atoi(parts[0])
	mi, _ := strconv.Atoi(parts[1])
	return ma, mi
}

func minorLess(a, b string) bool {
	am, an := majorMinor(a)
	bm, bn := majorMinor(b)
	return am < bm || (am == bm && an < bn)
}

// minorStart: "1.35.11" -> "1.35.0".
func minorStart(v string) string {
	ma, mi := majorMinor(v)
	return fmt.Sprintf("%d.%d.0", ma, mi)
}
