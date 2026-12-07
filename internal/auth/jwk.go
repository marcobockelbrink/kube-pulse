package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"regexp"
)

// DPoP policies of an issuer (IssuerConfig.DPoP).
const (
	DPoPRequired = "required"
	DPoPOptional = "optional"
)

// validJKTRe: a SHA-256 thumbprint is 32 bytes = 43 base64url chars without
// padding.
var validJKTRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func validJKT(s string) bool { return validJKTRe.MatchString(s) }

// ThumbprintP256 returns the RFC 7638 JWK thumbprint of an EC P-256 public
// key: SHA-256 over {"crv":"P-256","kty":"EC","x":…,"y":…} (members in
// lexicographic order, no whitespace, 32-byte coordinates), base64url
// without padding. It returns "" for any other key.
func ThumbprintP256(pub *ecdsa.PublicKey) string {
	if pub == nil || pub.Curve != elliptic.P256() || pub.X == nil || pub.Y == nil {
		return ""
	}
	enc := base64.RawURLEncoding
	x := enc.EncodeToString(pub.X.FillBytes(make([]byte, 32)))
	y := enc.EncodeToString(pub.Y.FillBytes(make([]byte, 32)))
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + x + `","y":"` + y + `"}`))
	return enc.EncodeToString(sum[:])
}

// CheckDPoP enforces the issuer's DPoP policy for a token presented together
// with the device key pub (the CSR key at enrollment, the client certificate
// key at the pulse API). Possession of pub is proven by the caller (CSR
// signature, mTLS), so comparing cnf.jkt with the key's thumbprint suffices.
//
//   - required (default): cnf.jkt must be present and match pub.
//   - optional: a token without cnf.jkt passes unbound; a present cnf.jkt is
//     still checked (no silent downgrade of a malformed or foreign binding).
//
// bound reports whether the token is bound to pub.
func CheckDPoP(tok TokenIdentity, pub crypto.PublicKey) (bound bool, err error) {
	if tok.JKT == "" {
		if tok.DPoPOptional {
			return false, nil
		}
		return false, fmt.Errorf("%w: token has no cnf.jkt", ErrNotBound)
	}
	if !validJKT(tok.JKT) {
		return false, fmt.Errorf("%w: malformed cnf.jkt", ErrNotBound)
	}
	ec, _ := pub.(*ecdsa.PublicKey)
	tp := ThumbprintP256(ec)
	if tp == "" {
		return false, fmt.Errorf("%w: device key is not EC P-256", ErrNotBound)
	}
	// Public values: plain comparison of the exact base64url strings.
	if tok.JKT != tp {
		return false, fmt.Errorf("%w: cnf.jkt does not match the device key", ErrNotBound)
	}
	return true, nil
}

// DPoPAudit is the audit value of the DPoP binding check: "unchecked" if the
// call was rejected before the check ran (checked=false), else "bound" or
// "unbound".
func DPoPAudit(checked, bound bool) string {
	switch {
	case !checked:
		return "unchecked"
	case bound:
		return "bound"
	default:
		return "unbound"
	}
}
