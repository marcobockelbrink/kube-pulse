package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// errKeysUnavailable marks a JWKS transport failure (typed, not by message).
var errKeysUnavailable = errors.New("jwks unavailable")

// keysRefreshInterval limits how often unknown key IDs may trigger a JWKS
// refresh, so crafted tokens cannot hammer the identity provider.
const keysRefreshInterval = 30 * time.Second

// keySet implements oidc.KeySet with a cached JWKS, a refresh limit and typed
// transport errors. Signature checks are done by go-jose.
type keySet struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu          sync.Mutex
	keys        []jose.JSONWebKey
	lastRefresh time.Time
	lastErr     error
}

func newKeySet(url string, client *http.Client, now func() time.Time) *keySet {
	return &keySet{url: url, client: client, now: now}
}

// VerifySignature implements oidc.KeySet.
func (k *keySet) VerifySignature(_ context.Context, raw string) ([]byte, error) {
	jws, err := jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256, jose.ES256})
	if err != nil {
		return nil, fmt.Errorf("malformed jwt: %w", err)
	}
	if len(jws.Signatures) != 1 {
		return nil, errors.New("expected exactly one signature")
	}
	kid := jws.Signatures[0].Header.KeyID

	keys, err := k.keysFor(kid)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if kid != "" && key.KeyID != kid {
			continue
		}
		if payload, err := jws.Verify(key.Key); err == nil {
			return payload, nil
		}
	}
	return nil, errors.New("signature not valid for any known key")
}

// keysFor returns the cached keys, refreshing them (rate limited) if the kid
// is unknown or nothing is cached yet.
func (k *keySet) keysFor(kid string) ([]jose.JSONWebKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.lastRefresh.IsZero() || (!hasKID(k.keys, kid) && k.now().Sub(k.lastRefresh) >= keysRefreshInterval) {
		k.lastRefresh = k.now()
		keys, err := k.fetch()
		if err != nil {
			k.lastErr = err
		} else {
			k.keys, k.lastErr = keys, nil
		}
	}
	if len(k.keys) == 0 && k.lastErr != nil {
		return nil, k.lastErr
	}
	return k.keys, nil
}

func hasKID(keys []jose.JSONWebKey, kid string) bool {
	for _, key := range keys {
		if key.KeyID == kid {
			return true
		}
	}
	return false
}

// fetch uses its own context: a caller that cancels its request must not
// turn the shared key cache into a 30 s outage for everyone.
func (k *keySet) fetch() ([]jose.JSONWebKey, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errKeysUnavailable, err)
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errKeysUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", errKeysUnavailable, resp.StatusCode)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", errKeysUnavailable, err)
	}
	var keys []jose.JSONWebKey
	for _, key := range set.Keys {
		if key.Use == "" || key.Use == "sig" {
			keys = append(keys, key)
		}
	}
	return keys, nil
}
