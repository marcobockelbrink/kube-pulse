package auth

import (
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"hash"
)

// AtHashMatches reports whether atHash is the at_hash (OIDC Core 3.1.3.6) of
// accessToken for an ID token signed with the JWS algorithm alg: the left
// half of the hash of the ASCII access token, base64url without padding. The
// hash function follows alg (…256 SHA-256, …384 SHA-384, …512 SHA-512). An
// empty atHash, an empty or unknown alg never matches; the caller decides
// what an absent claim means. EdDSA is left out: the verifier does not
// accept it.
func AtHashMatches(atHash, accessToken, alg string) bool {
	if atHash == "" {
		return false
	}
	var h hash.Hash
	switch alg {
	case "RS256", "ES256", "PS256":
		h = sha256.New()
	case "RS384", "ES384", "PS384":
		h = sha512.New384()
	case "RS512", "ES512", "PS512":
		h = sha512.New()
	default:
		return false
	}
	h.Write([]byte(accessToken))
	sum := h.Sum(nil)
	want := base64.RawURLEncoding.EncodeToString(sum[:len(sum)/2])
	return subtle.ConstantTimeCompare([]byte(want), []byte(atHash)) == 1
}
