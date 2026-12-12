package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"

	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

func newTestVerifier(t *testing.T, providers map[string]*authtest.Provider, groupsClaim string) *Verifier {
	t.Helper()
	var cfgs []IssuerConfig
	var client = providers[firstKey(providers)].Client()
	for name, p := range providers {
		cfgs = append(cfgs, IssuerConfig{Name: name, URL: p.URL(), Audience: "kube-pulse", GroupsClaim: groupsClaim})
	}
	return NewVerifier(context.Background(), cfgs, client)
}

func firstKey(m map[string]*authtest.Provider) string {
	for k := range m {
		return k
	}
	return ""
}

func TestVerifyValidToken(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	tok := p.Token(t, map[string]any{"sub": "u-1", "aud": "kube-pulse", "preferred_username": "marco", "groups": []string{"kube-pulse-viewers"}})

	id, err := v.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if id.Issuer != "kc" || id.Subject != "u-1" || id.Username != "marco" ||
		len(id.Groups) != 1 || id.Groups[0] != "kube-pulse-viewers" || id.Expiry.IsZero() {
		t.Errorf("unexpected identity: %+v", id)
	}
}

func TestVerifyRejects(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	foreign, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Now()
	cases := map[string]string{
		"wrong audience": p.Token(t, map[string]any{"sub": "u", "aud": "other"}),
		"unknown issuer": p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse", "iss": "https://evil.example"}),
		"expired":        p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse", "exp": now.Add(-time.Minute).Unix()}),
		"not yet valid":  p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse", "nbf": now.Add(time.Hour).Unix()}),
		"foreign key": p.TokenWithKey(t, jose.SigningKey{Algorithm: jose.ES256, Key: foreign},
			map[string]any{"iss": p.URL(), "sub": "u", "aud": "kube-pulse", "exp": now.Add(time.Hour).Unix()}),
		"no sub":    p.Token(t, map[string]any{"aud": "kube-pulse"}),
		"not a jwt": "hello",
		"empty":     "",
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("expected ErrUnauthenticated, got %v", err)
			}
		})
	}
}

func TestVerifyRejectsWrongAlgorithms(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	claims := map[string]any{"iss": p.URL(), "sub": "u", "aud": "kube-pulse", "exp": time.Now().Add(time.Hour).Unix()}

	hs := p.TokenWithKey(t, jose.SigningKey{Algorithm: jose.HS256, Key: []byte("0123456789abcdef0123456789abcdef")}, claims)
	enc := base64.RawURLEncoding
	none := enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." +
		enc.EncodeToString([]byte(`{"iss":"`+p.URL()+`","sub":"u","aud":"kube-pulse","exp":9999999999}`)) + "."

	for name, tok := range map[string]string{"HS256": hs, "none": none} {
		t.Run(name, func(t *testing.T) {
			if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("expected ErrUnauthenticated, got %v", err)
			}
		})
	}
}

func TestVerifyZitadelRoleMap(t *testing.T) {
	p := authtest.NewProvider(t)
	claim := "urn:zitadel:iam:org:project:roles"
	v := newTestVerifier(t, map[string]*authtest.Provider{"zitadel": p}, claim)
	tok := p.Token(t, map[string]any{"sub": "u-2", "aud": []string{"kube-pulse", "other"}, "azp": "kube-pulse",
		claim: map[string]any{"kube-pulse-viewers": map[string]any{"org1": "example.org"}}})

	id, err := v.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if len(id.Groups) != 1 || id.Groups[0] != "kube-pulse-viewers" {
		t.Errorf("unexpected groups: %v", id.Groups)
	}
}

func TestVerifyIssuerDiscoveryUnavailable(t *testing.T) {
	up := authtest.NewProvider(t)
	down := authtest.NewProvider(t)
	cfgs := []IssuerConfig{
		{Name: "up", URL: up.URL(), Audience: "kube-pulse", GroupsClaim: "groups"},
		{Name: "down", URL: down.URL(), Audience: "kube-pulse", GroupsClaim: "groups"},
	}
	downToken := down.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})
	down.Stop()
	// both httptest servers share the same test CA, so one client trusts both
	v := NewVerifier(context.Background(), cfgs, up.Client())

	if _, err := v.Verify(context.Background(), downToken); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for unreachable issuer, got %v", err)
	}
	if _, err := v.Verify(context.Background(), up.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})); err != nil {
		t.Fatalf("reachable issuer must keep working: %v", err)
	}
}

// Verhalten: Ist ein Issuer ausgefallen, löst nicht jeder Aufruf eine neue
// Discovery aus (Schutz des IdP und des Agenten); nach der Sperrzeit wird
// erneut versucht.
func TestVerifyDiscoveryBackoff(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetFailing(true)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	now := time.Now()
	v.now = func() time.Time { return now }
	tok := p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})

	for i := 0; i < 5; i++ {
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("call %d: expected ErrUnavailable, got %v", i, err)
		}
	}
	if n := p.DiscoveryRequests(); n != 1 {
		t.Fatalf("expected 1 discovery request within the backoff window, got %d", n)
	}

	p.SetFailing(false)
	now = now.Add(31 * time.Second)
	if _, err := v.Verify(context.Background(), tok); err != nil {
		t.Fatalf("after backoff the issuer must be tried again: %v", err)
	}
}

// Verhalten: Ein Token mit unbekannter Schlüssel-ID ist ein ungültiges Token
// (zählt fürs Rate-Limit) und löst höchstens alle 30 s ein Neuladen der
// Schlüssel beim IdP aus.
func TestVerifyUnknownKeyIsUnauthenticatedAndRefreshIsLimited(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	now := time.Now()
	v.now = func() time.Time { return now }
	if _, err := v.Verify(context.Background(), p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})); err != nil {
		t.Fatalf("warm-up: %v", err)
	}
	before := p.KeysRequests()

	foreign, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	claims := map[string]any{"iss": p.URL(), "sub": "u", "aud": "kube-pulse", "exp": now.Add(time.Hour).Unix()}
	bad := p.TokenWithKeyID(t, jose.SigningKey{Algorithm: jose.ES256, Key: foreign}, "unknown-kid", claims)
	for i := 0; i < 5; i++ {
		if _, err := v.Verify(context.Background(), bad); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("call %d: expected ErrUnauthenticated, got %v", i, err)
		}
	}
	if n := p.KeysRequests() - before; n > 1 {
		t.Fatalf("expected at most 1 JWKS refresh within 30s, got %d", n)
	}
}

// Verhalten: Ist der JWKS-Endpunkt des IdP gestört, ist das ein Ausfall
// (Unavailable), kein ungültiges Token.
func TestVerifyJWKSUnavailable(t *testing.T) {
	p := authtest.NewProvider(t)
	p.SetKeysFailing(true)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	if _, err := v.Verify(context.Background(), p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}

// Verhalten: Bricht ein Client seine Anfrage während des Schlüsselabrufs ab,
// darf das die Prüfung für alle anderen nicht 30 s lang blockieren.
func TestVerifyCancelledRequestDoesNotPoisonKeys(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	tok := p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})
	// discovery first, so the cancelled call reaches the key fetch
	is := v.issuers[p.URL()]
	if _, err := is.get(oidc.ClientContext(context.Background(), v.client), v.client, time.Now()); err != nil {
		t.Fatal(err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = v.Verify(cancelled, tok)

	if _, err := v.Verify(context.Background(), tok); err != nil {
		t.Fatalf("a cancelled request must not block later verifications: %v", err)
	}
}

// Verhalten: Auch eine abgebrochene Anfrage während der Discovery blockiert
// den Issuer nicht für die Sperrzeit.
func TestVerifyCancelledRequestDoesNotPoisonDiscovery(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	tok := p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = v.Verify(cancelled, tok)

	if _, err := v.Verify(context.Background(), tok); err != nil {
		t.Fatalf("a cancelled request must not trigger the discovery backoff: %v", err)
	}
}

// Verhalten: Keycloak-Gruppenpfade bleiben vollständig, damit eine
// Untergruppe gleichen Namens nicht die Rechte der Top-Level-Gruppe erbt.
func TestVerifyKeepsFullGroupPath(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	tok := p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse", "groups": []string{"/kube-pulse-viewers", "/team-x/kube-pulse-viewers"}})
	id, err := v.Verify(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Groups) != 2 || id.Groups[0] != "/kube-pulse-viewers" || id.Groups[1] != "/team-x/kube-pulse-viewers" {
		t.Errorf("groups must keep their full path, got %v", id.Groups)
	}
}

// Verhalten: Hat ein Token mehrere Audiences, muss es für kube-pulse
// ausgestellt sein (azp == audience); fremde Tokens, die uns nur mitführen,
// werden abgelehnt.
func TestVerifyMultiAudienceRequiresAZP(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	foreign := p.Token(t, map[string]any{"sub": "u", "aud": []string{"other-app", "kube-pulse"}, "azp": "other-app"})
	if _, err := v.Verify(context.Background(), foreign); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("token issued to another app must be rejected, got %v", err)
	}
	own := p.Token(t, map[string]any{"sub": "u", "aud": []string{"kube-pulse", "account"}, "azp": "kube-pulse"})
	if _, err := v.Verify(context.Background(), own); err != nil {
		t.Fatalf("token issued to kube-pulse must be accepted: %v", err)
	}
}

// Verhalten: JWT-Access-Tokens nach RFC 9068 (Zitadel) nennen den Client in
// client_id statt azp und führen die Projekt-ID als zweite Audience. Ohne azp
// zählt client_id; ein Token für eine andere App bleibt abgelehnt.
func TestVerifyMultiAudienceAcceptsClientID(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	own := p.Token(t, map[string]any{"sub": "u", "aud": []string{"kube-pulse", "project-1"}, "client_id": "kube-pulse"})
	if _, err := v.Verify(context.Background(), own); err != nil {
		t.Fatalf("RFC 9068 token issued to kube-pulse must be accepted: %v", err)
	}
	foreign := p.Token(t, map[string]any{"sub": "u", "aud": []string{"kube-pulse", "project-1"}, "client_id": "other-app"})
	if _, err := v.Verify(context.Background(), foreign); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("token issued to another app must be rejected, got %v", err)
	}
	both := p.Token(t, map[string]any{"sub": "u", "aud": []string{"kube-pulse", "project-1"}, "azp": "other-app", "client_id": "kube-pulse"})
	if _, err := v.Verify(context.Background(), both); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("a present azp decides, got %v", err)
	}
	// A present but unusable azp (null, not a string) never falls back to
	// client_id: fail closed, like a malformed cnf.
	for _, bad := range []any{nil, 42} {
		tok := p.Token(t, map[string]any{"sub": "u", "aud": []string{"kube-pulse", "project-1"}, "azp": bad, "client_id": "kube-pulse"})
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("azp %v must be rejected, got %v", bad, err)
		}
	}
}

// Verhalten: Ein noch nicht gültiges Token (nbf) wird nach der Uhr des
// Verifiers bewertet.
func TestVerifyNotBeforeUsesVerifierClock(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	future := time.Now().Add(10 * time.Minute)
	tok := p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse", "nbf": future.Add(-time.Minute).Unix(), "iat": future.Add(-time.Minute).Unix()})
	v.now = func() time.Time { return future }
	if _, err := v.Verify(context.Background(), tok); err != nil {
		t.Fatalf("token valid at the verifier's time must pass the nbf check: %v", err)
	}
}

// Verhalten: Kommt ein Token mit neuem Schlüssel (Rollover beim IdP) und der
// IdP ist beim Nachladen nicht erreichbar, ist das ein Ausfall (Unavailable),
// kein ungültiges Token – die App soll ihre Anmeldung behalten.
func TestVerifyKeyRolloverDuringOutageIsUnavailable(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	now := time.Now()
	v.now = func() time.Time { return now }
	if _, err := v.Verify(context.Background(), p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse"})); err != nil {
		t.Fatal(err)
	}
	p.SetKeysFailing(true)
	now = now.Add(31 * time.Second)
	foreign, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rolled := p.TokenWithKeyID(t, jose.SigningKey{Algorithm: jose.ES256, Key: foreign}, "new-kid",
		map[string]any{"iss": p.URL(), "sub": "u", "aud": "kube-pulse", "exp": now.Add(time.Hour).Unix()})
	if _, err := v.Verify(context.Background(), rolled); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unknown key while the IdP is unreachable must be Unavailable, got %v", err)
	}
}

// Verhalten: Verify liest cnf.jkt (RFC 9449) und übernimmt die DPoP-Regel
// des Issuers. Jedes vorhandene cnf muss ein gültiges jkt tragen – ein cnf,
// das kein Objekt ist, kein jkt hat (z. B. nur x5t#S256) oder ein kaputtes
// jkt, wird auch bei dpop: optional abgelehnt; nur ein Token ganz ohne cnf
// gilt bei optional als ungebunden.
func TestVerifyReadsDPoPBinding(t *testing.T) {
	p := authtest.NewProvider(t)
	opt := authtest.NewProvider(t)
	v := NewVerifier(context.Background(), []IssuerConfig{
		{Name: "kc", URL: p.URL(), Audience: "kube-pulse", GroupsClaim: "groups", DPoP: "required"},
		{Name: "zi", URL: opt.URL(), Audience: "kube-pulse", GroupsClaim: "groups", DPoP: "optional"},
	}, p.Client())
	device := vectorKey(t, loadDPoPVector(t).PrivateScalarHex) // thumbprint = vectorThumbprint
	const (
		bound    = "bound"
		unbound  = "unbound"
		rejected = "rejected"
	)
	malformed := map[string]any{
		"cnf without jkt":   map[string]any{"x5t#S256": "abc"},
		"cnf not an object": "jkt",
		"cnf number":        123,
		"cnf list":          []any{vectorThumbprint},
		"cnf null":          nil,
		"jkt not a string":  map[string]any{"jkt": 123},
		"jkt empty":         map[string]any{"jkt": ""},
		"jkt padded":        map[string]any{"jkt": vectorThumbprint + "="},
	}
	type tc struct {
		name    string
		p       *authtest.Provider
		cnf     any
		hasCnf  bool
		want    string
		wantOpt bool
	}
	cases := []tc{
		{"required bound", p, map[string]any{"jkt": vectorThumbprint}, true, bound, false},
		{"required no cnf", p, nil, false, rejected, false},
		{"optional bound", opt, map[string]any{"jkt": vectorThumbprint}, true, bound, true},
		{"optional no cnf", opt, nil, false, unbound, true},
	}
	for name, cnf := range malformed {
		cases = append(cases, tc{"required " + name, p, cnf, true, rejected, false}, tc{"optional " + name, opt, cnf, true, rejected, true})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			claims := map[string]any{"sub": "u", "aud": "kube-pulse"}
			if c.hasCnf {
				claims["cnf"] = c.cnf
			}
			id, err := v.Verify(context.Background(), c.p.Token(t, claims))
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if id.DPoPOptional != c.wantOpt {
				t.Errorf("DPoPOptional=%v, want %v", id.DPoPOptional, c.wantOpt)
			}
			isBound, err := CheckDPoP(id, device)
			got := unbound
			switch {
			case err != nil:
				got = rejected
			case isBound:
				got = bound
			}
			if got != c.want {
				t.Errorf("JKT=%q: got %s, want %s (err=%v)", id.JKT, got, c.want, err)
			}
		})
	}
}

// Verhalten: Ohne Issuer (nur Einladungen) wird jedes OIDC-Token abgelehnt,
// ohne Panik.
func TestVerifyWithoutIssuersRejectsEveryToken(t *testing.T) {
	v := NewVerifier(context.Background(), nil, nil)
	tok := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://a","sub":"x"}`)) + ".sig"
	for _, raw := range []string{tok, "garbage", ""} {
		if _, err := v.Verify(context.Background(), raw); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("token %q: want ErrUnauthenticated, got %v", raw, err)
		}
	}
	if _, ok := v.Issuer("kc"); ok {
		t.Error("no issuer expected")
	}
}

// Verhalten: Die Identität trägt den at_hash-Claim (leer, wenn er fehlt) und
// das Algorithmus-Kürzel, mit dem die Signatur tatsächlich geprüft wurde.
func TestTokenIdentityCarriesVerifiedAlg(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	base := map[string]any{"sub": "u-1", "aud": "kube-pulse"}

	with, err := v.Verify(context.Background(), p.IDTokenWithAtHash(t, base, "77QmUPtjPfzWtF2AnpK9RQ"))
	if err != nil {
		t.Fatal(err)
	}
	if with.Alg != "ES256" || with.AtHash != "77QmUPtjPfzWtF2AnpK9RQ" {
		t.Errorf("want alg ES256 and the at_hash claim, got alg=%q at_hash=%q", with.Alg, with.AtHash)
	}
	without, err := v.Verify(context.Background(), p.Token(t, base))
	if err != nil {
		t.Fatal(err)
	}
	if without.Alg != "ES256" || without.AtHash != "" {
		t.Errorf("want alg ES256 and empty at_hash, got alg=%q at_hash=%q", without.Alg, without.AtHash)
	}
}
