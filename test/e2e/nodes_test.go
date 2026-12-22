//go:build e2e

package e2e

// Node lifecycle end to end: an agent in this process watches docker-lab with
// exactly the RBAC the chart grants (rendered with helm, bound to a temporary
// ServiceAccount the agent impersonates), so the node watch runs with the
// chart's read-only grant. The test, not the agent, writes: it cordons a
// worker, restarts its container and later deletes a worker's Node object:
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig with context admin@docker-lab> \
//	KUBE_PULSE_E2E_CERTS=<dir from hack/dev-certs.sh> \
//	go test -count=1 -tags e2e -timeout 40m -run 'TestPlatformUpdateEndToEnd|TestNodeLifecycle' -v ./test/e2e/
//
// TestNodeLifecycleEndToEnd:
//   - (a) cordoned worker + container restart: the node is "maintenance", the
//     light never turns red, and after the kubelet is back and the node is
//     uncordoned, the pulse is green again (no lost-node finding).
//   - (b) Node object deleted without cordoning: the tracker reports the node
//     as lost (finding + log entry); after the worker's container restarts
//     (a Talos kubelet does not re-create a deleted Node by itself) and the
//     kubelet registers again, as joined.
//
// TestPlatformUpdateEndToEnd: one cordoned worker restarts with the same
// version, which is no platform update; a second one within 15 minutes makes it
// one, beginning with the first node's outage. The light is never red. Single
// restarts shortly before the test would count as part of an update, so it runs
// first, right after the lab started or once the lab was quiet for 15 minutes.
//
// Needs helm in PATH, the docker CLI and the docker-lab containers
// (docker-lab-worker-N, started by the caller; node and container share the name). Never touches the control
// plane. A run takes up to 3 minutes per test.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/kubemobadmin/kube-pulse/internal/agent"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

func nodeReadyNow(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// nodeLab is docker-lab with an agent in this process that has the chart's RBAC.
type nodeLab struct {
	t   *testing.T
	ctx context.Context
	cs  kubernetes.Interface
	a   *agent.Agent
	// workers are the two nodes a test may write to, never the control plane.
	workers [2]string
	// nodes is the number of nodes at the start.
	nodes int
}

// startNodeLab checks that only docker-lab is written to, starts the agent and
// waits for a green pulse. The cleanup leaves both workers uncordoned and ready.
func startNodeLab(t *testing.T, timeout time.Duration) *nodeLab {
	t.Helper()
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	chartRole, chartNSRole := chartRBAC(t)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	// Safety: this test cordons, deletes and restarts. dockerLabConfig only
	// accepts a local API server; docker must talk to the local daemon too.
	if os.Getenv("DOCKER_HOST") != "" {
		t.Fatal("refusing to restart containers: DOCKER_HOST is set")
	}
	cs := kubernetes.NewForConfigOrDie(restCfg)
	bg := context.Background()

	// the workers (never the control plane); two are needed, one for each part
	list, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var workers []string
	for _, n := range list.Items {
		if _, cp := n.Labels["node-role.kubernetes.io/control-plane"]; !cp && strings.Contains(n.Name, "worker") {
			workers = append(workers, n.Name)
		}
	}
	sort.Strings(workers)
	if len(workers) < 2 {
		t.Skipf("need two worker nodes, have %v", workers)
	}
	l := &nodeLab{t: t, ctx: ctx, cs: cs, workers: [2]string{workers[0], workers[1]}, nodes: len(list.Items)}
	for _, n := range l.workers {
		if !strings.HasPrefix(n, "docker-lab-") {
			t.Fatalf("refusing to write: node %q does not start with docker-lab-", n)
		}
	}
	t.Logf("workers %v: writing to %v", workers, l.workers)

	// temporary namespace with the agent's ServiceAccount and the chart's RBAC
	var rb [4]byte
	if _, err := rand.Read(rb[:]); err != nil {
		t.Fatal(err)
	}
	ns := "kube-pulse-e2e-nodes-" + hex.EncodeToString(rb[:])
	const sa = "kube-pulse"
	if _, err := cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.CoreV1().Namespaces().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.CoreV1().ServiceAccounts(ns).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: sa}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	subjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa, Namespace: ns}}
	if _, err := cs.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ns}, Rules: chartRole.Rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoles().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ns},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: ns},
		Subjects: subjects}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoleBindings().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: sa}, Rules: chartNSRole.Rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: sa},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: sa},
		Subjects: subjects}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	agentKubeconfig := impersonating(t, kubeconfig, "system:serviceaccount:"+ns+":"+sa)
	agentCfg, err := clientcmd.BuildConfigFromFlags("", agentKubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	asAgent := kubernetes.NewForConfigOrDie(agentCfg)
	waitFor(ctx, t, "chart RBAC in effect for the agent", 30*time.Second, func() bool {
		_, err := asAgent.CoreV1().Nodes().List(ctx, metav1.ListOptions{Limit: 1})
		return err == nil
	})
	// the agent writes nothing: neither cordon nor delete of a node
	if _, err := asAgent.CoreV1().Nodes().Patch(ctx, l.workers[0], types.MergePatchType, []byte(`{"spec":{"unschedulable":true}}`), metav1.PatchOptions{}); err == nil {
		t.Fatal("the agent's ServiceAccount could cordon a node")
	}
	if err := asAgent.CoreV1().Nodes().Delete(ctx, l.workers[1], metav1.DeleteOptions{}); err == nil {
		t.Fatal("the agent's ServiceAccount could delete a node")
	}

	// cleanup of everything the test does to the workers (runs before the
	// RBAC cleanup above, registered later)
	t.Cleanup(func() {
		for _, w := range l.workers {
			// a deleted Node object is gone for good until its kubelet restarts
			if _, err := cs.CoreV1().Nodes().Get(bg, w, metav1.GetOptions{}); apierrors.IsNotFound(err) {
				_ = exec.CommandContext(bg, "docker", "--context", "default", "restart", w).Run() // nosemgrep
			}
			l.uncordon(w)
		}
		for deadline := time.Now().Add(3 * time.Minute); !l.allReady(); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Error("cleanup: not all nodes are ready again")
				return
			}
		}
		// a node that was still missing above came back uncordoned
		for _, w := range l.workers {
			l.uncordon(w)
		}
	})

	work := t.TempDir()
	issuers := filepath.Join(work, "issuers.yaml")
	if err := os.WriteFile(issuers, []byte(fmt.Sprintf("issuers:\n  - name: keycloak\n    url: %s\n    audience: kube-pulse\n", issuerURL())), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{LogLevel: "warn", PulseInterval: time.Second, Kubeconfig: agentKubeconfig, GRPCAddr: freeAddr(t), Lang: "en",
		TLSCert: filepath.Join(certs, "tls.crt"), TLSKey: filepath.Join(certs, "tls.key"), ClientCA: filepath.Join(certs, "ca.crt"),
		OIDCConfig: issuers, MaxConnsPerIP: 64, EnrollRatePerIP: 30, PodNamespace: ns}
	a, err := agent.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	l.a = a
	agentCtx, stopAgent := context.WithCancel(ctx)
	agentDone := make(chan error, 1)
	go func() { agentDone <- a.Run(agentCtx) }()
	t.Cleanup(func() {
		stopAgent()
		if err := <-agentDone; err != nil {
			t.Errorf("agent: %v", err)
		}
	})

	// precondition: the tracker has synced, no node is lost, the lab is green
	waitFor(ctx, t, "synced, green pulse", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && p.NodesSynced && p.NodesReady == p.NodesTotal && p.Status == pulse.StatusGreen && len(p.LostNodes) == 0
	})
	t.Logf("start: %s", l.describe())
	return l
}

func (l *nodeLab) cordon(name string) {
	l.t.Helper()
	if _, err := l.cs.CoreV1().Nodes().Patch(l.ctx, name, types.MergePatchType, []byte(`{"spec":{"unschedulable":true}}`), metav1.PatchOptions{}); err != nil {
		l.t.Fatal(err)
	}
}

// uncordon also runs in the cleanup, so not with the test's context.
func (l *nodeLab) uncordon(name string) {
	_, _ = l.cs.CoreV1().Nodes().Patch(context.Background(), name, types.MergePatchType, []byte(`{"spec":{"unschedulable":false}}`), metav1.PatchOptions{})
}

// restartWorker restarts the container of one of the two workers, only ever a
// worker of docker-lab; the name comes from the node list.
func (l *nodeLab) restartWorker(name string) {
	l.t.Helper()
	if !slices.Contains(l.workers[:], name) {
		l.t.Fatalf("refusing to restart %q", name)
	}
	// Also used in the cleanup, so not with the test's context, but bounded.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "--context", "default", "restart", name).CombinedOutput(); err != nil { // nosemgrep
		l.t.Fatalf("docker restart %s: %v\n%s", name, err, out)
	}
}

func (l *nodeLab) mustGet(name string) *corev1.Node {
	l.t.Helper()
	n, err := l.cs.CoreV1().Nodes().Get(l.ctx, name, metav1.GetOptions{})
	if err != nil {
		l.t.Fatal(err)
	}
	return n
}

// allReady reports whether all nodes of the start are there and ready.
func (l *nodeLab) allReady() bool {
	list, err := l.cs.CoreV1().Nodes().List(context.Background(), metav1.ListOptions{})
	if err != nil || len(list.Items) < l.nodes {
		return false
	}
	for i := range list.Items {
		if !nodeReadyNow(&list.Items[i]) {
			return false
		}
	}
	return true
}

func (l *nodeLab) describe() string {
	p, ok := l.a.PulseForE2E()
	if !ok {
		return "no pulse yet"
	}
	return describePulse(p)
}

func describePulse(p pulse.Pulse) string {
	var nr []string
	for _, n := range p.NotReadyNodes {
		nr = append(nr, fmt.Sprintf("%s:%d", n.Name, n.State))
	}
	var lost []string
	for _, l := range p.LostNodes {
		lost = append(lost, l.Name)
	}
	update := "none"
	if u := p.PlatformUpdate; u != nil {
		update = fmt.Sprintf("%d/%d since %s", u.Done, u.Total, u.Since.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("status %d, nodes %d/%d joining %d maintenance %d, notready %v, lost %v, synced %v, update %s",
		p.Status, p.NodesReady, p.NodesTotal, p.NodesJoining, p.NodesMaintenance, nr, lost, p.NodesSynced, update)
}

// pulseWatch looks at every pulse in the background, so that nothing between
// two steps of a test goes unseen.
type pulseWatch struct {
	mu sync.Mutex
	// red and update are the first pulses that were red or had an update.
	red, update string
	seen        int
}

func (l *nodeLab) watchPulses() *pulseWatch {
	w := &pulseWatch{}
	ctx, stop := context.WithCancel(l.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var last time.Time
		for ctx.Err() == nil {
			if p, ok := l.a.PulseForE2E(); ok && !p.Timestamp.Equal(last) {
				last = p.Timestamp
				w.mu.Lock()
				w.seen++
				if p.Status == pulse.StatusRed && w.red == "" {
					w.red = describePulse(p)
				}
				if p.PlatformUpdate != nil && w.update == "" {
					w.update = describePulse(p)
				}
				w.mu.Unlock()
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	l.t.Cleanup(func() { stop(); <-done })
	return w
}

func (w *pulseWatch) state() (seen int, red, update string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seen, w.red, w.update
}

// readyTime returns when the node's Ready condition last changed.
func readyTime(n *corev1.Node) time.Time {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// requireNoRestartsBefore fails if some, but not all nodes became ready again
// at most 15 minutes apart up to now: the agent rightly takes that for a
// planned change or an update, and the test could not tell its own apart.
func (l *nodeLab) requireNoRestartsBefore() {
	l.t.Helper()
	list, err := l.cs.CoreV1().Nodes().List(l.ctx, metav1.ListOptions{})
	if err != nil {
		l.t.Fatal(err)
	}
	var times []time.Time
	for i := range list.Items {
		times = append(times, readyTime(&list.Items[i]))
	}
	slices.SortFunc(times, func(a, b time.Time) int { return b.Compare(a) })
	recent, from := 0, time.Now()
	for _, at := range times {
		if from.Sub(at) > 15*time.Minute {
			break
		}
		recent, from = recent+1, at
	}
	l.t.Logf("%d of %d nodes became ready again recently (latest first: %v)", recent, len(times), times)
	if recent != 0 && recent != len(times) {
		l.t.Fatalf("%d of %d nodes restarted within the last 15 minutes: restart the whole lab or wait", recent, len(times))
	}
}

// plannedRestart cordons a worker, restarts its container, waits until it is
// ready again and uncordons it. It returns when the outage began.
func (l *nodeLab) plannedRestart(name string) time.Time {
	l.t.Helper()
	l.cordon(name)
	l.restartWorker(name)
	var down time.Time
	waitFor(l.ctx, l.t, name+" down", 3*time.Minute, func() bool {
		n := l.mustGet(name)
		if nodeReadyNow(n) {
			return false
		}
		down = readyTime(n)
		return true
	})
	l.t.Logf("%s down since %s: %s", name, down.UTC().Format(time.RFC3339), l.describe())
	waitFor(l.ctx, l.t, name+" ready again", 5*time.Minute, func() bool { return nodeReadyNow(l.mustGet(name)) })
	l.uncordon(name)
	waitFor(l.ctx, l.t, "all nodes ready in the pulse", 2*time.Minute, func() bool {
		p, ok := l.a.PulseForE2E()
		return ok && l.allReady() && p.NodesReady == p.NodesTotal && p.NodesTotal == l.nodes
	})
	l.t.Logf("%s back and uncordoned: %s", name, l.describe())
	return down
}

func TestPlatformUpdateEndToEnd(t *testing.T) {
	l := startNodeLab(t, 20*time.Minute)
	first, second := l.workers[0], l.workers[1]
	l.requireNoRestartsBefore()
	w := l.watchPulses()

	// one node with the same version: no update, not afterwards either
	before := l.mustGet(first).Status.NodeInfo
	began := l.plannedRestart(first)
	if after := l.mustGet(first).Status.NodeInfo; after.OSImage != before.OSImage || after.KernelVersion != before.KernelVersion ||
		after.KubeletVersion != before.KubeletVersion || after.ContainerRuntimeVersion != before.ContainerRuntimeVersion {
		t.Fatalf("%s came back with other versions, so this is an update", first)
	}
	// a few more pulses, the last ones with the second node only cordoned
	pulses := func(n int) {
		t.Helper()
		from, _, _ := w.state()
		waitFor(l.ctx, t, "more pulses", time.Minute, func() bool { seen, _, _ := w.state(); return seen >= from+n })
	}
	pulses(10)
	l.cordon(second)
	pulses(5)
	seen, red, update := w.state()
	if update != "" {
		t.Fatalf("one restart with the same version is no update: %s", update)
	}
	if red != "" {
		t.Fatalf("red during the first restart: %s", red)
	}
	t.Logf("no update in %d pulses after one restart; %s", seen, l.describe())

	// the second node within 15 minutes: an update that began with the first
	began2 := l.plannedRestart(second)
	if gap := began2.Sub(began); gap >= 15*time.Minute {
		t.Fatalf("the second node went down %s after the first, too late for this test", gap)
	}
	waitFor(l.ctx, t, "both restarted nodes done", time.Minute, func() bool {
		p, ok := l.a.PulseForE2E()
		return ok && p.PlatformUpdate != nil && p.PlatformUpdate.Done >= 2
	})
	seen, red, update = w.state()
	if red != "" {
		t.Errorf("red during the update: %s", red)
	}
	if update == "" {
		t.Fatalf("no update after the second restart: %s", l.describe())
	}
	t.Logf("first pulse with the update: %s", update)
	p, _ := l.a.PulseForE2E()
	u := p.PlatformUpdate
	if u == nil {
		t.Fatalf("the update ended although not all nodes are done: %s", l.describe())
	}
	if u.Done != 2 || u.Total != l.nodes {
		t.Errorf("update %d/%d, want 2/%d", u.Done, u.Total, l.nodes)
	}
	if !u.Since.Equal(began) {
		t.Errorf("update since %s, want the first node's outage %s", u.Since.UTC(), began.UTC())
	}
	t.Logf("end: %s (%d pulses, never red)", l.describe(), seen)
}

func TestNodeLifecycleEndToEnd(t *testing.T) {
	l := startNodeLab(t, 12*time.Minute)
	ctx, cs, a := l.ctx, l.cs, l.a
	restartTarget, deleteTarget := l.workers[0], l.workers[1]

	// (a) cordon the worker and restart its container: maintenance, never red
	l.cordon(restartTarget)
	l.restartWorker(restartTarget)
	sawMaintenance := false
	deadline := time.Now().Add(5 * time.Minute)
	for {
		p, ok := a.PulseForE2E()
		if ok {
			if p.Status == pulse.StatusRed {
				t.Fatalf("red during maintenance: %s", l.describe())
			}
			for _, n := range p.NotReadyNodes {
				if n.Name == restartTarget && n.State == pulse.NodeMaintenance {
					sawMaintenance = true
				}
			}
		}
		// done once the node was seen in maintenance and is ready again
		if sawMaintenance && nodeReadyNow(l.mustGet(restartTarget)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart not finished in 5m (maintenance seen: %v): %s", sawMaintenance, l.describe())
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("(a) maintenance seen, never red; %s", l.describe())
	l.uncordon(restartTarget)
	waitFor(ctx, t, "all nodes ready again", 3*time.Minute, l.allReady)
	waitFor(ctx, t, "green after maintenance, no lost node", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && p.Status == pulse.StatusGreen && p.NodesReady == p.NodesTotal && len(p.LostNodes) == 0
	})

	// (b) delete the Node object without cordoning: lost, then joined again
	old := l.mustGet(deleteTarget)
	if err := cs.CoreV1().Nodes().Delete(ctx, deleteTarget, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(ctx, t, "lost-node finding", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		if !ok {
			return false
		}
		for _, ln := range p.LostNodes {
			if ln.Name == deleteTarget {
				return true
			}
		}
		return false
	})
	p, _ := a.PulseForE2E()
	for _, ln := range p.LostNodes {
		if ln.Name == deleteTarget && !ln.WasReady {
			t.Errorf("lost node %s: WasReady = false, want true", ln.Name)
		}
	}
	if p.Status == pulse.StatusRed {
		t.Errorf("a lost node must not turn the light red: %s", l.describe())
	}
	t.Logf("(b) lost reported: %s", l.describe())

	// A Talos kubelet does not re-create a deleted Node object on its own
	// (observed: not within 5 minutes); restarting its container makes it
	// register again, with a new Node object.
	l.restartWorker(deleteTarget)
	waitFor(ctx, t, "kubelet re-registered the node", 3*time.Minute, func() bool {
		n, err := cs.CoreV1().Nodes().Get(ctx, deleteTarget, metav1.GetOptions{})
		if apierrors.IsNotFound(err) || err != nil {
			return false
		}
		return n.UID != old.UID && nodeReadyNow(n)
	})
	waitFor(ctx, t, "joined log entry", time.Minute, func() bool {
		for _, e := range a.HistoryForE2E().Events {
			if e.Node != nil && e.Node.Kind == "joined" && e.Node.Name == deleteTarget {
				return true
			}
		}
		return false
	})
	var kinds []string
	for _, e := range a.HistoryForE2E().Events {
		if e.Node != nil {
			kinds = append(kinds, e.Node.Kind+":"+e.Node.Name)
		}
	}
	t.Logf("node log entries (newest first): %v", kinds)
	hasLost := false
	for _, k := range kinds {
		hasLost = hasLost || k == "lost:"+deleteTarget
	}
	if !hasLost {
		t.Errorf("no lost log entry for %s: %v", deleteTarget, kinds)
	}
	for _, k := range kinds {
		if k == "lost:"+restartTarget {
			t.Errorf("the cordoned and restarted worker was reported lost: %v", kinds)
		}
	}
	waitFor(ctx, t, "all nodes ready, green", 3*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && l.allReady() && p.Status == pulse.StatusGreen
	})
	t.Logf("end: %s", l.describe())
}
