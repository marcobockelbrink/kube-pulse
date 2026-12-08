package server

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

// ServeEnroll serves only the EnrollService on lis with server-side TLS (no
// client certificate) until ctx is cancelled. It uses the same limits as the
// PulseService and allows unary calls only.
func ServeEnroll(ctx context.Context, lis net.Listener, svc kubepulsev1.EnrollServiceServer, tlsCfg *tls.Config, maxConnsPerIP int) error {
	if tlsCfg == nil || svc == nil {
		_ = lis.Close()
		return errors.New("enroll server: TLS and service are required")
	}
	if maxConnsPerIP <= 0 {
		maxConnsPerIP = defaultMaxConnsPerIP
	}
	grpcServer := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsCfg)),
		grpc.MaxRecvMsgSize(maxRecvMsgSize+1024), // CSR (<= 4 KiB) plus framing
		grpc.MaxSendMsgSize(enrollMaxSendMsgSize),
		grpc.MaxHeaderListSize(maxHeaderListSize),
		grpc.MaxConcurrentStreams(4),
		grpc.ConnectionTimeout(connectionTimeout),
		grpc.StreamInterceptor(func(any, grpc.ServerStream, *grpc.StreamServerInfo, grpc.StreamHandler) error {
			return errors.New("streaming not supported")
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}),
		grpc.KeepaliveParams(keepalive.ServerParameters{MaxConnectionIdle: time.Minute, MaxConnectionAge: 5 * time.Minute, MaxConnectionAgeGrace: 30 * time.Second}),
	)
	kubepulsev1.RegisterEnrollServiceServer(grpcServer, svc)
	go func() {
		<-ctx.Done()
		grpcServer.GracefulStop()
	}()
	lis = newLimitListener(lis, maxConnections, maxConnsPerIP)
	if err := grpcServer.Serve(lis); err != nil && ctx.Err() == nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}
