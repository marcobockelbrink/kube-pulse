package pushproto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// PushNoticeNew und PushNoticeResolved sind die Push-Status (`st`) der Hinweise.
	PushNoticeNew      = "notice_new"
	PushNoticeResolved = "notice_resolved"

	// MaxNoticeBlob ist die größte Länge des Base64-Kurztexts eines Hinweises.
	MaxNoticeBlob = 256
	// MaxNoticesPerKind ist die größte Zahl Hinweise je Art in einem Bericht.
	MaxNoticesPerKind = 64
)

// NoticeKinds nennt je Art die Stufen, aufsteigend geordnet. Die Stufen sind
// einfache Zeichenketten, damit das Protokollpaket keine Fachpakete einbindet.
var NoticeKinds = map[string][]string{
	"cve":  {"low", "medium", "high", "critical"},
	"cert": {"d30", "d7", "d1", "expired"},
	"node": {"lost"},
	// support: Der Zeitpunkt (60, 14 Tage, Ende) steckt nur im Tag. Als Stufe
	// ginge er im Klartext an Relay, Apple und Google und verriete die Version.
	"support": {"due"},
}

// ExplicitResolveKinds: Arten, bei denen nur ein ausdrücklich erneuerter Tag
// (Renewed) als behoben gilt; nur sie dürfen Renewed tragen.
var ExplicitResolveKinds = map[string]bool{"cert": true, "node": true, "support": true}

// Notice ist ein Hinweis im Statusbericht. Der Relay sieht nur Tag und Stufe;
// D ist der verschlüsselte Kurztext (SealNotice).
type Notice struct {
	Tag       string `json:"tag"`
	Level     string `json:"level"`
	D         string `json:"d"`
	Withdrawn bool   `json:"withdrawn,omitempty"`
	// Renewed: das Zertifikat wurde durch ein neues ersetzt (nur Art cert,
	// nur Tag). Nur so wird ein Hinweis dieser Art als erneuert gemeldet.
	// Zusammen mit Withdrawn ungültig.
	Renewed bool `json:"renewed,omitempty"`
}

// LevelRank liefert die Stelle der Stufe in der Ordnung der Art (1 = niedrigste);
// 0 heißt: Art oder Stufe unbekannt.
func LevelRank(kind, level string) int {
	for i, l := range NoticeKinds[kind] {
		if l == level {
			return i + 1
		}
	}
	return 0
}

// ValidNoticeMin prüft eine Schwellen-Zuordnung: leer ist gültig, sonst muss
// jede Art und jede Stufe bekannt sein.
func ValidNoticeMin(m map[string]string) bool {
	for kind, level := range m {
		if LevelRank(kind, level) == 0 {
			return false
		}
	}
	return true
}

// NoticeTag ist HMAC-SHA-256(detail_key, kind ":" key), die ersten 16 Byte als
// 32 Hex-Zeichen. Bei cve ist key die CVE-Nummer.
func NoticeTag(detailKey [32]byte, kind, key string) string {
	m := hmac.New(sha256.New, detailKey[:])
	m.Write([]byte(kind + ":" + key))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

func noticeAAD(clusterID, kind string) []byte {
	return []byte(clusterID + "/" + kind)
}

// SealNotice verschlüsselt den Kurztext mit AES-256-GCM (AAD = cluster_id "/"
// kind) und liefert Base64(Nonce(12) ‖ Ciphertext ‖ Tag). Ist das Ergebnis
// länger als MaxNoticeBlob, gibt es einen Fehler.
func SealNotice(detailKey [32]byte, clusterID, kind string, plain []byte) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return sealNoticeWithNonce(detailKey, clusterID, kind, plain, nonce)
}

// sealNoticeWithNonce ist SealNotice mit fester Nonce (Testvektoren).
func sealNoticeWithNonce(detailKey [32]byte, clusterID, kind string, plain []byte, nonce [12]byte) (string, error) {
	gcm, err := newGCM(detailKey)
	if err != nil {
		return "", err
	}
	blob := base64.StdEncoding.EncodeToString(gcm.Seal(nonce[:], nonce[:], plain, noticeAAD(clusterID, kind)))
	if len(blob) > MaxNoticeBlob {
		return "", errors.New("pushproto: notice does not fit")
	}
	return blob, nil
}

// OpenNotice entschlüsselt einen Blob von SealNotice.
func OpenNotice(detailKey [32]byte, clusterID, kind, blob string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return nil, fmt.Errorf("pushproto: notice not base64: %w", err)
	}
	gcm, err := newGCM(detailKey)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return nil, errors.New("pushproto: notice too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], noticeAAD(clusterID, kind))
	if err != nil {
		return nil, errors.New("pushproto: notice does not authenticate")
	}
	return plain, nil
}

// CVEDetails ist der Klartext des Kurztexts der Art cve. Current und Fixed sind
// kommagetrennte Kurzformen, z. B. "1.31.2×3".
type CVEDetails struct {
	ID        string `json:"id"`
	Component string `json:"c"`
	Severity  string `json:"s"`
	Current   string `json:"v"`
	Fixed     string `json:"f"`
}

// SealCVE verschlüsselt d als Hinweis der Art cve. Passt der Blob nicht in
// MaxNoticeBlob, werden Current und Fixed eintragsweise von hinten gekürzt
// (jeweils das längere zuerst).
func SealCVE(detailKey [32]byte, clusterID string, d CVEDetails) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return sealCVEWithNonce(detailKey, clusterID, d, nonce)
}

func sealCVEWithNonce(detailKey [32]byte, clusterID string, d CVEDetails, nonce [12]byte) (string, error) {
	for {
		plain, err := json.Marshal(d)
		if err != nil {
			return "", err
		}
		if blob, err := sealNoticeWithNonce(detailKey, clusterID, "cve", plain, nonce); err == nil {
			return blob, nil
		}
		switch {
		case d.Current == "" && d.Fixed == "":
			return "", errors.New("pushproto: cve details do not fit")
		case len(d.Current) >= len(d.Fixed):
			d.Current = dropLast(d.Current)
		default:
			d.Fixed = dropLast(d.Fixed)
		}
	}
}

// dropLast entfernt den letzten kommagetrennten Eintrag.
func dropLast(s string) string {
	i := strings.LastIndexByte(s, ',')
	if i < 0 {
		return ""
	}
	return s[:i]
}

// CertDetails ist der Klartext des Kurztexts der Art cert. Kind nennt die Art
// des Zertifikats (z. B. "kubelet"), Name den Fundort, CN den Common Name,
// NotAfter das Ablaufdatum als 2006-01-02.
type CertDetails struct {
	Kind     string `json:"k"`
	Name     string `json:"n"`
	CN       string `json:"cn"`
	NotAfter string `json:"na"`
}

// SealCert verschlüsselt d als Hinweis der Art cert. Passt der Blob nicht in
// MaxNoticeBlob, werden erst CN, dann Name je um eine Rune gekürzt; erst wenn
// es auch mit beiden leer nicht passt, gibt es einen Fehler.
func SealCert(detailKey [32]byte, clusterID string, d CertDetails) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return sealCertWithNonce(detailKey, clusterID, d, nonce)
}

func sealCertWithNonce(detailKey [32]byte, clusterID string, d CertDetails, nonce [12]byte) (string, error) {
	for {
		plain, err := json.Marshal(d)
		if err != nil {
			return "", err
		}
		if blob, err := sealNoticeWithNonce(detailKey, clusterID, "cert", plain, nonce); err == nil {
			return blob, nil
		}
		switch {
		case d.CN != "":
			d.CN = dropLastRune(d.CN)
		case d.Name != "":
			d.Name = dropLastRune(d.Name)
		default:
			return "", errors.New("pushproto: cert details do not fit")
		}
	}
}

// dropLastRune entfernt die letzte Rune.
func dropLastRune(s string) string {
	r := []rune(s)
	return string(r[:len(r)-1])
}

// NodeDetails ist der Klartext des Kurztexts der Art node (ungeplant
// verschwundener Node). At ist der Zeitpunkt des Verschwindens (RFC 3339, UTC),
// State "ready" oder "notready" (letzter Zustand), Minutes die Minuten, die der
// Node zuletzt NotReady war (0 bei ready). Unplanned ist bei lost immer true
// (kein vorheriges Sperren, kein Autoscaler-Taint).
type NodeDetails struct {
	Name      string `json:"n"`
	At        string `json:"t"`
	State     string `json:"s"`
	Minutes   int    `json:"m"`
	Unplanned bool   `json:"u"`
}

// SealNode verschlüsselt d als Hinweis der Art node. Passt der Blob nicht in
// MaxNoticeBlob, wird Name um je eine Rune gekürzt; erst wenn es auch mit
// leerem Namen nicht passt, gibt es einen Fehler.
func SealNode(detailKey [32]byte, clusterID string, d NodeDetails) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return sealNodeWithNonce(detailKey, clusterID, d, nonce)
}

func sealNodeWithNonce(detailKey [32]byte, clusterID string, d NodeDetails, nonce [12]byte) (string, error) {
	for {
		plain, err := json.Marshal(d)
		if err != nil {
			return "", err
		}
		if blob, err := sealNoticeWithNonce(detailKey, clusterID, "node", plain, nonce); err == nil {
			return blob, nil
		}
		if d.Name == "" {
			return "", errors.New("pushproto: node details do not fit")
		}
		d.Name = dropLastRune(d.Name)
	}
}

// SupportDetails ist der Klartext des Kurztexts der Art support. Version ist
// die Nebenversion des API-Servers ("1.35"), Ends der letzte Tag mit Support
// als 2006-01-02 (UTC).
type SupportDetails struct {
	Version string `json:"v"`
	Ends    string `json:"e"`
}

// SealSupport verschlüsselt d als Hinweis der Art support. Gekürzt wird nie;
// passt der Blob nicht in MaxNoticeBlob, gibt es einen Fehler.
func SealSupport(detailKey [32]byte, clusterID string, d SupportDetails) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return sealSupportWithNonce(detailKey, clusterID, d, nonce)
}

func sealSupportWithNonce(detailKey [32]byte, clusterID string, d SupportDetails, nonce [12]byte) (string, error) {
	plain, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	return sealNoticeWithNonce(detailKey, clusterID, "support", plain, nonce)
}
