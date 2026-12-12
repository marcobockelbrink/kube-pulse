package auth

import (
	"context"
	"errors"
	"reflect"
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
	if err := a.Allowed(context.Background(), testIdentity.Principal()); err != nil {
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
	if err := a.Allowed(context.Background(), testIdentity.Principal()); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

func TestSARAPIErrorIsUnavailable(t *testing.T) {
	a := NewSARAuthorizer(sarClient(t, false, errors.New("connection refused"), nil))
	if err := a.Allowed(context.Background(), testIdentity.Principal()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}

// legacySAR is how the SAR user and groups were built before Principal
// existed (copied from rbac.go at 26812ee); Principal must reproduce it.
func legacySAR(id TokenIdentity) (string, []string) {
	groups := make([]string, 0, len(id.Groups))
	for _, g := range id.Groups {
		groups = append(groups, id.Issuer+":"+g)
	}
	return id.Issuer + ":" + id.Subject, groups
}

// Verhalten: TokenIdentity.Principal ergibt genau den SAR-Nutzer und die
// Gruppen wie bisher, auch ohne Gruppen; ebenso der Einladungs-Nutzer.
func TestPrincipalMatchesLegacySARUser(t *testing.T) {
	cases := []TokenIdentity{
		testIdentity,
		{Issuer: "kc", Subject: "u-2"},
		{Issuer: "zitadel", Subject: "a/b:c", Groups: []string{}},
		{Issuer: "kc", Subject: "u-3", Groups: []string{"a", "b:c", ""}},
	}
	for _, id := range cases {
		user, groups := legacySAR(id)
		var spec authzv1.SubjectAccessReviewSpec
		if err := NewSARAuthorizer(sarClient(t, true, nil, &spec)).Allowed(context.Background(), id.Principal()); err != nil {
			t.Fatal(err)
		}
		if spec.User != user || !reflect.DeepEqual(spec.Groups, groups) {
			t.Errorf("%+v: SAR user/groups %q %#v, want %q %#v", id, spec.User, spec.Groups, user, groups)
		}
	}
	// redeem.go asked with TokenIdentity{Issuer: "invite", Subject: person}
	user, groups := legacySAR(TokenIdentity{Issuer: "invite", Subject: "anna"})
	var spec authzv1.SubjectAccessReviewSpec
	if err := NewSARAuthorizer(sarClient(t, true, nil, &spec)).Allowed(context.Background(), Principal{User: "invite:anna"}); err != nil {
		t.Fatal(err)
	}
	if spec.User != user || !reflect.DeepEqual(spec.Groups, groups) {
		t.Errorf("invite principal: SAR user/groups %q %#v, want %q %#v", spec.User, spec.Groups, user, groups)
	}
}
