package pulse

import (
	"sync"
	"sync/atomic"
	"time"
)

// Store holds the latest collected Pulse and the recent history of
// traffic-light changes (in memory only, at most MaxEvents entries and
// MaxEventAge old). It is written by the pulse loop and read by the gRPC
// server, so it is safe for concurrent use. The zero value is ready to use.
type Store struct {
	latest atomic.Pointer[Pulse]

	mu      sync.Mutex
	started bool
	start   time.Time // timestamp of the first pulse
	capped  time.Time // oldest kept entry after entries were dropped for MaxEvents
	// dropped is the time of the newest entry dropped so far (MaxEvents or
	// MaxEventAge); zero = nothing dropped yet.
	dropped    time.Time
	peersSince time.Time // earliest start of a ready sibling replica; zero = unknown
	last       Status
	events     []Event          // oldest first
	now        func() time.Time // clock for the age limit; nil = time.Now
}

// Set stores p as the latest pulse and records a history entry for the
// first pulse, for every change of the traffic light and for every change of
// the node list.
func (s *Store) Set(p Pulse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest.Store(&p)
	if !s.started || p.Status != s.last {
		var from Status
		if s.started {
			from = s.last
		} else {
			s.started, s.start = true, p.Timestamp
		}
		s.last = p.Status
		s.events = append(s.events, newEvent(from, p))
	}
	// Changes of the node list make their own entries, whatever the color.
	for _, c := range p.NodeChanges {
		s.events = append(s.events, newNodeEvent(p, c))
	}
	s.capNodeEvents()
	if over := len(s.events) - MaxEvents; over > 0 {
		s.markDropped(s.events[over-1].Time)
		s.events = append(s.events[:0], s.events[over:]...)
		s.capped = s.events[0].Time
	}
	s.prune()
}

// capNodeEvents drops the oldest node entries beyond MaxNodeEvents; status
// entries stay. Callers hold s.mu.
func (s *Store) capNodeEvents() {
	n := 0
	for _, e := range s.events {
		if e.Node != nil {
			n++
		}
	}
	if n <= MaxNodeEvents {
		return
	}
	drop := n - MaxNodeEvents
	kept := s.events[:0]
	for _, e := range s.events {
		if e.Node != nil && drop > 0 {
			drop--
			s.markDropped(e.Time)
			continue
		}
		kept = append(kept, e)
	}
	s.events = kept
}

// prune drops entries older than MaxEventAge. Callers hold s.mu.
func (s *Store) prune() {
	cutoff := s.clock().Add(-MaxEventAge)
	i := 0
	for i < len(s.events) && s.events[i].Time.Before(cutoff) {
		i++
	}
	if i > 0 {
		s.markDropped(s.events[i-1].Time)
		s.events = append(s.events[:0], s.events[i:]...)
	}
}

// markDropped moves TruncatedBefore forward, never back: the node cap drops
// entries from the middle, so a later prune can remove older ones.
// Callers hold s.mu.
func (s *Store) markDropped(t time.Time) {
	if t.After(s.dropped) {
		s.dropped = t
	}
}

func (s *Store) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// History is the answer to a history query.
type History struct {
	// Events are the entries at or after the requested time, newest first.
	Events []Event
	// RecordingSince is the start of the history this replica can provide:
	// the first pulse, moved forward to the age limit or to the oldest kept
	// entry once older entries were dropped. Zero before the first pulse.
	RecordingSince time.Time
	// CoveredSince is the earlier of this replica's first pulse and the start
	// of the oldest ready sibling replica (see SetPeersSince).
	CoveredSince time.Time
	// TruncatedBefore is zero while nothing was ever dropped. Afterwards it is
	// the time of the newest dropped entry: everything the replica recorded
	// up to then may be missing.
	TruncatedBefore time.Time
}

// SetPeersSince records the earliest start of a ready sibling replica; the
// zero time means unknown.
func (s *Store) SetPeersSince(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peersSince = t
}

// History returns the entries at or after since (zero = all), newest first,
// together with the coverage information. Before the first pulse it returns
// the zero History.
func (s *Store) History(since time.Time) History {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return History{}
	}
	s.prune()
	recording := s.start
	if cutoff := s.clock().Add(-MaxEventAge); cutoff.After(recording) {
		recording = cutoff
	}
	if s.capped.After(recording) {
		recording = s.capped
	}
	h := History{RecordingSince: recording, CoveredSince: s.start}
	if !s.peersSince.IsZero() && s.peersSince.Before(h.CoveredSince) {
		h.CoveredSince = s.peersSince
	}
	h.TruncatedBefore = s.dropped
	h.Events = make([]Event, 0, len(s.events))
	for i := len(s.events) - 1; i >= 0; i-- {
		if e := s.events[i]; !e.Time.Before(since) {
			h.Events = append(h.Events, e.clone())
		}
	}
	return h
}

// Get returns the latest pulse and whether one has been collected yet.
func (s *Store) Get() (Pulse, bool) {
	p := s.latest.Load()
	if p == nil {
		return Pulse{}, false
	}
	return *p, true
}
