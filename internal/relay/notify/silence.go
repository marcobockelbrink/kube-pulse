package notify

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// massMin: Ab so vielen zugleich verstummten Clustern greift der Massenschutz.
const massMin = 3

// maxHoldWindows: Massenschutz und Schonfrist nach seinem Ende halten eine
// fällige Mitteilung höchstens so viele Replika-Fenster zurück. Wer am Relay
// eigene Cluster anmeldet und gemeinsam verstummen lässt, kann fremde
// Mitteilungen so nur verzögern, nicht unterdrücken.
const maxHoldWindows = 2

// noticeWorkers: So viele Cluster bekommen ihre Mitteilung gleichzeitig. Die
// Auswertung von Rot und Gelb wartet auf diese Runde; hängt der Push-Dienst,
// dauert sie so eine Zeitgrenze statt einer je Cluster.
const noticeWorkers = 8

// SignOff entfernt eine Replika, deren Agent sich abgemeldet hat. last meldet,
// dass danach keine lebende Replika des Clusters mehr bekannt ist: Erst dann
// gilt der Cluster als abgemeldet. Bei einem unbekannten Cluster gilt das erst
// ein Replika-Fenster nach dem Start: Vorher haben sich noch nicht alle
// lebenden Replikas gemeldet, und ein laufender Cluster stünde sonst als
// abgemeldet da.
func (n *Notifier) SignOff(clusterID, replicaID string) (last bool) {
	now := n.cfg.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.clusters[clusterID]
	if c == nil {
		return !now.Before(n.startQuiet)
	}
	delete(c.replicas, replicaID)
	forgetNoticeReplica(c, replicaID)
	if !n.refresh(clusterID, c, now) {
		return true
	}
	select {
	case n.wake <- struct{}{}:
	default:
	}
	return false
}

// alive: Der Notifier kennt eine Replika mit einer Meldung im Replika-Fenster.
func (n *Notifier) alive(clusterID string, now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.clusters[clusterID]
	return c != nil && n.refresh(clusterID, c, now)
}

// schedule liest die gespeicherte Schlafzeit; eine leere oder unlesbare gilt
// als keine (lieber eine Mitteilung zu viel als ein verschwiegener Ausfall).
func schedule(c store.Cluster) (pushproto.SleepSchedule, bool) {
	var s pushproto.SleepSchedule
	if c.Sleep == "" || json.Unmarshal([]byte(c.Sleep), &s) != nil || s.Validate() != nil {
		return pushproto.SleepSchedule{}, false
	}
	return s, true
}

// silenceReason entscheidet für einen stillen Cluster, welche Mitteilung
// ansteht und ab wann sie fällig ist. reason ist leer, solange der Cluster laut
// Schlafzeit schläft. Liegt eine Weckzeit zwischen dem letzten Lebenszeichen
// und jetzt, heißt es „nicht aufgewacht“ (fällig ein Fenster nach der
// Weckzeit), sonst „nicht erreichbar“ (ein Fenster nach dem Lebenszeichen).
func silenceReason(c store.Cluster, now time.Time, window time.Duration) (reason string, dueAt time.Time) {
	lastSeen := c.LastReport
	if c.SignedOff.After(lastSeen) {
		lastSeen = c.SignedOff
	}
	if s, ok := schedule(c); ok {
		if asleep, _ := s.Asleep(now); asleep {
			return "", time.Time{}
		}
		if wake, ok := s.PrevWake(now); ok && wake.After(lastSeen) {
			return pushproto.PushNotAwake, wake.Add(window)
		}
	}
	return pushproto.PushUnreachable, lastSeen.Add(window)
}

type notice struct {
	c      store.Cluster
	reason string
	dueAt  time.Time
}

// silence verschickt die Mitteilungen über Cluster, die sich nicht melden.
// Sie arbeitet aus dem Store (letzte Meldung, Abmeldung, Schlafzeit).
func (n *Notifier) silence(ctx context.Context) {
	n.evalMu.Lock()
	defer n.evalMu.Unlock()
	now := n.cfg.Now()
	if now.Before(n.startQuiet) {
		return // nach dem Start melden die Agenten erst ihren Stand neu
	}
	window := n.cfg.ReplicaWindow
	silentClusters, err := n.cfg.Store.SilentClusters(ctx, now.Add(-window))
	if err != nil {
		n.cfg.Log.Warn("notify: list silent clusters failed", "err", err)
		return
	}
	// Offene Vermerke nur für Cluster behalten, die noch still sind.
	stillSilent := make(map[string]bool, len(silentClusters))
	for _, c := range silentClusters {
		stillSilent[c.ID] = true
	}
	n.unmarkedMu.Lock()
	for k, u := range n.unmarked {
		if !stillSilent[u.clusterID] {
			delete(n.unmarked, k)
		}
	}
	n.unmarkedMu.Unlock()
	if n.cfg.Blind != nil && n.cfg.Blind(now) {
		// Der Relay erreicht sich selbst nicht: Die Agenten vermutlich auch
		// nicht. Die Error-Zeile dazu schreibt die Selbstprüfung.
		return
	}
	var due []notice
	for _, c := range silentClusters {
		if n.alive(c.ID, now) {
			continue // Meldung gerade unterwegs: der Speicher weiß es schon
		}
		if reason, dueAt := silenceReason(c, now, window); reason != "" && !now.Before(dueAt) {
			due = append(due, notice{c, reason, dueAt})
		}
	}
	from, held, err := n.massSilence(ctx, due, now)
	if err != nil {
		n.cfg.Log.Warn("notify: mass silence check failed", "err", err)
		return
	}
	if held {
		n.held = true
		if n.massLog.IsZero() || now.Sub(n.massLog) >= configLogEvery {
			n.massLog = now
			n.cfg.Log.Error("notify: many clusters went silent together, unreachable notices are held")
		}
	} else if n.held {
		// Es kommen wieder Meldungen an: Schonfrist wie nach einem Neustart,
		// damit die übrigen Agenten sich erst zurückmelden können.
		n.held = false
		n.quietUntil = now.Add(window)
	}
	quiet := now.Before(n.quietUntil)
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, noticeWorkers)
	for _, d := range due {
		hold := quiet || held && (d.reason == pushproto.PushNotAwake || inGroup(d.c, from))
		if hold && now.Before(d.dueAt.Add(maxHoldWindows*window)) {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			n.notify(ctx, d, now)
		}()
	}
}

// inGroup: nicht abgemeldet und seit from verstummt.
func inGroup(c store.Cluster, from time.Time) bool {
	return c.SignedOff.IsZero() && !c.LastReport.Before(from)
}

// massSilence prüft, ob der Relay eher selbst abgeschnitten ist: Verstummen
// innerhalb eines Fensters mindestens massMin Cluster und mehr, als noch
// melden, werden ihre Mitteilungen gehalten. Abgemeldete und schlafende
// Cluster zählen nicht mit, ihre Stille ist erklärt. from ist der Beginn des
// Fensters.
func (n *Notifier) massSilence(ctx context.Context, due []notice, now time.Time) (from time.Time, held bool, err error) {
	window := n.cfg.ReplicaWindow
	var newest time.Time
	for _, d := range due {
		if d.reason == pushproto.PushUnreachable && d.c.SignedOff.IsZero() && d.c.LastReport.After(newest) {
			newest = d.c.LastReport
		}
	}
	if newest.IsZero() {
		return time.Time{}, false, nil
	}
	from = newest.Add(-window)
	peers, err := n.cfg.Store.ClustersReportedBetween(ctx, from, newest)
	if err != nil {
		return from, false, err
	}
	size := 0
	for _, c := range peers {
		if !c.SignedOff.IsZero() {
			continue
		}
		if reason, dueAt := silenceReason(c, now, window); reason == pushproto.PushUnreachable && !now.Before(dueAt) {
			size++
		}
	}
	if size < massMin {
		return from, false, nil
	}
	reporting, err := n.cfg.Store.CountReporting(ctx, now.Add(-window))
	if err != nil {
		return from, false, err
	}
	return from, size > reporting, nil
}

// notify schickt die Mitteilung an jedes Gerät mit dem Schalter, das noch
// keine bekommen hat. Sperrzeit und Fehler wie bei den Status-Mitteilungen;
// was offen bleibt, holt der nächste Tick nach. Läuft für mehrere Cluster
// zugleich, je Cluster aber nur einmal.
func (n *Notifier) notify(ctx context.Context, d notice, now time.Time) {
	log := n.cfg.Log.With("cluster", short(d.c.ID))
	subs, err := n.cfg.Store.ListSubscriptions(ctx, d.c.ID)
	if err != nil {
		log.Warn("notify: list subscriptions failed", "err", err)
		return
	}
	for _, sub := range subs {
		if !sub.Unreachable || silent(sub.LastNotified) {
			continue
		}
		key := d.c.ID + "/" + sub.DeviceID
		n.unmarkedMu.Lock()
		u, open := n.unmarked[key]
		n.unmarkedMu.Unlock()
		if open {
			// Schon verschickt, nur der Vermerk fehlt noch: nachholen, nie
			// noch einmal senden.
			if err := n.cfg.Store.MarkNotified(ctx, d.c.ID, sub.DeviceID, u.status, now); err == nil {
				n.unmarkedMu.Lock()
				delete(n.unmarked, key)
				n.unmarkedMu.Unlock()
			}
			continue
		}
		if n.alive(d.c.ID, now) {
			return
		}
		if _, marked := n.push(ctx, log, sub, deliver.Message{ClusterID: d.c.ID, Status: d.reason}, d.reason, now); !marked {
			n.unmarkedMu.Lock()
			n.unmarked[key] = unmarked{d.c.ID, d.reason}
			n.unmarkedMu.Unlock()
		}
	}
}

// unmarked ist eine Mitteilung, die raus ist, deren Vermerk im Store aber
// scheiterte. Die Stille-Prüfung arbeitet aus dem Store und würde sie sonst
// bei jedem Tick erneut verschicken.
type unmarked struct{ clusterID, status string }
