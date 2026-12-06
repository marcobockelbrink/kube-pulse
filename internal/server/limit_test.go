package server

import (
	"net"
	"testing"
	"time"
)

// Verhalten: Eine einzelne Quelle kann nicht alle Verbindungsplätze belegen;
// über ihr Limit hinaus werden ihre Verbindungen sofort geschlossen, wieder
// frei gewordene Plätze sind nutzbar.
func TestPerIPConnectionLimit(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newLimitListener(raw, 100, 2)
	defer func() { _ = lis.Close() }()
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			go func() { buf := make([]byte, 1); _, _ = c.Read(buf); _ = c.Close() }()
		}
	}()

	dial := func() net.Conn {
		c, err := net.Dial("tcp", raw.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	closedByServer := func(c net.Conn) bool {
		_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		_, err := c.Read(make([]byte, 1))
		ne, ok := err.(net.Error)
		return err != nil && !(ok && ne.Timeout())
	}

	a, b := dial(), dial()
	time.Sleep(50 * time.Millisecond)
	if c := dial(); !closedByServer(c) {
		t.Fatal("third connection from the same IP must be closed")
	}
	if closedByServer(a) || closedByServer(b) {
		t.Fatal("connections within the limit must stay open")
	}
	_ = a.Close()
	time.Sleep(100 * time.Millisecond)
	if c := dial(); closedByServer(c) {
		t.Fatal("a freed slot must be usable again")
	}
	_ = b.Close()
}

// Verhalten: IPv6-Adressen aus demselben /64 zählen als eine Quelle (ein
// Angreifer hat meist ein ganzes /64); IPv4 zählt je Adresse.
func TestLimitKeyGroupsIPv6By64(t *testing.T) {
	if limitKey("2001:db8:1:2::1") != limitKey("2001:db8:1:2:ffff:ffff:ffff:ffff") {
		t.Error("addresses of the same /64 must share one limit")
	}
	if limitKey("2001:db8:1:2::1") == limitKey("2001:db8:1:3::1") {
		t.Error("different /64 prefixes must have separate limits")
	}
	if limitKey("192.0.2.1") == limitKey("192.0.2.2") {
		t.Error("IPv4 addresses are limited individually")
	}
	if limitKey("::ffff:192.0.2.1") != limitKey("192.0.2.1") {
		t.Error("IPv4-mapped IPv6 must count as the IPv4 address")
	}
}
