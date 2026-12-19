package cve

import "testing"

func TestFromVector(t *testing.T) {
	cases := []struct {
		vec   string
		score float64
		ok    bool
	}{
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 9.8, true},
		{"CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:C/C:H/I:H/A:H", 9.9, true},
		{"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:N/A:N", 5.5, true},
		{"CVSS:3.0/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:N", 0, true},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H/E:P/RL:O/RC:C", 9.8, true},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H/AV:L", 0, false},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U", 0, false},
		{"CVSS:2.0/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 0, false},
		{"CVSS:3.1/AV:X/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 0, false},
		{"garbage", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		score, ok := FromVector(c.vec)
		if ok != c.ok || score != c.score {
			t.Errorf("FromVector(%q) = (%v,%v), want (%v,%v)", c.vec, score, ok, c.score, c.ok)
		}
	}
}

func TestFromCVSS(t *testing.T) {
	cases := map[float64]Severity{9.8: Critical, 9.0: Critical, 8.9: High, 7.0: High, 6.9: Medium, 4.0: Medium, 3.9: Low, 0: Low}
	for s, want := range cases {
		if got := FromCVSS(s); got != want {
			t.Errorf("FromCVSS(%v) = %q, want %q", s, got, want)
		}
	}
	if Low.Rank() != 1 || Critical.Rank() != 4 || Severity("x").Rank() != 0 {
		t.Error("Rank mismatch")
	}
}
