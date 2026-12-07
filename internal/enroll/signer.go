// Package enroll issues device certificates after an OIDC login
// (EnrollService). Design: docs/superpowers/specs/2026-12-06-device-enrollment-design.md.
package enroll

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"time"
)

// Certificate parameters (see Global Constraints in the plan).
const (
	maxCSRSize     = 4 << 10
	deviceLifetime = 30 * 24 * time.Hour
	backdate       = time.Minute
)

var (
	// ErrInvalidCSR: the request is malformed, too large or uses another key type.
	ErrInvalidCSR = errors.New("invalid certificate signing request")
	// ErrCAExpired: the enrollment CA is not valid (anymore).
	ErrCAExpired = errors.New("enrollment CA not valid")
)

// Signer issues device certificates with the intermediate enrollment CA.
type Signer struct {
	ca  *x509.Certificate
	key crypto.Signer
	now func() time.Time
}

// NewSigner uses caCert/caKey (the enrollment CA); now may be nil.
func NewSigner(caCert *x509.Certificate, caKey crypto.Signer, now func() time.Time) *Signer {
	if now == nil {
		now = time.Now
	}
	return &Signer{ca: caCert, key: caKey, now: now}
}

// LoadSigner reads the enrollment CA certificate and key (PEM).
func LoadSigner(certFile, keyFile string) (*Signer, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load enrollment CA: %w", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse enrollment CA: %w", err)
	}
	if !cert.IsCA || !cert.MaxPathLenZero && cert.MaxPathLen != 0 {
		return nil, errors.New("enrollment CA must be a CA with pathlen 0")
	}
	key, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, errors.New("enrollment CA key cannot sign")
	}
	return NewSigner(cert, key, nil), nil
}

// NotAfter returns the expiry of the enrollment CA.
func (s *Signer) NotAfter() time.Time { return s.ca.NotAfter }

// Sign validates csrDER and issues a device certificate for (issuer, subject).
// Everything the CSR asks for except its public key is ignored. The result
// is [leaf, enrollment CA] in DER.
func (s *Signer) Sign(csrDER []byte, issuer, subject string) ([][]byte, time.Time, error) {
	pub, err := CSRPublicKey(csrDER)
	if err != nil {
		return nil, time.Time{}, err
	}

	now := s.now()
	if now.Before(s.ca.NotBefore) || !now.Before(s.ca.NotAfter) {
		return nil, time.Time{}, ErrCAExpired
	}
	notAfter := now.Add(deviceLifetime)
	if notAfter.After(s.ca.NotAfter) {
		notAfter = s.ca.NotAfter
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, time.Time{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "kube-pulse device"},
		NotBefore:             now.Add(-backdate),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		URIs: []*url.URL{{Scheme: "kubepulse", Host: issuer,
			Path: "/" + subject, RawPath: "/" + url.PathEscape(subject)}},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, s.ca, pub, s.key)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("sign device certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, time.Time{}, err
	}
	return [][]byte{der, s.ca.Raw}, leaf.NotAfter, nil
}

func parseLeaf(der []byte) (*x509.Certificate, error) { return x509.ParseCertificate(der) }

// CSRPublicKey validates csrDER (size, parse, self-signature) and returns its
// EC P-256 public key. The valid signature proves possession of the key.
func CSRPublicKey(csrDER []byte) (*ecdsa.PublicKey, error) {
	if len(csrDER) == 0 || len(csrDER) > maxCSRSize {
		return nil, fmt.Errorf("%w: size %d", ErrInvalidCSR, len(csrDER))
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCSR, err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("%w: signature", ErrInvalidCSR)
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: key must be EC P-256", ErrInvalidCSR)
	}
	return pub, nil
}
