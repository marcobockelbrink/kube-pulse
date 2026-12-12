package invite

import (
	"context"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"
)

// maxDisconnect is how long a watch may be down before Ready fails.
const maxDisconnect = 5 * time.Minute

// absentConfirmations: an unloaded store counts as absent (CRD not
// installed) only after this many completed list/watch attempts in a row
// ended NotFound, and only while no attempt has been in flight longer than
// maxAbsentAttempt. With client-go's reflector backoff (800 ms, factor 2,
// jitter 1.0) the second NotFound arrives 0.8-1.6 s after the first.
const (
	absentConfirmations = 2
	maxAbsentAttempt    = 10 * time.Second
)

// watched is an informer over one namespaced resource that tracks whether
// its list/watch is connected, shared by the invitation and the revocation
// store so both follow the same readiness rule (see ready).
type watched struct {
	inf cache.SharedIndexInformer
	now func() time.Time

	connMu       sync.Mutex
	disconnected time.Time // zero = connected
	notFound     int       // completed list/watch attempts in a row that ended NotFound
	inFlight     time.Time // start of the list/watch attempt in progress; zero = none
}

// newWatched builds (does not start) the informer over gvr in namespace.
func newWatched(c dynamic.Interface, gvr schema.GroupVersionResource, namespace string, now func() time.Time, idx cache.Indexers) *watched {
	w := &watched{now: now}
	res := c.Resource(gvr).Namespace(namespace)
	lw := &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
			w.begin(w.now())
			l, err := res.List(ctx, o)
			w.end(err)
			return l, err
		},
		WatchFuncWithContext: func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
			w.begin(w.now())
			wi, err := res.Watch(ctx, o)
			w.end(err)
			return wi, err
		},
	}
	w.inf = cache.NewSharedIndexInformer(cache.ToListWatcherWithWatchListSemantics(lw, c), &unstructured.Unstructured{}, 0, idx)
	return w
}

// begin stamps the disconnect time before a list/watch call if none is set, so
// a call that never returns still turns Unavailable; end clears it on success.
func (w *watched) begin(started time.Time) {
	w.connMu.Lock()
	if w.disconnected.IsZero() {
		w.disconnected = started
	}
	w.inFlight = started
	w.connMu.Unlock()
}

// end records the result of an attempt: a NotFound extends the run of
// NotFound answers, anything else (success included) resets it.
func (w *watched) end(err error) {
	w.connMu.Lock()
	defer w.connMu.Unlock()
	w.inFlight = time.Time{}
	if apierrors.IsNotFound(err) {
		w.notFound++
	} else {
		w.notFound = 0
	}
	if err == nil {
		w.disconnected = time.Time{}
	}
}

// ready returns, if the informer never completed its first full load,
// ErrAbsent when the resource type does not exist (the last
// absentConfirmations completed attempts all ended NotFound, and no attempt
// has been in flight for longer than maxAbsentAttempt) and ErrNotLoaded
// otherwise (first call in flight, a single NotFound, Forbidden, timeout,
// 429, 5xx, ...); once loaded, ErrUnavailable if it has been disconnected
// for more than 5 minutes, else nil. Deleting the CRD deletes all
// Revocations (the watch empties the cache) and relists end NotFound, but a
// loaded store only counts that as disconnected: synced replicas turn
// Unavailable after 5 minutes, while a restarted one reports absent.
func (w *watched) ready(now time.Time) error {
	w.connMu.Lock()
	d, notFound, inFlight := w.disconnected, w.notFound, w.inFlight
	w.connMu.Unlock()
	if !w.inf.HasSynced() {
		if notFound >= absentConfirmations && (inFlight.IsZero() || now.Sub(inFlight) <= maxAbsentAttempt) {
			return ErrAbsent
		}
		return ErrNotLoaded
	}
	if !d.IsZero() && now.Sub(d) > maxDisconnect {
		return ErrUnavailable
	}
	return nil
}
