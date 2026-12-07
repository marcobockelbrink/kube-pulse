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
	"google.golang.org/protobuf/reflect/protoreflect"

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

func TestGetPulseCarriesStatus(t *testing.T) {
	store := &pulse.Store{}
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store.Set(pulse.Pulse{
		Timestamp: time.Now(), NodesTotal: 1, NodesReady: 1,
		Status:        pulse.StatusYellow,
		PodsCrashing:  5,
		CrashingPods:  []pulse.CrashingPod{{Namespace: "prod", Name: "api-0", Restarts: 14, Since: since}, {Namespace: "a", Name: "b"}},
		NotReadyNodes: []pulse.NotReadyNode{{Name: "n1", Reason: "KubeletNotReady"}},
	})
	srv := New(store, 30*time.Second)
	got, err := srv.GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != kubepulsev1.Status_STATUS_YELLOW || got.PodsCrashing != 5 || got.IntervalSeconds != 30 {
		t.Fatalf("status/crashing/interval wrong: %v", got)
	}
	if len(got.CrashingPods) != 2 || got.CrashingPods[0].Namespace != "prod" || got.CrashingPods[0].Restarts != 14 ||
		!got.CrashingPods[0].Since.AsTime().Equal(since) {
		t.Fatalf("crashing pods wrong: %v", got.CrashingPods)
	}
	if got.CrashingPods[1].Since != nil {
		t.Errorf("zero Since must be nil, got %v", got.CrashingPods[1].Since)
	}
	if len(got.NotReadyNodes) != 1 || got.NotReadyNodes[0].Name != "n1" || got.NotReadyNodes[0].Reason != "KubeletNotReady" || got.NotReadyNodes[0].Since != nil {
		t.Fatalf("not ready nodes wrong: %v", got.NotReadyNodes)
	}
}

func TestProtoFieldNumbersStable(t *testing.T) {
	want := map[string]int{
		"timestamp": 1, "pods_total": 2, "pods_running": 3, "pods_pending": 4, "pods_failed": 5,
		"pods_succeeded": 6, "pods_unknown": 7, "nodes_total": 8, "nodes_ready": 9,
		"status": 10, "not_ready_nodes": 11, "crashing_pods": 12, "pods_crashing": 13, "interval_seconds": 14,
	}
	fields := (&kubepulsev1.Pulse{}).ProtoReflect().Descriptor().Fields()
	for name, num := range want {
		f := fields.ByName(protoreflect.Name(name))
		if f == nil || int(f.Number()) != num {
			t.Errorf("field %s: want number %d, got %v", name, num, f)
		}
	}
}
