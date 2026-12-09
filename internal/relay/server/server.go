// Package server baut den HTTP-Server des Relays: Routen, Zeitgrenzen,
// Datenablage und den täglichen Aufräumlauf.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/feedback"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	// Feedback wird nach 12 Monaten gelöscht.
	retention = 365 * 24 * time.Hour
	// Höchstzahl gemerkter Schlüssel je Rate-Grenze und Tag.
	maxKeys = 100_000
)

// Config stellt den Server ein.
type Config struct {
	Listen         string
	DataDir        string
	TrustedProxies []netip.Prefix
	Log            *slog.Logger
}

// New öffnet die Daten unter cfg.DataDir (muss existieren und beschreibbar
// sein), startet den Aufräumlauf und liefert den Server. closeFn beendet
// den Aufräumlauf und schließt die Datenbank.
func New(cfg Config) (*http.Server, func(), error) {
	fi, err := os.Stat(cfg.DataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("data dir: %w", err)
	}
	if !fi.IsDir() {
		return nil, nil, fmt.Errorf("data dir %s is not a directory", cfg.DataDir)
	}
	imgDir := filepath.Join(cfg.DataDir, "images")
	if err := os.Mkdir(imgDir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, nil, fmt.Errorf("image dir: %w", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "relay.db"))
	if err != nil {
		return nil, nil, err
	}

	now := time.Now
	fb := &feedback.Handler{
		Store:      st,
		ImageDir:   imgDir,
		PerInstall: ratelimit.NewDaily(5, maxKeys, now),
		PerIP:      ratelimit.NewDaily(20, maxKeys, now),
		Trusted:    cfg.TrustedProxies,
		Now:        now,
		Log:        cfg.Log,
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/feedback", fb)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "not_found"})
	})

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			if err := Cleanup(ctx, st, imgDir, now(), cfg.Log); err != nil && ctx.Err() == nil {
				cfg.Log.Error("cleanup failed", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	closeFn := func() {
		cancel()
		<-done
		_ = st.Close()
	}
	return srv, closeFn, nil
}

// Cleanup löscht Feedback, das älter als 12 Monate ist, samt Bildern,
// leert den Export-Ordner (Kopien für `feedback show`) und entfernt
// Bilddateien ohne Eintrag (etwa nach einem Absturz zwischen Schreiben und
// Speichern), sofern sie älter als eine Stunde sind.
func Cleanup(ctx context.Context, st *store.Store, imgDir string, now time.Time, log *slog.Logger) error {
	if err := cleanupOld(ctx, st, imgDir, now, log); err != nil {
		return err
	}
	exportDir := filepath.Join(filepath.Dir(imgDir), "export")
	if err := os.RemoveAll(exportDir); err != nil {
		log.Error("cleanup: remove exports failed", "err", err)
	}
	return removeOrphans(ctx, st, imgDir, now, log)
}

func removeOrphans(ctx context.Context, st *store.Store, imgDir string, now time.Time, log *slog.Logger) error {
	known, err := st.ImageNames(ctx)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(imgDir)
	if err != nil {
		return err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || known[e.Name()] {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < time.Hour {
			continue
		}
		if err := os.Remove(filepath.Join(imgDir, e.Name())); err == nil {
			removed++
		}
	}
	if removed > 0 {
		log.Info("cleanup removed orphaned images", "count", removed)
	}
	return nil
}

func cleanupOld(ctx context.Context, st *store.Store, imgDir string, now time.Time, log *slog.Logger) error {
	names, err := st.DeleteOlderThan(ctx, now.Add(-retention))
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := os.Remove(filepath.Join(imgDir, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Error("cleanup: remove image failed", "err", err)
		}
	}
	if len(names) > 0 {
		log.Info("cleanup removed old feedback images", "count", len(names))
	}
	return nil
}
