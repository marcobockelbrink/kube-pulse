package authtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// PKI holds a server CA and a separate client PKI for tests: a client root
// CA (trusted by the server) and an intermediate enrollment CA below it that
// issues device certificates.
type PKI struct {
	serverCA, clientCA, foreignCA *ca
	intermediate                  *ca
	serverCertPEM, serverKeyPEM   []byte
}

// PermittedIssuers are the issuer names the test intermediate may issue for.
var PermittedIssuers = []string{"kc", "zitadel", "keycloak", "dev"}

// InviteURIHost is the fixed host of invite certificates; the enrollment CA
// must permit it (like hack/issue-enrollment-ca.sh does).
const InviteURIHost = "invite"

// permittedURIHosts are the URI name constraints of the test intermediate.
var permittedURIHosts = append(append([]string{}, PermittedIssuers...), InviteURIHost)

// newIntermediate creates an enrollment CA below parent (pathlen 0,
// clientAuth only, URI name constraints on the issuer names).
func newIntermediate(t *testing.T, parent *ca, permitted []string) *ca {
	t.Helper()
	return newIntermediateEx(t, parent, permitted, nil)
}

func newIntermediateEx(t *testing.T, parent *ca, permitted, excluded []string) *ca {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber:          nextSerial(),
		Subject:               pkix.Name{CommonName: "test enrollment CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		PermittedURIDomains:   permitted,
		ExcludedURIDomains:    excluded,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent.cert, &key.PublicKey, parent.key)
	if err != nil {
		t.Fatalf("create intermediate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse intermediate: %v", err)
	}
	return &ca{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

type ca struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

var serial int64 = 1000

func nextSerial() *big.Int { serial++; return big.NewInt(serial) }

func newCA(t *testing.T, name string) *ca {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber:          nextSerial(),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA: %v", err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &ca{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (c *ca) issue(t *testing.T, tmpl *x509.Certificate) (tls.Certificate, []byte, []byte) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl.SerialNumber = nextSerial()
	if tmpl.NotBefore.IsZero() {
		tmpl.NotBefore = time.Now().Add(-time.Hour)
	}
	if tmpl.NotAfter.IsZero() {
		tmpl.NotAfter = time.Now().Add(24 * time.Hour)
	}
	tmpl.KeyUsage = x509.KeyUsageDigitalSignature
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		t.Fatalf("issue cert: %v", err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("key pair: %v", err)
	}
	pair.Leaf, _ = x509.ParseCertificate(der)
	return pair, certPEM, keyPEM
}

// NewPKI creates server CA + server cert (127.0.0.1, localhost), a client CA
// and an unrelated "foreign" CA.
func NewPKI(t *testing.T) *PKI {
	t.Helper()
	p := &PKI{serverCA: newCA(t, "test server CA"), clientCA: newCA(t, "test client root CA"), foreignCA: newCA(t, "foreign CA")}
	p.intermediate = newIntermediate(t, p.clientCA, permittedURIHosts)
	p.serverCertPEM, p.serverKeyPEM = p.NewServerCert(t)
	return p
}

// NewServerCert issues a fresh server certificate (PEM cert, PEM key).
func (p *PKI) NewServerCert(t *testing.T) ([]byte, []byte) {
	t.Helper()
	_, c, k := p.serverCA.issue(t, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "kube-pulse"},
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	return c, k
}

// ServerTLS returns the server certificate and key (PEM).
func (p *PKI) ServerTLS() ([]byte, []byte) { return p.serverCertPEM, p.serverKeyPEM }

// ServerCAPool trusts the server CA (for clients).
func (p *PKI) ServerCAPool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(p.serverCA.cert)
	return pool
}

// ServerCAPEM returns the server CA certificate (PEM).
func (p *PKI) ServerCAPEM() []byte { return p.serverCA.pem }

// ClientCA returns the client root CA certificate (PEM).
func (p *PKI) ClientCA() []byte { return p.clientCA.pem }

// ClientRoot returns the client root CA certificate.
func (p *PKI) ClientRoot() *x509.Certificate { return p.clientCA.cert }

// IntermediateCA returns the enrollment CA certificate and key.
func (p *PKI) IntermediateCA() (*x509.Certificate, *ecdsa.PrivateKey) {
	return p.intermediate.cert, p.intermediate.key
}

// NewIntermediate issues another enrollment CA below the client root with
// custom validity (for expiry tests).
func (p *PKI) NewIntermediate(t *testing.T, notBefore, notAfter time.Time) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	c := newIntermediate(t, p.clientCA, permittedURIHosts)
	tmpl := *c.cert
	tmpl.NotBefore, tmpl.NotAfter, tmpl.SerialNumber = notBefore, notAfter, nextSerial()
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, p.clientCA.cert, &c.key.PublicKey, p.clientCA.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return cert, c.key
}

// NewIntermediateWithURIConstraints issues another enrollment CA below the
// client root that permits exactly the given URI hosts (none = no URI
// constraint).
func (p *PKI) NewIntermediateWithURIConstraints(t *testing.T, permitted []string) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	c := newIntermediate(t, p.clientCA, permitted)
	return c.cert, c.key
}

// NewIntermediateWithURIExclusions is NewIntermediateWithURIConstraints with
// excluded URI hosts as well.
func (p *PKI) NewIntermediateWithURIExclusions(t *testing.T, permitted, excluded []string) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	c := newIntermediateEx(t, p.clientCA, permitted, excluded)
	return c.cert, c.key
}

// WriteCA writes cert and key (PEM) as enroll-ca.crt/enroll-ca.key into dir.
func WriteCA(t *testing.T, dir string, cert *x509.Certificate, key *ecdsa.PrivateKey) (certFile, keyFile string) {
	t.Helper()
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "enroll-ca.crt"), filepath.Join(dir, "enroll-ca.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

// ClientCert issues a device certificate for (issuer, sub) via the
// intermediate CA; the returned chain contains leaf and intermediate.
func (p *PKI) ClientCert(t *testing.T, issuer, sub string) tls.Certificate {
	t.Helper()
	return p.clientCert(t, p.intermediate, DeviceURIs(issuer, sub)...)
}

// ClientCertFromRoot issues a device certificate directly from the root.
func (p *PKI) ClientCertFromRoot(t *testing.T, issuer, sub string) tls.Certificate {
	t.Helper()
	pair, _, _ := p.clientCA.issue(t, &x509.Certificate{
		Subject: pkix.Name{CommonName: "device"}, URIs: DeviceURIs(issuer, sub),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	return pair
}

// ForeignClientCert issues a device certificate from an untrusted CA.
func (p *PKI) ForeignClientCert(t *testing.T, issuer, sub string) tls.Certificate {
	t.Helper()
	return p.clientCert(t, p.foreignCA, DeviceURIs(issuer, sub)...)
}

// ClientCertNoEKU issues a client CA certificate for (issuer, sub) without
// any extended key usage (Go would accept it as "any usage").
func (p *PKI) ClientCertNoEKU(t *testing.T, issuer, sub string) tls.Certificate {
	t.Helper()
	pair, _, _ := p.intermediate.issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "device"}, URIs: DeviceURIs(issuer, sub)})
	pair.Certificate = append(pair.Certificate, p.intermediate.cert.Raw)
	return pair
}

// RotateClientCA replaces the client CA: certificates issued afterwards come
// from the new CA, ClientCA() returns the new CA only.
func (p *PKI) RotateClientCA(t *testing.T) {
	t.Helper()
	p.clientCA = newCA(t, "rotated client root CA")
	p.intermediate = newIntermediate(t, p.clientCA, permittedURIHosts)
}

// ClientCertWithURIs issues a client CA certificate with arbitrary URI SANs.
func (p *PKI) ClientCertWithURIs(t *testing.T, uris ...*url.URL) tls.Certificate {
	t.Helper()
	return p.clientCert(t, p.intermediate, uris...)
}

// FreshClientCertWithURIs is ClientCertWithURIs with NotBefore = notBefore
// (e.g. a just-issued device certificate).
func (p *PKI) FreshClientCertWithURIs(t *testing.T, notBefore time.Time, uris ...*url.URL) tls.Certificate {
	t.Helper()
	pair, _, _ := p.intermediate.issue(t, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "device"},
		URIs:        uris,
		NotBefore:   notBefore,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	pair.Certificate = append(pair.Certificate, p.intermediate.cert.Raw)
	return pair
}

// ClientCertWithURIsValidity is ClientCertWithURIs valid from notBefore to
// notAfter.
func (p *PKI) ClientCertWithURIsValidity(t *testing.T, notBefore, notAfter time.Time, uris ...*url.URL) tls.Certificate {
	t.Helper()
	pair, _, _ := p.intermediate.issue(t, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "device"},
		URIs:        uris,
		NotBefore:   notBefore,
		NotAfter:    notAfter,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	pair.Certificate = append(pair.Certificate, p.intermediate.cert.Raw)
	return pair
}

// clientCert issues a leaf from c; if c is an intermediate, the chain
// includes it so that servers trusting only the root can verify it.
func (p *PKI) clientCert(t *testing.T, c *ca, uris ...*url.URL) tls.Certificate {
	pair, _, _ := c.issue(t, &x509.Certificate{
		Subject:     pkix.Name{CommonName: "device"},
		URIs:        uris,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if c == p.intermediate {
		pair.Certificate = append(pair.Certificate, c.cert.Raw)
	}
	return pair
}

// DeviceURIs returns the SAN kubepulse://<issuer>/<escaped sub>.
func DeviceURIs(issuer, sub string) []*url.URL {
	return []*url.URL{{Scheme: "kubepulse", Host: issuer, Path: "/" + sub, RawPath: "/" + url.PathEscape(sub)}}
}

// InviteURIs returns the SAN kubepulse-invite://invite/<person>/<deviceID>.
func InviteURIs(person, deviceID string) []*url.URL {
	return []*url.URL{{Scheme: "kubepulse-invite", Host: InviteURIHost, Path: "/" + person + "/" + deviceID}}
}

// WriteFiles writes tls.crt, tls.key and ca.crt (client CA) into dir.
func (p *PKI) WriteFiles(t *testing.T, dir string) (certFile, keyFile, caFile string) {
	t.Helper()
	certFile, keyFile, caFile = filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), filepath.Join(dir, "ca.crt")
	for f, b := range map[string][]byte{certFile: p.serverCertPEM, keyFile: p.serverKeyPEM, caFile: p.clientCA.pem} {
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return certFile, keyFile, caFile
}

// WriteIntermediate writes the enrollment CA (enroll-ca.crt, enroll-ca.key)
// into dir.
func (p *PKI) WriteIntermediate(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	keyDER, err := x509.MarshalECPrivateKey(p.intermediate.key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "enroll-ca.crt"), filepath.Join(dir, "enroll-ca.key")
	if err := os.WriteFile(certFile, p.intermediate.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}
