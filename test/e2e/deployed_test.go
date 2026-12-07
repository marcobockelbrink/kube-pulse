//go:build e2e

package e2e

import (
	"context"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// TestDeployedAgent runs the enrollment flow against the agent deployed by
// hack/dev/docker-lab.sh, reached through `docker-lab.sh forward`:
//
//	KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
//	KUBE_PULSE_E2E_KUBECONFIG=… KUBE_PULSE_E2E_CERTS=… \
//	KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… \
//	go test -tags e2e -run TestDeployedAgent ./test/e2e/
//
// KUBE_PULSE_E2E_CERTS must be the directory the deployment's secrets came from.
func TestDeployedAgent(t *testing.T) {
	pulseAddr, enrollAddr := env(t, "KUBE_PULSE_E2E_PULSE_ADDR"), env(t, "KUBE_PULSE_E2E_ENROLL_ADDR")
	kubeconfig := env(t, "KUBE_PULSE_E2E_KUBECONFIG")
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	alicePW, bobPW := env(t, "KUBE_PULSE_E2E_ALICE_PASSWORD"), env(t, "KUBE_PULSE_E2E_BOB_PASSWORD")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	restCfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	grantViewers(ctx, t, kubernetes.NewForConfigOrDie(restCfg))
	enrollFlow(ctx, t, certs, pulseAddr, enrollAddr, alicePW, bobPW)
}
