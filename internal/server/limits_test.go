package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// pulseOfSize returns a pulse whose GetPulse response is at least size bytes.
func pulseOfSize(t *testing.T, size int) pulse.Pulse {
	t.Helper()
	pod := pulse.CrashingPod{Namespace: strings.Repeat("n", 63), Name: strings.Repeat("p", 253), Restarts: 9, Since: time.Now()}
	p := pulse.Pulse{Timestamp: time.Now()}
	// bytes one more crashing pod adds to the response
	one := proto.Size(toProto(pulse.Pulse{CrashingPods: []pulse.CrashingPod{pod, pod}}, time.Second)) -
		proto.Size(toProto(pulse.Pulse{CrashingPods: []pulse.CrashingPod{pod}}, time.Second))
	n := size/one + 1
	p.CrashingPods = make([]pulse.CrashingPod, n)
	for i := range p.CrashingPods {
		p.CrashingPods[i] = pod
	}
	if got := proto.Size(toProto(p, time.Second)); got < size {
		t.Fatalf("pulse too small: %d < %d", got, size)
	}
	return p
}

// Verhalten: Die Puls-API sendet Antworten bis 8 MiB (größte legitime
// Antwort, ListEvents, ≈ 3,5 MB); größere Antworten bricht der Server mit
// ResourceExhausted ab, auch wenn der Client mehr annehmen würde.
func TestPulseServerSendLimit(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	client := e.client(t, &c)
	tok := e.token(t, "alice", time.Hour)
	bigRecv := grpc.MaxCallRecvMsgSize(64 << 20)

	e.store.Set(pulseOfSize(t, 7<<20))
	if _, err := client.GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{}, bigRecv); err != nil {
		t.Fatalf("7 MiB response must be sent, got %v", err)
	}

	e.store.Set(pulseOfSize(t, 9<<20))
	_, err := client.GetPulse(withToken(tok), &kubepulsev1.GetPulseRequest{}, bigRecv)
	if code(err) != codes.ResourceExhausted {
		t.Fatalf("9 MiB response must fail with ResourceExhausted, got %v", err)
	}
}

type sizedEnroll struct {
	kubepulsev1.UnimplementedEnrollServiceServer
	size int
}

func (s sizedEnroll) EnrollDevice(context.Context, *kubepulsev1.EnrollDeviceRequest) (*kubepulsev1.EnrollDeviceResponse, error) {
	return &kubepulsev1.EnrollDeviceResponse{CertificateChainDer: [][]byte{make([]byte, s.size)}}, nil
}

func enrollCall(t *testing.T, e *secureEnv, size int) error {
	t.Helper()
	return enrollCallWith(t, e, size, &kubepulsev1.EnrollDeviceRequest{})
}

func enrollCallWith(t *testing.T, e *secureEnv, size int, req *kubepulsev1.EnrollDeviceRequest) error {
	t.Helper()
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
		_ = ServeEnroll(ctx, lis, sizedEnroll{size: size}, reloader.ServerOnlyTLSConfig(), EnrollOptions{MaxConnsPerIP: 64})
	}()

	cfg := &tls.Config{RootCAs: e.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13}
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cctx, ccancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer ccancel()
	_, err = kubepulsev1.NewEnrollServiceClient(conn).EnrollDevice(cctx, req, grpc.MaxCallRecvMsgSize(64<<20))
	return err
}

// Verhalten: Der Anmelde-Port sendet höchstens 64 KiB (Zertifikatskette,
// wenige KiB); größere Antworten bricht der Server mit ResourceExhausted ab.
func TestEnrollServerSendLimit(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	if err := enrollCall(t, e, 32<<10); err != nil {
		t.Fatalf("32 KiB response must be sent, got %v", err)
	}
	if err := enrollCall(t, e, 65<<10); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("65 KiB response must fail with ResourceExhausted, got %v", err)
	}
}

// Verhalten: Eine Anmeldung mit größtem CSR (4 KiB) und einem ID-Token bis
// 8 KiB (Zitadel mit Rollen und Profil) kommt an; deutlich größere Anfragen
// bricht der Server mit ResourceExhausted ab.
func TestEnrollServerRecvLimitFitsIDToken(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	ok := &kubepulsev1.EnrollDeviceRequest{CsrDer: make([]byte, 4<<10), IdToken: strings.Repeat("a", 8<<10)}
	if err := enrollCallWith(t, e, 1, ok); err != nil {
		t.Fatalf("4 KiB CSR plus 8 KiB ID token must arrive, got %v", err)
	}
	big := &kubepulsev1.EnrollDeviceRequest{CsrDer: make([]byte, 4<<10), IdToken: strings.Repeat("a", 32<<10)}
	if err := enrollCallWith(t, e, 1, big); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("36 KiB request must fail with ResourceExhausted, got %v", err)
	}
}

// Verhalten: Mehrere authorization-Header werden abgewiesen (fail closed);
// das Audit-Log nennt dafür einen eigenen Grund.
func TestMultipleAuthorizationHeadersRejectedWithReason(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	tok := e.token(t, "alice", time.Hour)
	two := func() context.Context {
		return metadata.AppendToOutgoingContext(withToken(tok), "authorization", "Bearer "+tok)
	}

	_, err := e.client(t, &c).GetPulse(two(), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.Unauthenticated {
		t.Fatalf("unary: two authorization headers must be rejected, got %v", err)
	}
	stream, err := e.client(t, &c).WatchPulse(two(), &kubepulsev1.WatchPulseRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	if code(err) != codes.Unauthenticated {
		t.Fatalf("stream: two authorization headers must be rejected, got %v", err)
	}
	if strings.Contains(status.Convert(err).Message(), "multiple") {
		t.Error("reason must not be sent to the client")
	}
	if n := strings.Count(e.logs.String(), `reason="multiple authorization headers"`); n != 2 {
		t.Errorf("audit must carry the reason for both calls, found %d:\n%s", n, e.logs.String())
	}
}
