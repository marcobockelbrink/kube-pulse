// Package push reports status changes of the cluster to the push relay.
//
// The reporter never holds up the pulse: Observe only stores the newest pulse
// and wakes the reporter goroutine. Failures back off (doubling) and, once the
// relay is back, only the newest state is sent. On shutdown the reporter signs
// off once, so the relay knows the silence that follows is intended.
package push

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

const (
	// DefaultHeartbeat is how often the unchanged status is repeated.
	DefaultHeartbeat = 15 * time.Minute
	// DefaultMinBackoff and DefaultMaxBackoff bound the wait after a failure.
	DefaultMinBackoff = 5 * time.Second
	DefaultMaxBackoff = 5 * time.Minute

	// DefaultSignOffTimeout bounds the single sign-off attempt on shutdown.
	DefaultSignOffTimeout = 5 * time.Second

	// noticesOff is how long notices and the updating flag stay out of the
	// reports after the relay rejected a report carrying them (400 or 413).
	noticesOff = time.Hour

	// syncWait is how long a yellow first report waits for the node watch to
	// sync; until then it is unknown whether a platform update is running.
	syncWait = 2 * time.Minute

	// greenSettle is how long the relay must have acknowledged green after
	// yellow or red until green counts as the last report. The relay sends
	// "green again" after its GreenDelay (2 min), but not before its Cooldown
	// (5 min) since the last push; see internal/relay/notify. Holding back
	// yellow before both are over would make it send a false one.
	greenSettle = 6 * time.Minute

	requestTimeout = 10 * time.Second
	maxResponse    = 4 << 10 // response bytes read at most
	maxNames       = 3
)

// ReporterConfig configures a Reporter. Zero durations take the defaults.
type ReporterConfig struct {
	RelayURL  string
	ClusterID string
	Keys      pushproto.Keys
	Replica   string
	// Client is copied; the copy gets a 10 s timeout (if none) and never
	// follows redirects. nil = a client with the system roots.
	Client *http.Client
	Now    func() time.Time

	Heartbeat, MinBackoff, MaxBackoff time.Duration
	// SignOffTimeout is how long Run waits for the sign-off after ctx ended.
	SignOffTimeout time.Duration
	Log            *slog.Logger
	// Notices are the sources of the notices in the report. nil = all
	// built-in kinds; an empty non-nil slice = none.
	Notices []NoticeSource
	// OnReported is called after every report the relay acknowledged (not
	// after a failed one), e.g. to sync the cluster settings. It must not block.
	OnReported func()
}

// Reporter sends status reports to the relay.
type Reporter struct {
	cfg    ReporterConfig
	client *http.Client

	mu     sync.Mutex
	latest *pulse.Pulse
	wake   chan struct{}

	failing bool // only touched by Run
	// noticesOffUntil: until then reports go without notices (only touched by Run).
	noticesOffUntil time.Time
	// droppedKinds are the kinds an older relay refused; they stay out of the
	// reports until droppedUntil (only touched by Run).
	droppedKinds map[string]bool
	droppedUntil time.Time
	// updatingOffUntil: until then reports go without the updating flag,
	// because an older relay refused it (only touched by Run).
	updatingOffUntil time.Time
}

// dropOrder is the order in which kinds are left out after a rejection:
// newest kind first, so an older relay still gets the kinds it knows.
var dropOrder = []string{"support", "node", "cert", "cve"}

// Replica is the replica id of a pod: hex of the first 8 bytes of SHA-256(podName).
func Replica(podName string) string {
	sum := sha256.Sum256([]byte(podName))
	return hex.EncodeToString(sum[:8])
}

// NewReporter creates a Reporter. It opens no connection until Run sends.
func NewReporter(cfg ReporterConfig) *Reporter {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = DefaultHeartbeat
	}
	if cfg.MinBackoff <= 0 {
		cfg.MinBackoff = DefaultMinBackoff
	}
	if cfg.MaxBackoff < cfg.MinBackoff {
		cfg.MaxBackoff = max(DefaultMaxBackoff, cfg.MinBackoff)
	}
	if cfg.SignOffTimeout <= 0 {
		cfg.SignOffTimeout = DefaultSignOffTimeout
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Notices == nil {
		cfg.Notices = []NoticeSource{cveNotices(cfg.Log), certNotices(cfg.Log, cfg.Now), nodeNotices(cfg.Log), supportNotices(cfg.Log, cfg.Now)}
	}
	var c http.Client
	if cfg.Client != nil {
		c = *cfg.Client
	} else {
		c.Transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	if c.Timeout == 0 {
		c.Timeout = requestTimeout
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Reporter{cfg: cfg, client: &c, wake: make(chan struct{}, 1)}
}

// Observe hands over the newest pulse. It never blocks; the newest wins.
func (r *Reporter) Observe(p pulse.Pulse) {
	r.mu.Lock()
	r.latest = &p
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Reporter) newest() *pulse.Pulse {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latest
}

func statusString(s pulse.Status) string {
	switch s {
	case pulse.StatusGreen:
		return "green"
	case pulse.StatusYellow:
		return "yellow"
	case pulse.StatusRed:
		return "red"
	}
	return ""
}

// reportStatus returns the status to report for p, empty if there is nothing
// to report yet. sent is the last status that counts as reported (see
// reported), waited the time since the first pulse of this process. Pods that hang while a node is
// drained are part of a platform update, so yellow waits for its end. After
// yellow or red it is reported nevertheless: green would read as "green
// again".
func reportStatus(p pulse.Pulse, sent string, waited time.Duration) string {
	if p.Status == pulse.StatusYellow {
		switch {
		case p.PlatformUpdate != nil && (sent == "" || sent == "green"):
			return "green"
		case !p.NodesSynced && sent == "" && waited < syncWait:
			return ""
		}
	}
	return statusString(p.Status)
}

// updating reports whether a report for p sent at now carries the updating
// flag: a platform update is running, the cluster is not red (red beats the
// update), and the relay has not refused the flag lately.
func (r *Reporter) updating(p pulse.Pulse, now time.Time) bool {
	return p.PlatformUpdate != nil && p.Status != pulse.StatusRed && !now.Before(r.updatingOffUntil)
}

// reported is what the relay knows from this replica.
type reported struct {
	acked string // last status the relay acknowledged
	// alarm is the last yellow or red the relay acknowledged or may have got.
	alarm string
	// greenSince is since when the relay has acknowledged nothing but green.
	greenSince time.Time
}

// ack records that the relay acknowledged status.
func (s *reported) ack(status string, now time.Time) {
	s.acked = status
	if status != "green" {
		s.maybe(status)
	} else if s.greenSince.IsZero() {
		s.greenSince = now
	}
}

// maybe records a report whose answer got lost: the relay may have it.
func (s *reported) maybe(status string) {
	if status != "green" {
		s.alarm, s.greenSince = status, time.Time{}
	}
}

// last is the status that counts as the last report. After yellow or red,
// green has to settle first; the first green of the process counts at once.
func (s *reported) last(now time.Time) string {
	if s.alarm != "" && (s.greenSince.IsZero() || now.Sub(s.greenSince) < greenSettle) {
		return s.alarm
	}
	return s.acked
}

// Run reports until ctx is cancelled, then signs off once if the relay has
// acknowledged at least one report, and returns after that attempt.
func (r *Reporter) Run(ctx context.Context) {
	acked := false
	defer func() {
		if acked && ctx.Err() != nil {
			r.signOff()
		}
	}()
	hb := time.NewTimer(r.cfg.Heartbeat)
	defer hb.Stop()
	var retry *time.Timer
	var retryC <-chan time.Time
	defer func() {
		if retry != nil {
			retry.Stop()
		}
	}()

	var sent reported
	var sentFP string     // fingerprint of the notices the relay acknowledged
	sentUpdating := false // updating flag of the last acknowledged report
	dirty := false        // newest state still has to be sent
	backoff := r.cfg.MinBackoff
	var first time.Time // when the first pulse was seen
	// hold runs while a first report is held back: without it only the next
	// pulse would release it, and there is none while listing fails.
	hold := time.NewTimer(syncWait)
	hold.Stop()
	defer hold.Stop()

	// toReport is the status to report for p as of now.
	toReport := func(p *pulse.Pulse) string {
		now := r.cfg.Now()
		if first.IsZero() {
			first = now
		}
		waited := now.Sub(first)
		st := reportStatus(*p, sent.last(now), waited)
		if st == "" && p.Status == pulse.StatusYellow {
			hold.Reset(syncWait - waited)
		}
		return st
	}
	// changed reports whether p has something the relay has not acknowledged.
	changed := func(p *pulse.Pulse) bool {
		st := toReport(p)
		return st != "" && (st != sent.acked || r.updating(*p, r.cfg.Now()) != sentUpdating || r.fingerprint(*p) != sentFP)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
			// only ever set: a pending report (e.g. a failed heartbeat)
			// must survive a later pulse with the same status
			if p := r.newest(); p != nil && changed(p) {
				dirty = true
			}
		case <-hold.C:
			if p := r.newest(); p != nil && changed(p) {
				dirty = true
			}
		case <-hb.C:
			if p := r.newest(); p != nil && toReport(p) != "" {
				dirty = true
			}
			hb.Reset(r.cfg.Heartbeat)
		case <-retryC:
			retryC = nil
		}
		if !dirty || retryC != nil {
			continue
		}
		p := r.newest()
		if p == nil {
			dirty = false
			continue
		}
		status := toReport(p)
		if status == "" {
			// Held back since dirty was set; hold or a later pulse sets it again.
			dirty = false
			continue
		}
		// The fingerprint first: if a step begins in between, the worst case is
		// one report too many, not a notice taken for acknowledged.
		fp := r.fingerprint(*p)
		notices := r.buildNotices(*p)
		updating, err := r.send(ctx, *p, status, notices)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.noteFailure(err)
			if maybeDelivered(err) {
				sent.maybe(status)
			}
			if retry == nil {
				retry = time.NewTimer(backoff)
			} else {
				retry.Reset(backoff)
			}
			retryC = retry.C
			backoff = min(backoff*2, r.cfg.MaxBackoff)
			continue
		}
		r.noteSuccess()
		acked = true
		if r.cfg.OnReported != nil {
			r.cfg.OnReported()
		}
		sent.ack(status, r.cfg.Now())
		sentFP, sentUpdating, dirty, backoff = fp, updating, false, r.cfg.MinBackoff
		if !hb.Stop() {
			select {
			case <-hb.C:
			default:
			}
		}
		hb.Reset(r.cfg.Heartbeat)
		// a newer, different state may have arrived meanwhile
		if n := r.newest(); n != nil && changed(n) {
			dirty = true
			select {
			case r.wake <- struct{}{}:
			default:
			}
		}
	}
}

// httpError is a non-2xx answer of the relay.
type httpError struct {
	code           int
	unknownCluster bool // 404 with {"error":"unknown_cluster"}
}

func (e httpError) Error() string { return "relay answered " + strconv.Itoa(e.code) }

// StatusCode is the HTTP status the relay answered with.
func (e httpError) StatusCode() int { return e.code }

func (r *Reporter) shortID() string {
	if len(r.cfg.ClusterID) > 8 {
		return r.cfg.ClusterID[:8]
	}
	return r.cfg.ClusterID
}

func (r *Reporter) noteFailure(err error) {
	if r.failing {
		return
	}
	r.failing = true
	attrs := []any{slog.String("cluster_id", r.shortID())}
	var he httpError
	if errors.As(err, &he) {
		attrs = append(attrs, slog.Int("status_code", he.code))
	} else {
		attrs = append(attrs, slog.String("error_class", errorClass(err)))
	}
	r.cfg.Log.Warn("push relay not reachable, reports are retried", attrs...)
}

func (r *Reporter) noteSuccess() {
	if !r.failing {
		return
	}
	r.failing = false
	r.cfg.Log.Info("push relay reachable again", slog.String("cluster_id", r.shortID()))
}

// errorClass names a transport error without URL or other request data.
func errorClass(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.As(err, &ne):
		return "network"
	}
	return "request"
}

func details(p pulse.Pulse) pushproto.Details {
	// Only nodes that are really not ready; joining and maintenance nodes are not.
	var notReady []string
	for _, n := range p.NotReadyNodes {
		if n.State == pulse.NodeNotReady {
			notReady = append(notReady, n.Name)
		}
	}
	d := pushproto.Details{NodesNotReady: len(notReady), PodsCrashing: max(p.PodsCrashing, len(p.CrashingPods)),
		PodsStuck: max(p.PodsStuck, len(p.StuckPods)), RolloutsStuck: max(p.RolloutsStuck, len(p.StuckRollouts))}
	// The list is cut at MaxListed; the counters are complete.
	if red := p.NodesTotal - p.NodesReady - p.NodesJoining - p.NodesMaintenance; red > 0 {
		d.NodesNotReady = max(d.NodesNotReady, red)
	}
	var rollouts []string
	for _, ro := range p.StuckRollouts {
		rollouts = append(rollouts, ro.Namespace+"/"+ro.Name)
	}
	// Yellow: rollouts first, they explain the crashing pods that follow.
	// Red: nodes and pods first, they are the reason for red.
	if p.Status == pulse.StatusYellow {
		d.Names = append(d.Names, rollouts...)
	}
	d.Names = append(d.Names, notReady...)
	for _, c := range p.CrashingPods {
		d.Names = append(d.Names, c.Namespace+"/"+c.Name)
	}
	for _, s := range p.StuckPods {
		d.Names = append(d.Names, s.Namespace+"/"+s.Name)
	}
	if p.Status != pulse.StatusYellow {
		d.Names = append(d.Names, rollouts...)
	}
	if len(d.Names) > maxNames {
		d.Names = d.Names[:maxNames]
	}
	return d
}

// signOff tells the relay that this replica shuts down: one attempt, bounded
// by SignOffTimeout, without details or keys. A failure is neither retried
// nor logged; an older relay simply rejects the unknown status.
func (r *Reporter) signOff() {
	ctx, cancel := context.WithTimeout(context.Background(), r.cfg.SignOffTimeout)
	defer cancel()
	_ = r.post(ctx, pushproto.StatusReport{
		Replica: r.cfg.Replica,
		Status:  pushproto.StatusBye,
		Time:    r.cfg.Now().UTC().Format(time.RFC3339),
	})
}

// send reports p with the given status, which may be a held back green (see
// reportStatus) and then carries no details; on 404 unknown_cluster it
// repeats once with keys. Neither the updating flag nor notices must ever
// take the status down: if the relay rejects a report that carries them with
// 400 or 413 (an older relay, too many notices), the same report goes out
// once more right away, first without updating, then without the newest kind,
// then the next older one (see dropOrder), until the relay accepts it; what
// was left out stays out for noticesOff, so an older relay still gets the
// rest. A missing kind tells the relay nothing, so nothing is resolved.
//
// updating only stays out if leaving it out was enough. If a kind had to go
// too, the flag may be innocent, and the next report carries it again.
//
// The result says whether the acknowledged report carried updating.
func (r *Reporter) send(ctx context.Context, p pulse.Pulse, status string, notices map[string][]pushproto.Notice) (updating bool, err error) {
	now := r.cfg.Now()
	if now.Before(r.noticesOffUntil) {
		notices = nil
	} else if now.Before(r.droppedUntil) && notices != nil {
		kept := map[string][]pushproto.Notice{}
		for k, v := range notices {
			if !r.droppedKinds[k] {
				kept[k] = v
			}
		}
		notices = kept
		if len(notices) == 0 {
			notices = nil
		}
	}
	rep := pushproto.StatusReport{
		Replica:  r.cfg.Replica,
		Status:   status,
		Time:     now.UTC().Format(time.RFC3339),
		Updating: r.updating(p, now),
		Notices:  notices,
	}
	if status != "green" {
		sealed, err := pushproto.SealDetails(r.cfg.Keys.Detail, r.cfg.ClusterID, details(p))
		if err != nil {
			return false, fmt.Errorf("seal details: %w", err)
		}
		rep.Details = sealed
	}
	err = r.postWithKeys(ctx, &rep)
	if rep.Updating && isRejection(err) {
		rep.Updating = false
		if err = r.postWithKeys(ctx, &rep); err == nil {
			r.updatingOffUntil = now.Add(noticesOff)
			r.cfg.Log.Warn("push relay rejected the updating flag, leaving it out for a while",
				slog.String("cluster_id", r.shortID()), slog.Duration("for", noticesOff))
		}
	}
	for _, kind := range dropOrder {
		if rep.Notices == nil || !isRejection(err) {
			break
		}
		if _, ok := rep.Notices[kind]; !ok {
			continue
		}
		// copy, so the caller's map stays whole
		kept := make(map[string][]pushproto.Notice, len(rep.Notices))
		for k, v := range rep.Notices {
			if k != kind {
				kept[k] = v
			}
		}
		rep.Notices = kept
		if len(kept) == 0 {
			rep.Notices = nil
		}
		if r.droppedKinds == nil || !now.Before(r.droppedUntil) {
			r.droppedKinds = map[string]bool{}
		}
		r.droppedKinds[kind] = true
		r.droppedUntil = now.Add(noticesOff)
		r.cfg.Log.Warn("push relay rejected the notices, leaving out a kind for a while",
			slog.String("cluster_id", r.shortID()), slog.String("kind", kind),
			slog.Duration("for", noticesOff))
		err = r.postWithKeys(ctx, &rep)
	}
	if rep.Notices != nil && isRejection(err) {
		// kinds unknown to dropOrder: all notices out
		r.noticesOffUntil = now.Add(noticesOff)
		rep.Notices = nil
		err = r.postWithKeys(ctx, &rep)
	}
	return rep.Updating, err
}

// maybeDelivered reports whether the relay may have processed a report that
// failed with err. Without an answer it is unknown; 502 and 504 come from a
// proxy in front of the relay that got no usable answer from it either.
func maybeDelivered(err error) bool {
	var he httpError
	return !errors.As(err, &he) || he.code == http.StatusBadGateway || he.code == http.StatusGatewayTimeout
}

// isRejection reports a 400 or 413 of the relay.
func isRejection(err error) bool {
	var he httpError
	return errors.As(err, &he) && (he.code == http.StatusBadRequest || he.code == http.StatusRequestEntityTooLarge)
}

// postWithKeys posts rep; on 404 unknown_cluster it repeats once with keys
// (and keeps them in rep for a further attempt).
func (r *Reporter) postWithKeys(ctx context.Context, rep *pushproto.StatusReport) error {
	err := r.post(ctx, *rep)
	var he httpError
	if rep.Keys == nil && errors.As(err, &he) && he.code == http.StatusNotFound && he.unknownCluster {
		rep.Keys = &pushproto.ReportKeys{
			Report:    base64.StdEncoding.EncodeToString(r.cfg.Keys.Report[:]),
			Subscribe: base64.StdEncoding.EncodeToString(r.cfg.Keys.Subscribe[:]),
		}
		err = r.post(ctx, *rep)
	}
	return err
}

func (r *Reporter) post(ctx context.Context, rep pushproto.StatusReport) error {
	body, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	u, err := url.JoinPath(r.cfg.RelayURL, "v1", "clusters", r.cfg.ClusterID, "status")
	if err != nil {
		return fmt.Errorf("relay url: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("relay request: %w", err)
	}
	ts := r.cfg.Now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(pushproto.HeaderTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(pushproto.HeaderSignature, pushproto.Sign(r.cfg.Keys.Report[:], http.MethodPost, req.URL.EscapedPath(), ts, body))
	resp, err := r.client.Do(req)
	if err != nil {
		// url.Error embeds the URL; keep only its cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	he := httpError{code: resp.StatusCode}
	if resp.StatusCode == http.StatusNotFound {
		var e struct {
			Error string `json:"error"`
		}
		he.unknownCluster = json.Unmarshal(b, &e) == nil && e.Error == "unknown_cluster"
	}
	return he
}
