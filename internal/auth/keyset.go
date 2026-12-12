package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

// maxKeys caps the signing keys kept from one JWKS. IdPs publish a handful
// (current, next, previous); a larger set is treated as a faulty or hostile
// response so every token check cannot be made to try hundreds of keys.
const maxKeys = 64

// keySet implements oidc.KeySet with a cached JWKS, a refresh limit and typed
// transport errors. Signature checks are done by go-jose.
type keySet struct {
	url    string
	client *http.Client
	now    func() time.Time
	name   string       // issuer name for log lines
	log    *slog.Logger // nil = slog.Default()

	mu          sync.Mutex
	refreshed   *sync.Cond // signalled when a refresh finishes (guarded by mu)
	refreshing  bool
	keys        []jose.JSONWebKey
	lastRefresh time.Time
	lastErr     error
}

func newKeySet(url string, client *http.Client, now func() time.Time) *keySet {
	return &keySet{url: url, client: client, now: now}
}

// VerifySignature implements oidc.KeySet.
func (k *keySet) VerifySignature(_ context.Context, raw string) ([]byte, error) {
	payload, _, err := k.verify(raw)
	return payload, err
}

// verify checks the signature and also returns the JWS algorithm of the
// verified signature (from the token's own header, read only after the
// signature verified with a key of the set).
func (k *keySet) verify(raw string) ([]byte, string, error) {
	jws, err := jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256, jose.ES256})
	if err != nil {
		return nil, "", fmt.Errorf("malformed jwt: %w", err)
	}
	if len(jws.Signatures) != 1 {
		return nil, "", errors.New("expected exactly one signature")
	}
	kid := jws.Signatures[0].Header.KeyID

	keys, err := k.keysFor(kid)
	if err != nil {
		return nil, "", err
	}
	for _, key := range keys {
		if kid != "" && key.KeyID != kid {
			continue
		}
		if payload, err := jws.Verify(key.Key); err == nil {
			return payload, jws.Signatures[0].Header.Algorithm, nil
		}
	}
	return nil, "", errors.New("signature not valid for any known key")
}

// keysFor returns the cached keys, refreshing them (rate limited) if the kid
// is unknown or nothing is cached yet. The network fetch runs outside the
// lock, so a slow IdP never blocks verifications with already known keys;
// only one refresh runs at a time.
func (k *keySet) keysFor(kid string) ([]jose.JSONWebKey, error) {
	k.mu.Lock()
	need := !k.refreshing && (k.lastRefresh.IsZero() ||
		(!hasKID(k.keys, kid) && k.now().Sub(k.lastRefresh) >= keysRefreshInterval))
	if need {
		k.refreshing = true
		k.lastRefresh = k.now()
	}
	first := len(k.keys) == 0
	k.mu.Unlock()

	if need {
		keys, err := k.fetch()
		k.mu.Lock()
		if err != nil {
			k.lastErr = err
		} else {
			k.keys, k.lastErr = keys, nil
		}
		k.refreshing = false
		k.cond().Broadcast()
		k.mu.Unlock()
	} else if first {
		// nothing cached yet and another caller is fetching: wait for it
		k.mu.Lock()
		for k.refreshing {
			k.cond().Wait()
		}
		k.mu.Unlock()
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	// Unknown key while the last refresh failed: likely a key rollover during
	// an IdP outage -> outage, not a bad token.
	if k.lastErr != nil && (len(k.keys) == 0 || !hasKID(k.keys, kid)) {
		return nil, k.lastErr
	}
	return k.keys, nil
}

func (k *keySet) cond() *sync.Cond {
	if k.refreshed == nil {
		k.refreshed = sync.NewCond(&k.mu)
	}
	return k.refreshed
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
	if len(keys) > maxKeys {
		k.logger().Warn("JWKS has more signing keys than allowed, key set rejected",
			slog.String("issuer", k.name), slog.Int("count", len(keys)), slog.Int("max", maxKeys))
		return nil, fmt.Errorf("%w: %d signing keys, at most %d allowed", errKeysUnavailable, len(keys), maxKeys)
	}
	return keys, nil
}

func (k *keySet) logger() *slog.Logger {
	if k.log != nil {
		return k.log
	}
	return slog.Default()
}
