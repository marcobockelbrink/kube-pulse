package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/auth/authtest"
)

func TestVerifyReadsAuthTimeAndACR(t *testing.T) {
	p := authtest.NewProvider(t)
	v := newTestVerifier(t, map[string]*authtest.Provider{"kc": p}, "groups")
	at := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	id, err := v.Verify(context.Background(), p.Token(t, map[string]any{"sub": "u", "aud": "kube-pulse", "auth_time": at.Unix(), "acr": "mfa"}))
	if err != nil {
		t.Fatal(err)
	}
	if !id.AuthTime.Equal(at) || id.ACR != "mfa" {
		t.Errorf("auth_time/acr not read: %+v", id)
	}
	cfg, ok := v.Issuer("kc")
	if !ok || cfg.Name != "kc" {
		t.Errorf("Issuer lookup: %+v %v", cfg, ok)
	}
	if _, ok := v.Issuer("nope"); ok {
		t.Error("unknown issuer must not be found")
	}
}

func TestRequireFreshLogin(t *testing.T) {
	now := time.Now()
	cases := map[string]struct {
		at time.Time
		ok bool
	}{
		"1 min ago":       {now.Add(-time.Minute), true},
		"5m20s ago":       {now.Add(-5*time.Minute - 20*time.Second), true},
		"6 min ago":       {now.Add(-6 * time.Minute), false},
		"missing":         {time.Time{}, false},
		"far in future":   {now.Add(time.Minute), false},
		"slightly future": {now.Add(10 * time.Second), true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := RequireFreshLogin(TokenIdentity{AuthTime: c.at}, now, 5*time.Minute)
			if c.ok && err != nil {
				t.Fatalf("expected ok, got %v", err)
			}
			if !c.ok && (!errors.Is(err, ErrUnauthenticated) || !strings.Contains(err.Error(), "fresh login required")) {
				t.Fatalf("expected fresh-login error, got %v", err)
			}
		})
	}
}

func TestRequireACR(t *testing.T) {
	if err := RequireACR(TokenIdentity{}, nil); err != nil {
		t.Errorf("no requirement: %v", err)
	}
	if err := RequireACR(TokenIdentity{ACR: "mfa"}, []string{"gold", "mfa"}); err != nil {
		t.Errorf("allowed acr: %v", err)
	}
	for _, acr := range []string{"", "1", "MFA"} {
		if err := RequireACR(TokenIdentity{ACR: acr}, []string{"mfa"}); !errors.Is(err, ErrPermissionDenied) {
			t.Errorf("acr %q must be denied, got %v", acr, err)
		}
	}
}

func TestLoadIssuersEnrollAcr(t *testing.T) {
	got, err := LoadIssuers(writeFile(t, "issuers:\n  - {name: kc, url: https://a, audience: x, enrollAcr: [mfa, gold]}\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].EnrollACR) != 2 || got[0].EnrollACR[0] != "mfa" {
		t.Errorf("enrollAcr not loaded: %+v", got[0])
	}
}
