package cvefeed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

const (
	// maxBody begrenzt die Antwort je Quelle und Abruf.
	maxBody = 16 << 20
	// maxPages begrenzt das Blättern bei OSV.
	maxPages = 10
	// osvPackage ist das einzige Paket, das als Kubernetes-Kern zählt.
	osvPackageName = "k8s.io/kubernetes"
	userAgent      = "kube-pulse-relay"
)

// DefaultOSVURL ist die Adresse der OSV-API.
const DefaultOSVURL = "https://api.osv.dev"

type osvSource struct {
	client *http.Client
	base   string
}

// NewOSV fragt OSV (POST {baseURL}/v1/query) nach k8s.io/kubernetes ab.
func NewOSV(client *http.Client, baseURL string) Source {
	return &osvSource{client: client, base: strings.TrimRight(baseURL, "/")}
}

type osvPackage struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem"`
}

type osvRange struct {
	Type   string              `json:"type"`
	Events []map[string]string `json:"events"`
}

type osvAffected struct {
	Package  osvPackage `json:"package"`
	Ranges   []osvRange `json:"ranges"`
	Versions []string   `json:"versions"`
}

type osvVuln struct {
	ID       string   `json:"id"`
	Aliases  []string `json:"aliases"`
	Summary  string   `json:"summary"`
	Details  string   `json:"details"`
	Severity []struct {
		Type  string `json:"type"`
		Score string `json:"score"`
	} `json:"severity"`
	DatabaseSpecific struct {
		Severity string `json:"severity"`
	} `json:"database_specific"`
	Affected   []osvAffected `json:"affected"`
	References []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"references"`
	Published string `json:"published"`
	Withdrawn string `json:"withdrawn"`
}

func (s *osvSource) Fetch(ctx context.Context) ([]cve.Entry, error) {
	var all []osvVuln
	token := ""
	for page := 0; ; page++ {
		if page == maxPages {
			return nil, errors.New("osv: too many pages")
		}
		q := map[string]any{"package": osvPackage{Name: osvPackageName, Ecosystem: "Go"}}
		if token != "" {
			q["page_token"] = token
		}
		body, _ := json.Marshal(q)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/v1/query", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("osv: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		var resp struct {
			Vulns         []osvVuln `json:"vulns"`
			NextPageToken string    `json:"next_page_token"`
		}
		if err := doJSON(s.client, req, &resp); err != nil {
			return nil, fmt.Errorf("osv: %w", err)
		}
		all = append(all, resp.Vulns...)
		if resp.NextPageToken == "" {
			break
		}
		token = resp.NextPageToken
	}
	return convertOSV(all), nil
}

// doJSON führt req aus und dekodiert eine 200-Antwort von höchstens maxBody
// Bytes nach v.
func doJSON(client *http.Client, req *http.Request, v any) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(b) > maxBody {
		return fmt.Errorf("answer larger than %d bytes", maxBody)
	}
	return json.Unmarshal(b, v)
}

var cveIDRE = regexp.MustCompile(`^CVE-\d{4}-\d{4,}$`)

// cveID ist die CVE-Nummer eines Eintrags (eigene ID oder Alias), sonst "".
func cveID(v osvVuln) string {
	if cveIDRE.MatchString(v.ID) {
		return v.ID
	}
	for _, a := range v.Aliases {
		if cveIDRE.MatchString(a) {
			return a
		}
	}
	return ""
}

// convertOSV verschmilzt GHSA- und GO-Zwillinge über die CVE-Nummer und
// behält nur Einträge zu k8s.io/kubernetes mit erkennbarer Kern-Komponente.
// Einträge ohne CVE-Nummer fallen weg (Feed und Agent arbeiten mit CVEs).
func convertOSV(vulns []osvVuln) []cve.Entry {
	groups := map[string][]osvVuln{}
	for _, v := range vulns {
		id := cveID(v)
		if id == "" || !touchesCore(v) {
			continue
		}
		groups[id] = append(groups[id], v)
	}
	out := make([]cve.Entry, 0, len(groups))
	for id, twins := range groups {
		// GHSA zuerst: dort stehen Schweregrad und die genaueren Bereiche
		// (der GO-Zwilling hat z. B. nur „introduced 0“, wo GHSA
		// „last_affected“ nennt).
		sort.SliceStable(twins, func(i, j int) bool {
			gi, gj := strings.HasPrefix(twins[i].ID, "GHSA-"), strings.HasPrefix(twins[j].ID, "GHSA-")
			if gi != gj {
				return gi
			}
			return twins[i].ID < twins[j].ID
		})
		e := cve.Entry{ID: id, Ranges: []cve.Range{}, Withdrawn: true}
		for _, v := range twins {
			if e.Component == "" {
				e.Component = component(v.Summary + "\n" + v.Details)
			}
			if e.Severity == "" {
				e.Severity = osvSeverity(v)
			}
			if len(e.Ranges) == 0 {
				e.Ranges = osvRanges(v)
			}
			if e.URL == "" {
				e.URL = issueURL(v)
			}
			if p, err := time.Parse(time.RFC3339, v.Published); err == nil && (e.Published.IsZero() || p.Before(e.Published)) {
				e.Published = p.UTC()
			}
			// Zurückgezogen erst, wenn alle Zwillinge es sind.
			e.Withdrawn = e.Withdrawn && v.Withdrawn != ""
		}
		if e.Component == "" {
			continue // nicht Kern (oder nicht zuzuordnen): nicht melden
		}
		if e.Severity == "" {
			e.Severity = cve.Medium
		}
		if e.URL == "" {
			e.URL = "https://www.cve.org/CVERecord?id=" + id
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func touchesCore(v osvVuln) bool {
	for _, a := range v.Affected {
		if a.Package.Name == osvPackageName {
			return true
		}
	}
	return false
}

// osvSeverity: CVSS-v3-Vektor, sonst die GHSA-Grobstufe, sonst "".
func osvSeverity(v osvVuln) cve.Severity {
	for _, s := range v.Severity {
		if s.Type == "CVSS_V3" {
			if score, ok := cve.FromVector(s.Score); ok {
				return cve.FromCVSS(score)
			}
		}
	}
	switch strings.ToUpper(v.DatabaseSpecific.Severity) {
	case "LOW":
		return cve.Low
	case "MODERATE", "MEDIUM":
		return cve.Medium
	case "HIGH":
		return cve.High
	case "CRITICAL":
		return cve.Critical
	}
	return ""
}

// osvRanges liest die SEMVER-Ereignisse der k8s.io/kubernetes-Blöcke; jede
// einzeln genannte Version wird ein Bereich nur aus ihr.
func osvRanges(v osvVuln) []cve.Range {
	out := []cve.Range{}
	add := func(r cve.Range) {
		for _, have := range out {
			if have == r {
				return
			}
		}
		out = append(out, r)
	}
	for _, a := range v.Affected {
		if a.Package.Name != osvPackageName {
			continue
		}
		for _, rg := range a.Ranges {
			if rg.Type != "SEMVER" {
				continue
			}
			var cur *cve.Range
			for _, ev := range rg.Events {
				switch {
				case ev["introduced"] != "":
					if cur != nil {
						add(*cur)
					}
					cur = &cve.Range{Introduced: ev["introduced"]}
				case ev["fixed"] != "" && cur != nil:
					cur.Fixed = ev["fixed"]
					add(*cur)
					cur = nil
				case ev["last_affected"] != "" && cur != nil:
					cur.LastAffected = ev["last_affected"]
					add(*cur)
					cur = nil
				}
			}
			if cur != nil {
				add(*cur)
			}
		}
		for _, ver := range a.Versions {
			add(cve.Range{Introduced: ver, LastAffected: ver})
		}
	}
	return out
}

// issueURL nimmt das Kubernetes-Issue aus den Verweisen, sonst "".
func issueURL(v osvVuln) string {
	for _, r := range v.References {
		if strings.HasPrefix(r.URL, "https://github.com/kubernetes/kubernetes/issues/") {
			return r.URL
		}
	}
	return ""
}

var (
	apiServerRE = regexp.MustCompile(`(?i)\b(kube-apiserver|apiserver|api server)\b`)
	kubeletRE   = regexp.MustCompile(`(?i)\bkubelet\b`)
	kubeProxyRE = regexp.MustCompile(`(?i)\bkube-proxy\b`)
)

// component ordnet Freitext per Stichwort einer Kern-Komponente zu; mehrere
// Treffer ergeben "kubernetes" (prüft alle), keiner "".
func component(text string) string {
	var found []string
	if apiServerRE.MatchString(text) {
		found = append(found, cve.ComponentAPIServer)
	}
	if kubeletRE.MatchString(text) {
		found = append(found, cve.ComponentKubelet)
	}
	if kubeProxyRE.MatchString(text) {
		found = append(found, cve.ComponentKubeProxy)
	}
	switch len(found) {
	case 0:
		return ""
	case 1:
		return found[0]
	}
	return cve.ComponentKubernetes
}
