package auth

import (
	"context"
	"fmt"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Principal is the user and groups asked about in RBAC: from an OIDC token
// (TokenIdentity.Principal) or "invite:<person>" without groups.
type Principal struct {
	User   string
	Groups []string
}

// Principal is the RBAC principal of an OIDC identity: user and groups
// prefixed with the issuer name ("kc:u-1", "kc:viewers").
func (t TokenIdentity) Principal() Principal {
	groups := make([]string, 0, len(t.Groups))
	for _, g := range t.Groups {
		groups = append(groups, t.Issuer+":"+g)
	}
	return Principal{User: t.Issuer + ":" + t.Subject, Groups: groups}
}

// Authorizer decides whether a principal may read the pulse.
type Authorizer interface {
	// Allowed returns nil if access is granted, ErrPermissionDenied if RBAC
	// denies it and ErrUnavailable if the Kubernetes API cannot be asked.
	Allowed(ctx context.Context, p Principal) error
}

// RBAC attributes checked for every caller. kubepulse.io/pulses is a virtual
// resource (no CRD): it only exists so that app access can be granted
// without granting real cluster read rights.
const (
	rbacGroup    = "kubepulse.io"
	rbacResource = "pulses"
	rbacVerb     = "get"
)

type sarAuthorizer struct{ cs kubernetes.Interface }

// NewSARAuthorizer asks the cluster RBAC via SubjectAccessReview for the
// principal's user and groups.
func NewSARAuthorizer(cs kubernetes.Interface) Authorizer { return &sarAuthorizer{cs: cs} }

func (a *sarAuthorizer) Allowed(ctx context.Context, p Principal) error {
	// a copy, never nil: the SAR is the same as before Principal existed
	groups := append(make([]string, 0, len(p.Groups)), p.Groups...)
	sar := &authzv1.SubjectAccessReview{Spec: authzv1.SubjectAccessReviewSpec{
		User:   p.User,
		Groups: groups,
		ResourceAttributes: &authzv1.ResourceAttributes{
			Group: rbacGroup, Resource: rbacResource, Verb: rbacVerb,
		},
	}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := a.cs.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("%w: subject access review: %v", ErrUnavailable, err)
	}
	if !res.Status.Allowed || res.Status.Denied {
		return fmt.Errorf("%w: RBAC does not allow get kubepulse.io/pulses", ErrPermissionDenied)
	}
	return nil
}
