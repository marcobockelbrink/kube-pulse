package enroll

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

const (
	// codeLen is the length of an invitation code in bytes.
	codeLen = 32
	// deviceIDLen is the length of a device id in random bytes (hex: twice).
	deviceIDLen = 16
	// inviteIssuer is the issuer name under which invited persons are
	// checked in RBAC (SAR user "invite:<person>", no groups).
	inviteIssuer = "invite"
	// redeemWriteTimeout bounds the status write.
	redeemWriteTimeout = 10 * time.Second
	// auditDevicePrefix is how much of a device id the audit log shows.
	auditDevicePrefix = 8
)

// errInviteInvalid matches every rejection caused by the invitation itself
// (malformed or unknown id, not usable, wrong code, lost race). The client
// sees one answer; the specific reason goes only into the audit log.
var errInviteInvalid = errors.New("invite_invalid")

// errRedeemWrite: the status write failed for another reason than a conflict.
var errRedeemWrite = errors.New("write invitation status")

type inviteRejected string

func (e inviteRejected) Error() string        { return string(e) }
func (e inviteRejected) Is(target error) bool { return target == errInviteInvalid }

// dummyHash is compared against when there is no usable invitation, so that
// unknown, unusable and wrong-code requests do the same work.
var dummyHash = func() [32]byte {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return sha256.Sum256(b[:])
}()

// redeemAudit collects what the audit entry of one redemption may show.
type redeemAudit struct {
	id, person, deviceID string
}

// RedeemInvitation exchanges a one-time invitation code for a device
// certificate. Checks in this order: per-IP limit, store ready, lookup,
// usable, code (constant time), RBAC for invite:<person>; then sign, mark the
// invitation redeemed (UpdateStatus with the read resourceVersion, no retry)
// and only after that hand out the certificate.
func (s *Service) RedeemInvitation(ctx context.Context, req *kubepulsev1.RedeemInvitationRequest) (*kubepulsev1.RedeemInvitationResponse, error) {
	if s.invites == nil {
		return nil, status.Error(codes.Unimplemented, "invitations not enabled")
	}
	start := s.now()
	ip := peerIP(ctx)
	var a redeemAudit
	resp, err := s.redeem(ctx, req, ip, &a)
	st := redeemStatus(err)
	s.auditRedeem(ip, a, resp, st.Code(), err, start)
	if err != nil {
		return nil, st.Err()
	}
	return resp, nil
}

func (s *Service) redeem(ctx context.Context, req *kubepulsev1.RedeemInvitationRequest, ip string, a *redeemAudit) (*kubepulsev1.RedeemInvitationResponse, error) {
	if !s.allow(s.redeemByIP, ip, s.ratePerIP, perIPWindow) {
		return nil, errRateLimited
	}
	now := s.now()
	if err := s.invites.Ready(now); err != nil {
		if errors.Is(err, invite.ErrUnavailable) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", invite.ErrUnavailable, err)
	}

	id := req.GetInvitationId()
	validID := len(validation.IsDNS1123Label(id)) == 0
	var inv invite.Invitation
	var found bool
	if validID {
		a.id = id
		inv, found = s.invites.Get(id)
	}
	var unusable error
	if found {
		if invite.ValidPerson(inv.Person) {
			a.person = inv.Person
		}
		unusable = invite.Usable(inv, now)
	}
	// Always hash and compare, against a dummy if there is nothing usable.
	want := dummyHash
	if found && unusable == nil {
		want = inv.CodeHash
	}
	code := req.GetCode()
	got := sha256.Sum256(code)
	codeOK := subtle.ConstantTimeCompare(got[:], want[:]) == 1 && len(code) == codeLen
	switch {
	case !validID:
		return nil, inviteRejected("malformed invitation id")
	case !found:
		return nil, inviteRejected("unknown invitation")
	case unusable != nil:
		return nil, inviteRejected(unusable.Error())
	case !codeOK:
		return nil, inviteRejected("wrong code")
	}

	if err := s.authorizer.Allowed(ctx, auth.TokenIdentity{Issuer: inviteIssuer, Subject: inv.Person}); err != nil {
		return nil, err
	}
	deviceID, err := newDeviceID()
	if err != nil {
		return nil, err
	}
	chain, notAfter, err := s.signer.SignInvite(req.GetCsrDer(), inv.Person, deviceID)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(chain[0])
	upd := inv
	upd.RedeemedAt, upd.DeviceID, upd.CertSHA256, upd.CertNotAfter = now, deviceID, hex.EncodeToString(sum[:]), notAfter
	wctx, cancel := context.WithTimeout(ctx, redeemWriteTimeout)
	defer cancel()
	if _, err := s.invites.UpdateStatus(wctx, upd); err != nil {
		// The signed certificate is dropped here and never returned.
		if errors.Is(err, invite.ErrConflict) {
			return nil, inviteRejected("conflict: redeemed concurrently")
		}
		// Only the API reason: a validation error could echo the status
		// (full device id) back.
		return nil, fmt.Errorf("%w: %s", errRedeemWrite, writeReason(err))
	}
	a.deviceID = deviceID
	return &kubepulsev1.RedeemInvitationResponse{CertificateChainDer: chain, NotAfter: timestamppb.New(notAfter),
		Person: inv.Person, DeviceId: deviceID}, nil
}

func writeReason(err error) string {
	if r := apierrors.ReasonForError(err); r != metav1.StatusReasonUnknown {
		return string(r)
	}
	return "request failed"
}

func newDeviceID() (string, error) {
	b := make([]byte, deviceIDLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// redeemStatus maps errors to fixed gRPC statuses. The two reasons the app
// distinguishes are the message itself: "invite_invalid" and "access_denied".
func redeemStatus(err error) *status.Status {
	switch {
	case errors.Is(err, errInviteInvalid):
		return status.New(codes.PermissionDenied, "invite_invalid")
	case errors.Is(err, invite.ErrUnavailable), errors.Is(err, errRedeemWrite), errors.Is(err, auth.ErrUnavailable):
		return status.New(codes.Unavailable, "enrollment temporarily unavailable, try again later")
	case errors.Is(err, auth.ErrPermissionDenied):
		return status.New(codes.PermissionDenied, "access_denied")
	default:
		return toStatus(err)
	}
}

// auditRedeem logs one redemption: person, invitation id and the first
// characters of the device id, the specific reason; never code, code hash or
// the full device id.
func (s *Service) auditRedeem(ip string, a redeemAudit, resp *kubepulsev1.RedeemInvitationResponse, code codes.Code, reason error, start time.Time) {
	attrs := []any{
		slog.Bool("audit", true),
		slog.String("method", kubepulsev1.EnrollService_RedeemInvitation_FullMethodName),
		slog.String("peer", ip),
		slog.String("result", code.String()),
		slog.Int64("duration_ms", s.now().Sub(start).Milliseconds()),
	}
	if a.id != "" {
		attrs = append(attrs, slog.String("invitation", a.id))
	}
	if a.person != "" {
		attrs = append(attrs, slog.String("person", a.person))
	}
	if len(a.deviceID) >= auditDevicePrefix {
		attrs = append(attrs, slog.String("device", a.deviceID[:auditDevicePrefix]))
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
	s.logger.Log(context.Background(), level, "invitation redemption", attrs...)
}
