package enroll

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

func csrFor(t *testing.T, key any, tmpl *x509.CertificateRequest) []byte {
	t.Helper()
	if tmpl == nil {
		tmpl = &x509.CertificateRequest{Subject: pkix.Name{CommonName: "device"}}
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func p256(t *testing.T) *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newTestSigner(t *testing.T) (*Signer, *authtest.PKI, time.Time) {
	t.Helper()
	pki := authtest.NewPKI(t)
	now := time.Now()
	cert, key := pki.NewIntermediate(t, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	return NewSigner(cert, key, func() time.Time { return now }), pki, now
}

func parseChain(t *testing.T, chain [][]byte) (*x509.Certificate, *x509.Certificate) {
	t.Helper()
	if len(chain) != 2 {
		t.Fatalf("chain must be [leaf, intermediate], got %d certs", len(chain))
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		t.Fatal(err)
	}
	inter, err := x509.ParseCertificate(chain[1])
	if err != nil {
		t.Fatal(err)
	}
	return leaf, inter
}

func TestSignValid(t *testing.T) {
	s, pki, now := newTestSigner(t)
	chain, notAfter, err := s.Sign(csrFor(t, p256(t), nil), "kc", "alice")
	if err != nil {
		t.Fatal(err)
	}
	leaf, inter := parseChain(t, chain)
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "kubepulse://kc/alice" {
		t.Errorf("SAN: %v", leaf.URIs)
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || leaf.KeyUsage != x509.KeyUsageDigitalSignature || leaf.IsCA {
		t.Errorf("usage: eku=%v ku=%v ca=%v", leaf.ExtKeyUsage, leaf.KeyUsage, leaf.IsCA)
	}
	if d := leaf.NotAfter.Sub(now); d < 30*24*time.Hour-time.Minute || d > 30*24*time.Hour+time.Minute || !leaf.NotAfter.Equal(notAfter) {
		t.Errorf("lifetime %s, notAfter %s vs %s", d, leaf.NotAfter, notAfter)
	}
	if !leaf.NotBefore.Before(now) {
		t.Error("NotBefore must be slightly in the past")
	}
	if leaf.SerialNumber.BitLen() < 120 {
		t.Errorf("serial too short: %d bits", leaf.SerialNumber.BitLen())
	}
	if len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.IPAddresses) != 0 {
		t.Error("no other names allowed")
	}
	roots := x509.NewCertPool()
	roots.AddCert(pki.ClientRoot())
	inters := x509.NewCertPool()
	inters.AddCert(inter)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inters, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("chain does not verify against the root: %v", err)
	}
}

// Wünsche in der CSR (andere Namen, CA, serverAuth) werden ignoriert.
func TestSignIgnoresCSRRequests(t *testing.T) {
	s, _, _ := newTestSigner(t)
	bc, _ := asn1.Marshal(struct {
		IsCA bool `asn1:"optional"`
	}{true})
	eku, _ := asn1.Marshal([]asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 1}})
	tmpl := &x509.CertificateRequest{
		Subject:        pkix.Name{CommonName: "admin"},
		DNSNames:       []string{"kube-pulse.example"},
		URIs:           []*url.URL{{Scheme: "kubepulse", Host: "kc", Path: "/root"}},
		EmailAddresses: []string{"evil@example.org"},
		ExtraExtensions: []pkix.Extension{
			{Id: asn1.ObjectIdentifier{2, 5, 29, 19}, Critical: true, Value: bc},
			{Id: asn1.ObjectIdentifier{2, 5, 29, 37}, Value: eku},
		},
	}
	chain, _, err := s.Sign(csrFor(t, p256(t), tmpl), "kc", "alice")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, chain)
	if leaf.IsCA || len(leaf.DNSNames) != 0 || len(leaf.EmailAddresses) != 0 || len(leaf.URIs) != 1 ||
		leaf.URIs[0].String() != "kubepulse://kc/alice" || len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Errorf("CSR wishes leaked into the certificate: %+v", leaf)
	}
}

func TestSignRejectsBadCSR(t *testing.T) {
	s, _, _ := newTestSigner(t)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	good := csrFor(t, p256(t), nil)
	broken := append([]byte{}, good...)
	broken[len(broken)-5] ^= 0xff
	huge := csrFor(t, p256(t), &x509.CertificateRequest{Subject: pkix.Name{CommonName: string(make([]byte, 0))},
		DNSNames: func() []string {
			var n []string
			for i := 0; i < 300; i++ {
				n = append(n, "a-very-long-padding-name.example.org")
			}
			return n
		}()})
	for name, der := range map[string][]byte{
		"rsa":           csrFor(t, rsaKey, nil),
		"p384":          csrFor(t, p384, nil),
		"bad signature": broken,
		"too large":     huge,
		"garbage":       []byte("not a csr"),
		"empty":         nil,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := s.Sign(der, "kc", "alice"); !errors.Is(err, ErrInvalidCSR) {
				t.Fatalf("expected ErrInvalidCSR, got %v", err)
			}
		})
	}
}

func TestSignCapsAtCAExpiry(t *testing.T) {
	pki := authtest.NewPKI(t)
	now := time.Now()
	caCert, caKey := pki.NewIntermediate(t, now.Add(-time.Hour), now.Add(5*24*time.Hour))
	s := NewSigner(caCert, caKey, func() time.Time { return now })
	chain, notAfter, err := s.Sign(csrFor(t, p256(t), nil), "kc", "alice")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, chain)
	if !leaf.NotAfter.Equal(caCert.NotAfter) || !notAfter.Equal(caCert.NotAfter) {
		t.Errorf("NotAfter %s must be capped at CA expiry %s", leaf.NotAfter, caCert.NotAfter)
	}
}

func TestSignExpiredCA(t *testing.T) {
	pki := authtest.NewPKI(t)
	now := time.Now()
	caCert, caKey := pki.NewIntermediate(t, now.Add(-48*time.Hour), now.Add(-time.Hour))
	s := NewSigner(caCert, caKey, func() time.Time { return now })
	if _, _, err := s.Sign(csrFor(t, p256(t), nil), "kc", "alice"); !errors.Is(err, ErrCAExpired) {
		t.Fatalf("expected ErrCAExpired, got %v", err)
	}
}

func TestSignedCertWorksWithIdentityFromCert(t *testing.T) {
	s, _, _ := newTestSigner(t)
	sub := "a/b #c?d"
	chain, _, err := s.Sign(csrFor(t, p256(t), nil), "kc", sub)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, chain)
	id, err := auth.IdentityFromCert(leaf)
	if err != nil || id.Issuer != "kc" || id.Subject != sub {
		t.Fatalf("round trip: %+v %v", id, err)
	}
}

const testDeviceID = "0123456789abcdef0123456789abcdef"

func verifyClientChain(t *testing.T, pki *authtest.PKI, leaf, inter *x509.Certificate, now time.Time) error {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(pki.ClientRoot())
	inters := x509.NewCertPool()
	inters.AddCert(inter)
	_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inters, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err
}

// Verhalten: SignInvite stellt ein Gerätezertifikat mit genau der URI
// kubepulse-invite://invite/<person>/<gerät> aus, 30 Tage gültig, nur
// clientAuth, das sich gegen die Client-Root prüfen lässt und das
// IdentityFromCert als Einladung erkennt.
func TestSignInviteValid(t *testing.T) {
	s, pki, now := newTestSigner(t)
	chain, notAfter, err := s.SignInvite(csrFor(t, p256(t), nil), "anna", testDeviceID)
	if err != nil {
		t.Fatal(err)
	}
	leaf, inter := parseChain(t, chain)
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "kubepulse-invite://invite/anna/"+testDeviceID {
		t.Errorf("SAN: %v", leaf.URIs)
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || leaf.KeyUsage != x509.KeyUsageDigitalSignature || leaf.IsCA {
		t.Errorf("usage: eku=%v ku=%v ca=%v", leaf.ExtKeyUsage, leaf.KeyUsage, leaf.IsCA)
	}
	if d := leaf.NotAfter.Sub(now); d < 30*24*time.Hour-time.Minute || d > 30*24*time.Hour+time.Minute || !leaf.NotAfter.Equal(notAfter) {
		t.Errorf("lifetime %s, notAfter %s vs %s", d, leaf.NotAfter, notAfter)
	}
	if len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.IPAddresses) != 0 {
		t.Error("no other names allowed")
	}
	if err := verifyClientChain(t, pki, leaf, inter, now); err != nil {
		t.Fatalf("invite certificate does not verify against the client root: %v", err)
	}
	id, err := auth.IdentityFromCert(leaf)
	if err != nil || id.Kind != auth.KindInvite || id.Person != "anna" || id.DeviceID != testDeviceID {
		t.Fatalf("round trip: %+v %v", id, err)
	}
}

// Verhalten: Die Name-Constraints der Zwischen-CA lassen Einladungs-URIs nur
// mit dem Host "invite" zu; die alte Form mit der Person als Host prüft sich
// nicht gegen die Root.
func TestInviteURIWithOtherHostFailsVerify(t *testing.T) {
	s, pki, now := newTestSigner(t)
	u, _ := url.Parse("kubepulse-invite://anna/" + testDeviceID)
	k := p256(t)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(77), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs: []*url.URL{u}}, s.ca, &k.PublicKey, s.key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	var cie x509.CertificateInvalidError
	if err := verifyClientChain(t, pki, leaf, s.ca, now); !errors.As(err, &cie) || cie.Reason != x509.CANotAuthorizedForThisName {
		t.Fatalf("expected a name constraint violation, got %v", err)
	}
}

// Verhalten: Wünsche in der CSR (Namen, URIs, CA, serverAuth) landen nicht im
// Einladungs-Zertifikat; es trägt nur die vom Server gewählte URI.
func TestSignInviteIgnoresCSRRequests(t *testing.T) {
	s, _, _ := newTestSigner(t)
	bc, _ := asn1.Marshal(struct {
		IsCA bool `asn1:"optional"`
	}{true})
	eku, _ := asn1.Marshal([]asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 1}})
	tmpl := &x509.CertificateRequest{
		Subject:        pkix.Name{CommonName: "admin"},
		DNSNames:       []string{"kube-pulse.example"},
		URIs:           []*url.URL{{Scheme: "kubepulse-invite", Host: "invite", Path: "/root/" + testDeviceID}, {Scheme: "kubepulse", Host: "kc", Path: "/root"}},
		EmailAddresses: []string{"evil@example.org"},
		ExtraExtensions: []pkix.Extension{
			{Id: asn1.ObjectIdentifier{2, 5, 29, 19}, Critical: true, Value: bc},
			{Id: asn1.ObjectIdentifier{2, 5, 29, 37}, Value: eku},
		},
	}
	chain, _, err := s.SignInvite(csrFor(t, p256(t), tmpl), "anna", testDeviceID)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := parseChain(t, chain)
	if leaf.IsCA || len(leaf.DNSNames) != 0 || len(leaf.EmailAddresses) != 0 || len(leaf.URIs) != 1 ||
		leaf.URIs[0].String() != "kubepulse-invite://invite/anna/"+testDeviceID || len(leaf.ExtKeyUsage) != 1 ||
		leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || leaf.Subject.CommonName == "admin" {
		t.Errorf("CSR wishes leaked into the certificate: %+v", leaf)
	}
}

// Verhalten: SignInvite unterschreibt nur für eine gültige Person und eine
// Geräte-Kennung aus 32 Hex-Zeichen (klein); sonst kein Zertifikat.
func TestSignInviteRejectsBadPersonOrDevice(t *testing.T) {
	s, _, _ := newTestSigner(t)
	for name, pd := range map[string][2]string{
		"empty person":    {"", testDeviceID},
		"upper person":    {"Anna", testDeviceID},
		"slash in person": {"an/na", testDeviceID},
		"long person":     {"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", testDeviceID},
		"empty device":    {"anna", ""},
		"short device":    {"anna", "0123"},
		"upper device":    {"anna", "0123456789ABCDEF0123456789ABCDEF"},
		"slash in device": {"anna", "0123456789abcdef/123456789abcdef"},
	} {
		t.Run(name, func(t *testing.T) {
			if chain, _, err := s.SignInvite(csrFor(t, p256(t), nil), pd[0], pd[1]); err == nil || chain != nil {
				t.Fatalf("expected an error and no certificate, got %v", err)
			}
		})
	}
}

// Verhalten: Auch SignInvite lehnt kaputte CSRs ab (ErrInvalidCSR).
func TestSignInviteRejectsBadCSR(t *testing.T) {
	s, _, _ := newTestSigner(t)
	if _, _, err := s.SignInvite([]byte("not a csr"), "anna", testDeviceID); !errors.Is(err, ErrInvalidCSR) {
		t.Fatalf("expected ErrInvalidCSR, got %v", err)
	}
}

// Verhalten: PermitsInvites sagt genau das, was Go beim Prüfen eines echten
// Einladungs-Zertifikats sagt: ok bei CA ohne URI-Constraints oder mit
// erlaubtem "invite", Fehler (mit Enrollment-CA und "invite" im Text), wenn
// "invite" nicht erlaubt oder ausgeschlossen ist – auch über "".
func TestSignerPermitsInvites(t *testing.T) {
	pki := authtest.NewPKI(t)
	for name, tc := range map[string]struct {
		permitted, excluded []string
		ok                  bool
	}{
		"permitted exact":        {[]string{"kc", "invite"}, nil, true},
		"no URI constraints":     {nil, nil, true},
		"not permitted":          {[]string{"kc", "zitadel"}, nil, false},
		"subdomain form":         {[]string{".invite"}, nil, false},
		"invite prefix":          {[]string{"invite2"}, nil, false},
		"excluded invite":        {nil, []string{"invite"}, false},
		"permitted and excluded": {[]string{"invite"}, []string{"invite"}, false},
		"excluded empty":         {nil, []string{""}, false},
		"permitted empty":        {[]string{""}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			cert, key := pki.NewIntermediateWithURIExclusions(t, tc.permitted, tc.excluded)
			s := NewSigner(cert, key, nil)
			err := s.PermitsInvites()
			if tc.ok && err != nil {
				t.Fatalf("expected ok, got %v", err)
			}
			if !tc.ok && (err == nil || !strings.Contains(err.Error(), "enrollment CA") || !strings.Contains(err.Error(), `"invite"`)) {
				t.Fatalf("expected an error naming the enrollment CA and \"invite\", got %v", err)
			}
			// by construction: same answer as verifying a real invite certificate
			chain, _, serr := s.SignInvite(csrFor(t, p256(t), nil), "anna", testDeviceID)
			if serr != nil {
				t.Fatal(serr)
			}
			leaf, inter := parseChain(t, chain)
			verr := verifyClientChain(t, pki, leaf, inter, time.Now())
			if (verr == nil) != (err == nil) {
				t.Fatalf("PermitsInvites=%v but verifying a real invite certificate gives %v", err, verr)
			}
		})
	}
}

// Verhalten: Eine CA mit der URI-Constraint "." kann Go gar nicht lesen; der
// Agent lädt sie nicht als Signer (startet also auch nicht mit Einladungen).
func TestLoadSignerRejectsDotURIConstraint(t *testing.T) {
	key := p256(t)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "dot CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign, ExcludedURIDomains: []string{"."}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSigner(certFile, keyFile); err == nil {
		t.Fatal("a CA with URI constraint \".\" must not load")
	}
}
