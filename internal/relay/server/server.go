// Package server baut den HTTP-Server des Relays: Routen (Feedback, Push, CVE-Liste),
// Zeitgrenzen, Datenablage, Notifier und den täglichen Aufräumlauf.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/feedback"
	"github.com/kubemobadmin/kube-pulse/internal/relay/httpx"
	"github.com/kubemobadmin/kube-pulse/internal/relay/notify"
	"github.com/kubemobadmin/kube-pulse/internal/relay/pushapi"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/releasefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/selfcheck"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	// Feedback wird nach 12 Monaten gelöscht.
	retention = 365 * 24 * time.Hour
	// Höchstzahl gemerkter Schlüssel je Rate-Grenze und Tag.
	maxKeys = 100_000
	// Cluster ohne Meldung seit 90 Tagen werden samt Anmeldungen gelöscht.
	clusterRetention = 90 * 24 * time.Hour
	// Push-Grenzen: Cluster gesamt, Geräte je Cluster, neue Cluster je IP und Tag.
	maxClusters      = 100_000
	maxDevices       = 50
	newClustersPerIP = 10
	// Abrufe je Liste (CVE, Kubernetes-Versionen), IP und Tag. Agents holen sie alle paar
	// Stunden; viele Cluster hinter einer NAT-Adresse sollen trotzdem passen.
	cveFetchesPerIP = 500
)

// Config stellt den Server ein.
type Config struct {
	Listen         string
	DataDir        string
	TrustedProxies []netip.Prefix
	Log            *slog.Logger
	// Senders verschickt Pushes je Plattform ("ios" = APNs, "android" = FCM).
	// Leer schaltet Push ab (503 push_unavailable); fehlt nur eine
	// Plattform, nimmt der Relay deren Anmeldungen mit 503 nicht an.
	Senders deliver.Router
	// PublicURL ist die öffentliche Adresse des Relays (https://…, ohne Pfad).
	// Gesetzt prüft der Relay darüber, ob er von außen erreichbar ist, und
	// hält sonst die Mitteilungen über stille Cluster zurück (selfcheck).
	PublicURL string
	// CVEEvery ist der Abstand, in dem der Relay die CVE-Liste neu lädt;
	// 0 schaltet die Liste ab (GET /v1/cve/kubernetes antwortet dann 404).
	CVEEvery time.Duration
	// CVEOSVURL ist die Basisadresse der OSV-API, CVEFeedURL der offizielle
	// Kubernetes-CVE-Feed (beide http/https, nur mit CVEEvery > 0 genutzt).
	CVEOSVURL  string
	CVEFeedURL string
	// ReleasesEvery ist der Abstand, in dem der Relay die Liste der
	// Kubernetes-Versionen neu lädt; 0 schaltet sie ab (404).
	ReleasesEvery time.Duration
	// ReleaseScheduleURL und ReleaseEOLURL sind die Dateien des
	// Kubernetes-Projekts dazu (nur mit ReleasesEvery > 0 genutzt).
	ReleaseScheduleURL string
	ReleaseEOLURL      string
	// selfCheckInterval verkürzt in Tests den Abstand der Selbstprüfung.
	selfCheckInterval time.Duration
}

// notifierConfig stellt den Notifier ein; mit Selbstprüfung fragt er sie, ob
// der Relay blind ist.
func notifierConfig(cfg Config, st *store.Store, now func() time.Time, self *selfcheck.Monitor) notify.Config {
	c := notify.Config{Store: st, Sender: cfg.Senders, Now: now, Log: cfg.Log}
	if self != nil {
		c.Blind = self.Blind
	}
	return c
}

// New öffnet die Daten unter cfg.DataDir (muss existieren und beschreibbar
// sein), startet den Aufräumlauf und – mit cfg.Senders – den Notifier und
// liefert den Server. closeFn beendet beide und schließt die Datenbank.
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
	var self *selfcheck.Monitor
	if cfg.PublicURL != "" {
		if self, err = selfcheck.New(selfcheck.Config{URL: cfg.PublicURL, Log: cfg.Log, Interval: cfg.selfCheckInterval}); err != nil {
			return nil, nil, err
		}
	}
	if cfg.CVEEvery > 0 {
		if err := checkSourceURL(cfg.CVEOSVURL); err != nil {
			return nil, nil, fmt.Errorf("cve osv url: %w", err)
		}
		if err := checkSourceURL(cfg.CVEFeedURL); err != nil {
			return nil, nil, fmt.Errorf("cve feed url: %w", err)
		}
	}
	if cfg.ReleasesEvery > 0 {
		if err := checkSourceURL(cfg.ReleaseScheduleURL); err != nil {
			return nil, nil, fmt.Errorf("release schedule url: %w", err)
		}
		if err := checkSourceURL(cfg.ReleaseEOLURL); err != nil {
			return nil, nil, fmt.Errorf("release eol url: %w", err)
		}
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
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup

	mux := http.NewServeMux()
	mux.Handle("/v1/feedback", fb)
	if len(cfg.Senders) > 0 {
		if self != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				self.Run(ctx)
			}()
		} else {
			cfg.Log.Info("self-check disabled: no public URL configured")
		}
		n := notify.New(notifierConfig(cfg, st, now, self))
		(&pushapi.Handler{
			Store:       st,
			Notifier:    n,
			Trusted:     cfg.TrustedProxies,
			Now:         now,
			Log:         cfg.Log,
			NewPerIP:    ratelimit.NewDaily(newClustersPerIP, maxKeys, now),
			MaxClusters: maxClusters,
			MaxDevices:  maxDevices,
			Platforms:   cfg.Senders.Has,
		}).Register(mux)
		wg.Add(1)
		go func() {
			defer wg.Done()
			n.Run(ctx)
		}()
	} else {
		cfg.Log.Info("push disabled: neither APNs nor FCM configured")
		pushapi.Unavailable(mux)
		self = nil // ohne Push gibt es nichts zurückzuhalten
	}
	if cfg.CVEEvery > 0 {
		client := cvefeed.NewHTTPClient()
		src := cvefeed.Merge(cvefeed.NewOSV(client, cfg.CVEOSVURL), cvefeed.NewOfficialFeed(client, cfg.CVEFeedURL), cfg.Log)
		feed := cvefeed.New(src, st, now, cfg.Log)
		mux.Handle(cvefeed.Route, &cvefeed.Handler{
			Feed:    feed,
			PerIP:   ratelimit.NewDaily(cveFetchesPerIP, maxKeys, now),
			Trusted: cfg.TrustedProxies,
			Now:     now,
			Log:     cfg.Log,
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			feed.Run(ctx, cfg.CVEEvery)
		}()
	} else {
		cfg.Log.Info("cve list disabled")
	}
	if cfg.ReleasesEvery > 0 {
		feed := releasefeed.New(cvefeed.NewHTTPClient(), cfg.ReleaseScheduleURL, cfg.ReleaseEOLURL, store.ReleaseLists{S: st}, now, cfg.Log)
		mux.Handle(releasefeed.Route, &cvefeed.Handler{
			Feed:        feed,
			PerIP:       ratelimit.NewDaily(cveFetchesPerIP, maxKeys, now),
			Trusted:     cfg.TrustedProxies,
			Now:         now,
			Log:         cfg.Log,
			Unavailable: releasefeed.ErrorCode,
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			feed.Run(ctx, cfg.ReleasesEvery)
		}()
	} else {
		cfg.Log.Info("release list disabled")
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if self != nil {
			self.Answer(w.Header(), r)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		httpx.Problem(w, http.StatusNotFound, "not_found", 0)
	})

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           httpx.Secure(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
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
		wg.Wait()
		_ = st.Close()
	}
	return srv, closeFn, nil
}

// checkSourceURL lässt nur absolute https-Adressen mit Host zu; http nur an
// die eigene Maschine (localhost, 127.0.0.0/8, ::1), etwa für Tests oder
// einen lokalen Spiegel. Die Fehlermeldung nennt den Wert nicht.
func checkSourceURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return errors.New("must be an absolute https URL")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if ip, err := netip.ParseAddr(h); h == "localhost" || (err == nil && ip.IsLoopback()) {
			return nil
		}
	}
	return errors.New("must be an absolute https URL (http only for loopback)")
}

// Cleanup löscht Feedback, das älter als 12 Monate ist, samt Bildern,
// leert den Export-Ordner (Kopien für `feedback show`) und entfernt
// Bilddateien ohne Eintrag (etwa nach einem Absturz zwischen Schreiben und
// Speichern), sofern sie älter als eine Stunde sind. Push-Cluster ohne
// Meldung seit 90 Tagen fallen samt Anmeldungen weg.
func Cleanup(ctx context.Context, st *store.Store, imgDir string, now time.Time, log *slog.Logger) error {
	if err := cleanupOld(ctx, st, imgDir, now, log); err != nil {
		return err
	}
	n, err := st.DeleteStaleClusters(ctx, now.Add(-clusterRetention))
	if err != nil {
		return err
	}
	if n > 0 {
		log.Info("cleanup removed stale push clusters", "count", n)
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
