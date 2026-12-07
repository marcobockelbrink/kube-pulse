//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

// The e2e tests create cluster-wide RBAC. They must only ever talk to
// docker-lab, even if the kubeconfig's current context is another cluster.
func TestRestConfigRequiresDockerLab(t *testing.T) {
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	const foreign = `apiVersion: v1
kind: Config
clusters: [{name: staging, cluster: {server: "https://staging.example.org"}}, {name: lab, cluster: {server: "https://127.0.0.1:58801"}}]
users: [{name: u, user: {}}]
contexts: [{name: staging, context: {cluster: staging, user: u}}, {name: admin@docker-lab, context: {cluster: lab, user: u}}]
current-context: staging
`
	if err := os.WriteFile(kc, []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := dockerLabConfig(kc)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "https://127.0.0.1:58801" {
		t.Errorf("host = %q, want docker-lab even though current-context is staging", cfg.Host)
	}

	const noLab = `apiVersion: v1
kind: Config
clusters: [{name: staging, cluster: {server: "https://staging.example.org"}}]
users: [{name: u, user: {}}]
contexts: [{name: staging, context: {cluster: staging, user: u}}]
current-context: staging
`
	if err := os.WriteFile(kc, []byte(noLab), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerLabConfig(kc); err == nil {
		t.Error("kubeconfig without admin@docker-lab must be rejected")
	}
}
