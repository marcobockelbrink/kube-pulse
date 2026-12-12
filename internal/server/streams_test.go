package server

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

// Verhalten: Gleichzeitiges Öffnen, Schließen und EndDevice ist sicher
// (-race); jeder registrierte Stream wird höchstens einmal beendet, ein
// Stream, der bei EndDevice registriert war, genau einmal, und am Ende
// bleibt nichts registriert.
func TestDeviceStreamsConcurrentOpenCloseEnd(t *testing.T) {
	d := NewDeviceStreams()
	const workers, rounds = 16, 200
	var wg sync.WaitGroup
	var overEnded atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			dev := fmt.Sprintf("dev-%d", w%4)
			for i := 0; i < rounds; i++ {
				var ends atomic.Int64
				remove := d.add(dev, "cert", func(error) {
					if ends.Add(1) > 1 {
						overEnded.Add(1)
					}
				})
				if i%3 == 0 {
					d.end(dev, errEntryDeleted)
				}
				remove()
				remove() // twice is fine
			}
		}(w)
	}
	for e := 0; e < 4; e++ {
		wg.Add(1)
		go func(e int) {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				d.end(fmt.Sprintf("dev-%d", e), errEntryDeleted)
			}
		}(e)
	}
	wg.Wait()
	if n := overEnded.Load(); n != 0 {
		t.Errorf("%d streams were ended more than once", n)
	}
	if d.count() != 0 || d.devices() != 0 {
		t.Fatalf("registrations left: %d streams, %d devices", d.count(), d.devices())
	}

	var ended atomic.Int64
	remove := d.add("dev-x", "cert", func(error) { ended.Add(1) })
	d.end("dev-x", errEntryDeleted)
	d.end("dev-x", errEntryDeleted)
	remove()
	if ended.Load() != 1 {
		t.Fatalf("a registered stream must be ended exactly once, got %d", ended.Load())
	}
}
