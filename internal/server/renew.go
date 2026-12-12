package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/enroll"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

const (
	// renewBefore: an invited device may renew once its certificate has
	// less than this left (the app renews from then on, at most daily).
	renewBefore = 20 * 24 * time.Hour
	// renewWriteTimeout bounds the status write of a renewal.
	renewWriteTimeout = 10 * time.Second
	// renewEvery is the shortest time between two successful renewals of
	// one device on one replica (the app renews at most once a day).
	renewEvery = 10 * time.Minute
	// maxRenewTracked bounds the table of recent renewals.
	maxRenewTracked = 100000
)

// InviteSigner issues invite certificates (implemented by *enroll.Signer).
type InviteSigner interface {
	SignInvite(csrDER []byte, person, deviceID string) ([][]byte, time.Time, error)
}

// Renewal is what RenewDevice needs: the signer of the enrollment CA, the
// entries of invited devices, the audit logger and a clock.
type Renewal struct {
	Signer  InviteSigner
	Entries auth.DeviceEntries
	Logger  *slog.Logger
	Now     func() time.Time // nil: time.Now

	limit *renewLimit
}

// renewLimit remembers when each device last renewed successfully on this
// replica (in memory). Bounded: when full, expired entries are pruned, and
// if that is not enough the older half is dropped (that only loosens the
// limit for those devices; it never refuses anyone because of others).
type renewLimit struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// blocked reports whether deviceID renewed successfully less than
// renewEvery before now.
func (l *renewLimit) blocked(deviceID string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.last[deviceID]
	return ok && now.Sub(t) < renewEvery
}

// record starts the window of deviceID (after a successful renewal only).
func (l *renewLimit) record(deviceID string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.last[deviceID]; !ok && len(l.last) >= maxRenewTracked {
		l.makeRoom(now)
	}
	l.last[deviceID] = now
}

func (l *renewLimit) makeRoom(now time.Time) {
	for k, t := range l.last {
		if now.Sub(t) >= renewEvery {
			delete(l.last, k)
		}
	}
	if len(l.last) < maxRenewTracked {
		return
	}
	times := make([]time.Time, 0, len(l.last))
	for _, t := range l.last {
		times = append(times, t)
	}
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	cutoff := times[len(times)/2]
	for k, t := range l.last {
		if !t.After(cutoff) {
			delete(l.last, k)
		}
	}
}

// EnableRenew switches RenewDevice on (with invitations). Call it before
// serving.
func (s *Server) EnableRenew(r Renewal) {
	if r.Now == nil {
		r.Now = time.Now
	}
	if r.Logger == nil {
		r.Logger = slog.Default()
	}
	r.limit = &renewLimit{last: map[string]time.Time{}}
	s.renew = &r
}

// Fixed, detail-free answers of RenewDevice; the reason goes to the audit.
var (
	errRenewOnlyInvite = status.New(codes.FailedPrecondition, "renewal is only for invited devices")
	errRenewNotDue     = status.New(codes.FailedPrecondition, "renewal not due")
	errRenewRevoked    = revokedStatus()
	errRenewInvalidCSR = status.New(codes.InvalidArgument, "invalid certificate signing request")
	errRenewConflict   = status.New(codes.Aborted, "renewal conflict, try again later")
	errRenewUnavail    = status.New(codes.Unavailable, "renewal temporarily unavailable, try again later")
	errRenewTooOften   = status.New(codes.ResourceExhausted, "renewed recently, try again later")
)

// RenewDevice issues a new certificate to an invited device in two steps.
// The interceptor has already authenticated the call (certificate, live
// entry naming it, RBAC for invite:<person>, no authorization header).
// Here, in this order: only invite certificates; not with the pending
// certificate (that call has just promoted it); only with less than 20 days
// left on the presented certificate; the entry, read again, must still name
// the presented certificate as current; the device has not renewed
// successfully on this replica in the last 10 minutes. Then sign for the person and device
// id of the entry (never anything from the request but the CSR's public
// key), write only pendingCertSHA256 (UpdateStatus with the read
// resourceVersion, no retry) and only after that hand out the certificate.
// The old certificate stays valid until the new one is used once.
func (s *Server) RenewDevice(ctx context.Context, req *kubepulsev1.RenewDeviceRequest) (*kubepulsev1.RenewDeviceResponse, error) {
	c, ok := callerFrom(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	if c.id.Cert.Kind != auth.KindInvite {
		return nil, errRenewOnlyInvite.Err() // OIDC devices enroll again; nothing to audit beyond the call line
	}
	if s.renew == nil {
		return nil, status.Error(codes.Unimplemented, "renewal not enabled")
	}
	start := s.renew.Now()
	resp, st, reason := s.renewDevice(ctx, c, req)
	s.auditRenew(ctx, c, resp, st.Code(), reason, start)
	if st.Code() != codes.OK {
		return nil, st.Err()
	}
	return resp, nil
}

func (s *Server) renewDevice(ctx context.Context, c caller, req *kubepulsev1.RenewDeviceRequest) (*kubepulsev1.RenewDeviceResponse, *status.Status, error) {
	r := s.renew
	if c.id.Promoted {
		return nil, errRenewNotDue, errors.New("called with the pending certificate")
	}
	if left := c.cert.NotAfter.Sub(r.Now()); left >= renewBefore {
		return nil, errRenewNotDue, errors.New("certificate has 20 days or more left")
	}
	dev := c.id.Cert.DeviceID
	inv, ok := r.Entries.ByDevice(dev)
	switch {
	case !ok:
		return nil, errRenewRevoked, errors.New("revoked: no entry for device")
	case inv.Person != c.id.Cert.Person || inv.DeviceID != dev:
		return nil, errRenewRevoked, errors.New("revoked: entry belongs to another person")
	case subtle.ConstantTimeCompare([]byte(certFingerprint(c.cert)), []byte(inv.CertSHA256)) != 1:
		return nil, errRenewRevoked, errors.New("revoked: certificate no longer current")
	}
	if r.limit.blocked(dev, r.Now()) {
		return nil, errRenewTooOften, errors.New("renewed less than 10 minutes ago")
	}
	chain, notAfter, err := r.Signer.SignInvite(req.GetCsrDer(), inv.Person, inv.DeviceID)
	if err != nil {
		if errors.Is(err, enroll.ErrInvalidCSR) {
			return nil, errRenewInvalidCSR, err
		}
		return nil, errRenewUnavail, err
	}
	sum := sha256.Sum256(chain[0])
	upd := inv
	upd.PendingCertSHA256 = hex.EncodeToString(sum[:])
	wctx, cancel := context.WithTimeout(ctx, renewWriteTimeout)
	defer cancel()
	if _, err := r.Entries.UpdateStatus(wctx, upd); err != nil {
		// The signed certificate is dropped here and never returned.
		if errors.Is(err, invite.ErrConflict) {
			return nil, errRenewConflict, errors.New("write pending certificate: conflict")
		}
		return nil, errRenewUnavail, errors.New("write pending certificate: failed")
	}
	r.limit.record(dev, r.Now())
	return &kubepulsev1.RenewDeviceResponse{CertificateChainDer: chain, NotAfter: timestamppb.New(notAfter)}, status.New(codes.OK, ""), nil
}

// auditRenew logs one renewal: invite:<person>, the first characters of the
// device id, outcome and reason, and serial and expiry of an issued
// certificate; never the CSR, a fingerprint or the full device id.
func (s *Server) auditRenew(ctx context.Context, c caller, resp *kubepulsev1.RenewDeviceResponse, code codes.Code, reason error, start time.Time) {
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("action", "renew"),
		slog.String("method", kubepulsev1.PulseService_RenewDevice_FullMethodName),
		slog.String("peer", peerAddr(ctx)),
		slog.String("result", code.String()),
		slog.Int64("duration_ms", s.renew.Now().Sub(start).Milliseconds()),
		slog.String("user", auth.InviteUserPrefix+c.id.Cert.Person),
		slog.String("device", c.id.Cert.DeviceID[:auditDevicePrefix]),
		slog.String("cert_serial", c.id.Cert.Serial),
	}
	if resp != nil && len(resp.CertificateChainDer) > 0 {
		if leaf, err := x509.ParseCertificate(resp.CertificateChainDer[0]); err == nil {
			attrs = append(attrs, slog.String("new_serial", leaf.SerialNumber.Text(16)), slog.Time("not_after", leaf.NotAfter))
		}
	}
	if reason != nil {
		attrs = append(attrs, slog.String("reason", reason.Error()))
	}
	level := slog.LevelInfo
	if code != codes.OK {
		level = slog.LevelWarn
	}
	s.renew.Logger.Log(context.Background(), level, "device renewal", attrs...)
}

// auditPromotion logs one promotion of a pending certificate (wired to the
// authenticator by Serve): invite:<person>, the first characters of the
// device id, outcome and reason; never a fingerprint.
func (s Security) auditPromotion(ev auth.PromotionEvent) {
	code := codes.OK
	if ev.Err != nil {
		code = statusFor(ev.Err).Code()
	}
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("action", "promote"),
		slog.String("result", code.String()),
		slog.String("user", auth.InviteUserPrefix+ev.Person),
	}
	if len(ev.DeviceID) >= auditDevicePrefix {
		attrs = append(attrs, slog.String("device", ev.DeviceID[:auditDevicePrefix]))
	}
	level := slog.LevelInfo
	if ev.Err != nil {
		attrs = append(attrs, slog.String("reason", ev.Err.Error()))
		level = slog.LevelWarn
	}
	s.Logger.Log(context.Background(), level, "device certificate promotion", attrs...)
}

func peerAddr(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		return p.Addr.String()
	}
	return ""
}
