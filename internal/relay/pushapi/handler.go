// Package pushapi bedient die Push-Endpunkte des Relays:
//
//	PUT    /v1/subscriptions/{cluster}/{device}   (Schlüssel subscribe_key)
//	DELETE /v1/subscriptions/{cluster}/{device}   (Schlüssel subscribe_key)
//	POST   /v1/clusters/{cluster}/status          (Schlüssel report_key)
//	PUT    /v1/clusters/{cluster}/sleep/{device}  (Schlüssel subscribe_key)
//	DELETE /v1/clusters/{cluster}/sleep/{device}  (Schlüssel subscribe_key)
//	GET    /v1/clusters/{cluster}/state/{device}  (Schlüssel subscribe_key oder Leseschlüssel des Geräts)
//	PUT    /v1/clusters/{cluster}/settings        (Schlüssel report_key)
//	GET    /v1/clusters/{cluster}/settings        (Schlüssel report_key)
//
// Jede Anfrage ist mit pushproto unterschrieben (Methode, Pfad, Zeitstempel,
// Body). Grenzen werden erst nach gültiger Unterschrift gezählt, damit Fremde
// kein Kontingent eines Clusters verbrauchen können. Logs enthalten nie Token,
// Schlüssel, Unterschriften, Bodys, Details, Schlafzeiten oder Geräte-IDs; die cluster_id
// höchstens mit den ersten 8 Zeichen.
package pushapi

import (
	"bytes"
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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/relay/clientip"
	"github.com/kubemobadmin/kube-pulse/internal/relay/fcm"
	"github.com/kubemobadmin/kube-pulse/internal/relay/httpx"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	maxBody = 4 << 10
	// statusBaseBody ist das Budget eines Berichts ohne Hinweise (Details, Schlüssel).
	statusBaseBody = 4 << 10
	// noticeJSONOverhead deckt Tag, Stufe und Feldnamen eines Hinweises neben dem Kurztext.
	noticeJSONOverhead = 128
	// Statusmeldungen je Cluster in einer rollierenden Stunde.
	reportsPerHour       = 60
	subscriptionsPerHour = 120 // An- und Abmeldungen und Änderungen der Schlafzeit je Cluster
	// Abfragen des Stands je Cluster; eigenes Kontingent, damit Lesen das
	// Anmelden nicht aussperrt (50 Geräte, je alle paar Minuten).
	stateReadsPerHour = 1200
	// Einstellungen ablegen je Cluster und Stunde (eigenes Kontingent, damit
	// sie die Statusberichte nicht verdrängen); Lesen zählt bei den Abfragen.
	settingsPutsPerHour = 60
	// Der Einstellungs-Blob (Base64) ist höchstens so lang; der Body hat Luft
	// für Version und Feldnamen.
	maxSettingsBlob = 512
	maxSettingsBody = 1 << 10
	// Größe der Tabelle gesehener Lese-Unterschriften. Ist sie voll, fällt
	// der älteste Eintrag heraus (dessen Anfrage ließe sich dann wiederholen).
	readReplayEntries = 50000
	reportWindow      = time.Hour
	// Abstand der Sammel-Logzeile für abgewiesene Meldungen.
	dropLogEvery = time.Minute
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
	routeSleep  = "PUT /v1/clusters/{cluster}/sleep/{device}"
	routeWake   = "DELETE /v1/clusters/{cluster}/sleep/{device}"
	routeState  = "GET /v1/clusters/{cluster}/state/{device}"

	routeSettingsPut = "PUT /v1/clusters/{cluster}/settings"
	routeSettingsGet = "GET /v1/clusters/{cluster}/settings"
)

// Notifier ist der Teil von notify.Notifier, den die Endpunkte brauchen.
type Notifier interface {
	Report(clusterID, replica, status, details string, updating bool)
	// SignOff meldet eine Replika ab; true, wenn keine lebende mehr bekannt ist.
	SignOff(clusterID, replica string) bool
	// Status liefert die Ampelfarbe des Clusters, "" ohne aktuelle Meldung.
	Status(clusterID string) string
	// Updating: Eine lebende Replika meldet ein laufendes Update.
	Updating(clusterID string) bool
	Wake(clusterID string)
	// ReportNotices meldet die Hinweise einer Replika je Art.
	ReportNotices(clusterID, replica string, rep map[string][]pushproto.Notice)
}

// Handler bedient die Push-Endpunkte. MaxClusters und MaxDevices müssen
// gesetzt sein; NewPerIP begrenzt neue Cluster je Adresse und Tag.
type Handler struct {
	Store       *store.Store
	Notifier    Notifier
	Trusted     []netip.Prefix
	Now         func() time.Time
	Log         *slog.Logger
	NewPerIP    *ratelimit.Daily
	MaxClusters int
	MaxDevices  int
	// Platforms meldet, für welche Plattform ein Zustelldienst eingerichtet
	// ist ("ios" = APNs, "android" = FCM). nil heißt: nur "ios".
	Platforms func(platform string) bool
	// MaxReplayEntries begrenzt die Tabelle gesehener Unterschriften (0 = Standard).
	MaxReplayEntries int
	// MaxReplayPerCluster ist die Quote eines Clusters darin (0 = Standard).
	MaxReplayPerCluster int

	once    sync.Once
	muxOnce sync.Once
	mux     *http.ServeMux
	replay  *replayGuard
	// readReplay: wie replay, für die Abfragen des Stands. Eigene Tabelle,
	// damit viele Abfragen nie die Quote für Meldungen und Anmeldungen füllen.
	readReplay *replayGuard
	subsRate   *hourly // An- und Abmeldungen, Schlafzeit je Cluster
	reads      *hourly // Abfragen des Stands je Cluster
	reports    *hourly
	settings   *hourly // Ablage der Einstellungen je Cluster
	drops      dropCounter
	rejects    rejectLog

	fullMu  sync.Mutex
	fullLog time.Time // letzte Error-Zeile „cluster limit reached“
}

type apiError struct {
	status int
	code   string
	retry  time.Duration // > 0: Retry-After
}

var (
	errField       = apiError{status: http.StatusBadRequest, code: "invalid_field"}
	errEnvironment = apiError{status: http.StatusBadRequest, code: "unsupported_environment"}
	errSignature   = apiError{status: http.StatusUnauthorized, code: "bad_signature"}
	errUnknown     = apiError{status: http.StatusNotFound, code: "unknown_cluster"}
	errNotFound    = apiError{status: http.StatusNotFound, code: "not_found"}
	errConflict    = apiError{status: http.StatusConflict, code: "conflict"}
	errDevices     = apiError{status: http.StatusConflict, code: "too_many_devices"}
	errTooLarge    = apiError{status: http.StatusRequestEntityTooLarge, code: "too_large"}
	errRate        = apiError{status: http.StatusTooManyRequests, code: "rate_limited"}
	errInternal    = apiError{status: http.StatusInternalServerError, code: "internal"}
	errUnavailable = apiError{status: http.StatusServiceUnavailable, code: "push_unavailable"}
	errReplayed    = apiError{status: http.StatusConflict, code: "replayed"}
	errBusy        = apiError{status: http.StatusServiceUnavailable, code: "busy", retry: time.Minute}
)

func (h *Handler) init() {
	h.once.Do(func() {
		h.reports = newHourly(reportsPerHour, reportWindow, h.MaxClusters)
		h.subsRate = newHourly(subscriptionsPerHour, reportWindow, h.MaxClusters)
		h.reads = newHourly(stateReadsPerHour, reportWindow, h.MaxClusters)
		h.settings = newHourly(settingsPutsPerHour, reportWindow, h.MaxClusters)
		h.replay = newReplayGuard(h.MaxReplayEntries, h.MaxReplayPerCluster)
		// Quote je Cluster = Lese-Kontingent: Die Stundengrenze greift zuerst.
		h.readReplay = newReplayGuard(readReplayEntries, stateReadsPerHour)
	})
}

// Routes sind die Muster, die Register einhängt (für den Abgleich mit der
// OpenAPI-Beschreibung).
var Routes = []string{routePut, routeDelete, routeStatus, routeSleep, routeWake, routeState, routeSettingsPut, routeSettingsGet}

// Register hängt die Routen in mux ein.
func (h *Handler) Register(mux *http.ServeMux) {
	h.init()
	mux.HandleFunc(routePut, h.subscribe)
	mux.HandleFunc(routeDelete, h.unsubscribe)
	mux.HandleFunc(routeStatus, h.status)
	mux.HandleFunc(routeSleep, h.putSleep)
	mux.HandleFunc(routeWake, h.deleteSleep)
	mux.HandleFunc(routeState, h.state)
	mux.HandleFunc(routeSettingsPut, h.putSettings)
	mux.HandleFunc(routeSettingsGet, h.getSettings)
}

// ServeHTTP bedient die Routen über einen eigenen Mux (Tests, Einbettung
// ohne Register); alles andere ergibt 404 not_found.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.muxOnce.Do(func() {
		h.mux = http.NewServeMux()
		h.Register(h.mux)
		h.mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			httpx.Problem(w, http.StatusNotFound, "not_found", 0)
		})
	})
	h.mux.ServeHTTP(w, r)
}

// Unavailable hängt die Routen so ein, dass sie 503 push_unavailable liefern
// (Relay ohne APNs-Einstellungen).
func Unavailable(mux *http.ServeMux) {
	f := func(w http.ResponseWriter, _ *http.Request) {
		httpx.Problem(w, errUnavailable.status, errUnavailable.code, 0)
	}
	for _, p := range Routes {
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

// readBody liest höchstens limit Bytes.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, *apiError) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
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
	c, device, body, aerr := h.deviceRequest(w, r)
	if aerr != nil {
		return "", "", nil, aerr
	}
	return c.ID, device, body, nil
}

// deviceRequest ist subscriptionRequest mit dem gespeicherten Cluster.
func (h *Handler) deviceRequest(w http.ResponseWriter, r *http.Request) (c store.Cluster, device string, body []byte, aerr *apiError) {
	c, device, body, aerr = h.loadDeviceRequest(w, r)
	if aerr != nil {
		return store.Cluster{}, "", nil, aerr
	}
	if !h.verify(c.SubscribeKey, r, body) {
		return store.Cluster{}, "", nil, &errSignature
	}
	return c, device, body, nil
}

// stateRequest ist deviceRequest für den Stand: Hier gilt neben dem
// subscribe_key auch der daraus abgeleitete Leseschlüssel des Geräts im Pfad.
func (h *Handler) stateRequest(w http.ResponseWriter, r *http.Request) (store.Cluster, *apiError) {
	c, device, body, aerr := h.loadDeviceRequest(w, r)
	if aerr != nil {
		return store.Cluster{}, aerr
	}
	if h.verify(c.SubscribeKey, r, body) {
		return c, nil
	}
	// Aus einem zu kurzen subscribe_key wird nichts abgeleitet: verify sähe
	// dem 32 Byte langen Ergebnis die schwache Herkunft nicht an.
	if len(c.SubscribeKey) >= keyLen && h.verify(pushproto.StateReadKey(c.SubscribeKey, device), r, body) {
		return c, nil
	}
	return store.Cluster{}, &errSignature
}

// loadDeviceRequest liest Pfad, Body und den gespeicherten Cluster. Die
// Unterschrift ist danach noch ungeprüft.
func (h *Handler) loadDeviceRequest(w http.ResponseWriter, r *http.Request) (c store.Cluster, device string, body []byte, aerr *apiError) {
	cluster, device := r.PathValue("cluster"), r.PathValue("device")
	if !isHex(cluster, 32) || !isHex(device, 32) {
		return store.Cluster{}, "", nil, &errField
	}
	body, aerr = readBody(w, r, maxBody)
	if aerr != nil {
		return store.Cluster{}, "", nil, aerr
	}
	c, err := h.Store.GetCluster(r.Context(), cluster)
	if errors.Is(err, store.ErrNotFound) {
		return store.Cluster{}, "", nil, &errUnknown
	}
	if err != nil {
		h.Log.Error("push: get cluster failed", "err", err)
		return store.Cluster{}, "", nil, &errInternal
	}
	return c, device, body, nil
}

func (h *Handler) subscribe(w http.ResponseWriter, r *http.Request) {
	cluster, device, body, aerr := h.subscriptionRequest(w, r)
	if aerr != nil {
		h.fail(w, *aerr, "subscribe", cluster)
		return
	}
	key, aerr := h.claim(r, cluster)
	if aerr != nil {
		h.fail(w, *aerr, "subscribe", cluster)
		return
	}
	done := false
	defer func() { h.replay.finish(cluster, key, done) }()
	if aerr := h.subscriptionRate(cluster); aerr != nil {
		h.fail(w, *aerr, "subscribe", cluster)
		return
	}
	var s pushproto.Subscription
	switch {
	case !jsonContent(r) || !decodeStrict(body, &s):
		aerr = &errField
	case !validToken(s.Platform, s.Token):
		aerr = &errField
	case !pushproto.ValidNoticeMin(s.NoticeMin):
		aerr = &errField
	case !h.platformReady(s.Platform):
		aerr = &errUnavailable
	case s.Environment != "production":
		aerr = &errEnvironment
	}
	if aerr != nil {
		h.fail(w, *aerr, "subscribe", cluster)
		return
	}
	err := h.Store.PutSubscription(r.Context(), store.Subscription{
		ClusterID: cluster, DeviceID: device, Platform: s.Platform, Token: s.Token,
		Red: s.Red, Yellow: s.Yellow, Green: s.Green, Details: s.Details, Unreachable: s.Unreachable, NoticeMin: s.NoticeMin,
	}, h.MaxDevices)
	switch {
	case errors.Is(err, store.ErrFull):
		h.fail(w, errDevices, "subscribe", cluster)
		return
	case errors.Is(err, store.ErrNotFound): // gerade aufgeräumt
		h.fail(w, errUnknown, "subscribe", cluster)
		return
	case err != nil:
		h.Log.Error("push: store subscription failed", "cluster", short(cluster), "err", err)
		h.fail(w, errInternal, "subscribe", cluster)
		return
	}
	// Ein schon roter Cluster soll das neue Gerät sofort erreichen.
	h.Notifier.Wake(cluster)
	done = true
	h.Log.Info("push: subscription stored", "cluster", short(cluster))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// validToken prüft das Token nach Plattform: APNs Hex (64–200), FCM
// Registrierungstoken ([A-Za-z0-9_:-], 100–1024). Unbekannte Plattform: false.
func validToken(platform, token string) bool {
	switch platform {
	case "ios":
		return len(token) >= minToken && len(token) <= maxToken && hexString(token)
	case "android":
		return fcm.ValidToken(token)
	}
	return false
}

func (h *Handler) platformReady(platform string) bool {
	if h.Platforms == nil {
		return platform == "ios"
	}
	return h.Platforms(platform)
}

func hexString(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

func (h *Handler) unsubscribe(w http.ResponseWriter, r *http.Request) {
	cluster, device, _, aerr := h.subscriptionRequest(w, r)
	if aerr != nil {
		h.fail(w, *aerr, "unsubscribe", cluster)
		return
	}
	key, aerr := h.claim(r, cluster)
	if aerr != nil {
		h.fail(w, *aerr, "unsubscribe", cluster)
		return
	}
	done := false
	defer func() { h.replay.finish(cluster, key, done) }()
	if aerr := h.subscriptionRate(cluster); aerr != nil {
		h.fail(w, *aerr, "unsubscribe", cluster)
		return
	}
	if err := h.Store.DeleteSubscription(r.Context(), cluster, device); err != nil {
		h.Log.Error("push: delete subscription failed", "cluster", short(cluster), "err", err)
		h.fail(w, errInternal, "unsubscribe", cluster)
		return
	}
	done = true
	h.Log.Info("push: subscription removed", "cluster", short(cluster))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// statusWire liest den Bericht mit den Hinweisen zunächst roh je Art: Eine
// unbekannte Art (neuerer Agent) wird verworfen, ohne den Bericht zu kippen.
type statusWire struct {
	pushproto.StatusReport
	Notices map[string]json.RawMessage `json:"notices,omitempty"`
}

// decodeStatus dekodiert den Bericht streng. Hinweise unbekannter Arten
// fallen weg (ungeprüft); bekannte Arten werden streng dekodiert und danach
// von validNotices geprüft. Bleibt keine bekannte Art übrig, ist Notices nil,
// außer bei bye: Dort bleibt jede Hinweisangabe ein Fehler.
func decodeStatus(body []byte) (pushproto.StatusReport, bool) {
	var w statusWire
	if !decodeStrict(body, &w) {
		return pushproto.StatusReport{}, false
	}
	rep := w.StatusReport
	if w.Notices != nil && rep.Status == pushproto.StatusBye {
		return rep, false
	}
	for kind, raw := range w.Notices {
		if _, known := pushproto.NoticeKinds[kind]; !known {
			continue
		}
		var list []pushproto.Notice
		if !decodeStrict(raw, &list) {
			return rep, false
		}
		if rep.Notices == nil {
			rep.Notices = map[string][]pushproto.Notice{}
		}
		rep.Notices[kind] = list
	}
	return rep, true
}

func validReport(rep *pushproto.StatusReport) bool {
	switch rep.Status {
	case "green", "yellow", "red":
	case pushproto.StatusBye:
		// Die Abmeldung trägt weder Details noch Schlüssel.
		if rep.Details != "" || rep.Keys != nil || rep.Notices != nil {
			return false
		}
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
	return validNotices(rep.Notices)
}

// validNotices prüft die Hinweise je Art (unbekannte Arten hat decodeStatus
// schon verworfen): Art bekannt, Tag 32 Hex (klein),
// Stufe bekannt, Kurztext gültiges Base64 ≤ MaxNoticeBlob, höchstens
// MaxNoticesPerKind je Art, kein Tag doppelt. Zurückgezogene Einträge dürfen
// Stufe und Kurztext weglassen; erneuerte tragen nur den Tag (Stufe und
// Kurztext leer) und dürfen nicht zugleich zurückgezogen sein.
func validNotices(m map[string][]pushproto.Notice) bool {
	for kind, list := range m {
		if _, ok := pushproto.NoticeKinds[kind]; !ok || len(list) > pushproto.MaxNoticesPerKind {
			return false
		}
		seen := make(map[string]bool, len(list))
		for _, n := range list {
			if !isHex(n.Tag, 32) || seen[n.Tag] {
				return false
			}
			seen[n.Tag] = true
			if n.Renewed && (n.Withdrawn || n.Level != "" || n.D != "" || !pushproto.ExplicitResolveKinds[kind]) {
				return false // erneuert: nur der Tag, nie zugleich zurückgezogen
			}
			tagOnly := n.Withdrawn || n.Renewed
			if n.Level != "" || !tagOnly {
				if pushproto.LevelRank(kind, n.Level) == 0 {
					return false
				}
			}
			if n.D == "" {
				if !tagOnly {
					return false
				}
				continue
			}
			if len(n.D) > pushproto.MaxNoticeBlob {
				return false
			}
			if _, err := base64.StdEncoding.DecodeString(n.D); err != nil {
				return false
			}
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
		h.fail(w, errField, "status", "")
		return
	}
	body, aerr := readBody(w, r, int64(StatusBodyLimit()))
	if aerr != nil {
		h.fail(w, *aerr, "status", cluster)
		return
	}
	rep, ok := decodeStatus(body)
	if !jsonContent(r) || !ok || !validReport(&rep) {
		h.fail(w, errField, "status", cluster)
		return
	}
	ctx := r.Context()
	c, err := h.Store.GetCluster(ctx, cluster)
	switch {
	case err == nil:
		// Bekannter Cluster: gespeicherte Schlüssel gelten, keys im Body nie.
		if !h.verify(c.ReportKey, r, body) {
			h.fail(w, errSignature, "status", cluster)
			return
		}
	case errors.Is(err, store.ErrNotFound):
		if aerr := h.firstContact(r, cluster, &rep, body); aerr != nil {
			h.fail(w, *aerr, "first-contact", cluster)
			return
		}
	default:
		h.Log.Error("push: get cluster failed", "err", err)
		h.fail(w, errInternal, "status", cluster)
		return
	}
	key, aerr := h.claim(r, cluster)
	if aerr != nil {
		h.fail(w, *aerr, "status", cluster)
		return
	}
	done := false
	defer func() { h.replay.finish(cluster, key, done) }()
	now := h.Now()
	if ok, wait := h.reports.allow(cluster, now); !ok {
		h.drops.add(h.Log, now)
		e := errRate
		e.retry = wait
		httpx.Problem(w, e.status, e.code, e.retry)
		return
	}
	if rep.Status == pushproto.StatusBye {
		// Abmeldung: keine Meldung (die letzte Meldung bleibt stehen). Der
		// Cluster gilt erst als abgemeldet, wenn keine Replika mehr lebt.
		if h.Notifier.SignOff(cluster, rep.Replica) {
			if err := h.Store.SetSignedOff(ctx, cluster, now); err != nil {
				h.Log.Error("push: store sign-off failed", "cluster", short(cluster), "err", err)
				h.fail(w, errInternal, "status", cluster)
				return
			}
		}
		done = true
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if err := h.Store.TouchCluster(ctx, cluster, now); err != nil {
		h.Log.Error("push: touch cluster failed", "cluster", short(cluster), "err", err)
		h.fail(w, errInternal, "status", cluster)
		return
	}
	done = true
	h.Notifier.Report(cluster, rep.Replica, rep.Status, rep.Details, rep.Updating)
	if rep.Notices != nil {
		h.Notifier.ReportNotices(cluster, rep.Replica, rep.Notices)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// putSleep speichert die Schlafzeit des Clusters. Sie gilt für alle Geräte;
// jedes Gerät mit dem subscribe_key darf sie ändern.
func (h *Handler) putSleep(w http.ResponseWriter, r *http.Request) {
	h.changeSleep(w, r, "sleep", func(body []byte) (string, bool) {
		var s pushproto.SleepSchedule
		if !jsonContent(r) || !decodeStrict(body, &s) || s.Validate() != nil {
			return "", false
		}
		b, err := json.Marshal(s)
		return string(b), err == nil
	}, "push: sleep schedule stored")
}

// deleteSleep entfernt die Schlafzeit; fehlt sie, ist das kein Fehler.
func (h *Handler) deleteSleep(w http.ResponseWriter, r *http.Request) {
	h.changeSleep(w, r, "wake", func([]byte) (string, bool) { return "", true }, "push: sleep schedule removed")
}

func (h *Handler) changeSleep(w http.ResponseWriter, r *http.Request, stage string, parse func(body []byte) (string, bool), logLine string) {
	cluster, _, body, aerr := h.subscriptionRequest(w, r)
	if aerr != nil {
		h.fail(w, *aerr, stage, cluster)
		return
	}
	key, aerr := h.claim(r, cluster)
	if aerr != nil {
		h.fail(w, *aerr, stage, cluster)
		return
	}
	done := false
	defer func() { h.replay.finish(cluster, key, done) }()
	if aerr := h.subscriptionRate(cluster); aerr != nil {
		h.fail(w, *aerr, stage, cluster)
		return
	}
	sleep, ok := parse(body)
	if !ok {
		h.fail(w, errField, stage, cluster)
		return
	}
	switch err := h.Store.SetSleep(r.Context(), cluster, sleep); {
	case errors.Is(err, store.ErrNotFound): // gerade aufgeräumt
		h.fail(w, errUnknown, stage, cluster)
		return
	case err != nil:
		h.Log.Error("push: store sleep schedule failed", "cluster", short(cluster), "err", err)
		h.fail(w, errInternal, stage, cluster)
		return
	}
	h.Notifier.Wake(cluster)
	done = true
	h.Log.Info(logLine, "cluster", short(cluster))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// state liefert Schlafzeit, letzte Meldung, Ampelfarbe, laufendes Update und
// Abmeldung des Clusters, sonst nichts. Jede Unterschrift gilt einmal: Eine
// wiederholte Anfrage bekommt 409 replayed und verbraucht nichts vom
// Lese-Kontingent. Kein Log bei Erfolg.
func (h *Handler) state(w http.ResponseWriter, r *http.Request) {
	c, aerr := h.stateRequest(w, r)
	if aerr != nil {
		h.fail(w, *aerr, "state", "")
		return
	}
	key, aerr := h.claimIn(h.readReplay, r, c.ID)
	if aerr != nil {
		h.fail(w, *aerr, "state", c.ID)
		return
	}
	done := false
	defer func() { h.readReplay.finish(c.ID, key, done) }()
	if ok, wait := h.reads.allow(c.ID, h.Now()); !ok {
		e := errRate
		e.retry = wait
		h.fail(w, e, "state", c.ID)
		return
	}
	out := pushproto.ClusterState{LastReport: c.LastReport.UTC().Format(time.RFC3339),
		Status: h.Notifier.Status(c.ID), Updating: h.Notifier.Updating(c.ID)}
	if !c.SignedOff.IsZero() {
		out.SignedOff = c.SignedOff.UTC().Format(time.RFC3339)
	}
	var s pushproto.SleepSchedule
	if c.Sleep != "" && json.Unmarshal([]byte(c.Sleep), &s) == nil && s.Validate() == nil {
		out.Sleep = &s
	}
	done = true
	writeJSON(w, http.StatusOK, out)
}

// settingsRequest prüft Pfad, liest den Body (höchstens limit Bytes), findet
// den Cluster (unbekannt: 404 not_found) und prüft die Unterschrift mit dem
// report_key. Beim GET ist der Body leer und geht so leer in die Unterschrift
// ein, wie bei status Methode, Pfad, Zeit und Body.
func (h *Handler) settingsRequest(w http.ResponseWriter, r *http.Request, limit int64) (c store.Cluster, body []byte, aerr *apiError) {
	cluster := r.PathValue("cluster")
	if !isHex(cluster, 32) {
		return store.Cluster{}, nil, &errField
	}
	body, aerr = readBody(w, r, limit)
	if aerr != nil {
		return store.Cluster{}, nil, aerr
	}
	c, err := h.Store.GetCluster(r.Context(), cluster)
	if errors.Is(err, store.ErrNotFound) {
		return store.Cluster{}, nil, &errNotFound
	}
	if err != nil {
		h.Log.Error("push: get cluster failed", "err", err)
		return store.Cluster{}, nil, &errInternal
	}
	if !h.verify(c.ReportKey, r, body) {
		return store.Cluster{}, nil, &errSignature
	}
	return c, body, nil
}

// settingsPut ist der Body von PUT .../settings.
type settingsPut struct {
	Version int64  `json:"version"`
	Blob    string `json:"blob"`
}

// validSettingsBlob: Base64 (mit Auffüllung), nicht leer, höchstens 512 Zeichen.
// Den Inhalt (AES-GCM des Agents) sieht der Relay nie.
func validSettingsBlob(b string) bool {
	if b == "" || len(b) > maxSettingsBlob {
		return false
	}
	dec, err := base64.StdEncoding.DecodeString(b)
	// Nur kanonisches Base64: DecodeString überspringt Zeilenumbrüche.
	return err == nil && base64.StdEncoding.EncodeToString(dec) == b
}

// maxSettingsVersion begrenzt die Version auf 2^53, damit ein einzelner PUT
// mit MaxInt64 spätere Änderungen nicht für immer sperrt und JSON-Leser
// (JavaScript, Swift Double) die Zahl exakt sehen.
const maxSettingsVersion = 1 << 53

// putSettings legt die Einstellungen eines Clusters ab (nur mit höherer
// Version als gespeichert). Nur der Agent (report_key) darf schreiben.
func (h *Handler) putSettings(w http.ResponseWriter, r *http.Request) {
	c, body, aerr := h.settingsRequest(w, r, maxSettingsBody)
	if aerr != nil {
		h.fail(w, *aerr, "settings-put", r.PathValue("cluster"))
		return
	}
	key, aerr := h.claim(r, c.ID)
	if aerr != nil {
		h.fail(w, *aerr, "settings-put", c.ID)
		return
	}
	done := false
	defer func() { h.replay.finish(c.ID, key, done) }()
	if ok, wait := h.settings.allow(c.ID, h.Now()); !ok {
		e := errRate
		e.retry = wait
		h.fail(w, e, "settings-put", c.ID)
		return
	}
	var in settingsPut
	if !jsonContent(r) || !decodeStrict(body, &in) || in.Version < 1 || in.Version > maxSettingsVersion || !validSettingsBlob(in.Blob) {
		h.fail(w, errField, "settings-put", c.ID)
		return
	}
	stored, err := h.Store.SaveSettings(r.Context(), c.ID, in.Version, in.Blob)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrStale):
		h.rejects.add(h.Log, errConflict.code)
		w.Header().Set("Content-Type", "application/problem+json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(errConflict.status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type": "about:blank", "title": http.StatusText(errConflict.status),
			"status": errConflict.status, "error": errConflict.code, "version": stored,
		})
		return
	default:
		h.Log.Error("push: save settings failed", "cluster", short(c.ID), "err", err)
		h.fail(w, errInternal, "settings-put", c.ID)
		return
	}
	done = true
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// getSettings liefert Version und Blob der Einstellungen (ETag = Version).
func (h *Handler) getSettings(w http.ResponseWriter, r *http.Request) {
	c, _, aerr := h.settingsRequest(w, r, maxBody)
	if aerr != nil {
		h.fail(w, *aerr, "settings-get", r.PathValue("cluster"))
		return
	}
	key, aerr := h.claimIn(h.readReplay, r, c.ID)
	if aerr != nil {
		h.fail(w, *aerr, "settings-get", c.ID)
		return
	}
	done := false
	defer func() { h.readReplay.finish(c.ID, key, done) }()
	if ok, wait := h.reads.allow(c.ID, h.Now()); !ok {
		e := errRate
		e.retry = wait
		h.fail(w, e, "settings-get", c.ID)
		return
	}
	version, blob, err := h.Store.LoadSettings(r.Context(), c.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		done = true
		h.fail(w, errNotFound, "settings-get", c.ID)
		return
	case err != nil:
		h.Log.Error("push: load settings failed", "cluster", short(c.ID), "err", err)
		h.fail(w, errInternal, "settings-get", c.ID)
		return
	}
	done = true
	etag := `"` + strconv.FormatInt(version, 10) + `"`
	w.Header().Set("ETag", etag)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, settingsPut{Version: version, Blob: blob})
}

// etagMatches: steht etag (auch als schwaches W/"…") in der If-None-Match-Liste?
func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(t), "W/") == etag {
			return true
		}
	}
	return false
}

// firstContact legt einen unbekannten Cluster an, wenn die mitgeschickten
// Schlüssel die cluster_id ergeben und die Unterschrift damit stimmt.
func (h *Handler) firstContact(r *http.Request, cluster string, rep *pushproto.StatusReport, body []byte) *apiError {
	if rep.Keys == nil {
		return &errUnknown
	}
	ip := clientip.Key(clientip.From(r, h.Trusted))
	if h.NewPerIP.Exhausted(ip) {
		return h.dailyRate()
	}
	report, subscribe, ok := firstContactKeys(rep.Keys, cluster)
	if !ok || !h.verify(report[:], r, body) {
		return &errSignature
	}
	if !h.NewPerIP.Allow(ip) {
		return h.dailyRate()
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
// höchstens einmal je Minute eine Sammelzeile je Code. Eine Adresse wird
// wegen abgewiesener Anfragen nie gesperrt: Hinter demselben NAT könnten
// sonst Fremde gültig unterschriebene Anfragen aussperren.
func (h *Handler) fail(w http.ResponseWriter, e apiError, stage, cluster string) {
	h.Log.Debug("push rejected", "stage", stage, "code", e.code, "cluster", short(cluster))
	h.rejects.add(h.Log, e.code)
	httpx.Problem(w, e.status, e.code, e.retry)
}

// subscriptionRate zählt eine An- oder Abmeldung. Aufgerufen erst nach
// claim: Fremde (ohne Schlüssel) und Wiederholungen verbrauchen nichts.
func (h *Handler) subscriptionRate(cluster string) *apiError {
	if ok, wait := h.subsRate.allow(cluster, h.Now()); !ok {
		e := errRate
		e.retry = wait
		return &e
	}
	return nil
}

// dailyRate ist errRate mit Retry-After bis zum Tageswechsel der Tageszähler.
func (h *Handler) dailyRate() *apiError {
	e := errRate
	e.retry = httpx.UntilUTCMidnight(h.Now())
	return &e
}

// claim reserviert die Unterschrift der (schon geprüften) Anfrage. Hat sie
// schon gewirkt: 409 replayed. Läuft sie noch, oder ist die Quote des
// Clusters (bzw. die Tabelle) voll: 503 busy mit Retry-After.
func (h *Handler) claim(r *http.Request, cluster string) (string, *apiError) {
	return h.claimIn(h.replay, r, cluster)
}

func (h *Handler) claimIn(g *replayGuard, r *http.Request, cluster string) (string, *apiError) {
	key := cluster + ":" + strings.ToLower(r.Header.Get(pushproto.HeaderSignature))
	switch g.claim(cluster, key, h.Now()) {
	case claimSeen:
		return "", &errReplayed
	case claimPending:
		e := errBusy
		e.retry = time.Second
		return "", &e
	case claimFull: // geloggt wie jede Ablehnung: gesammelt je Minute (fail)
		return "", &errBusy
	}
	return key, nil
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

// allow zählt eine Meldung. Bei Ablehnung ist wait die Zeit, bis wieder
// Platz ist (eine Minute, wenn die Tabelle voll ist).
func (l *hourly) allow(key string, now time.Time) (ok bool, wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	ts, known := l.seen[key]
	if !known && len(l.seen) >= l.maxKeys {
		l.prune(cutoff)
		if len(l.seen) >= l.maxKeys {
			return false, time.Minute
		}
	}
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	ts = ts[i:]
	if len(ts) >= l.limit {
		l.seen[key] = ts
		return false, ts[0].Add(l.window).Sub(now)
	}
	l.seen[key] = append(ts, now)
	return true, 0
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

// StatusBodyLimit bemisst den Statusbericht nach den Hinweis-Arten: Grundbudget
// plus je bekannter Art MaxNoticesPerKind Hinweise mit höchstens MaxNoticeBlob
// Kurztext, plus ein allgemeiner Zuschlag in Größe einer Art für Arten, die
// dieses Relay noch nicht kennt (sie werden verworfen). Was darüber liegt,
// gibt 413; der Agent schickt den Bericht dann ohne Hinweise erneut. Die
// Caddy-Dateien in deploy/relay müssen mindestens so viel durchlassen (Test
// TestCaddyfilesAllowLargestStatusReport).
func StatusBodyLimit() int {
	perKind := pushproto.MaxNoticesPerKind * (pushproto.MaxNoticeBlob + noticeJSONOverhead)
	return statusBaseBody + (len(pushproto.NoticeKinds)+1)*perKind
}
