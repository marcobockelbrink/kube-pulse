package certs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

type fakeDial struct {
	mu    sync.Mutex
	calls []string
	cert  func(addr string) ([]*x509.Certificate, error)
}

func (f *fakeDial) dial(_ context.Context, addr, _ string) ([]*x509.Certificate, error) {
	f.mu.Lock()
	f.calls = append(f.calls, addr)
	f.mu.Unlock()
	return f.cert(addr)
}

func ptr[T any](v T) *T { return &v }

func slice(name string, port int32, addrs ...string) *discoveryv1.EndpointSlice {
	eps := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default",
			Labels: map[string]string{"kubernetes.io/service-name": "kubernetes"}},
		Ports: []discoveryv1.EndpointPort{{Name: ptr("https"), Port: ptr(port)}},
	}
	for _, a := range addrs {
		eps.Endpoints = append(eps.Endpoints, discoveryv1.Endpoint{Addresses: []string{a}})
	}
	return eps
}

func node(name, ip string, port int32) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if ip != "" {
		n.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: ip}}
	}
	n.Status.DaemonEndpoints.KubeletEndpoint.Port = port
	return n
}

func cmap(data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "extension-apiserver-authentication", Namespace: "kube-system"}, Data: data}
}

func apiService(name string, bundle []byte) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiregistration.k8s.io/v1", "kind": "APIService",
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{},
	}}
	if bundle != nil {
		_ = unstructured.SetNestedField(u.Object, base64.StdEncoding.EncodeToString(bundle), "spec", "caBundle")
	}
	return u
}

func dynClient(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{apiServiceGVR: "APIServiceList"}, objs...)
}

func nodeList(ns ...*corev1.Node) []corev1.Node {
	var out []corev1.Node
	for _, n := range ns {
		out = append(out, *n)
	}
	return out
}

func find(rs []Reading, s Source) *Reading {
	for i := range rs {
		if rs[i].Source == s {
			return &rs[i]
		}
	}
	return nil
}

func TestReadAllSources(t *testing.T) {
	exp := t0.Add(time.Hour)
	ca, leaf, cli, fp, wh, as, kl := mkCert(t, "ca", exp), mkCert(t, "api", exp), mkCert(t, "cli", exp),
		mkCert(t, "fp", exp), mkCert(t, "wh", exp), mkCert(t, "as", exp), mkCert(t, "kl", exp)
	cs := fake.NewSimpleClientset(
		slice("kubernetes", 6443, "10.0.0.1"),
		cmap(map[string]string{"client-ca-file": string(certPEM(cli)), "requestheader-client-ca-file": string(certPEM(fp))}),
		&admissionv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "cfg"},
			Webhooks: []admissionv1.ValidatingWebhook{
				{Name: "with.example", ClientConfig: admissionv1.WebhookClientConfig{CABundle: certPEM(wh)}},
				{Name: "without.example"},
			}},
	)
	d := &fakeDial{cert: func(addr string) ([]*x509.Certificate, error) {
		if addr == "10.0.0.1:6443" {
			return []*x509.Certificate{leaf, ca}, nil
		}
		return []*x509.Certificate{kl}, nil
	}}
	r := &Reader{CS: cs, Dynamic: dynClient(apiService("v1.metrics", certPEM(as)), apiService("v1.local", nil)),
		CAData: certPEM(ca), APIPort: "443", ServerName: "kubernetes", Dial: d.dial, Kubelets: KubeletOn}
	readings, pres, unreachable := r.Read(context.Background(), nodeList(node("n1", "10.0.1.1", 10250)), nil)

	want := []Source{
		{KindClusterCA, "cluster-ca"}, {KindAPIServer, "10.0.0.1:6443"}, {KindClientCA, "client-ca"},
		{KindFrontProxyCA, "front-proxy-ca"}, {KindWebhookCA, "cfg/with.example"},
		{KindAPIServiceCA, "v1.metrics"}, {KindKubelet, "n1"},
	}
	if len(pres) != len(want) {
		t.Fatalf("present = %v", pres)
	}
	for _, s := range want {
		if !pres[s] {
			t.Errorf("missing present %v", s)
		}
		if find(readings, s) == nil {
			t.Errorf("missing reading %v", s)
		}
	}
	if got := find(readings, Source{KindAPIServer, "10.0.0.1:6443"}); len(got.Certs) != 1 || got.Certs[0].Subject.CommonName != "api" {
		t.Errorf("apiserver should hold only the leaf, got %v", got.Certs)
	}
	if unreachable != 0 {
		t.Errorf("unreachable = %d", unreachable)
	}
}

func TestTwoAPIServersTwoEntries(t *testing.T) {
	a, b := mkCert(t, "a", t0.Add(time.Hour)), mkCert(t, "b", t0.Add(time.Hour))
	s := slice("kubernetes", 6443, "10.0.0.1", "10.0.0.2")
	s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.0.0.3"},
		Conditions: discoveryv1.EndpointConditions{Ready: ptr(false)}})
	d := &fakeDial{cert: func(addr string) ([]*x509.Certificate, error) {
		if addr == "10.0.0.1:6443" {
			return []*x509.Certificate{a}, nil
		}
		return []*x509.Certificate{b}, nil
	}}
	r := &Reader{CS: fake.NewSimpleClientset(s), APIPort: "443", Dial: d.dial, Kubelets: KubeletOff}
	readings, pres, _ := r.Read(context.Background(), nil, nil)
	if !pres[Source{KindAPIServer, "10.0.0.1:6443"}] || !pres[Source{KindAPIServer, "10.0.0.2:6443"}] || len(pres) != 3 {
		t.Fatalf("present = %v", pres)
	}
	if len(readings) != 3 || len(d.calls) != 2 {
		t.Fatalf("readings=%d calls=%v", len(readings), d.calls)
	}
}

// Ein Endpunkt, der kurz nicht bereit ist, bleibt present (Fehler-Lesung ohne
// Verbindung), damit er nicht als entfernt zurückgezogen wird.
func TestNotReadyAPIServerStaysPresent(t *testing.T) {
	s := slice("kubernetes", 6443, "10.0.0.1")
	s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.0.0.3"},
		Conditions: discoveryv1.EndpointConditions{Ready: ptr(false)}})
	d := &fakeDial{cert: func(string) ([]*x509.Certificate, error) {
		return []*x509.Certificate{mkCert(t, "a", t0.Add(time.Hour))}, nil
	}}
	r := &Reader{CS: fake.NewSimpleClientset(s), APIPort: "443", Dial: d.dial, Kubelets: KubeletOff}
	readings, pres, _ := r.Read(context.Background(), nil, nil)
	nr := Source{KindAPIServer, "10.0.0.3:6443"}
	if !pres[nr] || find(readings, nr) == nil || find(readings, nr).Err == nil {
		t.Fatalf("not-ready: want present with Err, got %v %v", pres, readings)
	}
	for _, c := range d.calls {
		if c == "10.0.0.3:6443" {
			t.Errorf("not-ready endpoint must not be dialled")
		}
	}
}

// B5: Eine Lesung ohne ein einziges Zertifikat ist ein Fehler, kein Erfolg
// (sonst würde der alte Stand ersetzt und als erneuert/entfernt gemeldet).
func TestZeroCertReadingsAreErrors(t *testing.T) {
	junk := []byte("-----BEGIN CERTIFICATE-----\nbm90IGEgY2VydA==\n-----END CERTIFICATE-----\n")
	cs := fake.NewSimpleClientset(
		slice("kubernetes", 6443, "10.0.0.1", "10.0.0.2"),
		cmap(map[string]string{"client-ca-file": string(junk), "requestheader-client-ca-file": ""}),
		&admissionv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "cfg"},
			Webhooks: []admissionv1.ValidatingWebhook{
				{Name: "junk", ClientConfig: admissionv1.WebhookClientConfig{CABundle: junk}},
				{Name: "none"},
			}},
	)
	d := &fakeDial{cert: func(addr string) ([]*x509.Certificate, error) {
		if addr == "10.0.0.1:6443" {
			return nil, nil // leere Peer-Liste
		}
		return []*x509.Certificate{nil}[:0], nil
	}}
	badB64 := apiService("v1.bad", nil)
	_ = unstructured.SetNestedField(badB64.Object, "%%%not-base64%%%", "spec", "caBundle")
	r := &Reader{CS: cs, Dynamic: dynClient(badB64, apiService("v1.junk", junk), apiService("v1.local", nil)),
		CAData: junk, APIPort: "443", Dial: d.dial, Kubelets: KubeletOn}
	readings, pres, _ := r.Read(context.Background(), nodeList(node("n1", "10.0.1.1", 10250)), nil)
	for _, src := range []Source{
		{KindClusterCA, "cluster-ca"},
		{KindAPIServer, "10.0.0.1:6443"}, {KindAPIServer, "10.0.0.2:6443"},
		{KindClientCA, "client-ca"}, {KindFrontProxyCA, "front-proxy-ca"},
		{KindWebhookCA, "cfg/junk"},
		{KindAPIServiceCA, "v1.bad"}, {KindAPIServiceCA, "v1.junk"},
		{KindKubelet, "n1"},
	} {
		got := find(readings, src)
		if !pres[src] || got == nil || got.Err == nil {
			t.Errorf("%v: want present with Err, got present=%v reading=%v", src, pres[src], got)
		}
	}
	for _, src := range []Source{{KindWebhookCA, "cfg/none"}, {KindAPIServiceCA, "v1.local"}} {
		if pres[src] {
			t.Errorf("%v has no bundle and must not be present", src)
		}
	}
}

func TestAPIServerAddressUnreachableStaysPresent(t *testing.T) {
	d := &fakeDial{cert: func(string) ([]*x509.Certificate, error) { return nil, errors.New("refused") }}
	r := &Reader{CS: fake.NewSimpleClientset(slice("kubernetes", 6443, "10.0.0.1")), Dial: d.dial}
	readings, pres, _ := r.Read(context.Background(), nil, nil)
	s := Source{KindAPIServer, "10.0.0.1:6443"}
	if !pres[s] || find(readings, s) == nil || find(readings, s).Err == nil {
		t.Fatalf("want present with Err, got %v %v", pres, readings)
	}
}

func TestConfigMapForbiddenOthersRun(t *testing.T) {
	ca := mkCert(t, "ca", t0.Add(time.Hour))
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "x", errors.New("no"))
	})
	known := map[string][]Source{
		KindClientCA:     {{KindClientCA, "client-ca"}},
		KindFrontProxyCA: {{KindFrontProxyCA, "front-proxy-ca"}},
	}
	r := &Reader{CS: cs, CAData: certPEM(ca), Kubelets: KubeletOff, Known: func(k string) []Source { return known[k] }}
	readings, pres, _ := r.Read(context.Background(), nil, nil)
	for _, ss := range known {
		s := ss[0]
		if !pres[s] {
			t.Errorf("%v should stay present", s)
		}
		if find(readings, s) != nil {
			t.Errorf("%v should have no reading", s)
		}
	}
	if find(readings, Source{KindClusterCA, "cluster-ca"}) == nil {
		t.Error("cluster-ca should still be read")
	}
}

func TestConfigMapMissingKeyNotPresent(t *testing.T) {
	cli := mkCert(t, "cli", t0.Add(time.Hour))
	cs := fake.NewSimpleClientset(cmap(map[string]string{"client-ca-file": string(certPEM(cli))}))
	r := &Reader{CS: cs, Kubelets: KubeletOff, Known: func(string) []Source { return []Source{{KindFrontProxyCA, "front-proxy-ca"}} }}
	_, pres, _ := r.Read(context.Background(), nil, nil)
	if pres[Source{KindFrontProxyCA, "front-proxy-ca"}] {
		t.Error("front-proxy-ca must not be present when key is missing")
	}
	if !pres[Source{KindClientCA, "client-ca"}] {
		t.Error("client-ca should be present")
	}
}

func TestListFailureKeepsKnown(t *testing.T) {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("boom")
	})
	known := map[string][]Source{
		KindAPIServer: {{KindAPIServer, "10.0.0.1:6443"}},
		KindWebhookCA: {{KindWebhookCA, "c/w"}},
	}
	r := &Reader{CS: cs, Kubelets: KubeletOff, Known: func(k string) []Source { return known[k] }}
	readings, pres, _ := r.Read(context.Background(), nil, nil)
	for _, ss := range known {
		s := ss[0]
		if !pres[s] || find(readings, s) != nil {
			t.Errorf("%v: want present without reading", s)
		}
	}
}

func TestCABundleTwoCerts(t *testing.T) {
	a, b := mkCert(t, "a", t0.Add(time.Hour)), mkCert(t, "b", t0.Add(2*time.Hour))
	bundle := append(certPEM(a), certPEM(b)...)
	cs := fake.NewSimpleClientset(&admissionv1.MutatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "m"},
		Webhooks: []admissionv1.MutatingWebhook{{Name: "w", ClientConfig: admissionv1.WebhookClientConfig{CABundle: bundle}}}})
	r := &Reader{CS: cs, Kubelets: KubeletOff}
	readings, _, _ := r.Read(context.Background(), nil, nil)
	got := find(readings, Source{KindWebhookCA, "m/w"})
	if got == nil || len(got.Certs) != 2 {
		t.Fatalf("want 2 certs, got %v", got)
	}
}

func TestKubeletTimeoutCountsUnreachable(t *testing.T) {
	ok := mkCert(t, "kl", t0.Add(time.Hour))
	d := &fakeDial{cert: func(addr string) ([]*x509.Certificate, error) {
		if addr == "10.0.1.2:10250" {
			return nil, context.DeadlineExceeded
		}
		return []*x509.Certificate{ok}, nil
	}}
	r := &Reader{CS: fake.NewSimpleClientset(), Dial: d.dial, Kubelets: KubeletOn}
	nodes := nodeList(node("n1", "10.0.1.1", 10250), node("n2", "10.0.1.2", 10250), node("noip", "", 10250), node("noport", "10.0.1.9", 0))
	readings, pres, unreachable := r.Read(context.Background(), nodes, nil)
	if unreachable != 3 {
		t.Errorf("unreachable = %d, want 3", unreachable)
	}
	for _, n := range []string{"n1", "n2", "noip", "noport"} {
		if !pres[Source{KindKubelet, n}] {
			t.Errorf("%s should be present", n)
		}
	}
	for _, n := range []string{"n2", "noip", "noport"} {
		if got := find(readings, Source{KindKubelet, n}); got == nil || got.Err == nil {
			t.Errorf("%s should carry Err", n)
		}
	}
	if len(d.calls) != 2 {
		t.Errorf("dial calls = %v", d.calls)
	}
}

func TestKubeletNoEgressNoDial(t *testing.T) {
	for _, mode := range []KubeletMode{KubeletNoEgress, KubeletOff} {
		d := &fakeDial{cert: func(string) ([]*x509.Certificate, error) {
			t.Error("dialer must not be called")
			return nil, nil
		}}
		r := &Reader{CS: fake.NewSimpleClientset(), Dial: d.dial, Kubelets: mode}
		_, pres, _ := r.Read(context.Background(), nodeList(node("n1", "10.0.1.1", 10250)), nil)
		if pres[Source{KindKubelet, "n1"}] {
			t.Errorf("mode %s: kubelet must not be present", mode)
		}
	}
}

func TestKubeletConcurrencyMax10(t *testing.T) {
	var cur, peak int32
	ok := mkCert(t, "kl", t0.Add(time.Hour))
	d := &fakeDial{cert: func(string) ([]*x509.Certificate, error) {
		n := atomic.AddInt32(&cur, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		return []*x509.Certificate{ok}, nil
	}}
	var ns []*corev1.Node
	for i := 0; i < 30; i++ {
		ns = append(ns, node(fmt.Sprintf("n%d", i), fmt.Sprintf("10.0.2.%d", i), 10250))
	}
	r := &Reader{CS: fake.NewSimpleClientset(), Dial: d.dial, Kubelets: KubeletOn}
	r.Read(context.Background(), nodeList(ns...), nil)
	if peak > 10 || peak < 2 {
		t.Errorf("peak = %d, want 2..10", peak)
	}
}

func TestOnlyNewNodes(t *testing.T) {
	ok := mkCert(t, "kl", t0.Add(time.Hour))
	d := &fakeDial{cert: func(string) ([]*x509.Certificate, error) { return []*x509.Certificate{ok}, nil }}
	r := &Reader{CS: fake.NewSimpleClientset(), Dial: d.dial, Kubelets: KubeletOn}
	nodes := nodeList(node("old", "10.0.1.1", 10250), node("new", "10.0.1.2", 10250))
	readings, pres, _ := r.Read(context.Background(), nodes, map[string]bool{"new": true})
	if len(d.calls) != 1 || d.calls[0] != "10.0.1.2:10250" {
		t.Errorf("calls = %v", d.calls)
	}
	if !pres[Source{KindKubelet, "old"}] || !pres[Source{KindKubelet, "new"}] {
		t.Errorf("both kubelets must be present: %v", pres)
	}
	if find(readings, Source{KindKubelet, "old"}) != nil {
		t.Error("old must have no reading")
	}
}

func TestTLSDialNoHTTPRequest(t *testing.T) {
	var reqs int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { atomic.AddInt32(&reqs, 1) }))
	defer srv.Close()
	certs, err := TLSDial(2*time.Second)(context.Background(), srv.Listener.Addr().String(), "example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := atomic.LoadInt32(&reqs); n != 0 {
		t.Fatalf("server saw %d requests", n)
	}
	if len(certs) == 0 || !certs[0].Equal(srv.Certificate()) {
		t.Fatal("did not return the server certificate")
	}
}

// Abgelaufene Zertifikate sind der Grund für das Lesen: Sie müssen trotz
// fehlgeschlagener Prüfung zurückkommen (ohne InsecureSkipVerify).
func TestTLSDialReturnsExpiredCertificate(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		NotBefore:    time.Now().Add(-48 * time.Hour),
		NotAfter:     time.Now().Add(-24 * time.Hour),
		DNSNames:     []string{"expired.invalid"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	got, err := TLSDial(2*time.Second)(context.Background(), srv.Listener.Addr().String(), "expired.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].NotAfter.Before(time.Now()) {
		t.Fatalf("expired certificate not returned: %v", got)
	}
}

// Kubelets werden über die IP ohne Servernamen gelesen (wie in KindKubelet).
func TestTLSDialByIPWithoutServerName(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	got, err := TLSDial(2*time.Second)(context.Background(), srv.Listener.Addr().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || !got[0].Equal(srv.Certificate()) {
		t.Fatal("did not return the server certificate")
	}
}

// testCert signiert ein Zertifikat (parent nil: selbst signiert) und gibt es samt Schlüssel zurück.
func testCert(t *testing.T, serial int64, name string, ca bool, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		DNSNames:              []string{name},
		IsCA:                  ca,
		BasicConstraintsValid: true,
	}
	if parent == nil {
		parent, parentKey = tmpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c, key
}

// Eine Kette (Leaf, Zwischen-CA, Root) kommt vollständig und in der Reihenfolge
// des Servers zurück; auch wenn der Server ein Client-Zertifikat verlangt
// (TLS 1.2 und 1.3), denn der Agent bricht nach dem Server-Zertifikat ab.
func TestTLSDialReturnsChainInServerOrder(t *testing.T) {
	root, rootKey := testCert(t, 1, "root.invalid", true, nil, nil)
	mid, midKey := testCert(t, 2, "mid.invalid", true, root, rootKey)
	leafCert, leafKey := testCert(t, 3, "leaf.invalid", false, mid, midKey)
	chain := tls.Certificate{Certificate: [][]byte{leafCert.Raw, mid.Raw, root.Raw}, PrivateKey: leafKey}
	for _, tc := range []struct {
		name    string
		version uint16
		auth    tls.ClientAuthType
	}{
		{"tls12", tls.VersionTLS12, tls.NoClientCert},
		{"tls13", tls.VersionTLS13, tls.NoClientCert},
		{"tls12-client-cert", tls.VersionTLS12, tls.RequireAndVerifyClientCert},
		{"tls13-client-cert", tls.VersionTLS13, tls.RequireAndVerifyClientCert},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{chain}, MinVersion: tc.version, MaxVersion: tc.version, ClientAuth: tc.auth}
			srv.StartTLS()
			defer srv.Close()
			got, err := TLSDial(2*time.Second)(context.Background(), srv.Listener.Addr().String(), "leaf.invalid")
			if err != nil {
				t.Fatal(err)
			}
			want := []*x509.Certificate{leafCert, mid, root}
			if len(got) != len(want) {
				t.Fatalf("got %d certificates, want %d", len(got), len(want))
			}
			for i := range want {
				if !got[i].Equal(want[i]) {
					t.Errorf("certificate %d differs", i)
				}
			}
		})
	}
}

func TestTLSDialTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() // nimmt an, spricht aber kein TLS
	start := time.Now()
	if _, err := TLSDial(200*time.Millisecond)(context.Background(), l.Addr().String(), ""); err == nil {
		t.Fatal("expected error")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("timeout not honoured")
	}
}
