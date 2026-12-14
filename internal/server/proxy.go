package server

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	proxyproto "github.com/pires/go-proxyproto"
)

const (
	// proxyHeaderTimeout is how long a trusted sender may take to deliver its
	// PROXY line. A proxy writes it first thing, so this is generous.
	proxyHeaderTimeout = 5 * time.Second
	// maxPendingProxyHeaders bounds the connections whose line is still being
	// read; they do not count against the connection limits yet.
	maxPendingProxyHeaders = 256
	// proxyRejectLogEvery: at most one warning per interval for refused
	// connections of trusted senders (with the count since the last one).
	proxyRejectLogEvery = time.Minute
)

// ProxyListener makes connections from the trusted senders (a reverse proxy
// such as Traefik) carry the address of the real client: it reads their PROXY
// protocol line (v1 or v2) and reports the address named there as RemoteAddr,
// so the limits per address and the audit log see the client, not the proxy.
//
//   - Trusted sender: the line is mandatory. Without one, with a broken or
//     slow one, or with one that names no TCP client (v2 LOCAL), the
//     connection is closed.
//   - Any other sender: no line is read and its own address counts. A line it
//     sends anyway reaches TLS as payload and fails the handshake, so nobody
//     outside the list can name an address.
//
// An empty list switches this off: l is returned unchanged. log may be nil.
func ProxyListener(l net.Listener, trusted []netip.Prefix, log *slog.Logger) net.Listener {
	return newProxyListener(l, trusted, proxyHeaderTimeout, log)
}

func newProxyListener(l net.Listener, trusted []netip.Prefix, timeout time.Duration, log *slog.Logger) net.Listener {
	if len(trusted) == 0 {
		return l
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &proxyListener{
		Listener: l,
		trusted:  trusted,
		timeout:  timeout,
		log:      log,
		ready:    make(chan net.Conn),
		failed:   make(chan error, 1),
		done:     make(chan struct{}),
		pending:  make(chan struct{}, maxPendingProxyHeaders),
	}
}

// proxyListener reads each PROXY line in its own goroutine: a sender that is
// slow with its line holds up neither Accept nor other connections.
type proxyListener struct {
	net.Listener
	trusted []netip.Prefix
	timeout time.Duration

	start   sync.Once
	stop    sync.Once
	ready   chan net.Conn
	failed  chan error
	done    chan struct{}
	pending chan struct{}
	log     *slog.Logger

	mu       sync.Mutex
	rejected int       // since the last warning
	warned   time.Time // last warning
}

func (l *proxyListener) Accept() (net.Conn, error) {
	l.start.Do(func() { go l.loop() })
	select {
	case c := <-l.ready:
		return c, nil
	case err := <-l.failed:
		// Keep failing: the inner listener is gone for good.
		l.failed <- err
		return nil, err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *proxyListener) Close() error {
	l.stop.Do(func() { close(l.done) })
	return l.Listener.Close()
}

func (l *proxyListener) loop() {
	var backoff time.Duration
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			// Like grpc.Server.Serve: a temporary error (e.g. out of file
			// descriptors) is retried, only a permanent one ends the listener.
			var ne interface{ Temporary() bool }
			if errors.As(err, &ne) && ne.Temporary() {
				backoff = min(max(2*backoff, 5*time.Millisecond), time.Second)
				select {
				case <-time.After(backoff):
					continue
				case <-l.done:
					return
				}
			}
			l.failed <- err
			return
		}
		backoff = 0
		if !l.isTrusted(c.RemoteAddr()) {
			l.hand(c)
			continue
		}
		select {
		case l.pending <- struct{}{}:
			go func() {
				defer func() { <-l.pending }()
				l.readLine(c)
			}()
		default:
			l.reject(c, "too many connections waiting for their PROXY line")
		}
	}
}

// readLine reads the PROXY line of a trusted sender and hands the connection
// on, or closes it.
func (l *proxyListener) readLine(c net.Conn) {
	// Close while the line is still outstanding must not leave c open.
	read := make(chan struct{})
	go func() {
		select {
		case <-l.done:
			_ = c.Close()
		case <-read:
		}
	}()
	_ = c.SetReadDeadline(time.Now().Add(l.timeout))
	br := bufio.NewReader(c)
	// A TCP probe (kubelet, load balancer) connects and closes without a
	// byte. From a trusted network that is no refusal: close quietly, or the
	// warning would be permanent and hide a proxy that sends no line.
	// The same for one that ends with a reset; only running into the deadline
	// without a byte is a refusal.
	if _, err := br.Peek(1); err != nil {
		var ne net.Error
		if !(errors.As(err, &ne) && ne.Timeout()) {
			close(read)
			_ = c.Close()
			return
		}
	}
	h, err := proxyproto.Read(br)
	close(read)
	if err != nil {
		l.reject(c, "no valid PROXY line in time")
		return
	}
	src, _, ok := h.TCPAddrs()
	if !ok || !h.Command.IsProxy() {
		l.reject(c, "PROXY line names no TCP client")
		return
	}
	if err := c.SetReadDeadline(time.Time{}); err != nil {
		_ = c.Close()
		return
	}
	l.hand(&proxiedConn{Conn: c, r: br, remote: src})
}

// proxiedConn is a connection whose PROXY line has been read: what was read
// past the line is still in r, and the client named in the line is the remote
// address.
type proxiedConn struct {
	net.Conn
	r      *bufio.Reader
	remote net.Addr
}

func (c *proxiedConn) Read(b []byte) (int, error) { return c.r.Read(b) }
func (c *proxiedConn) RemoteAddr() net.Addr       { return c.remote }

// reject closes a connection of a trusted sender and says so, at most once
// per proxyRejectLogEvery: without a line in the log, a proxy that does not
// send the PROXY line looks like an agent that is simply unreachable.
func (l *proxyListener) reject(c net.Conn, reason string) {
	from := c.RemoteAddr().String()
	_ = c.Close()
	select {
	case <-l.done: // closed by us on shutdown, not a refusal
		return
	default:
	}
	l.mu.Lock()
	l.rejected++
	n, due := l.rejected, time.Since(l.warned) >= proxyRejectLogEvery
	if due {
		l.rejected, l.warned = 0, time.Now()
	}
	l.mu.Unlock()
	if due {
		l.log.Warn("connection from a trusted proxy refused", slog.String("reason", reason),
			slog.String("sender", from), slog.Int("refused", n))
	}
}

func (l *proxyListener) hand(c net.Conn) {
	select {
	case l.ready <- c:
	case <-l.done:
		_ = c.Close()
	}
}

func (l *proxyListener) isTrusted(a net.Addr) bool {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	for _, p := range l.trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
