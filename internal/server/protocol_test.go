package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
)

// Verhalten: Die Protokollstufe der App (Metadatum kp-protocol) wird streng
// gelesen. Fehlt sie, gilt Stufe 1 (heutige Apps). Alles Unklare ist
// bad_protocol, eine zu kleine Stufe ist app_too_old.
func TestCheckAppLevel(t *testing.T) {
	tests := []struct {
		name     string
		values   []string // nil = header missing
		minApp   int
		wantCode codes.Code
		wantMsg  string
	}{
		{"missing", nil, 1, codes.OK, ""},
		{"one", []string{"1"}, 1, codes.OK, ""},
		{"newer app", []string{"7"}, 1, codes.OK, ""},
		{"max", []string{"1000000"}, 1, codes.OK, ""},
		{"zero", []string{"0"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"negative", []string{"-1"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"plus sign", []string{"+1"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"not a number", []string{"x"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"empty", []string{""}, 1, codes.InvalidArgument, "bad_protocol"},
		{"leading space", []string{" 1"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"trailing space", []string{"1 "}, 1, codes.InvalidArgument, "bad_protocol"},
		{"two values", []string{"1", "1"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"too large", []string{"1000001"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"overflow", []string{"99999999999999999999999"}, 1, codes.InvalidArgument, "bad_protocol"},
		{"too old", []string{"1"}, 2, codes.FailedPrecondition, "app_too_old"},
		{"missing is level 1, too old", nil, 2, codes.FailedPrecondition, "app_too_old"},
		{"bad beats too old", []string{"x"}, 2, codes.InvalidArgument, "bad_protocol"},
		{"exactly min", []string{"2"}, 2, codes.OK, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			md := metadata.MD{}
			if tt.values != nil {
				md[protocolHeader] = tt.values
			}
			err := checkAppLevel(md, tt.minApp)
			st := status.Convert(err)
			if st.Code() != tt.wantCode || (tt.wantMsg != "" && st.Message() != tt.wantMsg) {
				t.Fatalf("checkAppLevel(%q, %d) = %v, want %v %q", tt.values, tt.minApp, err, tt.wantCode, tt.wantMsg)
			}
		})
	}
}

func withProtocol(ctx context.Context, level string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, protocolHeader, level)
}

// Verhalten: Eine zu alte App bekommt FAILED_PRECONDITION app_too_old mit
// der Mindeststufe im Trailer, noch vor der Anmeldeprüfung (ohne Token kein
// Unauthenticated) und ohne Daten; das Audit nennt den Grund.
func TestTooOldAppRejectedBeforeAuth(t *testing.T) {
	e := newSecureEnv(t, envOpts{minApp: 2})
	c := e.pki.ClientCert(t, "kc", "alice")
	cl := e.client(t, &c)

	var trailer metadata.MD
	resp, err := cl.GetPulse(withProtocol(withToken(""), "1"), &kubepulsev1.GetPulseRequest{}, grpc.Trailer(&trailer))
	if code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "app_too_old" {
		t.Fatalf("want FailedPrecondition app_too_old before auth, got %v", err)
	}
	if resp != nil {
		t.Fatal("no data for a too old app")
	}
	if got := trailer.Get(minAppLevelTrailer); len(got) != 1 || got[0] != "2" {
		t.Fatalf("trailer %s = %q, want [2]", minAppLevelTrailer, got)
	}

	// with a valid token the handler would answer; it must not be called
	resp, err = cl.GetPulse(withProtocol(withToken(e.token(t, "alice", time.Hour)), "1"), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.FailedPrecondition || resp != nil {
		t.Fatalf("authenticated too old app must get no data, got %v, %v", resp, err)
	}
	if !strings.Contains(e.logs.String(), "reason=app_too_old") {
		t.Errorf("audit log misses reason=app_too_old:\n%s", e.logs.String())
	}
}

// Verhalten: Ein kaputtes kp-protocol ist bad_protocol (vor der Anmeldung);
// das Audit nennt den Grund, aber nie den gesendeten Wert.
func TestBadProtocolRejectedAndNotLogged(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).GetPulse(withProtocol(withToken(""), "evil-value"), &kubepulsev1.GetPulseRequest{})
	if code(err) != codes.InvalidArgument || status.Convert(err).Message() != "bad_protocol" {
		t.Fatalf("want InvalidArgument bad_protocol, got %v", err)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "reason=bad_protocol") {
		t.Errorf("audit log misses reason=bad_protocol:\n%s", logs)
	}
	if strings.Contains(logs, "evil-value") {
		t.Errorf("audit log must not contain the raw header value:\n%s", logs)
	}
}

// Verhalten: Ein Stream (WatchPulse) einer zu alten App endet mit
// app_too_old, bevor ein einziger Puls gesendet wird.
func TestTooOldAppStreamEndsBeforeFirstPulse(t *testing.T) {
	e := newSecureEnv(t, envOpts{minApp: 2})
	c := e.pki.ClientCert(t, "kc", "alice")
	stream, err := e.client(t, &c).WatchPulse(withProtocol(withToken(e.token(t, "alice", time.Hour)), "1"), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := stream.Recv()
	if p != nil {
		t.Fatal("too old app must not receive a pulse")
	}
	if code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "app_too_old" {
		t.Fatalf("want FailedPrecondition app_too_old, got %v", err)
	}
	if got := stream.Trailer().Get(minAppLevelTrailer); len(got) != 1 || got[0] != "2" {
		t.Fatalf("trailer %s = %q, want [2]", minAppLevelTrailer, got)
	}
	if !strings.Contains(e.logs.String(), "reason=app_too_old") {
		t.Errorf("audit log misses reason=app_too_old:\n%s", e.logs.String())
	}
}

// enrollClient starts an enrollment server with opts and returns a client.
func enrollClient(t *testing.T, opts EnrollOptions) (kubepulsev1.EnrollServiceClient, *syncBuffer) {
	t.Helper()
	e := newSecureEnv(t, envOpts{})
	reloader, err := NewCertReloader(e.certFile, e.keyFile, e.caFile, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	opts.Logger = slog.New(slog.NewTextHandler(logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = ServeEnroll(ctx, lis, stubEnroll{}, reloader.ServerOnlyTLSConfig(), opts) }()

	cfg := &tls.Config{RootCAs: e.pki.ServerCAPool(), ServerName: "localhost", MinVersion: tls.VersionTLS13}
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return kubepulsev1.NewEnrollServiceClient(conn), logs
}

// Verhalten: Auch der Anmelde-Port lehnt zu alte und kaputte Apps ab, bevor
// der EnrollService (und damit die Anmeldeprüfung) läuft.
func TestEnrollRejectsTooOldApp(t *testing.T) {
	cl, logs := enrollClient(t, EnrollOptions{MaxConnsPerIP: 64, MinAppLevel: 2})
	var trailer metadata.MD
	_, err := cl.EnrollDevice(withProtocol(withToken(""), "1"), &kubepulsev1.EnrollDeviceRequest{}, grpc.Trailer(&trailer))
	if code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "app_too_old" {
		t.Fatalf("want FailedPrecondition app_too_old, got %v", err)
	}
	if got := trailer.Get(minAppLevelTrailer); len(got) != 1 || got[0] != "2" {
		t.Fatalf("trailer %s = %q, want [2]", minAppLevelTrailer, got)
	}
	_, err = cl.EnrollDevice(withProtocol(withToken(""), "evil-value"), &kubepulsev1.EnrollDeviceRequest{})
	if code(err) != codes.InvalidArgument || status.Convert(err).Message() != "bad_protocol" {
		t.Fatalf("want InvalidArgument bad_protocol, got %v", err)
	}
	l := logs.String()
	for _, want := range []string{"audit=true", "reason=app_too_old", "reason=bad_protocol", "result=FailedPrecondition", "result=InvalidArgument"} {
		if !strings.Contains(l, want) {
			t.Errorf("enroll audit log misses %q:\n%s", want, l)
		}
	}
	if strings.Contains(l, "evil-value") {
		t.Errorf("enroll audit log must not contain the raw header value:\n%s", l)
	}
}

// Verhalten (Regression): Heutige Apps schicken kein kp-protocol und
// funktionieren mit der Standard-Mindeststufe weiter, unary, Stream und
// Anmeldung; ebenso Apps, die Stufe 1 ausdrücklich senden.
func TestCurrentAppWithoutHeaderStillWorks(t *testing.T) {
	e := newSecureEnv(t, envOpts{})
	c := e.pki.ClientCert(t, "kc", "alice")
	cl := e.client(t, &c)
	for _, ctx := range []context.Context{
		withToken(e.token(t, "alice", time.Hour)),
		withProtocol(withToken(e.token(t, "alice", time.Hour)), "1"),
	} {
		if p, err := cl.GetPulse(ctx, &kubepulsev1.GetPulseRequest{}); err != nil || p.PodsTotal != 7 {
			t.Fatalf("GetPulse: %v, %v", p, err)
		}
	}
	stream, err := cl.WatchPulse(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.WatchPulseRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := stream.Recv(); err != nil || p.PodsTotal != 7 {
		t.Fatalf("WatchPulse: %v, %v", p, err)
	}

	ecl, _ := enrollClient(t, EnrollOptions{})
	if _, err := ecl.EnrollDevice(withToken(""), &kubepulsev1.EnrollDeviceRequest{}); code(err) != codes.Unauthenticated {
		t.Fatalf("enroll without kp-protocol must reach the service, got %v", err)
	}
}
