package auth

import (
	"errors"
	"net/url"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

func TestIdentityFromCertValid(t *testing.T) {
	pki := authtest.NewPKI(t)
	c := pki.ClientCert(t, "kc", "u-1")
	id, err := IdentityFromCert(c.Leaf)
	if err != nil {
		t.Fatalf("IdentityFromCert: %v", err)
	}
	if id.Issuer != "kc" || id.Subject != "u-1" || id.Serial == "" {
		t.Errorf("unexpected identity: %+v", id)
	}
}

func TestIdentityFromCertEscapedSub(t *testing.T) {
	pki := authtest.NewPKI(t)
	sub := "a/b #c?d"
	id, err := IdentityFromCert(pki.ClientCert(t, "kc", sub).Leaf)
	if err != nil {
		t.Fatalf("IdentityFromCert: %v", err)
	}
	if id.Subject != sub {
		t.Errorf("sub not round-tripped: got %q want %q", id.Subject, sub)
	}
}

func TestIdentityFromCertRejectsMissingSAN(t *testing.T) {
	pki := authtest.NewPKI(t)
	for name, uris := range map[string][]*url.URL{
		"none":         nil,
		"other scheme": {{Scheme: "spiffe", Host: "kc", Path: "/u"}},
		"empty sub":    {{Scheme: "kubepulse", Host: "kc", Path: "/"}},
		"no issuer":    {{Scheme: "kubepulse", Path: "/u"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := IdentityFromCert(pki.ClientCertWithURIs(t, uris...).Leaf); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %v", err)
			}
		})
	}
}

func TestIdentityFromCertRejectsMultipleSANs(t *testing.T) {
	pki := authtest.NewPKI(t)
	uris := append(authtest.DeviceURIs("kc", "alice"), authtest.DeviceURIs("kc", "bob")...)
	if _, err := IdentityFromCert(pki.ClientCertWithURIs(t, uris...).Leaf); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

func TestBindMismatch(t *testing.T) {
	c := CertIdentity{Issuer: "kc", Subject: "alice", Serial: "1"}
	if err := Bind(c, TokenIdentity{Issuer: "kc", Subject: "alice"}); err != nil {
		t.Fatalf("matching identities must bind: %v", err)
	}
	for name, tok := range map[string]TokenIdentity{
		"other sub":    {Issuer: "kc", Subject: "bob"},
		"other issuer": {Issuer: "zitadel", Subject: "alice"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := Bind(c, tok); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %v", err)
			}
		})
	}
}

// Verhalten: Geräte-Zertifikate müssen ausdrücklich für clientAuth
// ausgestellt sein; ohne EKU ("jede Verwendung") werden sie abgelehnt.
func TestIdentityFromCertRequiresClientAuthEKU(t *testing.T) {
	pki := authtest.NewPKI(t)
	if _, err := IdentityFromCert(pki.ClientCertNoEKU(t, "kc", "alice").Leaf); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("certificate without clientAuth EKU must be rejected, got %v", err)
	}
}
