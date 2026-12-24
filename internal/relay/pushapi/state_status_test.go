package pushapi

import (
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// Die Widgets der Apps zeigen die Ampel eines Clusters, ohne dass die App
// läuft. Der Stand nennt dafür die Farbe, die auch die Mitteilungen bestimmt.

func wantStatus(t *testing.T, m map[string]any, want string) {
	t.Helper()
	got, has := m["status"]
	if want == "" {
		if has {
			t.Fatalf("status = %v, want none", got)
		}
		return
	}
	if got != want {
		t.Fatalf("status = %v, want %q (state %v)", got, want, m)
	}
}

func TestStateHasReportedStatus(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for _, st := range []string{"green", "yellow", "red", "green"} {
		e.clock.Add(time.Second)
		e.report(k, cid, replica, st)
		wantStatus(t, e.state(k, cid), st)
	}
}

// Zwei Replikas: Die schlechtere Farbe gilt, egal wer zuletzt gemeldet hat.
func TestStateStatusIsWorstReplica(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "red")
	e.clock.Add(time.Second)
	e.report(k, cid, replica2, "green")
	wantStatus(t, e.state(k, cid), "red")
}

// Nach 20 min ohne Meldung gibt es keine Farbe mehr: nie ein altes Grün.
func TestStateHasNoStatusWhenSilent(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "green")
	e.clock.Add(19 * time.Minute)
	wantStatus(t, e.state(k, cid), "green")
	e.clock.Add(2 * time.Minute)
	wantStatus(t, e.state(k, cid), "")
}

// Ein abgemeldeter Agent hat keine Farbe.
func TestStateHasNoStatusAfterSignOff(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "green")
	wantStatus(t, e.state(k, cid), "green")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "bye")
	wantStatus(t, e.state(k, cid), "")
}

// Die Uhr liest den Stand mit einem aus dem subscribe_key abgeleiteten
// Schlüssel; der subscribe_key selbst gilt weiter.
func TestStateAcceptsReadKey(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for name, key := range map[string][]byte{
		"read key":      pushproto.StateReadKey(k.Subscribe[:], device),
		"subscribe_key": k.Subscribe[:],
	} {
		if w := e.do(req{method: "GET", path: statePath(cid, device), key: key}); w.Code != 200 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
}

// Der Leseschlüssel gilt nur für den Stand des eigenen Geräts im eigenen Cluster.
func TestReadKeyIsReadOnly(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	_, other := e.register(2, "")
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
	wantOK(t, e.do(req{method: "PUT", path: sleepPath(cid, device), body: mustJSON(t, nights()), key: k.Subscribe[:]}))
	key := pushproto.StateReadKey(k.Subscribe[:], device)
	settings := "/v1/clusters/" + cid + "/settings"
	for name, r := range map[string]req{
		"subscribe":      {method: "PUT", path: subPath(cid, device), body: subBody(t, "production")},
		"unsubscribe":    {method: "DELETE", path: subPath(cid, device)},
		"set sleep":      {method: "PUT", path: sleepPath(cid, device), body: mustJSON(t, nights())},
		"remove sleep":   {method: "DELETE", path: sleepPath(cid, device)},
		"report":         {method: "POST", path: statusPath(cid), body: reportBody(t, replica, "red")},
		"get settings":   {method: "GET", path: settings},
		"put settings":   {method: "PUT", path: settings, body: []byte(`{"version":1,"blob":"AAAA"}`)},
		"other device":   {method: "GET", path: statePath(cid, device2)},
		"other cluster":  {method: "GET", path: statePath(other, device)},
		"expired signed": {method: "GET", path: statePath(cid, device), ts: e.clock.Now().Add(-6 * time.Minute)},
	} {
		t.Run(name, func(t *testing.T) {
			r.key = key
			wantErr(t, e.do(r), 401, "bad_signature")
		})
	}
	if c, err := e.st.GetCluster(e.ctx, cid); err != nil || c.Sleep == "" || len(e.subs(cid)) != 1 {
		t.Fatalf("read key changed something: %+v, %v", c, err)
	}
}

// Aus einem leeren oder zu kurzen subscribe_key könnte jeder den
// Leseschlüssel berechnen: Er gilt dann nie.
func TestReadKeyNeedsFullSubscribeKey(t *testing.T) {
	e := newEnv(t)
	_, cid := keysFor(3)
	short := []byte("short")
	if err := e.st.CreateCluster(e.ctx, store.Cluster{ID: cid, ReportKey: []byte("r"), SubscribeKey: short, LastReport: e.clock.Now()}, 10); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.do(req{method: "GET", path: statePath(cid, device), key: pushproto.StateReadKey(short, device)}), 401, "bad_signature")
}

func (e *env) reportUpdating(k pushproto.Keys, cid, status string) {
	e.t.Helper()
	body := mustJSON(e.t, pushproto.StatusReport{Replica: replica, Status: status, Time: "2026-12-09T10:00:00Z", Updating: true})
	wantOK(e.t, e.do(req{method: "POST", path: statusPath(cid), body: body, key: k.Report[:]}))
}

func wantUpdating(t *testing.T, m map[string]any, want bool) {
	t.Helper()
	got, has := m["updating"]
	if has != want || (want && got != true) {
		t.Fatalf("updating = %v (present %v), want %v (state %v)", got, has, want, m)
	}
}

func TestStateUpdating(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantUpdating(t, e.state(k, cid), false)
	e.clock.Add(time.Second)
	e.reportUpdating(k, cid, "green")
	m := e.state(k, cid)
	wantUpdating(t, m, true)
	wantStatus(t, m, "green") // die Farbe bleibt, wie sie ist
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "green")
	wantUpdating(t, e.state(k, cid), false)
	e.clock.Add(time.Second)
	e.reportUpdating(k, cid, "green")
	e.clock.Add(19 * time.Minute)
	wantUpdating(t, e.state(k, cid), true)
	e.clock.Add(2 * time.Minute)
	wantUpdating(t, e.state(k, cid), false)
}

// Die Abmeldung beendet „Update läuft“, auch wenn sie das Feld selbst trägt.
func TestStateNotUpdatingAfterSignOff(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.reportUpdating(k, cid, "green")
	wantUpdating(t, e.state(k, cid), true)
	e.clock.Add(time.Second)
	e.reportUpdating(k, cid, "bye")
	wantUpdating(t, e.state(k, cid), false)
}
