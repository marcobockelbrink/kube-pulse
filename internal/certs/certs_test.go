package certs

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"slices"
	"testing"
	"time"
)

var serial int64

// mkCert erzeugt ein selbstsigniertes Testzertifikat.
func mkCert(t *testing.T, cn string, notAfter time.Time) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial++
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    notAfter.Add(-365 * 24 * time.Hour),
		NotAfter:     notAfter,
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

func certPEM(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func TestLevelAt(t *testing.T) {
	day := 24 * time.Hour
	cases := []struct {
		d    time.Duration
		want Level
	}{
		{31 * day, LevelOK},
		{30 * day, LevelD30},
		{7 * day, LevelD7},
		{1 * day, LevelD1},
		{0, LevelExpired},
		{-3 * day, LevelExpired},
	}
	for _, c := range cases {
		if got := LevelAt(t0.Add(c.d), t0); got != c.want {
			t.Errorf("LevelAt(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestParsePEMSkipsJunk(t *testing.T) {
	a := mkCert(t, "a", t0.Add(time.Hour))
	b := mkCert(t, "b", t0.Add(time.Hour))
	var buf bytes.Buffer
	buf.WriteString("Müll vorne\n")
	buf.Write(certPEM(a))
	buf.Write(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("geheim")}))
	buf.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("kaputt")}))
	buf.WriteString("noch mehr Müll\n")
	buf.Write(certPEM(b))
	got := ParsePEM(buf.Bytes())
	if len(got) != 2 {
		t.Fatalf("got %d certs, want 2", len(got))
	}
}

func TestParsePEMCaps(t *testing.T) {
	c := mkCert(t, "a", t0.Add(time.Hour))
	var many []byte
	for i := 0; i < 25; i++ {
		many = append(many, certPEM(c)...)
	}
	if got := ParsePEM(many); len(got) != 20 {
		t.Errorf("25 certs: got %d, want 20", len(got))
	}

	big := append([]byte{}, certPEM(c)...)
	big = append(big, bytes.Repeat([]byte("x"), 100*1024)...)
	big = append(big, certPEM(c)...)
	if got := ParsePEM(big); len(got) != 1 {
		t.Errorf("100 KiB: got %d, want 1 (only the first 64 KiB)", len(got))
	}
}

func TestSubjectSanitized(t *testing.T) {
	long := ""
	for i := 0; i < 100; i++ {
		long += "ä"
	}
	c := mkCert(t, "  ab\x01c"+long, t0.Add(time.Hour))
	m := NewMemory()
	out, _, _ := m.Apply([]Reading{{Source: Source{KindClusterCA, "ca"}, Certs: []*x509.Certificate{c}}},
		map[Source]bool{{KindClusterCA, "ca"}: true}, t0, false)
	if len(out) != 1 {
		t.Fatalf("got %d", len(out))
	}
	s := out[0].Subject
	if r := []rune(s); len(r) != 64 || s[:3] != "abc" {
		t.Errorf("subject %q (%d runes)", s, len([]rune(s)))
	}
	e := mkCert(t, "", t0.Add(time.Hour))
	out, _, _ = NewMemory().Apply([]Reading{{Source: Source{KindClusterCA, "ca"}, Certs: []*x509.Certificate{e}}},
		map[Source]bool{{KindClusterCA, "ca"}: true}, t0, false)
	if out[0].Subject != "" {
		t.Errorf("empty CN: %q", out[0].Subject)
	}
}

var (
	srcClient  = Source{KindClientCA, "client-ca"}
	srcWebhook = Source{KindWebhookCA, "x"}
	srcNodeA   = Source{KindKubelet, "node-a"}
	srcNodeB   = Source{KindKubelet, "node-b"}
)

func rd(s Source, cs ...*x509.Certificate) Reading { return Reading{Source: s, Certs: cs} }
func errRd(s Source) Reading                       { return Reading{Source: s, Err: errUnreach} }
func present(ss ...Source) map[Source]bool {
	m := map[Source]bool{}
	for _, s := range ss {
		m[s] = true
	}
	return m
}

type unreach struct{}

func (unreach) Error() string { return "unreachable" }

var errUnreach = unreach{}

func TestMergeByFingerprint(t *testing.T) {
	c := mkCert(t, "ca", t0.Add(48*time.Hour))
	m := NewMemory()
	// absichtlich in umgekehrter Reihenfolge geliefert
	out, _, _ := m.Apply([]Reading{rd(srcWebhook, c), rd(srcClient, c)}, present(srcClient, srcWebhook), t0, false)
	if len(out) != 1 {
		t.Fatalf("got %d entries, want 1", len(out))
	}
	if len(out[0].Sources) != 2 || out[0].Sources[0] != srcClient || out[0].Sources[1] != srcWebhook {
		t.Errorf("sources %v", out[0].Sources)
	}
	if len(out[0].Fingerprint) != 64 {
		t.Errorf("fingerprint %q", out[0].Fingerprint)
	}
}

func TestSortedByNotAfterThenFingerprint(t *testing.T) {
	late := mkCert(t, "late", t0.Add(72*time.Hour))
	early := mkCert(t, "early", t0.Add(24*time.Hour))
	out, _, _ := NewMemory().Apply([]Reading{rd(srcClient, late, early)}, present(srcClient), t0, false)
	if out[0].Subject != "early" || out[1].Subject != "late" {
		t.Errorf("order: %v %v", out[0].Subject, out[1].Subject)
	}
}

func TestLastReadIsNewestSource(t *testing.T) {
	c := mkCert(t, "ca", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcClient, c), rd(srcWebhook, c)}, present(srcClient, srcWebhook), t0, false)
	later := t0.Add(time.Hour)
	out, _, _ := m.Apply([]Reading{rd(srcClient, c), errRd(srcWebhook)}, present(srcClient, srcWebhook), later, false)
	if !out[0].LastRead.Equal(later) {
		t.Errorf("LastRead %v, want %v", out[0].LastRead, later)
	}
}

func TestUnreachableKeepsFor24h(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)

	out, w, _ := m.Apply([]Reading{errRd(srcNodeA)}, present(srcNodeA), t0.Add(23*time.Hour), false)
	if len(out) != 1 || !out[0].LastRead.Equal(t0) || len(w) != 0 {
		t.Fatalf("+23h: out=%v w=%v", out, w)
	}
	out, w, _ = m.Apply([]Reading{errRd(srcNodeA)}, present(srcNodeA), t0.Add(25*time.Hour), false)
	if len(out) != 0 || len(w) != 1 {
		t.Fatalf("+25h: out=%v w=%v (must be withdrawn, silently)", out, w)
	}
}

// B2: genau 24 h bleibt der Stand, eine Sekunde mehr: wie entfernt (withdrawn,
// nicht mehr gelistet, nie renewed).
func TestUnreachableBoundary(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)
	out, w, r := m.Apply([]Reading{errRd(srcNodeA)}, present(srcNodeA), t0.Add(24*time.Hour), false)
	if len(out) != 1 || len(w) != 0 || len(r) != 0 {
		t.Fatalf("24h: out=%v w=%v r=%v", out, w, r)
	}
	out, w, r = m.Apply([]Reading{errRd(srcNodeA)}, present(srcNodeA), t0.Add(24*time.Hour+time.Second), false)
	if len(out) != 0 || len(w) != 1 || w[0] != fingerprint(c) || len(r) != 0 {
		t.Fatalf("24h+1s: out=%v w=%v r=%v", out, w, r)
	}
}

// B2: unerreichbar >24 h, das Zertifikat liegt noch an einem anderen Fundort:
// nicht withdrawn.
func TestUnreachableExpiredButElsewhere(t *testing.T) {
	c := mkCert(t, "ca", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcClient, c), rd(srcNodeA, c)}, present(srcClient, srcNodeA), t0, false)
	out, w, _ := m.Apply([]Reading{rd(srcClient, c), errRd(srcNodeA)}, present(srcClient, srcNodeA), t0.Add(25*time.Hour), false)
	if len(out) != 1 || len(w) != 0 {
		t.Fatalf("out=%v w=%v", out, w)
	}
}

func TestErrorWithoutPriorStateIsEmpty(t *testing.T) {
	out, w, _ := NewMemory().Apply([]Reading{errRd(srcNodeA)}, present(srcNodeA), t0, false)
	if len(out) != 0 || len(w) != 0 {
		t.Fatalf("out=%v w=%v", out, w)
	}
}

func TestRemovedSourceWithdrawn(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)
	fp := m.state[srcNodeA].certs[0].fp

	out, w, _ := m.Apply(nil, present(), t0.Add(time.Minute), false)
	if len(out) != 0 || len(w) != 1 || w[0] != fp {
		t.Fatalf("out=%v w=%v", out, w)
	}
}

// Ruling B: bleibt 24 h in jedem Ergebnis, danach vergessen.
func TestWithdrawnRetainedFor24h(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)
	fp := m.state[srcNodeA].certs[0].fp
	removed := t0.Add(time.Minute)
	m.Apply(nil, present(), removed, false)

	for _, d := range []time.Duration{time.Minute, time.Hour, 23 * time.Hour} {
		if _, w, _ := m.Apply(nil, present(), removed.Add(d), false); len(w) != 1 || w[0] != fp {
			t.Errorf("+%v: w=%v, want [%s]", d, w, fp)
		}
	}
	if _, w, _ := m.Apply(nil, present(), removed.Add(25*time.Hour), false); len(w) != 0 {
		t.Errorf("+25h: w=%v, want empty", w)
	}
	if _, w, _ := m.Apply(nil, present(), removed.Add(26*time.Hour), false); len(w) != 0 {
		t.Errorf("forgotten, still %v", w)
	}
}

func TestWithdrawnDroppedWhenFingerprintReturns(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)
	m.Apply(nil, present(), t0.Add(time.Minute), false)
	_, w, _ := m.Apply([]Reading{rd(srcNodeB, c)}, present(srcNodeB), t0.Add(2*time.Minute), false)
	if len(w) != 0 {
		t.Fatalf("w=%v", w)
	}
	// und bleibt weg, auch wenn er wieder verschwindet und neu zählt
	_, w, _ = m.Apply(nil, present(), t0.Add(3*time.Minute), false)
	if len(w) != 1 {
		t.Fatalf("second removal should withdraw again, w=%v", w)
	}
}

func TestRenewedAtSameSource(t *testing.T) {
	old := mkCert(t, "kubelet", t0.Add(24*time.Hour))
	renewed := mkCert(t, "kubelet", t0.Add(365*24*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, old)}, present(srcNodeA), t0, false)
	out, w, _ := m.Apply([]Reading{rd(srcNodeA, renewed)}, present(srcNodeA), t0.Add(time.Hour), false)
	if len(out) != 1 || out[0].Fingerprint == fingerprint(old) || len(w) != 0 {
		t.Fatalf("out=%v w=%v", out, w)
	}
}

func TestOldCertStillElsewhere(t *testing.T) {
	old := mkCert(t, "ca", t0.Add(24*time.Hour))
	renewed := mkCert(t, "ca", t0.Add(365*24*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcClient, old), rd(srcWebhook, old)}, present(srcClient, srcWebhook), t0, false)
	out, w, _ := m.Apply([]Reading{rd(srcClient, renewed), rd(srcWebhook, old)}, present(srcClient, srcWebhook), t0.Add(time.Hour), false)
	if len(w) != 0 || len(out) != 2 {
		t.Fatalf("out=%v w=%v", out, w)
	}
	if out[0].Fingerprint != fingerprint(old) || len(out[0].Sources) != 1 || out[0].Sources[0] != srcWebhook {
		t.Errorf("old: %+v", out[0])
	}
}

func TestRemovedSourceButCertElsewhereNotWithdrawn(t *testing.T) {
	c := mkCert(t, "ca", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcClient, c), rd(srcNodeA, c)}, present(srcClient, srcNodeA), t0, false)
	out, w, _ := m.Apply([]Reading{rd(srcClient, c)}, present(srcClient), t0.Add(time.Minute), false)
	if len(out) != 1 || len(w) != 0 {
		t.Fatalf("out=%v w=%v", out, w)
	}
}

func TestComplete(t *testing.T) {
	m := NewMemory()
	if m.Complete() {
		t.Fatal("complete before any Apply")
	}
	m.Apply(nil, present(), t0, false)
	if m.Complete() {
		t.Fatal("complete after partial Apply")
	}
	m.Apply(nil, present(), t0, true)
	if !m.Complete() {
		t.Fatal("not complete after full Apply")
	}
	m.Apply(nil, present(), t0, false)
	if !m.Complete() {
		t.Fatal("must stay complete")
	}
}

func TestMemoryKnown(t *testing.T) {
	m := NewMemory()
	a, b := Source{KindWebhookCA, "b/x"}, Source{KindWebhookCA, "a/y"}
	other := Source{KindClientCA, "client-ca"}
	now := time.Now()
	m.Apply([]Reading{rd(a, mkCert(t, "a", now.Add(time.Hour))), rd(b, mkCert(t, "b", now.Add(time.Hour))), rd(other, mkCert(t, "c", now.Add(time.Hour)))},
		present(a, b, other), now, true)
	got := m.Known(KindWebhookCA)
	if len(got) != 2 || got[0] != b || got[1] != a {
		t.Fatalf("Known = %v, want [%v %v]", got, b, a)
	}
	if len(m.Known(KindKubelet)) != 0 {
		t.Fatal("expected none for kubelet")
	}
}

// Ruling H: eine erfolgreiche Lesung am selben Fundort ersetzt das Zertifikat:
// der alte Fingerabdruck steht als renewed da, nicht als withdrawn.
func TestRenewedReportedAtSameSource(t *testing.T) {
	old := mkCert(t, "kubelet", t0.Add(24*time.Hour))
	renewed := mkCert(t, "kubelet", t0.Add(365*24*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, old)}, present(srcNodeA), t0, false)
	_, w, r := m.Apply([]Reading{rd(srcNodeA, renewed)}, present(srcNodeA), t0.Add(time.Hour), false)
	if len(r) != 1 || r[0] != fingerprint(old) || len(w) != 0 {
		t.Fatalf("renewed=%v withdrawn=%v", r, w)
	}
}

// Ruling H: liegt der alte Fingerabdruck noch an einem anderen Fundort, ist er
// nicht erneuert.
func TestRenewedSuppressedWhenOldElsewhere(t *testing.T) {
	old := mkCert(t, "ca", t0.Add(24*time.Hour))
	renewed := mkCert(t, "ca", t0.Add(365*24*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcClient, old), rd(srcWebhook, old)}, present(srcClient, srcWebhook), t0, false)
	_, w, r := m.Apply([]Reading{rd(srcClient, renewed), rd(srcWebhook, old)}, present(srcClient, srcWebhook), t0.Add(time.Hour), false)
	if len(r) != 0 || len(w) != 0 {
		t.Fatalf("renewed=%v withdrawn=%v", r, w)
	}
}

// Ruling H: renewed bleibt 24 h in jedem Ergebnis, danach vergessen; kommt der
// Fingerabdruck zurück, fällt er früher weg.
func TestRenewedKeptFor24hThenDropped(t *testing.T) {
	old := mkCert(t, "kubelet", t0.Add(24*time.Hour))
	renewed := mkCert(t, "kubelet", t0.Add(365*24*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, old)}, present(srcNodeA), t0, false)
	at := t0.Add(time.Hour)
	m.Apply([]Reading{rd(srcNodeA, renewed)}, present(srcNodeA), at, false)
	for _, d := range []time.Duration{time.Minute, 23 * time.Hour, 24 * time.Hour} {
		if _, _, r := m.Apply([]Reading{rd(srcNodeA, renewed)}, present(srcNodeA), at.Add(d), false); len(r) != 1 {
			t.Errorf("+%v: renewed=%v, want 1", d, r)
		}
	}
	if _, _, r := m.Apply([]Reading{rd(srcNodeA, renewed)}, present(srcNodeA), at.Add(24*time.Hour+time.Second), false); len(r) != 0 {
		t.Errorf("+24h1s: renewed=%v, want none", r)
	}
	// Rückkehr des alten Fingerabdrucks entfernt ihn früh
	m2 := NewMemory()
	m2.Apply([]Reading{rd(srcNodeA, old)}, present(srcNodeA), t0, false)
	m2.Apply([]Reading{rd(srcNodeA, renewed)}, present(srcNodeA), at, false)
	// (die Lesung des alten Zertifikats ersetzt ihrerseits das neue)
	if _, _, r := m2.Apply([]Reading{rd(srcNodeA, old)}, present(srcNodeA), at.Add(time.Minute), false); slices.Contains(r, fingerprint(old)) {
		t.Errorf("fingerprint back: renewed=%v", r)
	}
}

// Ruling H: ein entfernter Fundort ergibt withdrawn, nie renewed.
func TestRemovalNeverRenewed(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)
	_, w, r := m.Apply(nil, present(), t0.Add(time.Minute), false)
	if len(w) != 1 || len(r) != 0 {
		t.Fatalf("withdrawn=%v renewed=%v", w, r)
	}
}

// Ruling H: ein Fehler ist keine Erneuerung.
func TestErrorNeverRenewed(t *testing.T) {
	c := mkCert(t, "kubelet", t0.Add(48*time.Hour))
	m := NewMemory()
	m.Apply([]Reading{rd(srcNodeA, c)}, present(srcNodeA), t0, false)
	_, _, r := m.Apply([]Reading{errRd(srcNodeA)}, present(srcNodeA), t0.Add(time.Hour), false)
	if len(r) != 0 {
		t.Fatalf("renewed=%v", r)
	}
}

// Zwei Lesungen mit demselben Fundort in einer Runde (validierende und
// mutierende Webhook-Konfiguration gleichen Namens) gelten zusammen: keine
// verdrängt die andere, nichts gilt als erneuert.
func TestSameSourceTwiceInOneApplyIsUnion(t *testing.T) {
	x := mkCert(t, "x", t0.Add(24*time.Hour))
	y := mkCert(t, "y", t0.Add(48*time.Hour))
	m := NewMemory()
	for i := range 2 {
		certs, w, r := m.Apply([]Reading{rd(srcWebhook, x), rd(srcWebhook, y)}, present(srcWebhook), t0.Add(time.Duration(i)*time.Hour), false)
		if len(certs) != 2 || len(w) != 0 || len(r) != 0 {
			t.Fatalf("round %d: certs=%d withdrawn=%v renewed=%v", i, len(certs), w, r)
		}
	}
}
