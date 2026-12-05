package server

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

func startTestServer(t *testing.T, cs *fake.Clientset) kubepulsev1.PulseServiceClient {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, New(func() kubernetes.Interface { return cs }, 50*time.Millisecond))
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
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
	)
	client := startTestServer(t, cs)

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

func TestWatchPulseStreams(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodPending}},
	)
	client := startTestServer(t, cs)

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

func TestGetPulseUnavailableWithoutClientset(t *testing.T) {
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, New(func() kubernetes.Interface { return nil }, time.Second))
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient("passthrough://bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	_, err = kubepulsev1.NewPulseServiceClient(conn).GetPulse(context.Background(), &kubepulsev1.GetPulseRequest{})
	if err == nil {
		t.Fatal("expected Unavailable error, got nil")
	}
}
