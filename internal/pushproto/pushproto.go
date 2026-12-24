// Package pushproto ist der gemeinsame Protokollkern für Push: Schlüssel-
// ableitung aus dem push_key, Unterschrift der Relay-Anfragen, verschlüsselte
// Details und die JSON-Formen. Agent, Relay und (über testdata/push/vectors.json)
// die App nutzen dieselben Regeln. Nur Standardbibliothek.
package pushproto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// HeaderTimestamp trägt die Unix-Sekunden der Anfrage.
	HeaderTimestamp = "KP-Timestamp"
	// HeaderSignature trägt die hex-kodierte HMAC-SHA256-Unterschrift.
	HeaderSignature = "KP-Signature"
	// MaxSkew ist die erlaubte Abweichung des Zeitstempels in beide Richtungen.
	MaxSkew = 300 * time.Second
	// MaxDetails ist die größte Länge des Base64-Detail-Blobs in Zeichen.
	MaxDetails = 2048

	maxNames = 3
)

var (
	// ErrBadSignature: Kopfzeilen fehlerhaft oder Unterschrift falsch.
	ErrBadSignature = errors.New("pushproto: bad signature")
	// ErrStale: Zeitstempel weicht mehr als MaxSkew von der Uhr ab.
	ErrStale = errors.New("pushproto: stale timestamp")
)

// Keys sind die drei aus dem push_key abgeleiteten Schlüssel.
type Keys struct {
	Report    [32]byte // Statusmeldungen unterschreiben
	Subscribe [32]byte // Anmeldungen unterschreiben
	Detail    [32]byte // Details verschlüsseln
	// Settings versiegelt den Einstellungs-Blob beim Relay. Er bleibt beim
	// Agenten: weder Relay (kennt report_key) noch Geräte (kennen detail_key)
	// können ihn ableiten, also auch keinen gültigen Blob fälschen.
	Settings [32]byte
}

// ParsePushKey liest genau 64 Hex-Zeichen; Leerraum am Rand ist erlaubt.
func ParsePushKey(hexKey string) ([32]byte, error) {
	var k [32]byte
	s := strings.TrimSpace(hexKey)
	if len(s) != 64 {
		return k, errors.New("pushproto: push_key must be 64 hex characters")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return k, errors.New("pushproto: push_key is not hex")
	}
	copy(k[:], b)
	return k, nil
}

// Derive leitet per HKDF-SHA256 (Salt leer) die drei Schlüssel ab.
func Derive(pushKey [32]byte) Keys {
	var k Keys
	for _, e := range []struct {
		info string
		out  *[32]byte
	}{
		{"kube-pulse/v1/report", &k.Report},
		{"kube-pulse/v1/subscribe", &k.Subscribe},
		{"kube-pulse/v1/detail", &k.Detail},
		{"kube-pulse/v1/settings", &k.Settings},
	} {
		// Länge 32 ist weit unter dem HKDF-Limit; ein Fehler ist ausgeschlossen.
		b, err := hkdf.Key(sha256.New, pushKey[:], nil, e.info, 32)
		if err != nil {
			panic(err)
		}
		copy(e.out[:], b)
	}
	return k
}

// ClusterID ist das Hex der ersten 16 Byte von SHA-256(report ‖ subscribe).
func ClusterID(report, subscribe [32]byte) string {
	h := sha256.New()
	h.Write(report[:])
	h.Write(subscribe[:])
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// StateReadKey leitet aus dem subscribe_key den Leseschlüssel eines Geräts ab:
// HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id). Er gilt
// nur für GET /v1/clusters/{cluster_id}/state/{device_id} dieses Geräts.
func StateReadKey(subscribeKey []byte, deviceID string) []byte {
	m := hmac.New(sha256.New, subscribeKey)
	m.Write([]byte("kube-pulse/state-read/v1|" + deviceID))
	return m.Sum(nil)
}

func mac(key []byte, method, path string, ts int64, body []byte) []byte {
	sum := sha256.Sum256(body)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(method + "\n" + path + "\n" + strconv.FormatInt(ts, 10) + "\n" + hex.EncodeToString(sum[:])))
	return m.Sum(nil)
}

// Sign liefert Hex(HMAC-SHA256(key, METHOD \n PATH \n TIMESTAMP \n Hex(SHA-256(body)))).
func Sign(key []byte, method, path string, ts int64, body []byte) string {
	return hex.EncodeToString(mac(key, method, path, ts, body))
}

// Verify prüft Zeitstempel (±MaxSkew) und Unterschrift einer Anfrage.
func Verify(key []byte, method, path, tsHeader, sigHeader string, body []byte, now time.Time) error {
	ts, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return ErrBadSignature
	}
	if d := now.Unix() - ts; d > int64(MaxSkew/time.Second) || d < -int64(MaxSkew/time.Second) {
		return ErrStale
	}
	want := Sign(key, method, path, ts, body)
	if !hmac.Equal([]byte(want), []byte(sigHeader)) {
		return ErrBadSignature
	}
	return nil
}

// Details ist der verschlüsselte Zusatz einer Statusmeldung.
type Details struct {
	NodesNotReady int `json:"nodes_not_ready"`
	PodsCrashing  int `json:"pods_crashing"`
	// Hängende Pods; fehlt bei 0, damit ältere Meldungen unverändert bleiben.
	PodsStuck int `json:"pods_stuck,omitempty"`
	// Hängende Rollouts (volle Zahl); fehlt bei 0 wie PodsStuck.
	RolloutsStuck int `json:"rollouts_stuck,omitempty"`
	// Namen: erst hängende Rollouts, dann Knoten, crashende und hängende Pods
	// (Pods und Rollouts als ns/name, Knoten nur mit Namen).
	Names []string `json:"names"`
}

// SealDetails verschlüsselt d mit AES-256-GCM (AAD = cluster_id) und liefert
// Base64(Nonce(12) ‖ Ciphertext ‖ Tag). Passt das Ergebnis nicht in MaxDetails,
// werden höchstens drei Namen erst gekürzt, dann weggelassen.
func SealDetails(detailKey [32]byte, clusterID string, d Details) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return sealFitting(detailKey, clusterID, d, nonce)
}

func sealFitting(detailKey [32]byte, clusterID string, d Details, nonce [12]byte) (string, error) {
	names := d.Names
	if len(names) > maxNames {
		names = names[:maxNames]
	}
	for n := len(names); n >= 0; n-- {
		for _, limit := range []int{0, 64, 32, 16, 8} { // 0 = ungekürzt
			cand := d
			cand.Names = shorten(names[:n], limit)
			blob, err := sealWithNonce(detailKey, clusterID, cand, nonce)
			if err != nil {
				return "", err
			}
			if len(blob) <= MaxDetails {
				return blob, nil
			}
		}
	}
	return "", errors.New("pushproto: details do not fit")
}

func shorten(names []string, limit int) []string {
	out := make([]string, len(names))
	for i, s := range names {
		if r := []rune(s); limit > 0 && len(r) > limit {
			s = string(r[:limit])
		}
		out[i] = s
	}
	return out
}

func newGCM(key [32]byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealWithNonce ist SealDetails ohne Kürzen und mit fester Nonce (Testvektoren).
func sealWithNonce(detailKey [32]byte, clusterID string, d Details, nonce [12]byte) (string, error) {
	if d.Names == nil {
		d.Names = []string{}
	}
	plain, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	gcm, err := newGCM(detailKey)
	if err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce[:], nonce[:], plain, []byte(clusterID))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// OpenDetails entschlüsselt einen Blob von SealDetails.
func OpenDetails(detailKey [32]byte, clusterID, blob string) (Details, error) {
	var d Details
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return d, fmt.Errorf("pushproto: details not base64: %w", err)
	}
	gcm, err := newGCM(detailKey)
	if err != nil {
		return d, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return d, errors.New("pushproto: details too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(clusterID))
	if err != nil {
		return d, errors.New("pushproto: details do not authenticate")
	}
	if err := json.Unmarshal(plain, &d); err != nil {
		return d, fmt.Errorf("pushproto: details not json: %w", err)
	}
	return d, nil
}

// StatusReport ist der Body von POST /v1/clusters/{cluster_id}/status.
type StatusReport struct {
	Replica string      `json:"replica"` // 16 Hex: erste 8 Byte SHA-256 des Pod-Namens
	Status  string      `json:"status"`  // green | yellow | red | bye (Abmeldung, ohne details und keys)
	Time    string      `json:"time"`    // RFC 3339
	Details string      `json:"details,omitempty"`
	Keys    *ReportKeys `json:"keys,omitempty"` // nur beim Erstkontakt
	// Updating: Ein Plattform-Update läuft. Ändert die Farbe nicht und löst
	// keine Mitteilung aus; bei bye ohne Wirkung.
	Updating bool `json:"updating,omitempty"`
	// Hinweise je Art. Fehlt das Feld oder die Art: keine Aussage; leere
	// Liste: nichts offen.
	Notices map[string][]Notice `json:"notices,omitempty"`
}

// ReportKeys sind report_key und subscribe_key, jeweils Base64 (StdEncoding).
type ReportKeys struct {
	Report    string `json:"report"`
	Subscribe string `json:"subscribe"`
}

// Subscription ist der Body von PUT /v1/subscriptions/{cluster_id}/{device_id}.
type Subscription struct {
	Platform    string `json:"platform"`    // "ios" oder "android"
	Token       string `json:"token"`       // ios: Hex, 64–200; android: FCM-Token, 100–1024 aus [A-Za-z0-9_:-]
	Environment string `json:"environment"` // nur "production"
	Red         bool   `json:"red"`
	Yellow      bool   `json:"yellow"`
	Green       bool   `json:"green"`
	Details     bool   `json:"details"`
	// Mitteilungen „nicht erreichbar“, „nicht aufgewacht“, „wieder erreichbar“.
	// Fehlt das Feld (ältere App), gilt aus.
	Unreachable bool `json:"unreachable,omitempty"`
	// NoticeMin ist je Art die niedrigste Stufe, ab der gemeldet wird. Fehlende
	// Art oder fehlendes Feld: keine Mitteilungen dieser Art.
	NoticeMin map[string]string `json:"notice_min,omitempty"`
}
