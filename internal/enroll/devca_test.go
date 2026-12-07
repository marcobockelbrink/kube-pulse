package enroll

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/setuplink"
)

// Verhalten: Die Dev-Server-CA, die Marco auf dem iPhone als Root installiert,
// ist eine echte, eng begrenzte CA (pathlen 0, Name Constraints nur für die
// Dev-Namen und die angegebenen Extra-SANs), der setuplink vertraut, und das
// Server-Zertifikat prüft sich gegen sie.
func TestDevCertsServerCAIsConstrained(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := filepath.Join(t.TempDir(), "certs")
	if out, err := exec.Command("../../hack/dev-certs.sh", dir, "kc", "IP:192.168.0.189", "DNS:mac.local").CombinedOutput(); err != nil {
		t.Fatalf("dev-certs.sh: %v\n%s", err, out)
	}
	load := func(name string) *x509.Certificate {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		blk, _ := pem.Decode(b)
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	ca, leaf := load("server-ca.crt"), load("tls.crt")
	if _, err := os.Stat(filepath.Join(dir, "server-ca.key")); !os.IsNotExist(err) {
		t.Errorf("server-ca.key must be deleted after signing (stat err: %v)", err)
	}

	if !ca.BasicConstraintsValid || !ca.IsCA || ca.MaxPathLen != 0 || !ca.MaxPathLenZero {
		t.Errorf("server CA must be CA:TRUE pathlen 0: valid=%v ca=%v len=%d zero=%v", ca.BasicConstraintsValid, ca.IsCA, ca.MaxPathLen, ca.MaxPathLenZero)
	}
	if ca.KeyUsage != x509.KeyUsageCertSign|x509.KeyUsageCRLSign {
		t.Errorf("server CA key usage = %v, want certSign|cRLSign", ca.KeyUsage)
	}
	var ranges []string
	for _, r := range ca.PermittedIPRanges {
		ranges = append(ranges, r.String())
	}
	for _, want := range []string{"192.168.0.189/32", "127.0.0.1/32"} {
		if !slices.Contains(ranges, want) {
			t.Errorf("PermittedIPRanges %v lacks %s", ranges, want)
		}
	}
	for _, want := range []string{"host.docker.internal", "localhost", "kube-pulse.kube-pulse.svc", "mac.local"} {
		if !slices.Contains(ca.PermittedDNSDomains, want) {
			t.Errorf("PermittedDNSDomains %v lacks %s", ca.PermittedDNSDomains, want)
		}
	}
	if !ca.PermittedDNSDomainsCritical {
		t.Error("name constraints must be critical")
	}

	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for _, o := range []x509.VerifyOptions{
		{Roots: roots, DNSName: "host.docker.internal"},
		{Roots: roots, DNSName: "192.168.0.189"},
		{Roots: roots, DNSName: "mac.local"},
	} {
		if _, err := leaf.Verify(o); err != nil {
			t.Errorf("server leaf for %s: %v", o.DNSName, err)
		}
	}

	if slices.Contains(ca.PermittedDNSDomains, "example.com") {
		t.Error("example.com must not be permitted")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "example.com"}); err == nil {
		t.Error("leaf must not verify for example.com")
	}

	link, err := setuplink.Build(setuplink.Link{
		Name: "dev", Addr: "192.168.0.189:19090", EnrollAddr: "192.168.0.189:19443",
		Issuer: "https://192.168.0.189:8443/realms/kube-pulse", ClientID: "kube-pulse", ServerCA: ca,
	})
	if err != nil {
		t.Fatalf("setuplink.Build: %v", err)
	}
	if _, err := setuplink.Parse(link); err != nil {
		t.Errorf("setuplink.Parse rejects dev CA link: %v", err)
	}
}

// Verhalten: Zu weite oder nicht unterstützte Extra-SANs (ganze TLD, IPv6) werden
// abgelehnt, bevor irgendetwas geschrieben wird; eine Name Constraint auf eine
// ganze TLD würde das auf dem iPhone installierte Root zu weit öffnen.
func TestDevCertsRejectsUnsafeSANs(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	for _, san := range []string{"DNS:com", "DNS:local", "DNS:.", "DNS:.example.com", "DNS:example.com.", "IP:fd00::1", "IP:300.1.1.1", "IP:1.2.3"} {
		dir := filepath.Join(t.TempDir(), "certs")
		out, err := exec.Command("../../hack/dev-certs.sh", dir, "kc", san).CombinedOutput()
		if err == nil {
			t.Errorf("%s: dev-certs.sh succeeded, want failure", san)
			continue
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%s: wrote %d files before failing (%s)", san, len(entries), out)
		}
	}
}
