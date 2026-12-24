// Package notify entscheidet, welches Gerät wann einen Push bekommt.
//
// Wirksamer Status eines Clusters = schlechtester Status aller Replikas mit
// Meldung im Replika-Fenster. Rot/Gelb gehen sofort raus, Grün erst nach
// GreenDelay durchgehend Grün und nur an Geräte, denen vorher Rot oder Gelb
// gepusht wurde (ein still vermerkter Stand zählt nicht). Je Gerät höchstens ein Push je Cooldown; ein verpasster
// Wechsel wird danach mit dem dann gültigen Stand nachgereicht.
//
// Meldet sich ein Cluster länger als das Replika-Fenster nicht, bekommen Geräte
// mit dem Schalter „Nicht erreichbar“ eine Mitteilung (silence.go); diese
// Prüfung arbeitet aus dem Store und übersteht so einen Neustart.
//
// Der Replika-Stand liegt nur im Speicher; zuletzt gemeldeter Status und
// Push-Zeit je Gerät liegen im Store, damit ein Neustart nicht doppelt pusht.
package notify

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// Status-Werte.
const (
	Green  = "green"
	Yellow = "yellow"
	Red    = "red"
)

// TickInterval ist der Abstand, in dem Run offene Arbeit prüft.
const TickInterval = 15 * time.Second

// configLogEvery: höchstens eine Error-Zeile je Einrichtungsfehler eines Push-Dienstes und Minute.
const configLogEvery = time.Minute

// SubscriptionStore ist der Teil des Stores, den der Notifier braucht.
type SubscriptionStore interface {
	ListSubscriptions(ctx context.Context, clusterID string) ([]store.Subscription, error)
	MarkNotified(ctx context.Context, clusterID, deviceID, status string, at time.Time) error
	SetLastNotified(ctx context.Context, clusterID, deviceID, status string) error
	DeleteByToken(ctx context.Context, token string) error
	SilentClusters(ctx context.Context, before time.Time) ([]store.Cluster, error)
	ClustersReportedBetween(ctx context.Context, from, to time.Time) ([]store.Cluster, error)
	CountReporting(ctx context.Context, since time.Time) (int, error)
	Notices(ctx context.Context, clusterID, kind string) ([]store.Notice, error)
	NoticesNotified(ctx context.Context, clusterID, deviceID, kind string) ([]store.Notice, error)
	ReplaceNotices(ctx context.Context, clusterID, kind string, add []store.Notice, remove []string) error
	MarkNoticesNotified(ctx context.Context, clusterID, deviceID, kind string, add []store.Notice, remove []string, at time.Time) error
	ForgetNotice(ctx context.Context, clusterID, kind, tag string) error
}

// Config: Nullwerte bekommen die Vorgaben (20 min, 2 min, 5 min, time.Now,
// slog.Default).
type Config struct {
	Store                               SubscriptionStore
	Sender                              deliver.Sender
	Now                                 func() time.Time
	ReplicaWindow, GreenDelay, Cooldown time.Duration
	Log                                 *slog.Logger
	// Blind meldet, dass der Relay sich selbst nicht erreicht (selfcheck):
	// Dann sagt die Stille der Cluster nichts, und Mitteilungen darüber
	// bleiben liegen. nil = nie.
	Blind func(now time.Time) bool
}

type replica struct {
	status, details string
	at              time.Time
	updating        bool // Plattform-Update läuft; nur für den Stand
}

type cluster struct {
	replicas   map[string]replica
	eff        string    // zuletzt berechneter wirksamer Status
	details    string    // Details dazu
	greenSince time.Time // seit wann wirksam grün; Nullzeit, wenn nicht grün
	dirty      bool      // neue Meldung oder Statuswechsel seit der letzten Auswertung
	pending    bool      // offene Arbeit: Grün-Uhr, Sperrzeit, Wiederholung
	// notices: gemeldete Hinweise je Art und Replika (notice.go).
	notices       map[string]map[string]noticeReplica
	withdrawn     map[string]map[string]time.Time // Art → Tag → letzte Rückzugsmeldung
	renewed       map[string]map[string]time.Time // Art → Tag → letzte Erneuerungsmeldung
	noticeSeen    map[string]bool                 // Arten, die schon ausgewertet wurden
	noticeDirty   bool                            // neue Hinweis-Meldung seit der letzten Auswertung
	noticePending bool                            // offene Hinweis-Arbeit: Sperrzeit, Schonfrist, Wiederholung
	noticeForce   bool                            // Wake: alle Arten auswerten, auch unveränderte
	noticeSig     map[string]string               // Art → Signatur der zuletzt ausgewerteten Menge
}

// Notifier hält den Replika-Stand und verschickt Pushes.
type Notifier struct {
	cfg  Config
	wake chan struct{}

	mu        sync.Mutex // schützt clusters und configLog; nie während Store/Zustellung halten
	clusters  map[string]*cluster
	configLog time.Time // letzte Error-Zeile zu einem Einrichtungsfehler

	evalMu sync.Mutex // eine Auswertung zur Zeit; schützt auch die Felder darunter

	startQuiet time.Time // Schonfrist nach dem Start (unveränderlich): bis dahin keine Mitteilung über stille Cluster
	quietUntil time.Time // Schonfrist nach dem Ende des Massenschutzes
	held       bool      // Massenschutz hat beim letzten Tick gehalten
	massLog    time.Time // letzte Error-Zeile des Massenschutzes
	// unmarked: verschickte Mitteilungen über stille Cluster ohne Vermerk im
	// Store, Schlüssel cluster_id/device_id. Eigenes Schloss, weil die
	// Mitteilungen mehrerer Cluster zugleich rausgehen.
	unmarkedMu sync.Mutex
	unmarked   map[string]unmarked
}

// New legt einen Notifier an.
func New(cfg Config) *Notifier {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ReplicaWindow <= 0 {
		cfg.ReplicaWindow = 20 * time.Minute
	}
	if cfg.GreenDelay <= 0 {
		cfg.GreenDelay = 2 * time.Minute
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 5 * time.Minute
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Notifier{cfg: cfg, wake: make(chan struct{}, 1), clusters: map[string]*cluster{},
		startQuiet: cfg.Now().Add(cfg.ReplicaWindow), unmarked: map[string]unmarked{}}
}

func rank(status string) int {
	switch status {
	case Red:
		return 3
	case Yellow:
		return 2
	case Green:
		return 1
	}
	return 0
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// Report merkt die Meldung einer Replika und weckt Run. Blockiert nie auf
// Store oder Zustellung. Unbekannte Status werden ignoriert.
func (n *Notifier) Report(clusterID, replicaID, status, details string, updating bool) {
	if rank(status) == 0 {
		return
	}
	now := n.cfg.Now()
	n.mu.Lock()
	c := n.clusters[clusterID]
	if c == nil {
		c = &cluster{replicas: map[string]replica{}}
		n.clusters[clusterID] = c
	}
	c.replicas[replicaID] = replica{status, details, now, updating}
	n.refresh(clusterID, c, now)
	c.dirty = true
	n.mu.Unlock()
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// Status liefert den wirksamen Status des Clusters: den schlechtesten aller
// Replikas mit Meldung im Replika-Fenster, "" ohne eine solche (still,
// abgemeldet, Relay eben erst gestartet). Ändert nichts am Stand.
func (n *Notifier) Status(clusterID string) string {
	worst := ""
	for _, r := range n.live(clusterID) {
		if rank(r.status) > rank(worst) {
			worst = r.status
		}
	}
	return worst
}

// Updating meldet, ob eine Replika im Replika-Fenster ein laufendes Update
// gemeldet hat. Nur für den Stand: Mitteilungen hängen nie davon ab.
func (n *Notifier) Updating(clusterID string) bool {
	return slices.ContainsFunc(n.live(clusterID), func(r replica) bool { return r.updating })
}

// live liefert Kopien der Replikas mit Meldung im Replika-Fenster.
func (n *Notifier) live(clusterID string) []replica {
	cutoff := n.cfg.Now().Add(-n.cfg.ReplicaWindow)
	n.mu.Lock()
	defer n.mu.Unlock()
	c := n.clusters[clusterID]
	if c == nil {
		return nil
	}
	out := make([]replica, 0, len(c.replicas))
	for _, r := range c.replicas {
		if !r.at.Before(cutoff) {
			out = append(out, r)
		}
	}
	return out
}

// refresh entfernt abgelaufene Replikas, berechnet den wirksamen Status und
// führt die Grün-Uhr nach. Ohne lebende Replika mit Status liefert es false;
// gibt es auch keine Hinweis-Meldung mehr, wird der Cluster vergessen. Aufruf
// nur mit n.mu.
func (n *Notifier) refresh(id string, c *cluster, now time.Time) bool {
	cutoff := now.Add(-n.cfg.ReplicaWindow)
	expireNotices(c, cutoff)
	var best replica
	for r, st := range c.replicas {
		if st.at.Before(cutoff) {
			delete(c.replicas, r)
			continue
		}
		if rank(st.status) > rank(best.status) ||
			(rank(st.status) == rank(best.status) && st.at.After(best.at)) {
			best = st
		}
	}
	if len(c.replicas) == 0 {
		if len(c.notices) == 0 {
			delete(n.clusters, id)
		} else {
			// Nur noch Hinweise im Fenster: Status vergessen wie bei einem
			// Cluster, der sich neu meldet.
			c.eff, c.details, c.greenSince, c.dirty, c.pending = "", "", time.Time{}, false, false
		}
		return false
	}
	if best.status != c.eff {
		c.dirty = true
	}
	c.eff, c.details = best.status, best.details
	if c.eff == Green {
		if c.greenSince.IsZero() {
			c.greenSince = now
		}
	} else {
		c.greenSince = time.Time{}
	}
	return true
}

type job struct {
	id, eff, details string
	greenSince       time.Time
}

// Tick wertet alle Cluster mit neuer Meldung, Statuswechsel oder offener
// Arbeit aus, prüft danach, welche Cluster sich nicht mehr melden, und
// wertet zuletzt die Hinweise aus.
func (n *Notifier) Tick(ctx context.Context) {
	n.evaluate(ctx, false)
	n.silence(ctx)
	n.evaluateNotices(ctx)
}

func (n *Notifier) evaluate(ctx context.Context, onlyDirty bool) {
	n.evalMu.Lock()
	defer n.evalMu.Unlock()
	now := n.cfg.Now()

	n.mu.Lock()
	var jobs []job
	for id, c := range n.clusters {
		if !n.refresh(id, c, now) {
			continue
		}
		if c.dirty || (!onlyDirty && c.pending) {
			c.dirty = false
			jobs = append(jobs, job{id, c.eff, c.details, c.greenSince})
		}
	}
	n.mu.Unlock()

	for _, j := range jobs {
		if ctx.Err() != nil {
			return
		}
		pending := n.evaluateCluster(ctx, j, now)
		n.mu.Lock()
		if c := n.clusters[j.id]; c != nil {
			c.pending = pending
		}
		n.mu.Unlock()
	}
}

// evaluateCluster entscheidet je Anmeldung und liefert, ob noch Arbeit offen
// ist (Grün-Uhr läuft, Sperrzeit, vorübergehender Fehler).
func (n *Notifier) evaluateCluster(ctx context.Context, j job, now time.Time) bool {
	log := n.cfg.Log.With("cluster", short(j.id))
	pending := false
	greenReady := false
	if j.eff == Green {
		greenReady = now.Sub(j.greenSince) >= n.cfg.GreenDelay
		if !greenReady {
			pending = true
		}
	}
	subs, err := n.cfg.Store.ListSubscriptions(ctx, j.id)
	if err != nil {
		log.Warn("notify: list subscriptions failed", "err", err)
		return true
	}
	for _, sub := range subs {
		due, want, msg := decide(j.eff, greenReady, sub)
		if !due {
			continue
		}
		if !want {
			if err := n.cfg.Store.SetLastNotified(ctx, j.id, sub.DeviceID, j.eff); err != nil {
				log.Warn("notify: record status failed", "err", err)
			}
			continue
		}
		details := ""
		if sub.Details && msg == j.eff {
			details = j.details
		}
		if retry, _ := n.push(ctx, log, sub, deliver.Message{ClusterID: j.id, Status: msg, Details: details}, j.eff, now); retry {
			pending = true
		}
	}
	return pending
}

// push schickt m an das Gerät, sofern dessen Sperrzeit vorbei ist, und
// vermerkt record als gemeldeten Stand. retry = später noch einmal versuchen
// (Sperrzeit läuft, Dienst vorübergehend nicht erreichbar). marked = false
// heißt: verschickt (oder endgültig abgelehnt), aber der Vermerk scheiterte.
func (n *Notifier) push(ctx context.Context, log *slog.Logger, sub store.Subscription, m deliver.Message, record string, now time.Time) (retry, marked bool) {
	if !sub.LastPushAt.IsZero() && now.Before(sub.LastPushAt.Add(n.cfg.Cooldown)) {
		return true, true
	}
	err := n.cfg.Sender.Send(ctx, sub.Platform, sub.Token, m)
	switch {
	case err == nil:
		return false, n.mark(ctx, log, m.ClusterID, sub.DeviceID, record, now)
	case errors.Is(err, deliver.ErrBadToken):
		log.Info("notify: device token invalid, subscription removed")
		if err := n.cfg.Store.DeleteByToken(ctx, sub.Token); err != nil {
			log.Warn("notify: delete subscription failed", "err", err)
		}
	case errors.Is(err, deliver.ErrRejected):
		// Dauerhaft abgelehnt: vermerken, damit nicht jeder Tick erneut sendet.
		log.Warn("notify: push rejected", "err", err)
		return false, n.mark(ctx, log, m.ClusterID, sub.DeviceID, record, now)
	case errors.Is(err, deliver.ErrConfig):
		// Einrichtung falsch: nicht als zugestellt vermerken, Betreiber
		// per Error-Zeile (höchstens einmal je Minute) aufmerksam machen.
		n.logConfigError(log, err, now)
		return true, true
	default: // ErrUnavailable und Unbekanntes (z. B. ctx beendet): später erneut
		log.Warn("notify: push unavailable, will retry", "err", err)
		return true, true
	}
	return false, true
}

// logConfigError meldet einen Einrichtungsfehler (APNs oder FCM) als Error, höchstens
// einmal je configLogEvery. err enthält nie Token oder JWT.
func (n *Notifier) logConfigError(log *slog.Logger, err error, now time.Time) {
	n.mu.Lock()
	due := n.configLog.IsZero() || now.Sub(n.configLog) >= configLogEvery
	if due {
		n.configLog = now
	}
	n.mu.Unlock()
	if due {
		log.Error("notify: push provider rejected the relay configuration, pushes are retried", "err", err)
	}
}

func (n *Notifier) mark(ctx context.Context, log *slog.Logger, clusterID, deviceID, status string, now time.Time) (ok bool) {
	// Auch wenn der Relay gerade herunterfährt: Die Mitteilung ist raus, ohne
	// Vermerk käme sie nach dem Neustart noch einmal.
	if err := n.cfg.Store.MarkNotified(context.WithoutCancel(ctx), clusterID, deviceID, status, now); err != nil {
		log.Warn("notify: mark notified failed", "err", err)
		return false
	}
	return true
}

// decide: due = dem Gerät ist ein neuer Status zu melden; want = per Push
// (sonst nur still vermerken); msg = Status der Mitteilung. LastNotified
// umfasst auch still vermerkte Stände, LastPushed nur gepushte.
func decide(eff string, greenReady bool, sub store.Subscription) (due, want bool, msg string) {
	last := sub.LastNotified
	switch eff {
	case Red:
		return last != Red, sub.Red, Red
	case Yellow:
		return last != Yellow, sub.Yellow, Yellow
	case Green:
		if silent(last) {
			// Der Cluster war als nicht erreichbar gemeldet und ist wieder da:
			// „wieder erreichbar“ statt Grün, vermerkt wird Grün.
			return greenReady, sub.Unreachable && silent(sub.LastPushed), pushproto.PushReachable
		}
		// Grün nur, wenn Rot oder Gelb vorher tatsächlich gepusht wurde;
		// sonst still vermerken.
		pushed := sub.LastPushed == Red || sub.LastPushed == Yellow
		return greenReady && (last == Red || last == Yellow), sub.Green && pushed, Green
	}
	return false, false, ""
}

// silent: Status einer Mitteilung über einen Cluster, der sich nicht meldet.
func silent(status string) bool {
	return status == pushproto.PushUnreachable || status == pushproto.PushNotAwake
}

// Run wertet nach jeder Meldung die betroffenen Cluster aus und ruft alle
// TickInterval Tick; endet mit ctx.
func (n *Notifier) Run(ctx context.Context) {
	t := time.NewTicker(TickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-n.wake:
			n.evaluate(ctx, true)
		case <-t.C:
			n.Tick(ctx)
		}
	}
}

// Wake markiert einen im Speicher bekannten Cluster zur Auswertung und weckt
// Run (etwa nach einer neuen Anmeldung). Unbekannte Cluster: nichts.
func (n *Notifier) Wake(clusterID string) {
	n.mu.Lock()
	c := n.clusters[clusterID]
	if c != nil {
		c.dirty = true
		c.noticeDirty, c.noticeForce = true, true
	}
	n.mu.Unlock()
	if c == nil {
		return
	}
	select {
	case n.wake <- struct{}{}:
	default:
	}
}
