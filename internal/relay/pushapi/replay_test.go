package pushapi

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

// Ein Cluster, der seine eigene Quote füllt, sperrt nur sich selbst.
func TestReplayFullClusterDoesNotBlockOthers(t *testing.T) {
	g := newReplayGuard(1000, 3)
	for i := 0; i < 3; i++ {
		if r := g.claim("a", fmt.Sprint("a", i), t0); r != claimed {
			t.Fatalf("claim %d: %v", i, r)
		}
	}
	if r := g.claim("a", "a-next", t0); r != claimFull {
		t.Fatalf("own quota: %v, want claimFull", r)
	}
	if r := g.claim("b", "b0", t0); r != claimed {
		t.Fatalf("other cluster: %v, want claimed", r)
	}
}

// Solange die erste Anfrage noch läuft, ist eine gleiche weder „schon
// gewirkt“ noch frei: sie soll es kurz darauf erneut versuchen.
func TestReplayPendingIsNotReplayed(t *testing.T) {
	g := newReplayGuard(10, 10)
	if g.claim("a", "k", t0) != claimed {
		t.Fatal("first claim")
	}
	if r := g.claim("a", "k", t0); r != claimPending {
		t.Fatalf("while running: %v, want claimPending", r)
	}
	g.finish("a", "k", true)
	if r := g.claim("a", "k", t0); r != claimSeen {
		t.Fatalf("after success: %v, want claimSeen", r)
	}
	if g.claim("a", "k2", t0) != claimed {
		t.Fatal("k2")
	}
	g.finish("a", "k2", false)
	if r := g.claim("a", "k2", t0); r != claimed {
		t.Fatalf("after failure: %v, want claimed", r)
	}
}

// Ein Eintrag hält mindestens so lange, wie Verify die Unterschrift annimmt:
// bis zu MaxSkew in der Zukunft unterschrieben, bis MaxSkew danach plus die
// angefangene Sekunde.
func TestReplayEntryOutlivesSignatureWindow(t *testing.T) {
	g := newReplayGuard(10, 10)
	claimAt := t0.Add(900 * time.Millisecond)
	g.claim("a", "k", claimAt)
	g.finish("a", "k", true)
	last := claimAt.Add(2*pushproto.MaxSkew + 50*time.Millisecond)
	if r := g.claim("a", "k", last); r != claimSeen {
		t.Fatalf("at window end: %v, want claimSeen", r)
	}
}

// Abgelaufene Einträge geben die Quote des Clusters frei.
func TestReplayExpiryFreesQuota(t *testing.T) {
	g := newReplayGuard(100, 2)
	for _, k := range []string{"k1", "k2"} {
		g.claim("a", k, t0)
		g.finish("a", k, true)
	}
	if g.claim("a", "k3", t0) != claimFull {
		t.Fatal("cluster quota not enforced")
	}
	if r := g.claim("a", "k3", t0.Add(replayTTL+time.Second)); r != claimed {
		t.Fatalf("after expiry: %v", r)
	}
}

// Ist die Gesamttabelle voll, verdrängt ein Cluster innerhalb seiner Quote
// den ältesten abgeschlossenen Eintrag, statt abgewiesen zu werden: viele
// fremde Cluster zusammen können niemanden aussperren.
func TestReplayGlobalFullEvictsOldestDone(t *testing.T) {
	g := newReplayGuard(2, 10)
	g.claim("x", "x1", t0)
	g.finish("x", "x1", true)
	g.claim("y", "y1", t0.Add(time.Second))
	g.finish("y", "y1", true)
	if r := g.claim("a", "a1", t0.Add(2*time.Second)); r != claimed {
		t.Fatalf("global full: %v, want claimed", r)
	}
	if r := g.claim("y", "y1", t0.Add(3*time.Second)); r != claimSeen {
		t.Fatalf("newer entry evicted: %v", r)
	}
}

func TestReplayConcurrent(t *testing.T) {
	g := newReplayGuard(100000, 100000)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				k := fmt.Sprint(i, "-", j%20)
				if g.claim("a", k, t0) == claimed {
					g.finish("a", k, j%2 == 0)
				}
			}
		}(i)
	}
	wg.Wait()
}
