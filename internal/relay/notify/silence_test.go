package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// unr ist ein Gerät mit allen Schaltern, auch „Nicht erreichbar“.
func unr(device, token string) store.Subscription {
	s := all(device, token)
	s.Unreachable = true
	return s
}

// live meldet wie der Relay: letzte Meldung im Store, dann der Notifier.
func (e *env) live(replica, status string) {
	e.t.Helper()
	e.touch(cid)
	e.report(replica, status, "")
}

func (e *env) touch(id string) {
	e.t.Helper()
	if err := e.st.TouchCluster(e.ctx, id, e.clock.Now()); err != nil {
		e.t.Fatal(err)
	}
}

// signOff meldet die Replika ab wie der Relay bei einer Meldung „bye“.
func (e *env) signOff(replica string) bool {
	e.t.Helper()
	last := e.n.SignOff(cid, replica)
	if last {
		if err := e.st.SetSignedOff(e.ctx, cid, e.clock.Now()); err != nil {
			e.t.Fatal(err)
		}
	}
	return last
}

// goTo stellt die Uhr auf einen Zeitpunkt (UTC), in Schritten von höchstens
// einer Stunde mit je einem Tick.
func (e *env) goTo(s string) {
	e.t.Helper()
	to, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		e.t.Fatal(err)
	}
	for d := to.Sub(e.clock.Now()); d > 0; d = to.Sub(e.clock.Now()) {
		e.advance(min(d, time.Hour))
	}
}

// jump stellt die Uhr ohne Tick vor (der Cluster hat bis dahin gemeldet).
func (e *env) jump(s string) {
	e.t.Helper()
	to, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		e.t.Fatal(err)
	}
	e.clock.Add(to.Sub(e.clock.Now()))
}

// Die Uhr der Tests beginnt am Mittwoch, 09.12.2026, 10:00 UTC.
const nights = `{"tz":"UTC","windows":[` +
	`{"from":{"day":1,"time":"20:00"},"to":{"day":2,"time":"07:00"}},` +
	`{"from":{"day":2,"time":"20:00"},"to":{"day":3,"time":"07:00"}},` +
	`{"from":{"day":3,"time":"20:00"},"to":{"day":4,"time":"07:00"}},` +
	`{"from":{"day":4,"time":"20:00"},"to":{"day":5,"time":"07:00"}},` +
	`{"from":{"day":5,"time":"20:00"},"to":{"day":1,"time":"07:00"}}]}`

func (e *env) setSleep(id, sleep string) {
	e.t.Helper()
	if err := e.st.SetSleep(e.ctx, id, sleep); err != nil {
		e.t.Fatal(err)
	}
}

// addCluster legt einen weiteren Cluster mit einem Gerät (Schalter an) an.
func (e *env) addCluster(id string, last time.Time) {
	e.t.Helper()
	if err := e.st.CreateCluster(e.ctx, store.Cluster{ID: id, ReportKey: []byte("r"), SubscribeKey: []byte("s"), LastReport: last}, 100); err != nil {
		e.t.Fatal(err)
	}
	s := unr("d1", "tok-"+id)
	s.ClusterID, s.Platform = id, "ios"
	if err := e.st.PutSubscription(e.ctx, s, 50); err != nil {
		e.t.Fatal(err)
	}
}

// notices liefert je Cluster die verschickten Status, z. B. "c1:unreachable".
func (e *env) notices() []string {
	var out []string
	for _, c := range e.fake.Calls() {
		out = append(out, c.Message.ClusterID+":"+c.Message.Status)
	}
	return out
}

func TestSilenceNotifiesAfterWindow(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(19 * time.Minute)
	e.wantStatuses()
	e.advance(2 * time.Minute)
	e.wantStatuses("unreachable")
	if s := e.sub("d1"); s.LastNotified != "unreachable" || s.LastPushed != "unreachable" {
		t.Fatalf("sub = %+v", s)
	}
	if got := e.sent()[0]; got.details != "" {
		t.Fatalf("notice carries details: %+v", got)
	}
}

func TestSilenceOnlyWithSwitch(t *testing.T) {
	e := newEnv(t, all("d1", "tok1"), unr("d2", "tok2"))
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	got := e.sent()
	if len(got) != 1 || got[0].token != "tok2" || got[0].status != "unreachable" {
		t.Fatalf("pushes = %+v, want one unreachable to tok2", got)
	}
	if s := e.sub("d1"); s.LastNotified == "unreachable" {
		t.Fatalf("device without the switch was recorded: %+v", s)
	}
}

func TestSilenceNotRepeated(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	for i := 0; i < 240; i++ {
		e.advance(15 * time.Second)
	}
	e.advance(24 * time.Hour)
	e.wantStatuses("unreachable")
}

func TestSignOffStartsClockAtSignOff(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(10 * time.Minute)
	if !e.signOff("r1") {
		t.Fatal("sign-off of the only replica is not the last")
	}
	e.advance(19 * time.Minute) // 29 min nach der Meldung, 19 nach der Abmeldung
	e.wantStatuses()
	e.advance(time.Minute)
	e.wantStatuses("unreachable")
}

func TestSignOffOfOneReplicaKeepsCluster(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.live("r2", "green")
	if e.signOff("r1") {
		t.Fatal("cluster signed off while r2 is alive")
	}
	if !e.signOff("r2") {
		t.Fatal("last replica signed off, cluster still counts as alive")
	}
}

// Kurz nach dem Start kennt der Notifier noch nicht alle Replikas: Die
// Abmeldung eines unbekannten Clusters gilt dann nicht als die letzte. Sonst
// stünde ein laufender Cluster als abgemeldet da, nur weil sich eine von zwei
// Replikas vor dem ersten Herzschlag der anderen abmeldet.
func TestSignOffOfUnknownClusterAfterStart(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	const other = "ffffffffffffffffffffffffffffffff"
	if e.n.SignOff(other, "r1") {
		t.Fatal("right after the start an unknown cluster must not count as signed off")
	}
	e.clock.Add(19 * time.Minute)
	if e.n.SignOff(other, "r1") {
		t.Fatal("19 min after the start: still too early")
	}
	e.clock.Add(time.Minute)
	if !e.n.SignOff(other, "r1") {
		t.Fatal("20 min after the start every living replica has reported: sign-off counts")
	}
}

// failingMarks ist ein Store, dessen MarkNotified scheitern kann (volle Platte).
type failingMarks struct {
	*store.Store
	fail bool
}

func (f *failingMarks) MarkNotified(ctx context.Context, clusterID, deviceID, status string, at time.Time) error {
	if f.fail {
		return errors.New("disk full")
	}
	return f.Store.MarkNotified(ctx, clusterID, deviceID, status, at)
}

// Lässt sich die Mitteilung nicht vermerken, geht sie trotzdem nur einmal raus;
// der Vermerk wird nachgeholt, sobald die Datenbank wieder schreibt.
func TestMarkFailureDoesNotRepeatNotice(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	st := &failingMarks{Store: e.st, fail: true}
	e.n = New(Config{Store: st, Sender: e.fake, Now: e.clock.Now,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	for i := 0; i < 40; i++ {
		e.advance(15 * time.Second)
	}
	e.wantStatuses("unreachable")
	if s := e.sub("d1"); s.LastNotified == "unreachable" {
		t.Fatalf("mark should have failed: %+v", s)
	}
	st.fail = false
	e.advance(15 * time.Second)
	e.wantStatuses("unreachable")
	if s := e.sub("d1"); s.LastNotified != "unreachable" {
		t.Fatalf("mark not caught up: %+v", s)
	}
	// Neuer Ausfall nach der Rückkehr: wieder genau eine Mitteilung.
	e.live("r1", "green")
	e.advance(5 * time.Minute)
	e.wantStatuses("unreachable", "reachable")
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	e.wantStatuses("unreachable", "reachable", "unreachable")
}

// Eine Replika, deren letzte Meldung älter ist als das Fenster, zählt nicht mehr.
func TestSignOffIgnoresExpiredReplica(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.n.Report(cid, "old", "green", "", false)
	e.clock.Add(5 * time.Minute)
	e.n.Report(cid, "new", "green", "", false)
	e.clock.Add(16 * time.Minute) // "old" ist 21 min alt, "new" 16
	if !e.n.SignOff(cid, "new") {
		t.Fatal("expired replica keeps the cluster signed on")
	}
}

func TestNoNoticeWhileAsleep(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.setSleep(cid, nights)
	e.jump("2026-12-09 20:05")
	e.live("r1", "green")
	e.goTo("2026-12-10 06:59")
	e.wantStatuses()
}

func TestSilenceEndingInSleepIsQuiet(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.setSleep(cid, nights)
	e.jump("2026-12-09 19:50")
	e.live("r1", "green")
	e.goTo("2026-12-09 19:59")
	e.goTo("2026-12-09 20:10")
	e.goTo("2026-12-09 23:00")
	e.wantStatuses()
}

func TestNotAwakeAfterWakeTime(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.setSleep(cid, nights)
	e.jump("2026-12-09 20:01")
	e.live("r1", "green")
	e.signOff("r1")
	e.goTo("2026-12-10 07:19")
	e.wantStatuses()
	e.goTo("2026-12-10 07:21")
	e.wantStatuses("not_awake")
	e.goTo("2026-12-12 12:00") // auch übers Wochenende keine zweite
	e.wantStatuses("not_awake")
	if s := e.sub("d1"); s.LastNotified != "not_awake" {
		t.Fatalf("sub = %+v", s)
	}
}

// Wacht der Cluster pünktlich auf, kommt nichts.
func TestWakingUpInTimeIsQuiet(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.setSleep(cid, nights)
	e.jump("2026-12-09 20:01")
	e.live("r1", "green")
	e.goTo("2026-12-10 07:06")
	e.live("r2", "green")
	e.goTo("2026-12-10 07:21")
	e.live("r2", "green") // Heartbeat
	e.goTo("2026-12-10 07:40")
	e.wantStatuses()
}

func TestNoNotAwakeAfterUnreachable(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.setSleep(cid, nights)
	e.jump("2026-12-09 14:00")
	e.live("r1", "green")
	e.goTo("2026-12-09 14:21")
	e.wantStatuses("unreachable")
	e.goTo("2026-12-10 12:00")
	e.wantStatuses("unreachable")
}

// Ändert ein Gerät die Schlafzeit, nachdem „nicht erreichbar“ schon raus ist,
// kommt nichts mehr dazu.
func TestScheduleChangeAfterNoticeSendsNothing(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	e.wantStatuses("unreachable")
	e.setSleep(cid, nights)
	e.n.Wake(cid)
	e.goTo("2026-12-10 12:00")
	e.setSleep(cid, "")
	e.goTo("2026-12-10 13:00")
	e.wantStatuses("unreachable")
}

// Eine unlesbare Schlafzeit gilt als keine: lieber melden als verschweigen.
func TestBrokenSleepCountsAsNone(t *testing.T) {
	for _, broken := range []string{`{"tz":`, `{"tz":"Mars/Olympus","windows":[{"from":{"day":1,"time":"00:00"},"to":{"day":7,"time":"23:59"}}]}`} {
		e := newEnv(t, unr("d1", "tok1"))
		e.setSleep(cid, broken)
		e.live("r1", "green")
		e.advance(21 * time.Minute)
		e.wantStatuses("unreachable")
	}
}

func TestReachableAfterGreen(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	e.wantStatuses("unreachable")
	e.advance(10 * time.Minute)
	e.live("r1", "green")
	e.advance(time.Minute + 59*time.Second)
	e.wantStatuses("unreachable")
	e.advance(time.Second)
	e.wantStatuses("unreachable", "reachable")
	if s := e.sub("d1"); s.LastNotified != "green" {
		t.Fatalf("sub = %+v, want green recorded", s)
	}
	e.advance(time.Hour / 4)
	e.live("r1", "green")
	e.advance(10 * time.Minute)
	e.wantStatuses("unreachable", "reachable")
}

func TestReachableAfterNotAwake(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.setSleep(cid, nights)
	e.jump("2026-12-09 20:01")
	e.live("r1", "green")
	e.goTo("2026-12-10 07:21")
	e.wantStatuses("not_awake")
	e.goTo("2026-12-10 08:00")
	e.live("r1", "green")
	e.advance(2 * time.Minute)
	e.wantStatuses("not_awake", "reachable")
}

func TestRedAfterUnreachableSendsRed(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	e.advance(10 * time.Minute)
	e.live("r1", "red")
	e.wantStatuses("unreachable", "red")
	e.advance(10 * time.Minute)
	e.live("r1", "green")
	e.advance(2 * time.Minute)
	e.wantStatuses("unreachable", "red", "green")
}

// Hat das Gerät den Schalter inzwischen ausgeschaltet, wird Grün nur vermerkt.
func TestNoReachableWithoutSwitch(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	off := all("d1", "tok1")
	off.ClusterID, off.Platform = cid, "ios"
	if err := e.st.PutSubscription(e.ctx, off, 50); err != nil {
		t.Fatal(err)
	}
	e.advance(10 * time.Minute)
	e.live("r1", "green")
	e.advance(5 * time.Minute)
	e.wantStatuses("unreachable")
	if s := e.sub("d1"); s.LastNotified != "green" {
		t.Fatalf("sub = %+v", s)
	}
}

// Nach einem Neustart des Relays kommt 20 Minuten lang nichts, dann genau eine
// Mitteilung für einen laufenden Ausfall.
func TestGraceAfterStart(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.clock.Add(3 * time.Hour) // Cluster seit 3 h still, Relay war aus
	e.n = e.newNotifier()
	e.n.Tick(e.ctx)
	e.advance(19 * time.Minute)
	e.wantStatuses()
	e.advance(time.Minute)
	e.wantStatuses("unreachable")
	e.n = e.newNotifier() // noch ein Neustart: keine zweite
	e.advance(time.Hour)
	e.wantStatuses("unreachable")
}

func ids(prefix string, n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("%s%031d", prefix, i))
	}
	return out
}

// Verstummen vier von fünf Clustern zugleich, liegt es eher am Relay: nichts
// geht raus, der Betreiber bekommt eine Error-Zeile.
func TestMassSilenceIsHeld(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	var logs syncBuf
	e.n = New(Config{Store: e.st, Sender: e.fake, Now: e.clock.Now, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	for _, id := range ids("a", 4) {
		e.addCluster(id, e.clock.Now())
	}
	e.advance(15 * time.Minute)
	e.live("r1", "green")
	e.advance(10 * time.Minute) // 25 min: alle vier fällig
	e.advance(15 * time.Second)
	e.advance(15 * time.Second)
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("notices = %v, want none", got)
	}
	if n := strings.Count(logs.String(), "level=ERROR"); n != 1 {
		t.Fatalf("%d error lines, want 1:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "many clusters went silent together") {
		t.Fatalf("log = %s", logs.String())
	}
	if strings.Contains(logs.String(), cid) || strings.Contains(logs.String(), "tok-") {
		t.Fatalf("log names a cluster or token: %s", logs.String())
	}
	e.advance(time.Minute)
	if n := strings.Count(logs.String(), "level=ERROR"); n != 2 {
		t.Fatalf("%d error lines after a minute, want 2", n)
	}
}

// Melden die meisten wieder, gilt eine neue Schonfrist; danach bekommt der
// Cluster, der wirklich weg ist, seine Mitteilung.
func TestMassSilenceEndsWithGrace(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	silent := ids("a", 4)
	for _, id := range silent {
		e.addCluster(id, e.clock.Now())
	}
	e.advance(15 * time.Minute)
	e.live("r1", "green")
	e.advance(10 * time.Minute) // gehalten
	for _, id := range silent[1:] {
		e.touch(id)
	}
	e.advance(15 * time.Second) // Zustand endet: Schonfrist beginnt
	e.advance(19 * time.Minute)
	e.live("r1", "green")
	for _, id := range silent[1:] {
		e.touch(id)
	}
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("notices during grace = %v", got)
	}
	e.advance(time.Minute)
	if got := e.notices(); len(got) != 1 || got[0] != silent[0]+":unreachable" {
		t.Fatalf("notices = %v, want one for %s", got, silent[0])
	}
}

// Der Massenschutz verzögert nur: Spätestens 40 Minuten nach Fälligkeit geht
// die Mitteilung raus. Sonst könnte jemand mit eigenen, gemeinsam verstummten
// Clustern fremde Mitteilungen unterdrücken.
func TestHeldNoticeGoesOutAfterMaxHold(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	for _, id := range ids("a", 4) {
		e.addCluster(id, e.clock.Now())
	}
	e.advance(15 * time.Minute)
	e.live("r1", "green")
	e.advance(10 * time.Minute)
	for i := 0; i < 3; i++ { // bis Minute 55: gehalten
		e.live("r1", "green")
		e.advance(10 * time.Minute)
	}
	e.live("r1", "green")
	e.advance(4 * time.Minute) // Minute 59
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("notices = %v, want none before the hold expires", got)
	}
	e.advance(time.Minute) // fällig seit Minute 20, gehalten bis Minute 60
	if got := e.notices(); len(got) != 4 {
		t.Fatalf("notices = %v, want four after the hold expired", got)
	}
}

// Auch die Schonfrist nach dem Ende des Massenschutzes hält eine Mitteilung
// nicht über diese Grenze hinaus zurück.
func TestGraceAfterMassSilenceIsCapped(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	silent := ids("a", 4)
	for _, id := range silent {
		e.addCluster(id, e.clock.Now())
	}
	keepAlive := func(d time.Duration) {
		for ; d > 0; d -= 10 * time.Minute {
			e.live("r1", "green")
			e.advance(min(d, 10*time.Minute))
		}
	}
	keepAlive(58 * time.Minute) // gehalten seit Minute 20
	for _, id := range silent[1:] {
		e.touch(id)
	}
	e.advance(15 * time.Second) // Zustand endet: Schonfrist bis Minute 78
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("notices = %v, want none yet", got)
	}
	e.advance(2 * time.Minute) // Minute 60: fällig seit 20, Grenze erreicht
	if got := e.notices(); len(got) != 1 || got[0] != silent[0]+":unreachable" {
		t.Fatalf("notices = %v, want the silent cluster notified at the cap", got)
	}
}

func TestFewSilentAmongManyNotHeld(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	silent := ids("a", 2)
	alive := ids("b", 7)
	for _, id := range append(append([]string{}, silent...), alive...) {
		e.addCluster(id, e.clock.Now())
	}
	e.advance(15 * time.Minute)
	e.live("r1", "green")
	for _, id := range alive {
		e.touch(id)
	}
	e.advance(6 * time.Minute)
	if got := e.notices(); len(got) != 2 {
		t.Fatalf("notices = %v, want two", got)
	}
}

// Drei Cluster, die sich abgemeldet haben, sind kein Zeichen für einen
// abgeschnittenen Relay: Ihre Abmeldung ist ja angekommen.
func TestSignedOffClustersAreNotAMassSilence(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	off := ids("a", 3)
	for _, id := range off {
		e.addCluster(id, e.clock.Now())
		if err := e.st.SetSignedOff(e.ctx, id, e.clock.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	e.advance(15 * time.Minute)
	e.live("r1", "green")
	e.advance(7 * time.Minute)
	if got := e.notices(); len(got) != 3 {
		t.Fatalf("notices = %v, want three", got)
	}
}

// Drei schlafende Cluster zählen nicht zur Gruppe: Der vierte, der wirklich
// ausfällt, wird gemeldet.
func TestSleepingClustersAreNotAMassSilence(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.jump("2026-12-09 20:02")
	e.n = e.newNotifier()
	for _, id := range ids("a", 3) {
		e.addCluster(id, e.clock.Now())
		e.setSleep(id, nights)
	}
	dead := ids("b", 1)[0]
	e.addCluster(dead, e.clock.Now())
	e.goTo("2026-12-09 20:15")
	e.live("r1", "green")
	e.goTo("2026-12-09 20:23")
	if got := e.notices(); len(got) != 1 || got[0] != dead+":unreachable" {
		t.Fatalf("notices = %v, want one for the dead cluster", got)
	}
}

func TestCooldownAppliesToSilence(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(18 * time.Minute)
	// Ein Push vor 2 Minuten (etwa Rot einer zweiten Replika kurz vor dem Ausfall).
	if err := e.st.MarkNotified(e.ctx, cid, "d1", "red", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	e.advance(3 * time.Minute) // fällig, aber Sperrzeit bis Minute 23
	e.wantStatuses()
	e.advance(time.Minute + 59*time.Second)
	e.wantStatuses()
	e.advance(time.Second)
	e.wantStatuses("unreachable")
}

// Kennt der Notifier eine lebende Replika, obwohl der Store noch still sagt
// (Meldung gerade unterwegs), geht nichts raus.
func TestLiveReplicaInMemorySuppressesNotice(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.live("r1", "green")
	e.advance(15 * time.Minute)
	e.report("r1", "green", "") // nur im Speicher
	e.advance(10 * time.Minute)
	e.wantStatuses()
}

func TestBadTokenOnNoticeDeletesSubscription(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.fake.FailToken("tok1", deliver.ErrBadToken)
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	if subs, _ := e.st.ListSubscriptions(e.ctx, cid); len(subs) != 0 {
		t.Fatalf("subs = %+v, want none", subs)
	}
}

// Erreicht der Relay sich selbst nicht, sagt die Stille der Cluster nichts:
// Keine Mitteilung geht raus, auch nicht nach der Haltegrenze des
// Massenschutzes. Danach bekommt der Cluster, der wirklich weg ist, seine.
func TestBlindRelayHoldsNotices(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	blind := true
	e.n = New(Config{Store: e.st, Sender: e.fake, Now: e.clock.Now,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Blind: func(time.Time) bool { return blind }})
	e.live("r1", "green")
	e.advance(21 * time.Minute)
	e.advance(3 * time.Hour)
	e.wantStatuses()
	blind = false
	e.advance(15 * time.Second)
	e.wantStatuses("unreachable")
}

// Rot und Gelb kommen aus Meldungen, die den Relay erreicht haben: Sie gehen
// auch raus, während die Selbstprüfung scheitert.
func TestBlindRelayStillSendsRed(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	e.n = New(Config{Store: e.st, Sender: e.fake, Now: e.clock.Now,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Blind: func(time.Time) bool { return true }})
	e.live("r1", "red")
	e.wantStatuses("red")
}

// barrier ist ein Zustelldienst, der erst antwortet, wenn need Sendungen
// zugleich unterwegs sind; sonst läuft er nach einer Sekunde in einen Fehler.
type barrier struct {
	need     int
	mu       sync.Mutex
	waiting  int
	release  chan struct{}
	timeouts int
}

func (b *barrier) Send(ctx context.Context, platform, token string, m deliver.Message) error {
	b.mu.Lock()
	b.waiting++
	if b.waiting == b.need {
		close(b.release)
	}
	b.mu.Unlock()
	select {
	case <-b.release:
		return nil
	case <-time.After(time.Second):
		b.mu.Lock()
		b.timeouts++
		b.mu.Unlock()
		return deliver.ErrUnavailable
	}
}

// Mitteilungen über mehrere stille Cluster gehen gleichzeitig raus: Hängt der
// Push-Dienst bei einer, warten die anderen (und Rot und Gelb) nicht darauf.
func TestSilenceNoticesAreSentConcurrently(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	b := &barrier{need: 2, release: make(chan struct{})}
	e.n = New(Config{Store: e.st, Sender: b, Now: e.clock.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	for _, id := range ids("a", 2) {
		e.addCluster(id, e.clock.Now())
	}
	e.advance(15 * time.Minute)
	e.live("r1", "green")
	e.advance(10 * time.Minute) // beide seit 25 min still
	if b.timeouts != 0 {
		t.Fatalf("%d sends waited for another one: notices are sent one by one", b.timeouts)
	}
	for _, id := range ids("a", 2) {
		subs, err := e.st.ListSubscriptions(e.ctx, id)
		if err != nil || len(subs) != 1 || subs[0].LastNotified != "unreachable" {
			t.Fatalf("%s: %+v, %v; want unreachable recorded", id, subs, err)
		}
	}
}

// cancelling beendet ctx, während die Sendung unterwegs ist (der Relay fährt
// herunter), und meldet sie als zugestellt.
type cancelling struct {
	deliver.Fake
	cancel context.CancelFunc
}

func (c *cancelling) Send(ctx context.Context, platform, token string, m deliver.Message) error {
	c.cancel()
	return c.Fake.Send(ctx, platform, token, m)
}

// Eine Mitteilung, die beim Herunterfahren noch rausging, wird vermerkt:
// Sonst käme sie nach dem Neustart ein zweites Mal.
func TestNoticeSentDuringShutdownIsRecorded(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	ctx, cancel := context.WithCancel(e.ctx)
	e.n = New(Config{Store: e.st, Sender: &cancelling{cancel: cancel}, Now: e.clock.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	e.live("r1", "green")
	e.clock.Add(21 * time.Minute)
	e.n.Tick(ctx)
	if s := e.sub("d1"); s.LastNotified != "unreachable" {
		t.Fatalf("sub = %+v, want the notice recorded", s)
	}
}

// Scheitert ein Vermerk und wird der Relay gleich danach blind, darf der
// offene Vermerk eine spätere, neue Stille nicht verschlucken.
func TestOpenMarkDoesNotSurviveBlindPeriod(t *testing.T) {
	e := newEnv(t, unr("d1", "tok1"))
	fm := &failingMarks{Store: e.st, fail: true}
	blind := false
	e.n = New(Config{Store: fm, Sender: e.fake, Now: e.clock.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Blind: func(time.Time) bool { return blind }})
	e.live("r1", "green")
	e.advance(21 * time.Minute) // verschickt, Vermerk scheitert
	e.wantStatuses("unreachable")
	blind, fm.fail = true, false
	e.advance(15 * time.Second)
	e.live("r1", "green") // meldet wieder, der Relay ist noch blind
	e.advance(3 * time.Minute)
	e.advance(22 * time.Minute) // erneut still, weiter blind
	blind = false
	e.advance(15 * time.Second)
	if got := e.sent(); got[len(got)-1].status != "unreachable" || len(got) < 2 {
		t.Fatalf("pushes = %+v, want a second unreachable for the new silence", got)
	}
}
