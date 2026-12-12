package setuplink

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"
)

func testCert(t *testing.T, isCA bool) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "t"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: isCA, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func goodLink(t *testing.T) Link {
	return Link{
		Name: "Prod Köln & Co", Addr: "kp.example.com:9090", EnrollAddr: "[2001:db8::1]:9443",
		Issuer: "https://idp.example.com/realms/ops", ClientID: "kube-pulse-ios",
		ServerCA: testCert(t, true),
	}
}

func TestRoundTrip(t *testing.T) {
	in := goodLink(t)
	s, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "kubepulse://add?v=1&name=") {
		t.Fatalf("unexpected prefix: %s", s)
	}
	order := []string{"v=", "name=", "addr=", "enroll=", "issuer=", "client=", "ca="}
	last := -1
	for _, k := range order {
		i := strings.Index(s, "&"+k)
		if k == "v=" {
			i = strings.Index(s, "?v=")
		}
		if i <= last {
			t.Fatalf("parameter %s out of order in %s", k, s)
		}
		last = i
	}
	if strings.Contains(s, "+") || strings.Contains(s, "=&") {
		t.Fatalf("link must not contain a raw plus: %s", s)
	}
	out, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	if out.Name != in.Name || out.Addr != in.Addr || out.EnrollAddr != in.EnrollAddr ||
		out.Issuer != in.Issuer || out.ClientID != in.ClientID || !out.ServerCA.Equal(in.ServerCA) {
		t.Fatalf("round trip mismatch: %+v", out)
	}
}

func TestBuildRejectsInvalid(t *testing.T) {
	cases := map[string]func(*Link){
		"name":               func(l *Link) { l.Name = "" },
		"addr":               func(l *Link) { l.Addr = "kp.example.com" },
		"enroll":             func(l *Link) { l.EnrollAddr = "x:0" },
		"issuer":             func(l *Link) { l.Issuer = "http://idp.example.com" },
		"client":             func(l *Link) { l.ClientID = "a b" },
		"ca":                 func(l *Link) { l.ServerCA = nil },
		"ca leaf":            func(l *Link) { l.ServerCA = testCert(t, false) },
		"name invalid utf-8": func(l *Link) { l.Name = "a\xffb" },
	}
	for name, mod := range cases {
		l := goodLink(t)
		mod(&l)
		if _, err := Build(l); err == nil {
			t.Errorf("%s: Build accepted invalid link", name)
		}
	}
}

type caseFile struct {
	Valid []struct {
		Name   string `json:"name"`
		Link   string `json:"link"`
		Expect struct {
			Name       string `json:"name"`
			Person     string `json:"person"`
			InviteID   string `json:"inviteId"`
			InviteCode string `json:"inviteCode"` // hex
			Addr       string `json:"addr"`
			Enroll     string `json:"enroll"`
			Issuer     string `json:"issuer"`
			Client     string `json:"client"`
			CASHA256   string `json:"caSHA256"`
			Version    int    `json:"version"`
		} `json:"expect"`
	} `json:"valid"`
	Invalid []struct {
		Name  string `json:"name"`
		Link  string `json:"link"`
		Error string `json:"error"`
	} `json:"invalid"`
}

func loadCases(t *testing.T) caseFile {
	t.Helper()
	b, err := os.ReadFile("../../testdata/setuplink/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cf caseFile
	if err := json.Unmarshal(b, &cf); err != nil {
		t.Fatal(err)
	}
	if len(cf.Valid) == 0 || len(cf.Invalid) == 0 {
		t.Fatal("cases.json is empty")
	}
	return cf
}

func TestParseAccepts(t *testing.T) {
	for _, c := range loadCases(t).Valid {
		t.Run(c.Name, func(t *testing.T) {
			l, err := Parse(c.Link)
			if err != nil {
				t.Fatal(err)
			}
			e := c.Expect
			if l.Name != e.Name || l.Addr != e.Addr || l.EnrollAddr != e.Enroll || l.Issuer != e.Issuer ||
				l.ClientID != e.Client || hex.EncodeToString(l.CASHA256[:]) != e.CASHA256 {
				t.Fatalf("got %+v, want %+v", l, e)
			}
			if l.Person != e.Person || l.InviteID != e.InviteID || hex.EncodeToString(l.InviteCode) != e.InviteCode {
				t.Fatalf("invitation fields: got %q %q %x, want %q %q %s", l.Person, l.InviteID, l.InviteCode, e.Person, e.InviteID, e.InviteCode)
			}
			// v1 embeds the CA, v2 carries only its fingerprint.
			if (e.Version == 1) != (l.ServerCA != nil) {
				t.Fatalf("version %d: ServerCA present = %v", e.Version, l.ServerCA != nil)
			}
			// Build output is canonical: it parses back to the same link.
			s, err := Build(l)
			if err != nil {
				t.Fatal(err)
			}
			if s != c.Link {
				t.Errorf("Build is not canonical:\n got %s\nwant %s", s, c.Link)
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	for _, c := range loadCases(t).Invalid {
		t.Run(c.Name, func(t *testing.T) {
			_, err := Parse(c.Link)
			if err == nil {
				t.Fatal("Parse accepted an invalid link")
			}
			if want := "setuplink: " + c.Error + ":"; !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("error %q does not start with %q", err, want)
			}
		})
	}
}

// v1 links carry the CA; their fingerprint is derived from it.
func TestV1SetsCASHA256(t *testing.T) {
	l, err := Parse(loadCases(t).Valid[0].Link)
	if err != nil {
		t.Fatal(err)
	}
	if l.CASHA256 != sha256.Sum256(l.ServerCA.Raw) {
		t.Fatal("CASHA256 is not the SHA-256 of the embedded CA")
	}
}

// Without a CA, Build writes a v2 link with the fingerprint, and it parses back.
func TestBuildV2RoundTrip(t *testing.T) {
	v1, err := Parse(loadCases(t).Valid[0].Link)
	if err != nil {
		t.Fatal(err)
	}
	in := v1
	in.ServerCA = nil
	s, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "kubepulse://add?v=2&") || strings.Contains(s, "&ca=") {
		t.Fatalf("not a v2 link: %s", s)
	}
	out, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	if out.ServerCA != nil || out.CASHA256 != v1.CASHA256 || out.Name != v1.Name {
		t.Fatalf("round trip changed the link: %+v", out)
	}
}

// A v2 link without a fingerprint cannot be built.
func TestBuildV2NeedsFingerprint(t *testing.T) {
	v1, err := Parse(loadCases(t).Valid[0].Link)
	if err != nil {
		t.Fatal(err)
	}
	v1.ServerCA, v1.CASHA256 = nil, [32]byte{}
	if _, err := Build(v1); err == nil || !strings.HasPrefix(err.Error(), "setuplink: caf:") {
		t.Fatalf("want caf error, got %v", err)
	}
}
