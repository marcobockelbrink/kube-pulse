package notify

// Hinweise (z. B. Art cve) laufen neben Rot/Gelb/Grün her: eigene Auswertung
// je Art, eigene Sperrzeit je Gerät (LastNoticePushAt, für alle Arten
// zusammen), kein Massenschutz, keine Rücksicht auf Blind.
//
// Offene Menge je Art = Vereinigung der Funde aller Replikas, die diese Art im
// Replika-Fenster gemeldet haben. Eine Meldung ohne die Art sagt über sie
// nichts. Bis startQuiet werden gespeicherte Hinweise nur ergänzt, nicht
// entfernt, weil sich noch nicht alle Replikas gemeldet haben.
//
// Logzeilen enthalten nie Tags oder Kurztexte.

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

// noticeRule steuert eine Hinweisart.
type noticeRule struct {
	// pushEveryRise: Auch ein Aufstieg oberhalb der Geräteschwelle meldet neu
	// (cert: d30 → d7 → d1 → expired). Sonst wird er still vermerkt (cve:
	// Neubewertung still); gemeldet wird dann nur das Erreichen der Schwelle.
	pushEveryRise bool
	// explicitResolve: „behoben“ meldet nur eine ausdrückliche Erneuerung
	// (Notice.Renewed), nie das bloße Fehlen eines Tags: Auch Kappung,
	// Neustart, Moduswechsel oder ein nicht lesbarer Fundort lassen Tags
	// verschwinden. Ein fehlender Tag bleibt dann still, sein Vermerk beim
	// Gerät bleibt unverändert.
	explicitResolve bool
}

// noticeRules: bekannte Hinweisarten. Meldungen anderer Arten werden
// ignoriert. Die Stufen jeder Art stehen in pushproto.NoticeKinds.
var noticeRules = map[string]noticeRule{
	"cve":  {},
	"cert": {pushEveryRise: true, explicitResolve: pushproto.ExplicitResolveKinds["cert"]},
	// node: eine Stufe (lost); Auflösung nie („behoben“ gibt es nicht).
	"node": {explicitResolve: pushproto.ExplicitResolveKinds["node"]},
	// support: ein Tag je Version und Zeitpunkt; Auflösung nie.
	"support": {explicitResolve: pushproto.ExplicitResolveKinds["support"]},
}

// maxSingleNew: Bis zu so vielen neuen Funden geht je Sperrzeit einer einzeln
// raus; mehr auf einmal ergeben eine Sammelmitteilung.
const maxSingleNew = 3

type noticeReplica struct {
	notices []pushproto.Notice
	at      time.Time
}

// ReportNotices merkt die Hinweise einer Replika je Art. Eine Art, die in rep
// fehlt, bleibt unverändert; eine leere Liste heißt „keine offen“. Ausgewertet
// wird beim nächsten Tick. Blockiert nie auf Store oder Zustellung.
func (n *Notifier) ReportNotices(clusterID, replicaID string, rep map[string][]pushproto.Notice) {
	now := n.cfg.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	for kind, ns := range rep {
		if _, ok := noticeRules[kind]; !ok {
			continue
		}
		c := n.clusters[clusterID]
		if c == nil {
			c = &cluster{replicas: map[string]replica{}}
			n.clusters[clusterID] = c
		}
		if c.notices == nil {
			c.notices = map[string]map[string]noticeReplica{}
		}
		if c.notices[kind] == nil {
			c.notices[kind] = map[string]noticeReplica{}
		}
		c.notices[kind][replicaID] = noticeReplica{append([]pushproto.Notice(nil), ns...), now}
		c.noticeDirty = true
		// Rückzug und Erneuerung merken: Lässt die Replika den Tag im
		// nächsten Bericht weg, darf ihn eine andere (mit älterer Liste)
		// nicht wieder öffnen. Erneuert zählt nur bei Arten mit
		// explicitResolve; bei anderen wird es ignoriert.
		for _, x := range ns {
			if x.Tag == "" || x.Withdrawn == x.Renewed {
				continue // weder noch (oder, ungültig, beides)
			}
			m := &c.withdrawn
			if x.Renewed {
				if !noticeRules[kind].explicitResolve {
					continue
				}
				m = &c.renewed
			}
			if *m == nil {
				*m = map[string]map[string]time.Time{}
			}
			if (*m)[kind] == nil {
				(*m)[kind] = map[string]time.Time{}
			}
			(*m)[kind][x.Tag] = now
		}
	}
}

// expireNotices entfernt Hinweis-Meldungen und Rückzüge vor cutoff. Aufruf
// nur mit n.mu.
func expireNotices(c *cluster, cutoff time.Time) {
	for _, set := range []map[string]map[string]time.Time{c.withdrawn, c.renewed} {
		for kind, tags := range set {
			for tag, at := range tags {
				if at.Before(cutoff) {
					delete(tags, tag)
					c.noticeDirty = true
				}
			}
			if len(tags) == 0 {
				delete(set, kind)
			}
		}
	}
	for kind, reps := range c.notices {
		for r, rep := range reps {
			if rep.at.Before(cutoff) {
				delete(reps, r)
				c.noticeDirty = true
			}
		}
		if len(reps) == 0 {
			delete(c.notices, kind)
		}
	}
}

// forgetNoticeReplica entfernt die Hinweis-Meldungen einer abgemeldeten
// Replika. Aufruf nur mit n.mu.
func forgetNoticeReplica(c *cluster, replicaID string) {
	for kind, reps := range c.notices {
		if _, ok := reps[replicaID]; !ok {
			continue
		}
		delete(reps, replicaID)
		c.noticeDirty = true
		if len(reps) == 0 {
			delete(c.notices, kind)
		}
	}
}

type noticeJob struct {
	id, kind  string
	open      map[string]pushproto.Notice // Tag → Fund
	withdrawn map[string]bool
	renewed   map[string]bool
	// first: erste Auswertung der Art für diesen Cluster seit dem Start
	// (bzw. seit der Cluster vergessen wurde).
	first bool
}

// unionNotices bildet die offene Menge: je Tag die höchste Stufe, bei
// gleicher Stufe der Kurztext der neuesten Meldung. Ein Tag, den eine
// Replika im Replika-Fenster als zurückgezogen gemeldet hat (withdrawn), ist
// nicht offen. Ebenso ein Tag, den eine Replika als erneuert gemeldet hat
// (renewed); er wird aber nicht still vergessen, sondern bei Arten mit
// explicitResolve als „behoben“ gemeldet.
func unionNotices(id, kind string, reps map[string]noticeReplica, withdrawn, renewed map[string]time.Time) noticeJob {
	j := noticeJob{id: id, kind: kind, open: map[string]pushproto.Notice{}, withdrawn: map[string]bool{}, renewed: map[string]bool{}}
	for tag := range withdrawn {
		j.withdrawn[tag] = true
	}
	for tag := range renewed {
		if !j.withdrawn[tag] {
			j.renewed[tag] = true
		}
	}
	at := map[string]time.Time{}
	for _, rep := range reps {
		for _, x := range rep.notices {
			if x.Withdrawn || x.Renewed {
				continue // in withdrawn bzw. renewed, Stufe egal; renewed zählt nie als offen
			}
			r := pushproto.LevelRank(kind, x.Level)
			if x.Tag == "" || r == 0 {
				continue
			}
			cur, ok := j.open[x.Tag]
			cr := pushproto.LevelRank(kind, cur.Level)
			if !ok || r > cr || (r == cr && rep.at.After(at[x.Tag])) {
				j.open[x.Tag] = pushproto.Notice{Tag: x.Tag, Level: x.Level, D: x.D}
				at[x.Tag] = rep.at
			}
		}
	}
	for tag := range j.withdrawn {
		delete(j.open, tag)
	}
	for tag := range j.renewed {
		delete(j.open, tag)
	}
	return j
}

// signature fasst die Menge des Auftrags zusammen: offene Tags mit Stufe und
// die Rückzüge, ohne Kurztexte (die wechseln mit jedem Versiegeln).
func (j noticeJob) signature() string {
	var b strings.Builder
	for _, tag := range sortedTags(j.open) {
		b.WriteString(tag)
		b.WriteByte('=')
		b.WriteString(j.open[tag].Level)
		b.WriteByte(',')
	}
	w := make([]string, 0, len(j.withdrawn))
	for tag := range j.withdrawn {
		w = append(w, tag)
	}
	sort.Strings(w)
	b.WriteString("|")
	b.WriteString(strings.Join(w, ","))
	r := make([]string, 0, len(j.renewed))
	for tag := range j.renewed {
		r = append(r, tag)
	}
	sort.Strings(r)
	b.WriteString("|")
	b.WriteString(strings.Join(r, ","))
	return b.String()
}

// evaluateNotices wertet je Cluster mit neuer Hinweis-Meldung oder offener
// Hinweis-Arbeit jede gemeldete Art aus.
func (n *Notifier) evaluateNotices(ctx context.Context) {
	n.evalMu.Lock()
	defer n.evalMu.Unlock()
	now := n.cfg.Now()

	n.mu.Lock()
	var jobs []noticeJob
	var visited []string
	for id, c := range n.clusters {
		n.refresh(id, c, now)
		if n.clusters[id] == nil || (!c.noticeDirty && !c.noticePending) {
			continue
		}
		// Ohne offene Arbeit und ohne Wake wird eine Art nur ausgewertet,
		// wenn sich ihre Menge (Tag → Stufe, Rückzüge) geändert hat: Ein
		// Herzschlag mit derselben Menge kostet keine Store-Abfrage.
		force := c.noticePending || c.noticeForce
		c.noticeDirty, c.noticePending, c.noticeForce = false, false, false
		visited = append(visited, id)
		for kind, reps := range c.notices {
			j := unionNotices(id, kind, reps, c.withdrawn[kind], c.renewed[kind])
			sig := j.signature()
			if !force && c.noticeSeen[kind] && c.noticeSig[kind] == sig {
				continue
			}
			if c.noticeSig == nil {
				c.noticeSig = map[string]string{}
			}
			c.noticeSig[kind] = sig
			j.first = !c.noticeSeen[kind]
			if c.noticeSeen == nil {
				c.noticeSeen = map[string]bool{}
			}
			c.noticeSeen[kind] = true
			jobs = append(jobs, j)
		}
	}
	n.mu.Unlock()

	pending := map[string]bool{}
	for _, j := range jobs {
		if ctx.Err() != nil {
			return
		}
		if n.evaluateNoticeKind(ctx, j, now) {
			pending[j.id] = true
		}
	}
	n.mu.Lock()
	for _, id := range visited {
		if c := n.clusters[id]; c != nil && pending[id] {
			c.noticePending = true
		}
	}
	n.mu.Unlock()
}

// evaluateNoticeKind gleicht die offene Menge mit dem Store ab und meldet den
// Geräten; liefert, ob noch Arbeit offen ist.
func (n *Notifier) evaluateNoticeKind(ctx context.Context, j noticeJob, now time.Time) bool {
	log := n.cfg.Log.With("cluster", short(j.id), "kind", j.kind)
	// Bei ausdrücklicher Auflösung bleiben die Gerätevermerke eines
	// zurückgezogenen Tags stehen (Ruling H): Kommt er zurück, meldet nichts
	// doppelt. Den gespeicherten Hinweis räumt der Abgleich unten ab.
	for tag := range j.withdrawn {
		if noticeRules[j.kind].explicitResolve {
			break
		}
		if err := n.cfg.Store.ForgetNotice(ctx, j.id, j.kind, tag); err != nil {
			log.Warn("notify: forget withdrawn notice failed", "err", err)
			return true
		}
	}
	stored, err := n.cfg.Store.Notices(ctx, j.id, j.kind)
	if err != nil {
		log.Warn("notify: load notices failed", "err", err)
		return true
	}

	pending := false
	quiet := now.Before(n.startQuiet)
	// effective: was nach dem Abgleich als offen gilt (in der Schonfrist
	// auch gespeicherte, die gerade niemand meldet).
	effective := make(map[string]pushproto.Notice, len(j.open))
	for tag, o := range j.open {
		effective[tag] = o
	}
	var add []store.Notice
	var remove []string
	have := make(map[string]string, len(stored))
	for _, s := range stored {
		have[s.Tag] = s.Level
		if _, ok := j.open[s.Tag]; ok {
			continue
		}
		if quiet {
			effective[s.Tag] = pushproto.Notice{Tag: s.Tag, Level: s.Level, D: s.Blob}
			pending = true // nach der Schonfrist entfernen
			continue
		}
		remove = append(remove, s.Tag)
	}
	for _, tag := range sortedTags(j.open) {
		o := j.open[tag]
		if lvl, ok := have[tag]; !ok || lvl != o.Level {
			add = append(add, store.Notice{Kind: j.kind, Tag: tag, Level: o.Level, Blob: o.D})
		}
	}
	if len(add) > 0 || len(remove) > 0 {
		if err := n.cfg.Store.ReplaceNotices(ctx, j.id, j.kind, add, remove); err != nil {
			log.Warn("notify: store notices failed", "err", err)
			return true
		}
	}

	subs, err := n.cfg.Store.ListSubscriptions(ctx, j.id)
	if err != nil {
		log.Warn("notify: list subscriptions failed", "err", err)
		return true
	}
	rule := noticeRules[j.kind]
	for _, sub := range subs {
		threshold := pushproto.LevelRank(j.kind, sub.NoticeMin[j.kind])
		if threshold == 0 {
			continue // keine Schwelle für diese Art: keine Mitteilungen
		}
		if ctx.Err() != nil {
			return true
		}
		if n.notifyNotices(ctx, log, j, rule, threshold, sub, effective, now) {
			pending = true
		}
	}
	return pending
}

// notifyNotices entscheidet für ein Gerät: höchstens eine Nachricht je Tick,
// neue vor behobenen; liefert, ob für das Gerät noch etwas offen ist.
func (n *Notifier) notifyNotices(ctx context.Context, log *slog.Logger, j noticeJob, rule noticeRule, threshold int, sub store.Subscription, effective map[string]pushproto.Notice, now time.Time) bool {
	notified, err := n.cfg.Store.NoticesNotified(ctx, j.id, sub.DeviceID, j.kind)
	if err != nil {
		log.Warn("notify: load notified notices failed", "err", err)
		return true
	}
	prev := make(map[string]store.Notice, len(notified))
	for _, p := range notified {
		prev[p.Tag] = p
	}

	// dueNew: zu melden; silent: Vermerk still nachführen (Stufe geändert,
	// aber keine neue Mitteilung).
	var dueNew, silent, dueResolved []store.Notice
	for _, tag := range sortedTags(j.open) {
		o := j.open[tag]
		x := store.Notice{Kind: j.kind, Tag: tag, Level: o.Level, Blob: o.D}
		r := pushproto.LevelRank(j.kind, o.Level)
		p, had := prev[tag]
		pr := pushproto.LevelRank(j.kind, p.Level)
		switch {
		case r >= threshold && (!had || pr < threshold):
			dueNew = append(dueNew, x)
		case had && p.Level != o.Level:
			if rule.pushEveryRise && r >= threshold && r > pr {
				dueNew = append(dueNew, x)
			} else {
				silent = append(silent, x)
			}
		}
	}
	for _, p := range notified {
		if _, ok := effective[p.Tag]; ok {
			continue
		}
		// explicitResolve: nur ein erneuerter Tag gilt als behoben; fehlt er
		// aus anderem Grund, bleibt alles unverändert.
		if rule.explicitResolve && !j.renewed[p.Tag] {
			continue
		}
		dueResolved = append(dueResolved, p)
	}

	pending := false
	var m *deliver.Message
	var rec []store.Notice // gemeldet
	var gone []string      // als behoben gemeldet
	switch {
	case len(dueNew) > 0:
		sortByLevel(j.kind, dueNew)
		// Sammelmitteilung bei mehr als 3 neuen oder beim ersten Bericht des
		// Clusters (erste Auswertung, Gerät ohne Vermerke, mehr als 1 neu);
		// genau 1 neuer geht immer einzeln mit Kurztext raus.
		if len(dueNew) > maxSingleNew || (j.first && len(notified) == 0 && len(dueNew) > 1) {
			m, rec = summary(j.id, j.kind, pushproto.PushNoticeNew, dueNew), dueNew
		} else {
			m, rec = single(j.id, j.kind, pushproto.PushNoticeNew, dueNew[0], sub.Details), dueNew[:1]
			pending = len(dueNew) > 1
		}
		pending = pending || len(dueResolved) > 0
	case len(dueResolved) > 0:
		sortByLevel(j.kind, dueResolved)
		if len(dueResolved) == 1 {
			m = single(j.id, j.kind, pushproto.PushNoticeResolved, dueResolved[0], sub.Details)
		} else {
			m = summary(j.id, j.kind, pushproto.PushNoticeResolved, dueResolved)
		}
		for _, p := range dueResolved {
			gone = append(gone, p.Tag)
		}
	}
	if m != nil && !sub.LastNoticePushAt.IsZero() && now.Before(sub.LastNoticePushAt.Add(n.cfg.Cooldown)) {
		m, pending = nil, true
	}

	if m != nil {
		err := n.cfg.Sender.Send(ctx, sub.Platform, sub.Token, *m)
		switch {
		case err == nil:
		case errors.Is(err, deliver.ErrBadToken):
			log.Info("notify: device token invalid, subscription removed")
			if err := n.cfg.Store.DeleteByToken(ctx, sub.Token); err != nil {
				log.Warn("notify: delete subscription failed", "err", err)
			}
			return false
		case errors.Is(err, deliver.ErrRejected):
			// Dauerhaft abgelehnt: vermerken, damit nicht jeder Tick erneut sendet.
			log.Warn("notify: notice push rejected", "err", err)
		case errors.Is(err, deliver.ErrConfig):
			n.logConfigError(log, err, now)
			m, pending = nil, true
		default:
			log.Warn("notify: notice push unavailable, will retry", "err", err)
			m, pending = nil, true
		}
	}
	at := sub.LastNoticePushAt // ein stiller Vermerk startet keine Sperrzeit
	if m != nil {
		at = now
		silent = append(silent, rec...)
	} else {
		gone = nil
	}
	if len(silent) == 0 && len(gone) == 0 && m == nil {
		return pending
	}
	// Auch beim Herunterfahren vermerken: Die Mitteilung ist raus.
	if err := n.cfg.Store.MarkNoticesNotified(context.WithoutCancel(ctx), j.id, sub.DeviceID, j.kind, silent, gone, at); err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			// Anmeldung inzwischen gelöscht: nichts mehr zu vermerken.
			log.Debug("notify: subscription gone, notices not recorded")
		} else {
			log.Warn("notify: record notices failed", "err", err)
		}
	}
	return pending
}

func single(clusterID, kind, status string, x store.Notice, details bool) *deliver.Message {
	m := &deliver.Message{ClusterID: clusterID, Status: status, Kind: kind, Count: 1, Level: x.Level}
	if details {
		m.Details = x.Blob
	}
	return m
}

// summary: Sammelmitteilung ohne Kurztext; xs ist nach Stufe absteigend sortiert.
func summary(clusterID, kind, status string, xs []store.Notice) *deliver.Message {
	return &deliver.Message{ClusterID: clusterID, Status: status, Kind: kind, Count: len(xs), Level: xs[0].Level}
}

// sortByLevel: höchste Stufe zuerst, dann nach Tag.
func sortByLevel(kind string, xs []store.Notice) {
	sort.Slice(xs, func(a, b int) bool {
		ra, rb := pushproto.LevelRank(kind, xs[a].Level), pushproto.LevelRank(kind, xs[b].Level)
		if ra != rb {
			return ra > rb
		}
		return xs[a].Tag < xs[b].Tag
	})
}

func sortedTags(m map[string]pushproto.Notice) []string {
	out := make([]string, 0, len(m))
	for tag := range m {
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}
