package cve

import "testing"

func TestCoreVersion(t *testing.T) {
	cases := []struct {
		in      string
		core    string
		managed bool
		ok      bool
	}{
		{"v1.31.4", "1.31.4", false, true},
		{"v1.31.4-gke.1234", "1.31.4", true, true},
		{"v1.30.2+k3s1", "1.30.2", true, true},
		{"1.29.0-eks-abcdef", "1.29.0", true, true},
		{"v1.32.0-rc.1", "1.32.0", false, true},
		{"v1.32.0-rc.1+k3s1", "1.32.0", true, true},
		{"latest", "", false, false},
		{"", "", false, false},
		{"v1.31", "", false, false},
	}
	for _, c := range cases {
		core, managed, ok := CoreVersion(c.in)
		if core != c.core || managed != c.managed || ok != c.ok {
			t.Errorf("CoreVersion(%q) = (%q,%v,%v), want (%q,%v,%v)", c.in, core, managed, ok, c.core, c.managed, c.ok)
		}
	}
}

func TestCompareVersionPrerelease(t *testing.T) {
	ordered := []string{"1.31.9", "1.32.0-alpha.0", "1.32.0-alpha.1", "1.32.0-beta.0", "1.32.0-rc.1", "1.32.0-rc.2", "1.32.0", "1.32.1", "1.100.0"}
	for i := range ordered {
		for j := range ordered {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersions(ordered[i], ordered[j]); got != want {
				t.Errorf("compareVersions(%q,%q) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}

func TestParseBuildSuffixNotInVersion(t *testing.T) {
	v, ok := parse("v1.32.0-rc.1+k3s1")
	if !ok || v.String() != "1.32.0-rc.1" || !v.managed {
		t.Errorf("got %q managed=%v ok=%v", v.String(), v.managed, ok)
	}
}
