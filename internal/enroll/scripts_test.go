package enroll

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
)

// Verhalten: Die Skripte erzeugen eine Kette, die der Agent so akzeptiert:
// Gerät → Zwischen-CA → Root, nur clientAuth, Identität aus der SAN, und die
// Zwischen-CA lässt sich als Signer laden.
func TestDevCertsScriptOutputAccepted(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := filepath.Join(t.TempDir(), "certs")
	out, err := exec.Command("../../hack/dev-certs.sh", dir, "kc", "a/b #c").CombinedOutput()
	if err != nil {
		t.Fatalf("dev-certs.sh: %v\n%s", err, out)
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	pair, err := tls.X509KeyPair(read("device.crt"), read("device.key"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pair.Certificate) != 2 {
		t.Fatalf("device.crt must contain leaf + intermediate, got %d", len(pair.Certificate))
	}
	leaf, _ := x509.ParseCertificate(pair.Certificate[0])
	inter, _ := x509.ParseCertificate(pair.Certificate[1])
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(read("ca.crt")) {
		t.Fatal("ca.crt")
	}
	inters := x509.NewCertPool()
	inters.AddCert(inter)
	chains, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inters, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if err != nil || len(chains[0]) != 3 {
		t.Fatalf("chain: %v (%d)", err, len(chains))
	}
	id, err := auth.IdentityFromCert(leaf)
	if err != nil || id.Issuer != "kc" || id.Subject != "a/b #c" {
		t.Fatalf("identity: %+v %v", id, err)
	}
	if _, err := LoadSigner(filepath.Join(dir, "enroll-ca.crt"), filepath.Join(dir, "enroll-ca.key")); err != nil {
		t.Fatalf("enroll CA not loadable as signer: %v", err)
	}
	// the root must not be usable as signer (not pathlen 0 intermediate)
	block, _ := pem.Decode(read("ca.crt"))
	root, _ := x509.ParseCertificate(block.Bytes)
	if root.MaxPathLenZero {
		t.Error("root unexpectedly pathlen 0")
	}
	// sign-client-csr.sh refuses to sign with the root
	csrPath := filepath.Join(dir, "x.csr")
	if err := os.WriteFile(csrPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrFor(t, p256(t), nil)}), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("../../hack/sign-client-csr.sh", csrPath, "kc", "x", filepath.Join(dir, "ca.crt"), filepath.Join(dir, "client-ca.key"), filepath.Join(dir, "x.crt")).CombinedOutput(); err == nil {
		t.Fatalf("signing with the root must be refused:\n%s", out)
	}
}

// Verhalten: Eine mit hack/issue-enrollment-ca.sh ausgestellte Zwischen-CA
// erlaubt immer auch den Host "invite": ein damit unterschriebenes
// Einladungs-Zertifikat prüft sich gegen die Root, und PermitsInvites ist
// zufrieden. "invite" als Issuer-Name lehnt das Skript ab.
func TestIssueEnrollmentCAPermitsInvites(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := filepath.Join(t.TempDir(), "certs")
	if out, err := exec.Command("../../hack/dev-certs.sh", dir, "kc", "alice").CombinedOutput(); err != nil {
		t.Fatalf("dev-certs.sh: %v\n%s", err, out)
	}
	s, err := LoadSigner(filepath.Join(dir, "enroll-ca.crt"), filepath.Join(dir, "enroll-ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PermitsInvites(); err != nil {
		t.Fatalf("script CA must permit invites: %v", err)
	}
	chain, _, err := s.SignInvite(csrFor(t, p256(t), nil), "anna", testDeviceID)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(chain[0])
	inter, _ := x509.ParseCertificate(chain[1])
	rootPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(rootPEM)
	inters := x509.NewCertPool()
	inters.AddCert(inter)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inters, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("invite certificate from the script CA does not verify: %v", err)
	}

	out, err := exec.Command("../../hack/issue-enrollment-ca.sh", filepath.Join(dir, "ca.crt"), filepath.Join(dir, "client-ca.key"),
		filepath.Join(t.TempDir(), "x"), "kc", "invite").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "invite") || !strings.Contains(string(out), "reserviert") {
		t.Fatalf("issuer name invite must be refused as reserved, got %v:\n%s", err, out)
	}
}
