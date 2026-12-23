package pushapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

const replica2 = "fedcba9876543210"

func reportBody(t *testing.T, rep, status string) []byte {
	return mustJSON(t, pushproto.StatusReport{Replica: rep, Status: status, Time: "2026-12-09T10:00:00Z"})
}

func sleepPath(cid, dev string) string { return "/v1/clusters/" + cid + "/sleep/" + dev }
func statePath(cid, dev string) string { return "/v1/clusters/" + cid + "/state/" + dev }

// nights: Mo–Do 20:00 bis 07:00 und Fr 20:00 bis Mo 07:00, in UTC.
func nights() pushproto.SleepSchedule {
	s := pushproto.SleepSchedule{TZ: "UTC"}
	for day := 1; day <= 4; day++ {
		s.Windows = append(s.Windows, pushproto.SleepWindow{
			From: pushproto.WeekTime{Day: day, Time: "20:00"}, To: pushproto.WeekTime{Day: day + 1, Time: "07:00"}})
	}
	s.Windows = append(s.Windows, pushproto.SleepWindow{
		From: pushproto.WeekTime{Day: 5, Time: "20:00"}, To: pushproto.WeekTime{Day: 1, Time: "07:00"}})
	return s
}

func (e *env) report(k pushproto.Keys, cid, rep, status string) {
	e.t.Helper()
	wantOK(e.t, e.do(req{method: "POST", path: statusPath(cid), body: reportBody(e.t, rep, status), key: k.Report[:]}))
}

func (e *env) state(k pushproto.Keys, cid string) map[string]any {
	e.t.Helper()
	w := e.do(req{method: "GET", path: statePath(cid, device), key: k.Subscribe[:]})
	if w.Code != 200 {
		e.t.Fatalf("state: %d %s", w.Code, w.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func TestByeSetsSignedOff(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	registered := e.clock.Now()
	e.clock.Add(time.Minute)
	e.report(k, cid, replica, "bye")
	c, err := e.st.GetCluster(e.ctx, cid)
	if err != nil || !c.SignedOff.Equal(e.clock.Now()) {
		t.Fatalf("cluster = %+v, %v; want signed off now", c, err)
	}
	// Die Abmeldung ist keine Meldung: Die letzte Meldung bleibt stehen.
	if !c.LastReport.Equal(registered) {
		t.Fatalf("last report moved to %s", c.LastReport)
	}
}

func TestByeWithOtherReplicaAlive(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica2, "green")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "bye")
	if c, _ := e.st.GetCluster(e.ctx, cid); !c.SignedOff.IsZero() {
		t.Fatalf("signed off although %s is alive: %+v", replica2, c)
	}
	e.clock.Add(time.Second)
	e.report(k, cid, replica2, "bye")
	if c, _ := e.st.GetCluster(e.ctx, cid); c.SignedOff.IsZero() {
		t.Fatal("last replica signed off, cluster is not")
	}
}

func TestByeUnknownCluster(t *testing.T) {
	e := newEnv(t)
	k, cid := keysFor(1)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: reportBody(t, replica, "bye"), key: k.Report[:]}), 404, "unknown_cluster")
	if n, _ := e.st.CountClusters(e.ctx); n != 0 {
		t.Fatalf("%d clusters after a sign-off of an unknown one", n)
	}
}

func TestByeWithDetailsOrKeysRejected(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	withDetails := mustJSON(t, pushproto.StatusReport{Replica: replica, Status: "bye", Time: "2026-12-09T10:00:00Z", Details: "AAAA"})
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: withDetails, key: k.Report[:]}), 400, "invalid_field")
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: statusBody(t, "bye", &k), key: k.Report[:]}), 400, "invalid_field")
	if c, _ := e.st.GetCluster(e.ctx, cid); !c.SignedOff.IsZero() {
		t.Fatal("rejected sign-off took effect")
	}
}

func TestByeNeedsReportKey(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: reportBody(t, replica, "bye")}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "POST", path: statusPath(cid), body: reportBody(t, replica, "bye"), key: k.Subscribe[:]}), 401, "bad_signature")
	if c, _ := e.st.GetCluster(e.ctx, cid); !c.SignedOff.IsZero() {
		t.Fatal("unsigned sign-off took effect")
	}
}

func TestReportClearsSignedOff(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "bye")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "green")
	if c, _ := e.st.GetCluster(e.ctx, cid); !c.SignedOff.IsZero() || !c.LastReport.Equal(e.clock.Now()) {
		t.Fatalf("cluster = %+v", c)
	}
}

func TestPutSleepStoresAndLogsNothingPrivate(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	s := nights()
	s.TZ = "Europe/Berlin"
	wantOK(t, e.do(req{method: "PUT", path: sleepPath(cid, device), body: mustJSON(t, s), key: k.Subscribe[:]}))
	c, _ := e.st.GetCluster(e.ctx, cid)
	var got pushproto.SleepSchedule
	if err := json.Unmarshal([]byte(c.Sleep), &got); err != nil || got.TZ != "Europe/Berlin" || len(got.Windows) != 5 {
		t.Fatalf("stored %q, %v", c.Sleep, err)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "push: sleep schedule stored") {
		t.Fatalf("log = %s", logs)
	}
	for _, private := range []string{"Europe/Berlin", "20:00", device, cid} {
		if strings.Contains(logs, private) {
			t.Fatalf("log contains %q:\n%s", private, logs)
		}
	}
}

func TestPutSleepInvalid(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	many := nights()
	for len(many.Windows) < pushproto.MaxSleepWindows+1 {
		many.Windows = append(many.Windows, many.Windows[0])
	}
	mars := nights()
	mars.TZ = "Mars/Olympus"
	bad := map[string][]byte{
		"15 Fenster":          mustJSON(t, many),
		"unbekannte Zeitzone": mustJSON(t, mars),
		"unbekanntes Feld":    []byte(`{"tz":"UTC","windows":[{"from":{"day":1,"time":"20:00"},"to":{"day":2,"time":"07:00"}}],"x":1}`),
		"kein Fenster":        []byte(`{"tz":"UTC","windows":[]}`),
		"leer":                nil,
		"kein JSON":           []byte(`nights`),
	}
	for name, body := range bad {
		e.clock.Add(time.Second)
		w := e.do(req{method: "PUT", path: sleepPath(cid, device), body: body, key: k.Subscribe[:]})
		if w.Code != 400 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		wantErr(t, w, 400, "invalid_field")
	}
	if c, _ := e.st.GetCluster(e.ctx, cid); c.Sleep != "" {
		t.Fatalf("invalid schedule stored: %q", c.Sleep)
	}
}

func TestPutSleepNeedsSubscribeKey(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := mustJSON(t, nights())
	p := sleepPath(cid, device)
	wantErr(t, e.do(req{method: "PUT", path: p, body: body}), 401, "bad_signature")
	// Der Agent (report_key) darf die Schlafzeit nicht setzen.
	wantErr(t, e.do(req{method: "PUT", path: p, body: body, key: k.Report[:]}), 401, "bad_signature")
	other, _ := keysFor(9)
	wantErr(t, e.do(req{method: "PUT", path: p, body: body, key: other.Subscribe[:]}), 401, "bad_signature")
	// Unterschrift gilt nur für den eigenen Pfad.
	wantErr(t, e.do(req{method: "PUT", path: p, body: body, key: k.Subscribe[:], signedPath: sleepPath(cid, device2)}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "DELETE", path: p, key: k.Report[:]}), 401, "bad_signature")
	if c, _ := e.st.GetCluster(e.ctx, cid); c.Sleep != "" {
		t.Fatalf("schedule stored without a valid signature: %q", c.Sleep)
	}
	_, unknown := keysFor(7)
	wantErr(t, e.do(req{method: "PUT", path: sleepPath(unknown, device), body: body, key: k.Subscribe[:]}), 404, "unknown_cluster")
	wantErr(t, e.do(req{method: "PUT", path: "/v1/clusters/" + cid + "/sleep/nothex", body: body, key: k.Subscribe[:]}), 400, "invalid_field")
}

func TestPutSleepReplayRejected(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	r := req{method: "PUT", path: sleepPath(cid, device), body: mustJSON(t, nights()), key: k.Subscribe[:]}
	wantOK(t, e.do(r))
	wantErr(t, e.do(r), 409, "replayed")
	d := req{method: "DELETE", path: sleepPath(cid, device), key: k.Subscribe[:]}
	wantOK(t, e.do(d))
	wantErr(t, e.do(d), 409, "replayed")
}

func TestSleepChangesShareTheSubscriptionQuota(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := mustJSON(t, nights())
	for i := 0; i < subscriptionsPerHour; i++ {
		e.clock.Add(time.Second)
		wantOK(t, e.do(req{method: "PUT", path: sleepPath(cid, device), body: body, key: k.Subscribe[:]}))
	}
	e.clock.Add(time.Second)
	w := e.do(req{method: "PUT", path: sleepPath(cid, device), body: body, key: k.Subscribe[:]})
	wantErr(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
}

func TestDeleteSleep(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantOK(t, e.do(req{method: "PUT", path: sleepPath(cid, device), body: mustJSON(t, nights()), key: k.Subscribe[:]}))
	wantOK(t, e.do(req{method: "DELETE", path: sleepPath(cid, device2), key: k.Subscribe[:]}))
	if c, _ := e.st.GetCluster(e.ctx, cid); c.Sleep != "" {
		t.Fatalf("sleep = %q after delete", c.Sleep)
	}
	if !strings.Contains(e.logs.String(), "push: sleep schedule removed") {
		t.Fatalf("log = %s", e.logs.String())
	}
}

func TestGetState(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	m := e.state(k, cid)
	if len(m) != 2 || m["last_report"] != "2026-12-09T10:00:00Z" || m["status"] == nil {
		t.Fatalf("state = %v, want only last_report and status", m)
	}
	wantOK(t, e.do(req{method: "PUT", path: sleepPath(cid, device2), body: mustJSON(t, nights()), key: k.Subscribe[:]}))
	e.clock.Add(time.Minute)
	e.report(k, cid, replica, "bye")
	w := e.do(req{method: "GET", path: statePath(cid, device), key: k.Subscribe[:]})
	var st pushproto.ClusterState
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != 200 {
		t.Fatalf("%d %s %v", w.Code, w.Body.String(), err)
	}
	if st.LastReport != "2026-12-09T10:00:00Z" || st.SignedOff != "2026-12-09T10:01:00Z" ||
		st.Sleep == nil || st.Sleep.TZ != "UTC" || len(st.Sleep.Windows) != 5 {
		t.Fatalf("state = %s", w.Body.String())
	}
	e.clock.Add(time.Second) // jede Unterschrift gilt einmal
	if m := e.state(k, cid); len(m) != 3 {
		t.Fatalf("state has other fields: %v", m)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
}

func TestGetStateNeedsSubscribeKey(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	wantErr(t, e.do(req{method: "GET", path: statePath(cid, device)}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "GET", path: statePath(cid, device), key: k.Report[:]}), 401, "bad_signature")
	wantErr(t, e.do(req{method: "GET", path: statePath(cid, device), key: k.Subscribe[:], ts: e.clock.Now().Add(-6 * time.Minute)}), 401, "bad_signature")
	_, unknown := keysFor(7)
	wantErr(t, e.do(req{method: "GET", path: statePath(unknown, device), key: k.Subscribe[:]}), 404, "unknown_cluster")
}

// Zwei Geräte fragen in derselben Sekunde: beide bekommen eine Antwort (die
// Unterschrift deckt die Geräte-ID im Pfad ab).
func TestGetStateTwoDevicesSameSecond(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for _, dev := range []string{device, device2} {
		if w := e.do(req{method: "GET", path: statePath(cid, dev), key: k.Subscribe[:]}); w.Code != 200 {
			t.Fatalf("%s: %d %s", dev, w.Code, w.Body.String())
		}
	}
}

// Eine mitgeschnittene Lese-Anfrage wirkt nur einmal. Wer sie wiederholt,
// verbraucht nichts vom Lese-Kontingent des Clusters.
func TestGetStateReplayRejected(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	r := req{method: "GET", path: statePath(cid, device), key: k.Subscribe[:]}
	if w := e.do(r); w.Code != 200 {
		t.Fatalf("first read: %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < stateReadsPerHour+5; i++ {
		wantErr(t, e.do(r), 409, "replayed")
	}
	e.clock.Add(time.Second)
	if w := e.do(r); w.Code != 200 {
		t.Fatalf("read after replays: %d %s (replays used up the quota)", w.Code, w.Body.String())
	}
}

// Viele Lese-Anfragen füllen nicht die Tabelle, die Meldungen und Anmeldungen
// vor Wiederholung schützt: Der Agent kann weiter melden.
func TestStateReadsDoNotBlockReports(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for i := 0; i < 300; i++ {
		e.clock.Add(time.Second)
		if w := e.do(req{method: "GET", path: statePath(cid, device), key: k.Subscribe[:]}); w.Code != 200 {
			t.Fatalf("read %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	e.report(k, cid, replica, "green")
}

func TestGetStateRateLimited(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	r := req{method: "GET", path: statePath(cid, device), key: k.Subscribe[:]}
	for i := 0; i < stateReadsPerHour; i++ {
		e.clock.Add(time.Second)
		if w := e.do(r); w.Code != 200 {
			t.Fatalf("read %d: %d", i, w.Code)
		}
	}
	e.clock.Add(time.Second)
	w := e.do(r)
	wantErr(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// Das Lesen hat ein eigenes Kontingent: Anmelden geht weiter.
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: subBody(t, "production"), key: k.Subscribe[:]}))
}

func TestSubscribeStoresUnreachable(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := mustJSON(t, pushproto.Subscription{Platform: "ios", Token: token, Environment: "production", Red: true, Unreachable: true})
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]}))
	if l := e.subs(cid); len(l) != 1 || !l[0].Unreachable {
		t.Fatalf("stored %+v", l)
	}
}

// Eine ältere App schickt das Feld nicht: Der Schalter ist aus.
func TestSubscribeWithoutUnreachableIsFalse(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	body := []byte(`{"platform":"ios","token":"` + token + `","environment":"production","red":true,"yellow":false,"green":false,"details":false}`)
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: body, key: k.Subscribe[:]}))
	if l := e.subs(cid); len(l) != 1 || l[0].Unreachable {
		t.Fatalf("stored %+v", l)
	}
}

func TestSleepRoutesUnavailable(t *testing.T) {
	mux := http.NewServeMux()
	Unavailable(mux)
	_, cid := keysFor(1)
	for _, r := range [][2]string{{"PUT", sleepPath(cid, device)}, {"DELETE", sleepPath(cid, device)}, {"GET", statePath(cid, device)}} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(r[0], r[1], nil))
		wantErr(t, w, 503, "push_unavailable")
	}
}

// Der ganze Weg über die Routen: melden, Gerät mit Schalter anmelden,
// Schlafzeit setzen; dann Stille am Tag, Rückkehr, Abmeldung am Abend und ein
// Morgen ohne Aufwachen.
func TestSilenceThroughTheAPI(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "") // Mi 09.12.2026 10:00 UTC
	sub := mustJSON(t, pushproto.Subscription{Platform: "ios", Token: token, Environment: "production", Red: true, Green: true, Unreachable: true})
	wantOK(t, e.do(req{method: "PUT", path: subPath(cid, device), body: sub, key: k.Subscribe[:]}))
	wantOK(t, e.do(req{method: "PUT", path: sleepPath(cid, device), body: mustJSON(t, nights()), key: k.Subscribe[:]}))
	statuses := func() string {
		var out []string
		for _, c := range e.fake.Calls() {
			if c.Message.ClusterID != cid || c.Message.Details != "" {
				t.Fatalf("call = %+v", c)
			}
			out = append(out, c.Message.Status)
		}
		return strings.Join(out, ",")
	}
	step := func(d time.Duration, want string) {
		t.Helper()
		e.clock.Add(d)
		e.n.Tick(e.ctx)
		if got := statuses(); got != want {
			t.Fatalf("at %s: pushes %q, want %q", e.clock.Now().Format("Mon 15:04"), got, want)
		}
	}
	step(19*time.Minute, "")
	step(2*time.Minute, "unreachable")
	e.report(k, cid, replica, "green")
	step(2*time.Minute, "unreachable") // zwei Minuten grün, aber Sperrzeit des Geräts bis 10:26
	step(3*time.Minute, "unreachable,reachable")
	// Abends: letzte Meldung, dann Abmeldung des Agenten um 20:01.
	e.clock.Add(9*time.Hour + 35*time.Minute)
	e.report(k, cid, replica, "green")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "bye")
	if m := e.state(k, cid); m["signed_off"] != "2026-12-09T20:01:01Z" {
		t.Fatalf("state = %v", m)
	}
	step(5*time.Hour, "unreachable,reachable")
	step(6*time.Hour+17*time.Minute, "unreachable,reachable") // Do 07:18
	step(3*time.Minute, "unreachable,reachable,not_awake")
	e.report(k, cid, replica, "green")
	step(5*time.Minute, "unreachable,reachable,not_awake,reachable")
}
