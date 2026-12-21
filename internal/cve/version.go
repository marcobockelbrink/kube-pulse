package cve

import (
	"strconv"
	"strings"
)

type semver struct {
	maj, min, patch int
	pre             string // only alpha/beta/rc pre-releases are kept
	managed         bool
}

func (s semver) core() string {
	return strconv.Itoa(s.maj) + "." + strconv.Itoa(s.min) + "." + strconv.Itoa(s.patch)
}

// String is the normalized form: core plus pre-release, no vendor suffix.
func (s semver) String() string {
	if s.pre != "" {
		return s.core() + "-" + s.pre
	}
	return s.core()
}

func isPreRelease(s string) bool {
	for _, p := range []string{"alpha", "beta", "rc"} {
		if s == p || strings.HasPrefix(s, p+".") || strings.HasPrefix(s, p+"-") {
			return true
		}
	}
	return false
}

func parse(raw string) (semver, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	var v semver
	build := false
	if i := strings.Index(s, "+"); i >= 0 {
		build = true
		s = s[:i]
	}
	rest := ""
	if i := strings.Index(s, "-"); i >= 0 {
		rest = s[i:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	nums := [3]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		nums[i] = n
	}
	v.maj, v.min, v.patch = nums[0], nums[1], nums[2]
	// A "+" build suffix (e.g. +k3s1) marks a vendor build and is never part
	// of the version. Other "-" suffixes (-gke.N, -eks-...) are vendor builds too.
	v.managed = build
	switch {
	case rest == "":
	case isPreRelease(rest[1:]):
		v.pre = rest[1:]
	default:
		v.managed = true
	}
	return v, true
}

// CoreVersion extracts major.minor.patch from a raw version string.
// managed is true for vendor builds (gke, eks, k3s, ...); alpha/beta/rc
// pre-releases are not managed.
func CoreVersion(raw string) (core string, managed bool, ok bool) {
	v, ok := parse(raw)
	if !ok {
		return "", false, false
	}
	return v.core(), v.managed, true
}

// compareVersions compares two version strings per semver precedence
// (pre-releases sort before the release). Unparseable input sorts first.
func compareVersions(a, b string) int {
	va, oka := parse(a)
	vb, okb := parse(b)
	switch {
	case !oka && !okb:
		return 0
	case !oka:
		return -1
	case !okb:
		return 1
	}
	return cmpSemver(va, vb)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func cmpSemver(a, b semver) int {
	for _, c := range [3]int{cmpInt(a.maj, b.maj), cmpInt(a.min, b.min), cmpInt(a.patch, b.patch)} {
		if c != 0 {
			return c
		}
	}
	switch {
	case a.pre == b.pre:
		return 0
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	}
	pa, pb := strings.Split(a.pre, "."), strings.Split(b.pre, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, ea := strconv.Atoi(pa[i])
		nb, eb := strconv.Atoi(pb[i])
		var c int
		switch {
		case ea == nil && eb == nil:
			c = cmpInt(na, nb)
		case ea == nil:
			c = -1 // numeric identifiers sort before alphanumeric
		case eb == nil:
			c = 1
		default:
			c = strings.Compare(pa[i], pb[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmpInt(len(pa), len(pb))
}
