package server

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// ClusterSettings is the store of the per-cluster grace periods (the agent's
// Settings).
type ClusterSettings interface {
	// Get returns the current periods, their version (0 = defaults, never
	// saved) and whether they are stored at the relay.
	Get() (g pulse.NodeGrace, version int64, persisted bool)
	// Set replaces the periods if baseVersion is the current version
	// (ErrSettingsConflict otherwise) and returns the state after the call.
	Set(ctx context.Context, g pulse.NodeGrace, baseVersion int64) (pulse.NodeGrace, int64, bool, error)
}

// ErrSettingsConflict: Set was called with an outdated base version.
var ErrSettingsConflict = errors.New("settings changed meanwhile")

// ErrSettingsRateLimited: Set was called more often than the local limit allows.
var ErrSettingsRateLimited = errors.New("too many settings changes")

// EnableSettings switches GetClusterSettings and SetClusterSettings on. Call
// it before serving.
func (s *Server) EnableSettings(cs ClusterSettings) { s.settings = cs }

// Ranges of the settings in whole minutes.
const (
	minJoinGrace, maxJoinGrace   = 2 * time.Minute, 60 * time.Minute
	minMaintGrace, maxMaintGrace = 5 * time.Minute, 240 * time.Minute
)

func settingsProto(g pulse.NodeGrace, version int64, persisted, editable bool) *kubepulsev1.ClusterSettings {
	return &kubepulsev1.ClusterSettings{
		JoinGrace:        durationpb.New(g.Join),
		MaintenanceGrace: durationpb.New(g.Maintenance),
		Version:          version,
		Editable:         editable,
		Persisted:        persisted,
	}
}

// GetClusterSettings returns the join and maintenance periods; editable is
// true for devices with an OIDC certificate.
func (s *Server) GetClusterSettings(ctx context.Context, _ *kubepulsev1.GetClusterSettingsRequest) (*kubepulsev1.ClusterSettings, error) {
	c, ok := callerFrom(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	if s.settings == nil {
		return nil, status.Error(codes.Unimplemented, "cluster settings not enabled")
	}
	g, v, persisted := s.settings.Get()
	return settingsProto(g, v, persisted, c.id.Cert.Kind == auth.KindOIDC), nil
}

// SetClusterSettings changes the periods. Only OIDC devices may; the values
// must be whole minutes within the ranges; base_version must be current.
func (s *Server) SetClusterSettings(ctx context.Context, req *kubepulsev1.SetClusterSettingsRequest) (*kubepulsev1.ClusterSettings, error) {
	c, ok := callerFrom(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "authentication required")
	}
	if s.settings == nil {
		return nil, status.Error(codes.Unimplemented, "cluster settings not enabled")
	}
	if c.id.Cert.Kind != auth.KindOIDC {
		return nil, status.Error(codes.PermissionDenied, "only the setup of the cluster may change the settings")
	}
	if req.GetJoinGrace() == nil || req.GetMaintenanceGrace() == nil {
		return nil, status.Error(codes.InvalidArgument, "join_grace and maintenance_grace are required")
	}
	if req.GetJoinGrace().CheckValid() != nil || req.GetMaintenanceGrace().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "join_grace and maintenance_grace are not valid durations")
	}
	g := pulse.NodeGrace{Join: req.GetJoinGrace().AsDuration(), Maintenance: req.GetMaintenanceGrace().AsDuration()}
	if !wholeMinutesIn(g.Join, minJoinGrace, maxJoinGrace) {
		return nil, status.Error(codes.InvalidArgument, "join_grace must be 2 to 60 whole minutes")
	}
	if !wholeMinutesIn(g.Maintenance, minMaintGrace, maxMaintGrace) {
		return nil, status.Error(codes.InvalidArgument, "maintenance_grace must be 5 to 240 whole minutes")
	}
	g, v, persisted, err := s.settings.Set(ctx, g, req.GetBaseVersion())
	switch {
	case errors.Is(err, ErrSettingsConflict):
		return nil, status.Error(codes.Aborted, "settings changed meanwhile, reload and try again")
	case errors.Is(err, ErrSettingsRateLimited):
		return nil, status.Error(codes.ResourceExhausted, "too many settings changes, try again later")
	case err != nil:
		return nil, status.Error(codes.Internal, "settings could not be saved")
	}
	return settingsProto(g, v, persisted, true), nil
}

// ValidNodeGrace reports whether g is within the ranges (whole minutes).
func ValidNodeGrace(g pulse.NodeGrace) bool {
	return wholeMinutesIn(g.Join, minJoinGrace, maxJoinGrace) && wholeMinutesIn(g.Maintenance, minMaintGrace, maxMaintGrace)
}

func wholeMinutesIn(d, lo, hi time.Duration) bool {
	return d >= lo && d <= hi && d%time.Minute == 0
}
