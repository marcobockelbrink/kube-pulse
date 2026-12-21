// Package cve holds the CVE list wire format (served by the relay) and the
// matching of Kubernetes core versions against it. It is a leaf package.
package cve

import "time"

// Severity is the coarse rating of a CVE.
type Severity string

const (
	Low      Severity = "low"
	Medium   Severity = "medium"
	High     Severity = "high"
	Critical Severity = "critical"
)

// Rank orders severities: 0 unknown, 1 low .. 4 critical.
func (s Severity) Rank() int {
	switch s {
	case Low:
		return 1
	case Medium:
		return 2
	case High:
		return 3
	case Critical:
		return 4
	}
	return 0
}

// FromCVSS maps a CVSS base score to a severity.
func FromCVSS(score float64) Severity {
	switch {
	case score >= 9.0:
		return Critical
	case score >= 7.0:
		return High
	case score >= 4.0:
		return Medium
	}
	return Low
}

// Range is an affected version range. A version is affected if it is
// >= Introduced ("" or "0" = from the start) and, when Fixed is set, < Fixed,
// else when LastAffected is set, <= LastAffected; if both are empty the range
// is unbounded.
type Range struct {
	Introduced   string `json:"introduced"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
}

// Component values of Entry.Component.
const (
	ComponentAPIServer  = "kube-apiserver"
	ComponentKubelet    = "kubelet"
	ComponentKubeProxy  = "kube-proxy"
	ComponentKubernetes = "kubernetes"
)

// Entry is one CVE in the list.
type Entry struct {
	ID        string    `json:"id"`
	Component string    `json:"component"`
	Severity  Severity  `json:"severity"`
	Ranges    []Range   `json:"ranges"`
	URL       string    `json:"url,omitempty"`
	Published time.Time `json:"published"`
	Withdrawn bool      `json:"withdrawn,omitempty"`
}

// List is the wire format of the relay route.
type List struct {
	Generated time.Time `json:"generated"`
	Entries   []Entry   `json:"entries"`
}

// Versions are the raw version strings seen in a cluster.
type Versions struct {
	APIServer string
	Kubelets  map[string]int // raw version -> number of nodes
}

// VersionCount is an affected version and the number of nodes running it
// (0 for the API server).
type VersionCount struct {
	Version string
	Nodes   int
}

// Finding is a CVE that affects the cluster.
type Finding struct {
	ID, Component string
	Severity      Severity
	Current       []VersionCount
	Fixed         []string
	URL           string
	Managed       bool
	Withdrawn     bool
}
