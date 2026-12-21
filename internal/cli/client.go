package cli

import (
	"context"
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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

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

// Enroll sends a CSR for the store's device key (the key accessToken is bound
// to via DPoP) to the agent's enrollment endpoint and stores the returned
// certificate chain. idToken is the ID token of the same login ("" if none);
// the agent takes the login time from it when the access token has none.
func Enroll(ctx context.Context, st *Store, addr string, tlsCfg *tls.Config, accessToken, idToken string) (time.Time, error) {
	key, err := st.Key()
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
	resp, err := kubepulsev1.NewEnrollServiceClient(conn).EnrollDevice(withBearer(ctx, accessToken), &kubepulsev1.EnrollDeviceRequest{CsrDer: csr, IdToken: idToken})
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
	if err := st.SaveDevice(key, chainPEM); err != nil {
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

// ListEvents reads the traffic-light history of the replica that answers,
// optionally only entries at or after since (zero = all).
func ListEvents(ctx context.Context, addr string, tlsCfg *tls.Config, accessToken string, since time.Time) (*kubepulsev1.ListEventsResponse, error) {
	c, closeFn, err := pulseClient(addr, tlsCfg)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	return c.ListEvents(withBearer(ctx, accessToken), eventsRequest(since))
}

// eventsRequest asks for node entries too; agents before them ignore the flag.
func eventsRequest(since time.Time) *kubepulsev1.ListEventsRequest {
	req := &kubepulsev1.ListEventsRequest{IncludeNodeEvents: true}
	if !since.IsZero() {
		req.Since = timestamppb.New(since)
	}
	return req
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

// WatchWithRefresh keeps a pulse stream running: when the server ends it
// because the token expired or the stream reached its maximum lifetime, it
// fetches a token via tokenFn and reconnects (with backoff, starting at
// minBackoff). It stops on ctx cancellation, on other errors, or after 5
// consecutive reconnects without receiving a pulse.
func WatchWithRefresh(ctx context.Context, addr string, tlsCfg *tls.Config, tokenFn func(context.Context) (string, error), fn func(*kubepulsev1.Pulse), minBackoff time.Duration) error {
	backoff, failures := minBackoff, 0
	for {
		tok, err := tokenFn(ctx)
		if err != nil {
			return err
		}
		received := false
		err = WatchPulse(ctx, addr, tlsCfg, tok, func(p *kubepulsev1.Pulse) { received = true; fn(p) })
		if ctx.Err() != nil {
			return nil
		}
		switch status.Code(err) {
		case codes.Unauthenticated, codes.Unavailable:
		default:
			return err
		}
		if received {
			failures, backoff = 0, minBackoff
		} else if failures++; failures >= 5 {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

// FreshAccessToken returns an access token whose login is fresh enough for
// device enrollment and the ID token of a new login ("" when a stored session
// is reused: its access token carries auth_time itself). It starts a forced
// re-authentication if the stored session is missing, cannot be refreshed or
// is too old. cfg.Issuer is used
// when there is no stored session.
func FreshAccessToken(ctx context.Context, st *Store, cfg LoginConfig) (accessToken, idToken string, err error) {
	// With an explicit issuer, a session of another issuer is never used: the
	// mismatch error leads to a fresh login at cfg.Issuer.
	if tok, err := CurrentTokenFor(ctx, st, cfg.HTTPClient, cfg.Issuer, cfg.Warnings); err == nil && !NeedsFreshLogin(tok.AccessToken, time.Now()) {
		return tok.AccessToken, "", nil
	}
	if sess, err := st.LoadSession(); err == nil && cfg.Issuer == "" {
		cfg.Issuer, cfg.ClientID = sess.Issuer, sess.ClientID
	}
	if cfg.Issuer == "" {
		return "", "", errors.New("no login yet: --issuer is required")
	}
	cfg.Fresh = true
	if cfg.Key == nil {
		key, err := st.Key()
		if err != nil {
			return "", "", err
		}
		cfg.Key = key
	}
	tok, err := Login(ctx, cfg)
	if err != nil {
		return "", "", err
	}
	if err := st.SaveSession(NewSession(cfg, tok)); err != nil {
		return "", "", err
	}
	id, _ := tok.Extra("id_token").(string)
	return tok.AccessToken, id, nil
}
