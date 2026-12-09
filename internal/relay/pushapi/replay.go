package pushapi

import (
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

// replayTTL deckt das ganze Fenster ab, in dem Verify eine Unterschrift
// annimmt: Zeitstempel bis MaxSkew in der Zukunft, angenommen bis MaxSkew
// danach, plus die angefangene Sekunde (Verify rechnet in ganzen Sekunden).
const replayTTL = 2*pushproto.MaxSkew + time.Second

const (
	defaultReplayEntries    = 200000
	defaultReplayPerCluster = 200 // 60 Meldungen/h + Anmeldungen, reichlich
)

type claimResult int

const (
	claimed      claimResult = iota
	claimSeen                // hat schon gewirkt → 409 replayed
	claimPending             // läuft gerade → 503 busy, gleich erneut
	claimFull                // Quote des Clusters oder Tabelle voll → 503 busy
)

type replayEntry struct {
	exp  time.Time
	done bool
}

type queued struct {
	cluster, key string
	exp          time.Time
}

// replayGuard merkt sich Unterschriften, deren Anfrage gewirkt hat oder
// gerade wirkt, nur im Speicher. Jeder Cluster hat eine eigene Quote: wer
// seine füllt, sperrt nur sich selbst (fail closed). Die Gesamtgrenze
// schützt den Speicher: Ist sie erreicht, wird der älteste abgeschlossene
// Eintrag verdrängt statt abzuweisen. Abgelaufene Einträge fallen über eine nach Ablauf
// sortierte Schlange heraus, ohne die Tabelle zu durchsuchen.
type replayGuard struct {
	mu         sync.Mutex
	max        int
	perCluster int
	entries    map[string]replayEntry
	count      map[string]int // Einträge je Cluster
	queue      []queued       // nach exp aufsteigend (konstante TTL)
}

func newReplayGuard(max, perCluster int) *replayGuard {
	if max <= 0 {
		max = defaultReplayEntries
	}
	if perCluster <= 0 {
		perCluster = defaultReplayPerCluster
	}
	return &replayGuard{max: max, perCluster: perCluster,
		entries: map[string]replayEntry{}, count: map[string]int{}}
}

// claim reserviert key für cluster. Wer claimed bekommt, ruft danach
// finish auf: bei Erfolg bleibt der Eintrag bis zum Ablauf, sonst wird er
// frei und die Anfrage darf unverändert wiederholt werden.
func (g *replayGuard) claim(cluster, key string, now time.Time) claimResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expire(now)
	if e, ok := g.entries[key]; ok {
		if e.done {
			return claimSeen
		}
		return claimPending
	}
	if g.count[cluster] >= g.perCluster {
		return claimFull // nur dieser Cluster ist über seiner Quote
	}
	if len(g.entries) >= g.max && !g.evictOldestDone() {
		return claimFull // nur laufende Anfragen in der Tabelle
	}
	exp := now.Add(replayTTL)
	g.entries[key] = replayEntry{exp: exp}
	g.count[cluster]++
	g.queue = append(g.queue, queued{cluster: cluster, key: key, exp: exp})
	return claimed
}

// finish schließt eine mit claim reservierte Anfrage ab.
func (g *replayGuard) finish(cluster, key string, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, found := g.entries[key]
	if !found {
		return
	}
	if ok {
		e.done = true
		g.entries[key] = e
		return
	}
	g.remove(cluster, key)
}

// expire entfernt abgelaufene Einträge vom Kopf der Schlange (mu gehalten).
// Freigegebene Einträge bleiben als Leichen in der Schlange; wird sie
// deutlich länger als die Tabelle, wird sie einmal verdichtet.
func (g *replayGuard) expire(now time.Time) {
	i := 0
	for ; i < len(g.queue) && !now.Before(g.queue[i].exp); i++ {
		q := g.queue[i]
		if e, ok := g.entries[q.key]; ok && e.exp.Equal(q.exp) {
			g.remove(q.cluster, q.key)
		}
	}
	g.queue = g.queue[i:]
	if len(g.queue) > 2*len(g.entries)+1024 {
		live := g.queue[:0:0]
		for _, q := range g.queue {
			if e, ok := g.entries[q.key]; ok && e.exp.Equal(q.exp) {
				live = append(live, q)
			}
		}
		g.queue = live
	}
}

// evictOldestDone verdrängt den ältesten abgeschlossenen Eintrag (mu
// gehalten). Bewusste Abwägung: Eine volle Tabelle soll nicht Push für alle
// stoppen (das bräuchte nur eine Flut über viele eigene Cluster). Der Preis:
// Der älteste Eintrag kann vor Ablauf erneut wirken. Das nutzt nur, wer
// zusätzlich TLS mitlesen kann und gleichzeitig flutet.
func (g *replayGuard) evictOldestDone() bool {
	// Freigegebene Leichen am Kopf gleich mit entfernen.
	for len(g.queue) > 0 {
		q := g.queue[0]
		e, ok := g.entries[q.key]
		if ok && e.exp.Equal(q.exp) {
			if !e.done {
				break
			}
			g.remove(q.cluster, q.key)
			g.queue = g.queue[1:]
			return true
		}
		g.queue = g.queue[1:]
	}
	for _, q := range g.queue {
		if e, ok := g.entries[q.key]; ok && e.exp.Equal(q.exp) && e.done {
			g.remove(q.cluster, q.key)
			return true
		}
	}
	return false
}

func (g *replayGuard) remove(cluster, key string) {
	delete(g.entries, key)
	if g.count[cluster] <= 1 {
		delete(g.count, cluster)
	} else {
		g.count[cluster]--
	}
}
