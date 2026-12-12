package auth

import "testing"

// Verhalten: at_hash ist die linke Hälfte des Hashs (nach dem alg des
// ID-Tokens) über das Access-Token, base64url ohne Padding. Beispiel aus
// OpenID Connect Core A.3; die SHA-384/512-Werte sind mit openssl berechnet.
func TestAtHashMatchesRFCExample(t *testing.T) {
	const at = "jHkWEdUXMU1BwAsC4vtUsZwnNvTIxEl0z9K3vx5KF0Y"
	const (
		h256 = "77QmUPtjPfzWtF2AnpK9RQ"
		h384 = "jtAeDp945y1dDqU3nkIVGNZP1HjH_MFs"
		h512 = "q7nS86GgvvFaZkzALLWqJYaJIKw2wCDAVfCAsm5CrBM"
	)
	for _, alg := range []string{"RS256", "ES256", "PS256"} {
		if !AtHashMatches(h256, at, alg) {
			t.Errorf("%s: SHA-256 vector must match", alg)
		}
	}
	for _, alg := range []string{"RS384", "ES384", "PS384"} {
		if !AtHashMatches(h384, at, alg) {
			t.Errorf("%s: SHA-384 vector must match", alg)
		}
	}
	for _, alg := range []string{"RS512", "ES512", "PS512"} {
		if !AtHashMatches(h512, at, alg) {
			t.Errorf("%s: SHA-512 vector must match", alg)
		}
	}
	negatives := map[string]struct{ atHash, token, alg string }{
		"wrong token":   {h256, at + "x", "RS256"},
		"wrong alg":     {h256, at, "RS512"},
		"padding":       {h256 + "==", at, "RS256"},
		"unknown alg":   {h256, at, "HS256"},
		"none alg":      {h256, at, "none"},
		"empty alg":     {h256, at, ""},
		"empty at_hash": {"", at, "RS256"},
		"empty token":   {h256, "", "RS256"},
		"full digest":   {"77QmUPtjPfzWtF2AnpK9RQ77QmUPtjPfzWtF2AnpK9RQ", at, "RS256"},
		"prefix only":   {h256[:10], at, "RS256"},
		"standard b64":  {"77QmUPtjPfzWtF2AnpK9RQ" + "+", at, "RS256"},
	}
	for name, c := range negatives {
		if AtHashMatches(c.atHash, c.token, c.alg) {
			t.Errorf("%s: must not match", name)
		}
	}
}
