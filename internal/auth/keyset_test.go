package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// jwksServer serves a JWKS with n signing keys (kids k0..k<n-1>).
func jwksServer(t *testing.T, n *atomic.Int64) *httptest.Server {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		var set jose.JSONWebKeySet
		for i := range int(n.Load()) {
			set.Keys = append(set.Keys, jose.JSONWebKey{Key: &priv.PublicKey, KeyID: fmt.Sprintf("k%d", i), Algorithm: "ES256", Use: "sig"})
		}
		_ = json.NewEncoder(w).Encode(set)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Verhalten: Ein JWKS mit mehr als 64 Schlüsseln wird abgelehnt
// (Identitätsanbieter nicht verfügbar); bereits gemerkte Schlüssel bleiben
// erhalten. 64 Schlüssel werden angenommen.
func TestKeySetCapsKeys(t *testing.T) {
	var n atomic.Int64
	srv := jwksServer(t, &n)
	now := time.Unix(1_000_000, 0)
	k := newKeySet(srv.URL, srv.Client(), func() time.Time { return now })

	n.Store(64)
	keys, err := k.keysFor("k0")
	if err != nil || len(keys) != 64 {
		t.Fatalf("64 keys must be accepted, got %d keys, err %v", len(keys), err)
	}

	// IdP now serves 65 keys; an unknown kid triggers a refresh
	n.Store(65)
	now = now.Add(keysRefreshInterval)
	if _, err := k.keysFor("k64"); !errors.Is(err, errKeysUnavailable) {
		t.Fatalf("65 keys must be rejected as unavailable, got %v", err)
	}
	if keys, err := k.keysFor("k0"); err != nil || len(keys) != 64 || keys[0].KeyID != "k0" {
		t.Fatalf("cached keys must be kept, got %d keys, err %v", len(keys), err)
	}

	// without cached keys, 65 keys leave nothing usable
	fresh := newKeySet(srv.URL, srv.Client(), time.Now)
	if keys, err := fresh.keysFor("k0"); !errors.Is(err, errKeysUnavailable) || len(keys) != 0 {
		t.Fatalf("65 keys must be rejected, got %d keys, err %v", len(keys), err)
	}
}
