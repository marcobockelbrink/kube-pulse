// Package selfcheck prüft, ob der Relay unter seiner öffentlichen Adresse
// erreichbar ist.
//
// Erreichen die Agenten den Relay nicht, sehen für ihn alle Cluster still aus.
// Damit daraus keine falschen Mitteilungen „nicht erreichbar“ werden, ruft der
// Relay regelmäßig sein eigenes /healthz über die öffentliche Adresse auf, also
// über DNS, TLS und den Reverse-Proxy, wie ein Agent. Gelingt das nicht, ist er
// blind: Der Notifier hält die Mitteilungen über stille Cluster zurück, bis die
// Adresse wieder antwortet und die Agenten Zeit hatten, sich zu melden.
//
// Die Prüfung beweist, dass die Antwort von diesem Prozess kommt (Zufallswert
// hin, HMAC zurück): Zeigt die Adresse nach einem Umzug auf einen anderen
// Relay, gilt sie als nicht erreicht.
package selfcheck

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// HeaderProbe trägt den Zufallswert der Prüfung (32 Hex-Zeichen).
	HeaderProbe = "KP-Probe"
	// HeaderReply trägt die Antwort darauf: HMAC-SHA256 mit einem Schlüssel,
	// den nur dieser Prozess kennt.
	HeaderReply = "KP-Probe-Reply"

	// DefaultInterval ist der Abstand zwischen zwei Prüfungen.
	DefaultInterval = 30 * time.Second
	// DefaultGrace: So lange nach dem Ende eines Ausfalls gilt der Relay noch
	// als blind. Ein Agent versucht es nach einem Fehler spätestens alle
	// 5 Minuten erneut; das Doppelte lässt jedem Zeit für eine Meldung.
	DefaultGrace = 10 * time.Minute

	// downAfter: Ab so vielen Fehlschlägen in Folge gilt die Adresse als nicht
	// erreichbar. Ein einzelner Aussetzer hält nichts zurück.
	downAfter = 2
	// logEvery: Abstand der Error-Zeilen, solange die Prüfung scheitert.
	logEvery = 10 * time.Minute

	probeTimeout = 10 * time.Second
	nonceBytes   = 16
)

// Config: Nullwerte bekommen die Vorgaben.
type Config struct {
	// URL ist die öffentliche Adresse des Relays, etwa https://relay.example.org
	// (ohne Pfad).
	URL             string
	Client          *http.Client
	Now             func() time.Time
	Log             *slog.Logger
	Interval, Grace time.Duration
}

// Monitor prüft die öffentliche Adresse und beantwortet die eigenen Prüfungen.
type Monitor struct {
	cfg    Config
	target string
	secret []byte

	mu         sync.Mutex
	ok         bool      // mindestens eine Prüfung seit dem Start gelang
	fails      int       // Fehlschläge in Folge
	quietUntil time.Time // Schonfrist nach dem Ende eines Ausfalls
	lastLog    time.Time
}

// New prüft die Adresse und legt den Monitor an. Fehler nennen den Wert nicht.
func New(cfg Config) (*Monitor, error) {
	u, err := url.Parse(cfg.URL)
	switch {
	case err != nil, u.Host == "", u.Hostname() == "":
		return nil, errors.New("selfcheck: public URL must be like https://relay.example.org")
	case u.Scheme != "https" && u.Scheme != "http":
		return nil, errors.New("selfcheck: public URL must start with https:// or http://")
	case u.User != nil, u.RawQuery != "", u.Fragment != "", u.Path != "" && u.Path != "/":
		return nil, errors.New("selfcheck: public URL must not carry a path, query or user")
	}
	if cfg.Client == nil {
		// Jede Prüfung mit neuer Verbindung, wie die Meldung eines Agenten:
		// Auf einer offen gehaltenen fielen ein abgelaufenes Zertifikat oder
		// ein geänderter DNS-Eintrag nicht auf.
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DisableKeepAlives = true
		cfg.Client = &http.Client{
			Transport: tr,
			Timeout:   probeTimeout,
			// Eine Weiterleitung ist nicht dieser Relay.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Grace <= 0 {
		cfg.Grace = DefaultGrace
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, errors.New("selfcheck: no random source")
	}
	return &Monitor{cfg: cfg, target: u.Scheme + "://" + u.Host + "/healthz", secret: secret}, nil
}

func (m *Monitor) reply(nonce string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func validNonce(s string) bool {
	if len(s) != 2*nonceBytes {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Answer setzt in die Antwort auf /healthz den Beleg, dass dieser Prozess
// geantwortet hat. Ohne gültigen Zufallswert in der Anfrage passiert nichts.
func (m *Monitor) Answer(h http.Header, r *http.Request) {
	if nonce := r.Header.Get(HeaderProbe); validNonce(nonce) {
		h.Set(HeaderReply, m.reply(strings.ToLower(nonce)))
	}
}

// reach ruft /healthz über die öffentliche Adresse auf.
func (m *Monitor) reach(ctx context.Context) error {
	raw := make([]byte, nonceBytes)
	if _, err := rand.Read(raw); err != nil {
		return errors.New("no random source")
	}
	nonce := hex.EncodeToString(raw)
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.target, nil)
	if err != nil {
		return errors.New("bad request")
	}
	req.Header.Set(HeaderProbe, nonce)
	resp, err := m.cfg.Client.Do(req)
	if err != nil {
		return errors.New("no answer") // der Fehlertext nennt die Adresse
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK {
		return errors.New("unexpected status " + strconv.Itoa(resp.StatusCode))
	}
	if !hmac.Equal([]byte(resp.Header.Get(HeaderReply)), []byte(m.reply(nonce))) {
		return errors.New("answer is not from this relay")
	}
	return nil
}

// Probe prüft einmal und merkt sich das Ergebnis.
func (m *Monitor) Probe(ctx context.Context) {
	err := m.reach(ctx)
	if err != nil && ctx.Err() != nil {
		return // der Relay fährt herunter
	}
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		switch {
		case !m.ok:
			m.cfg.Log.Info("selfcheck: relay reaches its own public address")
		case m.fails >= downAfter:
			m.quietUntil = now.Add(m.cfg.Grace)
			m.cfg.Log.Info("selfcheck: relay reaches its own public address again, unreachable notices resume after the grace period")
		}
		m.ok, m.fails, m.lastLog = true, 0, time.Time{}
		return
	}
	m.fails++
	if m.fails < downAfter || (!m.lastLog.IsZero() && now.Sub(m.lastLog) < logEvery) {
		return
	}
	m.lastLog = now
	if m.ok {
		m.cfg.Log.Error("selfcheck: relay cannot reach its own public address, unreachable notices are held", "reason", err.Error())
	} else {
		m.cfg.Log.Error("selfcheck: the check has never succeeded since start and is ignored, check RELAY_PUBLIC_URL", "reason", err.Error())
	}
}

// Blind meldet, dass der Relay sich selbst nicht erreicht oder gerade erst
// wieder erreicht hat: Stille der Cluster sagt dann nichts. Eine Prüfung, die
// seit dem Start nie gelang, zählt nicht: Sie ist eher falsch eingestellt, und
// ein verschwiegener Ausfall wäre schlimmer als eine Mitteilung zu viel.
func (m *Monitor) Blind(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ok && m.fails >= downAfter || now.Before(m.quietUntil)
}

func (m *Monitor) everOK() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ok
}

// Run prüft sofort und dann alle Interval; endet mit ctx.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(m.cfg.Interval)
	defer t.Stop()
	for {
		m.Probe(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
