package certs

import (
	"crypto/x509"
	"sort"
	"sync"
	"time"
)

const (
	unreachableKeep = 24 * time.Hour
	withdrawnKeep   = 24 * time.Hour
)

type parsed struct {
	fp       string
	subject  string
	notAfter time.Time
}

type sourceState struct {
	certs    []parsed
	lastRead time.Time
}

// Memory merkt sich den Stand je Fundort. Nebenläufig sicher.
type Memory struct {
	mu        sync.Mutex
	state     map[Source]*sourceState
	withdrawn map[string]time.Time // Fingerabdruck -> Zeitpunkt des Verschwindens
	renewed   map[string]time.Time // Fingerabdruck -> Zeitpunkt der Erneuerung
	complete  bool
}

func NewMemory() *Memory {
	return &Memory{
		state:     map[Source]*sourceState{},
		withdrawn: map[string]time.Time{},
		renewed:   map[string]time.Time{},
	}
}

// Complete ist true nach dem ersten Apply mit full == true.
func (m *Memory) Complete() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.complete
}

func parseAll(cs []*x509.Certificate) []parsed {
	seen := map[string]bool{}
	out := make([]parsed, 0, len(cs))
	for _, c := range cs {
		fp := fingerprint(c)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		out = append(out, parsed{fp: fp, subject: sanitizeSubject(c.Subject.CommonName), notAfter: c.NotAfter})
	}
	return out
}

// Apply übernimmt die Lesungen und liefert den zusammengeführten Stand sowie
// die Fingerabdrücke, die in den letzten 24 h von jedem Fundort verschwunden
// sind, weil der Fundort selbst nicht mehr present ist.
//
// Eine erfolgreiche Lesung ersetzt den Stand ihres Fundorts. Ein Fehler hält
// den alten Stand bis 24 h nach der letzten erfolgreichen Lesung; danach fällt
// er wie ein entfernter Fundort weg (withdrawn).
//
// renewed (Ruling H) nennt Fingerabdrücke, die eine erfolgreiche Lesung an
// ihrem Fundort ersetzt hat, wenn sie nach dem Zusammenführen an keinem
// anderen Fundort mehr stehen. Wie withdrawn bleiben sie 24 h in jedem
// Ergebnis. Ein Fingerabdruck steht nie in beiden Listen; kommt er aus einer
// Lesung, gewinnt renewed.
func (m *Memory) Apply(readings []Reading, present map[Source]bool, now time.Time, full bool) (certs []Cert, withdrawn, renewed []string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if full {
		m.complete = true
	}

	// Mehrere erfolgreiche Lesungen desselben Fundorts (z. B. validierende und
	// mutierende Webhook-Konfiguration gleichen Namens) gelten zusammen.
	read := map[Source][]*x509.Certificate{}
	var order []Source
	for _, r := range readings {
		if r.Err != nil || !present[r.Source] {
			continue
		}
		if _, ok := read[r.Source]; !ok {
			order = append(order, r.Source)
		}
		read[r.Source] = append(read[r.Source], r.Certs...)
	}

	replaced := map[string]bool{} // von einer Lesung an ihrem Fundort ersetzt
	for _, src := range order {
		r := Reading{Source: src, Certs: read[src]}
		next := parseAll(r.Certs)
		if prev := m.state[r.Source]; prev != nil {
			still := make(map[string]bool, len(next))
			for _, c := range next {
				still[c.fp] = true
			}
			for _, c := range prev.certs {
				if !still[c.fp] {
					replaced[c.fp] = true
				}
			}
		}
		m.state[r.Source] = &sourceState{certs: next, lastRead: now}
	}

	// Fundorte, die es nicht mehr gibt, und abgelaufene Unerreichbare.
	gone := map[string]bool{}
	for src, st := range m.state {
		switch {
		case !present[src]:
			for _, c := range st.certs {
				gone[c.fp] = true
			}
			delete(m.state, src)
		case now.Sub(st.lastRead) > unreachableKeep:
			// Zu lange unerreichbar: wie entfernt, still.
			for _, c := range st.certs {
				gone[c.fp] = true
			}
			delete(m.state, src)
		}
	}

	merged := map[string]*Cert{}
	for src, st := range m.state {
		for _, c := range st.certs {
			e := merged[c.fp]
			if e == nil {
				e = &Cert{Subject: c.subject, NotAfter: c.notAfter, Fingerprint: c.fp}
				merged[c.fp] = e
			}
			e.Sources = append(e.Sources, src)
			if st.lastRead.After(e.LastRead) {
				e.LastRead = st.lastRead
			}
		}
	}

	for fp := range replaced {
		if _, still := merged[fp]; !still {
			if _, known := m.renewed[fp]; !known {
				m.renewed[fp] = now
			}
			delete(m.withdrawn, fp)
		}
	}
	for fp := range gone {
		if _, still := merged[fp]; !still {
			if _, isRenewed := m.renewed[fp]; isRenewed {
				continue
			}
			if _, known := m.withdrawn[fp]; !known {
				m.withdrawn[fp] = now
			}
		}
	}
	for fp, at := range m.withdrawn {
		if _, back := merged[fp]; back || now.Sub(at) > withdrawnKeep {
			delete(m.withdrawn, fp)
		}
	}
	for fp, at := range m.renewed {
		if _, back := merged[fp]; back || now.Sub(at) > withdrawnKeep {
			delete(m.renewed, fp)
		}
	}

	certs = make([]Cert, 0, len(merged))
	for _, c := range merged {
		sort.Slice(c.Sources, func(i, j int) bool { return sourceLess(c.Sources[i], c.Sources[j]) })
		certs = append(certs, *c)
	}
	sortCerts(certs)

	for fp := range m.withdrawn {
		withdrawn = append(withdrawn, fp)
	}
	sort.Strings(withdrawn)
	for fp := range m.renewed {
		renewed = append(renewed, fp)
	}
	sort.Strings(renewed)
	return certs, withdrawn, renewed
}

// Known liefert die Fundorte einer Art, die gerade gehalten werden, sortiert.
func (m *Memory) Known(kind string) []Source {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Source
	for s := range m.state {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return sourceLess(out[i], out[j]) })
	return out
}
