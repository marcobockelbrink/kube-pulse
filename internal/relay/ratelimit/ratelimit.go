// Package ratelimit zählt Anfragen je Schlüssel und UTC-Tag, nur im Speicher.
package ratelimit

import (
	"sync"
	"time"
)

// Daily erlaubt je Schlüssel höchstens limit Aufrufe pro UTC-Tag. Die
// Tabelle hält höchstens maxKeys Schlüssel; ist sie voll, wird ein neuer
// Schlüssel abgelehnt (fail closed), bekannte zählen weiter.
type Daily struct {
	mu      sync.Mutex
	limit   int
	maxKeys int
	now     func() time.Time
	day     string
	counts  map[string]int
}

// NewDaily legt einen Zähler an; now ist für Tests austauschbar.
func NewDaily(limit, maxKeys int, now func() time.Time) *Daily {
	return &Daily{limit: limit, maxKeys: maxKeys, now: now, counts: map[string]int{}}
}

// Allow zählt einen Aufruf für key und meldet, ob er erlaubt ist.
func (d *Daily) Allow(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if day := d.now().UTC().Format(time.DateOnly); day != d.day {
		d.day = day
		d.counts = map[string]int{}
	}
	n, known := d.counts[key]
	if !known && len(d.counts) >= d.maxKeys {
		return false
	}
	if n >= d.limit {
		return false
	}
	d.counts[key] = n + 1
	return true
}
