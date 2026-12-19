package cvefeed

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

// Core CVEs without a classic keyword survive with OSV ranges (testdata).
func TestOSVKeepsCoreCVEsWithoutClassicKeyword(t *testing.T) {
	srv := osvServer(t, readTestdata(t, "osv-kubernetes.json"))
	got, err := NewOSV(srv.Client(), srv.URL).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]cve.Entry{
		"CVE-2025-1767": {Component: cve.ComponentKubelet, Ranges: []cve.Range{{Introduced: "0", LastAffected: "1.32.3"}}},
		"CVE-2025-5187": {Component: cve.ComponentAPIServer, Ranges: []cve.Range{
			{Introduced: "0", Fixed: "1.31.12"}, {Introduced: "1.32.0-alpha.0", Fixed: "1.32.8"}, {Introduced: "1.33.0-alpha.0", Fixed: "1.33.4"}}},
		"CVE-2025-4563": {Component: cve.ComponentAPIServer, Ranges: []cve.Range{{Introduced: "1.32.0", Fixed: "1.32.6"}, {Introduced: "1.33.0", Fixed: "1.33.2"}}},
		"CVE-2023-3676": {Component: cve.ComponentKubelet},
	}
	for id, w := range want {
		e, ok := entryByID(got, id)
		if !ok || e.Component != w.Component || (w.Ranges != nil && !reflect.DeepEqual(e.Ranges, w.Ranges)) {
			t.Errorf("%s = %+v (found %v); want component %s ranges %+v", id, e, ok, w.Component, w.Ranges)
		}
	}
}

func TestImportPathComponent(t *testing.T) {
	cases := []struct {
		paths []string
		comp  string
		known bool
	}{
		{[]string{"k8s.io/kubernetes/pkg/kubelet/server"}, cve.ComponentKubelet, true},
		{[]string{"k8s.io/kubernetes/pkg/volume/git_repo"}, cve.ComponentKubelet, true},
		{[]string{"k8s.io/kubernetes/pkg/proxy/iptables"}, cve.ComponentKubeProxy, true},
		{[]string{"k8s.io/kubernetes/plugin/pkg/admission/noderestriction"}, cve.ComponentAPIServer, true},
		{[]string{"k8s.io/apiserver/pkg/server"}, cve.ComponentAPIServer, true},
		{[]string{"k8s.io/kubernetes/pkg/registry/core/node", "k8s.io/kubernetes/pkg/kubelet/server"}, cve.ComponentKubernetes, true},
		{[]string{"k8s.io/kubernetes/pkg/controller/garbagecollector"}, "", true}, // not core
		{[]string{"k8s.io/kubernetes/pkg/util/foo"}, "", false},
		{nil, "", false},
	}
	for _, c := range cases {
		comp, known := importComponent(c.paths)
		if comp != c.comp || known != c.known {
			t.Errorf("%v: got %q,%v; want %q,%v", c.paths, comp, known, c.comp, c.known)
		}
	}
}

func TestOSVImportPathBeatsKeyword(t *testing.T) {
	v := osvVuln{ID: "GO-1", Aliases: []string{"CVE-2030-0011"}, Summary: "admission bypass",
		Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/kubernetes"},
			EcosystemSpecific: osvEcosystemSpecific{Imports: []osvImport{{Path: "k8s.io/kubernetes/pkg/kubelet/server"}}}}}}
	c := convertOSV([]osvVuln{v})
	if len(c) != 1 || c[0].e.Component != cve.ComponentKubelet {
		t.Fatalf("got %+v; want kubelet from import path", c)
	}
	v.Affected[0].EcosystemSpecific.Imports[0].Path = "k8s.io/kubernetes/pkg/controller/garbagecollector"
	if c := convertOSV([]osvVuln{v}); len(c) != 1 || c[0].e.Component != "" {
		t.Fatalf("controller import: got %+v; want not core", c)
	}
}

func TestMergeTakesFeedComponentAndFillsRanges(t *testing.T) {
	osvBody := []byte(`{"vulns":[
	  {"id":"GHSA-a","aliases":["CVE-2030-0021"],"summary":"kubelet thing","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}],
	   "affected":[{"package":{"name":"k8s.io/kubernetes"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.30.5"}]}]}]},
	  {"id":"GHSA-b","aliases":["CVE-2030-0022"],"summary":"something odd",
	   "affected":[{"package":{"name":"k8s.io/kubernetes"}}]},
	  {"id":"GHSA-c","aliases":["CVE-2030-0023"],"summary":"nothing to see",
	   "affected":[{"package":{"name":"k8s.io/kubernetes"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]}
	]}`)
	feedBody := []byte(`{"items":[
	  {"id":"CVE-2030-0021","summary":"x","content_text":"#### Affected Versions\n- kube-apiserver <= v1.30.4\n"},
	  {"id":"CVE-2030-0022","summary":"x","content_text":"#### Affected Versions\n- kube-proxy v1.31.0 - v1.31.2\n"}
	]}`)
	o, f := osvServer(t, osvBody), feedServer(t, feedBody)
	var logs bytes.Buffer
	got, err := Merge(NewOSV(o.Client(), o.URL), NewOfficialFeed(f.Client(), f.URL),
		slog.New(slog.NewTextHandler(&logs, nil))).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []cve.Entry{
		// Feed component (version lines) wins, OSV ranges and severity stay.
		{ID: "CVE-2030-0021", Component: cve.ComponentAPIServer, Severity: cve.Critical,
			Ranges: []cve.Range{{Introduced: "0", Fixed: "1.30.5"}}, URL: "https://www.cve.org/CVERecord?id=CVE-2030-0021"},
		// OSV without component and ranges: both from the feed.
		{ID: "CVE-2030-0022", Component: cve.ComponentKubeProxy, Severity: cve.Medium,
			Ranges: []cve.Range{{Introduced: "1.31.0", LastAffected: "1.31.2"}}, URL: "https://www.cve.org/CVERecord?id=CVE-2030-0022"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merge =\n %+v\nwant\n %+v", got, want)
	}
	if !strings.Contains(logs.String(), "CVE-2030-0023") {
		t.Fatalf("dropped CVE not logged: %s", logs.String())
	}
}

func TestOSVBudgetSpansPages(t *testing.T) {
	page := 0
	pad := strings.Repeat(" ", 6<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		page++
		next := `"next_page_token":"p` + string(rune('0'+page)) + `"`
		if page == 3 {
			next = `"next_page_token":""`
		}
		_, _ = w.Write([]byte(`{"vulns":[]` + pad + `,` + next + `}`))
	}))
	defer srv.Close()
	if _, err := NewOSV(srv.Client(), srv.URL).Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("3 pages × 6 MiB: err = %v; want size error", err)
	}
}

func TestSourceClientRefusesForeignRedirects(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer other.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/feed.json", http.StatusFound)
	}))
	defer redir.Close()
	if _, err := NewOfficialFeed(NewHTTPClient(), redir.URL).Fetch(context.Background()); err == nil {
		t.Fatal("redirect to another host followed")
	}

	mk := func(raw string) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, raw, nil)
		return r
	}
	orig := mk("https://kubernetes.io/a")
	if err := checkRedirect(mk("https://kubernetes.io/b"), []*http.Request{orig}); err != nil {
		t.Fatalf("same host https: %v", err)
	}
	if err := checkRedirect(mk("http://kubernetes.io/b"), []*http.Request{orig}); err == nil {
		t.Fatal("downgrade to http allowed")
	}
	if err := checkRedirect(mk("https://evil.example/b"), []*http.Request{orig}); err == nil {
		t.Fatal("other host allowed")
	}
}
