package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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
)

// cveTracker fetches the relay's CVE list and matches versions against it.
// Run is the only writer; Check is safe from any goroutine.
type cveTracker struct {
	url    string
	client *http.Client
	now    func() time.Time
	log    *slog.Logger

	mu       sync.RWMutex
	list     *cve.List // nil until the first list arrived; never mutated
	listTime time.Time
	etag     string

	failing bool // only touched by refresh (Run's goroutine)
}

// newCVETracker builds a tracker for url. The client is copied: the copy gets
// a timeout (if none) and does not follow redirects; nil means system roots.
func newCVETracker(url string, client *http.Client, now func() time.Time, log *slog.Logger) *cveTracker {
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
	return &cveTracker{url: url, client: &c, now: now, log: log}
}

// Run fetches the list right away and then every `every` until ctx ends.
// After a failure it retries sooner (cveRetryMin, doubling up to every).
func (t *cveTracker) Run(ctx context.Context, every time.Duration) {
	retry := min(cveRetryMin, every)
	for {
		wait := every
		if !t.refresh(ctx) {
			wait = retry
			retry = min(retry*2, every)
		} else {
			retry = min(cveRetryMin, every)
		}
		timer := time.NewTimer(wait)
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
func (t *cveTracker) refresh(ctx context.Context) bool {
	err := t.fetch(ctx)
	if err != nil {
		if ctx.Err() == nil && !t.failing {
			t.log.Warn("CVE list: fetch from the relay failed, keeping the last list", slog.Any("error", err))
		}
		t.failing = true
		return false
	}
	if t.failing {
		t.log.Info("CVE list: fetch from the relay works again")
	}
	t.failing = false
	return true
}

// fetch performs one conditional GET. 304 keeps the list; any error keeps
// the last list and its time.
func (t *cveTracker) fetch(ctx context.Context) error {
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
		return fmt.Errorf("CVE list larger than %d bytes", maxCVEListBytes)
	}
	var l cve.List
	if err := json.Unmarshal(body, &l); err != nil {
		return fmt.Errorf("decode CVE list: %w", err)
	}
	listTime := l.Generated
	if listTime.IsZero() {
		listTime = t.now()
	}
	t.mu.Lock()
	t.list, t.listTime, t.etag = &l, listTime, resp.Header.Get("ETag")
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
// (/version, readable by every authenticated account: no extra RBAC). The
// value is reused for serverVersionTTL; on failure the last known value
// stays ("" = unknown, then only kubelets are matched). Only collect calls
// it.
func (a *Agent) apiServerVersion(ctx context.Context) string {
	if !a.serverVersionAt.IsZero() && a.now().Sub(a.serverVersionAt) < serverVersionTTL {
		return a.serverVersion
	}
	ctx, cancel := a.apiContext(ctx)
	defer cancel()
	info, err := discovery.ToServerVersionInterfaceWithContext(a.clientset().Discovery()).ServerVersionWithContext(ctx)
	// Retry only after the cache time, also after a failure: no discovery
	// call on every pulse while the API server refuses it.
	a.serverVersionAt = a.now()
	if err != nil || info == nil {
		if !a.serverVersionFailing {
			a.logger.Warn("CVE check: cannot read the API-server version, keeping the last known", slog.Any("error", err))
		}
		a.serverVersionFailing = true
		return a.serverVersion
	}
	a.serverVersionFailing = false
	a.serverVersion = truncateVersion(info.GitVersion)
	return a.serverVersion
}

// truncateVersion caps a cluster-supplied version string.
func truncateVersion(s string) string {
	const maxLen = 64
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}
