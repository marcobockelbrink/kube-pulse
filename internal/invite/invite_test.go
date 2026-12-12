package invite

import (
	"errors"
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
	assertReason(t, Usable(open(), t0.Add(DefaultValidity+time.Second)), ErrExpired)
}

func TestUsableRejectsAtExactExpiry(t *testing.T) {
	assertReason(t, Usable(open(), t0.Add(DefaultValidity)), ErrExpired)
}

func TestUsableRejectsZeroCreatedAt(t *testing.T) {
	inv := open()
	inv.CreatedAt = time.Time{}
	assertReason(t, Usable(inv, t0.Add(time.Minute)), ErrNoCreationTime)
}

func TestUsableRejectsDeviceWithoutRedeemedAt(t *testing.T) {
	for name, f := range map[string]func(*Invitation){
		"deviceID":   func(i *Invitation) { i.DeviceID = "dev-1" },
		"certSHA256": func(i *Invitation) { i.CertSHA256 = "aa" },
	} {
		inv := open()
		f(&inv)
		if err := Usable(inv, t0.Add(time.Minute)); !errors.Is(err, ErrRedeemed) {
			t.Errorf("%s set, RedeemedAt zero: err = %v, want ErrRedeemed", name, err)
		}
	}
}

// assertReason checks the specific reason and the uniform ErrNotUsable.
func assertReason(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("err = %v, want reason %v", err, want)
	}
	if !errors.Is(err, ErrNotUsable) {
		t.Errorf("err = %v does not match ErrNotUsable", err)
	}
}

func TestUsableRejectsRedeemed(t *testing.T) {
	inv := open()
	inv.RedeemedAt = t0.Add(time.Minute)
	assertReason(t, Usable(inv, t0.Add(2*time.Minute)), ErrRedeemed)
}

func TestUsableRejectsLongerThan24h(t *testing.T) {
	inv := open()
	inv.ExpiresAt = inv.CreatedAt.Add(MaxValidity + time.Second)
	assertReason(t, Usable(inv, t0.Add(time.Minute)), ErrTooLong)
}

func TestUsableRejectsInvalidPerson(t *testing.T) {
	for _, p := range []string{"", "Anna", "a:b", "-a", strings.Repeat("a", 41)} {
		inv := open()
		inv.Person = p
		if err := Usable(inv, t0.Add(time.Minute)); !errors.Is(err, ErrInvalidPerson) || !errors.Is(err, ErrNotUsable) {
			t.Errorf("person %q: err = %v, want ErrInvalidPerson", p, err)
		}
	}
}
