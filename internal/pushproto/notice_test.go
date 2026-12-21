package pushproto

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestNoticeTagStableAndKeyed(t *testing.T) {
	k := Derive(fixedPushKey()).Detail
	a := NoticeTag(k, "cve", "CVE-2025-1767")
	if len(a) != 32 {
		t.Fatalf("Tag %q hat %d Zeichen, want 32", a, len(a))
	}
	if _, err := hex.DecodeString(a); err != nil {
		t.Fatalf("Tag nicht hex: %v", err)
	}
	if b := NoticeTag(k, "cve", "CVE-2025-1767"); a != b {
		t.Errorf("Tag nicht stabil: %s != %s", a, b)
	}
	if NoticeTag(k, "cert", "CVE-2025-1767") == a {
		t.Error("andere Art ergibt denselben Tag")
	}
	if NoticeTag(k, "cve", "CVE-2025-1768") == a {
		t.Error("anderer Schlüssel ergibt denselben Tag")
	}
	var other [32]byte
	if NoticeTag(other, "cve", "CVE-2025-1767") == a {
		t.Error("anderer detail_key ergibt denselben Tag")
	}
}

func TestSealOpenNoticeRoundTrip(t *testing.T) {
	k := Derive(fixedPushKey()).Detail
	blob, err := SealNotice(k, "c1", "cve", []byte(`{"id":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenNotice(k, "c1", "cve", blob)
	if err != nil || string(got) != `{"id":"x"}` {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := SealNotice(k, "c1", "cve", []byte(strings.Repeat("a", 400))); err == nil {
		t.Error("zu langer Kurztext akzeptiert")
	}
}

func TestOpenNoticeWrongKindOrCluster(t *testing.T) {
	k := Derive(fixedPushKey()).Detail
	blob, err := SealNotice(k, "c1", "cve", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenNotice(k, "c1", "cert", blob); err == nil {
		t.Error("fremde Art (AAD) akzeptiert")
	}
	if _, err := OpenNotice(k, "c2", "cve", blob); err == nil {
		t.Error("fremder Cluster (AAD) akzeptiert")
	}
	// Ein Details-Blob darf nie als Hinweis aufgehen.
	db, _ := SealDetails(k, "c1", Details{})
	if _, err := OpenNotice(k, "c1", "cve", db); err == nil {
		t.Error("Details-Blob als Hinweis geöffnet")
	}
}

func TestSealCVEFitsLimit(t *testing.T) {
	k := Derive(fixedPushKey()).Detail
	var vs []string
	for i := 0; i < 50; i++ {
		vs = append(vs, fmt.Sprintf("1.31.%d×3", i))
	}
	long := strings.Join(vs, ",")
	d := CVEDetails{ID: "CVE-2025-1767", Component: "kubelet", Severity: "high", Current: long, Fixed: long}
	blob, err := SealCVE(k, "c1", d)
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) > MaxNoticeBlob {
		t.Fatalf("Blob %d > %d", len(blob), MaxNoticeBlob)
	}
	plain, err := OpenNotice(k, "c1", "cve", blob)
	if err != nil {
		t.Fatal(err)
	}
	var got CVEDetails
	if err := json.Unmarshal(plain, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != d.ID || got.Severity != "high" || got.Component != "kubelet" {
		t.Errorf("Kopfdaten verändert: %+v", got)
	}
	if !strings.HasPrefix(long, got.Current) {
		t.Errorf("Current %q ist kein Anfang des Originals", got.Current)
	}
	if strings.HasSuffix(got.Current, ",") {
		t.Errorf("Current endet mit Komma: %q", got.Current)
	}
	// Kurze Angaben bleiben unverändert.
	short := CVEDetails{ID: "CVE-1", Component: "api", Severity: "low", Current: "1.31.2×3", Fixed: "1.31.5"}
	b2, _ := SealCVE(k, "c1", short)
	p2, _ := OpenNotice(k, "c1", "cve", b2)
	var g2 CVEDetails
	_ = json.Unmarshal(p2, &g2)
	if g2 != short {
		t.Errorf("kurzer Text verändert: %+v", g2)
	}
	if _, err := SealCVE(k, "c1", CVEDetails{ID: strings.Repeat("x", 500)}); err == nil {
		t.Error("nicht kürzbarer Text akzeptiert")
	}
}

func TestStatusReportNoticesAbsentVsEmpty(t *testing.T) {
	var absent StatusReport
	if err := json.Unmarshal([]byte(`{"replica":"r","status":"green","time":"t"}`), &absent); err != nil {
		t.Fatal(err)
	}
	if absent.Notices != nil {
		t.Errorf("fehlendes notices = %v, want nil", absent.Notices)
	}
	var empty StatusReport
	if err := json.Unmarshal([]byte(`{"notices":{"cve":[]}}`), &empty); err != nil {
		t.Fatal(err)
	}
	l, ok := empty.Notices["cve"]
	if !ok || l == nil || len(l) != 0 {
		t.Errorf("cve = %#v, ok=%v, want vorhanden, nicht-nil, leer", l, ok)
	}
	// Gegenrichtung: leere Liste wird als [] geschrieben, fehlendes notices gar nicht.
	out, _ := json.Marshal(StatusReport{Notices: map[string][]Notice{"cve": {}}})
	if !strings.Contains(string(out), `"notices":{"cve":[]}`) {
		t.Errorf("Ausgabe %s", out)
	}
	out, _ = json.Marshal(StatusReport{})
	if strings.Contains(string(out), "notices") {
		t.Errorf("notices nicht weggelassen: %s", out)
	}
	n, _ := json.Marshal(Notice{Tag: "t", Level: "high", D: "d"})
	if string(n) != `{"tag":"t","level":"high","d":"d"}` {
		t.Errorf("Notice = %s", n)
	}
	n, _ = json.Marshal(Notice{Tag: "t", Level: "high", D: "d", Withdrawn: true})
	if !strings.Contains(string(n), `"withdrawn":true`) {
		t.Errorf("Notice = %s", n)
	}
}

func TestValidNoticeMin(t *testing.T) {
	for _, tc := range []struct {
		m    map[string]string
		want bool
	}{
		{nil, true},
		{map[string]string{}, true},
		{map[string]string{"cve": "high"}, true},
		{map[string]string{"cve": "low"}, true},
		{map[string]string{"cve": "d30"}, false},
		{map[string]string{"cert": "d30"}, true},
		{map[string]string{"cert": "high"}, false},
		{map[string]string{"foo": "high"}, false},
		{map[string]string{"cve": ""}, false},
		{map[string]string{"cve": "high", "foo": "x"}, false},
	} {
		if got := ValidNoticeMin(tc.m); got != tc.want {
			t.Errorf("ValidNoticeMin(%v) = %v, want %v", tc.m, got, tc.want)
		}
	}
}

func TestLevelRank(t *testing.T) {
	for _, tc := range []struct {
		kind, level string
		want        int
	}{
		{"cve", "low", 1}, {"cve", "medium", 2}, {"cve", "high", 3}, {"cve", "critical", 4},
		{"cve", "bogus", 0}, {"foo", "high", 0}, {"cve", "", 0},
	} {
		if got := LevelRank(tc.kind, tc.level); got != tc.want {
			t.Errorf("LevelRank(%s,%s) = %d, want %d", tc.kind, tc.level, got, tc.want)
		}
	}
}

func TestSubscriptionNoticeMinJSON(t *testing.T) {
	out, _ := json.Marshal(Subscription{})
	if strings.Contains(string(out), "notice_min") {
		t.Errorf("notice_min nicht weggelassen: %s", out)
	}
	var s Subscription
	if err := json.Unmarshal([]byte(`{"notice_min":{"cve":"high"}}`), &s); err != nil || s.NoticeMin["cve"] != "high" {
		t.Errorf("%+v %v", s, err)
	}
}

func TestNoticeMatchesVectors(t *testing.T) {
	v := loadVectors(t)
	dk := unhex32(t, v.DetailKey)
	n := v.Notice
	if n.Kind != "cve" || n.Key != "CVE-2025-1767" {
		t.Fatalf("Vektor: %+v", n)
	}
	if got := NoticeTag(dk, n.Kind, n.Key); got != n.Tag {
		t.Errorf("tag = %s, want %s", got, n.Tag)
	}
	plain, err := OpenNotice(dk, n.ClusterID, n.Kind, n.Blob)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != n.Plaintext {
		t.Errorf("plaintext = %s, want %s", plain, n.Plaintext)
	}
}
