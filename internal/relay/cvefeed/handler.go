package cvefeed

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/relay/clientip"
	"github.com/kubemobadmin/kube-pulse/internal/relay/httpx"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
)

// Route ist der öffentliche Pfad der Liste.
const Route = "/v1/cve/kubernetes"

// Handler bedient die Route einer Liste (GET /v1/cve/kubernetes und die der
// Kubernetes-Versionen): die aktuelle Liste mit ETag, 304 bei passendem
// If-None-Match, 503 vor der ersten Liste mit dem Code Unavailable (leer =
// cve_list_unavailable). PerIP begrenzt Abrufe je Adresse und Tag.
type Handler struct {
	Feed    *Feed
	PerIP   *ratelimit.Daily
	Trusted []netip.Prefix
	Now     func() time.Time
	Log     *slog.Logger
	// Unavailable ist der Fehlercode, solange es noch keine Liste gibt.
	Unavailable string
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpx.Problem(w, http.StatusMethodNotAllowed, "method_not_allowed", 0)
		return
	}
	if !h.PerIP.Allow(clientip.Key(clientip.From(r, h.Trusted))) {
		httpx.Problem(w, http.StatusTooManyRequests, "rate_limited", httpx.UntilUTCMidnight(h.Now()))
		return
	}
	body, etag, ok := h.Feed.Current()
	if !ok {
		code := h.Unavailable
		if code == "" {
			code = "cve_list_unavailable"
		}
		httpx.Problem(w, http.StatusServiceUnavailable, code, time.Hour)
		return
	}
	quoted := `"` + etag + `"`
	hd := w.Header()
	hd.Set("ETag", quoted)
	hd.Set("Cache-Control", "public, max-age=3600")
	if etagMatches(r.Header.Get("If-None-Match"), quoted) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// etagMatches prüft If-None-Match (schwacher Vergleich, RFC 9110 13.1.2).
func etagMatches(header, quoted string) bool {
	if header == "" {
		return false
	}
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimSpace(t)
		if t == "*" || strings.TrimPrefix(t, "W/") == quoted {
			return true
		}
	}
	return false
}
