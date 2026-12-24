package k8srelease

import (
	"testing"
	"time"
)

// Verhalten: Zu einer Version nennt die Liste den neueren Patch und das Ende
// des Supports; Anbieter-Fassungen bekommen keinen Patch-Hinweis.
func TestLookup(t *testing.T) {
	l := List{Releases: []Release{
		{Release: "1.35", Latest: "1.35.12", EOL: "2027-02-28"},
		{Release: "1.3", Latest: "1.3.10", EOL: "2016-11-01"},
		{Release: "1.40", Latest: "1.40.1", EOL: "kaputt"},
	}}
	eol := time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC)
	for raw, want := range map[string]struct {
		info Info
		ok   bool
	}{
		"v1.35.6":             {Info{NewerPatch: "1.35.12", EOL: eol}, true},
		"v1.35.12":            {Info{EOL: eol}, true},
		"v1.35.13":            {Info{EOL: eol}, true}, // neuer als die Liste
		"v1.35.6-gke.1234000": {Info{EOL: eol, Managed: true}, true},
		"v1.35.6+k3s1":        {Info{EOL: eol, Managed: true}, true},
		"v1.35.12-rc.1":       {Info{NewerPatch: "1.35.12", EOL: eol}, true}, // Vorabversion
		"v1.36.0":             {Info{}, false},
		"v1.40.0":             {Info{}, false}, // Datum nicht lesbar
		"":                    {Info{}, false},
		"unknown":             {Info{}, false},
	} {
		got, ok := l.Lookup(raw)
		if got != want.info || ok != want.ok {
			t.Errorf("%q: %+v %v, want %+v %v", raw, got, ok, want.info, want.ok)
		}
	}
}

// Verhalten: Die Nebenversion kommt aus jeder lesbaren Fassung.
func TestMinor(t *testing.T) {
	for raw, want := range map[string]string{
		"v1.35.4": "1.35", "1.3.10": "1.3", "v1.35.4-gke.1200": "1.35", "v1.36.0-rc.1": "1.36", "": "", "unknown": "",
	} {
		if got, ok := Minor(raw); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", raw, got, ok, want)
		}
	}
}
