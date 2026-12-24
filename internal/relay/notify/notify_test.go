package notify

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const cid = "0123456789abcdef0123456789abcdef"

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	fake  *deliver.Fake
	clock *clock
	n     *Notifier
}

func newEnv(t *testing.T, subs ...store.Subscription) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	if err := st.CreateCluster(ctx, store.Cluster{ID: cid, ReportKey: []byte("r"), SubscribeKey: []byte("s"), LastReport: c.Now()}, 10); err != nil {
		t.Fatal(err)
	}
	for _, s := range subs {
		s.ClusterID, s.Platform = cid, "ios"
		if err := st.PutSubscription(ctx, s, 50); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t, ctx: ctx, st: st, fake: &deliver.Fake{}, clock: c}
	e.n = e.newNotifier()
	return e
}

func (e *env) newNotifier() *Notifier {
	return New(Config{
		Store: e.st, Sender: e.fake, Now: e.clock.Now,
		ReplicaWindow: 20 * time.Minute, GreenDelay: 2 * time.Minute, Cooldown: 5 * time.Minute,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// report meldet und wertet sofort aus (wie Run nach dem Wecken).
func (e *env) report(replica, status, details string) {
	e.n.Report(cid, replica, status, details, false)
	e.n.Tick(e.ctx)
}

// advance stellt die Uhr vor und ruft Tick.
func (e *env) advance(d time.Duration) {
	e.clock.Add(d)
	e.n.Tick(e.ctx)
}

type sent struct{ token, status, details string }

func (e *env) sent() []sent {
	e.t.Helper()
	var out []sent
	for _, c := range e.fake.Calls() {
		if c.Message.ClusterID != cid {
			e.t.Fatalf("cid = %q", c.Message.ClusterID)
		}
		out = append(out, sent{c.Token, c.Message.Status, c.Message.Details})
	}
	return out
}

func (e *env) wantStatuses(want ...string) {
	e.t.Helper()
	got := e.sent()
	if len(got) != len(want) {
		e.t.Fatalf("pushes = %+v, want statuses %v", got, want)
	}
	for i := range want {
		if got[i].status != want[i] {
			e.t.Fatalf("pushes = %+v, want statuses %v", got, want)
		}
	}
}

func (e *env) sub(device string) store.Subscription {
	e.t.Helper()
	subs, err := e.st.ListSubscriptions(e.ctx, cid)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range subs {
		if s.DeviceID == device {
			return s
		}
	}
	e.t.Fatalf("no subscription %s", device)
	return store.Subscription{}
}

func all(device, token string) store.Subscription {
	return store.Subscription{DeviceID: device, Token: token, Red: true, Yellow: true, Green: true}
}

func TestRedNotifiesImmediately(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.report("r1", "red", "")
	e.wantStatuses("red")
	if s := e.sub("d1"); s.LastNotified != "red" || !s.LastPushAt.Equal(e.clock.Now()) {
		t.Fatalf("sub = %+v", s)
	}
	e.report("r1", "red", "")
	e.advance(time.Hour)
	e.wantStatuses("red")
}

func TestYellowOnlyWithSwitch(t *testing.T) {
	e := newEnv(t,
		store.Subscription{DeviceID: "d1", Token: "tok1", Red: true},
		store.Subscription{DeviceID: "d2", Token: "tok2", Red: true, Yellow: true})
	e.report("r1", "yellow", "")
	got := e.sent()
	if len(got) != 1 || got[0].token != "tok2" || got[0].status != "yellow" {
		t.Fatalf("pushes = %+v, want one yellow to tok2", got)
	}
	if s := e.sub("d1"); s.LastNotified != "yellow" || !s.LastPushAt.IsZero() {
		t.Fatalf("d1 should be recorded silently: %+v", s)
	}
}

func TestGreenAfterTwoMinutesOnlyIfRedWasSent(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	// Von Anfang an grün: nie Rot/Gelb gemeldet → kein Grün.
	e.report("r1", "green", "")
	e.advance(10 * time.Minute)
	e.wantStatuses()

	e.report("r1", "red", "")
	e.wantStatuses("red")
	e.advance(10 * time.Minute) // Sperrzeit vorbei
	e.report("r1", "green", "")
	e.advance(time.Minute + 59*time.Second)
	e.wantStatuses("red")
	e.advance(time.Second)
	e.wantStatuses("red", "green")
	e.advance(10 * time.Minute)
	e.wantStatuses("red", "green")
}

func TestGreenTimerCancelledByRed(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.report("r1", "red", "")
	e.advance(6 * time.Minute)
	e.report("r1", "green", "")
	e.advance(time.Minute)
	e.report("r1", "red", "") // Grün-Uhr bricht ab
	e.advance(30 * time.Second)
	e.report("r1", "green", "") // Grün-Uhr beginnt neu
	e.advance(time.Minute)
	e.wantStatuses("red") // erst 1 min durchgehend grün
	e.advance(time.Minute)
	e.wantStatuses("red", "green")
}

func TestCooldownCatchesUpWithLatest(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.report("r1", "red", "")
	e.advance(time.Minute)
	e.report("r1", "yellow", "")
	e.advance(3*time.Minute + 59*time.Second)
	e.wantStatuses("red")
	e.advance(time.Second) // 5 min nach dem Rot-Push
	e.wantStatuses("red", "yellow")
	e.advance(time.Hour)
	e.wantStatuses("red", "yellow")
}

func TestTwoReplicasWorstWins(t *testing.T) {
	e := newEnv(t, store.Subscription{DeviceID: "d1", Token: "tok1", Red: true, Yellow: true, Green: true, Details: true})
	e.report("r1", "yellow", "Y")
	e.report("r2", "red", "R")
	e.advance(10 * time.Second)
	e.report("r1", "yellow", "Y2") // Gelb ist besser als Rot: Rot bleibt wirksam
	got := e.sent()
	if len(got) != 1 || got[0].status != "yellow" || got[0].details != "Y" {
		t.Fatalf("pushes = %+v, want first yellow (r1 came first)", got)
	}
	e.advance(5 * time.Minute) // Sperrzeit nach dem Gelb-Push vorbei
	got = e.sent()
	if len(got) != 2 || got[1].status != "red" || got[1].details != "R" {
		t.Fatalf("pushes = %+v, want red with details of the red replica", got)
	}
	e.report("r2", "green", "") // wirksam jetzt gelb
	e.advance(5 * time.Minute)
	got = e.sent()
	if len(got) != 3 || got[2].status != "yellow" || got[2].details != "Y2" {
		t.Fatalf("pushes = %+v, want yellow with newest yellow details", got)
	}
}

func TestFlappingReplicasSendOnce(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	// Zwei Replikas im Wechsel alle 30 s: r1 rot, r2 grün, 10 min lang.
	for i := 0; i < 20; i++ {
		if i%2 == 0 {
			e.report("r1", "red", "")
		} else {
			e.report("r2", "green", "")
		}
		e.advance(30 * time.Second)
	}
	e.wantStatuses("red")
	lastRed := e.clock.Now().Add(-time.Minute) // letzte rote Meldung bei i=18
	// Ab jetzt nur noch r2 grün, alle 30 s.
	for e.clock.Now().Before(lastRed.Add(22*time.Minute - 15*time.Second)) {
		e.report("r2", "green", "")
		e.advance(15 * time.Second)
	}
	e.wantStatuses("red")
	for e.clock.Now().Before(lastRed.Add(23 * time.Minute)) {
		e.report("r2", "green", "")
		e.advance(15 * time.Second)
	}
	e.wantStatuses("red", "green")
}

func TestReplicaExpiresAfterWindow(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.report("r1", "red", "")
	e.report("r2", "green", "")
	e.advance(19 * time.Minute)
	e.report("r2", "green", "")
	e.advance(time.Minute) // r1 genau 20 min alt: noch im Fenster
	e.wantStatuses("red")
	e.advance(time.Second) // r1 fällt heraus → grün, Grün-Uhr läuft
	e.advance(2*time.Minute - time.Second)
	e.wantStatuses("red")
	e.advance(time.Second)
	e.wantStatuses("red", "green")

	// Meldet niemand mehr, vergisst der Notifier den Cluster.
	e.advance(time.Hour)
	e.n.mu.Lock()
	n := len(e.n.clusters)
	e.n.mu.Unlock()
	if n != 0 {
		t.Fatalf("clusters in memory = %d, want 0", n)
	}
	e.wantStatuses("red", "green")
}

func TestNoDuplicateAfterRestart(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	if err := e.st.MarkNotified(e.ctx, cid, "d1", "red", e.clock.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.n = e.newNotifier()
	e.report("r1", "red", "")
	e.advance(time.Hour)
	e.wantStatuses()
}

func TestBadTokenDeletesSubscription(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"), all("d2", "tok2"))
	e.fake.FailToken("tok1", deliver.ErrBadToken)
	e.report("r1", "red", "")
	subs, err := e.st.ListSubscriptions(e.ctx, cid)
	if err != nil || len(subs) != 1 || subs[0].DeviceID != "d2" {
		t.Fatalf("subs = %+v, %v; want only d2", subs, err)
	}
}

func TestDetailsOnlyForDetailSubscribers(t *testing.T) {
	e := newEnv(t,
		store.Subscription{DeviceID: "d1", Token: "tok1", Red: true, Details: true},
		store.Subscription{DeviceID: "d2", Token: "tok2", Red: true})
	e.report("r1", "red", "secret-blob")
	got := e.sent()
	if len(got) != 2 {
		t.Fatalf("pushes = %+v", got)
	}
	for _, s := range got {
		want := ""
		if s.token == "tok1" {
			want = "secret-blob"
		}
		if s.details != want {
			t.Fatalf("%s: details = %q, want %q", s.token, s.details, want)
		}
	}
}

func TestSilentRecordDoesNotStartCooldown(t *testing.T) {
	e := newEnv(t, store.Subscription{DeviceID: "d1", Token: "tok1", Yellow: true})
	e.report("r1", "red", "")
	e.wantStatuses()
	if s := e.sub("d1"); s.LastNotified != "red" || !s.LastPushAt.IsZero() {
		t.Fatalf("sub = %+v, want red recorded silently", s)
	}
	e.advance(time.Minute)
	e.report("r1", "yellow", "")
	e.wantStatuses("yellow")
}

func TestQuickFlapDoesNotRepush(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.report("r1", "red", "")
	e.advance(10 * time.Minute)
	e.report("r1", "green", "")
	e.advance(time.Minute)
	e.report("r1", "red", "")
	e.advance(time.Hour)
	e.wantStatuses("red")
}

func TestUnavailableRetriedOnTick(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.fake.FailToken("tok1", deliver.ErrUnavailable)
	e.report("r1", "red", "")
	if s := e.sub("d1"); s.LastNotified != "" {
		t.Fatalf("marked despite failure: %+v", s)
	}
	e.fake.FailToken("tok1", nil)
	e.advance(15 * time.Second)
	e.wantStatuses("red", "red")
	if s := e.sub("d1"); s.LastNotified != "red" {
		t.Fatalf("not marked after retry: %+v", s)
	}
	e.advance(15 * time.Second)
	e.wantStatuses("red", "red")
}

func TestRejectedMarksNotified(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.fake.FailToken("tok1", deliver.ErrRejected)
	e.report("r1", "red", "")
	e.advance(time.Minute)
	e.wantStatuses("red")
	if s := e.sub("d1"); s.LastNotified != "red" {
		t.Fatalf("sub = %+v", s)
	}
}

func TestUnknownStatusIgnored(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	e.report("r1", "purple", "")
	e.report("r1", "", "")
	e.advance(time.Minute)
	e.wantStatuses()
	e.n.mu.Lock()
	n := len(e.n.clusters)
	e.n.mu.Unlock()
	if n != 0 {
		t.Fatalf("clusters in memory = %d, want 0", n)
	}
}

// signalSender meldet jede Sendung über einen Kanal.
type signalSender struct {
	deliver.Fake
	ch chan struct{}
}

func (s *signalSender) Send(ctx context.Context, platform, token string, m deliver.Message) error {
	err := s.Fake.Send(ctx, platform, token, m)
	s.ch <- struct{}{}
	return err
}

func TestRunEvaluatesAfterReport(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	snd := &signalSender{ch: make(chan struct{}, 1)}
	n := New(Config{Store: e.st, Sender: snd, Now: e.clock.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	n.Report(cid, "r1", "red", "", false)
	select {
	case <-snd.ch:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not push after Report")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
}

// Neue Anmeldung bei schon rotem Cluster: Wake reicht, um ohne weitere
// Meldung zu pushen.
func TestWakeAfterSubscribe(t *testing.T) {
	e := newEnv(t)
	e.report("r1", Red, "")
	if n := len(e.fake.Calls()); n != 0 {
		t.Fatalf("pushed without subscriber: %d", n)
	}
	if err := e.st.PutSubscription(e.ctx, store.Subscription{ClusterID: cid, DeviceID: "d1", Platform: "ios", Token: "aa", Red: true}, 50); err != nil {
		t.Fatal(err)
	}
	e.n.Tick(e.ctx)
	if n := len(e.fake.Calls()); n != 0 {
		t.Fatalf("pushed without wake: %d", n)
	}
	e.n.Wake(cid)
	e.n.Wake("ffffffffffffffffffffffffffffffff") // unbekannt: nichts
	e.n.Tick(e.ctx)
	if n := len(e.fake.Calls()); n != 1 {
		t.Fatalf("calls after wake = %d, want 1", n)
	}
}

// Verhalten: „wieder grün“ geht nur an Geräte, denen vorher Rot oder Gelb
// tatsächlich gepusht wurde – ein still vermerktes Gelb (Schalter aus) zählt nicht.
func TestGreenNotSentAfterSilentYellow(t *testing.T) {
	e := newEnv(t, store.Subscription{DeviceID: "d1", Token: "tok1", Red: true, Green: true})
	e.report("r1", "yellow", "")
	e.wantStatuses()
	e.report("r1", "green", "")
	e.advance(2 * time.Minute)
	e.advance(10 * time.Minute)
	e.wantStatuses()

	// Ein gepushtes Rot macht das spätere Grün wieder fällig.
	e.report("r1", "red", "")
	e.wantStatuses("red")
	e.advance(10 * time.Minute)
	e.report("r1", "green", "")
	e.advance(2 * time.Minute)
	e.wantStatuses("red", "green")
}

// Verhalten: Ein still vermerktes Grün (Schalter aus) setzt den gepushten
// Stand zurück; ein späteres Grün nach stillem Gelb geht nicht noch einmal raus.
func TestSilentGreenResetsPushedState(t *testing.T) {
	e := newEnv(t, store.Subscription{DeviceID: "d1", Token: "tok1", Red: true})
	e.report("r1", "red", "")
	e.wantStatuses("red")
	e.advance(10 * time.Minute)
	e.report("r1", "green", "")
	e.advance(2 * time.Minute)
	e.wantStatuses("red")
	if s := e.sub("d1"); s.LastNotified != "green" || s.LastPushed != "" {
		t.Fatalf("sub = %+v, want green recorded and pushed state reset", s)
	}
	// Grün jetzt an, Gelb aus: stilles Gelb, dann Grün – kein Push.
	if err := e.st.PutSubscription(e.ctx, store.Subscription{ClusterID: cid, DeviceID: "d1", Platform: "ios", Token: "tok1", Red: true, Green: true}, 50); err != nil {
		t.Fatal(err)
	}
	e.report("r1", "yellow", "")
	e.report("r1", "green", "")
	e.advance(2 * time.Minute)
	e.advance(10 * time.Minute)
	e.wantStatuses("red")
}

// Verhalten: Ein Fehler in der APNs-Einrichtung verbraucht keinen Alarm (es
// wird weiter versucht) und erscheint als Error, höchstens einmal je Minute,
// ohne Token.
func TestConfigErrorRetriedAndLoggedAsError(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	var logs syncBuf
	e.n = New(Config{
		Store: e.st, Sender: e.fake, Now: e.clock.Now,
		Log: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	e.fake.FailToken("tok1", fmt.Errorf("%w: status 400 BadTopic", deliver.ErrConfig))
	e.report("r1", "red", "")
	e.advance(15 * time.Second)
	e.advance(15 * time.Second)
	if s := e.sub("d1"); s.LastNotified != "" {
		t.Fatalf("alert consumed by a configuration error: %+v", s)
	}
	if n := strings.Count(logs.String(), "level=ERROR"); n != 1 {
		t.Fatalf("error lines = %d, want 1:\n%s", n, logs.String())
	}
	e.advance(time.Minute)
	if n := strings.Count(logs.String(), "level=ERROR"); n != 2 {
		t.Fatalf("error lines = %d, want 2 after a minute:\n%s", n, logs.String())
	}
	if strings.Contains(logs.String(), "tok1") {
		t.Fatal("log contains token")
	}
	e.fake.FailToken("tok1", nil)
	e.advance(15 * time.Second)
	if s := e.sub("d1"); s.LastNotified != "red" {
		t.Fatalf("not sent after the fix: %+v", s)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// Ein Update läuft, solange es irgendeine lebende Replika meldet.
func TestUpdatingAnyLiveReplica(t *testing.T) {
	e := newEnv(t)
	want := func(step string, want bool) {
		t.Helper()
		if got := e.n.Updating(cid); got != want {
			t.Fatalf("%s: Updating = %v, want %v", step, got, want)
		}
	}
	want("unknown cluster", false)
	e.n.Report(cid, "a", Green, "", true)
	e.clock.Add(time.Minute)
	e.n.Report(cid, "b", Green, "", false)
	want("a with, b without", true)
	e.clock.Add(19*time.Minute + time.Second) // a ist abgelaufen, b lebt
	want("a expired", false)
	e.n.Report(cid, "a", Green, "", true)
	want("a again", true)
	e.n.SignOff(cid, "a")
	want("a signed off", false)
}

// „Update läuft“ löst keinen Push aus und ändert keinen.
func TestUpdatingNeverPushes(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"))
	for _, updating := range []bool{false, true, false} {
		e.n.Report(cid, "r1", Green, "", updating)
		e.n.Tick(e.ctx)
		e.advance(6 * time.Minute) // Grün-Wartezeit und Sperrzeit vorbei
	}
	e.wantStatuses()
	for _, updating := range []bool{false, true, false} {
		e.n.Report(cid, "r1", Red, "", updating)
		e.n.Tick(e.ctx)
		e.advance(6 * time.Minute)
	}
	e.wantStatuses(Red)

	// Auch wenn schon die erste rote Meldung es trägt: genau ein Push, Details unverändert.
	s := all("d1", "tok1")
	s.Details = true
	e = newEnv(t, s)
	e.n.Report(cid, "r1", Red, "blob", true)
	e.n.Tick(e.ctx)
	e.advance(6 * time.Minute)
	if got := e.sent(); len(got) != 1 || got[0] != (sent{"tok1", Red, "blob"}) {
		t.Fatalf("pushes = %+v, want one red push with its details", got)
	}
}
