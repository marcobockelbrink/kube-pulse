package server

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

func startTestServer(t *testing.T, store *pulse.Store) kubepulsev1.PulseServiceClient {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, New(store, 50*time.Millisecond))
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	conn, err := grpc.NewClient("passthrough://bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return kubepulsev1.NewPulseServiceClient(conn)
}

func TestGetPulse(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 1, PodsRunning: 1, NodesTotal: 1, NodesReady: 1})
	client := startTestServer(t, store)

	p, err := client.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err != nil {
		t.Fatalf("GetPulse: %v", err)
	}
	if p.PodsTotal != 1 || p.PodsRunning != 1 || p.NodesTotal != 1 || p.NodesReady != 1 {
		t.Errorf("unexpected pulse: %+v", p)
	}
	if p.Timestamp == nil {
		t.Error("timestamp missing")
	}
}

func TestGetPulseUnavailableWhenEmpty(t *testing.T) {
	client := startTestServer(t, &pulse.Store{})
	_, err := client.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable, got %v", err)
	}
}

func TestWatchPulseStreams(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 1, PodsPending: 1})
	client := startTestServer(t, store)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	stream, err := client.WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatalf("WatchPulse: %v", err)
	}
	p, err := stream.Recv()
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if p.PodsTotal != 1 || p.PodsPending != 1 {
		t.Errorf("unexpected streamed pulse: %+v", p)
	}
}

// Verhalten: Wer WatchPulse öffnet, bekommt den vorhandenen Puls sofort und
// wartet nicht erst ein ganzes Intervall (Default 30s) auf den ersten Wert.
func TestWatchPulseSendsCurrentPulseImmediately(t *testing.T) {
	store := &pulse.Store{}
	store.Set(pulse.Pulse{Timestamp: time.Now(), PodsTotal: 3})

	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, New(store, time.Minute))
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient("passthrough://bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stream, err := kubepulsev1.NewPulseServiceClient(conn).WatchPulse(ctx, &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatalf("WatchPulse: %v", err)
	}
	p, err := stream.Recv()
	if err != nil {
		t.Fatalf("no pulse within 1s although one was stored (interval 1m): %v", err)
	}
	if p.PodsTotal != 3 {
		t.Errorf("unexpected pulse: %+v", p)
	}
}
