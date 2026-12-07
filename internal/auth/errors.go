// Package auth authenticates and authorizes callers of the kube-pulse gRPC
// API: device certificate (mTLS) + OIDC token of the same person + RBAC.
package auth

import "errors"

// Sentinel errors; the server maps them to gRPC status codes with fixed,
// detail-free messages.
var (
	// ErrUnauthenticated: missing, malformed, expired or untrusted token.
	ErrUnauthenticated = errors.New("unauthenticated")
	// ErrPermissionDenied: certificate/token mismatch or RBAC denies access.
	ErrPermissionDenied = errors.New("permission denied")
	// ErrUnavailable: an issuer or the Kubernetes API cannot be reached.
	ErrUnavailable = errors.New("authentication backend unavailable")
	// ErrRateLimited: too many failed attempts from this device.
	ErrRateLimited = errors.New("too many failed attempts")
	// ErrNotBound: the token is not bound (DPoP, RFC 9449 cnf.jkt) to the key
	// of the device presenting it. Enrollment maps it to PermissionDenied,
	// the pulse API to Unauthenticated, both with this text.
	ErrNotBound = errors.New("token not bound to device key")
)
