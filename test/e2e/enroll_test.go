//go:build e2e

// Package e2e runs the full device enrollment flow against a real Keycloak
// (hack/dev/keycloak) and a real Kubernetes API server (docker-lab):
//
//	KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig with context admin@docker-lab> \
//	KUBE_PULSE_E2E_CERTS=<dir from hack/dev-certs.sh> \
//	KUBE_PULSE_E2E_ALICE_PASSWORD=... KUBE_PULSE_E2E_BOB_PASSWORD=... \
//	go test -tags e2e ./test/e2e/
//
// The invitation tests (invite_test.go) need no passwords; their run is
// described at the top of that file and in docs/security-grpc.md.
//
// Never point it at a shared cluster: it creates a ClusterRole/Binding.
package e2e

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/agent"
	"github.com/kubemobadmin/kube-pulse/internal/cli"
	"github.com/kubemobadmin/kube-pulse/internal/config"
)

// issuerURL is the dev Keycloak realm. host.docker.internal resolves to the
// Mac (via /etc/hosts) and, from pods in docker-lab, to the Docker host, so
// the CLI and an in-cluster agent see the same issuer.
func issuerURL() string {
	if v := os.Getenv("KUBE_PULSE_E2E_ISSUER"); v != "" {
		return v
	}
	return "https://host.docker.internal:8443/realms/kube-pulse"
}

func env(t *testing.T, k string) string {
	v := os.Getenv(k)
	if v == "" {
		t.Skipf("%s not set", k)
	}
	return v
}

// formBrowser logs in at the Keycloak login form like a person would.
func formBrowser(t *testing.T, client *http.Client, user, password string) func(string) error {
	return func(authURL string) error {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Transport: client.Transport, Jar: jar, Timeout: 20 * time.Second}
		resp, err := c.Get(authURL)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		m := regexp.MustCompile(`action="([^"]+)"`).FindSubmatch(body)
		if m == nil {
			return errors.New("login form not found")
		}
		action := strings.ReplaceAll(string(m[1]), "&amp;", "&")
		resp, err = c.PostForm(action, url.Values{"username": {user}, "password": {password}})
		if err != nil {
			return err
		}
		return resp.Body.Close() // redirect to the CLI's loopback callback was followed
	}
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestEnrollmentEndToEnd(t *testing.T) {
	kubeconfig := dockerLabKubeconfig(t, env(t, "KUBE_PULSE_E2E_KUBECONFIG"))
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	alicePW, bobPW := env(t, "KUBE_PULSE_E2E_ALICE_PASSWORD"), env(t, "KUBE_PULSE_E2E_BOB_PASSWORD")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	grantViewers(ctx, t, kubernetes.NewForConfigOrDie(restCfg))

	// agent with real Keycloak and real API server
	work := t.TempDir()
	issuers := filepath.Join(work, "issuers.yaml")
	if err := os.WriteFile(issuers, []byte(fmt.Sprintf("issuers:\n  - name: keycloak\n    url: %s\n    audience: kube-pulse\n", issuerURL())), 0o600); err != nil {
		t.Fatal(err)
	}
	pulseAddr, enrollAddr := freeAddr(t), freeAddr(t)
	cfg := config.Config{LogLevel: "warn", PulseInterval: time.Second, Kubeconfig: kubeconfig, GRPCAddr: pulseAddr, Lang: "en",
		TLSCert: filepath.Join(certs, "tls.crt"), TLSKey: filepath.Join(certs, "tls.key"), ClientCA: filepath.Join(certs, "ca.crt"),
		OIDCConfig: issuers, MaxConnsPerIP: 64, EnrollAddr: enrollAddr, EnrollRatePerIP: 30,
		EnrollCACert: filepath.Join(certs, "enroll-ca.crt"), EnrollCAKey: filepath.Join(certs, "enroll-ca.key"),
		OIDCCA: filepath.Join(certs, "server-ca.crt")}
	a, err := agent.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	agentDone := make(chan error, 1)
	go func() { agentDone <- a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-agentDone })

	enrollFlow(ctx, t, certs, pulseAddr, enrollAddr, alicePW, bobPW)
}

// grantViewers lets the Keycloak group /kube-pulse-viewers read the pulse for
// the duration of the test.
func grantViewers(ctx context.Context, t *testing.T, cs kubernetes.Interface) {
	t.Helper()
	name := "kube-pulse-e2e-viewer"
	_, err := cs.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"kubepulse.io"}, Resources: []string{"pulses"}, Verbs: []string{"get"}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoles().Delete(context.Background(), name, metav1.DeleteOptions{}) })
	_, err = cs.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: name},
		Subjects: []rbacv1.Subject{{Kind: "Group", APIGroup: "rbac.authorization.k8s.io", Name: "keycloak:/kube-pulse-viewers"}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cs.RbacV1().ClusterRoleBindings().Delete(context.Background(), name, metav1.DeleteOptions{})
	})
}

// enrollFlow runs the person-facing flow against an agent: alice logs in
// freshly, enrolls a device and reads a pulse with nodes from the real
// cluster; bob (not in the group) is denied, and alice's device with bob's
// token fails the binding.
func enrollFlow(ctx context.Context, t *testing.T, certs, pulseAddr, enrollAddr, alicePW, bobPW string) {
	t.Helper()
	work := t.TempDir()
	login, serverCA, enrollTLS := keycloakLogin(ctx, t, certs)

	// 1) alice: fresh login -> enroll -> read pulse
	aliceTok, pulseTLS := enrollAlice(ctx, t, login, serverCA, enrollTLS, filepath.Join(work, "alice"), enrollAddr, alicePW)
	var p interface{ GetNodesTotal() int32 }
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		pp, err := cli.GetPulse(ctx, pulseAddr, pulseTLS, aliceTok)
		if err == nil {
			p = pp
			break
		}
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("alice get pulse: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if p == nil || p.GetNodesTotal() == 0 {
		t.Fatalf("alice did not get a pulse from the real cluster: %v", p)
	}

	// 2) bob (not in the group): enrollment is denied by RBAC
	bobStore := &cli.Store{Dir: filepath.Join(work, "bob")}
	bobTok := login("bob", bobPW, bobStore)
	if _, err := cli.Enroll(ctx, bobStore, enrollAddr, enrollTLS, bobTok, ""); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("bob enroll: expected PermissionDenied, got %v", err)
	}

	// 3) alice's device + bob's token: binding fails
	if _, err := cli.GetPulse(ctx, pulseAddr, pulseTLS, bobTok); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("alice device + bob token: expected PermissionDenied, got %v", err)
	}
}

// keycloakLogin returns a fresh-login function for dev Keycloak users (the
// token is DPoP-bound to the device key of st), the server CA path and the
// TLS config for the enrollment endpoint.
func keycloakLogin(ctx context.Context, t *testing.T, certs string) (login func(user, pw string, st *cli.Store) string, serverCA string, enrollTLS *tls.Config) {
	t.Helper()
	serverCA = filepath.Join(certs, "server-ca.crt")
	httpClient, err := oidcClient(serverCA)
	if err != nil {
		t.Fatal(err)
	}
	login = func(user, pw string, st *cli.Store) string {
		key, err := st.Key()
		if err != nil {
			t.Fatal(err)
		}
		tok, err := cli.Login(ctx, cli.LoginConfig{Issuer: issuerURL(), ClientID: "kube-pulse", Fresh: true, Key: key,
			HTTPClient: httpClient, OpenBrowser: formBrowser(t, httpClient, user, pw)})
		if err != nil {
			t.Fatalf("login %s: %v", user, err)
		}
		return tok.AccessToken
	}
	enrollTLS, _ = cli.ServerTLS(serverCA, "localhost", nil)
	return login, serverCA, enrollTLS
}

// enrollAlice logs alice in, enrolls a device into storeDir and returns her
// access token and the mutual-TLS config for the pulse endpoint.
func enrollAlice(ctx context.Context, t *testing.T, login func(user, pw string, st *cli.Store) string, serverCA string, enrollTLS *tls.Config, storeDir, enrollAddr, alicePW string) (string, *tls.Config) {
	t.Helper()
	aliceStore := &cli.Store{Dir: storeDir}
	aliceTok := login("alice", alicePW, aliceStore)
	if err := enrollWithRetry(ctx, aliceStore, enrollAddr, enrollTLS, aliceTok); err != nil {
		t.Fatalf("alice enroll: %v", err)
	}
	dev, err := aliceStore.LoadDevice()
	if err != nil {
		t.Fatal(err)
	}
	pulseTLS, _ := cli.ServerTLS(serverCA, "localhost", &dev)
	return aliceTok, pulseTLS
}

// enrollWithRetry enrolls st's key, retrying for up to 30 s while the agent
// is not reachable yet or the fresh RBAC grant has not propagated.
func enrollWithRetry(ctx context.Context, st *cli.Store, enrollAddr string, enrollTLS *tls.Config, tok string) error {
	var err error
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, err = cli.Enroll(ctx, st, enrollAddr, enrollTLS, tok, ""); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}
