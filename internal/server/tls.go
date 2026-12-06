package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"
	"time"
)

// CertReloader serves the current server certificate and client CA and
// reloads them when the files change (e.g. rotated by cert-manager).
// An invalid new file is ignored; the previous material stays active.
type CertReloader struct {
	certFile, keyFile, caFile string
	logger                    *slog.Logger

	cert    atomic.Pointer[tls.Certificate]
	pool    atomic.Pointer[x509.CertPool]
	modTime time.Time
}

// NewCertReloader loads the files once; it fails if any of them is invalid.
func NewCertReloader(certFile, keyFile, caFile string, logger *slog.Logger) (*CertReloader, error) {
	r := &CertReloader{certFile: certFile, keyFile: keyFile, caFile: caFile, logger: logger}
	if err := r.load(); err != nil {
		return nil, err
	}
	r.modTime = r.latestModTime()
	return r, nil
}

func (r *CertReloader) load() error {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("load server certificate: %w", err)
	}
	caPEM, err := os.ReadFile(r.caFile)
	if err != nil {
		return fmt.Errorf("read client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("client CA %s: no certificate found", r.caFile)
	}
	r.cert.Store(&cert)
	r.pool.Store(pool)
	return nil
}

func (r *CertReloader) latestModTime() time.Time {
	var latest time.Time
	for _, f := range []string{r.certFile, r.keyFile, r.caFile} {
		if st, err := os.Stat(f); err == nil && st.ModTime().After(latest) {
			latest = st.ModTime()
		}
	}
	return latest
}

// Run checks the files every interval until ctx is done.
func (r *CertReloader) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m := r.latestModTime()
			if !m.After(r.modTime) {
				continue
			}
			if err := r.load(); err != nil {
				// e.g. cert and key written one after the other: retry next tick
				r.logger.Warn("TLS material changed but is not valid (yet), keeping the previous one", slog.Any("error", err))
				continue
			}
			r.modTime = m
			r.logger.Info("TLS material reloaded")
		}
	}
}

// TLSConfig requires TLS 1.3 and a client certificate signed by the client CA.
func (r *CertReloader) TLSConfig() *tls.Config {
	base := &tls.Config{MinVersion: tls.VersionTLS13}
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{*r.cert.Load()},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    r.pool.Load(),
			NextProtos:   []string{"h2"},
			// Device certificates must come from an intermediate (enrollment)
			// CA; the root only signs intermediates. A chain leaf -> root is
			// rejected.
			VerifyConnection: requireIntermediate,
		}, nil
	}
	return base
}

// ServerOnlyTLSConfig is TLS 1.3 with the server certificate and no client
// certificate (enrollment listener).
func (r *CertReloader) ServerOnlyTLSConfig() *tls.Config {
	base := &tls.Config{MinVersion: tls.VersionTLS13}
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{*r.cert.Load()},
			ClientAuth:   tls.NoClientCert,
			NextProtos:   []string{"h2"},
		}, nil
	}
	return base
}

func requireIntermediate(cs tls.ConnectionState) error {
	if len(cs.VerifiedChains) == 0 {
		return errors.New("no verified client certificate chain")
	}
	for _, chain := range cs.VerifiedChains {
		if len(chain) < 3 {
			return errors.New("device certificate must be issued by an intermediate CA")
		}
	}
	return nil
}
