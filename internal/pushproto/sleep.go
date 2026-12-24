package pushproto

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// StatusBye ist der Status der Abmeldung eines Agenten (POST …/status).
const StatusBye = "bye"

// Status einer Mitteilung über einen Cluster, der sich nicht meldet. Nur
// Geräte mit Subscription.Unreachable bekommen sie.
const (
	PushUnreachable = "unreachable" // 20 Minuten ohne Meldung
	PushNotAwake    = "not_awake"   // Schlafzeit vorbei, keine Meldung
	PushReachable   = "reachable"   // meldet danach wieder grün
)

// MaxSleepWindows ist die größte Zahl von Fenstern einer Schlafzeit.
const MaxSleepWindows = 14

const maxZoneName = 64

// WeekTime ist ein Zeitpunkt in der Woche, auf die Minute.
type WeekTime struct {
	Day  int    `json:"day"`  // 1 = Montag … 7 = Sonntag
	Time string `json:"time"` // "HH:MM", 00:00 bis 23:59
}

// SleepWindow ist ein Wochenfenster; es darf über Mitternacht und über das
// Wochenende laufen. Der Beginn gehört dazu, das Ende nicht.
type SleepWindow struct {
	From WeekTime `json:"from"`
	To   WeekTime `json:"to"`
}

// SleepSchedule ist die Schlafzeit eines Clusters: Body von
// PUT /v1/clusters/{cluster_id}/sleep/{device_id}.
type SleepSchedule struct {
	TZ      string        `json:"tz"` // IANA-Name, z. B. "Europe/Berlin"
	Windows []SleepWindow `json:"windows"`
}

// ClusterState ist die Antwort von GET /v1/clusters/{cluster_id}/state/{device_id}.
type ClusterState struct {
	Sleep      *SleepSchedule `json:"sleep,omitempty"`
	LastReport string         `json:"last_report"` // RFC 3339
	// Status: green | yellow | red, wie für die Mitteilungen; fehlt ohne Meldung
	// in den letzten 20 min, nach der Abmeldung und kurz nach einem Relay-Start.
	Status string `json:"status,omitempty"`
	// Updating: Eine Replika hat in den letzten 20 min ein laufendes Update
	// gemeldet; fehlt sonst.
	Updating  bool   `json:"updating,omitempty"`
	SignedOff string `json:"signed_off,omitempty"` // RFC 3339; fehlt, wenn nicht abgemeldet
}

// clock zerlegt "HH:MM".
func (w WeekTime) clock() (hour, minute int, err error) {
	s := w.Time
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, errors.New("pushproto: time must be HH:MM")
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return 0, 0, errors.New("pushproto: time must be HH:MM")
		}
	}
	hour = int(s[0]-'0')*10 + int(s[1]-'0')
	minute = int(s[3]-'0')*10 + int(s[4]-'0')
	if hour > 23 || minute > 59 {
		return 0, 0, errors.New("pushproto: time out of range")
	}
	return hour, minute, nil
}

func (w WeekTime) validate() error {
	if w.Day < 1 || w.Day > 7 {
		return errors.New("pushproto: day must be 1 to 7")
	}
	_, _, err := w.clock()
	return err
}

// minuteOfWeek: Minuten seit Montag 00:00; nur für gültige Werte.
func (w WeekTime) minuteOfWeek() int {
	h, m, _ := w.clock()
	return (w.Day-1)*24*60 + h*60 + m
}

// location lädt die Zeitzone. "Local", leere und ungewöhnliche Namen sind
// keine: Die Schlafzeit muss auf jedem Rechner gleich gelten.
func (s SleepSchedule) location() (*time.Location, error) {
	if s.TZ == "" || s.TZ == "Local" || len(s.TZ) > maxZoneName {
		return nil, errors.New("pushproto: unknown time zone")
	}
	for _, c := range s.TZ {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '/', c == '_', c == '-', c == '+':
		default:
			return nil, errors.New("pushproto: unknown time zone")
		}
	}
	zonesMu.Lock()
	loc, ok := zones[s.TZ]
	zonesMu.Unlock()
	if ok {
		return loc, nil
	}
	loc, err := time.LoadLocation(s.TZ)
	if err != nil {
		return nil, errors.New("pushproto: unknown time zone")
	}
	zonesMu.Lock()
	if len(zones) < maxZones {
		zones[s.TZ] = loc
	}
	zonesMu.Unlock()
	return loc, nil
}

// zones merkt sich geladene Zeitzonen: Der Relay rechnet je stillem Cluster
// mehrmals pro Takt mit derselben. Nur gültige Namen kommen hinein; maxZones
// begrenzt den Speicher trotzdem (darüber wird jedes Mal neu geladen).
var (
	zonesMu sync.Mutex
	zones   = map[string]*time.Location{}
)

const maxZones = 1024

// Validate prüft Zeitzone, Zahl der Fenster und jedes Fenster.
func (s SleepSchedule) Validate() error {
	if _, err := s.location(); err != nil {
		return err
	}
	if len(s.Windows) < 1 || len(s.Windows) > MaxSleepWindows {
		return fmt.Errorf("pushproto: 1 to %d sleep windows", MaxSleepWindows)
	}
	for _, w := range s.Windows {
		if err := w.From.validate(); err != nil {
			return err
		}
		if err := w.To.validate(); err != nil {
			return err
		}
		if w.From.minuteOfWeek() == w.To.minuteOfWeek() {
			return errors.New("pushproto: sleep window is empty")
		}
	}
	return nil
}

type span struct{ from, to time.Time }

// wallTime ist der Zeitpunkt mit dieser Ortszeit. Zwei Sonderfälle der
// Zeitumstellung, für Relay und Apps gleich festgelegt:
//   - Gibt es die Uhrzeit nicht (übersprungene Stunde), rückt sie um die Länge
//     der Lücke vor (02:30 wird 03:30). So rechnet time.Date ohnehin.
//   - Gibt es sie zweimal (doppelte Stunde), gilt das erste Vorkommen.
//     time.Date legt sich da nicht fest, darum hier ausdrücklich.
func wallTime(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	t := time.Date(year, month, day, hour, minute, 0, 0, loc)
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return t
	}
	_, offset := t.Zone()
	_, before := start.Add(-time.Second).Zone()
	if before <= offset {
		return t
	}
	// t liegt nach einer Rückstellung der Uhr: Dieselbe Ortszeit gab es
	// vielleicht schon vor der Umstellung.
	early := t.Add(-time.Duration(before-offset) * time.Second)
	if early.Before(start) && early.Hour() == t.Hour() && early.Minute() == t.Minute() && early.Day() == t.Day() {
		return early
	}
	return t
}

// spans liefert die Schlafenszeiten rund um t (zwei Wochen zurück, eine vor),
// aufsteigend; überlappende und anstoßende Fenster sind zusammengefasst.
// Beginn und Ende entstehen je Woche aus der Ortszeit, damit die Uhrzeit über
// die Sommerzeit-Umstellung gleich bleibt. Ungültige Fenster und eine
// unbekannte Zeitzone ergeben keine Schlafenszeit.
func (s SleepSchedule) spans(t time.Time) []span {
	loc, err := s.location()
	if err != nil {
		return nil
	}
	lt := t.In(loc)
	// Montag der Woche von t; time.Date gleicht Tage außerhalb des Monats aus.
	monday := lt.Day() - (int(lt.Weekday())+6)%7
	at := func(week int, w WeekTime, extraDays int) time.Time {
		h, m, _ := w.clock()
		return wallTime(lt.Year(), lt.Month(), monday+7*week+w.Day-1+extraDays, h, m, loc)
	}
	var all []span
	for _, w := range s.Windows {
		if w.From.validate() != nil || w.To.validate() != nil {
			continue
		}
		wrap := 0
		switch from, to := w.From.minuteOfWeek(), w.To.minuteOfWeek(); {
		case from == to:
			continue
		case to < from:
			wrap = 7
		}
		for week := -2; week <= 1; week++ {
			all = append(all, span{at(week, w.From, 0), at(week, w.To, wrap)})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].from.Before(all[j].from) })
	var merged []span
	for _, sp := range all {
		if !sp.to.After(sp.from) { // von der Sommerzeit verschluckt
			continue
		}
		if n := len(merged); n > 0 && !sp.from.After(merged[n-1].to) {
			if sp.to.After(merged[n-1].to) {
				merged[n-1].to = sp.to
			}
			continue
		}
		merged = append(merged, sp)
	}
	return merged
}

// Asleep meldet, ob t in der Schlafzeit liegt; until ist dann das Ende der
// zusammenhängenden Schlafenszeit (die Weckzeit).
func (s SleepSchedule) Asleep(t time.Time) (asleep bool, until time.Time) {
	for _, sp := range s.spans(t) {
		if !t.Before(sp.from) && t.Before(sp.to) {
			return true, sp.to
		}
	}
	return false, time.Time{}
}

// PrevWake liefert die jüngste Weckzeit, die nicht nach t liegt.
func (s SleepSchedule) PrevWake(t time.Time) (wake time.Time, ok bool) {
	for _, sp := range s.spans(t) {
		if !sp.to.After(t) {
			wake, ok = sp.to, true
		}
	}
	return wake, ok
}
