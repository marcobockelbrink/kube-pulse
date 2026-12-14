package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	proxyproto "github.com/pires/go-proxyproto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

var (
	loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	// Vertraut ist nur ein fremdes Netz: der Test-Client (127.0.0.1) ist dann "fremd".
	elsewhere = []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}
)

const phone = "203.0.113.7"

func v1Line(src string) []byte {
	return []byte("PROXY TCP4 " + src + " 10.0.0.1 51000 443\r\n")
}

func v2Line(t *testing.T, src string) []byte {
	t.Helper()
	h := proxyproto.HeaderProxyFromAddrs(2,
		&net.TCPAddr{IP: net.ParseIP(src), Port: 51000}, &net.TCPAddr{IP: net.ParseIP("10.0.0.1"), Port: 443})
	b, err := h.Format()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type accepted struct {
	conn net.Conn
	err  error
}

// listen startet den Listener und liefert angenommene Verbindungen über einen Kanal.
func listen(t *testing.T, trusted []netip.Prefix, timeout time.Duration) (net.Listener, <-chan accepted) {
	t.Helper()
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newProxyListener(inner, trusted, timeout, nil)
	out := make(chan accepted, 16)
	go func() {
		for {
			c, err := lis.Accept()
			out <- accepted{c, err}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { _ = lis.Close() })
	return lis, out
}

func dial(t *testing.T, lis net.Listener, first []byte) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if len(first) > 0 {
		if _, err := c.Write(first); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func next(t *testing.T, out <-chan accepted) net.Conn {
	t.Helper()
	select {
	case a := <-out:
		if a.err != nil {
			t.Fatalf("accept: %v", a.err)
		}
		t.Cleanup(func() { _ = a.conn.Close() })
		return a.conn
	case <-time.After(2 * time.Second):
		t.Fatal("no connection accepted")
		return nil
	}
}

func none(t *testing.T, out <-chan accepted, wait time.Duration) {
	t.Helper()
	select {
	case a := <-out:
		if a.err == nil {
			t.Fatalf("connection from %s must not be accepted", a.conn.RemoteAddr())
		}
		t.Fatalf("accept: %v", a.err)
	case <-time.After(wait):
	}
}

// closedByPeer: Die Gegenseite hat die Verbindung geschlossen (kein Byte, dann EOF oder Reset).
func closedByPeer(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := c.Read(make([]byte, 1))
	var ne net.Error
	if n != 0 || err == nil || (errors.As(err, &ne) && ne.Timeout()) {
		t.Fatalf("connection must be closed by the agent, got n=%d err=%v", n, err)
	}
}

func host(t *testing.T, a net.Addr) string {
	t.Helper()
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Regel 1: Vertrauter Absender mit PROXY-Zeile -> es zählt die Adresse aus der Zeile.
func TestProxyTrustedSenderReportsClientAddress(t *testing.T) {
	for name, line := range map[string][]byte{"v1": v1Line(phone), "v2": v2Line(t, phone)} {
		t.Run(name, func(t *testing.T) {
			lis, out := listen(t, loopback, time.Second)
			c := dial(t, lis, append(line, "hello"...))
			got := next(t, out)
			if h := host(t, got.RemoteAddr()); h != phone {
				t.Fatalf("RemoteAddr = %s, want the phone's address %s", h, phone)
			}
			// Die Zeile ist verbraucht, die Nutzdaten kommen unverändert an.
			buf := make([]byte, 5)
			_ = got.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := io.ReadFull(got, buf); err != nil || string(buf) != "hello" {
				t.Fatalf("payload = %q, err %v", buf, err)
			}
			_ = c
		})
	}
}

// Regel 2: Vertrauter Absender ohne PROXY-Zeile -> abgelehnt, nie durchgereicht.
func TestProxyTrustedSenderWithoutLineIsRejected(t *testing.T) {
	lis, out := listen(t, loopback, time.Second)
	// Sieht aus wie der Anfang eines TLS-Handshakes, also keine PROXY-Zeile.
	c := dial(t, lis, []byte{0x16, 0x03, 0x01, 0x02, 0x00, 0x01, 0x00, 0x01, 0xfc, 0x03, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00})
	none(t, out, 300*time.Millisecond)
	closedByPeer(t, c)
}

// Regel 3: Fremder Absender -> keine Zeile gelesen, es zählt seine echte Adresse;
// eine mitgeschickte Zeile bleibt als Nutzdaten stehen (der TLS-Aufbau scheitert daran).
func TestProxyUntrustedSenderCannotNameAnAddress(t *testing.T) {
	lis, out := listen(t, elsewhere, time.Second)
	line := v1Line(phone)
	dial(t, lis, line)
	got := next(t, out)
	if h := host(t, got.RemoteAddr()); h != "127.0.0.1" {
		t.Fatalf("RemoteAddr = %s, want the real sender 127.0.0.1", h)
	}
	buf := make([]byte, len(line))
	_ = got.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(got, buf); err != nil || string(buf) != string(line) {
		t.Fatalf("the line must reach TLS unread, got %q, err %v", buf, err)
	}
}

// Regel 4: Jedes Telefon hinter dem vertrauten Absender hat seine eigene Grenze.
func TestProxyConnectionLimitCountsPerClient(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newLimitListener(newProxyListener(inner, loopback, time.Second, nil), 16, 1)
	t.Cleanup(func() { _ = lis.Close() })
	out := make(chan accepted, 16)
	go func() {
		for {
			c, err := lis.Accept()
			out <- accepted{c, err}
			if err != nil {
				return
			}
		}
	}()
	dial(t, lis, v1Line(phone))
	if h := host(t, next(t, out).RemoteAddr()); h != phone {
		t.Fatalf("first connection from %s, want %s", h, phone)
	}
	// Dasselbe Telefon noch einmal: über der Grenze (1 je Adresse).
	second := dial(t, lis, v1Line(phone))
	none(t, out, 300*time.Millisecond)
	closedByPeer(t, second)
	// Ein anderes Telefon über denselben Absender kommt durch.
	dial(t, lis, v1Line("198.51.100.9"))
	if h := host(t, next(t, out).RemoteAddr()); h != "198.51.100.9" {
		t.Fatalf("other phone reported as %s", h)
	}
}

// Regel 5: Schalter aus -> eine PROXY-Zeile wird nie gelesen.
func TestProxyOffNeverReadsALine(t *testing.T) {
	lis, out := listen(t, nil, time.Second)
	line := v1Line(phone)
	dial(t, lis, line)
	got := next(t, out)
	if h := host(t, got.RemoteAddr()); h != "127.0.0.1" {
		t.Fatalf("RemoteAddr = %s, want 127.0.0.1", h)
	}
	buf := make([]byte, len(line))
	_ = got.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(got, buf); err != nil || string(buf) != string(line) {
		t.Fatalf("line must stay unread, got %q, err %v", buf, err)
	}
}

// Regel 6: Eine verzögerte Zeile wird nach der Frist geschlossen und hält
// währenddessen keine andere Verbindung auf. "PRO" ist der Anfang einer Zeile,
// der Parser wartet also auf den Rest (eine abgebrochene v1-Zeile lehnt er sofort ab).
func TestProxyStalledLineIsDroppedAndBlocksNobody(t *testing.T) {
	for name, first := range map[string][]byte{"nothing sent": nil, "start of a line": []byte("PRO")} {
		t.Run(name, func(t *testing.T) {
			lis, out := listen(t, loopback, 200*time.Millisecond)
			stalled := dial(t, lis, first)
			// Währenddessen kommt eine vollständige Verbindung sofort durch.
			dial(t, lis, v1Line("198.51.100.9"))
			if h := host(t, next(t, out).RemoteAddr()); h != "198.51.100.9" {
				t.Fatalf("second connection reported as %s", h)
			}
			start := time.Now()
			closedByPeer(t, stalled) // wartet höchstens 2 s
			if d := time.Since(start); d > time.Second {
				t.Fatalf("stalled connection closed after %s, want about 200ms", d)
			}
			none(t, out, 100*time.Millisecond)
		})
	}
}

// Regel 6: Eine kaputte Zeile wird sofort geschlossen.
func TestProxyBrokenLineIsRejected(t *testing.T) {
	lis, out := listen(t, loopback, time.Second)
	c := dial(t, lis, []byte("PROXY TCP4 not-an-address 10.0.0.1 1 2\r\n"))
	none(t, out, 300*time.Millisecond)
	closedByPeer(t, c)
}

// Eine v2-Zeile ohne Adresse (LOCAL, z. B. eine Prüfung des Proxys selbst) nennt
// kein Telefon: abgelehnt, sonst zählte wieder die Adresse des Proxys.
func TestProxyLineWithoutAddressIsRejected(t *testing.T) {
	lis, out := listen(t, loopback, time.Second)
	local := []byte{0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51, 0x55, 0x49, 0x54, 0x0a, 0x20, 0x00, 0x00, 0x00}
	c := dial(t, lis, local)
	none(t, out, 300*time.Millisecond)
	closedByPeer(t, c)
}

// Schließen beendet Accept und lässt keine halbfertige Verbindung offen.
func TestProxyCloseEndsAccept(t *testing.T) {
	lis, out := listen(t, loopback, 30*time.Second)
	pending := dial(t, lis, []byte("PRO")) // wartet auf den Rest der Zeile
	time.Sleep(50 * time.Millisecond)
	_ = lis.Close()
	select {
	case a := <-out:
		if a.err == nil {
			t.Fatal("Accept must fail after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept did not return after Close")
	}
	closedByPeer(t, pending)
}

// peerEnroll meldet, welche Absender-Adresse ein Aufruf im Dienst hat: dieselbe,
// die die Anmelde-Bremse und das Audit-Log verwenden (peer.FromContext).
type peerEnroll struct {
	kubepulsev1.UnimplementedEnrollServiceServer
	seen chan string
}

func (p peerEnroll) EnrollDevice(ctx context.Context, _ *kubepulsev1.EnrollDeviceRequest) (*kubepulsev1.EnrollDeviceResponse, error) {
	if pr, ok := peer.FromContext(ctx); ok {
		p.seen <- pr.Addr.String()
	}
	return nil, status.Error(codes.Unauthenticated, "authentication required")
}

// Regel 1, durch TLS und gRPC hindurch: Der Dienst sieht die Adresse des Telefons.
// Ohne PROXY-Zeile kommt über denselben Absender kein Aufruf an (Regel 2).
func TestProxyClientAddressReachesTheService(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	reloader, err := NewCertReloader(e.certFile, e.keyFile, e.caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	svc := peerEnroll{seen: make(chan string, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		_ = ServeEnroll(ctx, ProxyListener(inner, loopback, nil), svc, reloader.ServerOnlyTLSConfig(), EnrollOptions{MaxConnsPerIP: 64})
	}()

	call := func(line []byte) error {
		creds := credentials.NewTLS(&tls.Config{RootCAs: e.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13})
		conn, err := grpc.NewClient("passthrough:///"+inner.Addr().String(), grpc.WithTransportCredentials(creds),
			grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
				c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
				if err != nil {
					return nil, err
				}
				if _, err := c.Write(line); err != nil {
					return nil, err
				}
				return c, nil
			}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer ccancel()
		_, err = kubepulsev1.NewEnrollServiceClient(conn).EnrollDevice(cctx, &kubepulsev1.EnrollDeviceRequest{})
		return err
	}

	if err := call(v2Line(t, phone)); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("call with a PROXY line must reach the service, got %v", err)
	}
	select {
	case got := <-svc.seen:
		if h, _, _ := net.SplitHostPort(got); h != phone {
			t.Fatalf("service saw %s, want the phone's address %s", got, phone)
		}
	case <-time.After(time.Second):
		t.Fatal("service was not called")
	}

	if err := call(nil); status.Code(err) == codes.Unauthenticated {
		t.Fatal("a call without a PROXY line from a trusted sender must not reach the service")
	}
	select {
	case got := <-svc.seen:
		t.Fatalf("service was called without a PROXY line, saw %s", got)
	default:
	}
}

// Eine IPv6-Adresse aus der Zeile zählt wie jede andere (die Grenze fasst je /64 zusammen).
func TestProxyIPv6ClientAddress(t *testing.T) {
	lis, out := listen(t, loopback, time.Second)
	dial(t, lis, []byte("PROXY TCP6 2001:db8:1:2::7 2001:db8::1 51000 443\r\n"))
	got := next(t, out)
	if h := host(t, got.RemoteAddr()); h != "2001:db8:1:2::7" {
		t.Fatalf("RemoteAddr = %s", h)
	}
	if k := limitKey(remoteIP(got)); k != "2001:db8:1:2::/64" {
		t.Fatalf("limit key = %s, want the /64", k)
	}
}

// Warten mehr Verbindungen auf ihre Zeile als erlaubt, wird die nächste sofort
// geschlossen; vollständige Verbindungen kommen danach wieder durch.
func TestProxyPendingLinesAreBounded(t *testing.T) {
	// Mit einer kleinen Grenze: 256 Verbindungen auf einen Schlag überlaufen
	// auf manchen Systemen die Warteschlange des Kernels, das prüfte nicht den Agenten.
	const bound = 4
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newProxyListener(inner, loopback, 30*time.Second, nil)
	lis.(*proxyListener).pending = make(chan struct{}, bound)
	t.Cleanup(func() { _ = lis.Close() })
	out := make(chan accepted, 16)
	go func() {
		for {
			c, err := lis.Accept()
			out <- accepted{c, err}
			if err != nil {
				return
			}
		}
	}()
	var silent []net.Conn
	for range bound {
		silent = append(silent, dial(t, lis, nil))
	}
	// Bis alle Plätze belegt sind, kann einen Moment dauern: die überzählige
	// Verbindung wird geschlossen, sobald es so weit ist.
	deadline := time.Now().Add(5 * time.Second)
	for {
		extra := dial(t, lis, nil)
		_ = extra.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		_, err := extra.Read(make([]byte, 1))
		var ne net.Error
		if err != nil && !(errors.As(err, &ne) && ne.Timeout()) {
			break // geschlossen: die Grenze greift
		}
		if time.Now().After(deadline) {
			t.Fatal("a connection beyond the bound was not closed")
		}
	}
	none(t, out, 50*time.Millisecond)
	for _, c := range silent {
		_ = c.Close()
	}
	// Plätze sind wieder frei.
	deadline = time.Now().Add(5 * time.Second)
	for {
		dial(t, lis, v1Line(phone))
		select {
		case a := <-out:
			if a.err != nil {
				t.Fatal(a.err)
			}
			_ = a.conn.Close()
			return
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("no connection accepted after the pending ones were gone")
		}
	}
}

type tempErr struct{}

func (tempErr) Error() string   { return "too many open files" }
func (tempErr) Temporary() bool { return true }
func (tempErr) Timeout() bool   { return false }

// flakyListener scheitert die ersten Male mit einem vorübergehenden Fehler.
type flakyListener struct {
	net.Listener
	mu    sync.Mutex
	fails int
}

func (f *flakyListener) Accept() (net.Conn, error) {
	f.mu.Lock()
	fail := f.fails > 0
	if fail {
		f.fails--
	}
	f.mu.Unlock()
	if fail {
		return nil, tempErr{}
	}
	return f.Listener.Accept()
}

// Ein vorübergehender Fehler beim Annehmen (z. B. keine Dateideskriptoren mehr)
// beendet den Listener nicht: danach kommen wieder Verbindungen an.
func TestProxyTemporaryAcceptErrorIsRetried(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newProxyListener(&flakyListener{Listener: inner, fails: 3}, loopback, time.Second, nil)
	t.Cleanup(func() { _ = lis.Close() })
	out := make(chan accepted, 1)
	go func() {
		c, err := lis.Accept()
		out <- accepted{c, err}
	}()
	dial(t, lis, v1Line(phone))
	if h := host(t, next(t, out).RemoteAddr()); h != phone {
		t.Fatalf("RemoteAddr = %s", h)
	}
}

type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.lines = append(s.lines, string(p))
	s.mu.Unlock()
	return len(p), nil
}

func (s *logSink) all() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lines, "")
}

// Lehnt der Agent Verbindungen des vertrauten Absenders ab, steht das im Log
// (sonst sähe ein falsch eingestellter Proxy aus wie ein unerreichbarer Agent),
// aber höchstens eine Zeile je Minute.
func TestProxyRefusalIsLoggedOncePerInterval(t *testing.T) {
	sink := &logSink{}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newProxyListener(inner, loopback, time.Second, slog.New(slog.NewTextHandler(sink, nil)))
	t.Cleanup(func() { _ = lis.Close() })
	go func() {
		for {
			if _, err := lis.Accept(); err != nil {
				return
			}
		}
	}()
	for range 3 {
		closedByPeer(t, dial(t, lis, []byte{0x16, 0x03, 0x01, 0x02, 0x00, 0x01, 0x00, 0x01, 0xfc, 0x03, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00}))
	}
	got := sink.all()
	if n := strings.Count(got, "connection from a trusted proxy refused"); n != 1 {
		t.Fatalf("want exactly one warning for three refusals, got %d: %s", n, got)
	}
	if !strings.Contains(got, "no valid PROXY line") {
		t.Fatalf("warning must give the reason: %s", got)
	}
}

// Die TCP-Prüfungen des Kubelets (und eines Load Balancers) bauen nur eine
// Verbindung auf und schließen sie ohne ein Byte. Kommen sie aus einem
// vertrauten Netz, ist das keine Ablehnung: keine Zeile im Log, sonst stünde
// dort dauernd eine Warnung und verdeckte einen Proxy, der die Zeile nicht sendet.
func TestProxyProbeWithoutDataIsNotLogged(t *testing.T) {
	sink := &logSink{}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := newProxyListener(inner, loopback, 30*time.Second, slog.New(slog.NewTextHandler(sink, nil)))
	t.Cleanup(func() { _ = lis.Close() })
	out := make(chan accepted, 4)
	go func() {
		for {
			c, err := lis.Accept()
			out <- accepted{c, err}
			if err != nil {
				return
			}
		}
	}()
	for i := range 4 {
		c, err := net.Dial("tcp", lis.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 1 {
			// Manche Prüfungen enden mit einem Reset statt mit einem sauberen Ende.
			_ = c.(*net.TCPConn).SetLinger(0)
		}
		_ = c.Close()
	}
	// Eine echte Verbindung danach: Bis sie ankommt, sind die Prüfungen verarbeitet.
	dial(t, lis, v1Line(phone))
	if h := host(t, next(t, out).RemoteAddr()); h != phone {
		t.Fatalf("RemoteAddr = %s", h)
	}
	time.Sleep(100 * time.Millisecond)
	if got := sink.all(); got != "" {
		t.Fatalf("a probe that sends nothing must not be logged, got: %s", got)
	}
}
