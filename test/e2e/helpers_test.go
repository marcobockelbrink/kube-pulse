//go:build e2e

package e2e

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func oidcClient(caFile string) (*http.Client, error) {
	pemData, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, errors.New("no CA")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}, nil
}

// dockerLabContext is the only cluster the e2e tests may write to.
const dockerLabContext = "admin@docker-lab"

// dockerLabConfig loads the docker-lab context from kubeconfig, ignoring
// the file's current context (which may be a shared cluster).
// It refuses an API server that is not on 127.0.0.1/localhost, so no e2e test
// can write to a remote cluster, whatever the kubeconfig says.
func dockerLabConfig(kubeconfig string) (*rest.Config, error) {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfig},
		&clientcmd.ConfigOverrides{CurrentContext: dockerLabContext}).ClientConfig()
	if err != nil {
		return nil, err
	}
	if u, err := url.Parse(cfg.Host); err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return nil, fmt.Errorf("refusing: API server %q of %s is not on 127.0.0.1/localhost", cfg.Host, dockerLabContext)
	}
	return cfg, nil
}

// dockerLabKubeconfig writes a copy of kubeconfig pinned to docker-lab (0600,
// in the test's temp dir) for components that use the current context.
func dockerLabKubeconfig(t *testing.T, kubeconfig string) string {
	t.Helper()
	raw, err := clientcmd.LoadFromFile(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := raw.Contexts[dockerLabContext]; !ok {
		t.Fatalf("kubeconfig has no context %s", dockerLabContext)
	}
	raw.CurrentContext = dockerLabContext
	out := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*raw, out); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(out, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}
