package server

import (
	"bytes"
	"crypto/tls"
	"encoding/pem"
	"log/slog"
	"net"
	"os"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

// v2 setup links rely on this: with the server CA appended to tls.crt, the
// enrollment listener sends it in the handshake, so the app can take it from
// there and check it against the link's fingerprint.
func TestServerSendsCAAppendedToTLSCert(t *testing.T) {
	pki := authtest.NewPKI(t)
	certFile, keyFile, caFile := pki.WriteFiles(t, t.TempDir())
	leaf, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, append(leaf, pki.ServerCAPEM()...), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := NewCertReloader(certFile, keyFile, caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", r.ServerOnlyTLSConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	conn, err := tls.Dial("tcp", ln.Addr().(*net.TCPAddr).String(), &tls.Config{
		RootCAs: pki.ServerCAPool(), ServerName: "localhost", NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS13,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peers := conn.ConnectionState().PeerCertificates
	caBlock, _ := pem.Decode(pki.ServerCAPEM())
	if len(peers) != 2 || !bytes.Equal(peers[1].Raw, caBlock.Bytes) {
		t.Fatalf("want leaf + server CA in the handshake, got %d certificates", len(peers))
	}
}
