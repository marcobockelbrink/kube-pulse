package invite

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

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
// Seriennummer; abgelaufene und fehlerhafte melden nichts.
func TestOnRevokeReportsSerial(t *testing.T) {
	c := newRevClient()
	l := newLinkFor(c, "revocations", RevocationsGVR)
	clk := &fakeClock{t: t0}
	r := syncedRevocations(t, c, clk)
	l.waitRegistered(t)
	got := make(chan string, 4)
	r.OnRevoke(func(s string) { got <- s })
	exp := t0.Add(time.Hour).Format(time.RFC3339)
	for _, o := range []*unstructured.Unstructured{
		revObj("rev-old", "11", t0.Add(-time.Hour).Format(time.RFC3339)),
		revObj("rev-bad", "xx", exp),
		revObj("rev-new", "00AB", exp),
	} {
		if err := c.Tracker().Add(o); err != nil {
			t.Fatal(err)
		}
	}
	if s := recvDevice(t, got, "OnRevoke"); s != "ab" {
		t.Fatalf("OnRevoke(%q), want ab", s)
	}
	select {
	case s := <-got:
		t.Fatalf("unexpected OnRevoke(%q)", s)
	case <-time.After(50 * time.Millisecond):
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
