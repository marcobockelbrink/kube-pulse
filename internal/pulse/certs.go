package pulse

import (
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/certs"
)

// KubeletState says how far the kubelet certificates are covered. The values
// equal the proto enum.
type KubeletState int

const (
	// KubeletStateOff: the check of the kubelets is switched off.
	KubeletStateOff KubeletState = 1
	// KubeletStateNoAccess: the network policy keeps the agent from the nodes.
	KubeletStateNoAccess KubeletState = 2
	// KubeletStatePartial: some kubelets were not reachable.
	KubeletStatePartial KubeletState = 3
	// KubeletStateOK: all kubelets were read.
	KubeletStateOK KubeletState = 4
)

// CertCheck is the state of the core certificates. The zero value means the
// check has never run.
type CertCheck struct {
	// CheckedTime is the time of the last full check (zero = never).
	CheckedTime time.Time
	// Certs holds at most MaxCerts entries, the soonest to expire first;
	// Total is the number before the cut.
	Certs []certs.Cert
	Total int
	// Withdrawn lists fingerprints that vanished with their source; Memory
	// keeps them for 24 h.
	Withdrawn           []string
	KubeletState        KubeletState
	KubeletsUnreachable int
	// Complete is false until the first full check has finished.
	Complete bool
}

// MaxCerts caps CertCheck.Certs.
const MaxCerts = 50
