package push

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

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
		_, _, ok, err := cveNotices(nil)(pulse.Pulse{CVE: pulse.CVECheck{State: st, Findings: []cve.Finding{finding("CVE-1", cve.High)}}}, testKeys, "x")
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
	kind, list, ok, err := cveNotices(nil)(p, testKeys, "x")
	if err != nil || !ok || kind != "cve" {
		t.Fatalf("%q %v %v", kind, ok, err)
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
	var many []cve.Finding
	for i := 0; i < 100; i++ {
		many = append(many, finding(fmt.Sprintf("CVE-%03d", i), cve.Low))
	}
	_, list, _, _ = cveNotices(nil)(cvePulse(pulse.StatusGreen, many...), testKeys, "x")
	if len(list) != pushproto.MaxNoticesPerKind {
		t.Fatalf("cap: %d", len(list))
	}
}

// Verhalten: Der Kurztext nennt Stufe, Bestand als „Version×Knoten“ und Behebungen.
func TestCVENoticeDetails(t *testing.T) {
	_, list, _, _ := cveNotices(nil)(cvePulse(pulse.StatusGreen, finding("CVE-1", cve.High)), testKeys, "cid")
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
		_, list, ok, err := cveNotices(nil)(cvePulse(pulse.StatusGreen, fs...), testKeys, "x")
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
	_, list, ok, err := cveNotices(nil)(cvePulse(pulse.StatusGreen, good, finding("CVE-2", cve.Low)), testKeys, "x")
	if ok || err != nil || list != nil {
		t.Fatalf("ok=%v list=%v err=%v", ok, list, err)
	}
}
