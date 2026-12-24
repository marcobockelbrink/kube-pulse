package notify

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// noticeSub: Gerät mit Hinweis-Schwellen (kind, Stufe, kind, Stufe, …) und
// Details-Schalter, ohne Rot/Gelb/Grün.
func noticeSub(device, token string, min ...string) store.Subscription {
	m := map[string]string{}
	for i := 0; i+1 < len(min); i += 2 {
		m[min[i]] = min[i+1]
	}
	return store.Subscription{DeviceID: device, Token: token, Details: true, NoticeMin: m}
}

func nt(tag, level string) pushproto.Notice {
	return pushproto.Notice{Tag: tag, Level: level, D: "blob-" + tag}
}

// reportNotices meldet die Hinweise einer Art für eine Replika und ruft Tick.
func (e *env) reportNotices(replica, kind string, ns ...pushproto.Notice) {
	e.n.ReportNotices(cid, replica, map[string][]pushproto.Notice{kind: append([]pushproto.Notice{}, ns...)})
	e.n.Tick(e.ctx)
}

// msgs liefert alle Nachrichten mit Token, auch die zu Rot/Gelb/Grün.
func (e *env) msgs() []deliver.Call { return e.fake.Calls() }

func (e *env) wantMsgs(want ...deliver.Call) {
	e.t.Helper()
	got := e.msgs()
	if len(got) != len(want) {
		e.t.Fatalf("pushes =\n%+v\nwant\n%+v", got, want)
	}
	for i := range want {
		w := want[i]
		w.Platform = "ios"
		w.Message.ClusterID = cid
		if got[i] != w {
			e.t.Fatalf("push %d = %+v, want %+v (all: %+v)", i, got[i], w, got)
		}
	}
}

func newMsg(token, kind string, count int, level, blob string) deliver.Call {
	return deliver.Call{Token: token, Message: deliver.Message{Status: pushproto.PushNoticeNew, Kind: kind, Count: count, Level: level, Details: blob}}
}

func resolvedMsg(token, kind string, count int, level, blob string) deliver.Call {
	return deliver.Call{Token: token, Message: deliver.Message{Status: pushproto.PushNoticeResolved, Kind: kind, Count: count, Level: level, Details: blob}}
}

// tags liefert "tag=level" je gespeichertem Hinweis.
func tags(t *testing.T, ns []store.Notice, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range ns {
		out = append(out, n.Tag+"="+n.Level)
	}
	return out
}

func wantTags(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

func (e *env) wantOpen(kind string, want ...string) {
	e.t.Helper()
	ns, err := e.st.Notices(e.ctx, cid, kind)
	wantTags(e.t, "open "+kind, tags(e.t, ns, err), want...)
}

func (e *env) wantNotified(device, kind string, want ...string) {
	e.t.Helper()
	ns, err := e.st.NoticesNotified(e.ctx, cid, device, kind)
	wantTags(e.t, "notified "+device+" "+kind, tags(e.t, ns, err), want...)
}

func TestNoticeFirstReportOneSummary(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "medium"), nt("c", "critical"), nt("d", "low"))
	e.wantMsgs(newMsg("tok1", "cve", 3, "critical", ""))
	e.wantOpen("cve", "a=high", "b=medium", "c=critical", "d=low")
	e.wantNotified("d1", "cve", "a=high", "b=medium", "c=critical")
	if s := e.sub("d1"); !s.LastNoticePushAt.Equal(e.clock.Now()) || !s.LastPushAt.IsZero() {
		t.Fatalf("sub = %+v", s)
	}
	// Gleiche Menge noch einmal: nichts Neues.
	e.clock.Add(10 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "medium"), nt("c", "critical"), nt("d", "low"))
	e.wantMsgs(newMsg("tok1", "cve", 3, "critical", ""))
}

func TestNoticeNewSingle(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"), noticeSub("d2", "tok2", "cve", "medium"))
	e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"cve": {nt("a", "high")}})
	e.n.Tick(e.ctx)
	e.clock.Add(5 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.wantMsgs(
		newMsg("tok1", "cve", 1, "high", "blob-a"), newMsg("tok2", "cve", 1, "high", "blob-a"),
		newMsg("tok1", "cve", 1, "high", "blob-b"), newMsg("tok2", "cve", 1, "high", "blob-b"),
	)
	e.wantNotified("d1", "cve", "a=high", "b=high")
}

func TestNoticeNoDetailsNoBlob(t *testing.T) {
	sub := noticeSub("d1", "tok1", "cve", "medium")
	sub.Details = false
	e := newEnv(t, sub)
	e.reportNotices("r1", "cve", nt("a", "high"))
	e.clock.Add(5 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", ""), newMsg("tok1", "cve", 1, "high", ""))
}

func TestNoticeBelowThresholdSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "critical"))
	e.reportNotices("r1", "cve", nt("a", "high"))
	e.wantMsgs()
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve")
}

func TestNoticeNoMinNoPush(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"), noticeSub("d2", "tok2", "other", "x"))
	e.reportNotices("r1", "cve", nt("a", "critical"))
	e.wantMsgs()
	e.wantOpen("cve", "a=critical")
}

func TestNoticeReplicasUnion(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"cve": {nt("a", "high")}})
	e.n.ReportNotices(cid, "r2", map[string][]pushproto.Notice{"cve": {nt("a", "medium"), nt("b", "medium")}})
	e.n.Tick(e.ctx)
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""))
	e.wantOpen("cve", "a=high", "b=medium")

	// Nach der Schonfrist: r2 meldet a und b nicht mehr, r1 meldet a weiter →
	// a bleibt offen, nur b ist behoben.
	e.clock.Add(21 * time.Minute)
	e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"cve": {nt("a", "high")}})
	e.n.ReportNotices(cid, "r2", map[string][]pushproto.Notice{"cve": {}})
	e.n.Tick(e.ctx)
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""), resolvedMsg("tok1", "cve", 1, "medium", "blob-b"))
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve", "a=high")
}

func TestNoticeRestartOnlyAdds(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""))

	// Neustart: In der Schonfrist wird nur ergänzt, b bleibt gespeichert.
	e.clock.Add(5 * time.Minute)
	e.n = e.newNotifier()
	e.reportNotices("r1", "cve", nt("a", "high"), nt("c", "high"))
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""), newMsg("tok1", "cve", 1, "high", "blob-c"))
	e.wantOpen("cve", "a=high", "b=high", "c=high")
	e.wantNotified("d1", "cve", "a=high", "b=high", "c=high")

	// Nach der Schonfrist wird b entfernt und als behoben gemeldet.
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("c", "high"))
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""), newMsg("tok1", "cve", 1, "high", "blob-c"),
		resolvedMsg("tok1", "cve", 1, "high", "blob-b"))
	e.wantOpen("cve", "a=high", "c=high")
}

func TestNoticeResolvedOnlyToNotified(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"), noticeSub("d2", "tok2", "cve", "critical"))
	e.reportNotices("r1", "cve", nt("a", "high"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cve")
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-a"), resolvedMsg("tok1", "cve", 1, "high", "blob-a"))
	e.wantOpen("cve")
	e.wantNotified("d1", "cve")
}

func TestNoticeResolvedManySummary(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "critical"), nt("c", "medium"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cve", nt("c", "medium"))
	e.wantMsgs(newMsg("tok1", "cve", 3, "critical", ""), resolvedMsg("tok1", "cve", 2, "critical", ""))
	e.wantNotified("d1", "cve", "c=medium")
}

func TestNoticeWithdrawnSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.clock.Add(21 * time.Minute)
	w := nt("b", "high")
	w.Withdrawn = true
	e.reportNotices("r1", "cve", nt("a", "high"), w)
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""))
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve", "a=high")
}

func TestNoticeRaisedCrossesThreshold(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "high"))
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "medium"))
	// b steigt über die Schwelle: neu.
	e.clock.Add(6 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	// a fällt unter die Schwelle: still vermerkt.
	e.clock.Add(6 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "medium"), nt("b", "high"))
	e.wantNotified("d1", "cve", "a=medium", "b=high")
	// a steigt wieder über die Schwelle: neu.
	e.clock.Add(6 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-a"), newMsg("tok1", "cve", 1, "high", "blob-b"),
		newMsg("tok1", "cve", 1, "high", "blob-a"))
	e.wantNotified("d1", "cve", "a=high", "b=high")
}

func TestCVERescoreAboveThresholdSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "medium"))
	first := e.clock.Now()
	e.clock.Add(6 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "critical"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "medium", "blob-a"))
	e.wantOpen("cve", "a=critical")
	e.wantNotified("d1", "cve", "a=critical")
	if s := e.sub("d1"); !s.LastNoticePushAt.Equal(first) {
		t.Fatalf("LastNoticePushAt = %v, want %v (silent record must not restart the cooldown)", s.LastNoticePushAt, first)
	}
}

func TestNoticeCooldownSeparateFromStatus(t *testing.T) {
	sub := noticeSub("d1", "tok1", "cve", "medium")
	sub.Red = true
	e := newEnv(t, sub)
	e.n.Report(cid, "r1", Red, "", false)
	e.reportNotices("r1", "cve", nt("a", "high"))
	red := deliver.Call{Token: "tok1", Message: deliver.Message{Status: Red}}
	e.wantMsgs(red, newMsg("tok1", "cve", 1, "high", "blob-a"))

	// Innerhalb der Hinweis-Sperrzeit: nichts.
	e.clock.Add(time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.wantMsgs(red, newMsg("tok1", "cve", 1, "high", "blob-a"))
	// Danach kommt b auch ohne neuen Bericht.
	e.advance(4 * time.Minute)
	e.wantMsgs(red, newMsg("tok1", "cve", 1, "high", "blob-a"), newMsg("tok1", "cve", 1, "high", "blob-b"))
	if s := e.sub("d1"); s.LastNotified != Red {
		t.Fatalf("sub = %+v", s)
	}
}

func TestNoticeMoreThanThreeSummary(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "medium"))
	e.clock.Add(5 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "medium"), nt("b", "high"), nt("c", "medium"), nt("d", "critical"), nt("e", "medium"), nt("f", "low"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "medium", "blob-a"), newMsg("tok1", "cve", 4, "critical", ""))
	e.wantNotified("d1", "cve", "a=medium", "b=high", "c=medium", "d=critical", "e=medium")
}

func TestNoticeTwoOrThreeOnePerCooldown(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "medium"))
	e.clock.Add(5 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "medium"), nt("b", "high"), nt("c", "critical"))
	e.advance(time.Minute)
	e.advance(4 * time.Minute)
	e.advance(5 * time.Minute)
	// Höchste Stufe zuerst, je Sperrzeit eine.
	e.wantMsgs(newMsg("tok1", "cve", 1, "medium", "blob-a"),
		newMsg("tok1", "cve", 1, "critical", "blob-c"), newMsg("tok1", "cve", 1, "high", "blob-b"))
}

func TestNoticeKindsIndependent(t *testing.T) {
	pushproto.NoticeKinds["test"] = []string{"lo", "hi"}
	noticeRules["test"] = noticeRule{pushEveryRise: true}
	t.Cleanup(func() {
		delete(pushproto.NoticeKinds, "test")
		delete(noticeRules, "test")
	})
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium", "test", "lo"))
	e.reportNotices("r1", "cve", nt("a", "high"))

	// Nach der Schonfrist meldet r1 nur noch die Test-Art: Die cve-Menge
	// bleibt, wie sie ist (fehlendes Feld = keine Aussage).
	e.clock.Add(25 * time.Minute)
	e.reportNotices("r1", "test", nt("x", "lo"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-a"), newMsg("tok1", "test", 1, "lo", "blob-x"))
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve", "a=high")
	e.wantOpen("test", "x=lo")

	// Bei der Test-Art meldet jeder Aufstieg, auch oberhalb der Schwelle.
	e.clock.Add(5 * time.Minute)
	e.reportNotices("r1", "test", nt("x", "hi"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-a"), newMsg("tok1", "test", 1, "lo", "blob-x"),
		newMsg("tok1", "test", 1, "hi", "blob-x"))
	e.wantOpen("cve", "a=high")
}

// phantomStore liefert zusätzlich eine Anmeldung, die es im Store nicht
// (mehr) gibt, wie nach einer gleichzeitigen Abmeldung.
type phantomStore struct{ *store.Store }

func (p phantomStore) ListSubscriptions(ctx context.Context, clusterID string) ([]store.Subscription, error) {
	subs, err := p.Store.ListSubscriptions(ctx, clusterID)
	ghost := noticeSub("d0", "tok0", "cve", "medium")
	ghost.ClusterID, ghost.Platform = clusterID, "ios"
	return append([]store.Subscription{ghost}, subs...), err
}

func TestNoticeDeletedSubscriptionSkipped(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.n.cfg.Store = phantomStore{e.st}
	e.reportNotices("r1", "cve", nt("a", "high"))
	e.wantMsgs(newMsg("tok0", "cve", 1, "high", "blob-a"), newMsg("tok1", "cve", 1, "high", "blob-a"))
	e.wantNotified("d1", "cve", "a=high")
}

func TestNoticeLogsNoTagsOrBlobs(t *testing.T) {
	var buf strings.Builder
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.n.cfg.Log = slog.New(slog.NewTextHandler(&lockedWriter{w: &buf}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.n.cfg.Store = phantomStore{e.st}
	e.fake.FailToken("tok1", deliver.ErrUnavailable)
	e.reportNotices("r1", "cve", nt("secret-tag-1", "high"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cve")
	if strings.Contains(buf.String(), "secret-tag") || strings.Contains(buf.String(), "blob-") {
		t.Fatalf("log leaks notice data:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "subscription gone") {
		t.Fatalf("missing debug line for deleted subscription:\n%s", buf.String())
	}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func TestNoticeSingleWithoutRecords(t *testing.T) {
	t.Run("after all resolved", func(t *testing.T) {
		e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
		e.reportNotices("r1", "cve", nt("a", "high"))
		e.clock.Add(21 * time.Minute)
		e.reportNotices("r1", "cve")
		e.wantNotified("d1", "cve")
		e.clock.Add(5 * time.Minute)
		e.reportNotices("r1", "cve", nt("b", "high"))
		e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-a"), resolvedMsg("tok1", "cve", 1, "high", "blob-a"),
			newMsg("tok1", "cve", 1, "high", "blob-b"))
	})
	t.Run("many below threshold", func(t *testing.T) {
		e := newEnv(t, noticeSub("d1", "tok1", "cve", "critical"))
		e.reportNotices("r1", "cve", nt("a", "low"), nt("b", "medium"), nt("c", "high"))
		e.clock.Add(time.Minute)
		e.reportNotices("r1", "cve", nt("a", "low"), nt("b", "medium"), nt("c", "high"), nt("d", "critical"))
		e.wantMsgs(newMsg("tok1", "cve", 1, "critical", "blob-d"))
	})
}

func TestNoticeFirstEvaluationOnlySummary(t *testing.T) {
	// Nicht die erste Auswertung der Art und keine Vermerke: 2 neue gehen
	// einzeln raus, je Sperrzeit eine.
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "critical"))
	e.reportNotices("r1", "cve", nt("a", "high"))
	e.clock.Add(time.Minute)
	e.reportNotices("r1", "cve", nt("a", "critical"), nt("b", "critical"))
	e.advance(5 * time.Minute)
	e.wantMsgs(newMsg("tok1", "cve", 1, "critical", "blob-a"), newMsg("tok1", "cve", 1, "critical", "blob-b"))
}

func TestNoticeWithdrawnWithoutLevel(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	e.reportNotices("r1", "cve", nt("a", "high"), nt("b", "high"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cve", nt("a", "high"), pushproto.Notice{Tag: "b", Withdrawn: true})
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""))
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve", "a=high")
}

func TestNoticeWithdrawnTombstoneAcrossReplicas(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	both := func(r1, r2 []pushproto.Notice) {
		e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"cve": r1})
		e.n.ReportNotices(cid, "r2", map[string][]pushproto.Notice{"cve": r2})
		e.n.Tick(e.ctx)
	}
	ab := []pushproto.Notice{nt("a", "high"), nt("b", "high")}
	both(ab, ab)
	e.clock.Add(21 * time.Minute)
	w := nt("b", "high")
	w.Withdrawn = true
	both([]pushproto.Notice{nt("a", "high"), w}, ab)
	// r1 lässt b im nächsten Bericht weg, r2 (ältere Liste) meldet b weiter:
	// b bleibt zurückgezogen.
	e.clock.Add(time.Minute)
	both([]pushproto.Notice{nt("a", "high")}, ab)
	e.clock.Add(10 * time.Minute)
	both([]pushproto.Notice{nt("a", "high")}, ab)
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""))
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve", "a=high")
	// Nach einem Replika-Fenster ohne Rückzug zählt r2 wieder.
	e.clock.Add(11 * time.Minute)
	both([]pushproto.Notice{nt("a", "high")}, ab)
	e.wantMsgs(newMsg("tok1", "cve", 2, "high", ""), newMsg("tok1", "cve", 1, "high", "blob-b"))
}

// countingStore zählt die Hinweis-Abfragen an den Store.
type countingStore struct {
	*store.Store
	mu    sync.Mutex
	reads int
}

func (s *countingStore) Notices(ctx context.Context, clusterID, kind string) ([]store.Notice, error) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.Store.Notices(ctx, clusterID, kind)
}

func (s *countingStore) NoticesNotified(ctx context.Context, clusterID, deviceID, kind string) ([]store.Notice, error) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.Store.NoticesNotified(ctx, clusterID, deviceID, kind)
}

func (s *countingStore) take() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.reads
	s.reads = 0
	return n
}

// Verhalten: Ein Herzschlag mit unveränderter Menge (gleiche Tags und Stufen,
// nur neu versiegelte Kurztexte) löst keine Auswertung und keine
// Store-Abfrage aus. Eine neue Anmeldung (Wake) wertet trotzdem aus, eine
// geänderte Menge ebenso.
func TestUnchangedNoticeHeartbeatSkipsEvaluation(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "low"))
	cs := &countingStore{Store: e.st}
	e.n.cfg.Store = cs
	e.clock.Add(21 * time.Minute) // nach der Schonfrist
	e.reportNotices("r1", "cve", nt("aa", "high"))
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-aa"))
	e.advance(6 * time.Minute) // Sperrzeit vorbei, nichts offen
	cs.take()

	again := nt("aa", "high")
	again.D = "resealed"
	e.reportNotices("r1", "cve", again)
	if n := cs.take(); n != 0 {
		t.Fatalf("unchanged heartbeat: %d store reads, want 0", n)
	}

	e.n.Wake(cid)
	e.n.Tick(e.ctx)
	if n := cs.take(); n == 0 {
		t.Fatal("Wake did not re-evaluate the notices")
	}

	e.reportNotices("r1", "cve", again, nt("bb", "low"))
	if n := cs.take(); n == 0 {
		t.Fatal("changed set not evaluated")
	}
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-aa"), newMsg("tok1", "cve", 1, "low", "blob-bb"))
}

// Verhalten: Bei cert meldet jeder Aufstieg über der Schwelle neu (d30 → d7),
// bei einem Gerät mit höherer Schwelle erst das Erreichen dieser Schwelle.
func TestNoticeCertEveryRiseNotifies(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cert", "d30"), noticeSub("d2", "tok2", "cert", "d7"))
	e.reportNotices("r1", "cert", nt("a", "d30"))
	e.clock.Add(6 * time.Minute)
	e.reportNotices("r1", "cert", nt("a", "d7"))
	e.wantMsgs(newMsg("tok1", "cert", 1, "d30", "blob-a"), newMsg("tok1", "cert", 1, "d7", "blob-a"), newMsg("tok2", "cert", 1, "d7", "blob-a"))
	e.wantNotified("d1", "cert", "a=d7")
	e.wantNotified("d2", "cert", "a=d7")
}

func renewedNt(tag string) pushproto.Notice { return pushproto.Notice{Tag: tag, Renewed: true} }

// Verhalten (Ruling H): Bei cert wird nur auf eine ausdrückliche Erneuerung
// „erneuert“ gemeldet, genau einmal an ein benachrichtigtes Gerät.
func TestNoticeCertRenewedPushesResolvedOnce(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cert", "d30"), noticeSub("d2", "tok2", "cert", "d1"))
	e.reportNotices("r1", "cert", nt("a", "d7"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cert", renewedNt("a"))
	e.wantMsgs(newMsg("tok1", "cert", 1, "d7", "blob-a"), resolvedMsg("tok1", "cert", 1, "d7", "blob-a"))
	e.wantOpen("cert")
	e.wantNotified("d1", "cert")
	// weitere Berichte mit demselben renewed: keine zweite Nachricht
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cert", renewedNt("a"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cert")
	e.wantMsgs(newMsg("tok1", "cert", 1, "d7", "blob-a"), resolvedMsg("tok1", "cert", 1, "d7", "blob-a"))
}

// Verhalten (Ruling H): Ein Tag, der ohne renewed fehlt (Kappung, Neustart,
// Moduswechsel …), löst keine Nachricht aus, und der Vermerk bleibt, so dass
// die Rückkehr auf derselben Stufe nicht erneut meldet.
func TestNoticeCertVanishedWithoutRenewedIsSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cert", "d30"))
	e.reportNotices("r1", "cert", nt("a", "d7"), nt("b", "d7"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cert", nt("b", "d7"))
	e.wantMsgs(newMsg("tok1", "cert", 2, "d7", ""))
	e.wantNotified("d1", "cert", "a=d7", "b=d7")
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cert", nt("a", "d7"), nt("b", "d7"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "cert")
	e.wantMsgs(newMsg("tok1", "cert", 2, "d7", ""))
	e.wantNotified("d1", "cert", "a=d7", "b=d7")
}

// Verhalten (Ruling H): Ein renewed-Eintrag einer Art ohne ausdrückliche
// Auflösung (cve) wird ignoriert und zählt nie als offen, auch wenn er Stufe
// und Kurztext trägt.
func TestNoticeRenewedIgnoredForCVE(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cve", "medium"))
	bad := nt("x", "critical")
	bad.Renewed = true
	e.reportNotices("r1", "cve", nt("a", "high"), bad)
	e.wantMsgs(newMsg("tok1", "cve", 1, "high", "blob-a"))
	e.wantOpen("cve", "a=high")
	e.wantNotified("d1", "cve", "a=high")
}

// Verhalten (Ruling H): Meldet eine Replika einen Tag als erneuert, ist er
// nicht mehr offen, auch wenn eine andere (ältere Liste) ihn noch führt.
func TestNoticeCertRenewedAcrossReplicas(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cert", "d30"))
	both := func(r1, r2 []pushproto.Notice) {
		e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"cert": r1})
		e.n.ReportNotices(cid, "r2", map[string][]pushproto.Notice{"cert": r2})
		e.n.Tick(e.ctx)
	}
	a := []pushproto.Notice{nt("a", "d7")}
	both(a, a)
	e.clock.Add(21 * time.Minute)
	both([]pushproto.Notice{renewedNt("a")}, a)
	e.wantMsgs(newMsg("tok1", "cert", 1, "d7", "blob-a"), resolvedMsg("tok1", "cert", 1, "d7", "blob-a"))
	e.wantOpen("cert")
}

// Ruling H: Auch ein zurückgezogener cert-Tag behält den Gerätevermerk; kommt
// das Zertifikat mit derselben Stufe zurück, gibt es keine zweite Mitteilung.
func TestNoticeCertWithdrawnKeepsNotified(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "cert", "d30"))
	e.reportNotices("r1", "cert", nt("a", "d7"))
	e.wantMsgs(newMsg("tok1", "cert", 1, "d7", "blob-a"))
	e.clock.Add(21 * time.Minute)
	w := nt("a", "")
	w.Withdrawn, w.Level, w.D = true, "", ""
	e.reportNotices("r1", "cert", w)
	e.wantNotified("d1", "cert", "a=d7")
	e.clock.Add(25 * time.Hour)
	e.reportNotices("r1", "cert", nt("a", "d7"))
	e.wantMsgs(newMsg("tok1", "cert", 1, "d7", "blob-a")) // nur die erste
	e.wantNotified("d1", "cert", "a=d7")
}

// Verhalten (Art node): Zwei Replikas melden denselben Tag, daraus wird eine
// Mitteilung; ohne Kurztext-Verlust und ohne „behoben“ später.
func TestNoticeNodeTwoReplicasOneMessage(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "node", "lost"))
	n := []pushproto.Notice{nt("a", "lost")}
	e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"node": n})
	e.n.ReportNotices(cid, "r2", map[string][]pushproto.Notice{"node": n})
	e.n.Tick(e.ctx)
	e.wantMsgs(newMsg("tok1", "node", 1, "lost", "blob-a"))
	e.wantOpen("node", "a=lost")
}

// Verhalten (Art node): Vier auf einmal ergeben eine Sammelmitteilung.
func TestNoticeNodeFourAtOnceSummary(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "node", "lost"))
	e.reportNotices("r1", "node", nt("a", "lost"), nt("b", "lost"), nt("c", "lost"), nt("d", "lost"))
	e.wantMsgs(newMsg("tok1", "node", 4, "lost", ""))
}

// Verhalten (Art node, explicitResolve): Fällt der Tag weg, kommt nie eine
// „behoben“-Mitteilung, und der Vermerk beim Gerät bleibt.
func TestNoticeNodeVanishedIsSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "node", "lost"))
	e.reportNotices("r1", "node", nt("a", "lost"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "node")
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "node")
	e.wantMsgs(newMsg("tok1", "node", 1, "lost", "blob-a"))
	e.wantNotified("d1", "node", "a=lost")
}

// Verhalten (Art node): Ein zurückgezogener Tag (nach 24 h) ist still und
// meldet nichts; kommt er mit derselben Stufe zurück, gibt es keine zweite
// Mitteilung.
func TestNoticeNodeWithdrawnSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "node", "lost"))
	e.reportNotices("r1", "node", nt("a", "lost"))
	e.clock.Add(21 * time.Minute)
	w := pushproto.Notice{Tag: "a", Withdrawn: true}
	e.reportNotices("r1", "node", w)
	e.wantMsgs(newMsg("tok1", "node", 1, "lost", "blob-a"))
	e.wantNotified("d1", "node", "a=lost")
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "node", nt("a", "lost"))
	e.wantMsgs(newMsg("tok1", "node", 1, "lost", "blob-a"))
}

// Verhalten (Art node): Es gibt nur die Stufe lost; wiederholte Berichte
// desselben Tags lösen keine zweite Mitteilung aus.
func TestNoticeNodeNoRiseNoSecondPush(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "node", "lost"))
	e.reportNotices("r1", "node", nt("a", "lost"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "node", nt("a", "lost"))
	e.wantMsgs(newMsg("tok1", "node", 1, "lost", "blob-a"))
}

// Verhalten (Art support): Jeder Zeitpunkt hat einen eigenen Tag und meldet
// genau einmal; der frühere Tag fällt dabei still weg.
func TestNoticeSupportStepsPushOncePerTag(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "support", "due"))
	var want []deliver.Call
	for _, tag := range []string{"t60", "t14", "tend"} {
		want = append(want, newMsg("tok1", "support", 1, "due", "blob-"+tag))
		for range 3 {
			e.reportNotices("r1", "support", nt(tag, "due"))
			e.wantMsgs(want...)
			e.clock.Add(21 * time.Minute)
		}
	}
	e.wantOpen("support", "tend=due")
}

// Verhalten (Art support): Nach dem Update des Clusters ist der Hinweis still
// weg; auch nach einem Rückschritt auf die alte Version meldet er nicht erneut.
func TestNoticeSupportGoneIsSilent(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "support", "due"))
	e.reportNotices("r1", "support", nt("t60", "due"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "support")
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "support")
	e.wantOpen("support")
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "support", nt("t60", "due"))
	e.wantMsgs(newMsg("tok1", "support", 1, "due", "blob-t60"))
}

// Verhalten (Art support): Gehen die Uhren zweier Replikas verschieden, melden
// sie am Wechsel kurz beide Zeitpunkte. Wer den früheren schon hat, bekommt nur
// den neuen, einzeln und mit Kurztext.
func TestNoticeSupportReplicasStraddleSwitch(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "support", "due"))
	e.reportNotices("r1", "support", nt("t60", "due"))
	e.clock.Add(21 * time.Minute)
	e.reportNotices("r1", "support", nt("t60", "due"))
	e.reportNotices("r2", "support", nt("t14", "due"))
	e.clock.Add(6 * time.Minute)
	e.reportNotices("r1", "support", nt("t60", "due"))
	e.reportNotices("r1", "support", nt("t14", "due"))
	e.wantMsgs(newMsg("tok1", "support", 1, "due", "blob-t60"), newMsg("tok1", "support", 1, "due", "blob-t14"))
}

// Verhalten (Art support): Auch über einen Neustart des Relays am Wechsel
// hinweg bekommt ein Gerät nur, was es noch nicht hat, einzeln mit Kurztext.
func TestNoticeSupportRestartAtSwitch(t *testing.T) {
	e := newEnv(t, noticeSub("d1", "tok1", "support", "due"))
	e.reportNotices("r1", "support", nt("t60", "due"))
	e.clock.Add(21 * time.Minute)
	e.n = e.newNotifier()
	e.n.ReportNotices(cid, "r1", map[string][]pushproto.Notice{"support": {nt("t60", "due")}})
	e.reportNotices("r2", "support", nt("t14", "due"))
	e.wantMsgs(newMsg("tok1", "support", 1, "due", "blob-t60"), newMsg("tok1", "support", 1, "due", "blob-t14"))
}
