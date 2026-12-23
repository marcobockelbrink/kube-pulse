package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestInsertAndGetFeedback(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	in := Feedback{CreatedAt: at, Text: "Hallo Ä", Email: "a@b.de", AppVersion: "1.0 (5)", OSVersion: "27.2", Images: []string{"aa.jpg", "bb.jpg"}}
	id, err := s.InsertFeedback(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetFeedback(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	in.ID = id
	if !got.CreatedAt.Equal(at) || got.Text != in.Text || got.Email != in.Email || got.AppVersion != in.AppVersion ||
		got.OSVersion != in.OSVersion || len(got.Images) != 2 || got.Images[0] != "aa.jpg" || got.Images[1] != "bb.jpg" || got.ID != id {
		t.Fatalf("got %+v, want %+v", got, in)
	}
}

func TestListNewestFirst(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i, txt := range []string{"alt", "neu"} {
		if _, err := s.InsertFeedback(ctx, Feedback{CreatedAt: base.Add(time.Duration(i) * time.Hour), Text: txt}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ListFeedback(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Text != "neu" || list[1].Text != "alt" {
		t.Fatalf("list = %+v", list)
	}
}

func TestDeleteReturnsImages(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	id, _ := s.InsertFeedback(ctx, Feedback{CreatedAt: time.Now(), Text: "x", Images: []string{"c.jpg"}})
	imgs, err := s.DeleteFeedback(ctx, id)
	if err != nil || len(imgs) != 1 || imgs[0] != "c.jpg" {
		t.Fatalf("imgs=%v err=%v", imgs, err)
	}
	if _, err := s.GetFeedback(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
	if _, err := s.DeleteFeedback(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteOlderThan(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	oldID, _ := s.InsertFeedback(ctx, Feedback{CreatedAt: now.AddDate(0, 0, -400), Text: "alt", Images: []string{"old.jpg"}})
	newID, _ := s.InsertFeedback(ctx, Feedback{CreatedAt: now.AddDate(0, 0, -10), Text: "neu"})
	imgs, err := s.DeleteOlderThan(ctx, now.AddDate(0, 0, -365))
	if err != nil || len(imgs) != 1 || imgs[0] != "old.jpg" {
		t.Fatalf("imgs=%v err=%v", imgs, err)
	}
	if _, err := s.GetFeedback(ctx, oldID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old still there: %v", err)
	}
	if _, err := s.GetFeedback(ctx, newID); err != nil {
		t.Fatalf("new gone: %v", err)
	}
}

func TestOpenCreatesFile0600(t *testing.T) {
	p := filepath.Join(t.TempDir(), "relay.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
}

func TestQueriesAreParameterized(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	evil := "'); DROP TABLE feedback;--"
	id, err := s.InsertFeedback(ctx, Feedback{CreatedAt: time.Now(), Text: evil, Email: evil})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetFeedback(ctx, id)
	if err != nil || got.Text != evil || got.Email != evil {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestHasColumnRejectsBadIdentifier(t *testing.T) {
	s := openTemp(t)
	db := s.db
	// Normale Konstanten funktionieren weiter.
	if _, err := hasColumn(db, "subscription", "last_pushed"); err != nil {
		t.Fatalf("valid identifier rejected: %v", err)
	}
	// Alles andere (Injection-Versuche, Leerzeichen, Quotes) wird abgelehnt,
	// bevor SQL gebaut wird.
	for _, bad := range []struct{ table, column string }{
		{"subscription'); DROP TABLE feedback;--", "last_pushed"},
		{"subscription", "x' OR '1'='1"},
		{"sub scription", "last_pushed"},
		{"", "x"},
	} {
		if _, err := hasColumn(db, bad.table, bad.column); err == nil {
			t.Errorf("identifier %q.%q should be rejected", bad.table, bad.column)
		}
	}
}

func newCluster(id string, last time.Time) Cluster {
	return Cluster{ID: id, ReportKey: []byte("report-" + id), SubscribeKey: []byte("subscribe-" + id), LastReport: last}
}

func newSub(cluster, device, token string) Subscription {
	return Subscription{ClusterID: cluster, DeviceID: device, Platform: "ios", Token: token, Red: true, Details: true}
}

func TestCreateClusterRespectsMax(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", now), 2); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateCluster(ctx, newCluster("b", now), 2); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateCluster(ctx, newCluster("c", now), 2); !errors.Is(err, ErrFull) {
		t.Fatalf("third cluster: err = %v, want ErrFull", err)
	}
	if err := s.CreateCluster(ctx, newCluster("a", now), 10); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: err = %v, want ErrExists", err)
	}
	n, err := s.CountClusters(ctx)
	if err != nil || n != 2 {
		t.Fatalf("count = %d, %v", n, err)
	}
	got, err := s.GetCluster(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.ReportKey) != "report-a" || string(got.SubscribeKey) != "subscribe-a" || !got.LastReport.Equal(now) {
		t.Fatalf("got %+v", got)
	}
	if _, err := s.GetCluster(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	later := now.Add(time.Hour)
	if err := s.TouchCluster(ctx, "a", later); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetCluster(ctx, "a")
	if !got.LastReport.Equal(later) {
		t.Fatalf("last report = %v, want %v", got.LastReport, later)
	}
}

func TestPutSubscriptionKeepsLastNotified(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", now), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d1", "tok1"), 50); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkNotified(ctx, "a", "d1", "red", now); err != nil {
		t.Fatal(err)
	}
	upd := newSub("a", "d1", "tok2")
	upd.Red, upd.Yellow, upd.Green, upd.Details = false, true, true, false
	if err := s.PutSubscription(ctx, upd, 50); err != nil {
		t.Fatal(err)
	}
	subs, err := s.ListSubscriptions(ctx, "a")
	if err != nil || len(subs) != 1 {
		t.Fatalf("subs = %+v, %v", subs, err)
	}
	g := subs[0]
	if g.LastNotified != "red" || !g.LastPushAt.Equal(now) {
		t.Fatalf("lost state: %+v", g)
	}
	if g.Token != "tok2" || g.Red || !g.Yellow || !g.Green || g.Details || g.Platform != "ios" {
		t.Fatalf("not updated: %+v", g)
	}
	if err := s.PutSubscription(ctx, newSub("zzz", "d1", "t"), 50); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown cluster: err = %v, want ErrNotFound", err)
	}
}

func TestPutSubscriptionMaxPerCluster(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if err := s.PutSubscription(ctx, newSub("a", fmt.Sprintf("d%02d", i), "tok"), 50); err != nil {
			t.Fatalf("device %d: %v", i, err)
		}
	}
	if err := s.PutSubscription(ctx, newSub("a", "d50", "tok"), 50); !errors.Is(err, ErrFull) {
		t.Fatalf("51st device: err = %v, want ErrFull", err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d07", "tok-new"), 50); err != nil {
		t.Fatalf("update of existing device: %v", err)
	}
	subs, _ := s.ListSubscriptions(ctx, "a")
	if len(subs) != 50 {
		t.Fatalf("len = %d, want 50", len(subs))
	}
	if err := s.DeleteSubscription(ctx, "a", "d07"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d50", "tok"), 50); err != nil {
		t.Fatalf("after delete: %v", err)
	}
}

func TestDeleteStaleClustersCascades(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("old", now.Add(-100*24*time.Hour)), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateCluster(ctx, newCluster("new", now), 10); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"old", "new"} {
		if err := s.PutSubscription(ctx, newSub(c, "d1", "tok-"+c), 50); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.DeleteStaleClusters(ctx, now.Add(-90*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("removed = %d, %v", n, err)
	}
	if _, err := s.GetCluster(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old cluster still there: %v", err)
	}
	if subs, _ := s.ListSubscriptions(ctx, "old"); len(subs) != 0 {
		t.Fatalf("subscriptions of old cluster survived: %+v", subs)
	}
	if subs, _ := s.ListSubscriptions(ctx, "new"); len(subs) != 1 {
		t.Fatalf("new cluster lost its subscription: %+v", subs)
	}
}

func TestDeleteByToken(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	for _, c := range []string{"a", "b"} {
		if err := s.CreateCluster(ctx, newCluster(c, time.Now()), 10); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range [][3]string{{"a", "d1", "bad"}, {"b", "d1", "bad"}, {"a", "d2", "good"}} {
		if err := s.PutSubscription(ctx, newSub(p[0], p[1], p[2]), 50); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteByToken(ctx, "bad"); err != nil {
		t.Fatal(err)
	}
	a, _ := s.ListSubscriptions(ctx, "a")
	b, _ := s.ListSubscriptions(ctx, "b")
	if len(a) != 1 || a[0].DeviceID != "d2" || len(b) != 0 {
		t.Fatalf("a = %+v, b = %+v", a, b)
	}
}

// Eine Datenbank, die nur die alten Tabellen kennt, wird beim Öffnen
// erweitert; vorhandene Rückmeldungen bleiben.
func TestOpenUpgradesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE feedback (id INTEGER PRIMARY KEY, created_at INTEGER NOT NULL, text TEXT NOT NULL,
  email TEXT NOT NULL DEFAULT '', app_version TEXT NOT NULL DEFAULT '', os_version TEXT NOT NULL DEFAULT '');
CREATE TABLE feedback_image (feedback_id INTEGER NOT NULL REFERENCES feedback(id) ON DELETE CASCADE, name TEXT NOT NULL);
INSERT INTO feedback (created_at, text) VALUES (1, 'alt');
PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d1", "tok"), 50); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListFeedback(ctx); err != nil || len(list) != 1 {
		t.Fatalf("feedback = %+v, %v", list, err)
	}
}

func TestSetLastNotifiedKeepsLastPushAt(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", now), 10); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"d1", "d2"} {
		if err := s.PutSubscription(ctx, newSub("a", d, "tok-"+d), 50); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkNotified(ctx, "a", "d1", "red", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLastNotified(ctx, "a", "d1", "yellow"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLastNotified(ctx, "a", "d2", "red"); err != nil {
		t.Fatal(err)
	}
	subs, err := s.ListSubscriptions(ctx, "a")
	if err != nil || len(subs) != 2 {
		t.Fatalf("subs = %+v, %v", subs, err)
	}
	if subs[0].LastNotified != "yellow" || !subs[0].LastPushAt.Equal(now) {
		t.Fatalf("d1 = %+v, want yellow with last push kept", subs[0])
	}
	if subs[1].LastNotified != "red" || !subs[1].LastPushAt.IsZero() {
		t.Fatalf("d2 = %+v, want red without a push time", subs[1])
	}
}

// Eine Datenbank aus der Zeit vor last_pushed bekommt die Spalte beim Öffnen
// (einmalig); schon gepushte Rot/Gelb-Stände werden übernommen.
func TestOpenAddsLastPushedColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE cluster (id TEXT PRIMARY KEY, report_key BLOB NOT NULL, subscribe_key BLOB NOT NULL,
  created_at INTEGER NOT NULL, last_report_at INTEGER NOT NULL);
CREATE TABLE subscription (cluster_id TEXT NOT NULL REFERENCES cluster(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL, platform TEXT NOT NULL, token TEXT NOT NULL,
  red INTEGER NOT NULL DEFAULT 0, yellow INTEGER NOT NULL DEFAULT 0, green INTEGER NOT NULL DEFAULT 0,
  details INTEGER NOT NULL DEFAULT 0, last_notified TEXT NOT NULL DEFAULT '',
  last_push_at INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (cluster_id, device_id));
INSERT INTO cluster VALUES ('a', x'00', x'00', 1, 1);
INSERT INTO subscription (cluster_id, device_id, platform, token, last_notified, last_push_at)
  VALUES ('a', 'd1', 'ios', 't1', 'red', 5), ('a', 'd2', 'ios', 't2', 'yellow', 0);
PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	for i := 0; i < 2; i++ { // zweites Öffnen: Migration läuft nicht erneut
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		subs, err := s.ListSubscriptions(context.Background(), "a")
		_ = s.Close()
		if err != nil || len(subs) != 2 {
			t.Fatalf("subs = %+v, %v", subs, err)
		}
		if subs[0].LastPushed != "red" || subs[1].LastPushed != "" {
			t.Fatalf("open %d: d1 = %+v, d2 = %+v; want red pushed for d1 only", i, subs[0], subs[1])
		}
	}
}

// MarkNotified merkt den gepushten Status; SetLastNotified lässt ihn stehen,
// außer bei Grün (still vermerktes Grün setzt ihn zurück).
func TestLastPushedOnlyFromMarkNotified(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", now), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d1", "tok"), 50); err != nil {
		t.Fatal(err)
	}
	get := func() Subscription {
		subs, err := s.ListSubscriptions(ctx, "a")
		if err != nil || len(subs) != 1 {
			t.Fatalf("subs = %+v, %v", subs, err)
		}
		return subs[0]
	}
	if err := s.SetLastNotified(ctx, "a", "d1", "yellow"); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.LastPushed != "" {
		t.Fatalf("silent yellow set last pushed: %+v", got)
	}
	if err := s.MarkNotified(ctx, "a", "d1", "red", now); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.LastPushed != "red" {
		t.Fatalf("after push: %+v", got)
	}
	if err := s.SetLastNotified(ctx, "a", "d1", "yellow"); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.LastPushed != "red" || got.LastNotified != "yellow" {
		t.Fatalf("silent yellow: %+v", got)
	}
	if err := s.SetLastNotified(ctx, "a", "d1", "green"); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.LastPushed != "" || got.LastNotified != "green" {
		t.Fatalf("silent green: %+v", got)
	}
}

// Eine Datenbank im Stand 3 bekommt beim Öffnen die Spalten für Schlafzeit,
// Abmeldung und den Schalter; vorhandene Einträge bleiben, der Schalter ist aus.
func TestMigrateV3AddsSleepColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE cluster (id TEXT PRIMARY KEY, report_key BLOB NOT NULL, subscribe_key BLOB NOT NULL,
  created_at INTEGER NOT NULL, last_report_at INTEGER NOT NULL);
CREATE TABLE subscription (cluster_id TEXT NOT NULL REFERENCES cluster(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL, platform TEXT NOT NULL, token TEXT NOT NULL,
  red INTEGER NOT NULL DEFAULT 0, yellow INTEGER NOT NULL DEFAULT 0, green INTEGER NOT NULL DEFAULT 0,
  details INTEGER NOT NULL DEFAULT 0, last_notified TEXT NOT NULL DEFAULT '',
  last_pushed TEXT NOT NULL DEFAULT '', last_push_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (cluster_id, device_id));
INSERT INTO cluster VALUES ('a', x'00', x'00', 1, 7);
INSERT INTO subscription (cluster_id, device_id, platform, token, red, last_notified, last_pushed, last_push_at)
  VALUES ('a', 'd1', 'ios', 't1', 1, 'red', 'red', 5);
PRAGMA user_version = 3;`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	for i := 0; i < 2; i++ { // zweites Öffnen: Migration läuft nicht erneut
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		ctx := context.Background()
		subs, err := s.ListSubscriptions(ctx, "a")
		if err != nil || len(subs) != 1 {
			t.Fatalf("subs = %+v, %v", subs, err)
		}
		if subs[0].Unreachable || !subs[0].Red || subs[0].LastPushed != "red" {
			t.Fatalf("open %d: sub = %+v; want switch off, rest unchanged", i, subs[0])
		}
		c, err := s.GetCluster(ctx, "a")
		if err != nil || c.Sleep != "" || !c.SignedOff.IsZero() || c.LastReport.UnixNano() != 7 {
			t.Fatalf("open %d: cluster = %+v, %v", i, c, err)
		}
		var v int
		if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != schemaVersion {
			t.Fatalf("user_version = %d, %v; want %d", v, err, schemaVersion)
		}
		_ = s.Close()
	}
}

func TestSetSleepRoundTrip(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", t0), 10); err != nil {
		t.Fatal(err)
	}
	const sleep = `{"tz":"Europe/Berlin","windows":[]}`
	if err := s.SetSleep(ctx, "a", sleep); err != nil {
		t.Fatal(err)
	}
	c, err := s.GetCluster(ctx, "a")
	if err != nil || c.Sleep != sleep {
		t.Fatalf("cluster = %+v, %v", c, err)
	}
	if err := s.SetSleep(ctx, "a", ""); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCluster(ctx, "a"); c.Sleep != "" {
		t.Fatalf("sleep = %q after removal", c.Sleep)
	}
}

func TestSetSleepUnknownCluster(t *testing.T) {
	s := openTemp(t)
	if err := s.SetSleep(context.Background(), "nope", "{}"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// Jede Statusmeldung hebt die Abmeldung auf.
func TestTouchClearsSignedOff(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", t0), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSignedOff(ctx, "a", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCluster(ctx, "a")
	if !c.SignedOff.Equal(t0.Add(time.Minute)) || !c.LastReport.Equal(t0) {
		t.Fatalf("after sign-off: %+v", c)
	}
	if err := s.TouchCluster(ctx, "a", t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCluster(ctx, "a"); !c.SignedOff.IsZero() || !c.LastReport.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("after report: %+v", c)
	}
}

// Still sind nur Cluster ohne Meldung seit dem Stichzeitpunkt, bei denen noch
// ein Gerät mit dem Schalter auf die Mitteilung wartet.
func TestSilentClustersFilters(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	old := now.Add(-30 * time.Minute)
	for id, last := range map[string]time.Time{"reporting": now, "silent": old, "noswitch": old, "notified": old, "nodevice": old} {
		if err := s.CreateCluster(ctx, newCluster(id, last), 10); err != nil {
			t.Fatal(err)
		}
	}
	put := func(cluster string, unreachable bool) {
		t.Helper()
		sub := newSub(cluster, "d1", "tok-"+cluster)
		sub.Unreachable = unreachable
		if err := s.PutSubscription(ctx, sub, 10); err != nil {
			t.Fatal(err)
		}
	}
	put("reporting", true)
	put("silent", true)
	put("noswitch", false)
	put("notified", true)
	if err := s.MarkNotified(ctx, "notified", "d1", "unreachable", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSleep(ctx, "silent", `{"tz":"UTC"}`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSignedOff(ctx, "silent", old.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := s.SilentClusters(ctx, now.Add(-20*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "silent" {
		t.Fatalf("silent = %+v, want only \"silent\"", got)
	}
	if c := got[0]; !c.LastReport.Equal(old) || !c.SignedOff.Equal(old.Add(time.Minute)) || c.Sleep != `{"tz":"UTC"}` {
		t.Fatalf("cluster = %+v", c)
	}
	// Auch „nicht aufgewacht“ zählt als gemeldet.
	if err := s.MarkNotified(ctx, "silent", "d1", "not_awake", now); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SilentClusters(ctx, now.Add(-20*time.Minute)); len(got) != 0 {
		t.Fatalf("after not_awake: %+v", got)
	}
}

func TestCountReporting(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for id, last := range map[string]time.Time{"a": now, "b": now.Add(-19 * time.Minute), "c": now.Add(-21 * time.Minute)} {
		if err := s.CreateCluster(ctx, newCluster(id, last), 10); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.CountReporting(ctx, now.Add(-20*time.Minute)); err != nil || n != 2 {
		t.Fatalf("reporting = %d, %v; want 2", n, err)
	}
}

func TestClustersReportedBetween(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for id, last := range map[string]time.Time{"a": now, "b": now.Add(-25 * time.Minute), "c": now.Add(-30 * time.Minute), "d": now.Add(-50 * time.Minute)} {
		if err := s.CreateCluster(ctx, newCluster(id, last), 10); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ClustersReportedBetween(ctx, now.Add(-45*time.Minute), now.Add(-25*time.Minute))
	if err != nil || len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" {
		t.Fatalf("between = %+v, %v; want b and c (both ends included)", got, err)
	}
}

// Die erneute Anmeldung setzt den Schalter, lässt aber den gemeldeten Stand stehen.
func TestPutSubscriptionKeepsUnreachable(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if err := s.CreateCluster(ctx, newCluster("a", now), 10); err != nil {
		t.Fatal(err)
	}
	sub := newSub("a", "d1", "t1")
	sub.Unreachable = true
	if err := s.PutSubscription(ctx, sub, 10); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkNotified(ctx, "a", "d1", "unreachable", now); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, sub, 10); err != nil {
		t.Fatal(err)
	}
	subs, _ := s.ListSubscriptions(ctx, "a")
	if len(subs) != 1 || !subs[0].Unreachable || subs[0].LastNotified != "unreachable" {
		t.Fatalf("subs = %+v", subs)
	}
	sub.Unreachable = false
	if err := s.PutSubscription(ctx, sub, 10); err != nil {
		t.Fatal(err)
	}
	if subs, _ := s.ListSubscriptions(ctx, "a"); subs[0].Unreachable {
		t.Fatal("switch stays on after it was turned off")
	}
}

func TestCVEListSaveLoad(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	if _, _, _, err := s.LoadCVEList(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty load err = %v; want ErrNotFound", err)
	}
	at := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	if err := s.SaveCVEList(ctx, []byte(`{"a":1}`), "e1", at); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCVEList(ctx, []byte(`{"b":2}`), "e2", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	body, etag, got, err := s.LoadCVEList(ctx)
	if err != nil || string(body) != `{"b":2}` || etag != "e2" || !got.Equal(at.Add(time.Hour)) {
		t.Fatalf("load = %s, %q, %v, %v; want the second list", body, etag, got, err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cve_list`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d, %v; want 1", n, err)
	}
}

func noticeTags(ns []Notice) map[string]Notice {
	m := map[string]Notice{}
	for _, n := range ns {
		m[n.Tag] = n
	}
	return m
}

func TestNoticesReplace(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	t1, t2 := "aa"+fmt.Sprintf("%030d", 1), "bb"+fmt.Sprintf("%030d", 2)
	if err := s.ReplaceNotices(ctx, "a", "cve", []Notice{{Kind: "cve", Tag: t1, Level: "red", Blob: "b1"}, {Kind: "cve", Tag: t2, Level: "yellow", Blob: "b2"}}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.Notices(ctx, "a", "cve")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	// Ersetzen: gleicher Tag mit neuem Stand, anderer fällt weg.
	if err := s.ReplaceNotices(ctx, "a", "cve", []Notice{{Kind: "cve", Tag: t1, Level: "yellow", Blob: "b1x"}}, []string{t2}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Notices(ctx, "a", "cve")
	m := noticeTags(got)
	if err != nil || len(got) != 1 || m[t1].Level != "yellow" || m[t1].Blob != "b1x" || m[t1].Kind != "cve" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestNoticesNotifiedMark(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d1", "tok"), 50); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	if err := s.MarkNoticesNotified(ctx, "a", "d1", "cve", []Notice{{Kind: "cve", Tag: "t1", Level: "red", Blob: "x"}, {Kind: "cve", Tag: "t2", Level: "yellow", Blob: "y"}}, nil, at); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkNoticesNotified(ctx, "a", "d1", "cve", nil, []string{"t2"}, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.NoticesNotified(ctx, "a", "d1", "cve")
	if err != nil || len(got) != 1 || got[0].Tag != "t1" || got[0].Level != "red" || got[0].Blob != "x" {
		t.Fatalf("got %+v, %v", got, err)
	}
	subs, _ := s.ListSubscriptions(ctx, "a")
	if !subs[0].LastNoticePushAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("LastNoticePushAt = %v", subs[0].LastNoticePushAt)
	}
}

func TestForgetNotice(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"d1", "d2"} {
		if err := s.PutSubscription(ctx, newSub("a", d, "tok"+d), 50); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkNoticesNotified(ctx, "a", d, "cve", []Notice{{Kind: "cve", Tag: "t1", Level: "red"}, {Kind: "cve", Tag: "t2", Level: "red"}}, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ForgetNotice(ctx, "a", "cve", "t1"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"d1", "d2"} {
		got, err := s.NoticesNotified(ctx, "a", d, "cve")
		if err != nil || len(got) != 1 || got[0].Tag != "t2" {
			t.Fatalf("%s: got %+v, %v", d, got, err)
		}
	}
}

func TestNoticeKindsSeparate(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSubscription(ctx, newSub("a", "d1", "tok"), 50); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceNotices(ctx, "a", "cve", []Notice{{Kind: "cve", Tag: "t1", Level: "red"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceNotices(ctx, "a", "cert", []Notice{{Kind: "cert", Tag: "t1", Level: "yellow"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkNoticesNotified(ctx, "a", "d1", "cve", []Notice{{Kind: "cve", Tag: "t1", Level: "red"}}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	cve, _ := s.Notices(ctx, "a", "cve")
	cert, _ := s.Notices(ctx, "a", "cert")
	if len(cve) != 1 || cve[0].Level != "red" || len(cert) != 1 || cert[0].Level != "yellow" {
		t.Fatalf("cve %+v cert %+v", cve, cert)
	}
	if n, _ := s.NoticesNotified(ctx, "a", "d1", "cert"); len(n) != 0 {
		t.Fatalf("cert notified = %+v", n)
	}
	if err := s.ReplaceNotices(ctx, "a", "cve", nil, []string{"t1"}); err != nil {
		t.Fatal(err)
	}
	if cert, _ := s.Notices(ctx, "a", "cert"); len(cert) != 1 {
		t.Fatalf("cert removed with cve: %+v", cert)
	}
}

func TestMigrateAddsNoticeColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE cluster (id TEXT PRIMARY KEY, report_key BLOB NOT NULL, subscribe_key BLOB NOT NULL,
  created_at INTEGER NOT NULL, last_report_at INTEGER NOT NULL, sleep TEXT NOT NULL DEFAULT '',
  signed_off_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE subscription (cluster_id TEXT NOT NULL REFERENCES cluster(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL, platform TEXT NOT NULL, token TEXT NOT NULL,
  red INTEGER NOT NULL DEFAULT 0, yellow INTEGER NOT NULL DEFAULT 0, green INTEGER NOT NULL DEFAULT 0,
  details INTEGER NOT NULL DEFAULT 0, last_notified TEXT NOT NULL DEFAULT '',
  last_pushed TEXT NOT NULL DEFAULT '', last_push_at INTEGER NOT NULL DEFAULT 0,
  unreachable INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (cluster_id, device_id));
INSERT INTO cluster VALUES ('a', x'00', x'00', 1, 7, '', 0);
INSERT INTO subscription (cluster_id, device_id, platform, token, red) VALUES ('a', 'd1', 'ios', 't1', 1);
PRAGMA user_version = 5;`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	for i := 0; i < 2; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		subs, err := s.ListSubscriptions(context.Background(), "a")
		_ = s.Close()
		if err != nil || len(subs) != 1 || subs[0].NoticeMin != nil || !subs[0].LastNoticePushAt.IsZero() || !subs[0].Red {
			t.Fatalf("open %d: subs = %+v, %v", i, subs, err)
		}
	}
}

func TestSubscriptionNoticeMinRoundTrip(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	sub := newSub("a", "d1", "tok")
	sub.NoticeMin = map[string]string{"cve": "red", "cert": "yellow"}
	if err := s.PutSubscription(ctx, sub, 50); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ListSubscriptions(ctx, "a")
	if len(got) != 1 || len(got[0].NoticeMin) != 2 || got[0].NoticeMin["cve"] != "red" || got[0].NoticeMin["cert"] != "yellow" {
		t.Fatalf("insert: %+v", got)
	}
	sub.NoticeMin = map[string]string{"cve": "yellow"}
	if err := s.PutSubscription(ctx, sub, 50); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListSubscriptions(ctx, "a")
	if len(got[0].NoticeMin) != 1 || got[0].NoticeMin["cve"] != "yellow" {
		t.Fatalf("update: %+v", got)
	}
	sub.NoticeMin = nil
	if err := s.PutSubscription(ctx, sub, 50); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListSubscriptions(ctx, "a")
	if len(got[0].NoticeMin) != 0 {
		t.Fatalf("cleared: %+v", got)
	}
}

func TestDeleteClusterRemovesNoticeRows(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	old := time.Now().Add(-48 * time.Hour)
	for _, id := range []string{"a", "b"} {
		if err := s.CreateCluster(ctx, newCluster(id, old), 10); err != nil {
			t.Fatal(err)
		}
		if err := s.PutSubscription(ctx, newSub(id, "d1", "tok"+id), 50); err != nil {
			t.Fatal(err)
		}
		n := []Notice{{Kind: "cve", Tag: "t1", Level: "red"}}
		if err := s.ReplaceNotices(ctx, id, "cve", n, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkNoticesNotified(ctx, id, "d1", "cve", n, nil, old); err != nil {
			t.Fatal(err)
		}
	}
	// Anmeldung löschen entfernt die Vermerke des Geräts, nicht die Hinweise.
	if err := s.DeleteSubscription(ctx, "b", "d1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.NoticesNotified(ctx, "b", "d1", "cve"); len(n) != 0 {
		t.Fatalf("notified after sub delete: %+v", n)
	}
	if n, _ := s.Notices(ctx, "b", "cve"); len(n) != 1 {
		t.Fatalf("notices after sub delete: %+v", n)
	}
	if _, err := s.DeleteStaleClusters(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var cnt int
	for _, q := range []string{`SELECT COUNT(*) FROM notice`, `SELECT COUNT(*) FROM notice_notified`} {
		if err := s.db.QueryRowContext(ctx, q).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("%s = %d, %v", q, cnt, err)
		}
	}
}

func TestSettingsOnlyHigherVersion(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	if err := s.CreateCluster(ctx, newCluster("a", time.Now()), 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LoadSettings(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty: err = %v, want ErrNotFound", err)
	}
	if _, err := s.SaveSettings(ctx, "a", 3, "YWJj"); err != nil {
		t.Fatalf("first save: %v", err)
	}
	for _, v := range []int64{3, 2} {
		stored, err := s.SaveSettings(ctx, "a", v, "ZGVm")
		if !errors.Is(err, ErrStale) || stored != 3 {
			t.Fatalf("save v%d = %d, %v; want 3, ErrStale", v, stored, err)
		}
	}
	if _, err := s.SaveSettings(ctx, "a", 4, "ZGVm"); err != nil {
		t.Fatalf("higher save: %v", err)
	}
	if v, b, err := s.LoadSettings(ctx, "a"); err != nil || v != 4 || b != "ZGVm" {
		t.Fatalf("load = %d %q %v; want 4 ZGVm", v, b, err)
	}
}

func TestDeleteClusterRemovesSettings(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	old := time.Now().Add(-48 * time.Hour)
	if err := s.CreateCluster(ctx, newCluster("a", old), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSettings(ctx, "a", 1, "YWJj"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteStaleClusters(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cluster_settings`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("cluster_settings rows = %d, %v; want 0", cnt, err)
	}
}

// Verhalten: Die Versionsliste übersteht einen Neustart und stört die
// CVE-Liste nicht.
func TestReleaseListIsStoredSeparately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, at := context.Background(), time.Date(2026, 12, 23, 6, 0, 0, 0, time.UTC)
	if _, _, _, err := (ReleaseLists{S: s}).LoadCVEList(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty: %v", err)
	}
	if err := s.SaveCVEList(ctx, []byte("cve"), "c", at); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"alt", "neu"} {
		if err := (ReleaseLists{S: s}).SaveCVEList(ctx, []byte(body), "r-"+body, at); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if b, e, got, err := (ReleaseLists{S: s}).LoadCVEList(ctx); err != nil || string(b) != "neu" || e != "r-neu" || !got.Equal(at) {
		t.Fatalf("release list %q %q %v %v", b, e, got, err)
	}
	if b, e, _, err := s.LoadCVEList(ctx); err != nil || string(b) != "cve" || e != "c" {
		t.Fatalf("cve list %q %q %v", b, e, err)
	}
}
