package certs

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// KubeletMode steuert, ob und wie Kubelets gelesen werden.
type KubeletMode string

const (
	KubeletOn       KubeletMode = "on"
	KubeletNoEgress KubeletMode = "no-egress"
	KubeletOff      KubeletMode = "off"
)

const (
	maxKubeletDials = 10
	authConfigMap   = "extension-apiserver-authentication"
)

var apiServiceGVR = schema.GroupVersionResource{Group: "apiregistration.k8s.io", Version: "v1", Resource: "apiservices"}

// Reader liest die Kern-Zertifikate. Er liest nur (get/list) und schreibt
// nichts; es werden keine Secrets gelesen.
type Reader struct {
	CS         kubernetes.Interface
	Dynamic    dynamic.Interface // für APIServices; nil: apiservice-ca wird übersprungen
	CAData     []byte
	ServerName string
	APIPort    string
	Dial       func(ctx context.Context, addr string, serverName string) ([]*x509.Certificate, error)
	Kubelets   KubeletMode
	Log        *slog.Logger
	// Known liefert die bisher gehaltenen Fundorte einer Art (nil: keine).
	// Schlägt das Lesen einer ganzen Art fehl, bleiben diese present.
	Known func(kind string) []Source

	mu     sync.Mutex
	failed map[string]bool
}

type result struct {
	readings []Reading
	present  map[Source]bool
}

func newResult() *result { return &result{present: map[Source]bool{}} }

var errNotReady = errors.New("Endpunkt nicht bereit")

var errNoCerts = errors.New("kein lesbares Zertifikat")

// add nimmt eine Lesung auf. Eine Lesung ohne ein einziges Zertifikat (leer,
// nicht lesbar) ist ein Fehler: Sie darf den bisherigen Stand nicht ersetzen.
func (res *result) add(s Source, certs []*x509.Certificate) {
	if len(certs) == 0 {
		res.addErr(s, errNoCerts)
		return
	}
	res.present[s] = true
	res.readings = append(res.readings, Reading{Source: s, Certs: certs})
}

func (res *result) addErr(s Source, err error) {
	res.present[s] = true
	res.readings = append(res.readings, Reading{Source: s, Err: err})
}

func (r *Reader) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// kindFailed hält die bekannten Fundorte der Art als present (ohne Lesung)
// und meldet eine Warnung je Art und Zustandswechsel.
func (r *Reader) kindFailed(res *result, kind string, err error) {
	if r.Known != nil {
		for _, s := range r.Known(kind) {
			res.present[s] = true
		}
	}
	r.mu.Lock()
	if r.failed == nil {
		r.failed = map[string]bool{}
	}
	already := r.failed[kind]
	r.failed[kind] = true
	r.mu.Unlock()
	if !already {
		r.log().Warn("Zertifikat-Quelle nicht lesbar", "kind", kind, "error", err)
	}
}

func (r *Reader) kindOK(kind string) {
	r.mu.Lock()
	was := r.failed[kind]
	delete(r.failed, kind)
	r.mu.Unlock()
	if was {
		r.log().Info("Zertifikat-Quelle wieder lesbar", "kind", kind)
	}
}

// Read liest alle Quellen. onlyNodes != nil: nur Kubelets dieser Nodes
// anwählen (neue Nodes); alle Kubelets bleiben trotzdem present.
func (r *Reader) Read(ctx context.Context, nodes []corev1.Node, onlyNodes map[string]bool) (readings []Reading, present map[Source]bool, kubeletsUnreachable int) {
	res := newResult()

	if len(r.CAData) > 0 {
		res.add(Source{KindClusterCA, "cluster-ca"}, ParsePEM(r.CAData))
	}
	r.readAPIServers(ctx, res)
	r.readAuthConfigMap(ctx, res)
	r.readWebhooks(ctx, res)
	r.readAPIServices(ctx, res)
	kubeletsUnreachable = r.readKubelets(ctx, res, nodes, onlyNodes)
	return res.readings, res.present, kubeletsUnreachable
}

func (r *Reader) readAPIServers(ctx context.Context, res *result) {
	list, err := r.CS.DiscoveryV1().EndpointSlices("default").List(ctx, metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
	if err != nil {
		r.kindFailed(res, KindAPIServer, err)
		return
	}
	r.kindOK(KindAPIServer)
	seen := map[string]bool{}
	var waiting []string
	for _, sl := range list.Items {
		port := r.APIPort
		for _, p := range sl.Ports {
			if p.Name != nil && *p.Name == "https" && p.Port != nil {
				port = strconv.Itoa(int(*p.Port))
			}
		}
		for _, ep := range sl.Endpoints {
			notReady := ep.Conditions.Ready != nil && !*ep.Conditions.Ready
			for _, ip := range ep.Addresses {
				addr := net.JoinHostPort(ip, port)
				if notReady {
					// Nicht bereit heißt nicht entfernt: Der Fundort bleibt
					// present (Fehler-Lesung, keine Verbindung), falls ihn
					// kein bereiter Endpunkt zeigt.
					waiting = append(waiting, addr)
					continue
				}
				if seen[addr] {
					continue
				}
				seen[addr] = true
				src := Source{KindAPIServer, addr}
				chain, err := r.dial(ctx, addr, r.ServerName)
				if err != nil {
					res.addErr(src, err)
					continue
				}
				res.add(src, leaf(chain))
			}
		}
	}
	for _, addr := range waiting {
		if !seen[addr] {
			seen[addr] = true
			res.addErr(Source{KindAPIServer, addr}, errNotReady)
		}
	}
}

func (r *Reader) dial(ctx context.Context, addr, serverName string) ([]*x509.Certificate, error) {
	if r.Dial == nil {
		return nil, fmt.Errorf("kein Dialer")
	}
	return r.Dial(ctx, addr, serverName)
}

func leaf(chain []*x509.Certificate) []*x509.Certificate {
	if len(chain) == 0 {
		return nil
	}
	return chain[:1]
}

func (r *Reader) readAuthConfigMap(ctx context.Context, res *result) {
	cm, err := r.CS.CoreV1().ConfigMaps("kube-system").Get(ctx, authConfigMap, metav1.GetOptions{})
	if err != nil {
		r.kindFailed(res, KindClientCA, err)
		r.kindFailed(res, KindFrontProxyCA, err)
		return
	}
	r.kindOK(KindClientCA)
	r.kindOK(KindFrontProxyCA)
	for _, k := range []struct{ kind, key string }{
		{KindClientCA, "client-ca-file"},
		{KindFrontProxyCA, "requestheader-client-ca-file"},
	} {
		if data, ok := cm.Data[k.key]; ok {
			res.add(Source{k.kind, k.kind}, ParsePEM([]byte(data)))
		}
	}
}

func (r *Reader) readWebhooks(ctx context.Context, res *result) {
	failed := false
	val, err := r.CS.AdmissionregistrationV1().ValidatingWebhookConfigurations().List(ctx, metav1.ListOptions{})
	if err != nil {
		failed = true
		r.kindFailed(res, KindWebhookCA, fmt.Errorf("validating: %w", err))
	} else {
		for _, c := range val.Items {
			for _, w := range c.Webhooks {
				r.addBundle(res, KindWebhookCA, c.Name+"/"+w.Name, w.ClientConfig.CABundle)
			}
		}
	}
	mut, err := r.CS.AdmissionregistrationV1().MutatingWebhookConfigurations().List(ctx, metav1.ListOptions{})
	if err != nil {
		failed = true
		r.kindFailed(res, KindWebhookCA, fmt.Errorf("mutating: %w", err))
	} else {
		for _, c := range mut.Items {
			for _, w := range c.Webhooks {
				r.addBundle(res, KindWebhookCA, c.Name+"/"+w.Name, w.ClientConfig.CABundle)
			}
		}
	}
	if !failed {
		r.kindOK(KindWebhookCA)
	}
}

func (r *Reader) addBundle(res *result, kind, name string, bundle []byte) {
	if len(bundle) == 0 {
		return
	}
	res.add(Source{kind, name}, ParsePEM(bundle))
}

func (r *Reader) readAPIServices(ctx context.Context, res *result) {
	if r.Dynamic == nil {
		return
	}
	list, err := r.Dynamic.Resource(apiServiceGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		r.kindFailed(res, KindAPIServiceCA, err)
		return
	}
	r.kindOK(KindAPIServiceCA)
	for _, u := range list.Items {
		enc, _, _ := unstructured.NestedString(u.Object, "spec", "caBundle")
		if enc == "" {
			continue
		}
		bundle, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			res.addErr(Source{KindAPIServiceCA, u.GetName()}, errors.New("caBundle nicht base64"))
			continue
		}
		r.addBundle(res, KindAPIServiceCA, u.GetName(), bundle)
	}
}

func internalIP(n corev1.Node) string {
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return a.Address
		}
	}
	return ""
}

func (r *Reader) readKubelets(ctx context.Context, res *result, nodes []corev1.Node, only map[string]bool) int {
	if r.Kubelets != KubeletOn {
		return 0
	}
	for _, n := range nodes {
		res.present[Source{KindKubelet, n.Name}] = true
	}

	out := make([]Reading, len(nodes))
	todo := make([]bool, len(nodes))
	sem := make(chan struct{}, maxKubeletDials)
	var wg sync.WaitGroup
	for i, n := range nodes {
		if only != nil && !only[n.Name] {
			continue
		}
		todo[i] = true
		src := Source{KindKubelet, n.Name}
		ip, port := internalIP(n), n.Status.DaemonEndpoints.KubeletEndpoint.Port
		if ip == "" || port == 0 {
			out[i] = Reading{Source: src, Err: fmt.Errorf("keine InternalIP oder kein Kubelet-Port")}
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			chain, err := r.dial(ctx, net.JoinHostPort(ip, strconv.Itoa(int(port))), "")
			if err != nil {
				out[i] = Reading{Source: src, Err: err}
				return
			}
			if len(chain) == 0 {
				out[i] = Reading{Source: src, Err: errNoCerts}
				return
			}
			out[i] = Reading{Source: src, Certs: leaf(chain)}
		}()
	}
	wg.Wait()

	unreachable := 0
	for i := range out {
		if !todo[i] {
			continue
		}
		if out[i].Err != nil {
			unreachable++
		}
		res.readings = append(res.readings, out[i])
	}
	return unreachable
}

// TLSDial liest die Zertifikate der Gegenseite und schließt wieder. Es wird
// nichts gesendet (kein HTTP, kein Client-Zertifikat).
//
// Die Prüfung der Kette bleibt eingeschaltet, aber gegen eine leere Liste
// vertrauenswürdiger CAs: Sie schlägt also immer fehl, und Go liefert die
// ungeprüften Zertifikate im Fehler mit ([tls.CertificateVerificationError]).
// So bleiben abgelaufene und intern signierte Zertifikate lesbar, ohne die
// Prüfung abzuschalten. Der Handshake bricht dabei ab, bevor der Agent etwas
// anderes als die TLS-Begrüßung gesendet hat.
func TLSDial(timeout time.Duration) func(ctx context.Context, addr, serverName string) ([]*x509.Certificate, error) {
	return func(ctx context.Context, addr, serverName string) ([]*x509.Certificate, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		d := &tls.Dialer{
			NetDialer: &net.Dialer{Timeout: timeout},
			Config: &tls.Config{
				ServerName: serverName,
				MinVersion: tls.VersionTLS12,
				RootCAs:    x509.NewCertPool(), // leer: keine Kette gilt als vertrauenswürdig
			},
		}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			// Mit leerer CA-Liste kann die Prüfung nicht gelingen; sicherheitshalber trotzdem schließen.
			conn.Close()
			return nil, fmt.Errorf("unerwartet geprüfte TLS-Verbindung")
		}
		var verr *tls.CertificateVerificationError
		if !errors.As(err, &verr) || len(verr.UnverifiedCertificates) == 0 {
			return nil, err
		}
		return append([]*x509.Certificate(nil), verr.UnverifiedCertificates...), nil
	}
}
