package auth

import (
	"crypto/x509"
	"fmt"
	"slices"
	"strings"
)

// CertIdentity is the person a device certificate was issued to.
type CertIdentity struct {
	Issuer  string // issuer short name
	Subject string // OIDC sub
	Serial  string // certificate serial (hex), for audit and rate limiting
}

// IdentityFromCert extracts the identity from the single URI SAN
// kubepulse://<issuer>/<url-escaped sub>. Certificates without exactly one
// such SAN are rejected.
func IdentityFromCert(cert *x509.Certificate) (CertIdentity, error) {
	if cert == nil {
		return CertIdentity{}, ErrPermissionDenied
	}
	// Must be issued explicitly for client authentication; Go's verifier
	// would also accept a certificate without any EKU ("any usage").
	if !slices.Contains(cert.ExtKeyUsage, x509.ExtKeyUsageClientAuth) {
		return CertIdentity{}, fmt.Errorf("%w: certificate not issued for clientAuth", ErrPermissionDenied)
	}
	var found *CertIdentity
	for _, u := range cert.URIs {
		if u.Scheme != "kubepulse" {
			continue
		}
		if found != nil {
			return CertIdentity{}, ErrPermissionDenied // more than one identity
		}
		sub := strings.TrimPrefix(u.Path, "/") // url.URL.Path is already unescaped
		if u.Host == "" || sub == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return CertIdentity{}, ErrPermissionDenied
		}
		found = &CertIdentity{Issuer: u.Host, Subject: sub, Serial: cert.SerialNumber.Text(16)}
	}
	if found == nil {
		return CertIdentity{}, ErrPermissionDenied
	}
	return *found, nil
}

// Bind requires that certificate and token belong to the same person.
func Bind(c CertIdentity, t TokenIdentity) error {
	if c.Issuer != t.Issuer || c.Subject != t.Subject {
		return fmt.Errorf("%w: certificate and token belong to different persons", ErrPermissionDenied)
	}
	return nil
}
