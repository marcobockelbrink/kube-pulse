package enroll

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
)

// Limits of the enrollment endpoint (see design).
const (
	freshLoginMaxAge  = 5 * time.Minute
	perPersonLimit    = 10
	perPersonWindow   = time.Hour
	perIPWindow       = time.Minute
	maxTrackedClients = 100000
)

// Verifier verifies OIDC tokens and knows the issuer configuration.
type Verifier interface {
	auth.TokenVerifier
	Issuer(name string) (auth.IssuerConfig, bool)
}

// Service implements kubepulse.v1.EnrollService.
type Service struct {
	kubepulsev1.UnimplementedEnrollServiceServer
	verifier   Verifier
	authorizer auth.Authorizer
	signer     *Signer
	logger     *slog.Logger
	now        func() time.Time
	ratePerIP  int

	mu       sync.Mutex
	byIP     map[string]*window
	byPerson map[string]*window
}

type window struct {
	start time.Time
	count int
}

// NewService wires the enrollment checks. ratePerIP limits calls per source
// IP per minute; now may be nil.
func NewService(v Verifier, a auth.Authorizer, s *Signer, logger *slog.Logger, now func() time.Time, ratePerIP int) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{verifier: v, authorizer: a, signer: s, logger: logger, now: now, ratePerIP: ratePerIP,
		byIP: map[string]*window{}, byPerson: map[string]*window{}}
}

// EnrollDevice checks token (fresh login, optional acr), RBAC and limits and
// signs a device certificate for the person in the token.
func (s *Service) EnrollDevice(ctx context.Context, req *kubepulsev1.EnrollDeviceRequest) (*kubepulsev1.EnrollDeviceResponse, error) {
	start := s.now()
	ip := peerIP(ctx)
	var id auth.TokenIdentity
	resp, err := s.enroll(ctx, req, ip, &id)
	st := toStatus(err)
	s.audit(ip, id, resp, st.Code(), err, start)
	if err != nil {
		return nil, st.Err()
	}
	return resp, nil
}

func (s *Service) enroll(ctx context.Context, req *kubepulsev1.EnrollDeviceRequest, ip string, id *auth.TokenIdentity) (*kubepulsev1.EnrollDeviceResponse, error) {
	if !s.allow(s.byIP, ip, s.ratePerIP, perIPWindow) {
		return nil, errRateLimited
	}
	tok, err := s.verifier.Verify(ctx, bearer(ctx))
	if err != nil {
		return nil, err
	}
	*id = tok
	if err := auth.RequireFreshLogin(tok, s.now(), freshLoginMaxAge); err != nil {
		return nil, errFreshLogin
	}
	cfg, _ := s.verifier.Issuer(tok.Issuer)
	if err := auth.RequireACR(tok, cfg.EnrollACR); err != nil {
		return nil, errStrongerAuth
	}
	if err := s.authorizer.Allowed(ctx, tok); err != nil {
		return nil, err
	}
	if !s.allow(s.byPerson, tok.Issuer+":"+tok.Subject, perPersonLimit, perPersonWindow) {
		return nil, errRateLimited
	}
	chain, notAfter, err := s.signer.Sign(req.GetCsrDer(), tok.Issuer, tok.Subject)
	if err != nil {
		return nil, err
	}
	return &kubepulsev1.EnrollDeviceResponse{CertificateChainDer: chain, NotAfter: timestamppb.New(notAfter)}, nil
}

var (
	errRateLimited  = errors.New("rate limited")
	errFreshLogin   = errors.New("fresh login required")
	errStrongerAuth = errors.New("stronger authentication required")
)

// toStatus maps errors to fixed, detail-free gRPC status messages.
func toStatus(err error) *status.Status {
	switch {
	case err == nil:
		return status.New(codes.OK, "")
	case errors.Is(err, errRateLimited):
		return status.New(codes.ResourceExhausted, "too many enrollment requests, try again later")
	case errors.Is(err, errFreshLogin):
		return status.New(codes.Unauthenticated, "fresh login required")
	case errors.Is(err, errStrongerAuth):
		return status.New(codes.PermissionDenied, "stronger authentication required")
	case errors.Is(err, ErrInvalidCSR):
		return status.New(codes.InvalidArgument, "invalid certificate signing request")
	case errors.Is(err, ErrCAExpired), errors.Is(err, auth.ErrUnavailable):
		return status.New(codes.Unavailable, "enrollment temporarily unavailable, try again later")
	case errors.Is(err, auth.ErrPermissionDenied):
		return status.New(codes.PermissionDenied, "access denied")
	case errors.Is(err, auth.ErrUnauthenticated):
		return status.New(codes.Unauthenticated, "authentication required")
	default:
		return status.New(codes.Internal, "enrollment failed")
	}
}

// allow counts one request for key in a fixed window and reports whether it
// is within limit. Maps are bounded; when full, unknown keys are refused.
func (s *Service) allow(m map[string]*window, key string, limit int, every time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	w, ok := m[key]
	if !ok || now.Sub(w.start) >= every {
		if !ok && len(m) >= maxTrackedClients {
			for k, old := range m {
				if now.Sub(old.start) >= every {
					delete(m, k)
				}
			}
			if len(m) >= maxTrackedClients {
				return false
			}
		}
		m[key] = &window{start: now, count: 1}
		return true
	}
	if w.count >= limit {
		return false
	}
	w.count++
	return true
}

func bearer(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	v := md.Get("authorization")
	if len(v) != 1 {
		return ""
	}
	if scheme, tok, ok := strings.Cut(v[0], " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(tok)
	}
	return ""
}

// peerIP returns the source IP; IPv6 grouped per /64 like the connection limit.
func peerIP(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		host = p.Addr.String()
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return host
}

func (s *Service) audit(ip string, id auth.TokenIdentity, resp *kubepulsev1.EnrollDeviceResponse, code codes.Code, reason error, start time.Time) {
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("method", kubepulsev1.EnrollService_EnrollDevice_FullMethodName),
		slog.String("peer", ip),
		slog.String("result", code.String()),
		slog.Int64("duration_ms", s.now().Sub(start).Milliseconds()),
	}
	if id.Subject != "" {
		attrs = append(attrs, slog.String("issuer", id.Issuer), slog.String("sub", id.Subject), slog.String("username", id.Username))
	}
	if resp != nil && len(resp.CertificateChainDer) > 0 {
		sum := sha256.Sum256(resp.CertificateChainDer[0])
		if leaf, err := parseLeaf(resp.CertificateChainDer[0]); err == nil {
			attrs = append(attrs, slog.String("serial", leaf.SerialNumber.Text(16)), slog.Time("not_after", leaf.NotAfter))
		}
		attrs = append(attrs, slog.String("fingerprint", hex.EncodeToString(sum[:])))
	}
	if reason != nil {
		attrs = append(attrs, slog.String("reason", reason.Error()))
	}
	level := slog.LevelInfo
	if code != codes.OK {
		level = slog.LevelWarn
	}
	s.logger.Log(context.Background(), level, "device enrollment", attrs...)
}
