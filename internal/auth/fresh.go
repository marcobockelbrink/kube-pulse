package auth

import (
	"fmt"
	"slices"
	"time"
)

// clockSkew tolerates small clock differences between IdP and agent.
const clockSkew = 30 * time.Second

// RequireFreshLogin requires that the person logged in interactively within
// maxAge (auth_time). Tokens renewed via refresh keep the old auth_time and
// therefore do not count as fresh.
func RequireFreshLogin(id TokenIdentity, now time.Time, maxAge time.Duration) error {
	if id.AuthTime.IsZero() {
		return fmt.Errorf("%w: fresh login required (no auth_time)", ErrUnauthenticated)
	}
	if id.AuthTime.After(now.Add(clockSkew)) || now.Sub(id.AuthTime) > maxAge+clockSkew {
		return fmt.Errorf("%w: fresh login required", ErrUnauthenticated)
	}
	return nil
}

// RequireACR checks the token's acr claim against the allowed values; an
// empty list means no requirement.
func RequireACR(id TokenIdentity, allowed []string) error {
	if len(allowed) == 0 || slices.Contains(allowed, id.ACR) {
		return nil
	}
	return fmt.Errorf("%w: stronger authentication required", ErrPermissionDenied)
}
