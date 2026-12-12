package enroll

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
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
	"github.com/kubemobadmin/kube-pulse/internal/invite"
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
	invites    invite.Store // nil = RedeemInvitation disabled

	mu         sync.Mutex
	byIP       *limiter // EnrollDevice per source IP
	byPerson   *limiter // EnrollDevice per person
	redeemByIP *limiter // RedeemInvitation per source IP (separate budget, same rate)
	maxTracked int      // capacity of each limiter table
}

type window struct {
	start time.Time
	count int
}

// limiter is one fixed-window table; guarded by Service.mu.
type limiter struct {
	m         map[string]*window
	lastPrune time.Time // pruning runs at most once per second
}

func newLimiter() *limiter { return &limiter{m: map[string]*window{}} }

// NewService wires the enrollment checks. ratePerIP limits calls per source
// IP per minute; now may be nil.
func NewService(v Verifier, a auth.Authorizer, s *Signer, logger *slog.Logger, now func() time.Time, ratePerIP int) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{verifier: v, authorizer: a, signer: s, logger: logger, now: now, ratePerIP: ratePerIP,
		byIP: newLimiter(), byPerson: newLimiter(), redeemByIP: newLimiter(), maxTracked: maxTrackedClients}
}

// EnableInvites turns RedeemInvitation on, backed by store.
func (s *Service) EnableInvites(store invite.Store) { s.invites = store }

// EnrollDevice checks token (fresh login, optional acr), RBAC and limits and
// signs a device certificate for the person in the token.
func (s *Service) EnrollDevice(ctx context.Context, req *kubepulsev1.EnrollDeviceRequest) (*kubepulsev1.EnrollDeviceResponse, error) {
	start := s.now()
	ip := peerIP(ctx)
	var id auth.TokenIdentity
	var dpop dpopResult
	resp, err := s.enroll(ctx, req, ip, &id, &dpop)
	st := toStatus(err)
	s.audit(ip, id, dpop, resp, st.Code(), err, start)
	if err != nil {
		return nil, st.Err()
	}
	return resp, nil
}

func (s *Service) enroll(ctx context.Context, req *kubepulsev1.EnrollDeviceRequest, ip string, id *auth.TokenIdentity, dpop *dpopResult) (*kubepulsev1.EnrollDeviceResponse, error) {
	if !s.allow(s.byIP, ip, s.ratePerIP, perIPWindow) {
		return nil, errRateLimited
	}
	token, multi := bearer(ctx)
	if multi {
		return nil, errMultipleAuth
	}
	tok, err := s.verifier.Verify(ctx, token)
	if err != nil {
		return nil, err
	}
	*id = tok
	login, note, err := s.loginEvent(ctx, tok, token, req.GetIdToken())
	if err != nil {
		return nil, err
	}
	if err := auth.RequireFreshLogin(login, s.now(), freshLoginMaxAge); err != nil {
		if note != "" {
			return nil, fmt.Errorf("%w: %s", errFreshLogin, note)
		}
		return nil, errFreshLogin
	}
	cfg, _ := s.verifier.Issuer(tok.Issuer)
	if err := auth.RequireACR(login, cfg.EnrollACR); err != nil {
		return nil, errStrongerAuth
	}
	// DPoP: the token must be bound to the key in the CSR (per issuer
	// policy). The CSR signature proves possession of that key, so a stolen
	// token cannot be used to enroll another key.
	pub, err := CSRPublicKey(req.GetCsrDer())
	if err != nil {
		return nil, err
	}
	dpop.checked = true
	if dpop.bound, err = auth.CheckDPoP(tok, pub); err != nil {
		return nil, err
	}
	if err := s.authorizer.Allowed(ctx, tok.Principal()); err != nil {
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

// loginEvent returns the identity whose auth_time and acr describe the login.
// That is the access token itself when it carries auth_time. Issuers that put
// none into the access token (Zitadel, RFC 9068) prove the login with the ID
// token of the same login instead: it must verify and name the same issuer and
// subject, and, if it carries at_hash, belong to this very access token
// (accessToken is the string verified as bearer). Without a usable ID token
// the access token is returned unchanged, so RequireFreshLogin rejects it;
// note then says why an ID token was not used when that is worth an audit
// reason (never token contents).
func (s *Service) loginEvent(ctx context.Context, tok auth.TokenIdentity, accessToken, idToken string) (login auth.TokenIdentity, note string, err error) {
	if !tok.AuthTime.IsZero() || idToken == "" {
		return tok, "", nil
	}
	idt, err := s.verifier.Verify(ctx, idToken)
	if err != nil {
		if errors.Is(err, auth.ErrUnavailable) {
			return auth.TokenIdentity{}, "", err
		}
		return tok, "", nil
	}
	if idt.Issuer != tok.Issuer || idt.Subject != tok.Subject {
		return tok, "", nil
	}
	// An ID token without at_hash behaves as before (the apps send it from
	// the same fresh login; not every issuer sets the claim).
	if idt.AtHash != "" && !auth.AtHashMatches(idt.AtHash, accessToken, idt.Alg) {
		return tok, noteAtHash, nil
	}
	return idt, "", nil
}

// noteAtHash is the audit reason for an ID token whose at_hash does not
// belong to the access token of the call.
const noteAtHash = "id token not bound to access token (at_hash)"

var (
	errRateLimited  = errors.New("rate limited")
	errFreshLogin   = errors.New("fresh login required")
	errStrongerAuth = errors.New("stronger authentication required")
	// errMultipleAuth: several authorization headers; which one would count
	// is ambiguous, so none is looked at. Same status as before (no token).
	errMultipleAuth error = multipleAuthError{}
)

type multipleAuthError struct{}

func (multipleAuthError) Error() string        { return "multiple authorization headers" }
func (multipleAuthError) Is(target error) bool { return target == auth.ErrUnauthenticated }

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
	case errors.Is(err, auth.ErrNotBound):
		return status.New(codes.PermissionDenied, "token not bound to device key")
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
// is within limit. The tables are bounded: expired windows are pruned at most
// once per second, and if a table is still full, the oldest half is evicted so
// that new clients are never locked out by a flooded table (which would turn
// the limiter into a denial of service). Eviction can reset the counter of
// an evicted key; the real protection is token + RBAC, the limits only damp.
func (s *Service) allow(l *limiter, key string, limit int, every time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	m := l.m
	w, ok := m[key]
	if ok && now.Sub(w.start) < every {
		if w.count >= limit {
			return false
		}
		w.count++
		return true
	}
	if !ok && len(m) >= s.maxTracked {
		s.makeRoom(l, now, every)
	}
	m[key] = &window{start: now, count: 1}
	return true
}

func (s *Service) makeRoom(l *limiter, now time.Time, every time.Duration) {
	m := l.m
	if now.Sub(l.lastPrune) >= time.Second {
		l.lastPrune = now
		for k, w := range m {
			if now.Sub(w.start) >= every {
				delete(m, k)
			}
		}
	}
	if len(m) < s.maxTracked {
		return
	}
	starts := make([]time.Time, 0, len(m))
	for _, w := range m {
		starts = append(starts, w.start)
	}
	slices.SortFunc(starts, func(a, b time.Time) int { return a.Compare(b) })
	cutoff := starts[len(starts)/2]
	for k, w := range m {
		if !w.start.After(cutoff) {
			delete(m, k)
		}
	}
}

// bearer returns the bearer token of the single authorization header; multi
// reports more than one header (no token is taken then).
func bearer(ctx context.Context) (token string, multi bool) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return "", false
	}
	v := md.Get("authorization")
	if len(v) > 1 {
		return "", true
	}
	if len(v) != 1 {
		return "", false
	}
	if scheme, tok, ok := strings.Cut(v[0], " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(tok), false
	}
	return "", false
}

// peerIP returns the source address used for the per-IP limit and audit.
func peerIP(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		host = p.Addr.String()
	}
	return enrollLimitKey(host)
}

// enrollLimitKey groups addresses for the enrollment limit: IPv4 per
// address, IPv6 per /48 (attackers usually control at least a /48, which
// would otherwise yield 65536 separate /64 budgets).
func enrollLimitKey(host string) string {
	ip := net.ParseIP(host)
	if ip == nil {
		return host
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(48, 128)).String() + "/48"
}

func (s *Service) audit(ip string, id auth.TokenIdentity, dpop dpopResult, resp *kubepulsev1.EnrollDeviceResponse, code codes.Code, reason error, start time.Time) {
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("method", kubepulsev1.EnrollService_EnrollDevice_FullMethodName),
		slog.String("peer", ip),
		slog.String("result", code.String()),
		slog.Int64("duration_ms", s.now().Sub(start).Milliseconds()),
		slog.String("dpop", auth.DPoPAudit(dpop.checked, dpop.bound)),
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

// dpopResult records whether the DPoP binding check ran and its outcome.
type dpopResult struct{ checked, bound bool }
