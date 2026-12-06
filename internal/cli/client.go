package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

// ServerTLS returns a TLS 1.3 client config trusting serverCAFile (empty =
// system CAs), optionally with a device certificate.
func ServerTLS(serverCAFile, serverName string, device *tls.Certificate) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, ServerName: serverName}
	if serverCAFile != "" {
		pemData, err := os.ReadFile(serverCAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("%s: no certificate found", serverCAFile)
		}
		cfg.RootCAs = pool
	}
	if device != nil {
		cfg.Certificates = []tls.Certificate{*device}
	}
	return cfg, nil
}

func withBearer(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

// Enroll creates a new device key (EC P-256), sends a CSR to the agent's
// enrollment endpoint and stores key and certificate chain.
func Enroll(ctx context.Context, st *Store, addr string, tlsCfg *tls.Config, accessToken string) (time.Time, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return time.Time{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return time.Time{}, err
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = conn.Close() }()
	resp, err := kubepulsev1.NewEnrollServiceClient(conn).EnrollDevice(withBearer(ctx, accessToken), &kubepulsev1.EnrollDeviceRequest{CsrDer: csr})
	if err != nil {
		return time.Time{}, err
	}
	if len(resp.CertificateChainDer) == 0 {
		return time.Time{}, errors.New("empty certificate chain")
	}
	var chainPEM []byte
	for _, der := range resp.CertificateChainDer {
		chainPEM = append(chainPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return time.Time{}, err
	}
	if err := st.SaveDevice(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), chainPEM); err != nil {
		return time.Time{}, err
	}
	return resp.NotAfter.AsTime(), nil
}

func pulseClient(addr string, tlsCfg *tls.Config) (kubepulsev1.PulseServiceClient, func(), error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	if err != nil {
		return nil, nil, err
	}
	return kubepulsev1.NewPulseServiceClient(conn), func() { _ = conn.Close() }, nil
}

// GetPulse reads one pulse with device certificate and token.
func GetPulse(ctx context.Context, addr string, tlsCfg *tls.Config, accessToken string) (*kubepulsev1.Pulse, error) {
	c, closeFn, err := pulseClient(addr, tlsCfg)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	return c.GetPulse(withBearer(ctx, accessToken), &kubepulsev1.GetPulseRequest{})
}

// WatchPulse streams pulses to fn until ctx ends or the stream fails.
func WatchPulse(ctx context.Context, addr string, tlsCfg *tls.Config, accessToken string, fn func(*kubepulsev1.Pulse)) error {
	c, closeFn, err := pulseClient(addr, tlsCfg)
	if err != nil {
		return err
	}
	defer closeFn()
	stream, err := c.WatchPulse(withBearer(ctx, accessToken), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		return err
	}
	for {
		p, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		fn(p)
	}
}
