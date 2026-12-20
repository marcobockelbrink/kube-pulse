package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"slices"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/kubemobadmin/kube-pulse/internal/certs"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

var certNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func testCert(t *testing.T, cn string, notAfter time.Time) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<60))
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: cn},
		NotBefore: notAfter.Add(-time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// readCall is one call of the fake reader.
type readCall struct {
	nodes []string
	only  map[string]bool
}

// fakeReader returns what the test sets and records its calls.
type fakeReader struct {
	mu          sync.Mutex
	readings    []certs.Reading
	present     map[certs.Source]bool
	unreachable int
	calls       chan readCall
}

func newFakeReader() *fakeReader { return &fakeReader{calls: make(chan readCall, 16)} }

func (f *fakeReader) set(readings []certs.Reading, unreachable int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readings, f.unreachable = readings, unreachable
	f.present = map[certs.Source]bool{}
	for _, r := range readings {
		f.present[r.Source] = true
	}
}

func (f *fakeReader) Read(_ context.Context, nodes []corev1.Node, only map[string]bool) ([]certs.Reading, map[certs.Source]bool, int) {
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name)
	}
	f.calls <- readCall{nodes: names, only: only}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readings, f.present, f.unreachable
}

func node(name string) runtime.Object {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
}

func newTestTracker(cs *fake.Clientset, r certReader, mode certs.KubeletMode) *certTracker {
	tr := newCertTracker(cs, r, mode, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tr.now = func() time.Time { return certNow }
	return tr
}

// Verhalten: Vor der ersten Prüfung meldet der Stand "nie geprüft"; danach
// stehen die Zertifikate drin, kürzeste Restlaufzeit zuerst, und der Stand
// gilt als vollständig.
func TestCertTrackerFirstCheck(t *testing.T) {
	cs := fake.NewSimpleClientset(node("n1"))
	r := newFakeReader()
	r.set([]certs.Reading{
		{Source: certs.Source{Kind: certs.KindClusterCA, Name: "cluster-ca"}, Certs: []*x509.Certificate{testCert(t, "late", certNow.Add(400*24*time.Hour))}},
		{Source: certs.Source{Kind: certs.KindClientCA, Name: "client-ca"}, Certs: []*x509.Certificate{testCert(t, "soon", certNow.Add(10*24*time.Hour))}},
	}, 0)
	tr := newTestTracker(cs, r, certs.KubeletOn)

	if got := tr.Latest(); got.Complete || !got.CheckedTime.IsZero() || len(got.Certs) != 0 {
		t.Fatalf("before the check: %+v", got)
	}
	tr.fullCheck(context.Background())
	got := tr.Latest()
	if !got.Complete || !got.CheckedTime.Equal(certNow) || got.Total != 2 || len(got.Certs) != 2 {
		t.Fatalf("after the check: %+v", got)
	}
	if got.Certs[0].Subject != "soon" || got.Certs[1].Subject != "late" {
		t.Errorf("order: %q, %q", got.Certs[0].Subject, got.Certs[1].Subject)
	}
	if call := <-r.calls; call.only != nil || !slices.Equal(call.nodes, []string{"n1"}) {
		t.Errorf("full check must read all kubelets: %+v", call)
	}
}

// Verhalten (B1): Mehr als 50 Zertifikate: der Stand des Agenten trägt alle,
// die Mitteilungen brauchen die volle Liste. Die Kappung auf 50 gilt erst beim
// Weg zu den Apps (server.certsToProto).
func TestCertTrackerKeepsFullList(t *testing.T) {
	var readings []certs.Reading
	for i := 0; i < 60; i++ {
		readings = append(readings, certs.Reading{
			Source: certs.Source{Kind: certs.KindWebhookCA, Name: fmt.Sprintf("w%02d", i)},
			Certs:  []*x509.Certificate{testCert(t, fmt.Sprintf("c%02d", i), certNow.Add(time.Duration(i+1)*24*time.Hour))},
		})
	}
	r := newFakeReader()
	r.set(readings, 0)
	tr := newTestTracker(fake.NewSimpleClientset(), r, certs.KubeletOn)
	tr.fullCheck(context.Background())
	got := tr.Latest()
	if got.Total != 60 || len(got.Certs) != 60 {
		t.Fatalf("total %d, listed %d", got.Total, len(got.Certs))
	}
	if got.Certs[0].Subject != "c00" || got.Certs[59].Subject != "c59" {
		t.Errorf("order: first %q, last %q", got.Certs[0].Subject, got.Certs[59].Subject)
	}
}

// Verhalten: Der Zustand der Kubelets folgt dem Schalter und dem Ergebnis:
// aus, kein Zugang, teils unerreichbar, alles gelesen.
func TestCertTrackerKubeletState(t *testing.T) {
	for _, tc := range []struct {
		mode        certs.KubeletMode
		unreachable int
		want        pulse.KubeletState
	}{
		{certs.KubeletOff, 0, pulse.KubeletStateOff},
		{certs.KubeletNoEgress, 0, pulse.KubeletStateNoAccess},
		{certs.KubeletOn, 2, pulse.KubeletStatePartial},
		{certs.KubeletOn, 0, pulse.KubeletStateOK},
	} {
		r := newFakeReader()
		r.set(nil, tc.unreachable)
		tr := newTestTracker(fake.NewSimpleClientset(), r, tc.mode)
		tr.fullCheck(context.Background())
		got := tr.Latest()
		if got.KubeletState != tc.want {
			t.Errorf("%s/%d: state %d, want %d", tc.mode, tc.unreachable, got.KubeletState, tc.want)
		}
		if tc.mode == certs.KubeletOn && got.KubeletsUnreachable != tc.unreachable {
			t.Errorf("unreachable = %d, want %d", got.KubeletsUnreachable, tc.unreachable)
		}
	}
}

// Verhalten: Ein Zertifikat, das mit seinem Fundort verschwindet, steht im
// nächsten Stand unter Withdrawn.
func TestCertTrackerWithdrawn(t *testing.T) {
	c := testCert(t, "gone", certNow.Add(90*24*time.Hour))
	r := newFakeReader()
	r.set([]certs.Reading{{Source: certs.Source{Kind: certs.KindWebhookCA, Name: "w"}, Certs: []*x509.Certificate{c}}}, 0)
	tr := newTestTracker(fake.NewSimpleClientset(), r, certs.KubeletOn)
	tr.fullCheck(context.Background())
	if got := tr.Latest(); len(got.Withdrawn) != 0 {
		t.Fatalf("nothing withdrawn yet: %+v", got.Withdrawn)
	}
	r.set(nil, 0)
	tr.fullCheck(context.Background())
	got := tr.Latest()
	if len(got.Withdrawn) != 1 || len(got.Certs) != 0 {
		t.Errorf("want one withdrawn and no certs: %+v", got)
	}
}

// Verhalten (Ruling H): Ersetzt eine Lesung am selben Fundort ein Zertifikat,
// steht der alte Fingerabdruck im Stand unter Renewed, nicht unter Withdrawn.
func TestCertTrackerRenewed(t *testing.T) {
	old := testCert(t, "w", certNow.Add(2*24*time.Hour))
	renewed := testCert(t, "w", certNow.Add(365*24*time.Hour))
	src := certs.Source{Kind: certs.KindWebhookCA, Name: "w"}
	r := newFakeReader()
	r.set([]certs.Reading{{Source: src, Certs: []*x509.Certificate{old}}}, 0)
	tr := newTestTracker(fake.NewSimpleClientset(), r, certs.KubeletOn)
	tr.fullCheck(context.Background())
	if got := tr.Latest(); len(got.Renewed) != 0 {
		t.Fatalf("nothing renewed yet: %v", got.Renewed)
	}
	r.set([]certs.Reading{{Source: src, Certs: []*x509.Certificate{renewed}}}, 0)
	tr.fullCheck(context.Background())
	got := tr.Latest()
	if len(got.Renewed) != 1 || len(got.Withdrawn) != 0 {
		t.Fatalf("want one renewed and none withdrawn: %+v", got)
	}
	got.Renewed[0] = "changed"
	if tr.Latest().Renewed[0] == "changed" {
		t.Error("Latest must hand out a copy of Renewed")
	}
}

// Verhalten: Latest gibt Kopien heraus; wer sie ändert, ändert den Stand nicht.
func TestCertTrackerLatestIsCopy(t *testing.T) {
	r := newFakeReader()
	r.set([]certs.Reading{{Source: certs.Source{Kind: certs.KindClusterCA, Name: "cluster-ca"},
		Certs: []*x509.Certificate{testCert(t, "a", certNow.Add(24*time.Hour))}}}, 0)
	tr := newTestTracker(fake.NewSimpleClientset(), r, certs.KubeletOn)
	tr.fullCheck(context.Background())
	got := tr.Latest()
	got.Certs[0].Subject = "changed"
	got.Certs[0].Sources[0].Name = "changed"
	if again := tr.Latest(); again.Certs[0].Subject != "a" || again.Certs[0].Sources[0].Name != "cluster-ca" {
		t.Errorf("state was changed through a copy: %+v", again.Certs[0])
	}
}

// Verhalten: Takt 6 h, um höchstens 10 % gestreut.
func TestCertTrackerInterval(t *testing.T) {
	tr := newTestTracker(fake.NewSimpleClientset(), newFakeReader(), certs.KubeletOn)
	for _, tc := range []struct {
		rnd  float64
		want time.Duration
	}{{0, 324 * time.Minute}, {0.5, 6 * time.Hour}, {1, 396 * time.Minute}} {
		tr.rnd = func() float64 { return tc.rnd }
		if got := tr.interval(); got != tc.want {
			t.Errorf("rnd %v: %v, want %v", tc.rnd, got, tc.want)
		}
	}
}

// Verhalten: Die Prüfung läuft in eigener Goroutine: beim Start voll, dann
// nach dem Takt wieder voll. Ein neuer Node im Puls löst sofort eine
// Teillesung nur seines Kubelets aus.
func TestCertTrackerRunNewNodeReadsOnlyThatKubelet(t *testing.T) {
	cs := fake.NewSimpleClientset(node("n1"))
	r := newFakeReader()
	r.set(nil, 0)
	tr := newTestTracker(cs, r, certs.KubeletOn)
	tick := make(chan time.Time)
	var asked []time.Duration
	var mu sync.Mutex
	tr.after = func(d time.Duration) <-chan time.Time {
		mu.Lock()
		asked = append(asked, d)
		mu.Unlock()
		return tick
	}
	tr.rnd = func() float64 { return 0.5 }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { tr.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	first := <-r.calls
	if first.only != nil {
		t.Fatalf("start must be a full check: %+v", first)
	}
	// Known nodes change nothing.
	tr.NoteNodes([]string{"n1"})
	select {
	case c := <-r.calls:
		t.Fatalf("no new node, but a read happened: %+v", c)
	case <-time.After(50 * time.Millisecond):
	}

	if _, err := cs.CoreV1().Nodes().Create(ctx, node("n2").(*corev1.Node), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	tr.NoteNodes([]string{"n1", "n2"})
	part := <-r.calls
	if len(part.only) != 1 || !part.only["n2"] || !slices.Equal(part.nodes, []string{"n1", "n2"}) {
		t.Errorf("partial read: only %v, nodes %v", part.only, part.nodes)
	}
	tr.NoteNodes([]string{"n1", "n2"}) // n2 is known now
	select {
	case c := <-r.calls:
		t.Fatalf("second note of n2 read again: %+v", c)
	case <-time.After(50 * time.Millisecond):
	}

	tick <- certNow
	if again := <-r.calls; again.only != nil {
		t.Errorf("the tick must start a full check: %+v", again)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) == 0 || asked[0] != 6*time.Hour {
		t.Errorf("interval asked: %v", asked)
	}
}

// Verhalten: Der Puls nimmt den letzten Stand der Prüfung mit. Der erste Puls
// vor der fertigen Prüfung ist "nicht vollständig"; danach stehen die
// Einträge im Puls. Der Puls selbst wartet nie auf die Prüfung.
func TestCollectCarriesCertState(t *testing.T) {
	cs := fake.NewSimpleClientset(node("n1"))
	a := peerAgent(t, cs, config.Config{}, &bytes.Buffer{})
	r := newFakeReader()
	r.set([]certs.Reading{{Source: certs.Source{Kind: certs.KindClusterCA, Name: "cluster-ca"},
		Certs: []*x509.Certificate{testCert(t, "ca", certNow.Add(20*24*time.Hour))}}}, 0)
	a.certs = newTestTracker(cs, r, certs.KubeletOn)

	a.collect(context.Background())
	if p, _ := a.store.Get(); p.Certs.Complete || len(p.Certs.Certs) != 0 {
		t.Fatalf("first pulse before the check: %+v", p.Certs)
	}
	a.certs.fullCheck(context.Background())
	a.collect(context.Background())
	p, _ := a.store.Get()
	if !p.Certs.Complete || len(p.Certs.Certs) != 1 || p.Certs.Certs[0].Subject != "ca" {
		t.Errorf("pulse after the check: %+v", p.Certs)
	}
}

// Verhalten: Ohne Tracker bleibt Certs im Puls leer (nie geprüft).
func TestCollectWithoutTrackerLeavesCertsZero(t *testing.T) {
	a := peerAgent(t, fake.NewSimpleClientset(node("n1")), config.Config{}, &bytes.Buffer{})
	a.collect(context.Background())
	p, _ := a.store.Get()
	if !p.Certs.CheckedTime.IsZero() || p.Certs.Complete || p.Certs.Certs != nil {
		t.Errorf("want zero value: %+v", p.Certs)
	}
}

// Verhalten: Servername und Port des API-Servers stammen aus der Verbindung
// des Agenten; ein gesetzter TLS-Servername gewinnt vor dem Host.
func TestCertReaderForUsesConnection(t *testing.T) {
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: testCert(t, "ca", certNow.Add(time.Hour)).Raw})
	for _, tc := range []struct {
		host, sni, wantName, wantPort string
	}{
		{"https://10.0.0.1:6443", "", "10.0.0.1", "6443"},
		{"https://kubernetes.default.svc", "", "kubernetes.default.svc", "443"},
		{"https://10.0.0.1:6443", "api.example.org", "api.example.org", "6443"},
		{"[fd00::1]:6443", "", "fd00::1", "6443"},
	} {
		cfg := &rest.Config{Host: tc.host, TLSClientConfig: rest.TLSClientConfig{ServerName: tc.sni, CAData: caPEM}}
		r, err := certReaderFor(cfg, fake.NewSimpleClientset(), nil, certs.KubeletOn, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		if r.ServerName != tc.wantName || r.APIPort != tc.wantPort || !bytes.Equal(r.CAData, caPEM) {
			t.Errorf("%s/%s: name %q port %q ca differs", tc.host, tc.sni, r.ServerName, r.APIPort)
		}
	}
}
