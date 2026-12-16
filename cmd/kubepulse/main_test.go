package main

import (
	"testing"
	"time"
)

func TestCheckBrowserURL(t *testing.T) {
	ok := []string{
		"https://sso.example.org/realms/ops/protocol/openid-connect/auth?client_id=kube-pulse",
		"http://localhost:8080/auth",
		"http://127.0.0.1:9000/auth",
		"http://[::1]:8080/auth",
	}
	for _, u := range ok {
		if err := checkBrowserURL(u); err != nil {
			t.Errorf("%q should be allowed: %v", u, err)
		}
	}
	bad := []string{
		"file:///etc/passwd",
		"http://sso.example.org/auth", // http nur auf Loopback
		"http://169.254.169.254/latest/meta-data",
		"ftp://example.org/",
		"javascript:alert(1)",
		":://broken",
		"noscheme",
		"",
	}
	for _, u := range bad {
		if err := checkBrowserURL(u); err == nil {
			t.Errorf("%q should be refused", u)
		}
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	if got, err := parseSince("2h", now); err != nil || !got.Equal(now.Add(-2*time.Hour)) {
		t.Errorf("duration: %v %v", got, err)
	}
	if got, err := parseSince("2026-01-01T00:00:00Z", now); err != nil || got.Year() != 2026 || got.Day() != 1 {
		t.Errorf("rfc3339: %v %v", got, err)
	}
	if got, err := parseSince("", now); err != nil || !got.IsZero() {
		t.Errorf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"gestern", "-1h", "0s"} {
		if _, err := parseSince(bad, now); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}
