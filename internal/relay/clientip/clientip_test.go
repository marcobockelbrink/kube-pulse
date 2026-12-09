package clientip

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestParse(t *testing.T) {
	p, err := Parse(" 10.0.0.0/8, 172.18.0.0/16 ")
	if err != nil || len(p) != 2 {
		t.Fatalf("p=%v err=%v", p, err)
	}
	if p, err := Parse(""); err != nil || len(p) != 0 {
		t.Fatalf("empty: p=%v err=%v", p, err)
	}
	if _, err := Parse("nonsense"); err == nil {
		t.Fatal("bad cidr accepted")
	}
}

func TestFromIgnoresXFFFromUntrusted(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "203.0.113.7:5555"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	trusted, _ := Parse("10.0.0.0/8")
	if got := From(r, trusted); got != netip.MustParseAddr("203.0.113.7") {
		t.Fatalf("got %v", got)
	}
}

func TestFromUsesXFFFromTrustedProxy(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.0.0.2:5555"
	r.Header.Set("X-Forwarded-For", "9.9.9.9, 1.2.3.4, 10.0.0.5")
	trusted, _ := Parse("10.0.0.0/8")
	if got := From(r, trusted); got != netip.MustParseAddr("1.2.3.4") {
		t.Fatalf("got %v", got)
	}
}

func TestFromMalformedXFF(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.0.0.2:5555"
	r.Header.Set("X-Forwarded-For", "not-an-ip")
	trusted, _ := Parse("10.0.0.0/8")
	if got := From(r, trusted); got != netip.MustParseAddr("10.0.0.2") {
		t.Fatalf("got %v", got)
	}
}

func TestKeyGroupsIPv6By56(t *testing.T) {
	a := Key(netip.MustParseAddr("2001:db8:1:2a:1::1"))
	b := Key(netip.MustParseAddr("2001:db8:1:2b:ffff::9"))
	c := Key(netip.MustParseAddr("2001:db8:1:100::1"))
	if a != b {
		t.Fatalf("same /56 differs: %s vs %s", a, b)
	}
	if a == c {
		t.Fatalf("different /56 equal: %s", a)
	}
	if got := Key(netip.MustParseAddr("192.0.2.7")); got != "192.0.2.7" {
		t.Fatalf("ipv4 key = %s", got)
	}
}
