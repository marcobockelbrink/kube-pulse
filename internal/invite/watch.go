package invite

import (
	"context"
	"sync"
	"time"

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

// watched is an informer over one namespaced resource that tracks whether
// its list/watch is connected, shared by the invitation and the revocation
// store so both follow the same readiness rule (see ready).
type watched struct {
	inf cache.SharedIndexInformer
	now func() time.Time

	connMu       sync.Mutex
	disconnected time.Time // zero = connected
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
	w.connMu.Unlock()
}

func (w *watched) end(err error) {
	if err != nil {
		return
	}
	w.connMu.Lock()
	w.disconnected = time.Time{}
	w.connMu.Unlock()
}

// ready returns ErrNotLoaded if the informer never completed its first full
// load, ErrUnavailable if it has been disconnected for more than 5 minutes,
// else nil.
func (w *watched) ready(now time.Time) error {
	if !w.inf.HasSynced() {
		return ErrNotLoaded
	}
	w.connMu.Lock()
	d := w.disconnected
	w.connMu.Unlock()
	if !d.IsZero() && now.Sub(d) > maxDisconnect {
		return ErrUnavailable
	}
	return nil
}
