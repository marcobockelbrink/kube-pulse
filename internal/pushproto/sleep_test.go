package pushproto

import (
	"encoding/json"
	"testing"
	"time"
)

// nightsAndWeekends ist die Vorlage „Abends und am Wochenende“: Mo–Do 20:00
// bis zum Folgetag 07:00 und Fr 20:00 bis Mo 07:00.
func nightsAndWeekends() SleepSchedule {
	s := SleepSchedule{TZ: "Europe/Berlin"}
	for day := 1; day <= 4; day++ {
		s.Windows = append(s.Windows, SleepWindow{From: WeekTime{day, "20:00"}, To: WeekTime{day + 1, "07:00"}})
	}
	s.Windows = append(s.Windows, SleepWindow{From: WeekTime{5, "20:00"}, To: WeekTime{1, "07:00"}})
	return s
}

func berlin(t *testing.T, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func wantAsleep(t *testing.T, s SleepSchedule, at time.Time, asleep bool, until time.Time) {
	t.Helper()
	got, gotUntil := s.Asleep(at)
	if got != asleep {
		t.Fatalf("Asleep(%s) = %v, want %v", at, got, asleep)
	}
	if asleep && !gotUntil.Equal(until) {
		t.Fatalf("Asleep(%s) until %s, want %s", at, gotUntil, until)
	}
}

func TestAsleepWeeknight(t *testing.T) {
	wantAsleep(t, nightsAndWeekends(), berlin(t, "2026-12-15 23:00"), true, berlin(t, "2026-12-16 07:00"))
}

func TestAwakeDaytime(t *testing.T) {
	wantAsleep(t, nightsAndWeekends(), berlin(t, "2026-12-15 12:00"), false, time.Time{})
}

func TestAsleepWeekend(t *testing.T) {
	wantAsleep(t, nightsAndWeekends(), berlin(t, "2026-12-19 12:00"), true, berlin(t, "2026-12-21 07:00"))
}

func TestBoundaries(t *testing.T) {
	s := nightsAndWeekends()
	wantAsleep(t, s, berlin(t, "2026-12-15 19:59"), false, time.Time{})
	wantAsleep(t, s, berlin(t, "2026-12-15 20:00"), true, berlin(t, "2026-12-16 07:00"))
	wantAsleep(t, s, berlin(t, "2026-12-16 06:59"), true, berlin(t, "2026-12-16 07:00"))
	wantAsleep(t, s, berlin(t, "2026-12-16 07:00"), false, time.Time{})
}

func TestPrevWake(t *testing.T) {
	got, ok := nightsAndWeekends().PrevWake(berlin(t, "2026-12-16 07:10"))
	if want := berlin(t, "2026-12-16 07:00"); !ok || !got.Equal(want) {
		t.Fatalf("PrevWake = %s, %v; want %s", got, ok, want)
	}
}

func TestPrevWakeSkipsAdjoiningWindows(t *testing.T) {
	s := SleepSchedule{TZ: "Europe/Berlin", Windows: []SleepWindow{
		{From: WeekTime{5, "20:00"}, To: WeekTime{6, "20:00"}},
		{From: WeekTime{6, "20:00"}, To: WeekTime{1, "07:00"}},
	}}
	got, ok := s.PrevWake(berlin(t, "2026-12-21 08:00"))
	if want := berlin(t, "2026-12-21 07:00"); !ok || !got.Equal(want) {
		t.Fatalf("PrevWake = %s, %v; want %s", got, ok, want)
	}
	wantAsleep(t, s, berlin(t, "2026-12-19 12:00"), true, berlin(t, "2026-12-21 07:00"))
}

// Umstellung auf Sommerzeit am So 28.03.2027: Die Weckzeit bleibt 07:00 Ortszeit.
func TestDSTSpringForward(t *testing.T) {
	s := nightsAndWeekends()
	wantAsleep(t, s, berlin(t, "2027-03-27 12:00"), true, berlin(t, "2027-03-29 07:00"))
	wantAsleep(t, s, berlin(t, "2027-03-29 06:59"), true, berlin(t, "2027-03-29 07:00"))
	wantAsleep(t, s, berlin(t, "2027-03-29 07:00"), false, time.Time{})
	if got := berlin(t, "2027-03-29 07:00").UTC().Format(time.RFC3339); got != "2027-03-29T05:00:00Z" {
		t.Fatalf("Weckzeit in UTC = %s", got)
	}
}

// Umstellung auf Winterzeit am So 31.10.2027.
func TestDSTFallBack(t *testing.T) {
	s := nightsAndWeekends()
	wantAsleep(t, s, berlin(t, "2027-11-01 06:59"), true, berlin(t, "2027-11-01 07:00"))
	wantAsleep(t, s, berlin(t, "2027-11-01 07:00"), false, time.Time{})
	got, ok := s.PrevWake(berlin(t, "2027-11-01 07:30"))
	if !ok || got.UTC().Format(time.RFC3339) != "2027-11-01T06:00:00Z" {
		t.Fatalf("PrevWake = %s, %v", got.UTC(), ok)
	}
}

func TestEmptyScheduleNeverAsleep(t *testing.T) {
	var s SleepSchedule
	if asleep, _ := s.Asleep(berlin(t, "2026-12-19 12:00")); asleep {
		t.Fatal("leere Schlafzeit schläft")
	}
	if _, ok := s.PrevWake(berlin(t, "2026-12-19 12:00")); ok {
		t.Fatal("leere Schlafzeit hat eine Weckzeit")
	}
}

// Eine Schlafzeit ohne gültige Zeitzone (etwa aus einer beschädigten Zeile)
// gilt als keine: lieber eine Mitteilung zu viel als ein verschwiegener Ausfall.
func TestUnknownZoneNeverAsleep(t *testing.T) {
	s := nightsAndWeekends()
	s.TZ = "Mars/Olympus"
	if asleep, _ := s.Asleep(berlin(t, "2026-12-19 12:00")); asleep {
		t.Fatal("unbekannte Zeitzone schläft")
	}
	if _, ok := s.PrevWake(berlin(t, "2026-12-21 08:00")); ok {
		t.Fatal("unbekannte Zeitzone hat eine Weckzeit")
	}
}

func TestValidate(t *testing.T) {
	if err := nightsAndWeekends().Validate(); err != nil {
		t.Fatalf("Vorlage abgelehnt: %v", err)
	}
	one := func(from, to WeekTime) SleepSchedule {
		return SleepSchedule{TZ: "Europe/Berlin", Windows: []SleepWindow{{From: from, To: to}}}
	}
	ok := WeekTime{1, "20:00"}
	many := SleepSchedule{TZ: "Europe/Berlin"}
	for i := 0; i < MaxSleepWindows+1; i++ {
		many.Windows = append(many.Windows, SleepWindow{From: WeekTime{1, "01:00"}, To: WeekTime{1, "02:00"}})
	}
	bad := map[string]SleepSchedule{
		"unbekannte Zeitzone": {TZ: "Mars/Olympus", Windows: nightsAndWeekends().Windows},
		"leere Zeitzone":      {TZ: "", Windows: nightsAndWeekends().Windows},
		"Zeitzone Local":      {TZ: "Local", Windows: nightsAndWeekends().Windows},
		"Zeitzone als Pfad":   {TZ: "../etc/passwd", Windows: nightsAndWeekends().Windows},
		"kein Fenster":        {TZ: "Europe/Berlin"},
		"15 Fenster":          many,
		"Tag 0":               one(WeekTime{0, "20:00"}, ok),
		"Tag 8":               one(ok, WeekTime{8, "07:00"}),
		"24:00":               one(ok, WeekTime{2, "24:00"}),
		"7:00":                one(ok, WeekTime{2, "7:00"}),
		"07:60":               one(ok, WeekTime{2, "07:60"}),
		"mit Sekunden":        one(ok, WeekTime{2, "07:00:00"}),
		"Beginn gleich Ende":  one(ok, ok),
	}
	for name, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("%s: kein Fehler", name)
		}
	}
}

func TestSleepScheduleJSON(t *testing.T) {
	const want = `{"tz":"Europe/Berlin","windows":[{"from":{"day":5,"time":"20:00"},"to":{"day":1,"time":"07:00"}}]}`
	s := SleepSchedule{TZ: "Europe/Berlin", Windows: []SleepWindow{{From: WeekTime{5, "20:00"}, To: WeekTime{1, "07:00"}}}}
	got, err := json.Marshal(s)
	if err != nil || string(got) != want {
		t.Fatalf("JSON = %s, %v; want %s", got, err, want)
	}
}

func TestSubscriptionUnreachableOptional(t *testing.T) {
	var sub Subscription
	if err := json.Unmarshal([]byte(`{"platform":"ios","token":"ab","environment":"production","red":true,"yellow":false,"green":false,"details":false}`), &sub); err != nil {
		t.Fatal(err)
	}
	if sub.Unreachable {
		t.Fatal("fehlendes Feld gilt als an")
	}
	out, err := json.Marshal(sub)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if _, present := m["unreachable"]; present {
		t.Fatalf("false wird ausgegeben: %s", out)
	}
	sub.Unreachable = true
	out, _ = json.Marshal(sub)
	if err := json.Unmarshal(out, &m); err != nil || m["unreachable"] != true {
		t.Fatalf("true fehlt: %s", out)
	}
}

func TestSleepMatchesVectors(t *testing.T) {
	v := loadVectors(t)
	if len(v.Sleep.Cases) < 8 {
		t.Fatalf("nur %d Schlafzeit-Fälle in den Vektoren", len(v.Sleep.Cases))
	}
	for _, c := range v.Sleep.Cases {
		at, err := time.Parse(time.RFC3339, c.At)
		if err != nil {
			t.Fatal(err)
		}
		asleep, until := v.Sleep.Schedule.Asleep(at)
		gotUntil := ""
		if asleep {
			gotUntil = until.UTC().Format(time.RFC3339)
		}
		if asleep != c.Asleep || gotUntil != c.Until {
			t.Errorf("%s: asleep %v bis %q, want %v bis %q", c.At, asleep, gotUntil, c.Asleep, c.Until)
		}
	}
}
