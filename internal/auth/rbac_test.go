package auth

import (
	"context"
	"errors"
	"testing"

	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func sarClient(t *testing.T, allowed bool, apiErr error, seen *authzv1.SubjectAccessReviewSpec) *fake.Clientset {
	t.Helper()
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "subjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if apiErr != nil {
			return true, nil, apiErr
		}
		sar := a.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		if seen != nil {
			*seen = sar.Spec
		}
		sar.Status.Allowed = allowed
		return true, sar, nil
	})
	return cs
}

var testIdentity = TokenIdentity{Issuer: "kc", Subject: "u-1", Username: "marco", Groups: []string{"kube-pulse-viewers"}}

func TestSARAllowed(t *testing.T) {
	var spec authzv1.SubjectAccessReviewSpec
	a := NewSARAuthorizer(sarClient(t, true, nil, &spec))
	if err := a.Allowed(context.Background(), testIdentity); err != nil {
		t.Fatalf("Allowed: %v", err)
	}
	ra := spec.ResourceAttributes
	if spec.User != "kc:u-1" || len(spec.Groups) != 1 || spec.Groups[0] != "kc:kube-pulse-viewers" ||
		ra == nil || ra.Group != "kubepulse.io" || ra.Resource != "pulses" || ra.Verb != "get" || ra.Namespace != "" {
		t.Errorf("unexpected SAR spec: %+v / %+v", spec, ra)
	}
}

func TestSARDenied(t *testing.T) {
	a := NewSARAuthorizer(sarClient(t, false, nil, nil))
	if err := a.Allowed(context.Background(), testIdentity); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

func TestSARAPIErrorIsUnavailable(t *testing.T) {
	a := NewSARAuthorizer(sarClient(t, false, errors.New("connection refused"), nil))
	if err := a.Allowed(context.Background(), testIdentity); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}
