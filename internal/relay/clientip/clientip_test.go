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
