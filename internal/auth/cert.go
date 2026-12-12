package auth

import (
	"crypto/x509"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

// CertKind says which login path a device certificate was issued by.
type CertKind int

const (
	// KindOIDC: kubepulse://<issuer>/<sub>, issued after an OIDC login.
	KindOIDC CertKind = iota + 1
	// KindInvite: kubepulse-invite://invite/<person>/<deviceID>, issued for
	// a redeemed invitation.
	KindInvite
)

// CertIdentity is the person a device certificate was issued to.
type CertIdentity struct {
	Kind     CertKind
	Issuer   string // issuer short name (KindOIDC)
	Subject  string // OIDC sub (KindOIDC)
	Person   string // person of the invitation (KindInvite)
	DeviceID string // device id chosen at redemption (KindInvite)
	Serial   string // certificate serial (hex), for audit and rate limiting
}

// URI schemes of device certificates.
const (
	oidcScheme   = "kubepulse"
	inviteScheme = "kubepulse-invite"
	// inviteHost is the fixed host of invite URIs; it is also a reserved
	// issuer name, so no OIDC certificate may carry it.
	inviteHost = "invite"
)

var deviceIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// IdentityFromCert extracts the identity of a device certificate. The URI
// scheme decides the kind:
//   - kubepulse://<issuer>/<url-escaped sub> (KindOIDC): exactly one such SAN;
//     URIs of unrelated schemes are ignored (as before invitations existed).
//   - kubepulse-invite://invite/<person>/<deviceID> (KindInvite): it must be
//     the certificate's only URI.
//
// A certificate carrying both schemes is rejected.
func IdentityFromCert(cert *x509.Certificate) (CertIdentity, error) {
	if cert == nil {
		return CertIdentity{}, ErrPermissionDenied
	}
	// Must be issued explicitly for client authentication; Go's verifier
	// would also accept a certificate without any EKU ("any usage").
	if !slices.Contains(cert.ExtKeyUsage, x509.ExtKeyUsageClientAuth) {
		return CertIdentity{}, fmt.Errorf("%w: certificate not issued for clientAuth", ErrPermissionDenied)
	}
	for _, u := range cert.URIs {
		if u.Scheme == inviteScheme {
			if len(cert.URIs) != 1 {
				return CertIdentity{}, fmt.Errorf("%w: invite certificate must carry exactly one URI", ErrPermissionDenied)
			}
			return inviteIdentity(u, cert)
		}
	}
	var found *CertIdentity
	for _, u := range cert.URIs {
		if u.Scheme != oidcScheme {
			continue
		}
		if found != nil {
			return CertIdentity{}, ErrPermissionDenied // more than one identity
		}
		sub := strings.TrimPrefix(u.Path, "/") // url.URL.Path is already unescaped
		// A port (even an empty one, "kc:") is never part of an issuer name.
		if u.Host == "" || u.Port() != "" || strings.Contains(u.Host, ":") || sub == "" || u.User != nil ||
			u.RawQuery != "" || u.Fragment != "" {
			return CertIdentity{}, ErrPermissionDenied
		}
		if strings.EqualFold(u.Hostname(), inviteHost) {
			return CertIdentity{}, fmt.Errorf("%w: issuer name %q is reserved", ErrPermissionDenied, inviteHost)
		}
		found = &CertIdentity{Kind: KindOIDC, Issuer: u.Host, Subject: sub, Serial: cert.SerialNumber.Text(16)}
	}
	if found == nil {
		return CertIdentity{}, ErrPermissionDenied
	}
	return *found, nil
}

// inviteIdentity accepts exactly kubepulse-invite://invite/<person>/<deviceID>
// (no port, userinfo, query, fragment or escaping).
func inviteIdentity(u *url.URL, cert *x509.Certificate) (CertIdentity, error) {
	bad := fmt.Errorf("%w: malformed invite URI", ErrPermissionDenied)
	if u.Host != inviteHost || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.RawFragment != "" || u.RawPath != "" {
		return CertIdentity{}, bad
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 3 || parts[0] != "" || !invite.ValidPerson(parts[1]) || !deviceIDRE.MatchString(parts[2]) {
		return CertIdentity{}, bad
	}
	return CertIdentity{Kind: KindInvite, Person: parts[1], DeviceID: parts[2], Serial: cert.SerialNumber.Text(16)}, nil
}

// Bind requires that certificate and token belong to the same person.
func Bind(c CertIdentity, t TokenIdentity) error {
	if c.Kind != KindOIDC {
		return fmt.Errorf("%w: only OIDC device certificates go with a token", ErrPermissionDenied)
	}
	if c.Issuer != t.Issuer || c.Subject != t.Subject {
		return fmt.Errorf("%w: certificate and token belong to different persons", ErrPermissionDenied)
	}
	return nil
}
