//go:build e2e

package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/cli"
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

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	grantViewers(ctx, t, kubernetes.NewForConfigOrDie(restCfg))
	enrollFlow(ctx, t, certs, pulseAddr, enrollAddr, alicePW, bobPW)
}

// TestEnrollRejectsTokenBoundToOtherKey checks the DPoP binding at the
// deployed agent: alice logs in with key A (token cnf.jkt = A), then enrolls
// a CSR for key B with that token. The agent (dpop: required) must refuse
// with PermissionDenied "token not bound to device key" – a stolen token is
// useless without the key it is bound to. Same environment as
// TestDeployedAgent; alice is a viewer, so RBAC alone would allow it.
func TestEnrollRejectsTokenBoundToOtherKey(t *testing.T) {
	enrollAddr := env(t, "KUBE_PULSE_E2E_ENROLL_ADDR")
	kubeconfig := env(t, "KUBE_PULSE_E2E_KUBECONFIG")
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	alicePW := env(t, "KUBE_PULSE_E2E_ALICE_PASSWORD")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	grantViewers(ctx, t, kubernetes.NewForConfigOrDie(restCfg))

	login, _, enrollTLS := keycloakLogin(ctx, t, certs)
	keyA, keyB := &cli.Store{Dir: filepath.Join(t.TempDir(), "a")}, &cli.Store{Dir: filepath.Join(t.TempDir(), "b")}
	aliceTok := login("alice", alicePW, keyA)

	// control first: the token works with its own key (retry while the RBAC
	// grant propagates, so the check below cannot hit an RBAC denial)
	if err := enrollWithRetry(ctx, keyA, enrollAddr, enrollTLS, aliceTok); err != nil {
		t.Fatalf("token with its own key: %v", err)
	}
	_, err = cli.Enroll(ctx, keyB, enrollAddr, enrollTLS, aliceTok, "")
	if status.Code(err) != codes.PermissionDenied || !strings.Contains(status.Convert(err).Message(), "not bound to device key") {
		t.Fatalf("token bound to key A + CSR for key B: want PermissionDenied \"token not bound to device key\", got %v", err)
	}
}

// TestDeployedAgentStatus checks that a crash-looping pod turns the deployed
// agent's traffic light yellow and that it returns to green once the pod is
// gone. Same environment as TestDeployedAgent; the cluster must not be yellow
// or red when the test starts.
func TestDeployedAgentStatus(t *testing.T) {
	pulseAddr, enrollAddr := env(t, "KUBE_PULSE_E2E_PULSE_ADDR"), env(t, "KUBE_PULSE_E2E_ENROLL_ADDR")
	kubeconfig := env(t, "KUBE_PULSE_E2E_KUBECONFIG")
	certs := env(t, "KUBE_PULSE_E2E_CERTS")
	alicePW := env(t, "KUBE_PULSE_E2E_ALICE_PASSWORD")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	restCfg, err := dockerLabConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	cs := kubernetes.NewForConfigOrDie(restCfg)
	grantViewers(ctx, t, cs)

	login, serverCA, enrollTLS := keycloakLogin(ctx, t, certs)
	aliceTok, pulseTLS := enrollAlice(ctx, t, login, serverCA, enrollTLS, filepath.Join(t.TempDir(), "alice"), enrollAddr, alicePW)

	// poll reads pulses until ok accepts one; on timeout it fails with the last pulse.
	poll := func(what string, timeout time.Duration, ok func(*kubepulsev1.Pulse) bool) *kubepulsev1.Pulse {
		t.Helper()
		var last *kubepulsev1.Pulse
		var lastErr error
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			p, err := cli.GetPulse(ctx, pulseAddr, pulseTLS, aliceTok)
			if err == nil {
				last = p
				if ok(p) {
					return p
				}
			} else {
				lastErr = err
			}
			time.Sleep(2 * time.Second)
		}
		if last == nil {
			t.Fatalf("%s: no pulse within %s: %v", what, timeout, lastErr)
		}
		t.Fatalf("%s: not reached within %s; last pulse: status=%s crashing_pods=%v pods_crashing=%d reasons=%s; last poll error: %v",
			what, timeout, last.GetStatus(), last.GetCrashingPods(), last.GetPodsCrashing(), cli.FormatPulse(last), lastErr)
		return nil
	}

	// precondition: the cluster is not already yellow or red before we break
	// something (an agent that sets no status at all is caught below).
	pre := poll("precondition: cluster not yellow/red", 90*time.Second, func(p *kubepulsev1.Pulse) bool {
		return p.GetStatus() != kubepulsev1.Status_STATUS_YELLOW && p.GetStatus() != kubepulsev1.Status_STATUS_RED
	})

	const ns, name = "kube-pulse-e2e", "crasher"
	createdNS := false
	if _, err := cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns,
		Labels: map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}}}, metav1.CreateOptions{}); err == nil {
		createdNS = true
	} else if !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_ = cs.CoreV1().Pods(ns).Delete(bg, name, metav1.DeleteOptions{GracePeriodSeconds: ptr.To(int64(0))})
		if createdNS {
			_ = cs.CoreV1().Namespaces().Delete(bg, ns, metav1.DeleteOptions{})
		}
	})
	_, err = cs.CoreV1().Pods(ns).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyAlways,
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(int64(65532)),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
			Containers: []corev1.Container{{
				Name: "crasher", Image: "busybox:1.37", Command: []string{"false"},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false),
					Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			}},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// wait until Kubernetes itself reports CrashLoopBackOff
	crashDeadline := time.Now().Add(3 * time.Minute)
	for {
		pod, err := cs.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err == nil && len(pod.Status.ContainerStatuses) > 0 {
			if w := pod.Status.ContainerStatuses[0].State.Waiting; w != nil && w.Reason == "CrashLoopBackOff" {
				break
			}
		}
		if time.Now().After(crashDeadline) {
			t.Fatalf("pod %s/%s did not reach CrashLoopBackOff within 3m", ns, name)
		}
		time.Sleep(2 * time.Second)
	}

	// the agent must turn yellow and name the pod
	poll("yellow with crasher listed", 90*time.Second, func(p *kubepulsev1.Pulse) bool {
		if p.GetStatus() != kubepulsev1.Status_STATUS_YELLOW {
			return false
		}
		for _, c := range p.GetCrashingPods() {
			if c.GetNamespace() == ns && c.GetName() == name {
				return true
			}
		}
		return false
	})

	// remove the pod: back to green
	if err := cs.CoreV1().Pods(ns).Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: ptr.To(int64(0))}); err != nil {
		t.Fatal(err)
	}
	poll("green after pod deleted", 3*time.Minute, func(p *kubepulsev1.Pulse) bool {
		return p.GetStatus() == kubepulsev1.Status_STATUS_GREEN
	})

	// the history of the replica (the port-forward pins one pod) holds both
	// changes since the precondition pulse (agent clock): green→yellow naming
	// the crasher, then yellow→green
	var events []*kubepulsev1.PulseEvent
	var lastErr error
	found := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && !found; time.Sleep(2 * time.Second) {
		resp, err := cli.ListEvents(ctx, pulseAddr, pulseTLS, aliceTok, pre.GetTimestamp().AsTime())
		if err != nil {
			lastErr = err
			continue
		}
		events = resp.GetEvents() // newest first
		found = hasChanges(events, ns, name)
	}
	if !found {
		t.Fatalf("ListEvents misses green→yellow (with %s/%s) followed by yellow→green; events=%v; last error: %v", ns, name, events, lastErr)
	}
}

// hasChanges reports whether events (newest first) contain a green→yellow
// change naming the pod ns/name and a later yellow→green change.
func hasChanges(events []*kubepulsev1.PulseEvent, ns, name string) bool {
	green := -1
	for i, e := range events {
		switch {
		case green < 0 && e.GetFrom() == kubepulsev1.Status_STATUS_YELLOW && e.GetTo() == kubepulsev1.Status_STATUS_GREEN:
			green = i
		case green >= 0 && e.GetFrom() == kubepulsev1.Status_STATUS_GREEN && e.GetTo() == kubepulsev1.Status_STATUS_YELLOW:
			for _, c := range e.GetCrashingPods() {
				if c.GetNamespace() == ns && c.GetName() == name {
					return len(e.GetId()) == 32 && e.GetTime().AsTime().Before(events[green].GetTime().AsTime())
				}
			}
		}
	}
	return false
}
