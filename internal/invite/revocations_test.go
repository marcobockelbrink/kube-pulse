package invite

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func newRevClient(objs ...runtime.Object) *fake.FakeDynamicClient {
	return fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{RevocationsGVR: "RevocationList"}, objs...)
}

func revObj(name string, serial any, expires any) *unstructured.Unstructured {
	spec := map[string]any{}
	if serial != nil {
		spec["serial"] = serial
	}
	if expires != nil {
		spec["expiresAt"] = expires
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Revocation",
		"metadata": map[string]any{"name": name, "namespace": ns, "resourceVersion": "1"},
		"spec":     spec,
	}}
}

func syncedRevocations(t *testing.T, c *fake.FakeDynamicClient, clk *fakeClock) Revocations {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := NewRevocations(ctx, c, ns, clk.Now)
	eventually(t, "revocations loaded", func() bool { return r.Ready(clk.Now()) == nil })
	return r
}

// Verhalten: Seriennummern werden als Kleinbuchstaben-Hex ohne führende
// Nullen, ohne 0x und ohne Doppelpunkte verglichen, beim Lesen der Objekte
// wie bei der Anfrage; Ungültiges wird abgelehnt.
func TestSerialNormalisation(t *testing.T) {
	for in, want := range map[string]string{
		"ab": "ab", "00ab": "ab", "AB": "ab", "0xAB": "ab", "0X00ab": "ab", "00:AB": "ab", "0a:1b:2c": "a1b2c", "0": "0", "00": "0",
	} {
		if got, ok := NormalizeSerial(in); !ok || got != want {
			t.Errorf("NormalizeSerial(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "0x", ":", "xyz", "-ab", "a b", "ab:", ":ab", "a::b", "0xg1"} {
		if got, ok := NormalizeSerial(bad); ok {
			t.Errorf("NormalizeSerial(%q) = %q, want rejected", bad, got)
		}
	}
	clk := &fakeClock{t: t0}
	r := syncedRevocations(t, newRevClient(revObj("rev-1", "000ABC", t0.Add(time.Hour).Format(time.RFC3339))), clk)
	for _, q := range []string{"abc", "0abc", "ABC", "0x0abc", "0a:bc"} {
		if !r.Revoked(q) {
			t.Errorf("Revoked(%q) = false, want true", q)
		}
	}
	if r.Revoked("abcd") || r.Revoked("") || r.Revoked("bc") {
		t.Error("other serials must not match")
	}
}

// Verhalten: Eine Sperre gilt nur bis expiresAt (eingespeiste Uhr); danach
// zählt sie nicht mehr.
func TestExpiredRevocationIgnored(t *testing.T) {
	clk := &fakeClock{t: t0}
	r := syncedRevocations(t, newRevClient(
		revObj("rev-1", "ab", t0.Add(time.Minute).Format(time.RFC3339)),
		revObj("rev-2", "cd", t0.Add(-time.Second).Format(time.RFC3339))), clk)
	if !r.Revoked("ab") {
		t.Fatal("a revocation before its expiry must count")
	}
	if r.Revoked("cd") {
		t.Fatal("an expired revocation must not count")
	}
	clk.Advance(time.Minute)
	if r.Revoked("ab") {
		t.Fatal("a revocation must not count from expiresAt on")
	}
}

// Verhalten: Fehlerhafte Objekte (Seriennummer fehlt, kein Hex, falscher
// Typ; Ablauf fehlt oder unlesbar) werden übersprungen und nur mit Name und
// Feld geloggt; der Store läuft weiter und gültige Sperren gelten.
func TestMalformedRevocationIgnored(t *testing.T) {
	var buf lockedLog
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	exp := t0.Add(time.Hour).Format(time.RFC3339)
	clk := &fakeClock{t: t0}
	r := syncedRevocations(t, newRevClient(
		revObj("rev-noserial", nil, exp),
		revObj("rev-badserial", "zz-secretish", exp),
		revObj("rev-typed", int64(171), exp),
		revObj("rev-noexp", "ab", nil),
		revObj("rev-badexp", "ab", "tomorrow-ish"),
		revObj("rev-ok", "cd", exp)), clk)
	if r.Revoked("ab") {
		t.Error("a revocation without valid expiresAt must not count")
	}
	if !r.Revoked("cd") {
		t.Error("the valid revocation must count")
	}
	eventually(t, "warnings", func() bool { return strings.Count(buf.String(), "malformed revocation") >= 5 })
	logs := buf.String()
	for _, want := range []string{"rev-noserial", "spec.serial", "rev-badexp", "spec.expiresAt"} {
		if !strings.Contains(logs, want) {
			t.Errorf("log misses %q:\n%s", want, logs)
		}
	}
	for _, never := range []string{"zz-secretish", "tomorrow-ish"} {
		if strings.Contains(logs, never) {
			t.Errorf("log must not contain the value %q:\n%s", never, logs)
		}
	}
}

// Verhalten: Vor dem ersten vollständigen Laden meldet Ready ErrNotLoaded
// (passt auch zu ErrUnavailable), danach nil.
func TestRevocationsReadyNotLoadedBeforeSync(t *testing.T) {
	c := newRevClient()
	release := make(chan struct{})
	c.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		<-release
		return false, nil, nil
	})
	clk := &fakeClock{t: t0}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := NewRevocations(ctx, c, ns, clk.Now)
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrNotLoaded) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ready before load = %v, want ErrNotLoaded", err)
	}
	close(release)
	eventually(t, "loaded", func() bool { return r.Ready(clk.Now()) == nil })
}

// Verhalten: Eine neue, gültige Sperre meldet OnRevoke mit der normalisierten
// Seriennummer; abgelaufene und fehlerhafte melden nichts. Die Ereignisse
// kommen in Reihenfolge: zwischen den beiden gültigen Sperren (die zweite ist
// das positive Signal, dass alles davor verarbeitet ist) darf nichts kommen.
func TestOnRevokeReportsSerial(t *testing.T) {
	c := newRevClient()
	l := newLinkFor(c, "revocations", RevocationsGVR)
	clk := &fakeClock{t: t0}
	r := syncedRevocations(t, c, clk)
	l.waitRegistered(t)
	got := make(chan string, 8)
	r.OnRevoke(func(s string) { got <- s })
	exp := t0.Add(time.Hour).Format(time.RFC3339)
	for _, o := range []*unstructured.Unstructured{
		revObj("rev-new", "00AB", exp),
		revObj("rev-old", "11", t0.Add(-time.Hour).Format(time.RFC3339)),
		revObj("rev-bad", "xx", exp),
		revObj("rev-last", "CD", exp),
	} {
		if err := c.Tracker().Add(o); err != nil {
			t.Fatal(err)
		}
	}
	if s := recvDevice(t, got, "OnRevoke"); s != "ab" {
		t.Fatalf("OnRevoke(%q), want ab", s)
	}
	if s := recvDevice(t, got, "OnRevoke"); s != "cd" {
		t.Fatalf("OnRevoke(%q) between the valid revocations, want cd next", s)
	}
}

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// scriptedLists answers the n-th list of resource (1-based) with
// answer(n); a nil error blocks until the test ends. It returns the number
// of list attempts begun: attempt n+1 beginning proves attempt n completed
// (the tracker's end() ran before the reflector retried).
func scriptedLists(t *testing.T, c *fake.FakeDynamicClient, resource string, answer func(n int32) error) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c.PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
		err := answer(n.Add(1))
		if err == nil {
			<-release
			return true, nil, errors.New("test ended")
		}
		return true, nil, err
	})
	return &n
}

func notFound() error { return apierrors.NewNotFound(RevocationsGVR.GroupResource(), "") }

func startRevocations(t *testing.T, c *fake.FakeDynamicClient, clk *fakeClock) Revocations {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return NewRevocations(ctx, c, ns, clk.Now)
}

// waitAttempts waits (bounded, past the reflector's retry backoff) until
// at least n list attempts have begun.
func waitAttempts(t *testing.T, n *atomic.Int32, atLeast int32) {
	t.Helper()
	eventuallyWithin(t, 20*time.Second, "list attempts", func() bool { return n.Load() >= atLeast })
}

// Verhalten: Zwei abgeschlossene Versuche, beide NotFound (Ressourcentyp
// fehlt, CRD nicht installiert), ergeben ErrAbsent, und das passt nicht zu
// ErrUnavailable.
func TestRevocationsReadyAbsentOnNotFound(t *testing.T) {
	c := newRevClient()
	n := scriptedLists(t, c, "revocations", func(int32) error { return notFound() })
	clk := &fakeClock{t: t0}
	r := startRevocations(t, c, clk)
	waitAttempts(t, n, 3) // two completed
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrAbsent) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ready after two NotFound = %v, want ErrAbsent (not matching ErrUnavailable)", err)
	}
}

// Verhalten: Ein einzelnes NotFound öffnet nichts: hängt der nächste
// Versuch, bleibt es ErrNotLoaded.
func TestRevocationsSingleNotFoundThenHangIsNotAbsent(t *testing.T) {
	c := newRevClient()
	n := scriptedLists(t, c, "revocations", func(i int32) error {
		if i == 1 {
			return notFound()
		}
		return nil // hang
	})
	clk := &fakeClock{t: t0}
	r := startRevocations(t, c, clk)
	waitAttempts(t, n, 2) // first completed, second in flight
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrNotLoaded) {
		t.Fatalf("Ready after one NotFound and a hanging retry = %v, want ErrNotLoaded", err)
	}
}

// Verhalten: NotFound und danach Forbidden ist nicht „fehlt“: jedes andere
// Ergebnis setzt die Zählung zurück, so dass auch ein weiteres NotFound
// danach erst das erste einer neuen Reihe ist.
func TestRevocationsNotFoundThenForbiddenIsNotAbsent(t *testing.T) {
	c := newRevClient()
	n := scriptedLists(t, c, "revocations", func(i int32) error {
		switch i {
		case 1, 3:
			return notFound()
		case 2:
			return apierrors.NewForbidden(RevocationsGVR.GroupResource(), "", errors.New("no role"))
		}
		return nil // hang
	})
	clk := &fakeClock{t: t0}
	r := startRevocations(t, c, clk)
	waitAttempts(t, n, 2) // NotFound completed, Forbidden begun
	waitAttempts(t, n, 4) // NotFound, Forbidden, NotFound completed
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrNotLoaded) {
		t.Fatalf("Ready after NotFound, Forbidden, NotFound = %v, want ErrNotLoaded", err)
	}
}

// Verhalten: Nach zwei NotFound hängt ein Versuch länger als 10 s: dann ist
// es wieder ErrNotLoaded (vielleicht ist die CRD inzwischen da, die Antwort
// fehlt nur); bis 10 s bleibt es ErrAbsent.
func TestRevocationsAbsentThenLongAttemptIsNotAbsent(t *testing.T) {
	c := newRevClient()
	n := scriptedLists(t, c, "revocations", func(i int32) error {
		if i <= 2 {
			return notFound()
		}
		return nil // hang
	})
	clk := &fakeClock{t: t0}
	r := startRevocations(t, c, clk)
	waitAttempts(t, n, 3)
	clk.Advance(10 * time.Second)
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrAbsent) {
		t.Fatalf("Ready with an attempt in flight for 10s = %v, want ErrAbsent", err)
	}
	clk.Advance(time.Second)
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrNotLoaded) {
		t.Fatalf("Ready with an attempt in flight for 11s = %v, want ErrNotLoaded", err)
	}
}

// Verhalten: Jeder andere Fehler beim ersten Laden (hier Forbidden: Role
// fehlt) ist nicht „fehlt“, sondern ErrNotLoaded.
func TestRevocationsReadyForbiddenIsNotLoaded(t *testing.T) {
	c := newRevClient()
	var lists atomic.Int32
	c.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		lists.Add(1)
		return true, nil, apierrors.NewForbidden(RevocationsGVR.GroupResource(), "", errors.New("no role"))
	})
	clk := &fakeClock{t: t0}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := NewRevocations(ctx, c, ns, clk.Now)
	waitAttempts(t, &lists, 3) // two Forbidden completed
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrNotLoaded) || errors.Is(err, ErrAbsent) {
		t.Fatalf("Ready after Forbidden = %v, want ErrNotLoaded", err)
	}
}

// Verhalten: War der Store geladen und verschwindet danach die CRD (Relist
// liefert NotFound), gilt die Regel für getrennte Stores: bis 5 Minuten
// bleiben die bekannten Sperren in Kraft, danach Unavailable – nie ErrAbsent.
func TestRevocationsSyncedThenNotFoundIsStale(t *testing.T) {
	c := newRevClient(revObj("rev-1", "ab", t0.Add(time.Hour).Format(time.RFC3339)))
	l := newLinkFor(c, "revocations", RevocationsGVR)
	var gone atomic.Bool
	c.PrependReactor("list", "revocations", func(clienttesting.Action) (bool, runtime.Object, error) {
		if gone.Load() {
			return true, nil, apierrors.NewNotFound(RevocationsGVR.GroupResource(), "")
		}
		return false, nil, nil
	})
	clk := &fakeClock{t: t0}
	r := syncedRevocations(t, c, clk)
	l.waitRegistered(t)
	gone.Store(true)
	l.stopWatch()
	eventually(t, "disconnect to be recorded", func() bool { return r.Ready(clk.Now().Add(6*time.Minute)) != nil })
	if err := r.Ready(clk.Now()); err != nil || !r.Revoked("ab") {
		t.Fatalf("within 5 minutes the known revocations stay: Ready=%v", err)
	}
	clk.Advance(5*time.Minute + time.Second)
	if err := r.Ready(clk.Now()); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrAbsent) {
		t.Fatalf("Ready after 5m with CRD gone = %v, want ErrUnavailable", err)
	}
}

// Verhalten: Der Einladungs-Store bleibt wie er war: fehlt seine CRD, ist er
// nie geladen und meldet ErrUnavailable (nie ErrAbsent).
func TestInviteStoreAbsentCRDStaysUnavailable(t *testing.T) {
	c := newClient()
	var lists atomic.Int32
	c.PrependReactor("list", "invitations", func(clienttesting.Action) (bool, runtime.Object, error) {
		lists.Add(1)
		return true, nil, apierrors.NewNotFound(gvr.GroupResource(), "")
	})
	clk := &fakeClock{t: t0}
	s := startStore(t, c, clk)
	waitAttempts(t, &lists, 3) // two NotFound completed
	if err := s.Ready(clk.Now()); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrAbsent) {
		t.Fatalf("invitation store without CRD: Ready = %v, want ErrUnavailable", err)
	}
}
