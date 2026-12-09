// Package feedback nimmt Rückmeldungen aus der App an (POST /v1/feedback).
//
// Ablauf: Anfrage auf 8 MB begrenzen, alle Teile einlesen, dann in fester
// Reihenfolge prüfen (Text, E-Mail, Bilder, Rate), Bilder neu als JPEG
// kodieren, Dateien schreiben und erst dann in einer Transaktion speichern.
// Schlägt danach etwas fehl, werden die geschriebenen Dateien entfernt.
// Logs enthalten nie Text, E-Mail, Installations-ID oder IP.
package feedback

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kubemobadmin/kube-pulse/internal/relay/clientip"
	"github.com/kubemobadmin/kube-pulse/internal/relay/httpx"
	"github.com/kubemobadmin/kube-pulse/internal/relay/imaging"
	"github.com/kubemobadmin/kube-pulse/internal/relay/ratelimit"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const (
	maxRequest   = 8 << 20
	maxField     = 16 << 10
	maxTextRunes = 4000
	maxEmail     = 254
	maxVersion   = 64
	maxImages    = 3
	// Gleichzeitig eingelesene Anfragen (je bis 8 MB im Speicher), gesamt
	// und je Adresse – ein einzelner Absender kann nicht alle Plätze belegen.
	parallelReads      = 16
	parallelReadsPerIP = 2
	// Gleichzeitig dekodierte Anfragen (Bilder dekodieren kostet Speicher).
	parallelDecodes = 2
	// Frist zum Einlesen des Körpers: ein langsamer Sender belegt keinen
	// Platz bis zum Server-Timeout.
	readDeadline = 60 * time.Second
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler bedient POST /v1/feedback.
type Handler struct {
	Store      *store.Store
	ImageDir   string
	PerInstall *ratelimit.Daily
	PerIP      *ratelimit.Daily
	Trusted    []netip.Prefix
	Now        func() time.Time
	Log        *slog.Logger

	once     sync.Once
	reads    chan struct{}
	decodes  chan struct{}
	inflight *inFlight
}

// setup legt die Plätze an (einmalig, auch für Tests aufrufbar).
func (h *Handler) setup() {
	h.once.Do(func() {
		h.reads = make(chan struct{}, parallelReads)
		h.decodes = make(chan struct{}, parallelDecodes)
		h.inflight = newInFlight(parallelReadsPerIP)
	})
}

// inFlight zählt laufende Anfragen je Adresse.
type inFlight struct {
	mu    sync.Mutex
	limit int
	n     map[string]int
}

func newInFlight(limit int) *inFlight { return &inFlight{limit: limit, n: map[string]int{}} }

func (f *inFlight) acquire(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n[key] >= f.limit {
		return false
	}
	f.n[key]++
	return true
}

func (f *inFlight) release(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n[key] <= 1 {
		delete(f.n, key)
		return
	}
	f.n[key]--
}

type apiError struct {
	status int
	code   string
	retry  time.Duration // > 0: Retry-After
}

var (
	errTooLarge      = apiError{status: http.StatusRequestEntityTooLarge, code: "too_large"}
	errText          = apiError{status: http.StatusBadRequest, code: "invalid_text"}
	errEmail         = apiError{status: http.StatusBadRequest, code: "invalid_email"}
	errField         = apiError{status: http.StatusBadRequest, code: "invalid_field"}
	errTooManyImages = apiError{status: http.StatusBadRequest, code: "too_many_images"}
	errImage         = apiError{status: http.StatusBadRequest, code: "invalid_image"}
	errRate          = apiError{status: http.StatusTooManyRequests, code: "rate_limited"}
	errBusy          = apiError{status: http.StatusServiceUnavailable, code: "busy", retry: 5 * time.Second}
	errTimeout       = apiError{status: http.StatusRequestTimeout, code: "timeout"}
	errInternal      = apiError{status: http.StatusInternalServerError, code: "internal"}
)

// submission sammelt die eingelesenen Teile vor der Prüfung.
type submission struct {
	fields        map[string]string
	images        [][]byte
	imageCount    int
	imageOversize bool
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpx.Problem(w, http.StatusMethodNotAllowed, "method_not_allowed", 0)
		return
	}
	h.setup()
	ip := clientip.Key(clientip.From(r, h.Trusted))
	if h.PerIP.Exhausted(ip) {
		h.fail(w, h.dailyRate(), "ip")
		return
	}
	if !h.inflight.acquire(ip) {
		h.fail(w, errBusy, "busy-ip")
		return
	}
	defer h.inflight.release(ip)
	if !tryAcquire(h.reads) {
		h.fail(w, errBusy, "busy")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(readDeadline))
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	sub, aerr := readParts(r)
	<-h.reads
	if aerr != nil {
		h.fail(w, *aerr, "read")
		return
	}
	if !tryAcquire(h.decodes) {
		h.fail(w, errBusy, "busy")
		return
	}
	f, images, aerr := h.validate(ip, sub)
	<-h.decodes
	if aerr != nil {
		h.fail(w, *aerr, "validate")
		return
	}

	names, err := h.writeImages(images)
	if err != nil {
		h.Log.Error("feedback: write images failed", "err", err)
		h.fail(w, errInternal, "write")
		return
	}
	f.Images = names
	id, err := h.Store.InsertFeedback(r.Context(), f)
	if err != nil {
		h.removeImages(names)
		h.Log.Error("feedback: store failed", "err", err)
		h.fail(w, errInternal, "store")
		return
	}
	h.Log.Info("feedback stored", "id", id, "images", len(names))
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func tryAcquire(c chan struct{}) bool {
	select {
	case c <- struct{}{}:
		return true
	default:
		return false
	}
}

// readParts liest alle Teile mit Größengrenzen in den Speicher.
func readParts(r *http.Request) (*submission, *apiError) {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		return nil, &errField
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, &errField
	}
	sub := &submission{fields: map[string]string{}}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return sub, nil
		}
		if err != nil {
			return nil, classify(err)
		}
		name := p.FormName()
		switch name {
		case "image":
			sub.imageCount++
			data, err := io.ReadAll(io.LimitReader(p, imaging.MaxBytes+1))
			if err != nil {
				return nil, classify(err)
			}
			if len(data) > imaging.MaxBytes {
				sub.imageOversize = true
				if _, err := io.Copy(io.Discard, p); err != nil {
					return nil, classify(err)
				}
				continue
			}
			if sub.imageCount <= maxImages {
				sub.images = append(sub.images, data)
			}
		case "text", "email", "app_version", "os_version", "install_id":
			if _, dup := sub.fields[name]; dup {
				return nil, &errField
			}
			data, err := io.ReadAll(io.LimitReader(p, maxField+1))
			if err != nil {
				return nil, classify(err)
			}
			if len(data) > maxField {
				if name == "text" {
					return nil, &errText
				}
				return nil, &errField
			}
			sub.fields[name] = string(data)
		default:
			return nil, &errField
		}
	}
}

func classify(err error) *apiError {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return &errTooLarge
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return &errTimeout
	}
	return &errField
}

// validate prüft in der Reihenfolge der Spec und liefert den Datensatz
// samt neu kodierten Bildern.
func (h *Handler) validate(ip string, sub *submission) (store.Feedback, [][]byte, *apiError) {
	fl := sub.fields
	if !uuidRE.MatchString(fl["install_id"]) || !versionOK(fl["app_version"]) || !versionOK(fl["os_version"]) {
		return store.Feedback{}, nil, &errField
	}
	text := strings.TrimSpace(fl["text"])
	if !utf8.ValidString(fl["text"]) || text == "" || utf8.RuneCountInString(text) > maxTextRunes {
		return store.Feedback{}, nil, &errText
	}
	email := strings.TrimSpace(fl["email"])
	if email != "" && !emailOK(email) {
		return store.Feedback{}, nil, &errEmail
	}
	if sub.imageCount > maxImages {
		return store.Feedback{}, nil, &errTooManyImages
	}
	if sub.imageOversize {
		return store.Feedback{}, nil, &errImage
	}
	var jpegs [][]byte
	for _, img := range sub.images {
		j, err := imaging.Reencode(img)
		if err != nil {
			return store.Feedback{}, nil, &errImage
		}
		jpegs = append(jpegs, j)
	}
	// Eine schon ausgeschöpfte Installation verbraucht kein IP-Kontingent
	// (wichtig hinter Carrier-NAT). Danach erst die IP-Grenze zählen, dann die
	// je Installation: so kann eine Adresse nicht beliebig viele erfundene
	// Installations-IDs anlegen.
	install := strings.ToLower(fl["install_id"])
	if h.PerInstall.Exhausted(install) || !h.PerIP.Allow(ip) || !h.PerInstall.Allow(install) {
		e := h.dailyRate()
		return store.Feedback{}, nil, &e
	}
	return store.Feedback{
		CreatedAt:  h.Now().UTC(),
		Text:       text,
		Email:      email,
		AppVersion: fl["app_version"],
		OSVersion:  fl["os_version"],
	}, jpegs, nil
}

func versionOK(s string) bool {
	if s == "" || len(s) > maxVersion || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if !unicode.IsPrint(c) {
			return false
		}
	}
	return true
}

// emailOK ist eine bewusst einfache Formprüfung: ein @, Teile nicht leer,
// Domain mit Punkt, keine Leer- oder Steuerzeichen.
func emailOK(s string) bool {
	if len(s) > maxEmail || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return false
		}
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" || strings.Contains(domain, "@") {
		return false
	}
	return strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

func (h *Handler) writeImages(images [][]byte) ([]string, error) {
	var names []string
	for _, img := range images {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			h.removeImages(names)
			return nil, err
		}
		name := hex.EncodeToString(rnd[:]) + ".jpg"
		if err := writeFile(filepath.Join(h.ImageDir, name), img); err != nil {
			h.removeImages(names)
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}

func writeFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func (h *Handler) removeImages(names []string) {
	for _, n := range names {
		if err := os.Remove(filepath.Join(h.ImageDir, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
			h.Log.Error("feedback: remove image failed", "err", err)
		}
	}
}

func (h *Handler) fail(w http.ResponseWriter, e apiError, stage string) {
	h.Log.Info("feedback rejected", "stage", stage, "code", e.code)
	httpx.Problem(w, e.status, e.code, e.retry)
}

// dailyRate ist errRate mit Retry-After bis zum Tageswechsel der Tageszähler.
func (h *Handler) dailyRate() apiError {
	e := errRate
	e.retry = httpx.UntilUTCMidnight(h.Now())
	return e
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
