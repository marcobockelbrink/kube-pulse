//go:build e2e

package e2e

// Stuck rollouts end to end: an agent in this process watches docker-lab
// with exactly the RBAC the chart grants (rendered with helm, bound to a
// temporary ServiceAccount the agent impersonates) and must report two
// Deployments that never finish as stuck rollouts, and turn yellow:
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig with context admin@docker-lab> \
//	KUBE_PULSE_E2E_CERTS=<dir from hack/dev-certs.sh> \
//	go test -tags e2e -run TestStuckRolloutEndToEnd -v ./test/e2e/
//
// The test, not the agent, writes: a temporary namespace with a
// ServiceAccount, a ClusterRole/Binding and a Role/Binding copied from the
// chart, and two Deployments with progressDeadlineSeconds 30:
//   - never-ready: the readiness probe always fails → reason not_ready
//   - crasher: the container exits at once (and is never ready) → reason crashing
//
// Everything is deleted at the end. Needs helm in PATH and busybox:1.37
// (as in deployed_test.go). A run takes about 35 seconds.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"

	"github.com/kubemobadmin/kube-pulse/internal/agent"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// chartRBAC renders the agent's ClusterRole and Role from the chart.
func chartRBAC(t *testing.T) (*rbacv1.ClusterRole, *rbacv1.Role) {
	t.Helper()
	cr, role, _ := chartRBACWithCerts(t)
	return cr, role
}

// chartRBACWithCerts also returns the two small Roles of role-certs.yaml
// (default and kube-system) by namespace.
func chartRBACWithCerts(t *testing.T) (*rbacv1.ClusterRole, *rbacv1.Role, map[string]*rbacv1.Role) {
	t.Helper()
	var out, errb bytes.Buffer
	if f := os.Getenv("KUBE_PULSE_E2E_RBAC_YAML"); f != "" {
		// pre-rendered on the host (for runs where helm is not installed, e.g.
		// inside a golang container): the output of the helm template below
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(raw)
	} else {
		renderChartRBAC(t, &out, &errb)
	}
	return decodeChartRBAC(t, out.String())
}

// renderChartRBAC runs helm template for the RBAC templates.
func renderChartRBAC(t *testing.T, out, errb *bytes.Buffer) {
	t.Helper()
	bin, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not in PATH (or set KUBE_PULSE_E2E_RBAC_YAML)")
	}
	values := filepath.Join(t.TempDir(), "values.yaml")
	const minimal = `tls: {secretName: kp-tls}
clientCA: {secretName: kp-client-ca}
issuers: [{name: keycloak, url: "https://sso.example.org/realms/ops", audience: kube-pulse}]
networkPolicy: {apiServerCIDRs: ["10.0.0.1/32"]}
`
	if err := os.WriteFile(values, []byte(minimal), 0o600); err != nil {
		t.Fatal(err)
	}
	// bin comes from LookPath("helm"), every argument is a fixed string.
	cmd := exec.CommandContext(t.Context(), bin, // nosemgrep
		"template", "t", filepath.Join("..", "..", "deploy", "helm", "kube-pulse"),
		"--namespace", "kube-pulse", "-f", values,
		"--show-only", "templates/clusterrole.yaml", "--show-only", "templates/role-invite.yaml", "--show-only", "templates/role-certs.yaml")
	cmd.Stdout, cmd.Stderr = out, errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("helm template: %v\n%s", err, errb.String())
	}
}

func decodeChartRBAC(t *testing.T, rendered string) (*rbacv1.ClusterRole, *rbacv1.Role, map[string]*rbacv1.Role) {
	t.Helper()
	var cr *rbacv1.ClusterRole
	var role *rbacv1.Role
	certRoles := map[string]*rbacv1.Role{}
	dec := scheme.Codecs.UniversalDeserializer()
	for _, doc := range strings.Split(rendered, "\n---") {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(doc), "---")) == "" {
			continue
		}
		obj, _, err := dec.Decode([]byte(doc), nil, nil)
		if err != nil {
			t.Fatalf("decode: %v\n%s", err, doc)
		}
		switch o := obj.(type) {
		case *rbacv1.ClusterRole:
			cr = o
		case *rbacv1.Role:
			if strings.HasSuffix(o.Name, "-certs") {
				certRoles[o.Namespace] = o
			} else {
				role = o
			}
		}
	}
	if cr == nil || role == nil || certRoles["default"] == nil || certRoles["kube-system"] == nil {
		t.Fatalf("chart rendered no ClusterRole, Role or certificate Roles:\n%s", rendered)
	}
	return cr, role, certRoles
}

// impersonating writes a copy of the pinned kubeconfig that acts as user.
func impersonating(t *testing.T, kubeconfig, user string) string {
	t.Helper()
	raw, err := clientcmd.LoadFromFile(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	ctxCfg, ok := raw.Contexts[dockerLabContext]
	if !ok || raw.CurrentContext != dockerLabContext {
		t.Fatalf("kubeconfig is not pinned to %s", dockerLabContext)
	}
	auth := raw.AuthInfos[ctxCfg.AuthInfo].DeepCopy()
	auth.Impersonate = user
	raw.AuthInfos[ctxCfg.AuthInfo] = auth
	out := filepath.Join(t.TempDir(), "kubeconfig-agent")
	if err := clientcmd.WriteToFile(*raw, out); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(out, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// stuckDeployment is a restricted-PSA Deployment of one busybox pod with a
// 30 s progress deadline.
func stuckDeployment(name string, container corev1.Container) *appsv1.Deployment {
	labels := map[string]string{"app": name}
	container.Image = "busybox:1.37"
	container.SecurityContext = &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false),
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: appsv1.DeploymentSpec{
			Replicas:                ptr.To(int32(1)),
			ProgressDeadlineSeconds: ptr.To(int32(30)),
			Selector:                &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: ptr.To(int64(0)),
					SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(int64(65532)),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
					Containers: []corev1.Container{container},
				},
			},
		},
	}
}

func TestStuckRolloutEndToEnd(t *testing.T) {
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	chartRole, chartNSRole := chartRBAC(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	cs := kubernetes.NewForConfigOrDie(restCfg)

	// temporary namespace with the agent's ServiceAccount and the chart's RBAC
	var rb [4]byte
	if _, err := rand.Read(rb[:]); err != nil {
		t.Fatal(err)
	}
	ns := "kube-pulse-e2e-rollout-" + hex.EncodeToString(rb[:])
	const sa = "kube-pulse"
	bg := context.Background()
	if _, err := cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns,
		Labels: map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.CoreV1().Namespaces().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.CoreV1().ServiceAccounts(ns).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: sa}},
		metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	subjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa, Namespace: ns}}
	if _, err := cs.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ns},
		Rules: chartRole.Rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoles().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ns},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: ns},
		Subjects: subjects}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoleBindings().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: sa},
		Rules: chartNSRole.Rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: sa},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: sa},
		Subjects: subjects}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	// the agent acts as that ServiceAccount; wait until its grant is in effect
	agentKubeconfig := impersonating(t, kubeconfig, "system:serviceaccount:"+ns+":"+sa)
	agentCfg, err := clientcmd.BuildConfigFromFlags("", agentKubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	asAgent := kubernetes.NewForConfigOrDie(agentCfg)
	waitFor(ctx, t, "chart RBAC in effect for the agent", 30*time.Second, func() bool {
		_, err := asAgent.AppsV1().Deployments(metav1.NamespaceAll).List(ctx, metav1.ListOptions{Limit: 1})
		return err == nil
	})
	// the agent itself writes nothing: the chart grants no write verb
	// outside SubjectAccessReviews (and invitation status, not rendered here)
	if _, err := asAgent.AppsV1().Deployments(ns).Create(ctx, stuckDeployment("forbidden", corev1.Container{Name: "c"}),
		metav1.CreateOptions{}); err == nil {
		t.Fatal("the agent's ServiceAccount could create a Deployment")
	}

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
	// registered after the namespace cleanup, so it runs first
	t.Cleanup(func() {
		stopAgent()
		if err := <-agentDone; err != nil {
			t.Errorf("agent: %v", err)
		}
	})

	ours := func(p pulse.Pulse) map[string]pulse.StuckRollout {
		out := map[string]pulse.StuckRollout{}
		for _, r := range p.StuckRollouts {
			if r.Namespace == ns {
				out[r.Name] = r
			}
		}
		return out
	}
	describe := func() string {
		p, ok := a.PulseForE2E()
		if !ok {
			return "no pulse yet"
		}
		var rs []string
		for _, r := range p.StuckRollouts {
			rs = append(rs, fmt.Sprintf("%s/%s %s %s", r.Namespace, r.Name, r.Kind, r.Reason))
		}
		sort.Strings(rs)
		return fmt.Sprintf("status %d, nodes %d/%d, crashing %d, stuck pods %d, rollouts %d %v, rollout error %v",
			p.Status, p.NodesReady, p.NodesTotal, p.PodsCrashing, p.PodsStuck, p.RolloutsStuck, rs, p.RolloutError)
	}

	// precondition: the agent reads rollouts with the chart's RBAC and the
	// cluster is green before we break something
	deadline := time.Now().Add(90 * time.Second)
	for {
		p, ok := a.PulseForE2E()
		if ok && p.RolloutError == nil && p.Status == pulse.StatusGreen {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("precondition: agent not green with readable rollouts within 90s: %s", describe())
		}
		time.Sleep(time.Second)
	}

	// two Deployments that never finish
	neverReady := &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"false"}}},
		PeriodSeconds: 2}
	never := stuckDeployment("never-ready", corev1.Container{Name: "app", Command: []string{"sleep", "3600"},
		ReadinessProbe: neverReady})
	// Without a readiness probe the pod would be ready for a moment before
	// its first crash: the rollout would count as complete, and Kubernetes
	// never checks the deadline of a complete rollout.
	crasher := stuckDeployment("crasher", corev1.Container{Name: "app", Command: []string{"false"},
		ReadinessProbe: neverReady})
	for _, d := range []*appsv1.Deployment{never, crasher} {
		if _, err := cs.AppsV1().Deployments(ns).Create(ctx, d, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	// the agent reports both with their reason, and turns yellow
	deadline = time.Now().Add(3 * time.Minute)
	for {
		p, ok := a.PulseForE2E()
		got := ours(p)
		if ok && p.Status == pulse.StatusYellow && got["never-ready"].Reason == pulse.RolloutNotReady &&
			got["crasher"].Reason == pulse.RolloutCrashing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no yellow pulse with both stuck rollouts within 3m: %s", describe())
		}
		time.Sleep(time.Second)
	}
	p, _ := a.PulseForE2E()
	got := ours(p)
	if r := got["never-ready"]; r.Kind != pulse.KindDeployment || r.Desired != 1 || r.Updated != 1 || r.Ready != 0 || r.Since.IsZero() {
		t.Errorf("never-ready = %+v", r)
	}
	if r := got["crasher"]; r.Kind != pulse.KindDeployment || r.Desired != 1 || r.Updated != 1 || r.Ready != 0 || r.Restarts < 1 {
		t.Errorf("crasher = %+v", r)
	}
	if p.RolloutsStuck < 2 || p.RolloutError != nil {
		t.Errorf("RolloutsStuck = %d, RolloutError = %v", p.RolloutsStuck, p.RolloutError)
	}
	marked := false
	for _, c := range p.CrashingPods {
		if c.Namespace == ns && strings.HasPrefix(c.Name, "crasher-") {
			marked = c.Rollout == "crasher"
		}
	}
	if !marked {
		t.Errorf("crashing pod of crasher not marked with its rollout: %+v", p.CrashingPods)
	}
	t.Logf("stuck: %s", describe())

	// remove the Deployments: the rollouts leave the pulse, back to green
	for _, name := range []string{never.Name, crasher.Name} {
		if err := cs.AppsV1().Deployments(ns).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: ptr.To(metav1.DeletePropagationForeground)}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(ctx, t, "green without our rollouts", 2*time.Minute, func() bool {
		p, ok := a.PulseForE2E()
		return ok && len(ours(p)) == 0 && p.Status == pulse.StatusGreen
	})
}
