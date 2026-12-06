package pulse

import "sync/atomic"

// Store holds the latest collected Pulse. It is written by the pulse loop
// and read by the gRPC server, so it is safe for concurrent use.
type Store struct {
	latest atomic.Pointer[Pulse]
}

// Set stores p as the latest pulse.
func (s *Store) Set(p Pulse) {
	s.latest.Store(&p)
}

// Get returns the latest pulse and whether one has been collected yet.
func (s *Store) Get() (Pulse, bool) {
	p := s.latest.Load()
	if p == nil {
		return Pulse{}, false
	}
	return *p, true
}
