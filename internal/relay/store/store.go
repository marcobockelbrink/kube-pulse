// Package store hält die Daten des Relay-Servers in einer SQLite-Datei
// (reines Go, ohne cgo). Alle Abfragen sind parametrisiert.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	_ "modernc.org/sqlite" // SQLite-Treiber "sqlite"
)

// ErrNotFound: kein Eintrag mit dieser Nummer.
var ErrNotFound = errors.New("not found")

// ErrFull: eine Obergrenze ist erreicht (Cluster insgesamt, Geräte je Cluster).
var ErrFull = errors.New("limit reached")

// ErrExists: der Eintrag ist schon vorhanden.
var ErrExists = errors.New("already exists")

// Feedback ist eine Rückmeldung aus der App. Images enthält Dateinamen
// relativ zum Bildordner.
type Feedback struct {
	ID         int64
	CreatedAt  time.Time
	Text       string
	Email      string
	AppVersion string
	OSVersion  string
	Images     []string
}

// Store ist die geöffnete Datenbank.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS feedback (
  id INTEGER PRIMARY KEY,
  created_at INTEGER NOT NULL,
  text TEXT NOT NULL,
  email TEXT NOT NULL DEFAULT '',
  app_version TEXT NOT NULL DEFAULT '',
  os_version TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS feedback_created ON feedback(created_at);
CREATE TABLE IF NOT EXISTS feedback_image (
  feedback_id INTEGER NOT NULL REFERENCES feedback(id) ON DELETE CASCADE,
  name TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS feedback_image_fid ON feedback_image(feedback_id);
CREATE TABLE IF NOT EXISTS cluster (
  id TEXT PRIMARY KEY,
  report_key BLOB NOT NULL,
  subscribe_key BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  last_report_at INTEGER NOT NULL,
  sleep TEXT NOT NULL DEFAULT '',
  signed_off_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS cluster_last_report ON cluster(last_report_at);
CREATE TABLE IF NOT EXISTS subscription (
  cluster_id TEXT NOT NULL REFERENCES cluster(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL,
  platform TEXT NOT NULL,
  token TEXT NOT NULL,
  red INTEGER NOT NULL DEFAULT 0,
  yellow INTEGER NOT NULL DEFAULT 0,
  green INTEGER NOT NULL DEFAULT 0,
  details INTEGER NOT NULL DEFAULT 0,
  last_notified TEXT NOT NULL DEFAULT '',
  last_pushed TEXT NOT NULL DEFAULT '',
  last_push_at INTEGER NOT NULL DEFAULT 0,
  unreachable INTEGER NOT NULL DEFAULT 0,
  notice_min TEXT NOT NULL DEFAULT '',
  last_notice_push_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (cluster_id, device_id)
);
CREATE INDEX IF NOT EXISTS subscription_token ON subscription(token);
CREATE TABLE IF NOT EXISTS cve_list (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  body BLOB NOT NULL,
  etag TEXT NOT NULL,
  fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS release_list (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  body BLOB NOT NULL,
  etag TEXT NOT NULL,
  fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notice (
  cluster_id TEXT NOT NULL REFERENCES cluster(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  tag TEXT NOT NULL,
  level TEXT NOT NULL,
  blob TEXT NOT NULL,
  PRIMARY KEY (cluster_id, kind, tag)
);
CREATE TABLE IF NOT EXISTS notice_notified (
  cluster_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  tag TEXT NOT NULL,
  level TEXT NOT NULL,
  blob TEXT NOT NULL,
  PRIMARY KEY (cluster_id, device_id, kind, tag),
  FOREIGN KEY (cluster_id, device_id) REFERENCES subscription(cluster_id, device_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS cluster_settings (
  cluster_id TEXT PRIMARY KEY REFERENCES cluster(id) ON DELETE CASCADE,
  version INTEGER NOT NULL,
  blob TEXT NOT NULL
);
`

// schemaVersion: 3 = subscription.last_pushed; 4 = cluster.sleep,
// cluster.signed_off_at, subscription.unreachable; 5 = Tabelle cve_list (legt
// schema selbst an, kein eigener Migrationsschritt nötig); 6 = Tabellen notice
// und notice_notified (legt schema an), subscription.notice_min und
// subscription.last_notice_push_at; 7 = Tabelle cluster_settings (legt schema
// an, kein eigener Migrationsschritt nötig); 8 = Tabelle release_list (ebenso).
// Löschen von Cluster oder Anmeldung räumt
// die Zeilen per ON DELETE CASCADE mit ab (foreign_keys ist an).
const schemaVersion = 8

// Open öffnet (oder legt an) die Datenbank unter path. Die Datei ist nur
// für den Eigentümer lesbar (0600).
func Open(path string) (*Store, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open database file: %w", err)
	}
	_ = f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("chmod database file: %w", err)
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite: ein Schreiber; vermeidet "database is locked"
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	return &Store{db: db}, nil
}

// migrate ergänzt Spalten, die ältere Datenbanken noch nicht haben. Jeder
// Schritt prüft selbst, ob er nötig ist, und läuft so nur einmal.
func migrate(db *sql.DB) error {
	has, err := hasColumn(db, "subscription", "last_pushed")
	if err != nil {
		return err
	}
	if !has {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`ALTER TABLE subscription ADD COLUMN last_pushed TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
		// Bisher gepushte Rot/Gelb-Stände übernehmen, damit „wieder grün“ nach
		// dem Update nicht verloren geht.
		if _, err := tx.Exec(`UPDATE subscription SET last_pushed = last_notified
			WHERE last_push_at != 0 AND last_notified IN ('red', 'yellow')`); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	// Stand 4: feste Spalten mit Vorgabe, vorhandene Zeilen bleiben unverändert.
	for _, c := range []struct{ table, column, ddl string }{
		{"cluster", "sleep", `ALTER TABLE cluster ADD COLUMN sleep TEXT NOT NULL DEFAULT ''`},
		{"cluster", "signed_off_at", `ALTER TABLE cluster ADD COLUMN signed_off_at INTEGER NOT NULL DEFAULT 0`},
		{"subscription", "unreachable", `ALTER TABLE subscription ADD COLUMN unreachable INTEGER NOT NULL DEFAULT 0`},
		{"subscription", "notice_min", `ALTER TABLE subscription ADD COLUMN notice_min TEXT NOT NULL DEFAULT ''`},
		{"subscription", "last_notice_push_at", `ALTER TABLE subscription ADD COLUMN last_notice_push_at INTEGER NOT NULL DEFAULT 0`},
	} {
		has, err := hasColumn(db, c.table, c.column)
		if err != nil {
			return err
		}
		if !has {
			if _, err := db.Exec(c.ddl); err != nil {
				return err
			}
		}
	}
	_, err = db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
	return err
}

// identRE erlaubt nur SQL-Identifier (Buchstaben, Ziffern, Unterstrich,
// beginnend mit Buchstabe/Unterstrich): table und column landen als Literal
// im SQL-String, ein durchgereichter Wert wäre SQL-Injection.
var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	// table und column sind feste Konstanten dieses Pakets, nie Nutzereingabe;
	// die Prüfung macht das robust gegen zukünftige Refactors.
	if !identRE.MatchString(table) || !identRE.MatchString(column) {
		return false, fmt.Errorf("store: invalid identifier %q.%q", table, column)
	}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('` + table + `')`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Close schließt die Datenbank.
func (s *Store) Close() error { return s.db.Close() }

// InsertFeedback speichert f samt Bildnamen in einer Transaktion.
func (s *Store) InsertFeedback(ctx context.Context, f Feedback) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO feedback (created_at, text, email, app_version, os_version) VALUES (?, ?, ?, ?, ?)`,
		f.CreatedAt.UTC().UnixNano(), f.Text, f.Email, f.AppVersion, f.OSVersion)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, name := range f.Images {
		if _, err := tx.ExecContext(ctx, `INSERT INTO feedback_image (feedback_id, name) VALUES (?, ?)`, id, name); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// ListFeedback liefert alle Einträge, neueste zuerst.
func (s *Store) ListFeedback(ctx context.Context) ([]Feedback, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, created_at, text, email, app_version, os_version FROM feedback ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	var out []Feedback
	for rows.Next() {
		f, err := scan(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Images, err = s.images(ctx, s.db, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

// GetFeedback liefert einen Eintrag oder ErrNotFound.
func (s *Store) GetFeedback(ctx context.Context, id int64) (Feedback, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, created_at, text, email, app_version, os_version FROM feedback WHERE id = ?`, id)
	f, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Feedback{}, ErrNotFound
	}
	if err != nil {
		return Feedback{}, err
	}
	f.Images, err = s.images(ctx, s.db, id)
	return f, err
}

// DeleteFeedback löscht einen Eintrag und liefert seine Bildnamen, damit
// der Aufrufer die Dateien entfernt.
func (s *Store) DeleteFeedback(ctx context.Context, id int64) ([]string, error) {
	return s.deleteWhere(ctx, `id = ?`, id)
}

// DeleteOlderThan löscht alle Einträge vor cutoff und liefert deren Bildnamen.
func (s *Store) DeleteOlderThan(ctx context.Context, cutoff time.Time) ([]string, error) {
	imgs, err := s.deleteWhere(ctx, `created_at < ?`, cutoff.UTC().UnixNano())
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return imgs, err
}

func (s *Store) deleteWhere(ctx context.Context, where string, arg any) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	// where ist eine feste Konstante dieses Pakets, nie Nutzereingabe.
	rows, err := tx.QueryContext(ctx,
		`SELECT name FROM feedback_image WHERE feedback_id IN (SELECT id FROM feedback WHERE `+where+`)`, arg)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM feedback WHERE `+where, arg)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return names, tx.Commit()
}

// ImageNames liefert alle Bildnamen, auf die ein Eintrag verweist.
func (s *Store) ImageNames(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM feedback_image`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scan(r scanner) (Feedback, error) {
	var f Feedback
	var ns int64
	if err := r.Scan(&f.ID, &ns, &f.Text, &f.Email, &f.AppVersion, &f.OSVersion); err != nil {
		return Feedback{}, err
	}
	f.CreatedAt = time.Unix(0, ns).UTC()
	return f, nil
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) images(ctx context.Context, q querier, id int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM feedback_image WHERE feedback_id = ? ORDER BY rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Cluster ist ein Cluster, der Statusmeldungen schickt. Sleep ist die
// Schlafzeit als JSON ("" = keine); SignedOff ist die Nullzeit, solange sich
// der Agent seit der letzten Meldung nicht abgemeldet hat.
type Cluster struct {
	ID           string
	ReportKey    []byte
	SubscribeKey []byte
	LastReport   time.Time
	Sleep        string
	SignedOff    time.Time
}

// Subscription ist die Anmeldung eines Geräts für einen Cluster.
// LastNotified ist "", "green", "yellow", "red", "unreachable" oder
// "not_awake" (gepusht oder still vermerkt); Unreachable ist der Schalter für
// die Mitteilungen über einen Cluster, der sich nicht meldet; LastPushed ist der zuletzt tatsächlich gepushte Status ("" nach
// einem still vermerkten Grün); LastPushAt ist die Nullzeit, solange nie
// gepusht wurde.
type Subscription struct {
	ClusterID, DeviceID, Platform, Token string
	Red, Yellow, Green, Details          bool
	Unreachable                          bool
	LastNotified                         string
	LastPushed                           string
	LastPushAt                           time.Time
	// NoticeMin: Schwelle je Hinweisart (kind -> Stufe), nil = keine.
	NoticeMin map[string]string
	// LastNoticePushAt: letzter Push für Hinweise (eigene Sperrzeit).
	LastNoticePushAt time.Time
}

func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().UnixNano()
}

func fromNanos(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

// GetCluster liefert den Cluster oder ErrNotFound.
func (s *Store) GetCluster(ctx context.Context, id string) (Cluster, error) {
	c, err := scanCluster(s.db.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM cluster WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Cluster{}, ErrNotFound
	}
	return c, err
}

const clusterColumns = `id, report_key, subscribe_key, last_report_at, sleep, signed_off_at`

func scanCluster(r scanner) (Cluster, error) {
	var c Cluster
	var last, off int64
	if err := r.Scan(&c.ID, &c.ReportKey, &c.SubscribeKey, &last, &c.Sleep, &off); err != nil {
		return Cluster{}, err
	}
	c.LastReport, c.SignedOff = fromNanos(last), fromNanos(off)
	return c, nil
}

// listClusters: where ist eine feste Konstante dieses Pakets, nie Nutzereingabe.
func (s *Store) listClusters(ctx context.Context, where string, args ...any) ([]Cluster, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+clusterColumns+` FROM cluster WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cluster
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetSleep speichert die Schlafzeit als JSON ("" löscht sie); ErrNotFound bei
// unbekanntem Cluster.
func (s *Store) SetSleep(ctx context.Context, id, sleepJSON string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE cluster SET sleep = ? WHERE id = ?`, sleepJSON, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSignedOff merkt, wann sich der Agent abgemeldet hat. Die nächste Meldung
// (TouchCluster) hebt das auf.
func (s *Store) SetSignedOff(ctx context.Context, id string, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cluster SET signed_off_at = ? WHERE id = ?`, nanos(t), id)
	return err
}

// SilentClusters liefert die Cluster ohne Meldung seit before, bei denen
// mindestens ein Gerät mit dem Schalter noch keine Mitteilung darüber hat.
func (s *Store) SilentClusters(ctx context.Context, before time.Time) ([]Cluster, error) {
	return s.listClusters(ctx, `last_report_at < ? AND EXISTS (
		SELECT 1 FROM subscription WHERE cluster_id = cluster.id AND unreachable = 1
		  AND last_notified NOT IN ('unreachable', 'not_awake'))`, nanos(before))
}

// ClustersReportedBetween liefert die Cluster, deren letzte Meldung zwischen
// from und to liegt (beide Grenzen eingeschlossen).
func (s *Store) ClustersReportedBetween(ctx context.Context, from, to time.Time) ([]Cluster, error) {
	return s.listClusters(ctx, `last_report_at >= ? AND last_report_at <= ?`, nanos(from), nanos(to))
}

// CountReporting liefert die Zahl der Cluster mit einer Meldung seit since.
func (s *Store) CountReporting(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cluster WHERE last_report_at >= ?`, nanos(since)).Scan(&n)
	return n, err
}

// CreateCluster legt c an, sofern es weniger als max Cluster gibt (sonst
// ErrFull). Existiert die ID schon, kommt ErrExists.
func (s *Store) CreateCluster(ctx context.Context, c Cluster, max int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cluster WHERE id = ?)`, c.ID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrExists
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cluster`).Scan(&n); err != nil {
		return err
	}
	if n >= max {
		return ErrFull
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO cluster (id, report_key, subscribe_key, created_at, last_report_at) VALUES (?, ?, ?, ?, ?)`,
		c.ID, c.ReportKey, c.SubscribeKey, nanos(c.LastReport), nanos(c.LastReport)); err != nil {
		return err
	}
	return tx.Commit()
}

// TouchCluster setzt den Zeitpunkt der letzten Meldung und hebt eine
// Abmeldung auf.
func (s *Store) TouchCluster(ctx context.Context, id string, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cluster SET last_report_at = ?, signed_off_at = 0 WHERE id = ?`, nanos(t), id)
	return err
}

// CountClusters liefert die Zahl aller Cluster.
func (s *Store) CountClusters(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cluster`).Scan(&n)
	return n, err
}

// PutSubscription legt die Anmeldung an oder aktualisiert sie. Eine
// vorhandene Zeile behält last_notified und last_push_at und zählt nicht
// gegen maxPerCluster; ein neues Gerät bei vollem Cluster ergibt ErrFull,
// ein unbekannter Cluster ErrNotFound.
func (s *Store) PutSubscription(ctx context.Context, sub Subscription, maxPerCluster int) error {
	noticeMin := ""
	if len(sub.NoticeMin) > 0 {
		b, err := json.Marshal(sub.NoticeMin)
		if err != nil {
			return err
		}
		noticeMin = string(b)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cluster WHERE id = ?)`, sub.ClusterID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM subscription WHERE cluster_id = ? AND device_id = ?)`,
		sub.ClusterID, sub.DeviceID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		if _, err := tx.ExecContext(ctx,
			`UPDATE subscription SET platform = ?, token = ?, red = ?, yellow = ?, green = ?, details = ?, unreachable = ?, notice_min = ?
			 WHERE cluster_id = ? AND device_id = ?`,
			sub.Platform, sub.Token, sub.Red, sub.Yellow, sub.Green, sub.Details, sub.Unreachable, noticeMin, sub.ClusterID, sub.DeviceID); err != nil {
			return err
		}
		return tx.Commit()
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscription WHERE cluster_id = ?`, sub.ClusterID).Scan(&n); err != nil {
		return err
	}
	if n >= maxPerCluster {
		return ErrFull
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subscription (cluster_id, device_id, platform, token, red, yellow, green, details, unreachable, notice_min, last_notified, last_push_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0)`,
		sub.ClusterID, sub.DeviceID, sub.Platform, sub.Token, sub.Red, sub.Yellow, sub.Green, sub.Details, sub.Unreachable, noticeMin); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteSubscription entfernt die Anmeldung; fehlt sie, ist das kein Fehler.
func (s *Store) DeleteSubscription(ctx context.Context, clusterID, deviceID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM subscription WHERE cluster_id = ? AND device_id = ?`, clusterID, deviceID)
	return err
}

// ListSubscriptions liefert alle Anmeldungen eines Clusters.
func (s *Store) ListSubscriptions(ctx context.Context, clusterID string) ([]Subscription, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT cluster_id, device_id, platform, token, red, yellow, green, details, unreachable, last_notified, last_pushed, last_push_at, notice_min, last_notice_push_at
		 FROM subscription WHERE cluster_id = ? ORDER BY device_id`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var sub Subscription
		var ns, nns int64
		var min string
		if err := rows.Scan(&sub.ClusterID, &sub.DeviceID, &sub.Platform, &sub.Token, &sub.Red, &sub.Yellow,
			&sub.Green, &sub.Details, &sub.Unreachable, &sub.LastNotified, &sub.LastPushed, &ns, &min, &nns); err != nil {
			return nil, err
		}
		sub.LastPushAt, sub.LastNoticePushAt = fromNanos(ns), fromNanos(nns)
		if min != "" {
			if err := json.Unmarshal([]byte(min), &sub.NoticeMin); err != nil {
				return nil, fmt.Errorf("notice_min of %s/%s: %w", sub.ClusterID, sub.DeviceID, err)
			}
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// MarkNotified merkt, welcher Status dem Gerät zuletzt gepusht wurde und wann.
func (s *Store) MarkNotified(ctx context.Context, clusterID, deviceID, status string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE subscription SET last_notified = ?, last_pushed = ?, last_push_at = ? WHERE cluster_id = ? AND device_id = ?`,
		status, status, nanos(at), clusterID, deviceID)
	return err
}

// SetLastNotified merkt den Status, ohne dass ein Push ging (Gerät hat den
// Schalter aus). last_push_at bleibt, damit keine Sperrzeit beginnt;
// last_pushed bleibt ebenfalls, außer bei Grün: Ein still vermerktes Grün
// schließt die rote/gelbe Phase ab, ein späteres Grün geht nicht noch einmal raus.
func (s *Store) SetLastNotified(ctx context.Context, clusterID, deviceID, status string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE subscription SET last_notified = ?,
		   last_pushed = CASE WHEN ? = 'green' THEN '' ELSE last_pushed END
		 WHERE cluster_id = ? AND device_id = ?`,
		status, status, clusterID, deviceID)
	return err
}

// DeleteByToken entfernt alle Anmeldungen mit diesem Token (jeder Cluster).
func (s *Store) DeleteByToken(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM subscription WHERE token = ?`, token)
	return err
}

// DeleteStaleClusters löscht Cluster ohne Meldung seit before samt ihrer
// Anmeldungen und liefert die Zahl der entfernten Cluster.
func (s *Store) DeleteStaleClusters(ctx context.Context, before time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM cluster WHERE last_report_at < ?`, nanos(before))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// SaveCVEList ersetzt die gespeicherte CVE-Liste (es gibt immer höchstens eine).
func (s *Store) SaveCVEList(ctx context.Context, body []byte, etag string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO cve_list (id, body, etag, fetched_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET body = excluded.body, etag = excluded.etag, fetched_at = excluded.fetched_at`,
		body, etag, at.UTC().UnixNano())
	return err
}

// LoadCVEList liefert die gespeicherte CVE-Liste; ErrNotFound, wenn es noch
// keine gibt.
func (s *Store) LoadCVEList(ctx context.Context) (body []byte, etag string, at time.Time, err error) {
	return scanList(s.db.QueryRowContext(ctx, `SELECT body, etag, fetched_at FROM cve_list WHERE id = 1`))
}

// ReleaseLists hält die Liste der Kubernetes-Versionen; die Methoden heißen wie
// bei der CVE-Liste, damit beide denselben Feed nutzen.
type ReleaseLists struct{ S *Store }

// SaveCVEList ersetzt die gespeicherte Versionsliste (höchstens eine).
func (r ReleaseLists) SaveCVEList(ctx context.Context, body []byte, etag string, at time.Time) error {
	_, err := r.S.db.ExecContext(ctx,
		`INSERT INTO release_list (id, body, etag, fetched_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET body = excluded.body, etag = excluded.etag, fetched_at = excluded.fetched_at`,
		body, etag, at.UTC().UnixNano())
	return err
}

// LoadCVEList liefert die gespeicherte Versionsliste; ErrNotFound, wenn es
// noch keine gibt.
func (r ReleaseLists) LoadCVEList(ctx context.Context) (body []byte, etag string, at time.Time, err error) {
	return scanList(r.S.db.QueryRowContext(ctx, `SELECT body, etag, fetched_at FROM release_list WHERE id = 1`))
}

func scanList(row *sql.Row) (body []byte, etag string, at time.Time, err error) {
	var ns int64
	err = row.Scan(&body, &etag, &ns)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", time.Time{}, ErrNotFound
	}
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return body, etag, time.Unix(0, ns).UTC(), nil
}

// Notice ist ein Hinweis, wie ihn das Relay sieht: nur Art, Tag, Stufe und
// verschlüsselter Text, nie Klartext.
type Notice struct{ Kind, Tag, Level, Blob string }

// Notices liefert die offenen Hinweise eines Clusters einer Art, nach Tag sortiert.
func (s *Store) Notices(ctx context.Context, clusterID, kind string) ([]Notice, error) {
	return queryNotices(ctx, s.db,
		`SELECT kind, tag, level, blob FROM notice WHERE cluster_id = ? AND kind = ? ORDER BY tag`, clusterID, kind)
}

// NoticesNotified liefert die Hinweise einer Art, die dem Gerät schon gemeldet wurden.
func (s *Store) NoticesNotified(ctx context.Context, clusterID, deviceID, kind string) ([]Notice, error) {
	return queryNotices(ctx, s.db,
		`SELECT kind, tag, level, blob FROM notice_notified WHERE cluster_id = ? AND device_id = ? AND kind = ? ORDER BY tag`,
		clusterID, deviceID, kind)
}

func queryNotices(ctx context.Context, db *sql.DB, q string, args ...any) ([]Notice, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notice
	for rows.Next() {
		var n Notice
		if err := rows.Scan(&n.Kind, &n.Tag, &n.Level, &n.Blob); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ReplaceNotices entfernt die Tags in remove und legt add an (ein vorhandener
// Tag wird überschrieben), alles in einer Transaktion. Die Art kommt aus
// kind, nicht aus add.
func (s *Store) ReplaceNotices(ctx context.Context, clusterID, kind string, add []Notice, remove []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, tag := range remove {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notice WHERE cluster_id = ? AND kind = ? AND tag = ?`, clusterID, kind, tag); err != nil {
			return err
		}
	}
	for _, n := range add {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notice (cluster_id, kind, tag, level, blob) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(cluster_id, kind, tag) DO UPDATE SET level = excluded.level, blob = excluded.blob`,
			clusterID, kind, n.Tag, n.Level, n.Blob); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkNoticesNotified vermerkt für das Gerät die neu gemeldeten Hinweise (add,
// überschreibt Stufe und Text) und streicht die in remove; at wird zur Zeit
// des letzten Hinweis-Pushs der Anmeldung. Gibt es die Anmeldung nicht, ist
// das ein Fehler (Fremdschlüssel).
func (s *Store) MarkNoticesNotified(ctx context.Context, clusterID, deviceID, kind string, add []Notice, remove []string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, tag := range remove {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM notice_notified WHERE cluster_id = ? AND device_id = ? AND kind = ? AND tag = ?`,
			clusterID, deviceID, kind, tag); err != nil {
			return err
		}
	}
	for _, n := range add {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO notice_notified (cluster_id, device_id, kind, tag, level, blob) VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT(cluster_id, device_id, kind, tag) DO UPDATE SET level = excluded.level, blob = excluded.blob`,
			clusterID, deviceID, kind, n.Tag, n.Level, n.Blob); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE subscription SET last_notice_push_at = ? WHERE cluster_id = ? AND device_id = ?`,
		nanos(at), clusterID, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// ForgetNotice entfernt den Tag still: den offenen Hinweis und alle
// Gerätevermerke dazu (zurückgezogen, ohne Mitteilung).
func (s *Store) ForgetNotice(ctx context.Context, clusterID, kind, tag string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`DELETE FROM notice_notified WHERE cluster_id = ? AND kind = ? AND tag = ?`,
		`DELETE FROM notice WHERE cluster_id = ? AND kind = ? AND tag = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, clusterID, kind, tag); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ErrStale: Die Version der Einstellungen ist nicht höher als die gespeicherte.
var ErrStale = errors.New("version not higher than stored")

// SaveSettings legt den (für den Relay undurchsichtigen) Einstellungs-Blob
// eines Clusters ab, aber nur mit höherer Version als gespeichert. Sonst
// ErrStale und die gespeicherte Version in stored.
func (s *Store) SaveSettings(ctx context.Context, clusterID string, version int64, blob string) (stored int64, err error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO cluster_settings (cluster_id, version, blob) VALUES (?, ?, ?)
		 ON CONFLICT(cluster_id) DO UPDATE SET version = excluded.version, blob = excluded.blob
		 WHERE excluded.version > cluster_settings.version`,
		clusterID, version, blob)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return version, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT version FROM cluster_settings WHERE cluster_id = ?`, clusterID).Scan(&stored)
	if err != nil {
		return 0, err
	}
	return stored, ErrStale
}

// LoadSettings liefert Version und Blob; ErrNotFound, wenn nichts gespeichert ist.
func (s *Store) LoadSettings(ctx context.Context, clusterID string) (version int64, blob string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT version, blob FROM cluster_settings WHERE cluster_id = ?`, clusterID).Scan(&version, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	return version, blob, err
}
