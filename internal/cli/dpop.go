package cli

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Proof returns a DPoP proof (RFC 9449): a JWS signed with key (ES256) whose
// header carries the public key, for an HTTP request with method to target
// (query and fragment are dropped from htu). nonce is included if not empty.
func Proof(key *ecdsa.PrivateKey, method, target, nonce string, now time.Time) (string, error) {
	if key == nil || key.Curve != elliptic.P256() {
		return "", errors.New("DPoP key must be EC P-256")
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("DPoP target must be an absolute URL")
	}
	htu := targetOf(u)

	enc := base64.RawURLEncoding
	type jwk struct {
		Kty string `json:"kty"`
		Crv string `json:"crv"`
		X   string `json:"x"`
		Y   string `json:"y"`
	}
	header, err := json.Marshal(struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
		JWK jwk    `json:"jwk"`
	}{"dpop+jwt", "ES256", jwk{"EC", "P-256",
		enc.EncodeToString(key.X.FillBytes(make([]byte, 32))),
		enc.EncodeToString(key.Y.FillBytes(make([]byte, 32)))}})
	if err != nil {
		return "", err
	}
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		JTI   string `json:"jti"`
		HTM   string `json:"htm"`
		HTU   string `json:"htu"`
		IAT   int64  `json:"iat"`
		Nonce string `json:"nonce,omitempty"`
	}{enc.EncodeToString(jti), method, htu, now.Unix(), nonce})
	if err != nil {
		return "", err
	}
	signingInput := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...) // JWS ES256: raw r||s
	return signingInput + "." + enc.EncodeToString(sig), nil
}

// dpopTransport adds a DPoP proof to POST requests to the token endpoint
// (code exchange, refresh). If the server demands a nonce (400/401 with a
// DPoP-Nonce header, e.g. Keycloak's use_dpop_nonce), the request is sent
// exactly once more with a fresh proof carrying that nonce.
type dpopTransport struct {
	base     http.RoundTripper
	key      *ecdsa.PrivateKey
	tokenURL string // without query/fragment
	now      func() time.Time
}

func newDPoPClient(base *http.Client, key *ecdsa.PrivateKey, tokenURL string) (*http.Client, error) {
	u, err := url.Parse(tokenURL)
	if err != nil {
		return nil, err
	}
	c := &http.Client{}
	if base != nil {
		*c = *base
	}
	rt := c.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	c.Transport = &dpopTransport{base: rt, key: key, tokenURL: targetOf(u), now: time.Now}
	return c, nil
}

func targetOf(u *url.URL) string {
	c := *u
	c.RawQuery, c.ForceQuery, c.Fragment, c.RawFragment = "", false, "", ""
	return c.String()
}

func (t *dpopTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || targetOf(req.URL) != t.tokenURL {
		return t.base.RoundTrip(req)
	}
	// buffer the body: a nonce retry must send it again
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	resp, err := t.send(req, body, "")
	if err != nil {
		return nil, err
	}
	nonce := resp.Header.Get("DPoP-Nonce")
	if (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnauthorized) || nonce == "" {
		return resp, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return t.send(req, body, nonce)
}

func (t *dpopTransport) send(orig *http.Request, body []byte, nonce string) (*http.Response, error) {
	proof, err := Proof(t.key, http.MethodPost, t.tokenURL, nonce, t.now())
	if err != nil {
		return nil, err
	}
	req := orig.Clone(orig.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	req.ContentLength = int64(len(body))
	req.Header.Set("DPoP", proof)
	return t.base.RoundTrip(req)
}
