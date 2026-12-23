package pushapi

import (
	"testing"
	"time"
)

// Die Widgets der Apps zeigen die Ampel eines Clusters, ohne dass die App
// läuft. Der Stand nennt dafür die Farbe, die auch die Mitteilungen bestimmt.

func wantStatus(t *testing.T, m map[string]any, want string) {
	t.Helper()
	got, has := m["status"]
	if want == "" {
		if has {
			t.Fatalf("status = %v, want none", got)
		}
		return
	}
	if got != want {
		t.Fatalf("status = %v, want %q (state %v)", got, want, m)
	}
}

func TestStateHasReportedStatus(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	for _, st := range []string{"green", "yellow", "red", "green"} {
		e.clock.Add(time.Second)
		e.report(k, cid, replica, st)
		wantStatus(t, e.state(k, cid), st)
	}
}

// Zwei Replikas: Die schlechtere Farbe gilt, egal wer zuletzt gemeldet hat.
func TestStateStatusIsWorstReplica(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "red")
	e.clock.Add(time.Second)
	e.report(k, cid, replica2, "green")
	wantStatus(t, e.state(k, cid), "red")
}

// Nach 20 min ohne Meldung gibt es keine Farbe mehr: nie ein altes Grün.
func TestStateHasNoStatusWhenSilent(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "green")
	e.clock.Add(19 * time.Minute)
	wantStatus(t, e.state(k, cid), "green")
	e.clock.Add(2 * time.Minute)
	wantStatus(t, e.state(k, cid), "")
}

// Ein abgemeldeter Agent hat keine Farbe.
func TestStateHasNoStatusAfterSignOff(t *testing.T) {
	e := newEnv(t)
	k, cid := e.register(1, "")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "green")
	wantStatus(t, e.state(k, cid), "green")
	e.clock.Add(time.Second)
	e.report(k, cid, replica, "bye")
	wantStatus(t, e.state(k, cid), "")
}
