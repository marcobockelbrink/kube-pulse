package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kubemobadmin/kube-pulse/internal/setuplink"
	"rsc.io/qr"
)

// runSetupLink prints the kubepulse://add link for the mobile app and, with
// --qr, the same link as a QR code. It reads the public server CA only; the
// link contains no secret and the command needs no cluster or login.
// By default the link is v2 (only the CA's SHA-256; the agent must send the
// CA in its TLS chain). --embed-ca writes v1 with the whole CA.
func runSetupLink(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("setup-link", flag.ContinueOnError)
	name := fs.String("name", "", "display name of the cluster in the app")
	addr := fs.String("addr", "", "agent address host:port")
	enrollAddr := fs.String("enroll-addr", "", "enrollment address host:port")
	issuer := fs.String("issuer", "", "OIDC issuer URL (https)")
	clientID := fs.String("client-id", "kube-pulse", "OIDC client ID")
	serverCA := fs.String("server-ca", "", "PEM file with the CA of the agent's server certificate")
	showQR := fs.Bool("qr", false, "also print the link as QR code")
	embedCA := fs.Bool("embed-ca", false, "embed the whole CA (link v1, for app versions without v2 support)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *serverCA == "" {
		return errors.New("--server-ca is required")
	}
	ca, err := loadServerCA(*serverCA)
	if err != nil {
		return err
	}
	l := setuplink.Link{
		Name: *name, Addr: *addr, EnrollAddr: *enrollAddr, Issuer: *issuer, ClientID: *clientID,
		CASHA256: sha256.Sum256(ca.Raw),
	}
	if *embedCA {
		l.ServerCA = ca
	}
	link, err := setuplink.Build(l)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, link)
	if !*showQR {
		return nil
	}
	return printQR(out, link)
}

// printQR prints link as a QR code (shared by setup-link and invite).
func printQR(out io.Writer, link string) error {
	code, err := qr.Encode(link, qr.L)
	if err != nil {
		return fmt.Errorf("qr: %w", err)
	}
	fmt.Fprint(out, "\n", renderQR(code), "\n")
	return nil
}

// loadServerCA reads the PEM CA of the agent's server certificate and checks
// that it is a CA (shared by setup-link and invite).
func loadServerCA(path string) (*x509.Certificate, error) {
	ca, err := readCA(path)
	if err != nil {
		return nil, err
	}
	if !ca.BasicConstraintsValid || !ca.IsCA {
		return nil, fmt.Errorf("setuplink: ca: %s is not a CA (BasicConstraints CA:true)", path)
	}
	return ca, nil
}

func readCA(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for {
		var blk *pem.Block
		blk, data = pem.Decode(data)
		if blk == nil {
			return nil, fmt.Errorf("%s: no certificate found", path)
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return c, nil
	}
}

// renderQR draws the code with Unicode half blocks, black on white (explicit
// colours, so it scans on light and dark terminals), with a 4-module quiet zone.
func renderQR(c *qr.Code) string {
	const quiet = 4
	dark := func(x, y int) bool {
		return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.Black(x, y)
	}
	var b strings.Builder
	for y := -quiet; y < c.Size+quiet; y += 2 {
		b.WriteString("\x1b[30;47m")
		for x := -quiet; x < c.Size+quiet; x++ {
			switch top, bot := dark(x, y), dark(x, y+1); {
			case top && bot:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bot:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String()
}
