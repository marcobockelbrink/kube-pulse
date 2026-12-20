//go:build e2e

package e2e

// Core certificate expiry end to end: a certs.Reader reads docker-lab as a
// ServiceAccount that holds exactly the chart's RBAC (rendered with helm,
// including templates/role-certs.yaml), and must find the cluster CA, the
// API server and the kubelets with plausible expiry dates, without being
// able to read Secrets:
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig with context admin@docker-lab> \
//	go test -count=1 -tags e2e -run TestCert -v ./test/e2e/
//
// The test creates a temporary namespace, a ServiceAccount, a ClusterRole/
// Binding and the two certificate Roles/RoleBindings (in default and
// kube-system, named after the namespace); everything is deleted at the end.
// Needs helm in PATH.
//
// To really read the kubelets and API servers, run it inside the docker-lab
// Docker network (10.5.0.x), with the chart RBAC rendered on the host first
// (the golang image has no helm), the Go module cache mounted read-only and
// no toolchain download:
//
//	helm template t deploy/helm/kube-pulse --namespace kube-pulse \
//	  -f <values with tls/clientCA/issuers/networkPolicy.apiServerCIDRs> \
//	  --show-only templates/clusterrole.yaml --show-only templates/role-invite.yaml \
//	  --show-only templates/role-certs.yaml > /tmp/kp-rbac.yaml
//	docker run --rm --network docker-lab -v "$PWD":/src:ro -w /src \
//	  -v "$(go env GOMODCACHE)":/go/pkg/mod:ro \
//	  -v ~/kube-pulse-dev/docker-lab.kubeconfig:/kc:ro -v /tmp/kp-rbac.yaml:/rbac.yaml:ro \
//	  -e GOTOOLCHAIN=local -e GOPROXY=off \
//	  -e KUBE_PULSE_E2E_KUBECONFIG=/kc -e KUBE_PULSE_E2E_RBAC_YAML=/rbac.yaml \
//	  -e KUBE_PULSE_E2E_API=https://10.5.0.2:6443 \
//	  golang:1.26.12 go test -count=1 -tags e2e ./test/e2e/ -run TestCert -v
//
// With KUBE_PULSE_E2E_API set, a kubelet or apiserver reading that fails is an
// error, not a skip.
//
// Caveat: the nodes' InternalIPs and the API server's EndpointSlice address
// live in Docker's network. From a Mac host they are usually not reachable;
// then the kubelet and apiserver readings of the Reader fail with a dial
// error, and the test skips exactly those checks (with the errors in the
// log) instead of faking them.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"

	"github.com/kubemobadmin/kube-pulse/internal/certs"
)

func TestCertReadEndToEnd(t *testing.T) {
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	chartRole, _, certRoles := chartRBACWithCerts(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	// Inside the docker-lab network the host-mapped address is wrong: use the
	// control plane's own address (same CA; its certificate must name that IP).
	inNetwork := false
	if api := os.Getenv("KUBE_PULSE_E2E_API"); api != "" {
		restCfg.Host = api
		inNetwork = true
	}
	cs := kubernetes.NewForConfigOrDie(restCfg)

	var rb [4]byte
	if _, err := rand.Read(rb[:]); err != nil {
		t.Fatal(err)
	}
	ns := "kube-pulse-e2e-certs-" + hex.EncodeToString(rb[:])
	const sa = "kube-pulse"
	bg := context.Background()
	if _, err := cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.CoreV1().Namespaces().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.CoreV1().ServiceAccounts(ns).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: sa}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	subjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa, Namespace: ns}}
	roleRef := func(kind string) rbacv1.RoleRef {
		return rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: kind, Name: ns}
	}
	if _, err := cs.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ns}, Rules: chartRole.Rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoles().Delete(bg, ns, metav1.DeleteOptions{}) })
	if _, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ns},
		RoleRef: roleRef("ClusterRole"), Subjects: subjects}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoleBindings().Delete(bg, ns, metav1.DeleteOptions{}) })
	// the two small certificate Roles live in default and kube-system
	for roleNS, role := range certRoles {
		if _, err := cs.RbacV1().Roles(roleNS).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: ns}, Rules: role.Rules}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		roleNS := roleNS
		t.Cleanup(func() { _ = cs.RbacV1().Roles(roleNS).Delete(bg, ns, metav1.DeleteOptions{}) })
		if _, err := cs.RbacV1().RoleBindings(roleNS).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ns},
			RoleRef: roleRef("Role"), Subjects: subjects}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.RbacV1().RoleBindings(roleNS).Delete(bg, ns, metav1.DeleteOptions{}) })
	}

	// a client that is that ServiceAccount (token, no admin credentials)
	tok, err := cs.CoreV1().ServiceAccounts(ns).CreateToken(ctx, sa,
		&authRequest, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	saCfg := rest.AnonymousClientConfig(restCfg)
	saCfg.BearerToken = tok.Status.Token
	asSA := kubernetes.NewForConfigOrDie(saCfg)
	dyn := dynamic.NewForConfigOrDie(saCfg)
	waitFor(ctx, t, "certificate RBAC in effect for the ServiceAccount", 30*time.Second, func() bool {
		_, err := asSA.DiscoveryV1().EndpointSlices("default").List(ctx, metav1.ListOptions{Limit: 1})
		if err != nil {
			return false
		}
		_, err = asSA.CoreV1().ConfigMaps("kube-system").Get(ctx, "extension-apiserver-authentication", metav1.GetOptions{})
		return err == nil
	})

	// the ServiceAccount cannot read Secrets, anywhere
	for _, secretNS := range []string{metav1.NamespaceAll, "kube-system", "default"} {
		_, err := asSA.CoreV1().Secrets(secretNS).List(ctx, metav1.ListOptions{})
		if err == nil || !isForbidden(err) {
			t.Errorf("list secrets in %q as the agent: want Forbidden, got %v", secretNS, err)
		}
	}
	if _, err := asSA.CoreV1().Secrets("kube-system").Get(ctx, "any", metav1.GetOptions{}); err == nil || !isForbidden(err) {
		t.Errorf("get secret as the agent: want Forbidden, got %v", err)
	}
	review, err := asSA.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{Verb: "get", Resource: "secrets", Namespace: "kube-system"}}},
		metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if review.Status.Allowed {
		t.Errorf("SelfSubjectAccessReview: the agent may get secrets: %+v", review.Status)
	}

	nodes, err := asSA.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil || len(nodes.Items) == 0 {
		t.Fatalf("nodes as the agent: %d, %v", len(nodes.Items), err)
	}
	serverName := restCfg.TLSClientConfig.ServerName
	if serverName == "" {
		if u, err := url.Parse(restCfg.Host); err == nil {
			serverName = u.Hostname()
		}
	}
	r := certs.Reader{
		CS: asSA, Dynamic: dyn, CAData: restCfg.CAData, ServerName: serverName, APIPort: "6443",
		Dial: certs.TLSDial(5 * time.Second), Kubelets: certs.KubeletOn,
	}
	readings, present, _ := r.Read(ctx, nodes.Items, nil)
	for _, rd := range readings {
		t.Logf("reading %s/%s: %d certs, err %v", rd.Source.Kind, rd.Source.Name, len(rd.Certs), rd.Err)
	}

	plausible := func(rd certs.Reading) bool {
		if rd.Err != nil || len(rd.Certs) == 0 {
			return false
		}
		now := time.Now()
		for _, c := range rd.Certs {
			if !c.NotAfter.After(now) || c.NotAfter.After(now.AddDate(20, 0, 0)) {
				t.Errorf("%s/%s: implausible NotAfter %s", rd.Source.Kind, rd.Source.Name, c.NotAfter)
				return false
			}
		}
		return true
	}
	// per kind: the readings that worked, and the dial errors of those that did not
	type outcome struct {
		ok   int
		errs []string
	}
	got := map[string]*outcome{}
	for _, rd := range readings {
		o := got[rd.Source.Kind]
		if o == nil {
			o = &outcome{}
			got[rd.Source.Kind] = o
		}
		if plausible(rd) {
			o.ok++
		} else if rd.Err != nil {
			o.errs = append(o.errs, rd.Source.Name+": "+rd.Err.Error())
		}
	}

	if o := got[certs.KindClusterCA]; o == nil || o.ok == 0 {
		t.Errorf("no plausible cluster-ca reading: %v", readings)
	}
	for _, n := range nodes.Items {
		if !present[certs.Source{Kind: certs.KindKubelet, Name: n.Name}] {
			t.Errorf("kubelet %s not present", n.Name)
		}
	}
	for _, kind := range []string{certs.KindAPIServer, certs.KindKubelet} {
		o := got[kind]
		if o == nil {
			t.Errorf("no %s reading at all", kind)
			continue
		}
		if o.ok == 0 && inNetwork {
			t.Errorf("%s: no reading worked from inside the docker-lab network: %s", kind, strings.Join(o.errs, "; "))
			continue
		}
		if inNetwork {
			// From inside the network every reading must work, not just one.
			if len(o.errs) != 0 {
				t.Errorf("%s: %d readings failed from inside the docker-lab network: %s", kind, len(o.errs), strings.Join(o.errs, "; "))
			}
			if kind == certs.KindKubelet && o.ok != len(nodes.Items) {
				t.Errorf("kubelet: %d plausible readings for %d nodes", o.ok, len(nodes.Items))
			}
		}
		if o.ok == 0 {
			// the Docker network is not routable from here: say so, do not fake it
			t.Logf("SKIPPED %s: no reading reachable from this host: %s", kind, strings.Join(o.errs, "; "))
			t.Run(kind, func(t *testing.T) { t.Skipf("%s not reachable from this host: %s", kind, strings.Join(o.errs, "; ")) })
			continue
		}
		t.Logf("VERIFIED %s: %d plausible readings (%d unreachable)", kind, o.ok, len(o.errs))
	}
	// The Docker-network address of the API server is not routable from here,
	// but the host-mapped address of the same API server is: read its
	// certificate with the same dialer, so at least the dial and parse path
	// meets a real API server certificate. This is not the Reader's own
	// apiserver reading and is logged as such.
	if u, err := url.Parse(restCfg.Host); err == nil && u.Host != "" {
		chain, err := certs.TLSDial(5*time.Second)(ctx, u.Host, serverName)
		if err != nil || len(chain) == 0 {
			t.Errorf("TLSDial %s (configured API server address): %v", u.Host, err)
		} else if na := chain[0].NotAfter; !na.After(time.Now()) || na.After(time.Now().AddDate(20, 0, 0)) {
			t.Errorf("configured API server address certificate: implausible NotAfter %s", na)
		} else {
			t.Logf("VERIFIED TLSDial on configured API server address %s: NotAfter %s", u.Host, na.Format(time.RFC3339))
		}
	}
	// the ConfigMap and the webhook/APIService bundles came through the chart's RBAC
	if o := got[certs.KindClientCA]; o == nil || o.ok == 0 {
		t.Errorf("no client-ca reading from the extension-apiserver-authentication ConfigMap")
	}
}

func isForbidden(err error) bool {
	return apierrors.IsForbidden(err)
}

// authRequest asks for a one hour token for the ServiceAccount.
var authRequest = authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: ptr.To(int64(3600))}}
