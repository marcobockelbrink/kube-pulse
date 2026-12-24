package agent

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/cve"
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
// (nil tracker) or a list that is the version itself and whether it is a build
// of a provider; for unlisted versions also the time of the list.
func (t *releaseTracker) Info(apiServer string) pulse.ClusterInfo {
	out := pulse.ClusterInfo{APIServer: apiServer}
	_, out.Managed, _ = cve.CoreVersion(apiServer)
	if t == nil {
		return out
	}
	t.mu.RLock()
	l, lt := t.list, t.listTime
	t.mu.RUnlock()
	if l == nil {
		return out
	}
	out.ListTime = lt
	if i, ok := l.Lookup(apiServer); ok {
		out.NewerPatch, out.SupportEnds = i.NewerPatch, i.EOL
	}
	return out
}
