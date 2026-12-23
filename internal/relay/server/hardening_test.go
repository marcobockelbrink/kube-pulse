package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/pushapi"
	"github.com/kubemobadmin/kube-pulse/internal/relay/releasefeed"
)

// Jede Antwort trägt die Sicherheits-Header, auch Fehler und /healthz.
func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	srv, closeFn, err := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir(), Senders: deliver.Router{"ios": &deliver.Fake{}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	want := map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"Cache-Control":             "no-store",
		"Strict-Transport-Security": "max-age=31536000",
		"Content-Security-Policy":   "default-src 'none'; frame-ancestors 'none'",
		"Referrer-Policy":           "no-referrer",
	}
	for _, r := range []*http.Request{
		httptest.NewRequest("GET", "/healthz", nil),
		httptest.NewRequest("GET", "/nope", nil),
		httptest.NewRequest("GET", "/v1/feedback", nil),
		feedbackRequest(t),
		httptest.NewRequest("POST", "/v1/clusters/"+testCID+"/status", strings.NewReader("{}")),
	} {
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, r)
		for h, v := range want {
			if got := w.Header().Get(h); got != v {
				t.Errorf("%s %s: %s=%q want %q", r.Method, r.URL.Path, h, got, v)
			}
		}
	}
}

// Die OpenAPI-Beschreibung nennt genau die Routen, die der Server bedient.
func TestOpenAPIMatchesRoutes(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/relay-openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(spec.OpenAPI, "3.1") {
		t.Fatalf("openapi %q, want 3.1.x", spec.OpenAPI)
	}
	var got []string
	for p, ops := range spec.Paths {
		for m := range ops {
			if m == "parameters" {
				continue
			}
			got = append(got, strings.ToUpper(m)+" "+p)
		}
	}
	sort.Strings(got)
	// Server-eigene Routen plus alles, was pushapi einhängt.
	want := append([]string{"GET /healthz", "POST /v1/feedback", "GET " + cvefeed.Route, "GET " + releasefeed.Route}, pushapi.Routes...)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("spec routes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
