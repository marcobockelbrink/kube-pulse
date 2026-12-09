// Package httpx bündelt, was alle Antworten des Relays gemeinsam haben:
// Fehler als RFC 9457 Problem Details, Retry-After und Sicherheits-Header.
package httpx

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// problem ist ein RFC-9457-Dokument. type "about:blank" heißt: Bedeutung
// wie der HTTP-Status, title ist dessen Text. error ist eine Erweiterung mit
// dem maschinenlesbaren Code, den Agent und App auswerten.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Error  string `json:"error"`
}

// Problem antwortet mit einem Problem-Dokument. retryAfter > 0 setzt
// Retry-After in ganzen Sekunden (aufgerundet, mindestens 1).
func Problem(w http.ResponseWriter, status int, code string, retryAfter time.Duration) {
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((retryAfter+time.Second-1)/time.Second), 10))
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Error: code})
}

// UntilUTCMidnight ist die Zeit bis zum nächsten Tageswechsel (UTC), an dem
// die Tageszähler zurückgesetzt werden.
func UntilUTCMidnight(now time.Time) time.Duration {
	u := now.UTC()
	next := time.Date(u.Year(), u.Month(), u.Day()+1, 0, 0, 0, 0, time.UTC)
	return next.Sub(u)
}

// Secure setzt die Sicherheits-Header auf jede Antwort. Der Relay liefert nur
// JSON an Apps und Agents: nichts davon soll ein Browser deuten, einbetten,
// zwischenspeichern oder ohne TLS abrufen.
func Secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
