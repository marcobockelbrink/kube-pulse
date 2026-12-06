// Package server exposes the collected cluster pulse via the public
// Protobuf/gRPC contract (kubepulse.v1.PulseService).
package server

import (
	"context"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/client-go/kubernetes"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// Server implements kubepulse.v1.PulseServiceServer. The clientset is provided
// lazily so the agent can (re)connect while the gRPC server is already up.
type Server struct {
	kubepulsev1.UnimplementedPulseServiceServer
	clientset func() kubernetes.Interface
	interval  time.Duration
}

// New returns a PulseService server. clientset may return nil while the agent
// is not connected yet; RPCs then fail with Unavailable.
func New(clientset func() kubernetes.Interface, interval time.Duration) *Server {
	return &Server{clientset: clientset, interval: interval}
}

// GetPulse returns a one-shot snapshot of the cluster pulse.
func (s *Server) GetPulse(ctx context.Context, _ *kubepulsev1.GetPulseRequest) (*kubepulsev1.Pulse, error) {
	cs := s.clientset()
	if cs == nil {
		return nil, status.Error(codes.Unavailable, "agent not connected to kubernetes API yet")
	}
	p, err := pulse.Collect(ctx, cs)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "collect pulse: %v", err)
	}
	return toProto(p), nil
}

// WatchPulse streams a Pulse every interval until the client disconnects.
func (s *Server) WatchPulse(_ *kubepulsev1.WatchPulseRequest, stream kubepulsev1.PulseService_WatchPulseServer) error {
	ctx := stream.Context()
	cs := s.clientset()
	if cs == nil {
		return status.Error(codes.Unavailable, "agent not connected to kubernetes API yet")
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			p, err := pulse.Collect(ctx, cs)
			if err != nil {
				return status.Errorf(codes.Internal, "collect pulse: %v", err)
			}
			if err := stream.Send(toProto(p)); err != nil {
				return err
			}
		}
	}
}

// Serve starts the gRPC server on addr and blocks until ctx is cancelled.
func Serve(ctx context.Context, addr string, srv *Server) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, srv)

	go func() {
		<-ctx.Done()
		grpcServer.GracefulStop()
	}()
	if err := grpcServer.Serve(lis); err != nil {
		return err
	}
	return nil
}

func toProto(p pulse.Pulse) *kubepulsev1.Pulse {
	return &kubepulsev1.Pulse{
		Timestamp:     timestamppb.New(p.Timestamp),
		PodsTotal:     int32(p.PodsTotal),
		PodsRunning:   int32(p.PodsRunning),
		PodsPending:   int32(p.PodsPending),
		PodsFailed:    int32(p.PodsFailed),
		PodsSucceeded: int32(p.PodsSucceeded),
		PodsUnknown:   int32(p.PodsUnknown),
		NodesTotal:    int32(p.NodesTotal),
		NodesReady:    int32(p.NodesReady),
	}
}
