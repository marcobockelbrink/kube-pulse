// Package k8srelease holds the wire format of the Kubernetes release list
// (served by the relay) and the lookup of a cluster's version in it.
package k8srelease

import (
	"strconv"
	"strings"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

// Release is one minor version of Kubernetes.
type Release struct {
	Release string `json:"release"` // e.g. "1.35"
	Latest  string `json:"latest"`  // newest published patch, e.g. "1.35.12"
	EOL     string `json:"eol"`     // last day with support, YYYY-MM-DD
}

// List is the wire format of the relay route.
type List struct {
	Generated time.Time `json:"generated"`
	Releases  []Release `json:"releases"`
}

// Info is what the list says about one version.
type Info struct {
	// NewerPatch is the newest patch if it is newer than the version. It is
	// empty for vendor builds (gke, eks, k3s), which have patches of their own.
	NewerPatch string
	// EOL is the day support by the Kubernetes project ends (UTC midnight).
	EOL time.Time
	// Managed is true for vendor builds; their provider may support them for
	// longer or shorter than the project.
	Managed bool
}

// Lookup finds the raw version (e.g. "v1.35.6") in l; ok is false if the
// version cannot be read or its minor version is not listed.
func (l List) Lookup(raw string) (info Info, ok bool) {
	core, managed, ok := cve.CoreVersion(raw)
	if !ok {
		return Info{}, false
	}
	minor, patch := split(core)
	for _, r := range l.Releases {
		if r.Release != minor {
			continue
		}
		eol, err := time.Parse(time.DateOnly, r.EOL)
		if err != nil {
			return Info{}, false
		}
		info = Info{EOL: eol, Managed: managed}
		// A pre-release (1.35.0-rc.1) is older than the patch it leads to.
		if !managed && strings.Contains(raw, "-") {
			patch--
		}
		if m, latest := split(r.Latest); !managed && m == minor && latest > patch {
			info.NewerPatch = r.Latest
		}
		return info, true
	}
	return Info{}, false
}

// Minor returns the minor version of a raw version ("v1.35.4" → "1.35").
func Minor(raw string) (string, bool) {
	core, _, ok := cve.CoreVersion(raw)
	if !ok {
		return "", false
	}
	minor, _ := split(core)
	return minor, true
}

// split cuts "1.35.12" into "1.35" and 12; patch is -1 if it is no number.
func split(v string) (minor string, patch int) {
	i := strings.LastIndexByte(v, '.')
	if i < 0 {
		return v, -1
	}
	n, err := strconv.Atoi(v[i+1:])
	if err != nil {
		return v[:i], -1
	}
	return v[:i], n
}
