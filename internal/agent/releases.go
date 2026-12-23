package agent

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/k8srelease"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// releaseListPath is the relay route of the public list of Kubernetes releases.
const releaseListPath = "/v1/kubernetes/releases"

// releaseTracker looks the cluster's version up in the relay's release list.
type releaseTracker struct{ listTracker[k8srelease.List] }

// newReleaseTracker builds a tracker for url, see listTracker.init.
func newReleaseTracker(url string, client *http.Client, now func() time.Time, log *slog.Logger) *releaseTracker {
	t := &releaseTracker{}
	t.init("release list", func(l k8srelease.List) time.Time { return l.Generated }, url, client, now, log)
	return t
}

// Info says what is known about the API server's raw version. Without a relay
// (nil tracker), without a list and for unlisted versions that is only the
// version itself.
func (t *releaseTracker) Info(apiServer string) pulse.ClusterInfo {
	out := pulse.ClusterInfo{APIServer: apiServer}
	if t == nil {
		return out
	}
	t.mu.RLock()
	l, lt := t.list, t.listTime
	t.mu.RUnlock()
	if l == nil {
		return out
	}
	if i, ok := l.Lookup(apiServer); ok {
		out.NewerPatch, out.SupportEnds, out.Managed = i.NewerPatch, i.EOL, i.Managed
		out.ListTime = lt
	}
	return out
}
