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
//	go test -count=1 -tags e2e -run TestNodeLifecycle -v ./test/e2e/
//
//   - (a) cordoned worker + container restart: the node is "maintenance", the
//     light never turns red, and after the kubelet is back and the node is
//     uncordoned, the pulse is green again (no lost-node finding).
//   - (b) Node object deleted without cordoning: the tracker reports the node
//     as lost (finding + log entry); after the worker's container restarts
//     (a Talos kubelet does not re-create a deleted Node by itself) and the
//     kubelet registers again, as joined.
//
// Needs helm in PATH, the docker CLI and the docker-lab containers
// (docker-lab-worker-N, started by the caller; node and container share the name). Never touches the control
// plane. A run takes about 3 minutes.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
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

func TestNodeLifecycleEndToEnd(t *testing.T) {
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	chartRole, chartNSRole := chartRBAC(t)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	// Safety: this test cordons, deletes and restarts. Only ever against the
	// local docker-lab, whatever the kubeconfig says.
	if u, err := url.Parse(restCfg.Host); err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatalf("refusing to write: API server %q is not on 127.0.0.1/localhost", restCfg.Host)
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
	restartTarget, deleteTarget := workers[0], workers[1]
	for _, n := range []string{restartTarget, deleteTarget} {
		if !strings.HasPrefix(n, "docker-lab-") {
			t.Fatalf("refusing to write: node %q does not start with docker-lab-", n)
		}
	}
	t.Logf("workers %v: restart %s, delete %s", workers, restartTarget, deleteTarget)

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
	if _, err := asAgent.CoreV1().Nodes().Patch(ctx, restartTarget, types.MergePatchType, []byte(`{"spec":{"unschedulable":true}}`), metav1.PatchOptions{}); err == nil {
		t.Fatal("the agent's ServiceAccount could cordon a node")
	}
	if err := asAgent.CoreV1().Nodes().Delete(ctx, deleteTarget, metav1.DeleteOptions{}); err == nil {
		t.Fatal("the agent's ServiceAccount could delete a node")
	}

	// cleanup of everything the test does to the workers (runs before the
	// RBAC cleanup above, registered later)
	uncordon := func(name string) {
		_, _ = cs.CoreV1().Nodes().Patch(bg, name, types.MergePatchType, []byte(`{"spec":{"unschedulable":false}}`), metav1.PatchOptions{})
	}
	// only ever a worker of docker-lab; the name comes from the node list above
	restartWorker := func(name string) {
		if out, err := exec.CommandContext(bg, "docker", "restart", name).CombinedOutput(); err != nil { // nosemgrep
			t.Fatalf("docker restart %s: %v\n%s", name, err, out)
		}
	}
	t.Cleanup(func() {
		// a deleted Node object is gone for good until its kubelet restarts
		if _, err := cs.CoreV1().Nodes().Get(bg, deleteTarget, metav1.GetOptions{}); apierrors.IsNotFound(err) {
			_ = exec.CommandContext(bg, "docker", "restart", deleteTarget).Run() // nosemgrep
		}
		for _, w := range []string{restartTarget, deleteTarget} {
			uncordon(w)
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
	agentCtx, stopAgent := context.WithCancel(ctx)
	agentDone := make(chan error, 1)
	go func() { agentDone <- a.Run(agentCtx) }()
	t.Cleanup(func() {
		stopAgent()
		if err := <-agentDone; err != nil {
			t.Errorf("agent: %v", err)
		}
	})

	describe := func() string {
		p, ok := a.PulseForE2E()
		if !ok {
			return "no pulse yet"
		}
		var nr []string
		for _, n := range p.NotReadyNodes {
			nr = append(nr, fmt.Sprintf("%s:%d", n.Name, n.State))
		}
		var lost []string
		for _, l := range p.LostNodes {
			lost = append(lost, l.Name)
		}
		return fmt.Sprintf("status %d, nodes %d/%d joining %d maintenance %d, notready %v, lost %v, synced %v",
			p.Status, p.NodesReady, p.NodesTotal, p.NodesJoining, p.NodesMaintenance, nr, lost, p.NodesSynced)
	}
	mustGet := func(name string) *corev1.Node {
		n, err := cs.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	allReady := func() bool {
		l, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err != nil || len(l.Items) < len(list.Items) {
			return false
		}
		for i := range l.Items {
			if !nodeReadyNow(&l.Items[i]) {
				return false
			}
		}
		return true
	}

	// precondition: the tracker has synced, no node is lost, the lab is green
	waitFor(ctx, t, "synced, green pulse", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && p.NodesSynced && p.NodesReady == p.NodesTotal && p.Status == pulse.StatusGreen && len(p.LostNodes) == 0
	})
	t.Logf("start: %s", describe())

	// (a) cordon the worker and restart its container: maintenance, never red
	if _, err := cs.CoreV1().Nodes().Patch(ctx, restartTarget, types.MergePatchType, []byte(`{"spec":{"unschedulable":true}}`), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	restartWorker(restartTarget)
	sawMaintenance := false
	deadline := time.Now().Add(5 * time.Minute)
	for {
		p, ok := a.PulseForE2E()
		if ok {
			if p.Status == pulse.StatusRed {
				t.Fatalf("red during maintenance: %s", describe())
			}
			for _, n := range p.NotReadyNodes {
				if n.Name == restartTarget && n.State == pulse.NodeMaintenance {
					sawMaintenance = true
				}
			}
		}
		// done once the node was seen in maintenance and is ready again
		if sawMaintenance && nodeReadyNow(mustGet(restartTarget)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart not finished in 5m (maintenance seen: %v): %s", sawMaintenance, describe())
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("(a) maintenance seen, never red; %s", describe())
	uncordon(restartTarget)
	waitFor(ctx, t, "all nodes ready again", 3*time.Minute, allReady)
	waitFor(ctx, t, "green after maintenance, no lost node", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && p.Status == pulse.StatusGreen && p.NodesReady == p.NodesTotal && len(p.LostNodes) == 0
	})

	// (b) delete the Node object without cordoning: lost, then joined again
	old := mustGet(deleteTarget)
	if err := cs.CoreV1().Nodes().Delete(ctx, deleteTarget, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(ctx, t, "lost-node finding", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		if !ok {
			return false
		}
		for _, l := range p.LostNodes {
			if l.Name == deleteTarget {
				return true
			}
		}
		return false
	})
	p, _ := a.PulseForE2E()
	for _, l := range p.LostNodes {
		if l.Name == deleteTarget && !l.WasReady {
			t.Errorf("lost node %s: WasReady = false, want true", l.Name)
		}
	}
	if p.Status == pulse.StatusRed {
		t.Errorf("a lost node must not turn the light red: %s", describe())
	}
	t.Logf("(b) lost reported: %s", describe())

	// A Talos kubelet does not re-create a deleted Node object on its own
	// (observed: not within 5 minutes); restarting its container makes it
	// register again, with a new Node object.
	restartWorker(deleteTarget)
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
		return ok && allReady() && p.Status == pulse.StatusGreen
	})
	t.Logf("end: %s", describe())
}
