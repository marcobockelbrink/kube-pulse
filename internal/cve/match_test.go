package cve

import (
	"reflect"
	"testing"
)

func entry(id, comp string, sev Severity, rs ...Range) Entry {
	return Entry{ID: id, Component: comp, Severity: sev, Ranges: rs}
}

var kubeletFix = Range{Introduced: "1.31.0", Fixed: "1.31.6"}

func TestMatchKubeletBelowFix(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubelet", High, kubeletFix)}}
	got := Match(l, Versions{Kubelets: map[string]int{"v1.31.2": 3}})
	if len(got) != 1 {
		t.Fatalf("want 1 finding, got %d", len(got))
	}
	f := got[0]
	if !reflect.DeepEqual(f.Current, []VersionCount{{"1.31.2", 3}}) || !reflect.DeepEqual(f.Fixed, []string{"1.31.6"}) {
		t.Errorf("unexpected finding %+v", f)
	}
	if f.ID != "CVE-1" || f.Severity != High || f.Component != "kubelet" {
		t.Errorf("unexpected finding %+v", f)
	}
}

func TestMatchAfterUpgrade(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubelet", High, kubeletFix)}}
	if got := Match(l, Versions{Kubelets: map[string]int{"v1.31.6": 3}}); len(got) != 0 {
		t.Errorf("want none, got %+v", got)
	}
}

func TestMatchMixedKubelets(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubelet", High, kubeletFix)}}
	got := Match(l, Versions{Kubelets: map[string]int{"v1.31.2": 1, "v1.31.6": 2}})
	if len(got) != 1 || !reflect.DeepEqual(got[0].Current, []VersionCount{{"1.31.2", 1}}) {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchKubeProxyUsesKubelet(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kube-proxy", Medium, kubeletFix)}}
	got := Match(l, Versions{APIServer: "v1.31.2", Kubelets: map[string]int{"v1.31.2": 2}})
	if len(got) != 1 || !reflect.DeepEqual(got[0].Current, []VersionCount{{"1.31.2", 2}}) {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchKubernetesComponentChecksAll(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubernetes", High, kubeletFix)}}
	got := Match(l, Versions{APIServer: "v1.31.3", Kubelets: map[string]int{"v1.31.2": 2}})
	if len(got) != 1 {
		t.Fatalf("want 1, got %+v", got)
	}
	want := []VersionCount{{"1.31.2", 2}, {"1.31.3", 0}}
	if !reflect.DeepEqual(got[0].Current, want) {
		t.Errorf("Current = %+v, want %+v", got[0].Current, want)
	}
}

func TestMatchAPIServerOnly(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kube-apiserver", High, kubeletFix)}}
	got := Match(l, Versions{APIServer: "v1.31.3", Kubelets: map[string]int{"v1.31.2": 2}})
	if len(got) != 1 || !reflect.DeepEqual(got[0].Current, []VersionCount{{"1.31.3", 0}}) {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchManaged(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kube-apiserver", High, kubeletFix)}}
	got := Match(l, Versions{APIServer: "v1.31.4-gke.1234"})
	if len(got) != 1 || !got[0].Managed {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchUnparseableSkipped(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubelet", High, kubeletFix)}}
	if got := Match(l, Versions{APIServer: "x", Kubelets: map[string]int{"weird": 1}}); len(got) != 0 {
		t.Errorf("want none, got %+v", got)
	}
}

func TestMatchWithdrawnFlagged(t *testing.T) {
	e := entry("CVE-1", "kubelet", High, kubeletFix)
	e.Withdrawn = true
	got := Match(List{Entries: []Entry{e}}, Versions{Kubelets: map[string]int{"v1.31.2": 1}})
	if len(got) != 1 || !got[0].Withdrawn {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchMultipleRangesFixedPerMinor(t *testing.T) {
	e := entry("CVE-1", "kubelet", High,
		Range{Introduced: "1.30.0", Fixed: "1.30.9"},
		Range{Introduced: "1.31.0", Fixed: "1.31.6"})
	got := Match(List{Entries: []Entry{e}}, Versions{Kubelets: map[string]int{"v1.31.2": 1}})
	if len(got) != 1 || !reflect.DeepEqual(got[0].Fixed, []string{"1.31.6"}) {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchLastAffected(t *testing.T) {
	e := entry("CVE-1", "kubelet", High, Range{Introduced: "0", LastAffected: "1.32.3"})
	l := List{Entries: []Entry{e}}
	for v, want := range map[string]bool{"v1.20.0": true, "v1.32.3": true, "v1.32.4": false} {
		got := Match(l, Versions{Kubelets: map[string]int{v: 1}})
		if (len(got) == 1) != want {
			t.Errorf("%s: affected=%v, want %v", v, len(got) == 1, want)
		}
	}
	if got := Match(l, Versions{Kubelets: map[string]int{"v1.32.0": 1}}); len(got[0].Fixed) != 0 {
		t.Errorf("Fixed should be empty, got %v", got[0].Fixed)
	}
}

func TestMatchUnboundedRange(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubelet", Low, Range{Introduced: "1.0.0"})}}
	if got := Match(l, Versions{Kubelets: map[string]int{"v9.9.9": 1}}); len(got) != 1 {
		t.Errorf("unexpected %+v", got)
	}
}

func TestMatchPrerelease(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubelet", High, Range{Introduced: "1.32.0-alpha.0", Fixed: "1.32.0"})}}
	if got := Match(l, Versions{Kubelets: map[string]int{"v1.32.0-rc.1": 1}}); len(got) != 1 {
		t.Errorf("rc below fix should match, got %+v", got)
	}
}

func TestMatchSortedBySeverityThenID(t *testing.T) {
	l := List{Entries: []Entry{
		entry("CVE-B", "kubelet", Medium, kubeletFix),
		entry("CVE-C", "kubelet", Critical, kubeletFix),
		entry("CVE-A", "kubelet", Medium, kubeletFix),
	}}
	got := Match(l, Versions{Kubelets: map[string]int{"v1.31.2": 1}})
	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	if !reflect.DeepEqual(ids, []string{"CVE-C", "CVE-A", "CVE-B"}) {
		t.Errorf("order = %v", ids)
	}
}

func TestMatchCurrentDeterministicEqualVersions(t *testing.T) {
	l := List{Entries: []Entry{entry("CVE-1", "kubernetes", High, kubeletFix)}}
	want := []VersionCount{{"1.31.2", 0}, {"1.31.2", 2}}
	for i := 0; i < 50; i++ {
		got := Match(l, Versions{APIServer: "v1.31.2", Kubelets: map[string]int{"v1.31.2": 2}})
		if len(got) != 1 || !reflect.DeepEqual(got[0].Current, want) {
			t.Fatalf("unexpected %+v", got)
		}
	}
}
