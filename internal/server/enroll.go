package server

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

// EnrollOptions configures the enrollment server.
type EnrollOptions struct {
	MaxConnsPerIP int          // concurrent connections per source IP (default 64)
	MinAppLevel   int          // lowest app protocol level served (default version.MinAppLevel)
	Logger        *slog.Logger // audit of calls rejected before the service (default slog.Default())
}

// enrollMaxRecvMsgSize bounds an enrollment request: CSR (<= 4 KiB), the
// optional ID token of the login (<= 8 KiB; Zitadel with roles and profile
// claims) and framing.
const enrollMaxRecvMsgSize = maxRecvMsgSize + 8<<10 + 1<<10

// ServeEnroll serves only the EnrollService on lis with server-side TLS (no
// client certificate) until ctx is cancelled. It uses the same limits as the
// PulseService (except the larger request, see enrollMaxRecvMsgSize) and
// allows unary calls only.
func ServeEnroll(ctx context.Context, lis net.Listener, svc kubepulsev1.EnrollServiceServer, tlsCfg *tls.Config, opts EnrollOptions) error {
	if tlsCfg == nil || svc == nil {
		_ = lis.Close()
		return errors.New("enroll server: TLS and service are required")
	}
	if opts.MaxConnsPerIP <= 0 {
		opts.MaxConnsPerIP = defaultMaxConnsPerIP
	}
	grpcServer := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsCfg)),
		grpc.MaxRecvMsgSize(enrollMaxRecvMsgSize),
		grpc.MaxSendMsgSize(enrollMaxSendMsgSize),
		grpc.MaxHeaderListSize(maxHeaderListSize),
		grpc.MaxConcurrentStreams(4),
		grpc.ConnectionTimeout(connectionTimeout),
		grpc.UnaryInterceptor(enrollProtocolInterceptor(opts.MinAppLevel, opts.Logger)),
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
	lis = newLimitListener(lis, maxConnections, opts.MaxConnsPerIP)
	if err := grpcServer.Serve(lis); err != nil && ctx.Err() == nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// enrollProtocolInterceptor rejects too old or broken apps before the
// EnrollService (and with it the token check) runs, with one audit line per
// rejection. Accepted calls are audited by the service itself.
func enrollProtocolInterceptor(minApp int, logger *slog.Logger) grpc.UnaryServerInterceptor {
	if logger == nil {
		logger = slog.Default()
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		if err := rejectOldApp(ctx, minApp, func(md metadata.MD) { _ = grpc.SetTrailer(ctx, md) }); err != nil {
			peerAddr := ""
			if p, ok := peer.FromContext(ctx); ok {
				peerAddr = p.Addr.String()
			}
			code := status.Code(err)
			logger.Warn("grpc call",
				slog.Bool("audit", true),
				slog.String("method", info.FullMethod),
				slog.String("peer", peerAddr),
				slog.String("result", code.String()),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				slog.String("reason", auditReason(err).Error()))
			return nil, err
		}
		return handler(ctx, req)
	}
}
