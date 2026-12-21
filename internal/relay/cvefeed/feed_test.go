package cvefeed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../cve/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// osvServer answers POST /v1/query for k8s.io/kubernetes with body.
func osvServer(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Package struct{ Name, Ecosystem string } `json:"package"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/query" {
			http.Error(w, "bad route", http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Package.Name != "k8s.io/kubernetes" || q.Package.Ecosystem != "Go" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// memStore is an in-memory ListStore.
type memStore struct {
	mu   sync.Mutex
	body []byte
	etag string
	at   time.Time
	err  error
}

func (m *memStore) SaveCVEList(_ context.Context, body []byte, etag string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.body, m.etag, m.at = append([]byte(nil), body...), etag, at
	return nil
}

func (m *memStore) LoadCVEList(context.Context) ([]byte, string, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.body == nil {
		return nil, "", time.Time{}, errors.New("not found")
	}
	return m.body, m.etag, m.at, nil
}

// stubSource returns the next result on each Fetch.
type stubSource struct {
	entries [][]cve.Entry
	errs    []error
	n       int
}

func (s *stubSource) Fetch(context.Context) ([]cve.Entry, error) {
	i := s.n
	s.n++
	return s.entries[i], s.errs[i]
}

func clock(t time.Time) func() time.Time { return func() time.Time { return t } }

func currentList(t *testing.T, f *Feed) cve.List {
	t.Helper()
	body, etag, ok := f.Current()
	if !ok || etag == "" {
		t.Fatalf("Current: ok=%v etag=%q; want a list", ok, etag)
	}
	var l cve.List
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func entryByID(l []cve.Entry, id string) (cve.Entry, bool) {
	for _, e := range l {
		if e.ID == id {
			return e, true
		}
	}
	return cve.Entry{}, false
}

func TestFeedBuildsListFromOSV(t *testing.T) {
	// Mark CVE-2024-10220 as withdrawn to check the flag is carried over.
	var raw map[string][]map[string]any
	if err := json.Unmarshal(readTestdata(t, "osv-kubernetes.json"), &raw); err != nil {
		t.Fatal(err)
	}
	for _, v := range raw["vulns"] {
		if v["id"] == "GHSA-27wf-5967-98gx" {
			v["withdrawn"] = "2026-01-01T00:00:00Z"
		}
	}
	body, _ := json.Marshal(raw)
	srv := osvServer(t, body)

	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	st := &memStore{}
	f := New(NewOSV(srv.Client(), srv.URL), st, clock(now), quiet)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	l := currentList(t, f)
	if !l.Generated.Equal(now) {
		t.Fatalf("generated = %v; want %v", l.Generated, now)
	}

	got, ok := entryByID(l.Entries, "CVE-2025-0426")
	if !ok {
		t.Fatalf("CVE-2025-0426 missing in %+v", l.Entries)
	}
	want := cve.Entry{
		ID: "CVE-2025-0426", Component: cve.ComponentKubelet, Severity: cve.Medium,
		Ranges: []cve.Range{
			{Introduced: "1.32.0", Fixed: "1.32.2"},
			{Introduced: "1.31.0", Fixed: "1.31.6"},
			{Introduced: "1.30.0", Fixed: "1.30.10"},
			{Introduced: "0", Fixed: "1.29.14"},
		},
		URL:       "https://github.com/kubernetes/kubernetes/issues/130016",
		Published: time.Date(2025, 2, 13, 18, 32, 33, 0, time.UTC),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CVE-2025-0426 =\n %+v\nwant\n %+v", got, want)
	}

	w, ok := entryByID(l.Entries, "CVE-2024-10220")
	if !ok || !w.Withdrawn || w.Severity != cve.High || w.Component != cve.ComponentKubelet {
		t.Fatalf("CVE-2024-10220 = %+v, %v; want withdrawn high kubelet", w, ok)
	}
	// GHSA and GO twins are merged into one entry per CVE.
	if len(l.Entries) != 6 {
		t.Fatalf("entries = %d (%+v); want 6 (all core CVEs of the test data)", len(l.Entries), l.Entries)
	}
	if st.body == nil {
		t.Fatal("list not saved")
	}
}

func TestOSVConvert(t *testing.T) {
	vulns := []osvVuln{
		{ID: "GO-1", Aliases: []string{"CVE-2030-0001", "GHSA-1"}, Summary: "kube-apiserver bug",
			Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/kubernetes"}, Ranges: []osvRange{{Type: "SEMVER", Events: []map[string]string{{"introduced": "0"}}}}}}},
		{ID: "GHSA-1", Aliases: []string{"CVE-2030-0001", "GO-1"}, Summary: "kube-apiserver bug",
			DatabaseSpecific: struct {
				Severity string `json:"severity"`
			}{"CRITICAL"},
			Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/kubernetes"},
				Ranges:   []osvRange{{Type: "SEMVER", Events: []map[string]string{{"introduced": "0"}, {"last_affected": "1.32.3"}}}},
				Versions: []string{"1.28.0"}}}},
		{ID: "GHSA-2", Aliases: []string{"CVE-2030-0002"}, Details: "The API server and the kubelet are affected",
			Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/kubernetes"}, Ranges: []osvRange{{Type: "SEMVER", Events: []map[string]string{{"introduced": "1.30.0"}, {"fixed": "1.30.2"}}}}}}},
		{ID: "GHSA-3", Aliases: []string{"CVE-2030-0003"}, Summary: "kubelet issue in client-go",
			Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/client-go"}, Ranges: []osvRange{{Type: "SEMVER", Events: []map[string]string{{"introduced": "0"}}}}}}},
		{ID: "GHSA-4", Aliases: []string{"CVE-2030-0004"}, Summary: "kube-proxy issue",
			Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/kubernetes"}, Ranges: []osvRange{{Type: "SEMVER", Events: []map[string]string{{"introduced": "0"}, {"fixed": "1.2.3"}}}}}}},
		{ID: "GHSA-5", Aliases: []string{"CVE-5"}, Summary: "ingress problem",
			Affected: []osvAffected{{Package: osvPackage{Name: "k8s.io/kubernetes"}, Ranges: []osvRange{{Type: "SEMVER", Events: []map[string]string{{"introduced": "0"}}}}}}},
	}
	got := coreOnly(convertOSV(vulns))
	want := []cve.Entry{
		{ID: "CVE-2030-0001", Component: cve.ComponentAPIServer, Severity: cve.Critical,
			Ranges: []cve.Range{{Introduced: "0", LastAffected: "1.32.3"}, {Introduced: "1.28.0", LastAffected: "1.28.0"}},
			URL:    "https://www.cve.org/CVERecord?id=CVE-2030-0001"},
		{ID: "CVE-2030-0002", Component: cve.ComponentKubernetes, Severity: cve.Medium,
			Ranges: []cve.Range{{Introduced: "1.30.0", Fixed: "1.30.2"}}, URL: "https://www.cve.org/CVERecord?id=CVE-2030-0002"},
		{ID: "CVE-2030-0004", Component: cve.ComponentKubeProxy, Severity: cve.Medium,
			Ranges: []cve.Range{{Introduced: "0", Fixed: "1.2.3"}}, URL: "https://www.cve.org/CVERecord?id=CVE-2030-0004"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("convert =\n %+v\nwant\n %+v", got, want)
	}
}

func TestOSVRejectsOversizedAndErrors(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"vulns":[` + strings.Repeat(" ", maxBody) + `]}`))
	}))
	defer big.Close()
	if _, err := NewOSV(big.Client(), big.URL).Fetch(context.Background()); err == nil {
		t.Fatal("oversized answer accepted")
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer bad.Close()
	if _, err := NewOSV(bad.Client(), bad.URL).Fetch(context.Background()); err == nil {
		t.Fatal("HTTP 502 accepted")
	}
}

func TestFeedKeepsLastGoodOnError(t *testing.T) {
	first := []cve.Entry{{ID: "CVE-2030-0001", Component: cve.ComponentKubelet, Severity: cve.High}}
	src := &stubSource{entries: [][]cve.Entry{first, nil}, errs: []error{nil, errors.New("down")}}
	t0 := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	now := t0
	f := New(src, &memStore{}, func() time.Time { return now }, quiet)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, etag1, _ := f.Current()
	now = t0.Add(6 * time.Hour)
	if err := f.Refresh(context.Background()); err == nil {
		t.Fatal("second refresh: want error")
	}
	l := currentList(t, f)
	_, etag2, _ := f.Current()
	if !l.Generated.Equal(t0) || len(l.Entries) != 1 || etag1 != etag2 {
		t.Fatalf("after error: generated %v, %d entries, etag %q→%q; want old list", l.Generated, len(l.Entries), etag1, etag2)
	}
}

func TestFeedRejectsEmptyResult(t *testing.T) {
	first := []cve.Entry{{ID: "CVE-2030-0001", Component: cve.ComponentKubelet, Severity: cve.High}}
	src := &stubSource{entries: [][]cve.Entry{first, {}}, errs: []error{nil, nil}}
	t0 := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	now := t0
	st := &memStore{}
	f := New(src, st, func() time.Time { return now }, quiet)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(6 * time.Hour)
	if err := f.Refresh(context.Background()); err == nil {
		t.Fatal("empty result: want error")
	}
	if l := currentList(t, f); !l.Generated.Equal(t0) || len(l.Entries) != 1 {
		t.Fatalf("after empty result: %+v; want old list", l)
	}
	if !st.at.Equal(t0) {
		t.Fatalf("store overwritten at %v", st.at)
	}
}

func TestFeedLoadsFromStoreOnStart(t *testing.T) {
	at := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	st := &memStore{body: []byte(`{"generated":"2026-12-18T00:00:00Z","entries":[]}`), etag: "abc", at: at}
	f := New(&stubSource{}, st, clock(at.Add(time.Hour)), quiet)
	body, etag, ok := f.Current()
	if !ok || etag != "abc" || string(body) != string(st.body) {
		t.Fatalf("Current = %s, %q, %v; want stored list", body, etag, ok)
	}
}

func TestFeedRunWaitsForStoredListAge(t *testing.T) {
	at := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	st := &memStore{body: []byte(`{}`), etag: "abc", at: at}
	src := &stubSource{entries: [][]cve.Entry{{{ID: "CVE-9", Component: cve.ComponentKubelet}}}, errs: []error{nil}}
	if d := New(src, st, clock(at.Add(time.Hour)), quiet).firstDelay(6 * time.Hour); d != 5*time.Hour {
		t.Fatalf("first delay = %v; want 5h (stored list is 1h old)", d)
	}
	if d := New(src, st, clock(at.Add(7*time.Hour)), quiet).firstDelay(6 * time.Hour); d != 0 {
		t.Fatalf("first delay = %v; want 0 (stored list is stale)", d)
	}
}

func TestETagIsTruncatedSHA256(t *testing.T) {
	// sha256("") = e3b0c442 98fc1c14 9afbf4c8 996fb924 ...
	if got := etagOf(nil); got != "e3b0c44298fc1c149afbf4c8996fb924" {
		t.Fatalf("etag = %q", got)
	}
}

func TestMergePrefersOSV(t *testing.T) {
	osv := &stubSource{entries: [][]cve.Entry{{{ID: "CVE-2030-0001", Component: cve.ComponentKubelet, Severity: cve.High}}}, errs: []error{nil}}
	feed := &stubSource{entries: [][]cve.Entry{{
		{ID: "CVE-2030-0001", Component: cve.ComponentAPIServer, Severity: cve.Low},
		{ID: "CVE-2030-0002", Component: cve.ComponentAPIServer, Severity: cve.Low},
	}}, errs: []error{nil}}
	got, err := Merge(osv, feed, quiet).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []cve.Entry{
		{ID: "CVE-2030-0001", Component: cve.ComponentKubelet, Severity: cve.High},
		{ID: "CVE-2030-0002", Component: cve.ComponentAPIServer, Severity: cve.Low},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merge = %+v; want %+v", got, want)
	}
}

func TestMergeFailsIfEitherSourceFails(t *testing.T) {
	ok := func() Source {
		return &stubSource{entries: [][]cve.Entry{{{ID: "CVE-2030-0001"}}}, errs: []error{nil}}
	}
	down := func() Source { return &stubSource{entries: [][]cve.Entry{nil}, errs: []error{errors.New("down")}} }
	if _, err := Merge(ok(), down(), quiet).Fetch(context.Background()); err == nil {
		t.Fatal("feed down: want error")
	}
	if _, err := Merge(down(), ok(), quiet).Fetch(context.Background()); err == nil {
		t.Fatal("osv down: want error")
	}
}
