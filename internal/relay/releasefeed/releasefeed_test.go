package releasefeed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/k8srelease"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	// day ist der Tag, an dem die Dateien in testdata geholt wurden.
	day = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
)

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func find(rs []k8srelease.Release, v string) k8srelease.Release {
	for _, r := range rs {
		if r.Release == v {
			return r
		}
	}
	return k8srelease.Release{}
}

// Verhalten: Aus den echten Dateien des Kubernetes-Projekts kommen neuester
// Patch und Support-Ende, auch für beendete Versionen und eine ohne Patch.
func TestParseOfficialFiles(t *testing.T) {
	rs, err := parse(testdata(t, "schedule.yaml"), testdata(t, "eol.yaml"), day)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []k8srelease.Release{
		{Release: "1.38", Latest: "1.38.0", EOL: "2028-02-28"},
		{Release: "1.35", Latest: "1.35.12", EOL: "2027-02-28"},
		{Release: "1.34", Latest: "1.34.13", EOL: "2026-10-27"},
	} {
		if got := find(rs, want.Release); got != want {
			t.Errorf("%s: %+v, want %+v", want.Release, got, want)
		}
	}
}

// Verhalten: Ein Patch oder eine Version mit Datum in der Zukunft ist nur
// geplant und zählt nicht.
func TestPlannedReleasesDoNotCount(t *testing.T) {
	rs, err := parse(testdata(t, "schedule.yaml"), testdata(t, "eol.yaml"), time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got := find(rs, "1.35").Latest; got != "1.35.11" {
		t.Errorf("1.35: %q, want 1.35.11 (1.35.12 comes a day later)", got)
	}
	if got := find(rs, "1.38"); got.Release != "" {
		t.Errorf("1.38 is not out yet: %+v", got)
	}
}

func TestParseRefusesBrokenFiles(t *testing.T) {
	good := string(testdata(t, "schedule.yaml"))
	eol := testdata(t, "eol.yaml")
	for name, s := range map[string]string{
		"empty":         "",
		"no releases":   "schedules: []",
		"html":          "<html>rate limited</html>",
		"bad date":      strings.Replace(good, `endOfLifeDate: "2027-02-28"`, `endOfLifeDate: "bald"`, 1),
		"bad patch":     strings.Replace(good, "release: 1.35.12", "release: 1.35.x", 1),
		"bad release":   strings.Replace(good, `release: "1.35"`, `release: "../1"`, 1),
		"foreign patch": strings.Replace(good, "release: 1.35.12", "release: 1.99.12", 1),
	} {
		if rs, err := parse([]byte(s), eol, day); err == nil {
			t.Errorf("%s: accepted %d releases", name, len(rs))
		}
	}
	if _, err := parse([]byte(good), nil, day); err == nil {
		t.Error("empty eol file accepted")
	}
}

// Verhalten: YAML-Verweise (Aliase) blähen eine kleine Datei beliebig auf und
// werden abgelehnt, statt den Relay um seinen Speicher zu bringen.
func TestParseRefusesAliases(t *testing.T) {
	s := "note: &a \"" + strings.Repeat("x", 1000) + "\"\nnotes: [*a, *a, *a]\n" + string(testdata(t, "schedule.yaml"))
	if _, err := parse([]byte(s), testdata(t, "eol.yaml"), day); err == nil || !strings.Contains(err.Error(), "alias") {
		t.Fatalf("aliases accepted: %v", err)
	}
}

// Verhalten: Steht eine Version in beiden Dateien, zählt der neuere Patch;
// samt seinem Support-Ende; eine Datei kann aus einem alten Zwischenspeicher
// kommen.
func TestParseTakesNewerPatchOfBothFiles(t *testing.T) {
	const head = "schedules:\n- {release: 1.33, releaseDate: 2025-04-23, endOfLifeDate: 2026-05-28, previousPatches: [{release: 1.33.%s, targetDate: 2026-05-01}]}\n"
	const eol = "branches:\n- {release: 1.33, endOfLifeDate: 2026-06-28, finalPatchRelease: 1.33.12}\n"
	for _, tc := range []struct{ patch, want, eol string }{
		{"11", "1.33.12", "2026-06-28"}, {"12", "1.33.12", "2026-05-28"}, {"13", "1.33.13", "2026-05-28"},
	} {
		rs, err := parse(fmt.Appendf(nil, head, tc.patch), []byte(eol), day)
		if err != nil {
			t.Fatal(err)
		}
		if want := (k8srelease.Release{Release: "1.33", Latest: tc.want, EOL: tc.eol}); len(rs) != 1 || rs[0] != want {
			t.Errorf("schedule has .%s: %+v, want %+v", tc.patch, rs, want)
		}
	}
}

// Verhalten: Fehlt eine Version zwischen zwei anderen (sie wandert gerade von
// einer Datei in die andere), gilt die Liste nicht.
func TestParseRefusesGap(t *testing.T) {
	eol := strings.Replace(string(testdata(t, "eol.yaml")), `- endOfLifeDate: "2026-10-27"
  finalPatchRelease: 1.34.13
  release: "1.34"
`, "", 1)
	if _, err := parse(testdata(t, "schedule.yaml"), []byte(eol), day); err == nil || !strings.Contains(err.Error(), "1.34") {
		t.Fatalf("list without 1.34 accepted: %v", err)
	}
}

// Verhalten: Eine Version ohne Anführungszeichen bleibt, was sie ist (1.40
// wird nicht zu 1.4).
func TestParseKeepsUnquotedVersions(t *testing.T) {
	s := `schedules:
- {release: 1.40, releaseDate: "2026-01-01", endOfLifeDate: "2028-01-01"}
`
	e := `branches:
- {release: 1.39, finalPatchRelease: 1.39.9, endOfLifeDate: "2026-01-01"}
`
	rs, err := parse([]byte(s), []byte(e), day)
	if err != nil || find(rs, "1.40").Latest != "1.40.0" {
		t.Fatalf("%+v, %v", rs, err)
	}
}

func TestFetchRefusesLargeFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "schedule.yaml", time.Time{}, bytes.NewReader(make([]byte, maxFile+1)))
	}))
	defer srv.Close()
	if _, err := fetch(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("file over the limit accepted")
	}
}

type memStore struct {
	body []byte
	etag string
	at   time.Time
}

func (m *memStore) SaveCVEList(_ context.Context, body []byte, etag string, at time.Time) error {
	m.body, m.etag, m.at = body, etag, at
	return nil
}

func (m *memStore) LoadCVEList(context.Context) ([]byte, string, time.Time, error) {
	if m.body == nil {
		return nil, "", time.Time{}, errors.New("not found")
	}
	return m.body, m.etag, m.at, nil
}

// Verhalten: Fällt eine Quelle aus, bleibt die letzte gute Liste stehen, auch
// über einen Neustart.
func TestKeepsLastGoodList(t *testing.T) {
	down := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down && r.URL.Path == "/eol.yaml" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		http.ServeFile(w, r, "testdata"+r.URL.Path)
	}))
	defer srv.Close()
	st := &memStore{}
	now := func() time.Time { return day }
	f := New(srv.Client(), srv.URL+"/schedule.yaml", srv.URL+"/eol.yaml", st, now, quiet)
	if _, _, ok := f.Current(); ok {
		t.Fatal("list before the first fetch")
	}
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	first, etag, _ := f.Current()
	var l k8srelease.List
	if err := json.Unmarshal(first, &l); err != nil || !l.Generated.Equal(day) || find(l.Releases, "1.35").Latest != "1.35.12" {
		t.Fatalf("list %s, %v", first, err)
	}
	down = true
	if err := f.Refresh(context.Background()); err == nil {
		t.Fatal("refresh with a failing source succeeded")
	}
	for name, g := range map[string]interface {
		Current() ([]byte, string, bool)
	}{"same process": f, "after restart": New(srv.Client(), srv.URL, srv.URL, st, now, quiet)} {
		if b, e, ok := g.Current(); !ok || string(b) != string(first) || e != etag {
			t.Errorf("%s: last good list lost", name)
		}
	}
}
