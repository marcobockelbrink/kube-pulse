// Package cvefeed lädt die CVE-Daten zum Kubernetes-Kern (OSV und den
// offiziellen Kubernetes-Feed), wandelt sie in eine cve.List und liefert sie
// unter GET /v1/cve/kubernetes aus.
//
// Ablauf: alle paar Stunden beide Quellen abfragen, über die CVE-Nummer
// zusammenführen (OSV gewinnt, der Feed ergänzt fehlende), als JSON mit ETag
// speichern und ausliefern. Schlägt eine Quelle fehl oder ist das Ergebnis
// leer, bleibt die letzte gute Liste unverändert stehen.
package cvefeed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
)

// Source liefert CVE-Einträge aus einer Quelle.
type Source interface {
	Fetch(ctx context.Context) ([]cve.Entry, error)
}

// ListStore hält die letzte gute Liste über Neustarts hinweg.
type ListStore interface {
	SaveCVEList(ctx context.Context, body []byte, etag string, at time.Time) error
	LoadCVEList(ctx context.Context) (body []byte, etag string, at time.Time, err error)
}

// fetchTimeout begrenzt einen ganzen Abruf (alle Quellen).
const fetchTimeout = 2 * time.Minute

// Feed hält die aktuelle Liste im Speicher und erneuert sie.
type Feed struct {
	src Source
	st  ListStore
	now func() time.Time
	log *slog.Logger

	mu      sync.RWMutex
	body    []byte
	etag    string
	fetched time.Time
}

// New legt den Feed an und übernimmt eine gespeicherte Liste, falls
// vorhanden, damit die Route nach einem Neustart sofort antwortet.
func New(src Source, st ListStore, now func() time.Time, log *slog.Logger) *Feed {
	f := &Feed{src: src, st: st, now: now, log: log}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if body, etag, at, err := st.LoadCVEList(ctx); err == nil && len(body) > 0 && etag != "" {
		f.body, f.etag, f.fetched = body, etag, at
	}
	return f
}

// Current liefert die aktuelle Liste; ok ist false, solange es noch keine gibt.
func (f *Feed) Current() (body []byte, etag string, ok bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.body, f.etag, f.body != nil
}

// Run erneuert die Liste alle every, bis ctx endet. Ist die gespeicherte
// Liste jünger als every, wartet der erste Abruf entsprechend.
func (f *Feed) Run(ctx context.Context, every time.Duration) {
	timer := time.NewTimer(f.firstDelay(every))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if err := f.Refresh(ctx); err != nil && ctx.Err() == nil {
			f.log.Error("cve list refresh failed, keeping last good list", "err", err)
		}
		timer.Reset(every)
	}
}

func (f *Feed) firstDelay(every time.Duration) time.Duration {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.body == nil {
		return 0
	}
	if d := f.fetched.Add(every).Sub(f.now()); d > 0 {
		return d
	}
	return 0
}

// Refresh fragt die Quelle ab und ersetzt die Liste nur bei Erfolg mit
// mindestens einem Eintrag.
func (f *Feed) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	entries, err := f.src.Fetch(ctx)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	if len(entries) == 0 {
		return errors.New("fetch: no entries")
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	at := f.now().UTC()
	body, err := json.Marshal(cve.List{Generated: at, Entries: entries})
	if err != nil {
		return err
	}
	etag := etagOf(body)
	f.mu.Lock()
	f.body, f.etag, f.fetched = body, etag, at
	f.mu.Unlock()
	if err := f.st.SaveCVEList(ctx, body, etag, at); err != nil {
		// Ausgeliefert wird die neue Liste trotzdem; nur ein Neustart fiele
		// auf die ältere zurück.
		f.log.Error("cve list: save failed", "err", err)
	}
	f.log.Info("cve list refreshed", "entries", len(entries))
	return nil
}

// etagOf ist die Hex-Form der ersten 16 Byte von SHA-256(body).
func etagOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

type merged struct{ primary, secondary Source }

// Merge führt zwei Quellen über die CVE-Nummer zusammen: Einträge aus
// primary gewinnen, secondary ergänzt nur fehlende Nummern. Schlägt eine
// Quelle fehl, schlägt der ganze Abruf fehl (keine halbe Liste).
func Merge(primary, secondary Source) Source { return merged{primary, secondary} }

func (m merged) Fetch(ctx context.Context) ([]cve.Entry, error) {
	type result struct {
		entries []cve.Entry
		err     error
	}
	sec := make(chan result, 1)
	go func() {
		e, err := m.secondary.Fetch(ctx)
		sec <- result{e, err}
	}()
	out, err := m.primary.Fetch(ctx)
	s := <-sec
	if err != nil {
		return nil, err
	}
	if s.err != nil {
		return nil, s.err
	}
	seen := make(map[string]bool, len(out))
	for _, e := range out {
		seen[e.ID] = true
	}
	for _, e := range s.entries {
		if !seen[e.ID] {
			seen[e.ID] = true
			out = append(out, e)
		}
	}
	return out, nil
}
