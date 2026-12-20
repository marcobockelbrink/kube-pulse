package agent

import (
	"context"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/kubemobadmin/kube-pulse/internal/certs"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

const (
	certCheckEvery = 6 * time.Hour
	certJitter     = 0.1 // +-10 % of certCheckEvery
	certRetryAfter = 5 * time.Minute
	certDialLimit  = 5 * time.Second
)

// certReader reads the core certificates; *certs.Reader is the real one.
type certReader interface {
	Read(ctx context.Context, nodes []corev1.Node, onlyNodes map[string]bool) ([]certs.Reading, map[certs.Source]bool, int)
}

// certTracker checks the core certificates on its own goroutine and keeps the
// latest result for the pulse. The pulse path only calls NoteNodes and
// Latest; both return at once and never wait for a read.
type certTracker struct {
	cs     kubernetes.Interface
	reader certReader
	mode   certs.KubeletMode
	mem    *certs.Memory
	log    *slog.Logger

	now   func() time.Time
	rnd   func() float64                         // [0,1), for the jitter
	after func(d time.Duration) <-chan time.Time // the timer of the next full check

	wake chan struct{} // new nodes are waiting in pending

	mu      sync.Mutex
	check   pulse.CertCheck
	started bool            // the first full check has set seen
	seen    map[string]bool // nodes a read has covered
	pending map[string]bool // nodes noted by NoteNodes, not read yet

	// Only touched by the Run goroutine.
	failed    bool // the last attempt could not list the nodes
	failedLog bool
}

func newCertTracker(cs kubernetes.Interface, r certReader, mode certs.KubeletMode, log *slog.Logger) *certTracker {
	return &certTracker{
		cs: cs, reader: r, mode: mode, mem: certs.NewMemory(), log: log,
		now: time.Now, rnd: rand.Float64, after: time.After,
		wake: make(chan struct{}, 1), seen: map[string]bool{}, pending: map[string]bool{},
	}
}

// certReaderFor builds the real reader from the connection of the agent: the
// cluster CA, the name the API server certificate is checked against and its
// port come from the same configuration as the clients.
func certReaderFor(cfg *rest.Config, cs kubernetes.Interface, known func(kind string) []certs.Source, mode certs.KubeletMode, log *slog.Logger) (*certs.Reader, error) {
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	caData := cfg.CAData
	if len(caData) == 0 && cfg.CAFile != "" {
		if caData, err = os.ReadFile(cfg.CAFile); err != nil {
			log.Warn("cluster CA file not readable", slog.Any("error", err))
			caData = nil
		}
	}
	serverName, port := cfg.TLSClientConfig.ServerName, "443"
	host := cfg.Host
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		host = u.Host
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	if serverName == "" {
		serverName = host
	}
	return &certs.Reader{
		CS: cs, Dynamic: dyn, CAData: caData, ServerName: serverName, APIPort: port,
		Dial: certs.TLSDial(certDialLimit), Kubelets: mode, Log: log, Known: known,
	}, nil
}

// interval is the time to the next full check: 6 h, spread by +-10 %.
func (t *certTracker) interval() time.Duration {
	f := 1 + certJitter*(2*t.rnd()-1)
	return time.Duration(math.Round(float64(certCheckEvery) * f))
}

// Run checks at start and then every interval; new nodes get a partial read at
// once. It returns when ctx ends.
func (t *certTracker) Run(ctx context.Context) {
	t.fullCheck(ctx)
	for ctx.Err() == nil {
		d := t.interval()
		if t.failed {
			d = certRetryAfter
		}
		timer := t.after(d)
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer:
				t.fullCheck(ctx)
				break wait
			case <-t.wake:
				t.partialCheck(ctx)
			}
		}
	}
}

// NoteNodes tells the tracker the nodes of the current pulse. Nodes it has not
// read yet are read on its own goroutine. Before the first full check it does
// nothing: that check reads every node anyway.
func (t *certTracker) NoteNodes(names []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		return
	}
	added := false
	for _, n := range names {
		if !t.seen[n] && !t.pending[n] {
			t.pending[n] = true
			added = true
		}
	}
	if !added {
		return
	}
	if t.mode != certs.KubeletOn {
		// There is no kubelet to read; just remember the nodes.
		for n := range t.pending {
			t.seen[n] = true
		}
		clear(t.pending)
		return
	}
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *certTracker) listNodes(ctx context.Context) ([]corev1.Node, bool) {
	list, err := t.cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{ResourceVersion: "0"})
	if err != nil {
		if !t.failedLog {
			t.log.Warn("certificate check: nodes not readable", slog.Any("error", err))
		}
		t.failed, t.failedLog = true, true
		return nil, false
	}
	t.failed, t.failedLog = false, false
	return list.Items, true
}

func (t *certTracker) fullCheck(ctx context.Context) {
	nodes, ok := t.listNodes(ctx)
	if !ok {
		return
	}
	readings, present, unreachable := t.reader.Read(ctx, nodes, nil)
	list, withdrawn, renewed := t.mem.Apply(readings, present, t.now(), true)

	names := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		names[n.Name] = true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen, t.started = names, true
	clear(t.pending)
	t.check.CheckedTime = t.now()
	t.publish(list, withdrawn, renewed, unreachable)
}

// partialCheck reads the kubelets of the nodes noted since the last read. The
// other sources keep their state; present covers every current node.
func (t *certTracker) partialCheck(ctx context.Context) {
	t.mu.Lock()
	only := make(map[string]bool, len(t.pending))
	for n := range t.pending {
		only[n] = true
	}
	clear(t.pending)
	t.mu.Unlock()
	if len(only) == 0 {
		return
	}

	nodes, ok := t.listNodes(ctx)
	if !ok {
		return // not marked as seen: the next pulse notes them again
	}
	readings, present, unreachable := t.reader.Read(ctx, nodes, only)
	list, withdrawn, renewed := t.mem.Apply(readings, present, t.now(), false)

	t.mu.Lock()
	defer t.mu.Unlock()
	for n := range only {
		t.seen[n] = true
	}
	// The count of the last full check stays; the new nodes add theirs.
	t.publish(list, withdrawn, renewed, t.check.KubeletsUnreachable+unreachable)
}

// publish stores the state. Call with t.mu held.
func (t *certTracker) publish(list []certs.Cert, withdrawn, renewed []string, unreachable int) {
	// The list stays whole: the notices need all of it. The cap of
	// pulse.MaxCerts applies on the way to the apps.
	t.check.Total = len(list)
	t.check.Certs = list
	t.check.Withdrawn = withdrawn
	t.check.Renewed = renewed
	t.check.Complete = t.mem.Complete()
	t.check.KubeletsUnreachable = 0
	switch {
	case t.mode == certs.KubeletOff:
		t.check.KubeletState = pulse.KubeletStateOff
	case t.mode == certs.KubeletNoEgress:
		t.check.KubeletState = pulse.KubeletStateNoAccess
	case unreachable > 0:
		t.check.KubeletState = pulse.KubeletStatePartial
		t.check.KubeletsUnreachable = unreachable
	default:
		t.check.KubeletState = pulse.KubeletStateOK
	}
}

// Latest returns a copy of the last state; the caller may change it.
func (t *certTracker) Latest() pulse.CertCheck {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.check
	c.Withdrawn = slices.Clone(t.check.Withdrawn)
	c.Renewed = slices.Clone(t.check.Renewed)
	if t.check.Certs != nil {
		c.Certs = make([]certs.Cert, len(t.check.Certs))
		for i, e := range t.check.Certs {
			e.Sources = slices.Clone(e.Sources)
			c.Certs[i] = e
		}
	}
	return c
}
