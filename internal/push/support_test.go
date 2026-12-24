package push

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

var supportEnds = time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC)

// supportPulse is a pulse of a cluster with version raw whose support ends on
// ends (zero: the release list does not have the version).
func supportPulse(raw string, ends time.Time) pulse.Pulse {
	_, managed, _ := cve.CoreVersion(raw)
	return pulse.Pulse{Status: pulse.StatusGreen, ClusterInfo: pulse.ClusterInfo{
		APIServer: raw, SupportEnds: ends, Managed: managed, ListTime: time.Unix(1, 0)}}
}

func supportAt(at string) NoticeSource {
	return supportNotices(nil, func() time.Time {
		now, err := time.Parse(time.RFC3339, at)
		if err != nil {
			panic(err)
		}
		return now
	})
}

func supportTag(key string) string { return pushproto.NoticeTag(testKeys.Detail, "support", key) }

// Verhalten: 60 und 14 Tage vorher und nach dem letzten Tag, der noch ganz als
// unterstützt zählt; jeder Wechsel erst ab 08:00 UTC, nie mitten in der Nacht.
func TestSupportStep(t *testing.T) {
	for at, want := range map[string]string{
		"2026-12-29T12:00:00Z": "",
		"2026-12-30T07:59:59Z": "",
		"2026-12-30T08:00:00Z": "60",
		"2027-02-14T07:59:59Z": "60",
		"2027-02-14T08:00:00Z": "14",
		"2027-02-28T23:59:59Z": "14",
		"2027-03-01T07:59:59Z": "14",
		"2027-03-01T08:00:00Z": "end",
		"2028-01-01T00:00:00Z": "end",
		// dieselben Zeitpunkte in einer anderen Zeitzone
		"2026-12-30T09:59:59+02:00": "",
		"2026-12-30T10:00:00+02:00": "60",
	} {
		now, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		if got := supportStep(supportEnds, now); got != want {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
}

// Verhalten: Gemeldet wird nur der aktuelle Zeitpunkt, mit eigenem Tag, ohne
// ihn in der Stufe zu nennen; der Kurztext trägt Nebenversion und letzten Tag.
func TestSupportNoticePerStep(t *testing.T) {
	for at, key := range map[string]string{
		"2027-01-10T12:00:00Z": "1.35/60", "2027-02-20T12:00:00Z": "1.35/14", "2027-04-01T12:00:00Z": "1.35/end",
	} {
		list, ok, err := supportAt(at).Build(supportPulse("v1.35.4", supportEnds), testKeys, "cl")
		if err != nil || !ok || len(list) != 1 {
			t.Fatalf("%s: %+v %v %v", at, list, ok, err)
		}
		n := list[0]
		if n.Tag != supportTag(key) || n.Level != "due" || n.Withdrawn || n.Renewed {
			t.Errorf("%s: %+v, want the tag of %s", at, n, key)
		}
		plain, err := pushproto.OpenNotice(testKeys.Detail, "cl", "support", n.D)
		if err != nil || string(plain) != `{"v":"1.35","e":"2027-02-28"}` {
			t.Errorf("%s: short text %s, %v", at, plain, err)
		}
	}
}

// Verhalten: Ein Patch-Update und ein verschobenes Support-Ende ändern den Tag
// nicht, es bleibt bei der einen Mitteilung.
func TestSupportTagStaysTheSame(t *testing.T) {
	for _, p := range []pulse.Pulse{supportPulse("v1.35.12", supportEnds), supportPulse("v1.35.4", supportEnds.AddDate(0, 0, 5))} {
		list, ok, err := supportAt("2027-01-10T12:00:00Z").Build(p, testKeys, "cl")
		if err != nil || !ok || len(list) != 1 || list[0].Tag != supportTag("1.35/60") {
			t.Errorf("%+v: %+v %v %v", p.ClusterInfo, list, ok, err)
		}
	}
}

// Verhalten: „Nichts offen“ (leere Liste) und „keine Aussage“ (Art fehlt) sind
// verschieden: Nur beim ersten vergisst der Relay den offenen Hinweis.
func TestSupportStatement(t *testing.T) {
	noList := func(p pulse.Pulse) pulse.Pulse { p.ClusterInfo.ListTime = time.Time{}; return p }
	for name, c := range map[string]struct {
		p  pulse.Pulse
		ok bool
	}{
		"long supported":         {supportPulse("v1.36.1", supportEnds.AddDate(0, 4, 0)), true},
		"provider version":       {supportPulse("v1.35.4-gke.1200", supportEnds), true},
		"k3s without list":       {noList(supportPulse("v1.35.4+k3s1", time.Time{})), true},
		"no version":             {supportPulse("", time.Time{}), false},
		"unreadable version":     {supportPulse("unknown", time.Time{}), false},
		"no list":                {noList(supportPulse("v1.35.4", time.Time{})), false},
		"version not in list":    {supportPulse("v1.99.0", time.Time{}), false},
		"nothing known (old ag)": {pulse.Pulse{}, false},
	} {
		src := supportAt("2027-01-10T12:00:00Z")
		list, ok, err := src.Build(c.p, testKeys, "cl")
		if err != nil || ok != c.ok || len(list) != 0 {
			t.Errorf("%s: %+v ok=%v err=%v, want ok=%v and no notice", name, list, ok, err, c.ok)
		}
		// Im Bericht steht eine leere Liste, nicht null.
		if b, _ := json.Marshal(list); c.ok && string(b) != "[]" {
			t.Errorf("%s: list = %s, want []", name, b)
		}
		if _, fpOK := src.Fingerprint(c.p, testKeys); fpOK != c.ok {
			t.Errorf("%s: fingerprint ok=%v, want %v", name, fpOK, c.ok)
		}
	}
}

// Verhalten: Allein durch die Zeit entsteht ein neuer Bericht, sonst käme der
// Hinweis erst mit dem nächsten Herzschlag; der Patch löst keinen aus.
func TestSupportFingerprintChangesWithTime(t *testing.T) {
	fp := func(at, raw string) string {
		s, _ := supportAt(at).Fingerprint(supportPulse(raw, supportEnds), testKeys)
		return s
	}
	before, at60, later, at14 := fp("2026-12-30T07:59:00Z", "v1.35.4"), fp("2026-12-30T08:00:00Z", "v1.35.4"),
		fp("2027-01-20T08:00:00Z", "v1.35.12"), fp("2027-02-14T08:00:00Z", "v1.35.4")
	if before == at60 || at60 != later || later == at14 {
		t.Errorf("fingerprints: %q %q %q %q", before, at60, later, at14)
	}
}

// Verhalten: Lässt sich der Kurztext nicht verschlüsseln, fehlt die Art.
func TestSupportSealFailureOmitsKind(t *testing.T) {
	orig := sealSupport
	t.Cleanup(func() { sealSupport = orig })
	sealSupport = func([32]byte, string, pushproto.SupportDetails) (string, error) { return "", errors.New("no") }
	if list, ok, err := supportAt("2027-01-10T12:00:00Z").Build(supportPulse("v1.35.4", supportEnds), testKeys, "cl"); ok || err != nil || list != nil {
		t.Errorf("%+v %v %v", list, ok, err)
	}
}

// Verhalten: Der Standard-Reporter meldet die Art, und weder Version noch
// Datum noch Zeitpunkt stehen lesbar im Bericht.
func TestSupportReportHasNoPlainVersion(t *testing.T) {
	r := NewReporter(ReporterConfig{ClusterID: "x", Keys: testKeys,
		Now: func() time.Time { return time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC) }})
	got := r.buildNotices(supportPulse("v1.35.4", supportEnds))
	if len(got["support"]) != 1 {
		t.Fatalf("notices = %+v", got)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	// Kein Zufallstreffer möglich: Hex und Base64 haben weder „.“ noch „-“.
	for _, plain := range []string{"1.35", "2027-02-28"} {
		if strings.Contains(string(b), plain) {
			t.Errorf("%s in plain text: %s", plain, b)
		}
	}
	if n := got["support"][0]; n.Level != "due" {
		t.Errorf("level %q tells more than the kind", n.Level)
	}
}

// Verhalten: Kennt der Relay die Art nicht und lehnt ab, fällt nur sie weg.
func TestReporterDropsSupportFirst(t *testing.T) {
	r := newRelay(t, func(_ int, w http.ResponseWriter, g got) {
		if _, ok := g.report.Notices["support"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.Now = func() time.Time { return time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC) }
	})
	p := withCVE(pl(pulse.StatusGreen), pulse.CVEOK, cveFinding("CVE-1", cve.High))
	p.ClusterInfo = supportPulse("v1.35.4", supportEnds).ClusterInfo
	p.NodesSynced = true
	p.Certs.Complete = true
	rep.Observe(p)
	first, second := r.next(t), r.next(t)
	if len(first.report.Notices["support"]) != 1 {
		t.Fatalf("first report: %s", first.body)
	}
	_, support := second.report.Notices["support"]
	_, node := second.report.Notices["node"]
	_, cert := second.report.Notices["cert"]
	if support || !node || !cert || len(second.report.Notices["cve"]) != 1 {
		t.Fatalf("re-send must drop support only: %s", second.body)
	}
	if strings.Contains(string(first.body), "2027-02-28") {
		t.Fatalf("date in plain text: %s", first.body)
	}
}

// Verhalten: Beginnt ein neuer Zeitpunkt, geht mit dem nächsten Puls gleich ein
// Bericht raus, auch wenn sich im Cluster nichts geändert hat.
func TestReporterSendsWhenSupportStepBegins(t *testing.T) {
	r := newRelay(t, nil)
	var now atomic.Int64
	now.Store(time.Date(2026, 12, 30, 7, 59, 0, 0, time.UTC).Unix())
	rep, _ := startReporter(t, r, func(c *ReporterConfig) {
		c.Now = func() time.Time { return time.Unix(now.Load(), 0) }
		c.Heartbeat = time.Hour
	})
	p := supportPulse("v1.35.4", supportEnds)
	rep.Observe(p)
	if g := r.next(t); len(g.report.Notices["support"]) != 0 {
		t.Fatalf("too early: %s", g.body)
	}
	now.Add(60)
	rep.Observe(p)
	if g := r.next(t); len(g.report.Notices["support"]) != 1 {
		t.Fatalf("no notice at 08:00 UTC: %s", g.body)
	}
}
