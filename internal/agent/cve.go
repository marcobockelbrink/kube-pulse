package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"k8s.io/client-go/discovery"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

const (
	// cveListPath is the relay route of the public Kubernetes CVE list.
	cveListPath = "/v1/cve/kubernetes"
	// cveFetchEvery is the regular interval between two list fetches.
	cveFetchEvery = 6 * time.Hour
	// cveRetryMin is the first wait after a failed fetch; it doubles up to
	// the regular interval, so a relay hiccup at start does not leave the
	// check pending for hours.
	cveRetryMin = time.Minute
	// cveRequestTimeout bounds one fetch.
	cveRequestTimeout = 30 * time.Second
	// maxCVEListBytes caps the response body.
	maxCVEListBytes = 8 << 20
	// serverVersionTTL is how long collect reuses the API-server version
	// before asking discovery again (upgrades show up within this time).
	serverVersionTTL = 10 * time.Minute
	// serverVersionTimeout bounds one query for the API-server version.
	serverVersionTimeout = 3 * time.Second
	// maxCVEListFuture is how far the list's time stamp may lie ahead of
	// the agent's clock (clock skew).
	maxCVEListFuture = time.Hour
	// maxVersionLen caps a cluster-supplied version string.
	maxVersionLen = 64
)

// cveTracker matches versions against the relay's CVE list.
type cveTracker struct{ listTracker[cve.List] }

// newCVETracker builds a tracker for url, see listTracker.init.
func newCVETracker(url string, client *http.Client, now func() time.Time, log *slog.Logger) *cveTracker {
	t := &cveTracker{}
	t.init("CVE list", func(l cve.List) time.Time { return l.Generated }, url, client, now, log)
	return t
}

// listTracker fetches a public JSON list of the relay and keeps the last good
// one. Run is the only writer; reading is safe from any goroutine.
type listTracker[T any] struct {
	name      string // for the log
	generated func(T) time.Time
	url       string
	client    *http.Client
	now       func() time.Time
	log       *slog.Logger

	mu       sync.RWMutex
	list     *T // nil until the first list arrived; never mutated
	listTime time.Time
	etag     string

	failing bool // only touched by refresh (Run's goroutine)
}

// init sets the tracker up for url. The client is copied: the copy gets a
// timeout (if none) and does not follow redirects; nil means system roots.
func (t *listTracker[T]) init(name string, generated func(T) time.Time, url string, client *http.Client, now func() time.Time, log *slog.Logger) {
	var c http.Client
	if client != nil {
		c = *client
	} else {
		c.Transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	if c.Timeout == 0 {
		c.Timeout = cveRequestTimeout
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	t.name, t.generated, t.url, t.client, t.now, t.log = name, generated, url, &c, now, log
}

// Run fetches the list right away and then every `every` until ctx ends.
// After a failure it retries sooner (cveRetryMin, doubling up to every).
// Every wait is spread by ±10 % (jitter), so agents do not hit the relay in
// lockstep.
func (t *listTracker[T]) Run(ctx context.Context, every time.Duration) {
	retry := min(cveRetryMin, every)
	for {
		wait := every
		if !t.refresh(ctx) {
			wait = retry
			retry = min(retry*2, every)
		} else {
			retry = min(cveRetryMin, every)
		}
		timer := time.NewTimer(jitter(wait))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// refresh fetches once and logs the first failure of a streak and the
// recovery after it.
func (t *listTracker[T]) refresh(ctx context.Context) bool {
	err := t.fetch(ctx)
	if err != nil {
		if ctx.Err() == nil && !t.failing {
			t.log.Warn(t.name+": fetch from the relay failed, trying again later", slog.Any("error", err))
		}
		t.failing = true
		return false
	}
	if t.failing {
		t.log.Info(t.name + ": fetch from the relay works again")
	}
	t.failing = false
	return true
}

// fetch performs one conditional GET. 304 keeps the list; any error keeps
// the last list and its time.
func (t *listTracker[T]) fetch(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, cveRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	t.mu.RLock()
	etag, loaded := t.etag, t.list != nil
	t.mu.RUnlock()
	if etag != "" && loaded {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified && loaded:
		return nil
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("relay answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCVEListBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxCVEListBytes {
		return fmt.Errorf("%s larger than %d bytes", t.name, maxCVEListBytes)
	}
	var l T
	if err := json.Unmarshal(body, &l); err != nil {
		return fmt.Errorf("decode %s: %w", t.name, err)
	}
	// A list without its time stamp (`{}`, `null`, missing "generated") or
	// from the future is broken: keep the good one instead of passing an
	// empty list off as fresh.
	at := t.generated(l)
	if at.IsZero() {
		return fmt.Errorf("%s without time stamp", t.name)
	}
	if at.After(t.now().Add(maxCVEListFuture)) {
		return fmt.Errorf("%s time stamp %s lies in the future", t.name, at.Format(time.RFC3339))
	}
	t.mu.Lock()
	t.list, t.listTime, t.etag = &l, at, resp.Header.Get("ETag")
	t.mu.Unlock()
	return nil
}

// Check matches v against the current list. A nil tracker means push is off.
// Findings are built fresh on every call, so pulses never share them.
func (t *cveTracker) Check(v cve.Versions) pulse.CVECheck {
	if t == nil {
		return pulse.CVECheck{State: pulse.CVENoPush}
	}
	t.mu.RLock()
	l, lt := t.list, t.listTime
	t.mu.RUnlock()
	if l == nil {
		return pulse.CVECheck{State: pulse.CVEPending}
	}
	return pulse.CVECheck{State: pulse.CVEOK, ListTime: lt, Findings: cve.Match(*l, v)}
}

// now is the agent's clock (test override a.clock).
func (a *Agent) now() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}

// apiServerVersion returns the API server's git version from discovery
// (/version, readable by every authenticated account: no extra RBAC). A known
// value is reused for serverVersionTTL; on failure the last known value stays.
// While no version is known yet ("" = unknown, the CVE check then makes no
// statement), every call asks again. Only collect calls it.
func (a *Agent) apiServerVersion(ctx context.Context) string {
	if !a.serverVersionAt.IsZero() && a.now().Sub(a.serverVersionAt) < serverVersionTTL {
		return a.serverVersion
	}
	// The pulse waits for this call, so it gets less time than the lists.
	ctx, cancel := context.WithTimeout(ctx, min(serverVersionTimeout, a.callTimeout()))
	defer cancel()
	info, err := discovery.ToServerVersionInterfaceWithContext(a.clientset().Discovery()).ServerVersionWithContext(ctx)
	// With a known version, retry only after the cache time, also after a
	// failure: no discovery call on every pulse while the API server refuses
	// it. Without one, the next pulse asks again.
	defer func() {
		a.serverVersionAt = time.Time{}
		if a.serverVersion != "" {
			a.serverVersionAt = a.now()
		}
	}()
	if err != nil || info == nil {
		if !a.serverVersionFailing {
			a.logger.Warn("cannot read the API-server version, trying again later", slog.Any("error", err))
		}
		a.serverVersionFailing = true
		return a.serverVersion
	}
	a.serverVersionFailing = false
	a.serverVersion = pulse.Truncate(info.GitVersion, maxVersionLen)
	return a.serverVersion
}

// jitter spreads d uniformly within ±10 %.
func jitter(d time.Duration) time.Duration {
	spread := int64(d / 10)
	if spread <= 0 {
		return d
	}
	return d - time.Duration(spread) + time.Duration(rand.Int64N(2*spread+1))
}
