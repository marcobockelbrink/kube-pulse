package auth

import (
	"errors"
	"net/url"
	"strings"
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
	c := CertIdentity{Kind: KindOIDC, Issuer: "kc", Subject: "alice", Serial: "1"}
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

const testDeviceID = "0123456789abcdef0123456789abcdef"

// Verhalten: Ein Einladungs-Zertifikat (kubepulse-invite://invite/<person>/<gerät>)
// ergibt Kind=KindInvite mit Person und Geräte-Kennung, ohne Issuer/Subject.
func TestIdentityFromCertInvite(t *testing.T) {
	pki := authtest.NewPKI(t)
	id, err := IdentityFromCert(pki.ClientCertWithURIs(t, authtest.InviteURIs("anna", testDeviceID)...).Leaf)
	if err != nil {
		t.Fatalf("IdentityFromCert: %v", err)
	}
	if id.Kind != KindInvite || id.Person != "anna" || id.DeviceID != testDeviceID || id.Issuer != "" || id.Subject != "" || id.Serial == "" {
		t.Errorf("unexpected identity: %+v", id)
	}
}

// Verhalten: OIDC-Zertifikate ergeben weiter Issuer und Subject, jetzt mit Kind=KindOIDC.
func TestIdentityFromCertOIDCKind(t *testing.T) {
	pki := authtest.NewPKI(t)
	id, err := IdentityFromCert(pki.ClientCert(t, "kc", "u-1").Leaf)
	if err != nil || id.Kind != KindOIDC || id.Person != "" || id.DeviceID != "" {
		t.Fatalf("unexpected identity: %+v %v", id, err)
	}
}

// Verhalten: Ein Zertifikat mit URIs beider Schemata wird abgelehnt, egal in
// welcher Reihenfolge.
func TestCertWithBothSchemesRejected(t *testing.T) {
	pki := authtest.NewPKI(t)
	oidc, inv := authtest.DeviceURIs("kc", "alice"), authtest.InviteURIs("anna", testDeviceID)
	for name, uris := range map[string][]*url.URL{
		"oidc first":   append(append([]*url.URL{}, oidc...), inv...),
		"invite first": append(append([]*url.URL{}, inv...), oidc...),
	} {
		t.Run(name, func(t *testing.T) {
			if id, err := IdentityFromCert(pki.ClientCertWithURIs(t, uris...).Leaf); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %+v %v", id, err)
			}
		})
	}
}

// Verhalten: Einladungs-Zertifikate tragen genau eine URI; eine zweite
// (Einladung oder fremdes Schema) führt zur Ablehnung.
func TestInviteCertWithMoreThanOneURIRejected(t *testing.T) {
	pki := authtest.NewPKI(t)
	inv := authtest.InviteURIs("anna", testDeviceID)[0]
	for name, uris := range map[string][]*url.URL{
		"two invites":   {inv, authtest.InviteURIs("bob", testDeviceID)[0]},
		"same twice":    {inv, inv},
		"plus foreign":  {inv, {Scheme: "spiffe", Host: "kc", Path: "/x"}},
		"foreign first": {{Scheme: "spiffe", Host: "kc", Path: "/x"}, inv},
	} {
		t.Run(name, func(t *testing.T) {
			if id, err := IdentityFromCert(pki.ClientCertWithURIs(t, uris...).Leaf); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %+v %v", id, err)
			}
		})
	}
}

// Verhalten: Eine Einladungs-URI gilt nur in genau der Form
// kubepulse-invite://invite/<gültige Person>/<32 Hex klein>; alles andere wird abgelehnt.
func TestIdentityFromCertRejectsMalformedInviteURI(t *testing.T) {
	pki := authtest.NewPKI(t)
	for name, raw := range map[string]string{
		"other host":      "kubepulse-invite://kc/anna/" + testDeviceID,
		"host upper":      "kubepulse-invite://INVITE/anna/" + testDeviceID,
		"port":            "kubepulse-invite://invite:443/anna/" + testDeviceID,
		"userinfo":        "kubepulse-invite://x@invite/anna/" + testDeviceID,
		"query":           "kubepulse-invite://invite/anna/" + testDeviceID + "?a=b",
		"fragment":        "kubepulse-invite://invite/anna/" + testDeviceID + "#f",
		"no device":       "kubepulse-invite://invite/anna",
		"empty device":    "kubepulse-invite://invite/anna/",
		"extra segment":   "kubepulse-invite://invite/anna/" + testDeviceID + "/x",
		"trailing slash":  "kubepulse-invite://invite/anna/" + testDeviceID + "/",
		"bad person":      "kubepulse-invite://invite/Anna/" + testDeviceID,
		"person too long": "kubepulse-invite://invite/" + strings.Repeat("a", 41) + "/" + testDeviceID,
		"person dash end": "kubepulse-invite://invite/anna-/" + testDeviceID,
		"escaped person":  "kubepulse-invite://invite/%61nna/" + testDeviceID,
		"device upper":    "kubepulse-invite://invite/anna/0123456789ABCDEF0123456789ABCDEF",
		"device short":    "kubepulse-invite://invite/anna/0123456789abcdef",
		"device long":     "kubepulse-invite://invite/anna/" + testDeviceID + "00",
		"device non-hex":  "kubepulse-invite://invite/anna/0123456789abcdef0123456789abcdeg",
		"empty path":      "kubepulse-invite://invite",
		"double slash":    "kubepulse-invite://invite//anna/" + testDeviceID,
	} {
		t.Run(name, func(t *testing.T) {
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if id, err := IdentityFromCert(pki.ClientCertWithURIs(t, u).Leaf); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %+v %v", id, err)
			}
		})
	}
}

// Verhalten: Ein OIDC-Zertifikat mit dem Host "invite" wird abgelehnt
// (zusätzlich zum gesperrten Issuer-Namen).
func TestIdentityFromCertRejectsOIDCHostInvite(t *testing.T) {
	pki := authtest.NewPKI(t)
	if id, err := IdentityFromCert(pki.ClientCert(t, "invite", "anna").Leaf); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %+v %v", id, err)
	}
}

// Verhalten: Bind verbindet nur OIDC-Zertifikate mit einem Token; ein
// Einladungs-Zertifikat passt zu keinem Token, auch nicht zu einem mit
// Issuer "invite".
func TestBindRejectsInviteCert(t *testing.T) {
	c := CertIdentity{Kind: KindInvite, Person: "anna", DeviceID: testDeviceID, Serial: "1"}
	for name, tok := range map[string]TokenIdentity{
		"empty":         {},
		"invite issuer": {Issuer: "invite", Subject: "anna"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := Bind(c, tok); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %v", err)
			}
		})
	}
}

// Verhalten: Ein kubepulse://-Zertifikat mit Port im Host wird abgelehnt
// (auch nicht als Issuer "kc:443" gelesen), ebenso eines mit Nutzerangabe.
func TestIdentityFromCertRejectsOIDCPortAndUserinfo(t *testing.T) {
	pki := authtest.NewPKI(t)
	for name, raw := range map[string]string{
		"port":        "kubepulse://kc:443/anna",
		"invite port": "kubepulse://invite:443/anna",
		"empty port":  "kubepulse://kc:/anna",
		"userinfo":    "kubepulse://x@kc/anna",
	} {
		t.Run(name, func(t *testing.T) {
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if id, err := IdentityFromCert(pki.ClientCertWithURIs(t, u).Leaf); !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("expected ErrPermissionDenied, got %+v %v", id, err)
			}
		})
	}
}
