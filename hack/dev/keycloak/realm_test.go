package keycloak_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type realmClient struct {
	ClientID                  string            `json:"clientId"`
	PublicClient              bool              `json:"publicClient"`
	DirectAccessGrantsEnabled bool              `json:"directAccessGrantsEnabled"`
	RedirectURIs              []string          `json:"redirectUris"`
	OptionalClientScopes      []string          `json:"optionalClientScopes"`
	DefaultClientScopes       []string          `json:"defaultClientScopes"`
	Attributes                map[string]string `json:"attributes"`
}

type realmUser struct {
	Username   string   `json:"username"`
	RealmRoles []string `json:"realmRoles"`
}

// TestRealmForApp pins the realm settings the iOS app and the CLI rely on.
func TestRealmForApp(t *testing.T) {
	raw, err := os.ReadFile("kube-pulse-realm.json")
	if err != nil {
		t.Fatal(err)
	}
	var realm struct {
		RevokeRefreshToken               bool          `json:"revokeRefreshToken"`
		RefreshTokenMaxReuse             *int          `json:"refreshTokenMaxReuse"`
		OfflineSessionIdleTimeout        int           `json:"offlineSessionIdleTimeout"`
		OfflineSessionMaxLifespanEnabled bool          `json:"offlineSessionMaxLifespanEnabled"`
		OfflineSessionMaxLifespan        int           `json:"offlineSessionMaxLifespan"`
		Clients                          []realmClient `json:"clients"`
		Users                            []realmUser   `json:"users"`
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

	// Imported users get no default roles. Without the realm role
	// offline_access Keycloak refuses the app's "openid profile offline_access"
	// request at the token endpoint (not_allowed).
	for _, name := range []string{"alice", "bob"} {
		u := slices.IndexFunc(realm.Users, func(u realmUser) bool {
			return u.Username == name
		})
		if u < 0 {
			t.Errorf("user %s missing", name)
			continue
		}
		if !slices.Contains(realm.Users[u].RealmRoles, "offline_access") {
			t.Errorf("user %s needs realm role offline_access (app sessions), has %v", name, realm.Users[u].RealmRoles)
		}
	}

	idx := slices.IndexFunc(realm.Clients, func(c realmClient) bool {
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
	// The apps request `profile` for the name shown as "signed in as".
	if !slices.Contains(c.DefaultClientScopes, "profile") && !slices.Contains(c.OptionalClientScopes, "profile") {
		t.Errorf("client scopes lack profile (default %v, optional %v)", c.DefaultClientScopes, c.OptionalClientScopes)
	}
	if c.Attributes["pkce.code.challenge.method"] != "S256" {
		t.Errorf("PKCE S256 must stay required, attributes %v", c.Attributes)
	}
	// Keycloak "Require DPoP bound tokens": for a public client access and
	// refresh tokens are bound to the device key (cnf.jkt), which the agent
	// requires (dpop: required).
	if c.Attributes["dpop.bound.access.tokens"] != "true" {
		t.Errorf("dpop.bound.access.tokens must be \"true\", attributes %v", c.Attributes)
	}
}
