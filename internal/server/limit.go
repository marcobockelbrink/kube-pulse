package server

import (
	"net"
	"sync"
)

// limitListener caps concurrent connections globally and per source IP, so a
// single source cannot occupy all slots with idle (pre-handshake)
// connections. Connections over a limit are closed right away.
//
// Behind a layer-4 load balancer without client IP preservation all clients
// share one source IP; configure the per-IP limit accordingly (see
// docs/security-grpc.md) and enforce per-client limits at the load balancer.
type limitListener struct {
	net.Listener
	global chan struct{}
	perIP  int

	mu    sync.Mutex
	count map[string]int
}

func newLimitListener(l net.Listener, global, perIP int) net.Listener {
	return &limitListener{Listener: l, global: make(chan struct{}, global), perIP: perIP, count: map[string]int{}}
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ip := limitKey(remoteIP(c))
		if !l.acquire(ip) {
			_ = c.Close()
			continue
		}
		return &limitedConn{Conn: c, release: func() { l.release(ip) }}, nil
	}
}

func (l *limitListener) acquire(ip string) bool {
	select {
	case l.global <- struct{}{}:
	default:
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count[ip] >= l.perIP {
		<-l.global
		return false
	}
	l.count[ip]++
	return true
}

func (l *limitListener) release(ip string) {
	l.mu.Lock()
	if l.count[ip]--; l.count[ip] <= 0 {
		delete(l.count, ip)
	}
	l.mu.Unlock()
	<-l.global
}

// limitKey groups addresses into the unit an attacker typically controls:
// IPv4 per address, IPv6 per /64 prefix.
func limitKey(addr string) string {
	ip := net.ParseIP(addr)
	if ip == nil {
		return addr
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

func remoteIP(c net.Conn) string {
	if host, _, err := net.SplitHostPort(c.RemoteAddr().String()); err == nil {
		return host
	}
	return c.RemoteAddr().String()
}

type limitedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
