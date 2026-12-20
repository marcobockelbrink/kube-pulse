package push

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/certs"
	"github.com/kubemobadmin/kube-pulse/internal/cve"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
)

func cvePulse(st pulse.Status, fs ...cve.Finding) pulse.Pulse {
	return pulse.Pulse{Status: st, CVE: pulse.CVECheck{State: pulse.CVEOK, ListTime: time.Unix(1, 0), Findings: fs}}
}

func finding(id string, sev cve.Severity) cve.Finding {
	return cve.Finding{ID: id, Component: cve.ComponentKubernetes, Severity: sev,
		Current: []cve.VersionCount{{Version: "1.31.2", Nodes: 3}, {Version: "1.31.2"}}, Fixed: []string{"1.31.5", "1.32.1"}}
}

func openCVE(t *testing.T, id string, n pushproto.Notice) pushproto.CVEDetails {
	t.Helper()
	plain, err := pushproto.OpenNotice(testKeys.Detail, id, "cve", n.D)
	if err != nil {
		t.Fatal(err)
	}
	var d pushproto.CVEDetails
	if err := json.Unmarshal(plain, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Verhalten: Nur mit Ergebnis (CVEOK) macht der Agent eine Aussage zu cve.
func TestCVENoticesOnlyWhenOK(t *testing.T) {
	for _, st := range []pulse.CVEState{0, pulse.CVENoPush, pulse.CVEPending} {
		_, ok, err := cveNotices(nil).Build(pulse.Pulse{CVE: pulse.CVECheck{State: st, Findings: []cve.Finding{finding("CVE-1", cve.High)}}}, testKeys, "x")
		if ok || err != nil {
			t.Fatalf("state %d: ok=%v err=%v", st, ok, err)
		}
	}
}

// Verhalten: Höchste Stufe zuerst, zurückgezogene nach den offenen, dann nach Nummer.
func TestCVENoticesOrderAndCap(t *testing.T) {
	w := finding("CVE-0", cve.Critical)
	w.Withdrawn = true
	p := cvePulse(pulse.StatusGreen, finding("CVE-3", cve.Medium), w, finding("CVE-2", cve.High), finding("CVE-1", cve.High), finding("CVE-4", cve.Critical))
	list, ok, err := cveNotices(nil).Build(p, testKeys, "x")
	if err != nil || !ok || cveNotices(nil).Kind != "cve" {
		t.Fatalf("%v %v", ok, err)
	}
	want := []string{"CVE-4", "CVE-1", "CVE-2", "CVE-3", "CVE-0"}
	if len(list) != len(want) {
		t.Fatalf("len = %d", len(list))
	}
	for i, id := range want {
		if list[i].Tag != pushproto.NoticeTag(testKeys.Detail, "cve", id) {
			t.Fatalf("pos %d is not %s", i, id)
		}
	}
	if !list[4].Withdrawn || list[0].Withdrawn {
		t.Fatal("withdrawn flags wrong")
	}
}

// Verhalten: Gibt es mehr Funde als MaxNoticesPerKind, fallen ganze Stufen von
// unten weg (zuerst die zurückgezogenen, dann niedrig, mittel …), nie ein Teil
// einer Stufe: Ein abgeschnittener Fund einer gemeldeten Stufe läse der Relay
// als „behoben“. Passt schon die höchste Stufe allein nicht, fehlt die Art
// (keine Aussage).
func TestCVENoticesCapDropsWholeLevels(t *testing.T) {
	gen := func(prefix string, n int, sev cve.Severity, withdrawn bool) []cve.Finding {
		var fs []cve.Finding
		for i := 0; i < n; i++ {
			f := finding(fmt.Sprintf("CVE-%s-%03d", prefix, i), sev)
			f.Withdrawn = withdrawn
			fs = append(fs, f)
		}
		return fs
	}
	levels := func(list []pushproto.Notice) map[string]int {
		m := map[string]int{}
		for _, n := range list {
			if n.Withdrawn {
				m["withdrawn"]++
			} else {
				m[n.Level]++
			}
		}
		return m
	}
	// 10 kritisch + 30 hoch + 30 mittel + 5 zurückgezogen = 75 > 64:
	// mittel und die zurückgezogenen fallen ganz weg, 40 bleiben.
	var fs []cve.Finding
	fs = append(fs, gen("c", 10, cve.Critical, false)...)
	fs = append(fs, gen("h", 30, cve.High, false)...)
	fs = append(fs, gen("m", 30, cve.Medium, false)...)
	fs = append(fs, gen("w", 5, cve.High, true)...)
	list, ok, err := cveNotices(nil).Build(cvePulse(pulse.StatusGreen, fs...), testKeys, "x")
	if !ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if got := levels(list); len(list) != 40 || got["critical"] != 10 || got["high"] != 30 || got["medium"] != 0 || got["withdrawn"] != 0 {
		t.Fatalf("kept %d: %v", len(list), got)
	}
	// Genau 64 passen ganz.
	list, ok, _ = cveNotices(nil).Build(cvePulse(pulse.StatusGreen, gen("l", pushproto.MaxNoticesPerKind, cve.Low, false)...), testKeys, "x")
	if !ok || len(list) != pushproto.MaxNoticesPerKind {
		t.Fatalf("64 lows: ok=%v len=%d", ok, len(list))
	}
	// Schon die höchste Stufe allein ist zu groß: keine Aussage.
	list, ok, err = cveNotices(nil).Build(cvePulse(pulse.StatusGreen, append(gen("c", 65, cve.Critical, false), gen("l", 3, cve.Low, false)...)...), testKeys, "x")
	if ok || err != nil || list != nil {
		t.Fatalf("highest level alone too large: ok=%v err=%v len=%d", ok, err, len(list))
	}
}

// Verhalten: Der Kurztext nennt Stufe, Bestand als „Version×Knoten“ und Behebungen.
func TestCVENoticeDetails(t *testing.T) {
	list, _, _ := cveNotices(nil).Build(cvePulse(pulse.StatusGreen, finding("CVE-1", cve.High)), testKeys, "cid")
	d := openCVE(t, "cid", list[0])
	if d.ID != "CVE-1" || d.Severity != "high" || d.Component != "kubernetes" || d.Current != "1.31.2×3,1.31.2" || d.Fixed != "1.31.5,1.32.1" {
		t.Fatalf("details = %+v", d)
	}
	if list[0].Level != "high" {
		t.Fatalf("level = %q", list[0].Level)
	}
}

// Verhalten: Lässt sich ein Fund nicht darstellen (unbekannte Stufe), fehlt die
// ganze Art; sonst würde der Relay „nichts offen“ lesen und fälschlich Entwarnung geben.
func TestCVENoticesUnknownLevelOmitsKind(t *testing.T) {
	bad := finding("CVE-9", cve.Severity("bogus"))
	for name, fs := range map[string][]cve.Finding{
		"only bad": {bad}, "good and bad": {finding("CVE-1", cve.High), bad},
	} {
		list, ok, err := cveNotices(nil).Build(cvePulse(pulse.StatusGreen, fs...), testKeys, "x")
		if ok || err != nil || list != nil {
			t.Fatalf("%s: ok=%v list=%v err=%v", name, ok, list, err)
		}
	}
}

// Verhalten: Schlägt das Verschlüsseln eines Funds fehl, fehlt die ganze Art.
func TestCVENoticesSealFailureOmitsKind(t *testing.T) {
	good := finding("CVE-1", cve.High)
	old := sealCVE
	sealCVE = func([32]byte, string, pushproto.CVEDetails) (string, error) { return "", fmt.Errorf("boom") }
	defer func() { sealCVE = old }()
	list, ok, err := cveNotices(nil).Build(cvePulse(pulse.StatusGreen, good, finding("CVE-2", cve.Low)), testKeys, "x")
	if ok || err != nil || list != nil {
		t.Fatalf("ok=%v list=%v err=%v", ok, list, err)
	}
}

// Verhalten: Der Fingerabdruck fasst alle Quellen zusammen; ändert sich nur der
// Fund der zweiten Quelle, ändert er sich trotzdem.
func TestFingerprintCoversAllSources(t *testing.T) {
	second := 0
	src := func(kind string, n *int) NoticeSource {
		return NoticeSource{
			Kind: kind,
			Build: func(pulse.Pulse, pushproto.Keys, string) ([]pushproto.Notice, bool, error) {
				return nil, true, nil
			},
			Fingerprint: func(pulse.Pulse, pushproto.Keys) (string, bool) { return fmt.Sprintf("v%d", *n), true },
		}
	}
	first := 1
	r := NewReporter(ReporterConfig{ClusterID: "x", Keys: testKeys, Notices: []NoticeSource{src("zeta", &second), src("alpha", &first)}})
	a := r.fingerprint(pulse.Pulse{})
	if want := "alpha=v1;zeta=v0;"; a != want {
		t.Fatalf("fingerprint = %q, want %q (sorted by kind)", a, want)
	}
	second = 5
	if b := r.fingerprint(pulse.Pulse{}); b == a {
		t.Fatalf("change in second source did not change the fingerprint: %q", b)
	}
	// Quelle ohne Aussage (ok=false) fehlt im Fingerabdruck.
	r2 := NewReporter(ReporterConfig{ClusterID: "x", Keys: testKeys, Notices: []NoticeSource{{
		Kind:        "alpha",
		Fingerprint: func(pulse.Pulse, pushproto.Keys) (string, bool) { return "", false },
	}}})
	if got := r2.fingerprint(pulse.Pulse{}); got != "" {
		t.Fatalf("fingerprint = %q, want empty", got)
	}
}

var certNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func certAt(fp string, days float64) certs.Cert {
	return certs.Cert{
		Fingerprint: fp, Subject: "CN-" + fp,
		NotAfter: certNow.Add(time.Duration(days * 24 * float64(time.Hour))),
		Sources:  []certs.Source{{Kind: certs.KindAPIServer, Name: "kube-apiserver"}, {Kind: certs.KindKubelet, Name: "n1"}},
	}
}

func certPulse(complete bool, withdrawn []string, cs ...certs.Cert) pulse.Pulse {
	return pulse.Pulse{Certs: pulse.CertCheck{Complete: complete, Certs: cs, Withdrawn: withdrawn}}
}

func certPulseR(renewed, withdrawn []string, cs ...certs.Cert) pulse.Pulse {
	return pulse.Pulse{Certs: pulse.CertCheck{Complete: true, Certs: cs, Withdrawn: withdrawn, Renewed: renewed}}
}

func fixedNow(t time.Time) func() time.Time { return func() time.Time { return t } }

// Verhalten: Ohne fertige Prüfung macht der Agent keine Aussage zu cert.
func TestCertNoticesNeedCompleteCheck(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	if src.Kind != "cert" {
		t.Fatalf("kind %q", src.Kind)
	}
	p := certPulse(false, nil, certAt("a", 3))
	if list, ok, err := src.Build(p, testKeys, "x"); ok || err != nil || list != nil {
		t.Fatalf("ok=%v err=%v len=%d", ok, err, len(list))
	}
	if _, ok := src.Fingerprint(p, testKeys); ok {
		t.Fatal("fingerprint must have no statement")
	}
}

// Verhalten: Erst ab 30 Tagen wird gemeldet; alles andere ist ein leerer Stand.
func TestCertNoticesLevels(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	list, ok, err := src.Build(certPulse(true, nil, certAt("far", 40)), testKeys, "x")
	if !ok || err != nil || len(list) != 0 {
		t.Fatalf("40 days: ok=%v err=%v len=%d", ok, err, len(list))
	}
	list, ok, _ = src.Build(certPulse(true, nil, certAt("soon", 5)), testKeys, "cid")
	if !ok || len(list) != 1 || list[0].Level != "d7" || list[0].Withdrawn {
		t.Fatalf("5 days: ok=%v %+v", ok, list)
	}
	if list[0].Tag != pushproto.NoticeTag(testKeys.Detail, "cert", "soon") {
		t.Fatal("tag does not come from the fingerprint")
	}
	plain, err := pushproto.OpenNotice(testKeys.Detail, "cid", "cert", list[0].D)
	if err != nil {
		t.Fatal(err)
	}
	var d pushproto.CertDetails
	if err := json.Unmarshal(plain, &d); err != nil {
		t.Fatal(err)
	}
	if d != (pushproto.CertDetails{Kind: "apiserver", Name: "kube-apiserver", CN: "CN-soon", NotAfter: "2026-12-25"}) {
		t.Fatalf("details %+v", d)
	}
}

// Verhalten: Die Reihenfolge ist höchste Stufe, dann früherer Ablauf; zurückgezogene zuletzt.
func TestCertNoticesOrder(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	p := certPulse(true, []string{"w2", "w1"}, certAt("b", 20), certAt("a", 20), certAt("x", -1), certAt("c", 3), certAt("far", 90))
	list, ok, _ := src.Build(p, testKeys, "x")
	want := []string{"x", "c", "a", "b", "w1", "w2"}
	if !ok || len(list) != len(want) {
		t.Fatalf("ok=%v len=%d", ok, len(list))
	}
	for i, fp := range want {
		if list[i].Tag != pushproto.NoticeTag(testKeys.Detail, "cert", fp) {
			t.Fatalf("position %d is not %s", i, fp)
		}
	}
	if list[0].Level != "expired" || !list[4].Withdrawn || list[4].Level != "" || list[4].D != "" {
		t.Fatalf("levels/withdrawn: %+v %+v", list[0], list[4])
	}
}

// Verhalten: Ein Stufenwechsel allein durch Zeitablauf ergibt einen neuen Fingerabdruck.
func TestCertFingerprintChangesWithTime(t *testing.T) {
	now := certNow
	src := certNotices(nil, func() time.Time { return now })
	p := certPulse(true, nil, certAt("a", 8))
	fp1, ok := src.Fingerprint(p, testKeys)
	if !ok {
		t.Fatal("no statement")
	}
	if fp2, _ := src.Fingerprint(p, testKeys); fp2 != fp1 {
		t.Fatal("fingerprint not stable")
	}
	now = certNow.Add(25 * time.Hour)
	fp3, _ := src.Fingerprint(p, testKeys)
	if fp3 == fp1 {
		t.Fatal("level d30 -> d7 by time must change the fingerprint")
	}
	list, _, _ := src.Build(p, testKeys, "x")
	if list[0].Level != "d7" {
		t.Fatalf("level %q", list[0].Level)
	}
}

// Verhalten: Zurückgezogene stehen genau in einem Bericht (Fingerabdruck wechselt hin und zurück).
func TestCertWithdrawnOnlyInOneReport(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	open, _ := src.Fingerprint(certPulse(true, nil, certAt("a", 3)), testKeys)
	gone, _ := src.Fingerprint(certPulse(true, []string{"a"}), testKeys)
	after, _ := src.Fingerprint(certPulse(true, nil), testKeys)
	if open == gone || gone == after {
		t.Fatalf("fingerprints %q %q %q", open, gone, after)
	}
	list, ok, _ := src.Build(certPulse(true, []string{"a"}), testKeys, "x")
	if !ok || len(list) != 1 || !list[0].Withdrawn || list[0].Level != "" {
		t.Fatalf("withdrawn: ok=%v %+v", ok, list)
	}
}

// Verhalten (Ruling H): Über 64 Hinweise wird glatt gekürzt, offene zuerst; ein
// abgeschnittener Eintrag ist harmlos (still), also immer eine Aussage.
func TestCertNoticesTruncatePlainlyOpenFirst(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	var wd []string
	for i := 0; i < 20; i++ {
		wd = append(wd, fmt.Sprintf("w%02d", i))
	}
	var cs []certs.Cert
	for i := 0; i < 50; i++ {
		cs = append(cs, certAt(fmt.Sprintf("a%02d", i), 3))
	}
	list, ok, err := src.Build(certPulse(true, wd, cs...), testKeys, "x")
	if !ok || err != nil || len(list) != 64 {
		t.Fatalf("50 open + 20 withdrawn: ok=%v err=%v len=%d", ok, err, len(list))
	}
	for i, n := range list {
		if (i < 50) == n.Withdrawn {
			t.Fatalf("position %d: open first, then withdrawn: %+v", i, n)
		}
	}
	// 70 offene: auf 64 gekürzt, nicht „keine Aussage“, früheste Abläufe zuerst
	cs = nil
	for i := 0; i < 70; i++ {
		cs = append(cs, certAt(fmt.Sprintf("e%02d", i), -1))
	}
	list, ok, err = src.Build(certPulse(true, nil, cs...), testKeys, "x")
	if !ok || err != nil || len(list) != 64 {
		t.Fatalf("70 open: ok=%v err=%v len=%d", ok, err, len(list))
	}
	if _, fok := src.Fingerprint(certPulse(true, nil, cs...), testKeys); !fok {
		t.Fatal("fingerprint must state too")
	}
}

// Verhalten (Ruling H): Erneuerte gehen nur mit Tag und Flag raus, nach den
// offenen, vor den zurückgezogenen; der Fingerabdruck deckt sie ab.
func TestCertNoticesRenewed(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	p := certPulseR([]string{"r2", "r1"}, []string{"w1"}, certAt("a", 3))
	list, ok, _ := src.Build(p, testKeys, "x")
	want := []string{"a", "r1", "r2", "w1"}
	if !ok || len(list) != len(want) {
		t.Fatalf("ok=%v len=%d", ok, len(list))
	}
	for i, fp := range want {
		if list[i].Tag != pushproto.NoticeTag(testKeys.Detail, "cert", fp) {
			t.Fatalf("position %d is not %s", i, fp)
		}
	}
	if r := list[1]; !r.Renewed || r.Withdrawn || r.Level != "" || r.D != "" {
		t.Fatalf("renewed entry: %+v", r)
	}
	if list[0].Renewed || list[3].Renewed {
		t.Fatal("only the renewed entries carry the flag")
	}
	none, _ := src.Fingerprint(certPulse(true, nil, certAt("a", 3)), testKeys)
	with, _ := src.Fingerprint(certPulseR([]string{"r1"}, nil, certAt("a", 3)), testKeys)
	if none == with {
		t.Fatal("renewed must change the fingerprint")
	}
}

// Verhalten: Steht ein Fingerabdruck zugleich offen und zurückgezogen oder
// erneuert, zählt er einmal und offen.
func TestCertNoticesOverlapOpenWins(t *testing.T) {
	src := certNotices(nil, fixedNow(certNow))
	list, ok, _ := src.Build(certPulseR([]string{"a"}, []string{"a"}, certAt("a", 3)), testKeys, "x")
	if !ok || len(list) != 1 || list[0].Withdrawn || list[0].Renewed || list[0].Level != "d7" {
		t.Fatalf("ok=%v %+v", ok, list)
	}
	// erneuert und zurückgezogen zugleich: einmal, als erneuert
	list, _, _ = src.Build(certPulseR([]string{"b"}, []string{"b"}), testKeys, "x")
	if len(list) != 1 || !list[0].Renewed || list[0].Withdrawn {
		t.Fatalf("%+v", list)
	}
}

// Verhalten: Ein Seal-Fehler lässt die Art weg.
func TestCertNoticesSealFailureOmitsKind(t *testing.T) {
	old := sealCert
	defer func() { sealCert = old }()
	sealCert = func([32]byte, string, pushproto.CertDetails) (string, error) { return "", fmt.Errorf("boom") }
	list, ok, err := certNotices(nil, fixedNow(certNow)).Build(certPulse(true, nil, certAt("a", 3)), testKeys, "x")
	if ok || err != nil || list != nil {
		t.Fatalf("ok=%v err=%v len=%d", ok, err, len(list))
	}
}

var nodeNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func lostNode(name string, ago time.Duration, ready bool, notReadyFor time.Duration) pulse.LostNode {
	return pulse.LostNode{Name: name, Created: nodeNow.Add(-72 * time.Hour), At: nodeNow.Add(-ago), WasReady: ready, NotReadyFor: notReadyFor}
}

func nodePulse(synced bool, open, withdrawn []pulse.LostNode) pulse.Pulse {
	return pulse.Pulse{NodesSynced: synced, LostNodes: open, LostWithdrawn: withdrawn}
}

func openNode(t *testing.T, cid string, n pushproto.Notice) pushproto.NodeDetails {
	t.Helper()
	plain, err := pushproto.OpenNotice(testKeys.Detail, cid, "node", n.D)
	if err != nil {
		t.Fatal(err)
	}
	var d pushproto.NodeDetails
	if err := json.Unmarshal(plain, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Verhalten: Ohne Vergleichsbasis (erste Runde, Watch nicht synchron) macht der
// Agent keine Aussage zu node: die Art fehlt im Bericht und im Fingerabdruck.
func TestNodeNoticesNeedBase(t *testing.T) {
	src := nodeNotices(nil)
	if src.Kind != "node" {
		t.Fatalf("kind %q", src.Kind)
	}
	p := nodePulse(false, []pulse.LostNode{lostNode("n1", time.Hour, true, 0)}, nil)
	if list, ok, err := src.Build(p, testKeys, "x"); ok || err != nil || list != nil {
		t.Fatalf("ok=%v err=%v len=%d", ok, err, len(list))
	}
	if _, ok := src.Fingerprint(p, testKeys); ok {
		t.Fatal("fingerprint must have no statement")
	}
	// Mit Basis und nichts verloren: leere Liste („nichts offen“), nicht „keine Aussage“.
	list, ok, err := src.Build(nodePulse(true, nil, nil), testKeys, "x")
	if !ok || err != nil || len(list) != 0 {
		t.Fatalf("synced, none lost: ok=%v err=%v len=%d", ok, err, len(list))
	}
	// Über den Reporter: ohne Basis fehlt die Art im Bericht.
	r := NewReporter(ReporterConfig{ClusterID: "x", Keys: testKeys, Notices: []NoticeSource{src}})
	if got := r.buildNotices(p); got != nil {
		t.Fatalf("notices = %v", got)
	}
}

// Verhalten: Ein verlorener Node ergibt einen Hinweis der Stufe lost mit Tag aus
// Name und Anlagezeit und einem Kurztext (Name, Zeit, Zustand, Minuten).
func TestNodeNoticeLostWithDetails(t *testing.T) {
	src := nodeNotices(nil)
	lost := lostNode("node-3", 30*time.Minute, false, 12*time.Minute)
	list, ok, err := src.Build(nodePulse(true, []pulse.LostNode{lost}, nil), testKeys, "cl")
	if !ok || err != nil || len(list) != 1 {
		t.Fatalf("ok=%v err=%v %+v", ok, err, list)
	}
	n := list[0]
	wantTag := pushproto.NoticeTag(testKeys.Detail, "node", "node-3:"+lost.Created.UTC().Format(time.RFC3339))
	if n.Tag != wantTag || n.Level != "lost" || n.Withdrawn || n.Renewed || n.D == "" || len(n.D) > pushproto.MaxNoticeBlob {
		t.Fatalf("notice = %+v (want tag %s)", n, wantTag)
	}
	d := openNode(t, "cl", n)
	want := pushproto.NodeDetails{Name: "node-3", At: lost.At.UTC().Format(time.RFC3339), State: "notready", Minutes: 12, Unplanned: true}
	if d != want {
		t.Fatalf("details = %+v, want %+v", d, want)
	}
	// war bereit: State ready, 0 Minuten
	list, _, _ = src.Build(nodePulse(true, []pulse.LostNode{lostNode("n", time.Hour, true, 0)}, nil), testKeys, "cl")
	if d := openNode(t, "cl", list[0]); d.State != "ready" || d.Minutes != 0 || !d.Unplanned {
		t.Fatalf("ready details = %+v", d)
	}
}

// Verhalten: Nach 24 h (LostWithdrawn) geht derselbe Tag als withdrawn raus, ohne
// Stufe und Kurztext; er steht nach den offenen.
func TestNodeNoticeWithdrawnAfterOpen(t *testing.T) {
	src := nodeNotices(nil)
	old := lostNode("old", 30*time.Hour, true, 0)
	cur := lostNode("cur", time.Hour, true, 0)
	list, ok, _ := src.Build(nodePulse(true, []pulse.LostNode{cur}, []pulse.LostNode{old}), testKeys, "x")
	if !ok || len(list) != 2 {
		t.Fatalf("ok=%v %+v", ok, list)
	}
	if list[0].Withdrawn || !list[1].Withdrawn || list[1].Level != "" || list[1].D != "" {
		t.Fatalf("order/flags: %+v", list)
	}
	if list[1].Tag != pushproto.NoticeTag(testKeys.Detail, "node", "old:"+old.Created.UTC().Format(time.RFC3339)) {
		t.Fatal("withdrawn tag differs from the open tag")
	}
	// Fingerabdruck wechselt offen -> zurückgezogen
	a, _ := src.Fingerprint(nodePulse(true, []pulse.LostNode{old}, nil), testKeys)
	b, _ := src.Fingerprint(nodePulse(true, nil, []pulse.LostNode{old}), testKeys)
	if a == b {
		t.Fatal("withdrawing must change the fingerprint")
	}
}

// Verhalten: Offene zuerst, neueste zuerst; höchstens 64, glatt gekürzt.
func TestNodeNoticesOrderAndCap(t *testing.T) {
	src := nodeNotices(nil)
	a := lostNode("a", 3*time.Hour, true, 0)
	b := lostNode("b", time.Hour, true, 0)
	list, _, _ := src.Build(nodePulse(true, []pulse.LostNode{a, b}, nil), testKeys, "x")
	tag := func(n pulse.LostNode) string {
		return pushproto.NoticeTag(testKeys.Detail, "node", n.Name+":"+n.Created.UTC().Format(time.RFC3339))
	}
	if list[0].Tag != tag(b) || list[1].Tag != tag(a) {
		t.Fatalf("newest first: %+v", list)
	}
	var open, wd []pulse.LostNode
	for i := 0; i < 50; i++ {
		open = append(open, lostNode(fmt.Sprintf("o%02d", i), time.Duration(i+1)*time.Minute, true, 0))
	}
	for i := 0; i < 30; i++ {
		wd = append(wd, lostNode(fmt.Sprintf("w%02d", i), 25*time.Hour, true, 0))
	}
	list, ok, err := src.Build(nodePulse(true, open, wd), testKeys, "x")
	if !ok || err != nil || len(list) != pushproto.MaxNoticesPerKind {
		t.Fatalf("ok=%v err=%v len=%d", ok, err, len(list))
	}
	for i, n := range list {
		if (i < 50) == n.Withdrawn {
			t.Fatalf("position %d: open first, then withdrawn", i)
		}
	}
}

// Verhalten: Namen werden gesäubert (Steuerzeichen, ungültiges UTF-8) und
// gekürzt; der Blob bleibt höchstens 256 Zeichen lang.
func TestNodeNoticeSanitisesAndTruncatesName(t *testing.T) {
	src := nodeNotices(nil)
	weird := "no\x00de\n-\xff" + strings.Repeat("ä", 300)
	list, ok, err := src.Build(nodePulse(true, []pulse.LostNode{lostNode(weird, time.Hour, true, 0)}, nil), testKeys, "cl")
	if !ok || err != nil || len(list) != 1 || len(list[0].D) > pushproto.MaxNoticeBlob {
		t.Fatalf("ok=%v err=%v %+v", ok, err, list)
	}
	d := openNode(t, "cl", list[0])
	if !strings.HasPrefix(d.Name, "node-ä") || strings.ContainsAny(d.Name, "\x00\n\xff") {
		t.Fatalf("name = %q", d.Name)
	}
}

// Verhalten: Ein Seal-Fehler lässt die Art weg (keine Aussage), nie eine kürzere Liste.
func TestNodeNoticesSealFailureOmitsKind(t *testing.T) {
	old := sealNode
	defer func() { sealNode = old }()
	sealNode = func([32]byte, string, pushproto.NodeDetails) (string, error) { return "", fmt.Errorf("boom") }
	list, ok, err := nodeNotices(nil).Build(nodePulse(true, []pulse.LostNode{lostNode("a", time.Hour, true, 0)}, nil), testKeys, "x")
	if ok || err != nil || list != nil {
		t.Fatalf("ok=%v err=%v len=%d", ok, err, len(list))
	}
}

// Verhalten: Der Standard-Reporter hat die Quelle node; die erste Runde ohne
// Basis schickt keine Art node, mit Basis und einem Verlust genau einen Hinweis.
func TestReporterDefaultHasNodeSource(t *testing.T) {
	r := NewReporter(ReporterConfig{ClusterID: "x", Keys: testKeys})
	if got := r.buildNotices(nodePulse(false, []pulse.LostNode{lostNode("a", time.Hour, true, 0)}, nil)); got["node"] != nil {
		t.Fatalf("first round: %v", got)
	}
	got := r.buildNotices(nodePulse(true, []pulse.LostNode{lostNode("a", time.Hour, true, 0)}, nil))
	if len(got["node"]) != 1 {
		t.Fatalf("with base: %v", got)
	}
}

// Verhalten: Der Tag hängt nicht von der Zeitzone der Anlagezeit ab
// (metav1.Time liefert Local, andere Quellen UTC).
func TestNodeTagIgnoresTimeZone(t *testing.T) {
	src := nodeNotices(nil)
	utc := lostNode("n", time.Hour, true, 0)
	loc := utc
	loc.Created = utc.Created.In(time.FixedZone("X", 5*3600+1800))
	a, _, _ := src.Build(nodePulse(true, []pulse.LostNode{utc}, nil), testKeys, "x")
	b, _, _ := src.Build(nodePulse(true, []pulse.LostNode{loc}, nil), testKeys, "x")
	if a[0].Tag != b[0].Tag {
		t.Fatal("tag differs between zones")
	}
	fa, _ := src.Fingerprint(nodePulse(true, []pulse.LostNode{utc}, nil), testKeys)
	fb, _ := src.Fingerprint(nodePulse(true, []pulse.LostNode{loc}, nil), testKeys)
	if fa != fb {
		t.Fatal("fingerprint differs between zones")
	}
}
