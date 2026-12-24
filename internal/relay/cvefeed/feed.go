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

// Build baut eine neue Liste (JSON) mit dem Zeitstempel at und nennt die Zahl
// ihrer Einträge. Ohne Einträge oder mit Fehler bleibt die bisherige stehen.
type Build func(ctx context.Context, at time.Time) (body []byte, entries int, err error)

// Feed hält die aktuelle Liste im Speicher und erneuert sie.
type Feed struct {
	name  string // für das Log
	build Build
	st    ListStore
	now   func() time.Time
	log   *slog.Logger

	mu      sync.RWMutex
	body    []byte
	etag    string
	fetched time.Time
}

// New legt den Feed der CVE-Liste an.
func New(src Source, st ListStore, now func() time.Time, log *slog.Logger) *Feed {
	return NewList("cve list", func(ctx context.Context, at time.Time) ([]byte, int, error) {
		entries, err := src.Fetch(ctx)
		if err != nil {
			return nil, 0, fmt.Errorf("fetch: %w", err)
		}
		sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
		body, err := json.Marshal(cve.List{Generated: at, Entries: entries})
		return body, len(entries), err
	}, st, now, log)
}

// NewList legt einen Feed für eine beliebige Liste an und übernimmt eine
// gespeicherte, falls vorhanden, damit die Route nach einem Neustart sofort
// antwortet. name steht im Log.
func NewList(name string, build Build, st ListStore, now func() time.Time, log *slog.Logger) *Feed {
	f := &Feed{name: name, build: build, st: st, now: now, log: log}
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
			f.log.Error(f.name+" refresh failed, keeping last good list", "err", err)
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
	at := f.now().UTC()
	body, entries, err := f.build(ctx, at)
	if err != nil {
		return err
	}
	if entries == 0 {
		return errors.New("fetch: no entries")
	}
	etag := etagOf(body)
	f.mu.Lock()
	f.body, f.etag, f.fetched = body, etag, at
	f.mu.Unlock()
	if err := f.st.SaveCVEList(ctx, body, etag, at); err != nil {
		// Ausgeliefert wird die neue Liste trotzdem; nur ein Neustart fiele
		// auf die ältere zurück.
		f.log.Error(f.name+": save failed", "err", err)
	}
	f.log.Info(f.name+" refreshed", "entries", entries)
	return nil
}

// etagOf ist die Hex-Form der ersten 16 Byte von SHA-256(body).
func etagOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

type merged struct {
	primary, secondary Source
	log                *slog.Logger
}

// Merge führt OSV (primary) und den offiziellen Feed (secondary) über die
// CVE-Nummer zusammen. Hat primary die CVE, bleiben deren Schweregrad und
// Bereiche (fehlen sie dort, kommen sie aus dem Feed); die Komponente nimmt
// die sicherere Quelle: Versionszeilen im Feed vor Go-Importpfaden vor
// Stichworten. Ohne erkannte Kern-Komponente fällt eine CVE weg (Info-Zeile).
// Schlägt eine Quelle fehl, schlägt der ganze Abruf fehl (keine halbe Liste).
func Merge(primary, secondary Source, log *slog.Logger) Source {
	return merged{primary, secondary, log}
}

// fetchCandidates fragt src ab; einfache Quellen gelten als sicher.
func fetchCandidates(ctx context.Context, src Source) ([]candidate, error) {
	if cs, ok := src.(candidateSource); ok {
		return cs.candidates(ctx)
	}
	es, err := src.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]candidate, len(es))
	for i, e := range es {
		out[i] = candidate{e: e, level: levelLines, sevKnown: true}
	}
	return out, nil
}

func (m merged) Fetch(ctx context.Context) ([]cve.Entry, error) {
	type result struct {
		cs  []candidate
		err error
	}
	sec := make(chan result, 1)
	go func() {
		cs, err := fetchCandidates(ctx, m.secondary)
		sec <- result{cs, err}
	}()
	prim, err := fetchCandidates(ctx, m.primary)
	s := <-sec
	if err != nil {
		return nil, err
	}
	if s.err != nil {
		return nil, s.err
	}
	byID := make(map[string]candidate, len(s.cs))
	for _, c := range s.cs {
		byID[c.e.ID] = c
	}
	seen := map[string]bool{}
	out := []cve.Entry{}
	for _, p := range prim {
		seen[p.e.ID] = true
		if f, ok := byID[p.e.ID]; ok {
			if f.level > p.level {
				p.e.Component, p.level = f.e.Component, f.level
			}
			if len(p.e.Ranges) == 0 && len(f.e.Ranges) > 0 {
				p.e.Ranges = f.e.Ranges
			}
			if !p.sevKnown && f.sevKnown {
				p.e.Severity = f.e.Severity
			}
		}
		if p.e.Component == "" {
			m.log.Info("cve: no core component recognised, dropped", "id", p.e.ID)
			continue
		}
		out = append(out, p.e)
	}
	for _, c := range s.cs {
		if !seen[c.e.ID] && c.e.Component != "" {
			seen[c.e.ID] = true
			out = append(out, c.e)
		}
	}
	return out, nil
}
