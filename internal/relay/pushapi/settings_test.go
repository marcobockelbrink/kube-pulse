package pushapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

func settingsPath(cid string) string { return "/v1/clusters/" + cid + "/settings" }

func settingsBody(t *testing.T, version int64, blob string) []byte {
	return mustJSON(t, map[string]any{"version": version, "blob": blob})
}

func TestSettingsPutGet(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 1, "YWJjZA=="), key: k.Report[:]}))
	e.clock.Add(time.Second)
	w := e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:]})
	if w.Code != 200 {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Version int64  `json:"version"`
		Blob    string `json:"blob"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Version != 1 || got.Blob != "YWJjZA==" {
		t.Fatalf("body = %s (%v)", w.Body.String(), err)
	}
	if et := w.Header().Get("ETag"); et != `"1"` {
		t.Fatalf("ETag = %q, want \"1\"", et)
	}
}

func TestSettingsGetNothingStored(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantErr(t, e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:]}), 404, "not_found")
}

func TestSettingsUnknownCluster(t *testing.T) {
	e := newEnv(t)
	k, cid := keysFor(9)
	wantErr(t, e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:]}), 404, "not_found")
	wantErr(t, e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 1, "YWJj"), key: k.Report[:]}), 404, "not_found")
}

func TestSettingsLowerVersionConflict(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 5, "YWJj"), key: k.Report[:]}))
	for _, v := range []int64{5, 4} {
		w := e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, v, "ZGVm"), key: k.Report[:]})
		wantErr(t, w, 409, "conflict")
		var p struct {
			Version int64 `json:"version"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Version != 5 {
			t.Fatalf("v%d: body %s, want stored version 5", v, w.Body.String())
		}
	}
	e.clock.Add(time.Second)
	wantOK(t, e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 6, "ZGVm"), key: k.Report[:]}))
	w := e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:]})
	if !strings.Contains(w.Body.String(), `"version":6`) || !strings.Contains(w.Body.String(), "ZGVm") {
		t.Fatalf("get after higher put: %s", w.Body.String())
	}
}

func TestSettingsSignature(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	other, _ := keysFor(50)
	body := settingsBody(t, 1, "YWJj")
	for name, key := range map[string][]byte{"wrong key": other.Report[:], "subscribe key": k.Subscribe[:], "none": nil} {
		wantErr(t, e.do(req{method: "PUT", path: settingsPath(cid), body: body, key: key}), 401, "bad_signature")
		wantErr(t, e.do(req{method: "GET", path: settingsPath(cid), key: key}), 401, "bad_signature")
		if t.Failed() {
			t.Fatalf("case %s", name)
		}
	}
	// Alte Unterschrift (über 300 s) und falscher Pfad.
	wantErr(t, e.do(req{method: "PUT", path: settingsPath(cid), body: body, key: k.Report[:], ts: e.clock.Now().Add(-10 * time.Minute)}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:], signedPath: statusPath(cid)}), 401, "bad_signature")
	if _, _, err := e.st.LoadSettings(e.ctx, cid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected requests stored something: %v", err)
	}
}

func TestSettingsNotModified(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 2, "YWJj"), key: k.Report[:]}))
	e.clock.Add(time.Second)
	w := e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:], headers: map[string]string{"If-None-Match": `"2"`}})
	if w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("ETag") != `"2"` {
		t.Fatalf("code=%d body=%q etag=%q; want 304, empty, \"2\"", w.Code, w.Body.String(), w.Header().Get("ETag"))
	}
	e.clock.Add(time.Second)
	w = e.do(req{method: "GET", path: settingsPath(cid), key: k.Report[:], headers: map[string]string{"If-None-Match": `"1"`}})
	if w.Code != 200 {
		t.Fatalf("stale etag: %d, want 200", w.Code)
	}
}

func TestSettingsValidation(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	big := strings.Repeat("A", 516) // gültiges Base64, aber > 512
	cases := map[string][]byte{
		"version 0":      settingsBody(t, 0, "YWJj"),
		"version <0":     settingsBody(t, -1, "YWJj"),
		"empty blob":     settingsBody(t, 1, ""),
		"not base64":     settingsBody(t, 1, "!!!"),
		"blob > 512":     settingsBody(t, 1, big),
		"unknown field":  []byte(`{"version":1,"blob":"YWJj","x":1}`),
		"not json":       []byte(`nope`),
		"version > 2^53": []byte(`{"version":9007199254740993,"blob":"YWJj"}`),
		"line break":     settingsBody(t, 1, "YWJj\n"),
		"empty body":     nil,
	}
	for name, body := range cases {
		w := e.do(req{method: "PUT", path: settingsPath(cid), body: body, key: k.Report[:]})
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_field") {
			t.Fatalf("%s: %d %s, want 400 invalid_field", name, w.Code, w.Body.String())
		}
	}
	wantOK(t, e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 1, strings.Repeat("A", 512)), key: k.Report[:]}))
}

func TestSettingsBodyTooLarge(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := settingsBody(t, 1, strings.Repeat("A", 8192))
	wantErr(t, e.do(req{method: "PUT", path: settingsPath(cid), body: body, key: k.Report[:]}), 413, "too_large")
}

func TestSettingsReplayedPut(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	r := req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, 1, "YWJj"), key: k.Report[:]}
	wantOK(t, e.do(r))
	wantErr(t, e.do(r), 409, "replayed")
}

func TestSettingsRateLimited(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	var last int
	for v := int64(1); v <= int64(reportsPerHour)+1; v++ {
		e.clock.Add(time.Second)
		w := e.do(req{method: "PUT", path: settingsPath(cid), body: settingsBody(t, v, "YWJj"), key: k.Report[:]})
		last = w.Code
		if v <= int64(reportsPerHour) && w.Code != 200 {
			t.Fatalf("put %d: %d %s", v, w.Code, w.Body.String())
		}
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("put over limit: %d, want 429", last)
	}
}
