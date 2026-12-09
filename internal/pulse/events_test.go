package pulse

import (
	"regexp"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

// storeAt returns a store whose clock reads *now.
func storeAt(now *time.Time) *Store {
	return &Store{now: func() time.Time { return *now }}
}

func at(d time.Duration, s Status) Pulse { return Pulse{Timestamp: t0.Add(d), Status: s} }

// Verhalten: Der erste Puls nach dem Start ergibt einen Start-Eintrag
// (von UNSPECIFIED); danach entsteht ein Eintrag nur, wenn die Farbe wechselt.
func TestEventsOnlyOnColorChangeWithStartEntry(t *testing.T) {
	now := t0.Add(time.Hour)
	s := storeAt(&now)
	s.Set(at(0, StatusGreen))
	s.Set(at(time.Minute, StatusGreen))
	s.Set(Pulse{Timestamp: t0.Add(2 * time.Minute), Status: StatusYellow, PodsCrashing: 1,
		CrashingPods: []CrashingPod{{Namespace: "ns", Name: "crasher", Restarts: 3}}})
	s.Set(Pulse{Timestamp: t0.Add(3 * time.Minute), Status: StatusYellow, PodsCrashing: 2}) // other reasons, same color
	s.Set(at(4*time.Minute, StatusGreen))

	ev, since := eventsOf(s, time.Time{})
	if !since.Equal(t0) {
		t.Errorf("recording since = %v, want first pulse %v", since, t0)
	}
	want := []struct {
		from, to Status
		at       time.Duration
	}{{StatusYellow, StatusGreen, 4 * time.Minute}, {StatusGreen, StatusYellow, 2 * time.Minute}, {0, StatusGreen, 0}}
	if len(ev) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(ev), len(want), ev)
	}
	for i, w := range want {
		if ev[i].From != w.from || ev[i].To != w.to || !ev[i].Time.Equal(t0.Add(w.at)) {
			t.Errorf("event %d = %v→%v at %v, want %v→%v at %v", i, ev[i].From, ev[i].To, ev[i].Time, w.from, w.to, t0.Add(w.at))
		}
	}
	if y := ev[1]; y.PodsCrashing != 1 || len(y.CrashingPods) != 1 || y.CrashingPods[0].Name != "crasher" {
		t.Errorf("yellow event must carry the reasons of its pulse: %+v", y)
	}
}

// Verhalten: Vor dem ersten Puls gibt es keinen Verlauf und keine Startzeit.
func TestEventsEmptyBeforeFirstPulse(t *testing.T) {
	var s Store
	ev, since := eventsOf(&s, time.Time{})
	if len(ev) != 0 || !since.IsZero() {
		t.Fatalf("want nothing before first pulse, got %v since %v", ev, since)
	}
}

// Verhalten: Höchstens 200 Einträge (die ältesten fallen weg); die Startzeit
// rückt auf den ältesten verbliebenen Eintrag vor.
func TestEventsCappedAt200(t *testing.T) {
	now := t0.Add(24 * time.Hour)
	s := storeAt(&now)
	for i := 0; i < 250; i++ {
		st := StatusGreen
		if i%2 == 1 {
			st = StatusYellow
		}
		s.Set(at(time.Duration(i)*time.Second, st))
	}
	ev, since := eventsOf(s, time.Time{})
	if len(ev) != 200 {
		t.Fatalf("got %d events, want 200", len(ev))
	}
	if !ev[0].Time.Equal(t0.Add(249*time.Second)) || !ev[199].Time.Equal(t0.Add(50*time.Second)) {
		t.Errorf("want the newest 200 (50s..249s), got %v..%v", ev[199].Time, ev[0].Time)
	}
	if !since.Equal(t0.Add(50 * time.Second)) {
		t.Errorf("recording since = %v, want oldest kept entry %v", since, t0.Add(50*time.Second))
	}
}

// Verhalten: Einträge älter als 7 Tage (nach der Uhr des Agenten) fallen weg;
// die Startzeit ist dann höchstens 7 Tage alt.
func TestEventsDropOlderThan7Days(t *testing.T) {
	now := t0
	s := storeAt(&now)
	s.Set(at(0, StatusGreen))
	s.Set(at(time.Hour, StatusRed))
	s.Set(at(3*24*time.Hour, StatusGreen))

	now = t0.Add(7*24*time.Hour + 30*time.Minute)
	ev, since := eventsOf(s, time.Time{})
	if len(ev) != 2 || ev[1].To != StatusRed || ev[0].To != StatusGreen {
		t.Fatalf("want the red and the later green entry, got %+v", ev)
	}
	if want := now.Add(-7 * 24 * time.Hour); !since.Equal(want) {
		t.Errorf("recording since = %v, want %v", since, want)
	}

	now = t0.Add(11 * 24 * time.Hour)
	if ev, _ := eventsOf(s, time.Time{}); len(ev) != 0 {
		t.Fatalf("want no entries after 11 days, got %+v", ev)
	}
}

// Verhalten: since liefert nur Einträge ab diesem Zeitpunkt (einschließlich).
func TestEventsSinceFilter(t *testing.T) {
	now := t0.Add(time.Hour)
	s := storeAt(&now)
	s.Set(at(0, StatusGreen))
	s.Set(at(time.Minute, StatusYellow))
	s.Set(at(2*time.Minute, StatusGreen))

	ev, since := eventsOf(s, t0.Add(time.Minute))
	if len(ev) != 2 || ev[0].To != StatusGreen || ev[1].To != StatusYellow {
		t.Fatalf("want yellow and green, newest first, got %+v", ev)
	}
	if !since.Equal(t0) {
		t.Errorf("since filter must not change recording since, got %v", since)
	}
}

// Verhalten: Die ID ist 32 Hex-Zeichen, hängt nur vom Inhalt ab (gleicher
// Wechsel in zwei Replikas = gleiche ID) und ändert sich mit Zeit, Farben
// und Gründen.
func TestEventIDDeterministic(t *testing.T) {
	now := t0.Add(time.Hour)
	p := Pulse{Timestamp: t0, Status: StatusYellow, PodsCrashing: 1,
		CrashingPods:  []CrashingPod{{Namespace: "ns", Name: "a", Restarts: 2}},
		NotReadyNodes: []NotReadyNode{{Name: "n1", Reason: "KubeletNotReady"}}}
	idOf := func(p Pulse) string {
		s := storeAt(&now)
		s.Set(p)
		ev, _ := eventsOf(s, time.Time{})
		return ev[0].ID
	}
	id := idOf(p)
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("id %q is not 32 lowercase hex characters", id)
	}
	if idOf(p) != id {
		t.Error("same content must give the same id")
	}
	variants := map[string]Pulse{}
	v := p
	v.Timestamp = t0.Add(time.Second)
	variants["time"] = v
	v = p
	v.Status = StatusRed
	variants["to"] = v
	v = p
	v.CrashingPods = []CrashingPod{{Namespace: "ns", Name: "b", Restarts: 2}}
	variants["pod"] = v
	v = p
	v.CrashingPods = []CrashingPod{{Namespace: "n", Name: "sa", Restarts: 2}} // same concatenation
	variants["pod field boundary"] = v
	v = p
	v.NotReadyNodes = nil
	variants["nodes"] = v
	for name, v := range variants {
		if idOf(v) == id {
			t.Errorf("%s change must change the id", name)
		}
	}
}

// Verhalten: Einträge sind Kopien; spätere Änderungen am übergebenen Puls
// oder an gelieferten Einträgen ändern den Verlauf nicht.
func TestEventsAreCopies(t *testing.T) {
	now := t0.Add(time.Hour)
	s := storeAt(&now)
	p := Pulse{Timestamp: t0, Status: StatusYellow, CrashingPods: []CrashingPod{{Name: "a"}}}
	s.Set(p)
	p.CrashingPods[0].Name = "changed"
	ev, _ := eventsOf(s, time.Time{})
	ev[0].CrashingPods[0].Name = "changed too"
	ev, _ = eventsOf(s, time.Time{})
	if ev[0].CrashingPods[0].Name != "a" {
		t.Fatalf("history was modified from outside: %+v", ev[0])
	}
}

// eventsOf returns the entries and the recording start of s's history.
func eventsOf(s *Store, since time.Time) ([]Event, time.Time) {
	h := s.History(since)
	return h.Events, h.RecordingSince
}
