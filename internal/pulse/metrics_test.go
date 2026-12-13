package pulse

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const nodeMetricsJSON = `{"kind":"NodeMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[
 {"metadata":{"name":"n1"},"usage":{"cpu":"1234567890n","memory":"2097152Ki"}},
 {"metadata":{"name":"n2"},"usage":{"cpu":"250m","memory":"1Gi"}},
 {"metadata":{"name":"broken"},"usage":{"cpu":"lots","memory":"1Gi"}},
 {"metadata":{"name":""},"usage":{"cpu":"1","memory":"1Gi"}}]}`

func TestParseNodeMetrics(t *testing.T) {
	got, err := parseNodeMetrics([]byte(nodeMetricsJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]NodeUsage{"n1": {CPUMilli: 1235, Memory: 2 << 30}, "n2": {CPUMilli: 250, Memory: 1 << 30}}
	if len(got) != len(want) || got["n1"] != want["n1"] || got["n2"] != want["n2"] {
		t.Errorf("got %+v, want %+v (entries with a broken quantity or without a name are skipped)", got, want)
	}
	if _, err := parseNodeMetrics([]byte("<html>")); err == nil {
		t.Error("want an error for a non-JSON body")
	}
}

func TestMetricsAPIUsageReadsTheNodeMetrics(t *testing.T) {
	var path string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(nodeMetricsJSON))
	}))
	defer srv.Close()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	read := MetricsAPIUsage(cs)
	got, err := read(context.Background())
	if err != nil || got["n2"].CPUMilli != 250 {
		t.Errorf("got %+v, err %v", got, err)
	}
	if path != "/apis/metrics.k8s.io/v1beta1/nodes" {
		t.Errorf("path %q", path)
	}
	// No metrics server in the cluster: an error, not an empty result.
	status = http.StatusNotFound
	if _, err := read(context.Background()); err == nil {
		t.Error("want an error for 404")
	}
}

func TestMetricsAPIUsageRejectsHugeResponses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"pad":"` + strings.Repeat("x", maxMetricsBody) + `"}`))
	}))
	defer srv.Close()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MetricsAPIUsage(cs)(context.Background()); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("want the size error for a response above the limit, got %v", err)
	}
}
