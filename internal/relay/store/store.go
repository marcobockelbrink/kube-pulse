// Package store hält die Daten des Relay-Servers in einer SQLite-Datei
// (reines Go, ohne cgo). Alle Abfragen sind parametrisiert.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	_ "modernc.org/sqlite" // SQLite-Treiber "sqlite"
)

// ErrNotFound: kein Eintrag mit dieser Nummer.
var ErrNotFound = errors.New("not found")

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
PRAGMA user_version = 1;
`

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
	return &Store{db: db}, nil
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
