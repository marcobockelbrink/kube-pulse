package cve

import "sort"

type target struct {
	v     semver
	nodes int
}

// inRange reports whether v is inside r. Unparseable bounds never match.
func inRange(v semver, r Range) bool {
	if r.Introduced != "" && r.Introduced != "0" {
		in, ok := parse(r.Introduced)
		if !ok || cmpSemver(v, in) < 0 {
			return false
		}
	}
	switch {
	case r.Fixed != "":
		f, ok := parse(r.Fixed)
		return ok && cmpSemver(v, f) < 0
	case r.LastAffected != "":
		l, ok := parse(r.LastAffected)
		return ok && cmpSemver(v, l) <= 0
	}
	return true
}

func targets(component string, vs Versions) []target {
	var out []target
	api := func() {
		if v, ok := parse(vs.APIServer); ok {
			out = append(out, target{v, 0})
		}
	}
	kubelets := func() {
		merged := map[string]*target{}
		for raw, n := range vs.Kubelets {
			v, ok := parse(raw)
			if !ok {
				continue
			}
			key := v.String()
			if t, found := merged[key]; found {
				t.nodes += n
				t.v.managed = t.v.managed || v.managed
			} else {
				merged[key] = &target{v, n}
			}
		}
		for _, t := range merged {
			out = append(out, *t)
		}
	}
	switch component {
	case ComponentAPIServer:
		api()
	case ComponentKubelet, ComponentKubeProxy:
		kubelets()
	case ComponentKubernetes:
		api()
		kubelets()
	}
	return out
}

// Match returns the CVEs that affect the given versions, sorted by severity
// (highest first), then ID. Unparseable versions are skipped.
func Match(l List, vs Versions) []Finding {
	var out []Finding
	for _, e := range l.Entries {
		f := Finding{ID: e.ID, Component: e.Component, Severity: e.Severity, URL: e.URL, Withdrawn: e.Withdrawn}
		fixed := map[string]bool{}
		for _, t := range targets(e.Component, vs) {
			hit := false
			for _, r := range e.Ranges {
				if inRange(t.v, r) {
					hit = true
					if r.Fixed != "" {
						if fv, ok := parse(r.Fixed); ok {
							fixed[fv.String()] = true
						}
					}
				}
			}
			if hit {
				f.Current = append(f.Current, VersionCount{t.v.String(), t.nodes})
				f.Managed = f.Managed || t.v.managed
			}
		}
		if len(f.Current) == 0 {
			continue
		}
		sort.SliceStable(f.Current, func(i, j int) bool {
			if c := compareVersions(f.Current[i].Version, f.Current[j].Version); c != 0 {
				return c < 0
			}
			return f.Current[i].Nodes < f.Current[j].Nodes
		})
		for v := range fixed {
			f.Fixed = append(f.Fixed, v)
		}
		sort.Slice(f.Fixed, func(i, j int) bool { return compareVersions(f.Fixed[i], f.Fixed[j]) < 0 })
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := out[i].Severity.Rank(), out[j].Severity.Rank(); ri != rj {
			return ri > rj
		}
		return out[i].ID < out[j].ID
	})
	return out
}
