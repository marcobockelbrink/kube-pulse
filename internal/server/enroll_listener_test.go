package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

type stubEnroll struct {
	kubepulsev1.UnimplementedEnrollServiceServer
}

func (stubEnroll) EnrollDevice(context.Context, *kubepulsev1.EnrollDeviceRequest) (*kubepulsev1.EnrollDeviceResponse, error) {
	return nil, status.Error(codes.Unauthenticated, "authentication required")
}

// Verhalten: Der Anmelde-Port nimmt Verbindungen ohne Client-Zertifikat an
// (nur Server-TLS), bietet nur den EnrollService an, und die Puls-API bleibt
// hart mTLS.
func TestEnrollListenerNoClientCertPulseStillMTLS(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	reloader, err := NewCertReloader(e.certFile, e.keyFile, e.caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		_ = ServeEnroll(ctx, lis, stubEnroll{}, reloader.ServerOnlyTLSConfig(), EnrollOptions{MaxConnsPerIP: 64})
	}()

	noCert := &tls.Config{RootCAs: e.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13}
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(noCert)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cctx, ccancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer ccancel()
	_, err = kubepulsev1.NewEnrollServiceClient(conn).EnrollDevice(cctx, &kubepulsev1.EnrollDeviceRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("enroll port must accept TLS without client cert and reach the service, got %v", err)
	}
	if _, err := kubepulsev1.NewPulseServiceClient(conn).GetPulse(cctx, &kubepulsev1.GetPulseRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("enroll port must not serve the PulseService, got %v", err)
	}
	if _, err := kubepulsev1.NewPulseServiceClient(conn).ListEvents(cctx, &kubepulsev1.ListEventsRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("enroll port must not serve ListEvents, got %v", err)
	}
	// pulse port still refuses connections without client certificate
	if _, err := e.client(t, nil).GetPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetPulseRequest{}); err == nil {
		t.Fatal("pulse port must still require a client certificate")
	}
}
