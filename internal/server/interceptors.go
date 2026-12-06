package server

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
)

// statusFor maps auth errors to gRPC status with fixed, detail-free messages.
func statusFor(err error) *status.Status {
	switch {
	case errors.Is(err, auth.ErrRateLimited):
		return status.New(codes.ResourceExhausted, "too many failed attempts, try again later")
	case errors.Is(err, auth.ErrUnavailable):
		return status.New(codes.Unavailable, "authentication temporarily unavailable, try again later")
	case errors.Is(err, auth.ErrPermissionDenied):
		return status.New(codes.PermissionDenied, "access denied")
	default:
		return status.New(codes.Unauthenticated, "authentication required")
	}
}

type callInfo struct {
	peer string
	cert *x509.Certificate
	tok  string
}

func callInfoFrom(ctx context.Context) callInfo {
	var ci callInfo
	if p, ok := peer.FromContext(ctx); ok {
		ci.peer = p.Addr.String()
		if ti, ok := p.AuthInfo.(credentials.TLSInfo); ok && len(ti.State.VerifiedChains) > 0 && len(ti.State.VerifiedChains[0]) > 0 {
			ci.cert = ti.State.VerifiedChains[0][0]
		}
	}
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get("authorization"); len(v) == 1 {
			if tok, ok := strings.CutPrefix(v[0], "Bearer "); ok {
				ci.tok = strings.TrimSpace(tok)
			}
		}
	}
	return ci
}

func (s Security) unaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	start := time.Now()
	ci := callInfoFrom(ctx)
	id, err := s.Auth.Authenticate(ctx, ci.tok, ci.cert, true)
	if err != nil {
		st := statusFor(err)
		s.audit(info.FullMethod, ci, id, st.Code(), start)
		return nil, st.Err()
	}
	resp, herr := handler(ctx, req)
	s.audit(info.FullMethod, ci, id, status.Code(herr), start)
	return resp, herr
}

func (s Security) streamInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	start := time.Now()
	ci := callInfoFrom(ss.Context())
	id, err := s.Auth.Authenticate(ss.Context(), ci.tok, ci.cert, true)
	if err != nil {
		st := statusFor(err)
		s.audit(info.FullMethod, ci, id, st.Code(), start)
		return st.Err()
	}

	ctx, cancel := context.WithCancel(ss.Context())
	defer cancel()
	var mu sync.Mutex
	var endStatus *status.Status
	go s.watchStream(ctx, ci, id, func(st *status.Status) {
		mu.Lock()
		endStatus = st
		mu.Unlock()
		cancel()
	})

	herr := handler(srv, &wrappedStream{ServerStream: ss, ctx: ctx})
	mu.Lock()
	st := endStatus
	mu.Unlock()
	if st != nil {
		herr = st.Err()
	}
	s.audit(info.FullMethod, ci, id, status.Code(herr), start)
	return herr
}

// watchStream re-checks the caller every RecheckEvery (without cache), ends
// the stream when the token expires and after MaxStream at the latest.
func (s Security) watchStream(ctx context.Context, ci callInfo, id auth.Identity, end func(*status.Status)) {
	maxEnd := time.Now().Add(s.MaxStream)
	expiry := id.Token.Expiry
	for {
		next := time.Now().Add(s.RecheckEvery)
		reason := "recheck"
		if !expiry.IsZero() && expiry.Before(next) {
			next, reason = expiry, "expiry"
		}
		if maxEnd.Before(next) {
			next, reason = maxEnd, "max"
		}
		t := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		switch reason {
		case "expiry":
			end(status.New(codes.Unauthenticated, "token expired"))
			return
		case "max":
			end(status.New(codes.Unavailable, "stream lifetime reached, reconnect"))
			return
		}
		nid, err := s.Auth.Authenticate(ctx, ci.tok, ci.cert, false)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			end(statusFor(err))
			return
		}
		expiry = nid.Token.Expiry
	}
}

type wrappedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedStream) Context() context.Context { return w.ctx }

func (s Security) audit(method string, ci callInfo, id auth.Identity, code codes.Code, start time.Time) {
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("method", method),
		slog.String("peer", ci.peer),
		slog.String("result", code.String()),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	}
	if id.Cert.Serial != "" {
		attrs = append(attrs, slog.String("cert_serial", id.Cert.Serial))
	} else if ci.cert != nil {
		attrs = append(attrs, slog.String("cert_serial", ci.cert.SerialNumber.Text(16)))
	}
	if id.Token.Subject != "" {
		attrs = append(attrs, slog.String("issuer", id.Token.Issuer), slog.String("sub", id.Token.Subject),
			slog.String("username", id.Token.Username))
	}
	level := slog.LevelInfo
	if code != codes.OK {
		level = slog.LevelWarn
	}
	s.Logger.Log(context.Background(), level, "grpc call", attrs...)
}
