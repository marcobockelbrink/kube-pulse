package cvefeed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

func feedServer(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "bad method", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOfficialFeedParsesTestdata(t *testing.T) {
	srv := feedServer(t, readTestdata(t, "k8s-official-feed.json"))
	got, err := NewOfficialFeed(srv.Client(), srv.URL+"/index.json").Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]cve.Entry{}
	for _, e := range got {
		byID[e.ID] = e
	}
	cases := []cve.Entry{
		{ID: "CVE-2026-124275", Component: cve.ComponentAPIServer, Severity: cve.High,
			Ranges: []cve.Range{
				{Introduced: "1.37.0", LastAffected: "1.37.3"},
				{Introduced: "1.36.0", LastAffected: "1.36.7"},
				{Introduced: "0", LastAffected: "1.35.11"},
			},
			URL: "https://github.com/kubernetes/kubernetes/issues/144789", Published: time.Date(2026, 12, 8, 16, 28, 26, 0, time.UTC)},
		{ID: "CVE-2026-76654", Component: cve.ComponentKubelet, Severity: cve.Medium,
			Ranges: []cve.Range{
				{Introduced: "0", LastAffected: "1.34.11"},
				{Introduced: "1.35.0", LastAffected: "1.35.8"},
				{Introduced: "1.36.0", LastAffected: "1.36.4"},
				{Introduced: "1.37.0", LastAffected: "1.37.0"},
			},
			URL: "https://github.com/kubernetes/kubernetes/issues/142098", Published: time.Date(2026, 9, 14, 16, 42, 26, 0, time.UTC)},
		{ID: "CVE-2025-4563", Component: cve.ComponentAPIServer, Severity: cve.Low,
			Ranges: []cve.Range{
				{Introduced: "1.32.0", LastAffected: "1.32.5"},
				{Introduced: "1.33.0", LastAffected: "1.33.1"},
			},
			URL: "https://github.com/kubernetes/kubernetes/issues/132151", Published: time.Date(2025, 6, 6, 15, 48, 26, 0, time.UTC)},
		{ID: "CVE-2025-0426", Component: cve.ComponentKubelet, Severity: cve.Medium,
			Ranges: []cve.Range{
				{Introduced: "1.32.0", LastAffected: "1.32.1"},
				{Introduced: "1.31.0", LastAffected: "1.31.5"},
				{Introduced: "1.30.0", LastAffected: "1.30.9"},
			},
			URL: "https://github.com/kubernetes/kubernetes/issues/130016", Published: time.Date(2025, 2, 6, 20, 3, 44, 0, time.UTC)},
		{ID: "CVE-2024-9042", Component: cve.ComponentKubelet, Severity: cve.Medium,
			Ranges: []cve.Range{
				{Introduced: "1.32.0", LastAffected: "1.32.0"},
				{Introduced: "1.31.0", LastAffected: "1.31.4"},
				{Introduced: "1.30.0", LastAffected: "1.30.8"},
				{Introduced: "0", LastAffected: "1.29.12"},
			},
			URL: "https://github.com/kubernetes/kubernetes/issues/129654", Published: time.Date(2025, 1, 15, 22, 28, 29, 0, time.UTC)},
	}
	for _, want := range cases {
		if g, ok := byID[want.ID]; !ok || !reflect.DeepEqual(g, want) {
			t.Errorf("%s =\n %+v (found %v)\nwant\n %+v", want.ID, g, ok, want)
		}
	}
}

func TestParseFeedItem(t *testing.T) {
	cases := []struct {
		name string
		item feedItem
		want *cve.Entry // nil = dropped
	}{
		{"fixed versions only", feedItem{ID: "CVE-2030-0001", Summary: "x", ContentText: "#### Fixed Versions\n- kube-proxy v1.30.3\n- kube-proxy 1.29.9\n"},
			&cve.Entry{ID: "CVE-2030-0001", Component: cve.ComponentKubeProxy, Severity: cve.Medium,
				Ranges: []cve.Range{{Introduced: "1.30.0", Fixed: "1.30.3"}, {Introduced: "0", Fixed: "1.29.9"}}}},
		{"two components", feedItem{ID: "CVE-2030-0002", ContentText: "### Affected Versions\nkube-apiserver: v1.30.0-v1.30.2\nkubelet: v1.30.0 - v1.30.2\n"},
			&cve.Entry{ID: "CVE-2030-0002", Component: cve.ComponentKubernetes, Severity: cve.Medium,
				Ranges: []cve.Range{{Introduced: "1.30.0", LastAffected: "1.30.2"}}}},
		{"unparseable versions", feedItem{ID: "CVE-2030-0003", Summary: "kubelet thing", ContentText: "#### Affected Versions\nAll versions\n"},
			&cve.Entry{ID: "CVE-2030-0003", Component: cve.ComponentKubelet, Severity: cve.Medium, Ranges: []cve.Range{}}},
		{"not core", feedItem{ID: "CVE-2030-0004", Summary: "ingress-nginx", ContentText: "#### Affected Versions\n- kube-controller-manager <= v1.33.1\n"}, nil},
		{"no cve id", feedItem{ID: "GHSA-x", Summary: "kubelet"}, nil},
	}
	for _, c := range cases {
		got, ok := parseFeedItem(c.item)
		if c.want == nil {
			if ok {
				t.Errorf("%s: got %+v; want dropped", c.name, got)
			}
			continue
		}
		if !ok || !reflect.DeepEqual(got, *c.want) {
			t.Errorf("%s: got %+v (%v); want %+v", c.name, got, ok, *c.want)
		}
	}
}
