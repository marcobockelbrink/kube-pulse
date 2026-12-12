//go:build integration

package auth

// Integration test against a real API server (SubjectAccessReview + RBAC on
// the virtual resource kubepulse.io/pulses). Runs only with
//
//	KUBE_PULSE_IT_KUBECONFIG=<path> go test -tags integration ./internal/auth/
//
// and never falls back to the current kubectl context. Use a throwaway test
// cluster (e.g. docker-lab), never a shared one.

import (
	"context"
	"errors"
	"os"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

func TestSARAgainstRealCluster(t *testing.T) {
	path := os.Getenv("KUBE_PULSE_IT_KUBECONFIG")
	if path == "" {
		t.Skip("KUBE_PULSE_IT_KUBECONFIG not set")
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const name = "kube-pulse-it-viewer"
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"kubepulse.io"}, Resources: []string{"pulses"}, Verbs: []string{"get"}}}}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: name},
		Subjects: []rbacv1.Subject{{Kind: "Group", APIGroup: "rbac.authorization.k8s.io", Name: "kc:it-viewers"}}}
	if _, err := cs.RbacV1().ClusterRoles().Create(ctx, role, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.RbacV1().ClusterRoles().Delete(context.Background(), name, metav1.DeleteOptions{}) })
	if _, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, binding, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cs.RbacV1().ClusterRoleBindings().Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	a := NewSARAuthorizer(cs)
	if err := a.Allowed(ctx, TokenIdentity{Issuer: "kc", Subject: "u-1", Groups: []string{"it-viewers"}}.Principal()); err != nil {
		t.Fatalf("member of kc:it-viewers must be allowed: %v", err)
	}
	if err := a.Allowed(ctx, TokenIdentity{Issuer: "kc", Subject: "u-2", Groups: []string{"other"}}.Principal()); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("non-member must be denied, got %v", err)
	}
	// same group name from another issuer must not match (prefix separates IdPs)
	if err := a.Allowed(ctx, TokenIdentity{Issuer: "zitadel", Subject: "u-1", Groups: []string{"it-viewers"}}.Principal()); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("group of another issuer must be denied, got %v", err)
	}
}
