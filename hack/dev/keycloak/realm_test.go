package keycloak_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// TestRealmForApp pins the realm settings the iOS app and the CLI rely on.
func TestRealmForApp(t *testing.T) {
	raw, err := os.ReadFile("kube-pulse-realm.json")
	if err != nil {
		t.Fatal(err)
	}
	var realm struct {
		RevokeRefreshToken               bool `json:"revokeRefreshToken"`
		RefreshTokenMaxReuse             *int `json:"refreshTokenMaxReuse"`
		OfflineSessionIdleTimeout        int  `json:"offlineSessionIdleTimeout"`
		OfflineSessionMaxLifespanEnabled bool `json:"offlineSessionMaxLifespanEnabled"`
		OfflineSessionMaxLifespan        int  `json:"offlineSessionMaxLifespan"`
		Clients                          []struct {
			ClientID                  string   `json:"clientId"`
			PublicClient              bool     `json:"publicClient"`
			DirectAccessGrantsEnabled bool     `json:"directAccessGrantsEnabled"`
			RedirectURIs              []string `json:"redirectUris"`
			OptionalClientScopes      []string `json:"optionalClientScopes"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(raw, &realm); err != nil {
		t.Fatal(err)
	}

	if !realm.RevokeRefreshToken {
		t.Error("revokeRefreshToken must be true (refresh token rotation)")
	}
	if realm.RefreshTokenMaxReuse == nil || *realm.RefreshTokenMaxReuse != 0 {
		t.Errorf("refreshTokenMaxReuse must be explicitly 0, got %v", realm.RefreshTokenMaxReuse)
	}
	if realm.OfflineSessionIdleTimeout != 1209600 {
		t.Errorf("offlineSessionIdleTimeout = %d, want 1209600 (14 days)", realm.OfflineSessionIdleTimeout)
	}
	if !realm.OfflineSessionMaxLifespanEnabled {
		t.Error("offlineSessionMaxLifespanEnabled must be true")
	}
	if realm.OfflineSessionMaxLifespan != 2592000 {
		t.Errorf("offlineSessionMaxLifespan = %d, want 2592000 (30 days)", realm.OfflineSessionMaxLifespan)
	}

	idx := slices.IndexFunc(realm.Clients, func(c struct {
		ClientID                  string   `json:"clientId"`
		PublicClient              bool     `json:"publicClient"`
		DirectAccessGrantsEnabled bool     `json:"directAccessGrantsEnabled"`
		RedirectURIs              []string `json:"redirectUris"`
		OptionalClientScopes      []string `json:"optionalClientScopes"`
	}) bool {
		return c.ClientID == "kube-pulse"
	})
	if idx < 0 {
		t.Fatal("client kube-pulse missing")
	}
	c := realm.Clients[idx]
	if !c.PublicClient {
		t.Error("kube-pulse must stay a public client")
	}
	if c.DirectAccessGrantsEnabled {
		t.Error("password grant must stay disabled")
	}
	for _, want := range []string{
		"http://127.0.0.1/*", // CLI (RFC 8252)
		"io.github.marcobockelbrink.kubepulse:/oauth/callback", // iOS app
	} {
		if !slices.Contains(c.RedirectURIs, want) {
			t.Errorf("redirectUris %v lacks %q", c.RedirectURIs, want)
		}
	}
	if !slices.Contains(c.OptionalClientScopes, "offline_access") {
		t.Errorf("optionalClientScopes %v lacks offline_access", c.OptionalClientScopes)
	}
}
