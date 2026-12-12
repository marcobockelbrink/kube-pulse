package invite

import (
	"strings"
	"testing"
	"time"
)

func TestValidPerson(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"one char", "a", true},
		{"digit", "7", true},
		{"hyphen inside", "anna-lena", true},
		{"40 chars", strings.Repeat("a", 40), true},
		{"41 chars", strings.Repeat("a", 41), false},
		{"empty", "", false},
		{"upper case", "Anna", false},
		{"colon", "a:b", false},
		{"leading hyphen", "-anna", false},
		{"trailing hyphen", "anna-", false},
		{"single hyphen", "-", false},
		{"space", "an na", false},
		{"underscore", "an_na", false},
		{"newline suffix", "anna\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ValidPerson(c.in); got != c.want {
				t.Errorf("ValidPerson(%q) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func open() Invitation {
	return Invitation{
		ID: "inv-1", Person: "anna",
		CreatedAt: t0, ExpiresAt: t0.Add(DefaultValidity),
	}
}

func TestUsableAcceptsOpenInvitation(t *testing.T) {
	if err := Usable(open(), t0.Add(time.Minute)); err != nil {
		t.Errorf("open invitation rejected: %v", err)
	}
}

func TestUsableAccepts24hExactly(t *testing.T) {
	inv := open()
	inv.ExpiresAt = inv.CreatedAt.Add(MaxValidity)
	if err := Usable(inv, t0.Add(time.Minute)); err != nil {
		t.Errorf("24h invitation rejected: %v", err)
	}
}

func TestUsableRejectsExpired(t *testing.T) {
	if err := Usable(open(), t0.Add(DefaultValidity+time.Second)); err == nil {
		t.Error("expired invitation accepted")
	}
}

func TestUsableRejectsRedeemed(t *testing.T) {
	inv := open()
	inv.RedeemedAt = t0.Add(time.Minute)
	if err := Usable(inv, t0.Add(2*time.Minute)); err == nil {
		t.Error("redeemed invitation accepted")
	}
}

func TestUsableRejectsLongerThan24h(t *testing.T) {
	inv := open()
	inv.ExpiresAt = inv.CreatedAt.Add(MaxValidity + time.Second)
	if err := Usable(inv, t0.Add(time.Minute)); err == nil {
		t.Error("invitation valid for more than 24h accepted")
	}
}

func TestUsableRejectsInvalidPerson(t *testing.T) {
	for _, p := range []string{"", "Anna", "a:b", "-a", strings.Repeat("a", 41)} {
		inv := open()
		inv.Person = p
		if err := Usable(inv, t0.Add(time.Minute)); err == nil {
			t.Errorf("person %q accepted", p)
		}
	}
}
