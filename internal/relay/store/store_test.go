package store

import (
	"context"
	"errors"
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
