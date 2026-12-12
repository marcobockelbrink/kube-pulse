package server

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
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
	case errors.Is(err, auth.ErrNotBound):
		return status.New(codes.Unauthenticated, "token not bound to device key")
	case errors.Is(err, auth.ErrUnavailable):
		return status.New(codes.Unavailable, "authentication temporarily unavailable, try again later")
	// Invited devices: the two reasons the app distinguishes are the message.
	// A missing entry and a fingerprint mismatch both read "revoked".
	case errors.Is(err, auth.ErrRevoked):
		return status.New(codes.PermissionDenied, "revoked")
	case errors.Is(err, auth.ErrAccessDenied):
		return status.New(codes.PermissionDenied, "access_denied")
	case errors.Is(err, auth.ErrPermissionDenied):
		return status.New(codes.PermissionDenied, "access denied")
	default:
		return status.New(codes.Unauthenticated, "authentication required")
	}
}

// errMultipleAuthHeaders is the audit reason for calls that carry more than
// one authorization header. Which one would count is ambiguous, so such
// calls are rejected (fail closed) without looking at any of them.
var errMultipleAuthHeaders = errors.New("multiple authorization headers")

type callInfo struct {
	peer string
	cert *x509.Certificate
	tok  string
	// hasAuth: at least one authorization header was sent (even empty)
	hasAuth bool
	// multiAuth: more than one authorization header was sent
	multiAuth bool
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
		v := md.Get("authorization")
		ci.hasAuth = len(v) > 0
		ci.multiAuth = len(v) > 1
		if len(v) == 1 {
			// RFC 6750: the scheme name is case-insensitive
			if scheme, tok, ok := strings.Cut(v[0], " "); ok && strings.EqualFold(scheme, "Bearer") {
				ci.tok = strings.TrimSpace(tok)
			}
		}
	}
	return ci
}

// authenticate checks the caller; several authorization headers are
// rejected as unauthenticated with their own audit reason, except with an
// invite certificate: any header at all is PermissionDenied there, decided
// by the authenticator.
func (s Security) authenticate(ctx context.Context, ci callInfo, useCache bool) (auth.Identity, error) {
	if ci.multiAuth && !isInviteCert(ci.cert) {
		return auth.Identity{}, errMultipleAuthHeaders
	}
	return s.Auth.AuthenticateCall(ctx, auth.Call{Cert: ci.cert, Token: ci.tok, AuthHeader: ci.hasAuth}, useCache)
}

// isInviteCert reports whether cert is a well-formed invite certificate.
func isInviteCert(cert *x509.Certificate) bool { return inviteDeviceID(cert) != "" }

func (s Security) unaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	start := time.Now()
	ci := callInfoFrom(ctx)
	// protocol level first: it reveals only the minimum level, no data
	if err := rejectOldApp(ctx, s.MinAppLevel, func(md metadata.MD) { _ = grpc.SetTrailer(ctx, md) }); err != nil {
		s.audit(info.FullMethod, ci, auth.Identity{}, status.Code(err), auditReason(err), start)
		return nil, err
	}
	id, err := s.authenticate(ctx, ci, true)
	if err != nil {
		st := statusFor(err)
		s.audit(info.FullMethod, ci, id, st.Code(), err, start)
		return nil, st.Err()
	}
	resp, herr := handler(withCaller(ctx, caller{id: id, cert: ci.cert}), req)
	s.audit(info.FullMethod, ci, id, status.Code(herr), nil, start)
	return resp, herr
}

// caller is the authenticated identity of a unary call and the certificate
// it presented, for handlers that act on the device itself (RenewDevice).
type caller struct {
	id   auth.Identity
	cert *x509.Certificate
}

type callerKey struct{}

func withCaller(ctx context.Context, c caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// callerFrom returns the caller the interceptor authenticated; false if the
// handler runs without it (it must then refuse).
func callerFrom(ctx context.Context) (caller, bool) {
	c, ok := ctx.Value(callerKey{}).(caller)
	return c, ok && c.cert != nil
}

// certFingerprint is the hex SHA-256 of the certificate (as in the entry).
func certFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

func (s Security) streamInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	start := time.Now()
	ci := callInfoFrom(ss.Context())
	// protocol level first, before the first message is sent
	if err := rejectOldApp(ss.Context(), s.MinAppLevel, ss.SetTrailer); err != nil {
		s.audit(info.FullMethod, ci, auth.Identity{}, status.Code(err), auditReason(err), start)
		return err
	}
	ctx, cancel := context.WithCancel(ss.Context())
	defer cancel()
	// The end callback is safe to call more than once and concurrently with
	// the handler returning: mu guards endStatus/endReason, a later call only
	// overwrites them under the same lock, and cancel is idempotent. The
	// handler result is replaced by endStatus only after the handler has
	// returned, read under mu, so a late or repeated end never races with
	// the audit line. watchStream itself calls end at most once and returns;
	// EndDevice or EndStaleStreams may call it once more.
	var mu sync.Mutex
	var endStatus *status.Status
	var endReason error
	end := func(st *status.Status, reason error) {
		mu.Lock()
		endStatus, endReason = st, reason
		mu.Unlock()
		cancel()
	}
	ended := func() (*status.Status, error) {
		mu.Lock()
		defer mu.Unlock()
		return endStatus, endReason
	}

	// Every stream is registered, with its certificate's fingerprint and
	// serial (and an invited device's id), BEFORE the caller is checked.
	// The stores update their index before they call OnDelete (EndDevice),
	// OnCertChange (EndStaleStreams) or OnRevoke (EndSerial). So either the
	// callback runs after this registration and ends the stream, or it ran
	// before, and then the check below already reads the new state (entry
	// gone, another certificate current, serial revoked). A stream opened
	// in the same instant as a delete, a promotion of another certificate
	// or a revocation cannot survive either way; the stream of the
	// certificate that became current is kept.
	if ci.cert != nil && s.Streams != nil {
		remove := s.Streams.add(inviteDeviceID(ci.cert), certFingerprint(ci.cert), certSerial(ci.cert),
			func(reason error) { end(revokedStatus(), reason) })
		defer remove()
	}

	id, err := s.authenticate(ctx, ci, true)
	if st, reason := ended(); st != nil {
		s.audit(info.FullMethod, ci, id, st.Code(), reason, start)
		return st.Err()
	}
	if err != nil {
		st := statusFor(err)
		s.audit(info.FullMethod, ci, id, st.Code(), err, start)
		return st.Err()
	}

	go s.watchStream(ctx, ci, id, end)

	herr := handler(srv, &wrappedStream{ServerStream: ss, ctx: ctx})
	st, reason := ended()
	if st != nil {
		herr = st.Err()
	}
	s.audit(info.FullMethod, ci, id, status.Code(herr), reason, start)
	return herr
}

// inviteDeviceID is the device id of a well-formed invite certificate, else "".
func inviteDeviceID(cert *x509.Certificate) string {
	if id, err := auth.IdentityFromCert(cert); err == nil && id.Kind == auth.KindInvite {
		return id.DeviceID
	}
	return ""
}

// watchStream re-checks the caller every RecheckEvery (without cache), ends
// the stream when the token expires and after MaxStream at the latest.
func (s Security) watchStream(ctx context.Context, ci callInfo, id auth.Identity, end func(*status.Status, error)) {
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
			end(status.New(codes.Unauthenticated, "token expired"), errors.New("token expired during stream"))
			return
		case "max":
			end(status.New(codes.Unavailable, "stream lifetime reached, reconnect"), errors.New("max stream lifetime"))
			return
		}
		nid, err := s.authenticate(ctx, ci, false)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			end(statusFor(err), err)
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

// auditDevicePrefix is how much of a device id the audit log shows.
const auditDevicePrefix = 8

// audit logs one line per call. reason (server-side only, never sent to the
// client) explains denials; it never contains tokens.
func (s Security) audit(method string, ci callInfo, id auth.Identity, code codes.Code, reason error, start time.Time) {
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("method", method),
		slog.String("peer", ci.peer),
		slog.String("result", code.String()),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
		slog.String("dpop", dpopAudit(id, reason)),
	}
	if id.Cert.Serial != "" {
		attrs = append(attrs, slog.String("cert_serial", id.Cert.Serial))
	} else if ci.cert != nil {
		attrs = append(attrs, slog.String("cert_serial", ci.cert.SerialNumber.Text(16)))
	}
	if id.Token.Subject != "" {
		attrs = append(attrs, slog.String("issuer", id.Token.Issuer), slog.String("sub", id.Token.Subject),
			slog.String("username", id.Token.Username))
	} else if cid, err := auth.IdentityFromCert(ci.cert); err == nil && cid.Kind == auth.KindInvite {
		// invited device, allowed or rejected: the RBAC user and only the
		// first characters of the device id
		attrs = append(attrs, slog.String("user", auth.InviteUserPrefix+cid.Person),
			slog.String("device", cid.DeviceID[:auditDevicePrefix]))
	} else if err == nil {
		// rejected call: name the person the device certificate belongs to
		attrs = append(attrs, slog.String("cert_issuer", cid.Issuer), slog.String("cert_sub", cid.Subject))
	}
	if reason != nil {
		attrs = append(attrs, slog.String("reason", reason.Error()))
	}
	level := slog.LevelInfo
	if code != codes.OK {
		level = slog.LevelWarn
	}
	s.Logger.Log(context.Background(), level, "grpc call", attrs...)
}

// dpopAudit is the audit value of the DPoP binding check: a binding failure
// means it ran ("unbound"); an authenticated identity carries its result;
// any other rejection happened before the check ("unchecked").
func dpopAudit(id auth.Identity, reason error) string {
	switch {
	case errors.Is(reason, auth.ErrNotBound):
		return auth.DPoPAudit(true, false)
	case id.Token.Subject != "":
		return auth.DPoPAudit(true, id.DPoPBound)
	default:
		return auth.DPoPAudit(false, false)
	}
}
