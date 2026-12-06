// Package server exposes the collected cluster pulse via the public
// Protobuf/gRPC contract (kubepulse.v1.PulseService).
package server

import (
	"context"
	"errors"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// Server implements kubepulse.v1.PulseServiceServer. It serves the latest
// pulse from the shared store (written by the leader agent).
type Server struct {
	kubepulsev1.UnimplementedPulseServiceServer
	store    *pulse.Store
	interval time.Duration
}

// New returns a PulseService server backed by store. RPCs fail with
// Unavailable until the leader has collected the first pulse.
func New(store *pulse.Store, interval time.Duration) *Server {
	return &Server{store: store, interval: interval}
}

// GetPulse returns the latest collected pulse.
func (s *Server) GetPulse(_ context.Context, _ *kubepulsev1.GetPulseRequest) (*kubepulsev1.Pulse, error) {
	p, ok := s.store.Get()
	if !ok {
		return nil, status.Error(codes.Unavailable, "no pulse collected yet (leader may not be elected)")
	}
	return toProto(p), nil
}

// WatchPulse sends the latest pulse right away (if one exists) and then
// every interval until the client disconnects.
func (s *Server) WatchPulse(_ *kubepulsev1.WatchPulseRequest, stream kubepulsev1.PulseService_WatchPulseServer) error {
	ctx := stream.Context()
	send := func() error {
		p, ok := s.store.Get()
		if !ok {
			return nil // wait for the first pulse
		}
		return stream.Send(toProto(p))
	}
	if err := send(); err != nil {
		return err
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := send(); err != nil {
				return err
			}
		}
	}
}

// Serve serves the gRPC API on lis and blocks until ctx is cancelled.
// The caller binds lis, so a taken port is reported before serving starts.
func Serve(ctx context.Context, lis net.Listener, srv *Server) error {
	grpcServer := grpc.NewServer()
	kubepulsev1.RegisterPulseServiceServer(grpcServer, srv)

	go func() {
		<-ctx.Done()
		grpcServer.GracefulStop()
	}()
	// A stop we triggered ourselves (ctx cancelled, possibly before Serve got
	// going, which yields grpc.ErrServerStopped) is a clean shutdown.
	if err := grpcServer.Serve(lis); err != nil && ctx.Err() == nil && !errors.Is(err, grpc.ErrServerStopped) {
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
