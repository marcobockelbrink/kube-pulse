// Package releasefeed lädt die Liste der Kubernetes-Versionen (neuester Patch
// und Ende des Supports je Version) aus den offiziellen Dateien des
// Kubernetes-Projekts und liefert sie unter GET /v1/kubernetes/releases aus.
// Erneuern, Speichern und Ausliefern übernimmt cvefeed.
package releasefeed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/kubemobadmin/kube-pulse/internal/k8srelease"
	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
)

const (
	// Route ist der öffentliche Pfad der Liste.
	Route = "/v1/kubernetes/releases"
	// ErrorCode meldet die Route, solange es noch keine Liste gibt.
	ErrorCode = "release_list_unavailable"

	// DefaultScheduleURL nennt die unterstützten Versionen mit ihren Patches,
	// DefaultEOLURL die beendeten.
	DefaultScheduleURL = "https://raw.githubusercontent.com/kubernetes/website/main/data/releases/schedule.yaml"
	DefaultEOLURL      = "https://raw.githubusercontent.com/kubernetes/website/main/data/releases/eol.yaml"

	maxFile     = 1 << 20
	maxReleases = 100
)

var (
	minorRE = regexp.MustCompile(`^1\.\d{1,3}$`)
	patchRE = regexp.MustCompile(`^1\.\d{1,3}\.\d{1,3}$`)
)

type patch struct {
	Release    string `yaml:"release"`
	TargetDate string `yaml:"targetDate"`
}

type schedule struct {
	Schedules []struct {
		Release         string  `yaml:"release"`
		ReleaseDate     string  `yaml:"releaseDate"`
		EndOfLifeDate   string  `yaml:"endOfLifeDate"`
		PreviousPatches []patch `yaml:"previousPatches"`
	} `yaml:"schedules"`
}

type endOfLife struct {
	Branches []struct {
		Release           string `yaml:"release"`
		EndOfLifeDate     string `yaml:"endOfLifeDate"`
		FinalPatchRelease string `yaml:"finalPatchRelease"`
	} `yaml:"branches"`
}

// New legt den Feed an; Run erneuert ihn, die Route bedient cvefeed.Handler.
func New(client *http.Client, scheduleURL, eolURL string, st cvefeed.ListStore, now func() time.Time, log *slog.Logger) *cvefeed.Feed {
	return cvefeed.NewList("release list", func(ctx context.Context, at time.Time) ([]byte, int, error) {
		sched, err := fetch(ctx, client, scheduleURL)
		if err != nil {
			return nil, 0, fmt.Errorf("schedule: %w", err)
		}
		eol, err := fetch(ctx, client, eolURL)
		if err != nil {
			return nil, 0, fmt.Errorf("eol: %w", err)
		}
		releases, err := parse(sched, eol, at)
		if err != nil {
			return nil, 0, err
		}
		body, err := json.Marshal(k8srelease.List{Generated: at, Releases: releases})
		return body, len(releases), err
	}, st, now, log)
}

func fetch(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kube-pulse-relay")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFile {
		return nil, fmt.Errorf("answer larger than %d bytes", maxFile)
	}
	return b, nil
}

// parse führt beide Dateien zusammen. Ein unlesbarer Eintrag lässt den ganzen
// Abruf scheitern: Dann bleibt die letzte gute Liste stehen, statt dass eine
// Version still fehlt. Patches und Versionen, deren Datum noch nicht erreicht
// ist, zählen nicht.
func parse(sched, eol []byte, now time.Time) ([]k8srelease.Release, error) {
	var s schedule
	if err := decode(sched, &s); err != nil {
		return nil, fmt.Errorf("schedule: %w", err)
	}
	var e endOfLife
	if err := decode(eol, &e); err != nil {
		return nil, fmt.Errorf("eol: %w", err)
	}
	if len(s.Schedules) == 0 || len(e.Branches) == 0 {
		return nil, errors.New("no releases in one of the files")
	}
	seen := map[string]bool{}
	out := []k8srelease.Release{}
	add := func(r k8srelease.Release) error {
		if !minorRE.MatchString(r.Release) || !patchRE.MatchString(r.Latest) || !strings.HasPrefix(r.Latest, r.Release+".") {
			return fmt.Errorf("unreadable version %.20q (%.20q)", r.Release, r.Latest)
		}
		if _, err := time.Parse(time.DateOnly, r.EOL); err != nil {
			return fmt.Errorf("release %s: unreadable end of life", r.Release)
		}
		if !seen[r.Release] {
			seen[r.Release] = true
			out = append(out, r)
			return nil
		}
		// In beiden Dateien: Eine kann aus einem alten Zwischenspeicher
		// kommen, der Eintrag mit dem neueren Patch zählt.
		i := slices.IndexFunc(out, func(o k8srelease.Release) bool { return o.Release == r.Release })
		was, err := patchNumber(out[i].Latest)
		if err != nil {
			return err
		}
		is, err := patchNumber(r.Latest)
		if err != nil {
			return err
		}
		if is > was {
			out[i] = r
		}
		return nil
	}
	for _, r := range s.Schedules {
		isOut, err := published(r.ReleaseDate, now)
		if err != nil {
			return nil, fmt.Errorf("release %.20q: %w", r.Release, err)
		}
		if !isOut {
			continue
		}
		latest, best := r.Release+".0", 0
		for _, p := range r.PreviousPatches {
			isOut, err := published(p.TargetDate, now)
			if err != nil {
				return nil, fmt.Errorf("patch %.20q: %w", p.Release, err)
			}
			n, err := patchNumber(p.Release)
			if err != nil {
				return nil, err
			}
			if isOut && n > best {
				latest, best = p.Release, n
			}
		}
		if err := add(k8srelease.Release{Release: r.Release, Latest: latest, EOL: r.EndOfLifeDate}); err != nil {
			return nil, err
		}
	}
	for _, b := range e.Branches {
		if err := add(k8srelease.Release{Release: b.Release, Latest: b.FinalPatchRelease, EOL: b.EndOfLifeDate}); err != nil {
			return nil, err
		}
	}
	if len(out) > maxReleases {
		return nil, fmt.Errorf("more than %d releases", maxReleases)
	}
	return out, noGap(seen)
}

// patchNumber liest die letzte Zahl einer Version („1.35.12“ → 12).
func patchNumber(v string) (int, error) {
	n, err := strconv.Atoi(v[strings.LastIndexByte(v, '.')+1:])
	if err != nil {
		return 0, fmt.Errorf("unreadable patch %.20q", v)
	}
	return n, nil
}

// noGap prüft, dass zwischen ältester und neuester Version keine fehlt. Eine
// Version wandert am Ende ihres Supports von einer Datei in die andere; kommt
// dabei eine Datei aus einem alten Zwischenspeicher, stünde sie in keiner.
func noGap(seen map[string]bool) error {
	lo, hi := math.MaxInt, 0
	for r := range seen {
		n, err := strconv.Atoi(strings.TrimPrefix(r, "1."))
		if err != nil {
			return err
		}
		lo, hi = min(lo, n), max(hi, n)
	}
	for n := lo; n < hi; n++ {
		if r := "1." + strconv.Itoa(n); !seen[r] {
			return fmt.Errorf("release %s is in none of the files", r)
		}
	}
	return nil
}

// decode liest YAML ohne Aliase: Wenige Zeichen könnten sonst beliebig viel
// Speicher belegen.
func decode(b []byte, v any) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	if hasAlias(&doc) {
		return errors.New("yaml aliases are not allowed")
	}
	if doc.IsZero() {
		return nil
	}
	return doc.Decode(v)
}

func hasAlias(n *yaml.Node) bool {
	return n.Kind == yaml.AliasNode || slices.ContainsFunc(n.Content, hasAlias)
}

// published meldet, ob der Tag (YYYY-MM-DD, UTC) erreicht ist.
func published(day string, now time.Time) (bool, error) {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return false, errors.New("unreadable date")
	}
	return !d.After(now), nil
}
