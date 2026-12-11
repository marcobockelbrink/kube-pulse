package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/setuplink"
)

func writeCA(t *testing.T, isCA bool) (string, *x509.Certificate) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "t"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: isCA, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return p, c
}

func baseArgs(ca string) []string {
	return []string{"--name", "Prod", "--addr", "kp.example.com:9090", "--enroll-addr", "kp.example.com:9443",
		"--issuer", "https://idp.example.com", "--client-id", "ios", "--server-ca", ca}
}

func TestSetupLinkPrintsParsableLink(t *testing.T) {
	ca, cert := writeCA(t, true)
	var out bytes.Buffer
	if err := runSetupLink(baseArgs(ca), &out); err != nil {
		t.Fatal(err)
	}
	l, err := setuplink.Parse(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatalf("output is not a valid link: %v\n%s", err, out.String())
	}
	// Default is v2: only the CA's fingerprint, not the CA itself.
	if l.Name != "Prod" || l.ClientID != "ios" || l.ServerCA != nil || l.CASHA256 != sha256.Sum256(cert.Raw) {
		t.Fatalf("unexpected link %+v", l)
	}
	if !strings.HasPrefix(out.String(), "kubepulse://add?v=2&") {
		t.Fatalf("want a v2 link, got %s", out.String())
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Fatal("no QR requested, output must be plain text")
	}
}

// --embed-ca keeps the v1 link with the whole CA for older app builds.
func TestSetupLinkEmbedCAGivesV1(t *testing.T) {
	ca, cert := writeCA(t, true)
	var out bytes.Buffer
	if err := runSetupLink(append(baseArgs(ca), "--embed-ca"), &out); err != nil {
		t.Fatal(err)
	}
	l, err := setuplink.Parse(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "kubepulse://add?v=1&") || l.ServerCA == nil || !l.ServerCA.Equal(cert) {
		t.Fatalf("want a v1 link with the CA, got %s", out.String())
	}
}

func TestSetupLinkQR(t *testing.T) {
	ca, _ := writeCA(t, true)
	var out bytes.Buffer
	if err := runSetupLink(append(baseArgs(ca), "--qr"), &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.HasPrefix(s, "kubepulse://add?") || !strings.Contains(s, "█") || !strings.Contains(s, "▀") {
		t.Fatalf("expected link followed by half-block QR, got:\n%s", s)
	}
}

func TestSetupLinkRejectsBadInput(t *testing.T) {
	leaf, _ := writeCA(t, false)
	ca, _ := writeCA(t, true)
	for name, args := range map[string][]string{
		"no ca flag":   {"--name", "x"},
		"leaf as ca":   baseArgs(leaf),
		"missing file": baseArgs("/nonexistent/ca.pem"),
		"http issuer":  append(baseArgs(ca), "--issuer", "http://idp.example.com"),
	} {
		err := runSetupLink(args, new(bytes.Buffer))
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		for name2, kw := range map[string]string{"http issuer": "issuer", "leaf as ca": "ca"} {
			if name == name2 && !strings.HasPrefix(err.Error(), "setuplink: "+kw+":") {
				t.Errorf("%s: want %s error, got %v", name, kw, err)
			}
		}
	}
}
