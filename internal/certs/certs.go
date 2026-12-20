// Package certs hält Logik für ablaufende Kern-Zertifikate: Modell, Stufen,
// PEM-Lesen und Zusammenführen. Es spricht nicht mit Kubernetes.
package certs

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Arten von Fundorten.
const (
	KindClusterCA    = "cluster-ca"
	KindAPIServer    = "apiserver"
	KindClientCA     = "client-ca"
	KindFrontProxyCA = "front-proxy-ca"
	KindWebhookCA    = "webhook-ca"
	KindAPIServiceCA = "apiservice-ca"
	KindKubelet      = "kubelet"
)

var kindOrder = []string{
	KindClusterCA, KindAPIServer, KindClientCA, KindFrontProxyCA,
	KindWebhookCA, KindAPIServiceCA, KindKubelet,
}

// KindRank liefert die Reihenfolge einer Art; unbekannte Arten kommen zuletzt.
func KindRank(kind string) int {
	for i, k := range kindOrder {
		if k == kind {
			return i
		}
	}
	return len(kindOrder)
}

// Level ist die Warnstufe eines Zertifikats.
type Level string

const (
	LevelOK      Level = ""
	LevelD30     Level = "d30"
	LevelD7      Level = "d7"
	LevelD1      Level = "d1"
	LevelExpired Level = "expired"
)

// LevelAt bestimmt die Stufe zu einem Ablaufzeitpunkt.
func LevelAt(notAfter, now time.Time) Level {
	left := notAfter.Sub(now)
	switch {
	case left <= 0:
		return LevelExpired
	case left <= 24*time.Hour:
		return LevelD1
	case left <= 7*24*time.Hour:
		return LevelD7
	case left <= 30*24*time.Hour:
		return LevelD30
	}
	return LevelOK
}

// Source ist ein Fundort eines Zertifikats.
type Source struct{ Kind, Name string }

func sourceLess(a, b Source) bool {
	if ra, rb := KindRank(a.Kind), KindRank(b.Kind); ra != rb {
		return ra < rb
	}
	return a.Name < b.Name
}

// Cert ist ein Zertifikat, zusammengeführt über alle Fundorte.
type Cert struct {
	Sources     []Source
	Subject     string
	NotAfter    time.Time
	Fingerprint string
	LastRead    time.Time
}

// Reading ist die Lesung eines Fundorts; Err != nil heißt nicht erreichbar.
type Reading struct {
	Source Source
	Certs  []*x509.Certificate
	Err    error
}

const (
	maxPEMBytes = 64 * 1024
	maxPEMCerts = 20
	maxSubject  = 64
)

// ParsePEM liest nur CERTIFICATE-Blöcke, überspringt Kaputtes, nimmt höchstens
// 20 Zertifikate und höchstens die ersten 64 KiB der Eingabe.
func ParsePEM(data []byte) []*x509.Certificate {
	if len(data) > maxPEMBytes {
		data = data[:maxPEMBytes]
	}
	var out []*x509.Certificate
	for len(out) < maxPEMCerts {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if c, err := x509.ParseCertificate(block.Bytes); err == nil {
			out = append(out, c)
		}
	}
	return out
}

func fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

func sanitizeSubject(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxSubject {
		s = string([]rune(s)[:maxSubject])
	}
	return s
}

func sortCerts(cs []Cert) {
	sort.Slice(cs, func(i, j int) bool {
		if !cs[i].NotAfter.Equal(cs[j].NotAfter) {
			return cs[i].NotAfter.Before(cs[j].NotAfter)
		}
		return cs[i].Fingerprint < cs[j].Fingerprint
	})
}
