// Package invite is the agent-side store over Invitation custom resources.
package invite

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Invitation is the agent's view of one Invitation object. Only SHA-256(code)
// is ever stored in the cluster.
type Invitation struct {
	ID, ResourceVersion, Person string
	CodeHash                    [32]byte
	CreatedAt, ExpiresAt        time.Time
	RedeemedAt                  time.Time // zero = open
	DeviceID                    string
	CertSHA256                  string
	PendingCertSHA256           string
	CertNotAfter                time.Time
}

const (
	// DefaultValidity is the validity of a new invitation.
	DefaultValidity = 15 * time.Minute
	// MaxValidity is the longest validity an invitation may have.
	MaxValidity = 24 * time.Hour
)

var (
	// ErrConflict means the stored object changed since it was read.
	ErrConflict = errors.New("invite: resource version conflict")
	// ErrUnavailable means the watch was never fully loaded or is stale.
	ErrUnavailable = errors.New("invite: store unavailable")
	// ErrNotLoaded means the watch never completed its first full load. It
	// matches ErrUnavailable.
	ErrNotLoaded = fmt.Errorf("%w: never loaded", ErrUnavailable)
	// ErrAbsent means the watch never loaded and its last two list/watch
	// attempts were answered NotFound: the resource type does not exist
	// (CRD not installed). It does not match ErrUnavailable. Only the revocation
	// store reports it; the invitation store reports ErrNotLoaded instead.
	ErrAbsent = errors.New("invite: resource type absent (CRD not installed)")
)

// ErrNotUsable matches (errors.Is) every error returned by Usable. The
// specific reasons below also match it, so callers may treat them uniformly
// or log the exact reason.
var ErrNotUsable = errors.New("invite: invitation not usable")

type reasonErr string

func (e reasonErr) Error() string { return "invite: invitation not usable: " + string(e) }

// Is makes every reason match ErrNotUsable.
func (e reasonErr) Is(target error) bool { return target == ErrNotUsable }

const (
	ErrInvalidPerson  reasonErr = "invalid person"
	ErrExpired        reasonErr = "expired"
	ErrRedeemed       reasonErr = "already redeemed"
	ErrTooLong        reasonErr = "validity exceeds maximum"
	ErrNoCreationTime reasonErr = "no creation time"
)

var personRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidPerson reports whether s is an allowed person name.
func ValidPerson(s string) bool { return personRE.MatchString(s) }

// Usable checks person, redemption, validity window and expiry.
func Usable(inv Invitation, now time.Time) error {
	switch {
	case !ValidPerson(inv.Person):
		return ErrInvalidPerson
	case !inv.RedeemedAt.IsZero() || inv.DeviceID != "" || inv.CertSHA256 != "":
		return ErrRedeemed
	case inv.CreatedAt.IsZero():
		return ErrNoCreationTime
	case inv.ExpiresAt.Sub(inv.CreatedAt) > MaxValidity:
		return ErrTooLong
	case !now.Before(inv.ExpiresAt):
		return ErrExpired
	}
	return nil
}
