// Package pushapi bedient die Push-Endpunkte des Relays:
//
//	PUT    /v1/subscriptions/{cluster}/{device}   (Schlüssel subscribe_key)
//	DELETE /v1/subscriptions/{cluster}/{device}   (Schlüssel subscribe_key)
//	POST   /v1/clusters/{cluster}/status          (Schlüssel report_key)
//
// Jede Anfrage ist mit pushproto unterschrieben (Methode, Pfad, Zeitstempel,
// Body). Grenzen werden erst nach gültiger Unterschrift gezählt, damit Fremde
// kein Kontingent eines Clusters verbrauchen können. Logs enthalten nie Token,
// Schlüssel, Unterschriften, Bodys, Details oder Geräte-IDs; die cluster_id
// höchstens mit den ersten 8 Zeichen.
package pushapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/clientip"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	maxBody = 4 << 10
	// Statusmeldungen je Cluster in einer rollierenden Stunde.
	reportsPerHour = 60
	reportWindow   = time.Hour
	// Abstand der Sammel-Logzeile für abgewiesene Meldungen.
	dropLogEvery = time.Minute
	// Abgewiesene Anfragen je Adresse (IPv6: /56) und Minute; darüber 429
	// rate_limited vor jeder Datenbankabfrage. Die Tabelle hält höchstens
	// rejectMaxKeys Adressen.
	rejectLimit   = 120
	rejectWindow  = time.Minute
	rejectMaxKeys = 10_000
	// Abstand der Sammelzeile für abgewiesene Anfragen und der Error-Zeile
	// „cluster limit reached“.
	rejectLogEvery = time.Minute
	minToken       = 64
	maxToken       = 200
	keyLen         = 32
)

// Routen (Go-1.22-Muster).
const (
	routePut    = "PUT /v1/subscriptions/{cluster}/{device}"
	routeDelete = "DELETE /v1/subscriptions/{cluster}/{device}"
	routeStatus = "POST /v1/clusters/{cluster}/status"
)

// Notifier ist der Teil von notify.Notifier, den die Endpunkte brauchen.
type Notifier interface {
	Report(clusterID, replica, status, details string)
	Wake(clusterID string)
}

// Storage ist der Teil des Stores, den die Endpunkte brauchen.
type Storage interface {
	GetCluster(ctx context.Context, id string) (store.Cluster, error)
	CreateCluster(ctx context.Context, c store.Cluster, max int) error
	TouchCluster(ctx context.Context, id string, t time.Time) error
	PutSubscription(ctx context.Context, sub store.Subscription, maxPerCluster int) error
	DeleteSubscription(ctx context.Context, clusterID, deviceID string) error
}

// Handler bedient die Push-Endpunkte. MaxClusters und MaxDevices müssen
// gesetzt sein; NewPerIP begrenzt neue Cluster je Adresse und Tag.
type Handler struct {
	Store       Storage
	Notifier    Notifier
	Trusted     []netip.Prefix
	Now         func() time.Time
	Log         *slog.Logger
	NewPerIP    *ratelimit.Daily
	MaxClusters int
	MaxDevices  int

	once    sync.Once
	muxOnce sync.Once
	mux     *http.ServeMux
	reports *hourly
	drops   dropCounter
	rejects rejectLog
	perIP   rejectLimiter

	fullMu  sync.Mutex
	fullLog time.Time // letzte Error-Zeile „cluster limit reached“
}

type apiError struct {
	status int
	code   string
}

var (
	errField       = apiError{http.StatusBadRequest, "invalid_field"}
	errEnvironment = apiError{http.StatusBadRequest, "unsupported_environment"}
	errSignature   = apiError{http.StatusUnauthorized, "bad_signature"}
	errUnknown     = apiError{http.StatusNotFound, "unknown_cluster"}
	errDevices     = apiError{http.StatusConflict, "too_many_devices"}
	errTooLarge    = apiError{http.StatusRequestEntityTooLarge, "too_large"}
	errRate        = apiError{http.StatusTooManyRequests, "rate_limited"}
	errInternal    = apiError{http.StatusInternalServerError, "internal"}
	errUnavailable = apiError{http.StatusServiceUnavailable, "push_unavailable"}
)

func (h *Handler) init() {
	h.once.Do(func() { h.reports = newHourly(reportsPerHour, reportWindow, h.MaxClusters) })
}

// Register hängt die drei Routen in mux ein.
func (h *Handler) Register(mux *http.ServeMux) {
	h.init()
	mux.HandleFunc(routePut, h.guard(h.subscribe))
	mux.HandleFunc(routeDelete, h.guard(h.unsubscribe))
	mux.HandleFunc(routeStatus, h.guard(h.status))
}

// guard weist eine Adresse, die in dieser Minute schon rejectLimit
// abgewiesene Anfragen hatte, mit 429 ab – vor Body und Datenbank.
func (h *Handler) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.perIP.blocked(h.ipKey(r), h.Now()) {
			h.rejects.add(h.Log, errRate.code)
			writeJSON(w, errRate.status, map[string]string{"error": errRate.code})
			return
		}
		next(w, r)
	}
}

func (h *Handler) ipKey(r *http.Request) string {
	return clientip.Key(clientip.From(r, h.Trusted))
}

// ServeHTTP bedient die Routen über einen eigenen Mux (Tests, Einbettung
// ohne Register); alles andere ergibt 404 not_found.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.muxOnce.Do(func() {
		h.mux = http.NewServeMux()
		h.Register(h.mux)
		h.mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		})
	})
	h.mux.ServeHTTP(w, r)
}

// Unavailable hängt die Routen so ein, dass sie 503 push_unavailable liefern
// (Relay ohne APNs-Einstellungen).
func Unavailable(mux *http.ServeMux) {
	f := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, errUnavailable.status, map[string]string{"error": errUnavailable.code})
	}
	for _, p := range []string{routePut, routeDelete, routeStatus} {
		mux.HandleFunc(p, f)
	}
}

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// readBody liest höchstens maxBody Bytes.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *apiError) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, &errTooLarge
		}
		return nil, &errField
	}
	return b, nil
}

func jsonContent(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

// decodeStrict nimmt genau ein JSON-Objekt ohne unbekannte Felder an.
func decodeStrict(b []byte, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return false
	}
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

// verify prüft die Unterschrift; zu kurze Schlüssel gelten nie als gültig.
func (h *Handler) verify(key []byte, r *http.Request, body []byte) bool {
	if len(key) < keyLen {
		return false
	}
	return pushproto.Verify(key, r.Method, r.URL.EscapedPath(), r.Header.Get(pushproto.HeaderTimestamp),
		r.Header.Get(pushproto.HeaderSignature), body, h.Now()) == nil
}

// subscriptionRequest liest Pfad und Body und prüft die Unterschrift mit dem
// subscribe_key des Clusters.
func (h *Handler) subscriptionRequest(w http.ResponseWriter, r *http.Request) (cluster, device string, body []byte, aerr *apiError) {
	cluster, device = r.PathValue("cluster"), r.PathValue("device")
	if !isHex(cluster, 32) || !isHex(device, 32) {
		return "", "", nil, &errField
	}
	body, aerr = readBody(w, r)
	if aerr != nil {
		return "", "", nil, aerr
	}
	c, err := h.Store.GetCluster(r.Context(), cluster)
	if errors.Is(err, store.ErrNotFound) {
		return "", "", nil, &errUnknown
	}
	if err != nil {
		h.Log.Error("push: get cluster failed", "err", err)
		return "", "", nil, &errInternal
	}
	if !h.verify(c.SubscribeKey, r, body) {
		return "", "", nil, &errSignature
	}
	return cluster, device, body, nil
}

func (h *Handler) subscribe(w http.ResponseWriter, r *http.Request) {
	cluster, device, body, aerr := h.subscriptionRequest(w, r)
	if aerr != nil {
		h.fail(w, r, *aerr, "subscribe", cluster)
		return
	}
	var s pushproto.Subscription
	switch {
	case !jsonContent(r) || !decodeStrict(body, &s):
		aerr = &errField
	case s.Platform != "ios":
		aerr = &errField
	case len(s.Token) < minToken || len(s.Token) > maxToken || !hexString(s.Token):
		aerr = &errField
	case s.Environment != "production":
		aerr = &errEnvironment
	}
	if aerr != nil {
		h.fail(w, r, *aerr, "subscribe", cluster)
		return
	}
	err := h.Store.PutSubscription(r.Context(), store.Subscription{
		ClusterID: cluster, DeviceID: device, Platform: s.Platform, Token: s.Token,
		Red: s.Red, Yellow: s.Yellow, Green: s.Green, Details: s.Details,
	}, h.MaxDevices)
	switch {
	case errors.Is(err, store.ErrFull):
		h.fail(w, r, errDevices, "subscribe", cluster)
		return
	case errors.Is(err, store.ErrNotFound): // gerade aufgeräumt
		h.fail(w, r, errUnknown, "subscribe", cluster)
		return
	case err != nil:
		h.Log.Error("push: store subscription failed", "cluster", short(cluster), "err", err)
		h.fail(w, r, errInternal, "subscribe", cluster)
		return
	}
	// Ein schon roter Cluster soll das neue Gerät sofort erreichen.
	h.Notifier.Wake(cluster)
	h.Log.Info("push: subscription stored", "cluster", short(cluster))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func hexString(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

func (h *Handler) unsubscribe(w http.ResponseWriter, r *http.Request) {
	cluster, device, _, aerr := h.subscriptionRequest(w, r)
	if aerr != nil {
		h.fail(w, r, *aerr, "unsubscribe", cluster)
		return
	}
	if err := h.Store.DeleteSubscription(r.Context(), cluster, device); err != nil {
		h.Log.Error("push: delete subscription failed", "cluster", short(cluster), "err", err)
		h.fail(w, r, errInternal, "unsubscribe", cluster)
		return
	}
	h.Log.Info("push: subscription removed", "cluster", short(cluster))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func validReport(rep *pushproto.StatusReport) bool {
	switch rep.Status {
	case "green", "yellow", "red":
	default:
		return false
	}
	if !isHex(rep.Replica, 16) {
		return false
	}
	if _, err := time.Parse(time.RFC3339, rep.Time); err != nil {
		return false
	}
	if rep.Details != "" {
		if len(rep.Details) > pushproto.MaxDetails {
			return false
		}
		if _, err := base64.StdEncoding.DecodeString(rep.Details); err != nil {
			return false
		}
	}
	return true
}

// firstContactKeys dekodiert die mitgeschickten Schlüssel und prüft, dass
// sie die cluster_id ergeben.
func firstContactKeys(k *pushproto.ReportKeys, cluster string) (report, subscribe [32]byte, ok bool) {
	rb, err1 := base64.StdEncoding.DecodeString(k.Report)
	sb, err2 := base64.StdEncoding.DecodeString(k.Subscribe)
	if err1 != nil || err2 != nil || len(rb) != keyLen || len(sb) != keyLen {
		return report, subscribe, false
	}
	copy(report[:], rb)
	copy(subscribe[:], sb)
	id := pushproto.ClusterID(report, subscribe)
	return report, subscribe, subtle.ConstantTimeCompare([]byte(id), []byte(cluster)) == 1
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	cluster := r.PathValue("cluster")
	if !isHex(cluster, 32) {
		h.fail(w, r, errField, "status", "")
		return
	}
	body, aerr := readBody(w, r)
	if aerr != nil {
		h.fail(w, r, *aerr, "status", cluster)
		return
	}
	var rep pushproto.StatusReport
	if !jsonContent(r) || !decodeStrict(body, &rep) || !validReport(&rep) {
		h.fail(w, r, errField, "status", cluster)
		return
	}
	ctx := r.Context()
	c, err := h.Store.GetCluster(ctx, cluster)
	switch {
	case err == nil:
		// Bekannter Cluster: gespeicherte Schlüssel gelten, keys im Body nie.
		if !h.verify(c.ReportKey, r, body) {
			h.fail(w, r, errSignature, "status", cluster)
			return
		}
	case errors.Is(err, store.ErrNotFound):
		if aerr := h.firstContact(r, cluster, &rep, body); aerr != nil {
			h.fail(w, r, *aerr, "first-contact", cluster)
			return
		}
	default:
		h.Log.Error("push: get cluster failed", "err", err)
		h.fail(w, r, errInternal, "status", cluster)
		return
	}
	now := h.Now()
	if !h.reports.allow(cluster, now) {
		h.drops.add(h.Log, now)
		writeJSON(w, errRate.status, map[string]string{"error": errRate.code})
		return
	}
	if err := h.Store.TouchCluster(ctx, cluster, now); err != nil {
		h.Log.Error("push: touch cluster failed", "cluster", short(cluster), "err", err)
		h.fail(w, r, errInternal, "status", cluster)
		return
	}
	h.Notifier.Report(cluster, rep.Replica, rep.Status, rep.Details)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// firstContact legt einen unbekannten Cluster an, wenn die mitgeschickten
// Schlüssel die cluster_id ergeben und die Unterschrift damit stimmt.
func (h *Handler) firstContact(r *http.Request, cluster string, rep *pushproto.StatusReport, body []byte) *apiError {
	if rep.Keys == nil {
		return &errUnknown
	}
	ip := h.ipKey(r)
	if h.NewPerIP.Exhausted(ip) {
		return &errRate
	}
	report, subscribe, ok := firstContactKeys(rep.Keys, cluster)
	if !ok || !h.verify(report[:], r, body) {
		return &errSignature
	}
	if !h.NewPerIP.Allow(ip) {
		return &errRate
	}
	ctx := r.Context()
	err := h.Store.CreateCluster(ctx, store.Cluster{
		ID: cluster, ReportKey: report[:], SubscribeKey: subscribe[:], LastReport: h.Now(),
	}, h.MaxClusters)
	switch {
	case err == nil:
		h.Log.Info("push: cluster registered", "cluster", short(cluster))
		return nil
	case errors.Is(err, store.ErrFull):
		h.logClusterLimit()
		return &errUnavailable
	case errors.Is(err, store.ErrExists):
		// Gleichzeitiger Erstkontakt: gegen die gespeicherten Schlüssel prüfen.
		c, err := h.Store.GetCluster(ctx, cluster)
		if err != nil {
			h.Log.Error("push: get cluster failed", "err", err)
			return &errInternal
		}
		if !h.verify(c.ReportKey, r, body) {
			return &errSignature
		}
		return nil
	default:
		h.Log.Error("push: create cluster failed", "cluster", short(cluster), "err", err)
		return &errInternal
	}
}

// fail antwortet mit e. Einzelzeilen gehen nur ins Debug-Log; Info bekommt
// höchstens einmal je Minute eine Sammelzeile je Code. Abweisungen wegen der
// Anfrage (4xx) zählen gegen die Adresse, Serverfehler (5xx) nicht.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, e apiError, stage, cluster string) {
	h.Log.Debug("push rejected", "stage", stage, "code", e.code, "cluster", short(cluster))
	h.rejects.add(h.Log, e.code)
	if e.status < http.StatusInternalServerError {
		h.perIP.record(h.ipKey(r), h.Now())
	}
	writeJSON(w, e.status, map[string]string{"error": e.code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// hourly zählt Meldungen je Schlüssel in einem rollierenden Fenster, nur im
// Speicher. Die Tabelle hält höchstens maxKeys Schlüssel; ist sie auch nach
// dem Entfernen abgelaufener Einträge voll, wird ein neuer Schlüssel
// abgelehnt (fail closed).
type hourly struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	maxKeys int
	seen    map[string][]time.Time
}

func newHourly(limit int, window time.Duration, maxKeys int) *hourly {
	return &hourly{limit: limit, window: window, maxKeys: maxKeys, seen: map[string][]time.Time{}}
}

func (l *hourly) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	ts, known := l.seen[key]
	if !known && len(l.seen) >= l.maxKeys {
		l.prune(cutoff)
		if len(l.seen) >= l.maxKeys {
			return false
		}
	}
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	ts = ts[i:]
	if len(ts) >= l.limit {
		l.seen[key] = ts
		return false
	}
	l.seen[key] = append(ts, now)
	return true
}

// prune entfernt Schlüssel ohne Meldung im Fenster (mu gehalten).
func (l *hourly) prune(cutoff time.Time) {
	for k, ts := range l.seen {
		if len(ts) == 0 || !ts[len(ts)-1].After(cutoff) {
			delete(l.seen, k)
		}
	}
}

// dropCounter zählt abgewiesene Meldungen und loggt höchstens einmal je
// dropLogEvery eine Sammelzeile.
type dropCounter struct {
	mu   sync.Mutex
	n    int
	last time.Time
}

func (d *dropCounter) add(log *slog.Logger, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.n++
	if !d.last.IsZero() && now.Sub(d.last) < dropLogEvery {
		return
	}
	log.Warn("push: status reports rate limited", "dropped", d.n)
	d.n, d.last = 0, now
}

// logClusterLimit meldet die volle Cluster-Tabelle als Error, höchstens
// einmal je rejectLogEvery.
func (h *Handler) logClusterLimit() {
	now := h.Now()
	h.fullMu.Lock()
	due := h.fullLog.IsZero() || now.Sub(h.fullLog) >= rejectLogEvery
	if due {
		h.fullLog = now
	}
	h.fullMu.Unlock()
	if due {
		h.Log.Error("push: cluster limit reached", "max", h.MaxClusters)
	}
}

// rejectLog zählt abgewiesene Anfragen je Code. Die erste Abweisung nach
// einer Sammelzeile stellt einen Timer; läuft er ab, geht je Code eine
// Info-Zeile raus. So kommt höchstens eine Zeile je Code und Minute, und
// auch die letzte Runde wird ohne weitere Anfrage geloggt.
type rejectLog struct {
	mu        sync.Mutex
	counts    map[string]int
	armed     bool
	afterFunc func(time.Duration, func()) // nil: time.AfterFunc (Tests ersetzen ihn)
}

func (l *rejectLog) add(log *slog.Logger, code string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts == nil {
		l.counts = map[string]int{}
	}
	l.counts[code]++
	if l.armed {
		return
	}
	l.armed = true
	after := l.afterFunc
	if after == nil {
		after = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	after(rejectLogEvery, func() { l.flush(log) })
}

func (l *rejectLog) flush(log *slog.Logger) {
	l.mu.Lock()
	counts := l.counts
	l.counts, l.armed = nil, false
	l.mu.Unlock()
	codes := make([]string, 0, len(counts))
	for c := range counts {
		codes = append(codes, c)
	}
	sort.Strings(codes)
	for _, c := range codes {
		log.Info("push rejected", "code", c, "count", counts[c], "period", rejectLogEvery.String())
	}
}

// rejectLimiter zählt abgewiesene Anfragen je Adresse in festen Fenstern
// (nur im Speicher). Ist die Tabelle auch nach dem Entfernen abgelaufener
// Fenster voll, wird eine neue Adresse nicht gezählt (fail open): Die
// Grenze schützt die Datenbank vor einzelnen lauten Adressen, nicht vor
// einem verteilten Angriff, und darf echte Agents nicht aussperren.
type rejectLimiter struct {
	mu sync.Mutex
	m  map[string]*rejectWindowState
}

type rejectWindowState struct {
	start time.Time
	n     int
}

func (l *rejectLimiter) blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.m[key]
	return w != nil && now.Sub(w.start) < rejectWindow && w.n >= rejectLimit
}

func (l *rejectLimiter) record(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*rejectWindowState{}
	}
	w := l.m[key]
	if w != nil && now.Sub(w.start) < rejectWindow {
		w.n++
		return
	}
	if w == nil && len(l.m) >= rejectMaxKeys {
		for k, v := range l.m {
			if now.Sub(v.start) >= rejectWindow {
				delete(l.m, k)
			}
		}
		if len(l.m) >= rejectMaxKeys {
			return
		}
	}
	l.m[key] = &rejectWindowState{start: now, n: 1}
}
