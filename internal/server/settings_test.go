package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// memSettings is a ClusterSettings in memory.
type memSettings struct {
	mu        sync.Mutex
	g         pulse.NodeGrace
	version   int64
	persisted bool
	sets      int
	limited   bool // Set answers ErrSettingsRateLimited
}

func newMemSettings() *memSettings { return &memSettings{g: pulse.DefaultNodeGrace} }

func (m *memSettings) Get() (pulse.NodeGrace, int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.g, m.version, m.persisted
}

func (m *memSettings) Set(_ context.Context, g pulse.NodeGrace, base int64) (pulse.NodeGrace, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.limited {
		return m.g, m.version, m.persisted, ErrSettingsRateLimited
	}
	if base != m.version {
		return m.g, m.version, m.persisted, ErrSettingsConflict
	}
	m.g, m.version, m.persisted = g, m.version+1, true
	m.sets++
	return m.g, m.version, m.persisted, nil
}

func minutes(n int) *durationpb.Duration { return durationpb.New(time.Duration(n) * time.Minute) }

func setReq(join, maint int, base int64) *kubepulsev1.SetClusterSettingsRequest {
	return &kubepulsev1.SetClusterSettingsRequest{JoinGrace: minutes(join), MaintenanceGrace: minutes(maint), BaseVersion: base}
}

// Verhalten: Ein Einladungs-Gerät darf die Fristen nicht ändern
// (PermissionDenied); gespeichert wird nichts.
func TestSetClusterSettingsInviteDenied(t *testing.T) {
	m := newMemSettings()
	e := newSecureEnv(t, envOpts{settings: m})
	c := e.inviteCert(t, "anna", testDevice)
	_, err := e.client(t, &c).SetClusterSettings(noToken(t), setReq(5, 60, 0))
	if code(err) != codes.PermissionDenied {
		t.Fatalf("invite device: want PermissionDenied, got %v", err)
	}
	if m.sets != 0 {
		t.Fatalf("nothing may be stored, got %d sets", m.sets)
	}
}

// Verhalten: Ein OIDC-Gerät ändert die Fristen; sie gelten sofort und die
// Antwort nennt die neue Version.
func TestSetClusterSettingsOIDCAppliesAtOnce(t *testing.T) {
	m := newMemSettings()
	e := newSecureEnv(t, envOpts{settings: m})
	c := e.pki.ClientCert(t, "kc", "alice")
	resp, err := e.client(t, &c).SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), setReq(5, 60, 0))
	if err != nil {
		t.Fatalf("SetClusterSettings: %v", err)
	}
	if resp.GetJoinGrace().AsDuration() != 5*time.Minute || resp.GetMaintenanceGrace().AsDuration() != time.Hour ||
		resp.GetVersion() != 1 || !resp.GetEditable() || !resp.GetPersisted() {
		t.Fatalf("response = %v", resp)
	}
	g, v, _ := m.Get()
	if g != (pulse.NodeGrace{Join: 5 * time.Minute, Maintenance: time.Hour}) || v != 1 {
		t.Fatalf("store = %v, %d", g, v)
	}
}

// Verhalten: Werte außerhalb 2–60 / 5–240 ganze Minuten (und fehlende oder
// gebrochene Werte) sind InvalidArgument; nichts wird gespeichert.
func TestSetClusterSettingsRange(t *testing.T) {
	m := newMemSettings()
	e := newSecureEnv(t, envOpts{settings: m})
	c := e.pki.ClientCert(t, "kc", "alice")
	cl := e.client(t, &c)
	for name, req := range map[string]*kubepulsev1.SetClusterSettingsRequest{
		"join 1":      setReq(1, 30, 0),
		"join 61":     setReq(61, 30, 0),
		"maint 4":     setReq(10, 4, 0),
		"maint 241":   setReq(10, 241, 0),
		"missing":     {BaseVersion: 0},
		"fractional":  {JoinGrace: durationpb.New(150 * time.Second), MaintenanceGrace: minutes(30)},
		"only join":   {JoinGrace: minutes(5)},
		"only maint":  {MaintenanceGrace: minutes(30)},
		"negative":    {JoinGrace: durationpb.New(-5 * time.Minute), MaintenanceGrace: minutes(30)},
		"bad nanos":   {JoinGrace: &durationpb.Duration{Seconds: 118, Nanos: 2_000_000_000}, MaintenanceGrace: minutes(30)},
		"upper edges": nil,
	} {
		if req == nil {
			// the edges themselves are fine
			if _, err := cl.SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), setReq(60, 240, 0)); err != nil {
				t.Errorf("60/240: %v", err)
			}
			if _, err := cl.SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), setReq(2, 5, 1)); err != nil {
				t.Errorf("2/5: %v", err)
			}
			continue
		}
		_, err := cl.SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), req)
		if code(err) != codes.InvalidArgument {
			t.Errorf("%s: want InvalidArgument, got %v", name, err)
		}
	}
	if m.sets != 2 {
		t.Fatalf("only the two edge calls may store, got %d", m.sets)
	}
}

// Verhalten: Mit veralteter base_version wird nichts überschrieben (Aborted).
func TestSetClusterSettingsStaleBaseAborted(t *testing.T) {
	m := newMemSettings()
	e := newSecureEnv(t, envOpts{settings: m})
	c := e.pki.ClientCert(t, "kc", "alice")
	cl := e.client(t, &c)
	if _, err := cl.SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), setReq(5, 60, 0)); err != nil {
		t.Fatal(err)
	}
	_, err := cl.SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), setReq(7, 70, 0))
	if code(err) != codes.Aborted {
		t.Fatalf("stale base: want Aborted, got %v", err)
	}
	if g, v, _ := m.Get(); g.Join != 5*time.Minute || v != 1 {
		t.Fatalf("store changed: %v, %d", g, v)
	}
}

// Verhalten: GetClusterSettings nennt Werte und Version und je Zertifikatsart,
// ob das Gerät ändern darf (OIDC ja, Einladung nein).
func TestGetClusterSettingsEditablePerKind(t *testing.T) {
	m := newMemSettings()
	m.g, m.version, m.persisted = pulse.NodeGrace{Join: 3 * time.Minute, Maintenance: 20 * time.Minute}, 4, true
	e := newSecureEnv(t, envOpts{settings: m})
	oidc := e.pki.ClientCert(t, "kc", "alice")
	r, err := e.client(t, &oidc).GetClusterSettings(withToken(e.token(t, "alice", time.Hour)), &kubepulsev1.GetClusterSettingsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetEditable() || r.GetVersion() != 4 || !r.GetPersisted() ||
		r.GetJoinGrace().AsDuration() != 3*time.Minute || r.GetMaintenanceGrace().AsDuration() != 20*time.Minute {
		t.Fatalf("oidc: %v", r)
	}
	inv := e.inviteCert(t, "anna", testDevice)
	r, err = e.client(t, &inv).GetClusterSettings(noToken(t), &kubepulsev1.GetClusterSettingsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if r.GetEditable() || r.GetVersion() != 4 {
		t.Fatalf("invite: %v", r)
	}
}

// Verhalten: Ist das lokale Set-Limit der Einstellungen erreicht, antwortet der
// Server mit ResourceExhausted (nicht Internal).
func TestSetClusterSettingsRateLimited(t *testing.T) {
	m := newMemSettings()
	m.limited = true
	e := newSecureEnv(t, envOpts{settings: m})
	c := e.pki.ClientCert(t, "kc", "alice")
	_, err := e.client(t, &c).SetClusterSettings(withToken(e.token(t, "alice", time.Hour)), setReq(5, 60, 0))
	if code(err) != codes.ResourceExhausted {
		t.Fatalf("want ResourceExhausted, got %v", err)
	}
}
