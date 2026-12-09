// Package clientip ermittelt die Adresse des Aufrufers. X-Forwarded-For
// zählt nur, wenn die Anfrage von einem eingestellten Proxy kommt; sonst
// ließe sich die Rate-Grenze mit einem erfundenen Header umgehen.
package clientip

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Parse liest eine kommagetrennte Liste von CIDRs; leer ergibt keine.
func Parse(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: %w", part, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// From liefert die Client-Adresse: die Socket-Adresse, oder – wenn diese
// ein vertrauenswürdiger Proxy ist – den rechtesten Eintrag aus
// X-Forwarded-For, der selbst kein vertrauenswürdiger Proxy ist.
func From(r *http.Request, trusted []netip.Prefix) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	sock, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	sock = sock.Unmap()
	if !isTrusted(sock, trusted) {
		return sock
	}
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil {
			return sock
		}
		a = a.Unmap()
		if !isTrusted(a, trusted) {
			return a
		}
	}
	return sock
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Key macht aus einer Client-Adresse den Schlüssel für Rate-Grenzen:
// IPv4 bleibt einzeln, IPv6 wird auf das /56-Netz gekürzt – ein Anschluss
// bekommt meist ein ganzes /56 oder /64 und könnte sonst mit jeder neuen
// Adresse die Grenze umgehen.
func Key(a netip.Addr) string {
	if a.Is6() && !a.Is4In6() {
		return netip.PrefixFrom(a, 56).Masked().String()
	}
	return a.Unmap().String()
}
