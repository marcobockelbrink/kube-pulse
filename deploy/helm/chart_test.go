// Package helm_test renders the kube-pulse Helm chart with `helm template`
// and checks the security promises of the chart on typed objects.
//
// Without helm in PATH the tests skip, unless KUBE_PULSE_REQUIRE_HELM=1
// (set in CI) turns the skip into a failure.
package helm_test

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"
)

const chartDir = "./kube-pulse"

func helmBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("helm")
	if err != nil {
		if os.Getenv("KUBE_PULSE_REQUIRE_HELM") == "1" {
			t.Fatal("helm not found in PATH but KUBE_PULSE_REQUIRE_HELM=1")
		}
		t.Skip("helm not in PATH")
	}
	return p
}

// minimalValues is the smallest valid configuration: server TLS, client CA
// and one issuer.
func minimalValues() map[string]any {
	return map[string]any{
		"tls":      map[string]any{"secretName": "kp-tls"},
		"clientCA": map[string]any{"secretName": "kp-client-ca"},
		"issuers": []any{map[string]any{
			"name": "keycloak", "url": "https://sso.example.org/realms/ops", "audience": "kube-pulse",
		}},
		"networkPolicy": map[string]any{"apiServerCIDRs": []any{"10.0.0.1/32"}},
	}
}

// template runs `helm template` with values and returns stdout, stderr and the error.
func template(t *testing.T, values map[string]any) (string, string, error) {
	t.Helper()
	return templateIn(t, "kube-pulse", values)
}

// templateIn is template for a release in the given namespace.
func templateIn(t *testing.T, namespace string, values map[string]any) (string, string, error) {
	t.Helper()
	bin := helmBin(t)
	raw, err := yaml.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	vf := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(vf, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "template", "t", chartDir, "-f", vf)
	cmd.Env = append(os.Environ(), "HELM_NAMESPACE="+namespace)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	return out.String(), errb.String(), err
}

// render renders the chart and decodes every document into a typed object.
func render(t *testing.T, values map[string]any) []runtime.Object {
	t.Helper()
	out, stderr, err := template(t, values)
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, stderr)
	}
	dec := scheme.Codecs.UniversalDeserializer()
	var objs []runtime.Object
	for _, doc := range strings.Split(out, "\n---") {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(doc), "---")) == "" {
			continue
		}
		obj, _, err := dec.Decode([]byte(doc), nil, nil)
		if err != nil {
			t.Fatalf("decode: %v\n%s", err, doc)
		}
		objs = append(objs, obj)
	}
	return objs
}

func find[T runtime.Object](objs []runtime.Object) []T {
	var res []T
	for _, o := range objs {
		if v, ok := o.(T); ok {
			res = append(res, v)
		}
	}
	return res
}

func one[T runtime.Object](t *testing.T, objs []runtime.Object) T {
	t.Helper()
	got := find[T](objs)
	if len(got) != 1 {
		var zero T
		t.Fatalf("want exactly one %T, got %d", zero, len(got))
	}
	return got[0]
}

func agentContainer(t *testing.T, d *appsv1.Deployment) corev1.Container {
	t.Helper()
	if len(d.Spec.Template.Spec.Containers) != 1 {
		t.Fatalf("want 1 container, got %d", len(d.Spec.Template.Spec.Containers))
	}
	return d.Spec.Template.Spec.Containers[0]
}

func with(values map[string]any, key string, v any) map[string]any {
	values[key] = v
	return values
}

func TestPodSecurityHardened(t *testing.T) {
	d := one[*appsv1.Deployment](t, render(t, minimalValues()))
	pod := d.Spec.Template.Spec
	psc := pod.SecurityContext
	if psc == nil || psc.RunAsNonRoot == nil || !*psc.RunAsNonRoot {
		t.Error("pod: runAsNonRoot must be true")
	}
	if psc == nil || psc.RunAsUser == nil || *psc.RunAsUser != 65532 {
		t.Error("pod: runAsUser must be 65532")
	}
	if psc == nil || psc.SeccompProfile == nil || psc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Error("pod: seccompProfile must be RuntimeDefault")
	}
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Error("pod: the agent needs its service account token (explicit true)")
	}
	c := agentContainer(t, d)
	sc := c.SecurityContext
	if sc == nil || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
		t.Error("container: readOnlyRootFilesystem must be true")
	}
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Error("container: allowPrivilegeEscalation must be false")
	}
	if sc == nil || sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(sc.Capabilities.Add) != 0 {
		t.Error("container: capabilities must drop ALL and add none")
	}
	for name, p := range map[string]*corev1.Probe{"liveness": c.LivenessProbe, "readiness": c.ReadinessProbe} {
		if p == nil || p.TCPSocket == nil || p.TCPSocket.Port.String() != "pulse" || p.HTTPGet != nil || p.Exec != nil {
			t.Errorf("%s probe must be tcpSocket on port pulse", name)
		}
	}
	if c.Resources.Requests.Cpu().IsZero() || c.Resources.Requests.Memory().IsZero() || c.Resources.Limits.Memory().IsZero() {
		t.Error("container: cpu/memory requests and memory limit must be set")
	}
}

func TestRBACExactlyReadAndSAR(t *testing.T) {
	objs := render(t, minimalValues())
	cr := one[*rbacv1.ClusterRole](t, objs)
	want := []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"pods", "nodes"}, Verbs: []string{"get", "list", "watch"}},
		{APIGroups: []string{"apps"}, Resources: []string{"deployments", "replicasets", "statefulsets", "daemonsets"}, Verbs: []string{"list", "watch"}},
		{APIGroups: []string{"admissionregistration.k8s.io"}, Resources: []string{"validatingwebhookconfigurations", "mutatingwebhookconfigurations"}, Verbs: []string{"list"}},
		{APIGroups: []string{"apiregistration.k8s.io"}, Resources: []string{"apiservices"}, Verbs: []string{"list"}},
		{APIGroups: []string{"metrics.k8s.io"}, Resources: []string{"nodes"}, Verbs: []string{"list"}},
		{APIGroups: []string{"authorization.k8s.io"}, Resources: []string{"subjectaccessreviews"}, Verbs: []string{"create"}},
	}
	if len(cr.Rules) != len(want) {
		t.Fatalf("want %d rules, got %d: %+v", len(want), len(cr.Rules), cr.Rules)
	}
	for i, r := range cr.Rules {
		w := want[i]
		if !slices.Equal(r.APIGroups, w.APIGroups) || !slices.Equal(r.Resources, w.Resources) || !slices.Equal(r.Verbs, w.Verbs) ||
			len(r.ResourceNames) != 0 || len(r.NonResourceURLs) != 0 {
			t.Errorf("rule %d: got %+v, want %+v", i, r, w)
		}
	}
	sa := one[*corev1.ServiceAccount](t, objs)
	crb := one[*rbacv1.ClusterRoleBinding](t, objs)
	if crb.RoleRef.Name != cr.Name || len(crb.Subjects) != 1 || crb.Subjects[0].Kind != "ServiceAccount" ||
		crb.Subjects[0].Name != sa.Name || crb.Subjects[0].Namespace != "kube-pulse" {
		t.Errorf("binding must bind %s to service account %s/kube-pulse only: %+v", cr.Name, sa.Name, crb)
	}
	if d := one[*appsv1.Deployment](t, objs); d.Spec.Template.Spec.ServiceAccountName != sa.Name {
		t.Errorf("deployment uses service account %q, want %q", d.Spec.Template.Spec.ServiceAccountName, sa.Name)
	}
}

func TestNoSecretsRendered(t *testing.T) {
	v := minimalValues()
	v["enrollCA"] = map[string]any{"secretName": "kp-enroll"}
	v["oidcCA"] = map[string]any{"secretName": "kp-oidc-ca"}
	if s := find[*corev1.Secret](render(t, v)); len(s) != 0 {
		t.Errorf("chart must not render secrets, got %d", len(s))
	}
}

func hasPort(ports []corev1.ContainerPort, name string, n int32) bool {
	return slices.ContainsFunc(ports, func(p corev1.ContainerPort) bool { return p.Name == name && p.ContainerPort == n })
}

func hasArgPrefix(args []string, prefix string) bool {
	return slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, prefix) })
}

func TestEnrollPortOnlyWithEnrollCA(t *testing.T) {
	check := func(t *testing.T, objs []runtime.Object, want bool) {
		t.Helper()
		d := one[*appsv1.Deployment](t, objs)
		c := agentContainer(t, d)
		svc := one[*corev1.Service](t, objs)
		svcEnroll := slices.ContainsFunc(svc.Spec.Ports, func(p corev1.ServicePort) bool { return p.Name == "enroll" && p.Port == 9443 })
		vol := slices.ContainsFunc(d.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
			return v.Secret != nil && v.Secret.SecretName == "kp-enroll"
		})
		got := map[string]bool{
			"container port": hasPort(c.Ports, "enroll", 9443),
			"service port":   svcEnroll,
			"ca cert arg":    hasArgPrefix(c.Args, "--enroll-ca-cert=/etc/kube-pulse/enroll-ca/tls.crt"),
			"ca key arg":     hasArgPrefix(c.Args, "--enroll-ca-key=/etc/kube-pulse/enroll-ca/tls.key"),
			"volume":         vol,
		}
		for k, g := range got {
			if g != want {
				t.Errorf("%s present=%v, want %v", k, g, want)
			}
		}
		if !hasPort(c.Ports, "pulse", 9090) {
			t.Error("pulse port 9090 must always be present")
		}
	}
	t.Run("without", func(t *testing.T) { check(t, render(t, minimalValues()), false) })
	t.Run("with", func(t *testing.T) {
		check(t, render(t, with(minimalValues(), "enrollCA", map[string]any{"secretName": "kp-enroll"})), true)
	})
}

func TestImageDigestWins(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	v := minimalValues()
	v["image"] = map[string]any{"repository": "ghcr.io/x/kube-pulse", "tag": "v9", "digest": digest}
	if img := agentContainer(t, one[*appsv1.Deployment](t, render(t, v))).Image; img != "ghcr.io/x/kube-pulse@"+digest {
		t.Errorf("image = %q, want digest reference", img)
	}
	v["image"] = map[string]any{"repository": "ghcr.io/x/kube-pulse", "tag": "v9"}
	if img := agentContainer(t, one[*appsv1.Deployment](t, render(t, v))).Image; img != "ghcr.io/x/kube-pulse:v9" {
		t.Errorf("image = %q, want tag reference", img)
	}
}

func TestIssuersConfigMap(t *testing.T) {
	objs := render(t, minimalValues())
	cm := one[*corev1.ConfigMap](t, objs)
	var parsed struct {
		Issuers []map[string]any `json:"issuers"`
	}
	if err := yaml.Unmarshal([]byte(cm.Data["issuers.yaml"]), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Issuers) != 1 || parsed.Issuers[0]["url"] != "https://sso.example.org/realms/ops" || parsed.Issuers[0]["audience"] != "kube-pulse" {
		t.Errorf("issuers.yaml = %q", cm.Data["issuers.yaml"])
	}
	if c := agentContainer(t, one[*appsv1.Deployment](t, objs)); !slices.Contains(c.Args, "--oidc-config=/etc/kube-pulse/oidc/issuers.yaml") {
		t.Errorf("args %v must point --oidc-config at the mounted ConfigMap", c.Args)
	}

	v := minimalValues()
	delete(v, "issuers")
	if _, stderr, err := template(t, v); err == nil || !strings.Contains(stderr, "issuers") {
		t.Errorf("rendering without issuers must fail naming issuers; err=%v stderr=%s", err, stderr)
	}
}

func TestRequiredSecretsEnforced(t *testing.T) {
	for _, key := range []string{"tls", "clientCA"} {
		v := minimalValues()
		delete(v, key)
		if _, stderr, err := template(t, v); err == nil || !strings.Contains(stderr, key+".secretName") {
			t.Errorf("rendering without %s must fail naming %s.secretName; err=%v stderr=%s", key, key, err, stderr)
		}
	}
}

func TestPDBAndReplicas(t *testing.T) {
	objs := render(t, minimalValues())
	d := one[*appsv1.Deployment](t, objs)
	if d.Spec.Replicas == nil || *d.Spec.Replicas != 2 {
		t.Errorf("replicas = %v, want 2", d.Spec.Replicas)
	}
	pdb := one[*policyv1.PodDisruptionBudget](t, objs)
	if pdb.Spec.MinAvailable == nil || pdb.Spec.MinAvailable.IntValue() != 1 {
		t.Errorf("pdb minAvailable = %v, want 1", pdb.Spec.MinAvailable)
	}
	for k, v := range pdb.Spec.Selector.MatchLabels {
		if d.Spec.Selector.MatchLabels[k] != v {
			t.Errorf("pdb selector %s=%s does not match deployment", k, v)
		}
	}
	if len(pdb.Spec.Selector.MatchLabels) == 0 {
		t.Error("pdb selector empty")
	}
}

func TestServiceTrafficPolicy(t *testing.T) {
	svc := one[*corev1.Service](t, render(t, minimalValues()))
	if svc.Spec.Type != corev1.ServiceTypeClusterIP || svc.Spec.ExternalTrafficPolicy != "" {
		t.Errorf("default service must be ClusterIP without externalTrafficPolicy, got %s/%s", svc.Spec.Type, svc.Spec.ExternalTrafficPolicy)
	}
	v := with(minimalValues(), "service", map[string]any{"type": "LoadBalancer"})
	svc = one[*corev1.Service](t, render(t, v))
	if svc.Spec.ExternalTrafficPolicy != corev1.ServiceExternalTrafficPolicyLocal {
		t.Errorf("LoadBalancer must default to externalTrafficPolicy Local (per-IP limits), got %q", svc.Spec.ExternalTrafficPolicy)
	}
}

func portNums(ports []networkingv1.NetworkPolicyPort) []string {
	var res []string
	for _, p := range ports {
		proto := "TCP"
		if p.Protocol != nil {
			proto = string(*p.Protocol)
		}
		res = append(res, proto+"/"+p.Port.String())
	}
	slices.Sort(res)
	return res
}

func TestNetworkPolicyRestrictsTraffic(t *testing.T) {
	check := func(t *testing.T, enroll bool) {
		v := minimalValues()
		v["networkPolicy"] = map[string]any{
			"apiServerCIDRs": []any{"10.0.0.1/32"}, "apiServerPort": 6443,
			"idpCIDRs": []any{"192.168.65.254/32"}, "idpPorts": []any{8443},
		}
		wantIn := []string{"TCP/9090"}
		if enroll {
			v["enrollCA"] = map[string]any{"secretName": "kp-enroll"}
			wantIn = []string{"TCP/9090", "TCP/9443"}
		}
		objs := render(t, v)
		np := one[*networkingv1.NetworkPolicy](t, objs)
		d := one[*appsv1.Deployment](t, objs)
		for k, val := range np.Spec.PodSelector.MatchLabels {
			if d.Spec.Template.Labels[k] != val {
				t.Errorf("podSelector %s=%s does not select the agent", k, val)
			}
		}
		if !slices.Equal(np.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}) {
			t.Errorf("policyTypes = %v, want Ingress+Egress", np.Spec.PolicyTypes)
		}
		if len(np.Spec.Ingress) != 1 || !slices.Equal(portNums(np.Spec.Ingress[0].Ports), wantIn) {
			t.Errorf("ingress = %+v, want one rule with ports %v", np.Spec.Ingress, wantIn)
		}
		if len(np.Spec.Egress) != 3 {
			t.Fatalf("want 3 egress rules (dns, api server, idp), got %d: %+v", len(np.Spec.Egress), np.Spec.Egress)
		}
		dns, api, idp := np.Spec.Egress[0], np.Spec.Egress[1], np.Spec.Egress[2]
		if !slices.Equal(portNums(dns.Ports), []string{"TCP/53", "UDP/53"}) || len(dns.To) != 1 || dns.To[0].NamespaceSelector == nil ||
			dns.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" ||
			dns.To[0].PodSelector == nil || dns.To[0].PodSelector.MatchLabels["k8s-app"] != "kube-dns" {
			t.Errorf("dns egress = %+v", dns)
		}
		if !slices.Equal(portNums(api.Ports), []string{"TCP/6443"}) || len(api.To) != 1 || api.To[0].IPBlock == nil || api.To[0].IPBlock.CIDR != "10.0.0.1/32" {
			t.Errorf("api server egress = %+v", api)
		}
		if !slices.Equal(portNums(idp.Ports), []string{"TCP/8443"}) || len(idp.To) != 1 || idp.To[0].IPBlock == nil || idp.To[0].IPBlock.CIDR != "192.168.65.254/32" {
			t.Errorf("idp egress = %+v", idp)
		}
	}
	t.Run("pulse only", func(t *testing.T) { check(t, false) })
	t.Run("with enrollment", func(t *testing.T) { check(t, true) })
}

// Verhalten: Auf Gardener lauscht CoreDNS auf 8053 (Service 53 → targetPort
// 8053); NetworkPolicy prüft nach der Umsetzung den Zielport. Mit
// dnsPorts [53, 8053] muss die DNS-Regel beide Ports für UDP und TCP öffnen.
func TestNetworkPolicyDNSPorts(t *testing.T) {
	v := minimalValues()
	v["networkPolicy"] = map[string]any{
		"apiServerCIDRs": []any{"10.0.0.1/32"},
		"dnsPorts":       []any{53, 8053},
	}
	np := one[*networkingv1.NetworkPolicy](t, render(t, v))
	want := []string{"TCP/53", "TCP/8053", "UDP/53", "UDP/8053"}
	if got := portNums(np.Spec.Egress[0].Ports); !slices.Equal(got, want) {
		t.Errorf("dns egress ports = %v, want %v", got, want)
	}
}

func TestNetworkPolicyRequiresAPIServer(t *testing.T) {
	v := minimalValues()
	delete(v, "networkPolicy")
	if _, stderr, err := template(t, v); err == nil || !strings.Contains(stderr, "networkPolicy.apiServerCIDRs") {
		t.Errorf("enabled network policy without API server must fail naming networkPolicy.apiServerCIDRs; err=%v stderr=%s", err, stderr)
	}
}

func TestNetworkPolicyDisabled(t *testing.T) {
	v := with(minimalValues(), "networkPolicy", map[string]any{"enabled": false})
	if np := find[*networkingv1.NetworkPolicy](render(t, v)); len(np) != 0 {
		t.Errorf("disabled network policy rendered %d objects", len(np))
	}
}

// An egress rule without "to" allows every destination; an empty idpCIDRs
// list must therefore drop the rule instead of rendering it open.
func TestNetworkPolicyNoOpenEgress(t *testing.T) {
	np := one[*networkingv1.NetworkPolicy](t, render(t, minimalValues()))
	if len(np.Spec.Egress) != 2 {
		t.Errorf("without idpCIDRs want 2 egress rules (dns, api server), got %d", len(np.Spec.Egress))
	}
	for i, r := range np.Spec.Egress {
		if len(r.To) == 0 {
			t.Errorf("egress rule %d has no destination (allows all): %+v", i, r)
		}
	}
}

// Verhalten: Die DPoP-Regel je Issuer landet in issuers.yaml; ohne Angabe
// fehlt das Feld (der Agent verlangt dann DPoP), ein ungültiger Wert bricht
// das Rendern mit Hinweis auf dpop ab.
func TestIssuersDPoP(t *testing.T) {
	v := minimalValues()
	v["issuers"] = []any{
		map[string]any{"name": "keycloak", "url": "https://sso.example.org/realms/ops", "audience": "kube-pulse"},
		map[string]any{"name": "zitadel", "url": "https://zitadel.example.org", "audience": "123", "dpop": "optional"},
		map[string]any{"name": "kc2", "url": "https://sso2.example.org", "audience": "kube-pulse", "dpop": "required"},
	}
	cm := one[*corev1.ConfigMap](t, render(t, v))
	var parsed struct {
		Issuers []map[string]any `json:"issuers"`
	}
	if err := yaml.Unmarshal([]byte(cm.Data["issuers.yaml"]), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Issuers) != 3 {
		t.Fatalf("issuers.yaml = %q", cm.Data["issuers.yaml"])
	}
	if _, ok := parsed.Issuers[0]["dpop"]; ok || parsed.Issuers[1]["dpop"] != "optional" || parsed.Issuers[2]["dpop"] != "required" {
		t.Errorf("dpop not rendered as configured: %q", cm.Data["issuers.yaml"])
	}

	v["issuers"] = []any{map[string]any{"name": "keycloak", "url": "https://sso.example.org", "audience": "kube-pulse", "dpop": "maybe"}}
	if _, stderr, err := template(t, v); err == nil || !strings.Contains(stderr, "dpop") {
		t.Errorf("dpop: maybe must fail naming dpop; err=%v stderr=%s", err, stderr)
	}
}

// Verhalten: Jede Replika kennt ihren Namespace und den Selector ihrer
// Geschwister, um die Abdeckung des Verlaufs ehrlich zu melden.
func TestPeerDiscoveryWiring(t *testing.T) {
	d := one[*appsv1.Deployment](t, render(t, minimalValues()))
	c := agentContainer(t, d)
	var found bool
	for _, e := range c.Env {
		if e.Name == "POD_NAMESPACE" && e.ValueFrom != nil && e.ValueFrom.FieldRef != nil &&
			e.ValueFrom.FieldRef.FieldPath == "metadata.namespace" {
			found = true
		}
	}
	if !found {
		t.Error("POD_NAMESPACE from fieldRef metadata.namespace missing")
	}
	if !hasArgPrefix(c.Args, "--peer-selector=app.kubernetes.io/name=kube-pulse,app.kubernetes.io/instance=t") {
		t.Errorf("peer selector arg missing: %v", c.Args)
	}
}

func pushValues() map[string]any {
	v := minimalValues()
	v["push"] = map[string]any{"enabled": true, "secretName": "kube-pulse-push"}
	v["networkPolicy"] = map[string]any{
		"apiServerCIDRs": []any{"10.0.0.1/32"},
		"relayCIDRs":     []any{"192.0.2.10/32"},
	}
	return v
}

func hasEnv(c corev1.Container, name string) bool {
	return slices.ContainsFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == name })
}

// Verhalten: Ohne push.enabled bleibt der Agent offline: kein Schlüssel-Volume,
// keine Push-Einstellungen, keine zusätzliche Egress-Regel (auch nicht auf 443
// außer dem IdP).
func TestPushOffByDefault(t *testing.T) {
	v := minimalValues()
	v["networkPolicy"] = map[string]any{
		"apiServerCIDRs": []any{"10.0.0.1/32"},
		"idpCIDRs":       []any{"192.168.65.254/32"},
	}
	objs := render(t, v)
	d := one[*appsv1.Deployment](t, objs)
	c := agentContainer(t, d)
	if slices.ContainsFunc(d.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == "push" }) {
		t.Error("volume push must not exist when push is off")
	}
	if hasEnv(c, "KUBE_PULSE_PUSH_KEY_FILE") || hasArgPrefix(c.Args, "--relay-url") || hasArgPrefix(c.Args, "--push-key-file") {
		t.Errorf("push settings must be absent: env=%v args=%v", c.Env, c.Args)
	}
	np := one[*networkingv1.NetworkPolicy](t, objs)
	if len(np.Spec.Egress) != 3 {
		t.Fatalf("want 3 egress rules (dns, api server, idp), got %d", len(np.Spec.Egress))
	}
	for _, r := range np.Spec.Egress[:2] {
		if slices.Contains(portNums(r.Ports), "TCP/443") {
			t.Errorf("unexpected 443 egress: %+v", r)
		}
	}
}

// pushSecretCommand passes the push key through stdin, so it does not show up
// in the process list. It names the namespace of the release: in any other
// namespace the agent would not find the secret.
const pushSecretCommand = `openssl rand -hex 32 | tr -d '\n' | kubectl -n kube-pulse create secret generic kube-pulse-push --from-file=push_key=/dev/stdin`

// Every hint in the chart on how to create the push secret uses the command
// that keeps the key out of the process list and names the namespace.
func TestPushSecretHints(t *testing.T) {
	chart := os.DirFS("kube-pulse")
	for _, name := range []string{"values.yaml", "templates/NOTES.txt", "README.md", "README.de.md"} {
		b, err := fs.ReadFile(chart, name)
		if err != nil {
			t.Fatal(err)
		}
		want := pushSecretCommand
		if name == "templates/NOTES.txt" { // filled in by Helm
			want = strings.Replace(want, "-n kube-pulse ", "-n {{ .Release.Namespace }} ", 1)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s must contain %q", name, want)
		}
		if strings.Contains(string(b), "--from-literal=push_key") {
			t.Errorf("%s passes the push key as an argument", name)
		}
	}
}

// Verhalten: push.enabled ohne push.secretName bricht das Rendern ab; die
// Meldung nennt push.secretName und den Befehl zum Anlegen des Secrets.
func TestPushRequiresSecretName(t *testing.T) {
	v := pushValues()
	v["push"] = map[string]any{"enabled": true}
	// Not the documented namespace: the message must name that of the release.
	_, stderr, err := templateIn(t, "monitoring", v)
	if err == nil {
		t.Fatal("push.enabled without secretName must fail")
	}
	for _, want := range []string{
		"push.secretName",
		strings.Replace(pushSecretCommand, "-n kube-pulse ", "-n monitoring ", 1),
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("error must contain %q, got: %s", want, stderr)
		}
	}
}

// Verhalten: Der Push-Schlüssel kommt als Datei aus dem Betreiber-Secret,
// nur lesbar; Agent bekommt Dateipfad und Relay-URL.
func TestPushMountsSecretReadOnly(t *testing.T) {
	d := one[*appsv1.Deployment](t, render(t, pushValues()))
	c := agentContainer(t, d)
	var vol *corev1.Volume
	for i := range d.Spec.Template.Spec.Volumes {
		if d.Spec.Template.Spec.Volumes[i].Name == "push" {
			vol = &d.Spec.Template.Spec.Volumes[i]
		}
	}
	if vol == nil || vol.Secret == nil || vol.Secret.SecretName != "kube-pulse-push" ||
		len(vol.Secret.Items) != 1 || vol.Secret.Items[0].Key != "push_key" || vol.Secret.Items[0].Path != "push_key" {
		t.Fatalf("volume push must project only push_key of kube-pulse-push: %+v", vol)
	}
	if vol.Secret.DefaultMode == nil || *vol.Secret.DefaultMode != 0o440 {
		t.Errorf("defaultMode = %v, want 0440 (fsGroup reads)", vol.Secret.DefaultMode)
	}
	mounted := slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.Name == "push" && m.MountPath == "/etc/kube-pulse/push" && m.ReadOnly
	})
	if !mounted {
		t.Errorf("push must be mounted read-only at /etc/kube-pulse/push: %+v", c.VolumeMounts)
	}
	envOK := slices.ContainsFunc(c.Env, func(e corev1.EnvVar) bool {
		return e.Name == "KUBE_PULSE_PUSH_KEY_FILE" && e.Value == "/etc/kube-pulse/push/push_key"
	})
	if !envOK {
		t.Errorf("env KUBE_PULSE_PUSH_KEY_FILE missing: %+v", c.Env)
	}
	if !slices.Contains(c.Args, "--relay-url=https://api.kube-puls.bockelbrink.net") {
		t.Errorf("--relay-url missing: %v", c.Args)
	}
	if s := find[*corev1.Secret](render(t, pushValues())); len(s) != 0 {
		t.Errorf("chart must not render secrets, got %d", len(s))
	}
}

// Verhalten: Mit NetworkPolicy darf der Agent nur die relayCIDRs auf 443
// erreichen; fehlen sie, bricht das Rendern mit Hinweis auf dig ab.
func TestPushEgressOnlyRelayCIDRs(t *testing.T) {
	np := one[*networkingv1.NetworkPolicy](t, render(t, pushValues()))
	if len(np.Spec.Egress) != 3 {
		t.Fatalf("want 3 egress rules (dns, api server, relay), got %d: %+v", len(np.Spec.Egress), np.Spec.Egress)
	}
	relay := np.Spec.Egress[2]
	if !slices.Equal(portNums(relay.Ports), []string{"TCP/443"}) || len(relay.To) != 1 ||
		relay.To[0].IPBlock == nil || relay.To[0].IPBlock.CIDR != "192.0.2.10/32" {
		t.Errorf("relay egress = %+v", relay)
	}

	v := pushValues()
	v["networkPolicy"] = map[string]any{"apiServerCIDRs": []any{"10.0.0.1/32"}}
	if _, stderr, err := template(t, v); err == nil || !strings.Contains(stderr, "networkPolicy.relayCIDRs") ||
		!strings.Contains(stderr, "dig +short api.kube-puls.bockelbrink.net") {
		t.Errorf("missing relayCIDRs must fail with dig hint; err=%v stderr=%s", err, stderr)
	}

	// Ohne NetworkPolicy genügt das Secret.
	v = pushValues()
	v["networkPolicy"] = map[string]any{"enabled": false}
	render(t, v)
}

// Verhalten: Die Relay-URL kommt unverändert beim Agent an, auch mit Zeichen,
// die YAML sonst umdeutet (`#` nach Leerzeichen, `: `).
func TestPushRelayURLQuoted(t *testing.T) {
	for _, u := range []string{
		"https://relay.example/a#b",
		"https://relay.example/a #b",
		"https://relay.example/a: b",
	} {
		v := pushValues()
		v["push"].(map[string]any)["relayURL"] = u
		c := agentContainer(t, one[*appsv1.Deployment](t, render(t, v)))
		if !slices.Contains(c.Args, "--relay-url="+u) {
			t.Errorf("relayURL %q did not round-trip: %v", u, c.Args)
		}
	}
}

// Verhalten: Der dig-Hinweis nennt den Host aus push.relayURL, nicht einen
// fest eingetragenen.
func TestPushDigHintUsesRelayHost(t *testing.T) {
	v := pushValues()
	v["push"].(map[string]any)["relayURL"] = "https://relay.example.org:8443/base"
	v["networkPolicy"] = map[string]any{"apiServerCIDRs": []any{"10.0.0.1/32"}}
	_, stderr, err := template(t, v)
	if err == nil || !strings.Contains(stderr, "dig +short relay.example.org)") || strings.Contains(stderr, "kube-puls.bockelbrink.net") {
		t.Errorf("dig hint must use the relayURL host; err=%v stderr=%s", err, stderr)
	}
}

// ---- Einladungen: CRDs, Rechte und Schalter ----

func inviteValues() map[string]any {
	v := minimalValues()
	v["enrollCA"] = map[string]any{"secretName": "kp-enroll"}
	v["invite"] = map[string]any{"enabled": true}
	return v
}

// namespacedRules sammelt die Regeln aller Roles im Release-Namespace als
// Menge "gruppe/ressource:verb".
func namespacedRules(objs []runtime.Object) map[string]bool {
	set := map[string]bool{}
	for _, r := range find[*rbacv1.Role](objs) {
		if r.Namespace != "kube-pulse" {
			continue
		}
		for _, rule := range r.Rules {
			for _, g := range rule.APIGroups {
				for _, res := range rule.Resources {
					for _, verb := range rule.Verbs {
						set[g+"/"+res+":"+verb] = true
					}
				}
			}
		}
	}
	return set
}

func keysWithResourcePrefix(set map[string]bool, prefix string) []string {
	var res []string
	for k := range set {
		if strings.HasPrefix(strings.SplitN(k, "/", 2)[1], prefix) {
			res = append(res, k)
		}
	}
	slices.Sort(res)
	return res
}

// Verhalten: Ohne invite.enabled bekommt der Agent keinerlei Recht auf
// Einladungen, weder in einer Role noch in einer ClusterRole.
func TestInviteDisabledRendersNoInviteRole(t *testing.T) {
	objs := render(t, minimalValues())
	if got := keysWithResourcePrefix(namespacedRules(objs), "invitations"); len(got) != 0 {
		t.Errorf("invite off: no role may grant rights on invitations, got %v", got)
	}
	for _, cr := range find[*rbacv1.ClusterRole](objs) {
		for _, rule := range cr.Rules {
			if slices.Contains(rule.Resources, "invitations") || slices.Contains(rule.Resources, "invitations/status") {
				t.Errorf("invite off: clusterrole %s grants invitations: %+v", cr.Name, rule)
			}
		}
	}
}

// Verhalten: Mit invite.enabled darf der Agent im Release-Namespace
// Einladungen lesen und nur deren Status schreiben (update) - nichts sonst.
func TestInviteEnabledRole(t *testing.T) {
	objs := render(t, inviteValues())
	got := keysWithResourcePrefix(namespacedRules(objs), "invitations")
	want := []string{
		"kubepulse.io/invitations/status:update", // sorted: "/" < ":"
		"kubepulse.io/invitations:get",
		"kubepulse.io/invitations:list",
		"kubepulse.io/invitations:watch",
	}
	if !slices.Equal(got, want) {
		t.Errorf("invitation rights = %v, want exactly %v", got, want)
	}
	for _, cr := range find[*rbacv1.ClusterRole](objs) {
		for _, rule := range cr.Rules {
			if slices.Contains(rule.Resources, "invitations") || slices.Contains(rule.Resources, "invitations/status") {
				t.Errorf("invitations must be granted by a namespaced Role, not clusterrole %s", cr.Name)
			}
		}
	}
	sa := one[*corev1.ServiceAccount](t, objs)
	var roleNames []string
	for _, r := range find[*rbacv1.Role](objs) {
		if r.Namespace == "kube-pulse" {
			roleNames = append(roleNames, r.Name)
		}
	}
	bound := slices.ContainsFunc(find[*rbacv1.RoleBinding](objs), func(rb *rbacv1.RoleBinding) bool {
		return rb.Namespace == "kube-pulse" && rb.RoleRef.Kind == "Role" && slices.Contains(roleNames, rb.RoleRef.Name) &&
			len(rb.Subjects) == 1 && rb.Subjects[0].Kind == "ServiceAccount" &&
			rb.Subjects[0].Name == sa.Name && rb.Subjects[0].Namespace == "kube-pulse"
	})
	if !bound {
		t.Errorf("a RoleBinding must bind the invitation role to service account %s only", sa.Name)
	}
}

// Verhalten: Einladungen brauchen die Anmelde-CA; invite.enabled ohne
// enrollCA.secretName bricht das Rendern mit Hinweis darauf ab.
func TestInviteRequiresEnrollCA(t *testing.T) {
	v := inviteValues()
	delete(v, "enrollCA")
	_, stderr, err := template(t, v)
	if err == nil || !strings.Contains(stderr, "enrollCA.secretName") {
		t.Errorf("invite.enabled without enrollCA must fail naming enrollCA.secretName; err=%v stderr=%s", err, stderr)
	}
}

// Verhalten: Eine leere Issuer-Liste ist nur mit Einladungen erlaubt; ohne
// Einladungen bleibt sie ein Fehler, der issuers nennt.
func TestNoIssuersAllowedOnlyWithInvite(t *testing.T) {
	t.Run("with invite", func(t *testing.T) {
		v := inviteValues()
		delete(v, "issuers")
		if _, stderr, err := template(t, v); err != nil {
			t.Errorf("invite.enabled without issuers must render: %v\n%s", err, stderr)
		}
	})
	t.Run("without invite", func(t *testing.T) {
		v := minimalValues()
		delete(v, "issuers")
		if _, stderr, err := template(t, v); err == nil || !strings.Contains(stderr, "issuers") {
			t.Errorf("no issuers and no invite must fail naming issuers; err=%v stderr=%s", err, stderr)
		}
	})
}

// Verhalten: Das Leserecht auf Widerrufe gehört immer zum Chart, auch ohne
// invite.enabled; schreiben darf der Agent sie nie.
func TestRevocationReadAlwaysPresent(t *testing.T) {
	got := keysWithResourcePrefix(namespacedRules(render(t, minimalValues())), "revocations")
	want := []string{
		"kubepulse.io/revocations:get",
		"kubepulse.io/revocations:list",
		"kubepulse.io/revocations:watch",
	}
	if !slices.Equal(got, want) {
		t.Errorf("revocation rights = %v, want exactly %v", got, want)
	}
}

// Verhalten: Mit invite.enabled gibt es die ClusterRole kube-pulse-viewer,
// die genau "get" auf pulses der Gruppe kubepulse.io erlaubt.
func TestViewerClusterRole(t *testing.T) {
	var viewer *rbacv1.ClusterRole
	for _, cr := range find[*rbacv1.ClusterRole](render(t, inviteValues())) {
		if cr.Name == "kube-pulse-viewer" {
			viewer = cr
		}
	}
	if viewer == nil {
		t.Fatal("clusterrole kube-pulse-viewer missing")
	}
	want := []rbacv1.PolicyRule{{APIGroups: []string{"kubepulse.io"}, Resources: []string{"pulses"}, Verbs: []string{"get"}}}
	if len(viewer.Rules) != 1 || !slices.Equal(viewer.Rules[0].APIGroups, want[0].APIGroups) ||
		!slices.Equal(viewer.Rules[0].Resources, want[0].Resources) || !slices.Equal(viewer.Rules[0].Verbs, want[0].Verbs) ||
		len(viewer.Rules[0].ResourceNames) != 0 {
		t.Errorf("viewer rules = %+v, want %+v", viewer.Rules, want)
	}
}

func digMap(m map[string]any, path ...string) map[string]any {
	for _, p := range path {
		next, _ := m[p].(map[string]any)
		if next == nil {
			return nil
		}
		m = next
	}
	return m
}

func firstVersion(t *testing.T, spec map[string]any, plural string) map[string]any {
	t.Helper()
	versions, _ := spec["versions"].([]any)
	if len(versions) == 0 {
		t.Fatalf("%s: no versions", plural)
	}
	ver, _ := versions[0].(map[string]any)
	return ver
}

// Verhalten: Beide CRDs liegen unter crds/, gehören zur Gruppe kubepulse.io,
// sind namespaced; Einladungen haben eine Status-Subresource und prüfen den
// Personennamen per Regex.
func TestCRDsDeclareGroupScopeAndValidation(t *testing.T) {
	const personRegex = `^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`
	for _, plural := range []string{"invitations", "revocations"} {
		raw, err := os.ReadFile(filepath.Join(chartDir, "crds", plural+".kubepulse.io.yaml"))
		if err != nil {
			t.Errorf("%s: %v", plural, err)
			continue
		}
		var crd map[string]any
		if err := yaml.Unmarshal(raw, &crd); err != nil {
			t.Errorf("%s: %v", plural, err)
			continue
		}
		spec := digMap(crd, "spec")
		if spec["group"] != "kubepulse.io" || spec["scope"] != "Namespaced" || digMap(spec, "names")["plural"] != plural {
			t.Errorf("%s: want group kubepulse.io, scope Namespaced, plural %s; got %v/%v", plural, plural, spec["group"], spec["scope"])
		}
		if plural == "revocations" {
			ver := firstVersion(t, spec, plural)
			props := digMap(ver, "schema", "openAPIV3Schema", "properties", "spec")
			if got := digMap(props, "properties", "serial")["pattern"]; got != "^[0-9a-f]+$" {
				t.Errorf("revocations: spec.serial pattern = %v, want ^[0-9a-f]+$", got)
			}
			if req, _ := props["required"].([]any); !slices.Equal(req, []any{"serial", "expiresAt"}) {
				t.Errorf("revocations: spec.required = %v, want [serial expiresAt]", req)
			}
		}
		if plural != "invitations" {
			continue
		}
		ver := firstVersion(t, spec, plural)
		if digMap(ver, "subresources")["status"] == nil {
			t.Error("invitations: status subresource missing")
		}
		person := digMap(ver, "schema", "openAPIV3Schema", "properties", "spec", "properties", "person")
		if got := digMap(ver, "schema", "openAPIV3Schema", "properties", "spec", "properties", "codeHash")["pattern"]; got != "^[0-9a-f]{64}$" {
			t.Errorf("invitations: spec.codeHash pattern = %v, want ^[0-9a-f]{64}$", got)
		}
		if person["pattern"] != personRegex {
			t.Errorf("invitations: spec.person pattern = %v, want %s", person["pattern"], personRegex)
		}
	}
}

// Verhalten: Mit invite.enabled startet der Agent mit --invites, ohne nicht.
func TestInvitesFlagFollowsSwitch(t *testing.T) {
	on := agentContainer(t, one[*appsv1.Deployment](t, render(t, inviteValues())))
	if !slices.Contains(on.Args, "--invites") {
		t.Errorf("invite on: --invites missing: %v", on.Args)
	}
	off := agentContainer(t, one[*appsv1.Deployment](t, render(t, minimalValues())))
	if slices.Contains(off.Args, "--invites") {
		t.Errorf("invite off: --invites must be absent: %v", off.Args)
	}
}

// Verhalten: Ohne invite.enabled gibt es keine ClusterRole kube-pulse-viewer.
func TestViewerClusterRoleAbsentWithoutInvite(t *testing.T) {
	for _, cr := range find[*rbacv1.ClusterRole](render(t, minimalValues())) {
		if cr.Name == "kube-pulse-viewer" {
			t.Error("invite off: clusterrole kube-pulse-viewer must not be rendered")
		}
	}
}

// Verhalten: `invite: null` in den Werten (z. B. im Betreiber-Overlay) verhält
// sich wie ausgeschaltet und bricht das Rendern nicht ab.
func TestInviteNullRendersLikeOff(t *testing.T) {
	v := with(minimalValues(), "invite", nil)
	objs := render(t, v)
	if c := agentContainer(t, one[*appsv1.Deployment](t, objs)); slices.Contains(c.Args, "--invites") {
		t.Errorf("invite null: --invites must be absent: %v", c.Args)
	}
	if got := keysWithResourcePrefix(namespacedRules(objs), "invitations"); len(got) != 0 {
		t.Errorf("invite null: no invitation rights expected, got %v", got)
	}
}

// Verhalten: Mit metrics.enabled=false bekommt der Agent kein Recht auf die
// Messwerte und liest sie nicht. Ein unklarer Wert bricht den Render ab,
// statt das Recht stillschweigend zu vergeben.
func TestNodeMetricsSwitch(t *testing.T) {
	off := render(t, with(minimalValues(), "metrics", map[string]any{"enabled": false}))
	for _, r := range one[*rbacv1.ClusterRole](t, off).Rules {
		if slices.Contains(r.APIGroups, "metrics.k8s.io") {
			t.Errorf("metrics rule must be absent: %+v", r)
		}
	}
	if args := agentContainer(t, one[*appsv1.Deployment](t, off)).Args; !slices.Contains(args, "--node-metrics=false") {
		t.Errorf("args must switch node metrics off: %v", args)
	}
	on := render(t, minimalValues())
	if args := agentContainer(t, one[*appsv1.Deployment](t, on)).Args; hasArgPrefix(args, "--node-metrics") {
		t.Errorf("default must not pass the flag: %v", args)
	}
	for name, v := range map[string]any{"scalar false": false, "string": map[string]any{"enabled": "false"}} {
		if _, _, err := template(t, with(minimalValues(), "metrics", v)); err == nil {
			t.Errorf("%s: render must fail", name)
		}
	}
}

// Verhalten: podDetails.images=false lässt die Image-Namen weg; ein unklarer
// Wert bricht den Render ab, statt die Namen stillschweigend zu schicken.
func TestHideImagesSwitch(t *testing.T) {
	off := render(t, with(minimalValues(), "podDetails", map[string]any{"images": false}))
	if args := agentContainer(t, one[*appsv1.Deployment](t, off)).Args; !slices.Contains(args, "--hide-images") {
		t.Errorf("args must hide images: %v", args)
	}
	on := render(t, minimalValues())
	if args := agentContainer(t, one[*appsv1.Deployment](t, on)).Args; slices.Contains(args, "--hide-images") {
		t.Errorf("default must show images: %v", args)
	}
	for name, v := range map[string]any{"scalar false": false, "string": map[string]any{"images": "false"}} {
		if _, _, err := template(t, with(minimalValues(), "podDetails", v)); err == nil {
			t.Errorf("%s: render must fail", name)
		}
	}
}

// Verhalten: Ohne proxyProtocol.trustedCIDRs liest der Agent nie eine
// PROXY-Zeile (kein Argument); mit der Liste bekommt er genau diese Netze.
func TestProxyProtocolOffByDefault(t *testing.T) {
	c := agentContainer(t, one[*appsv1.Deployment](t, render(t, minimalValues())))
	if hasArgPrefix(c.Args, "--proxy-protocol-from") {
		t.Errorf("PROXY protocol must be off by default: %v", c.Args)
	}
}

func TestProxyProtocolTrustedCIDRs(t *testing.T) {
	v := with(minimalValues(), "proxyProtocol", map[string]any{"trustedCIDRs": []any{"10.244.0.0/16", "fd00:10::/48"}})
	c := agentContainer(t, one[*appsv1.Deployment](t, render(t, v)))
	if !slices.Contains(c.Args, "--proxy-protocol-from=10.244.0.0/16,fd00:10::/48") {
		t.Errorf("want --proxy-protocol-from with both networks, got %v", c.Args)
	}
}

// certRoles liefert die Roles der Zertifikatsprüfung nach Namespace.
func certRoles(t *testing.T, objs []runtime.Object) map[string]*rbacv1.Role {
	t.Helper()
	out := map[string]*rbacv1.Role{}
	for _, r := range find[*rbacv1.Role](objs) {
		if strings.HasSuffix(r.Name, "-certs") {
			out[r.Namespace] = r
		}
	}
	return out
}

// Verhalten: Für die Zertifikatsprüfung darf der Agent genau das lesen, was
// nötig ist: Listen der Webhooks und APIServices (ClusterRole), die
// EndpointSlices in default und die eine ConfigMap in kube-system (je als Role).
// Nichts schreibt, nichts liest Secrets.
func TestCertificateRBACExact(t *testing.T) {
	objs := render(t, minimalValues())
	roles := certRoles(t, objs)
	if len(roles) != 2 {
		t.Fatalf("want 2 certificate roles (default, kube-system), got %d: %+v", len(roles), roles)
	}
	check := func(ns string, want rbacv1.PolicyRule) {
		r := roles[ns]
		if r == nil {
			t.Fatalf("no certificate role in %s", ns)
		}
		if len(r.Rules) != 1 {
			t.Fatalf("%s: want 1 rule, got %+v", ns, r.Rules)
		}
		g := r.Rules[0]
		if !slices.Equal(g.APIGroups, want.APIGroups) || !slices.Equal(g.Resources, want.Resources) ||
			!slices.Equal(g.Verbs, want.Verbs) || !slices.Equal(g.ResourceNames, want.ResourceNames) {
			t.Errorf("%s: got %+v, want %+v", ns, g, want)
		}
	}
	check("default", rbacv1.PolicyRule{APIGroups: []string{"discovery.k8s.io"}, Resources: []string{"endpointslices"}, Verbs: []string{"list"}})
	check("kube-system", rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get"},
		ResourceNames: []string{"extension-apiserver-authentication"}})

	sa := one[*corev1.ServiceAccount](t, objs)
	bound := map[string]bool{}
	for _, b := range find[*rbacv1.RoleBinding](objs) {
		role := roles[b.Namespace]
		if role == nil || b.RoleRef.Kind != "Role" || b.RoleRef.Name != role.Name {
			continue
		}
		if len(b.Subjects) != 1 || b.Subjects[0].Kind != "ServiceAccount" || b.Subjects[0].Name != sa.Name || b.Subjects[0].Namespace != "kube-pulse" {
			t.Errorf("binding in %s must bind only the agent service account: %+v", b.Namespace, b.Subjects)
		}
		bound[b.Namespace] = true
	}
	if !bound["default"] || !bound["kube-system"] {
		t.Errorf("both certificate roles need a binding: %v", bound)
	}
	for _, r := range find[*rbacv1.Role](objs) {
		for _, rule := range r.Rules {
			if slices.Contains(rule.Resources, "secrets") {
				t.Errorf("role %s/%s must not touch secrets", r.Namespace, r.Name)
			}
		}
	}
	for _, cr := range find[*rbacv1.ClusterRole](objs) {
		for _, rule := range cr.Rules {
			if slices.Contains(rule.Resources, "secrets") {
				t.Errorf("clusterrole %s must not touch secrets", cr.Name)
			}
		}
	}
}

func kubeletEnv(t *testing.T, objs []runtime.Object) string {
	t.Helper()
	c := agentContainer(t, one[*appsv1.Deployment](t, objs))
	for _, e := range c.Env {
		if e.Name == "KUBE_PULSE_KUBELET_CERTS" {
			return e.Value
		}
	}
	t.Fatal("KUBE_PULSE_KUBELET_CERTS missing")
	return ""
}

func kubeletRules(np *networkingv1.NetworkPolicy, port string) []networkingv1.NetworkPolicyEgressRule {
	var out []networkingv1.NetworkPolicyEgressRule
	for _, r := range np.Spec.Egress {
		if slices.Contains(portNums(r.Ports), port) {
			out = append(out, r)
		}
	}
	return out
}

// Verhalten: Schalter aus: Der Agent liest keine Kubelets und bekommt keine
// Egress-Regel zu den Nodes, auch wenn nodeCIDRs gesetzt sind.
func TestKubeletCertsSwitchOff(t *testing.T) {
	v := minimalValues()
	v["certificates"] = map[string]any{"kubelet": false}
	v["networkPolicy"] = map[string]any{"apiServerCIDRs": []any{"10.0.0.1/32"}, "nodeCIDRs": []any{"10.1.0.0/24"}}
	objs := render(t, v)
	if got := kubeletEnv(t, objs); got != "off" {
		t.Errorf("env = %q, want off", got)
	}
	if r := kubeletRules(one[*networkingv1.NetworkPolicy](t, objs), "TCP/10250"); len(r) != 0 {
		t.Errorf("no kubelet egress rule expected: %+v", r)
	}
}

// Verhalten: Mit NetworkPolicy, aber ohne nodeCIDRs rendert der Chart ohne
// Fehler, es gibt keine Regel zu den Nodes, und der Agent weiß, dass er sie
// nicht erreichen darf (no-egress).
func TestKubeletCertsNoEgressWithoutNodeCIDRs(t *testing.T) {
	objs := render(t, minimalValues())
	if got := kubeletEnv(t, objs); got != "no-egress" {
		t.Errorf("env = %q, want no-egress", got)
	}
	np := one[*networkingv1.NetworkPolicy](t, objs)
	if r := kubeletRules(np, "TCP/10250"); len(r) != 0 {
		t.Errorf("no kubelet egress rule expected: %+v", r)
	}
	for i, r := range np.Spec.Egress {
		if len(r.To) == 0 {
			t.Errorf("egress rule %d has no destination: %+v", i, r)
		}
	}
}

// Verhalten: Mit nodeCIDRs gibt es eine Regel nur zu diesen Adressen auf dem
// Kubelet-Port, und der Agent liest die Kubelets (on).
func TestKubeletCertsNodeCIDRsOpenEgress(t *testing.T) {
	v := minimalValues()
	v["networkPolicy"] = map[string]any{"apiServerCIDRs": []any{"10.0.0.1/32"}, "nodeCIDRs": []any{"10.1.0.0/24", "10.2.0.0/24"}}
	objs := render(t, v)
	if got := kubeletEnv(t, objs); got != "on" {
		t.Errorf("env = %q, want on", got)
	}
	rules := kubeletRules(one[*networkingv1.NetworkPolicy](t, objs), "TCP/10250")
	if len(rules) != 1 || len(rules[0].To) != 2 || rules[0].To[0].IPBlock == nil || rules[0].To[0].IPBlock.CIDR != "10.1.0.0/24" ||
		rules[0].To[1].IPBlock == nil || rules[0].To[1].IPBlock.CIDR != "10.2.0.0/24" {
		t.Errorf("kubelet egress = %+v", rules)
	}
	v["networkPolicy"].(map[string]any)["kubeletPort"] = 10251
	np := one[*networkingv1.NetworkPolicy](t, render(t, v))
	if r := kubeletRules(np, "TCP/10251"); len(r) != 1 {
		t.Errorf("kubeletPort must be honored: %+v", np.Spec.Egress)
	}
}

// Verhalten: Ohne NetworkPolicy ist nichts gesperrt: on.
func TestKubeletCertsOnWithoutNetworkPolicy(t *testing.T) {
	v := with(minimalValues(), "networkPolicy", map[string]any{"enabled": false})
	if got := kubeletEnv(t, render(t, v)); got != "on" {
		t.Errorf("env = %q, want on", got)
	}
}
