package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/push"
	"github.com/kubemobadmin/kube-pulse/internal/pushproto"
	"github.com/kubemobadmin/kube-pulse/internal/server"
)

var errSettingsVersionCap = errors.New("settings version at its limit")

// settingsKind is the kind in the AAD of the sealed blob (clusterID + "/settings").
const settingsKind = "settings"

// SettingsRemote is the relay side of the settings (push.SettingsClient).
type SettingsRemote interface {
	Put(ctx context.Context, version int64, blob string) error
	Get(ctx context.Context, known int64) (int64, string, error)
}

// SettingsConfig configures Settings. Remote == nil: memory only.
type SettingsConfig struct {
	Remote    SettingsRemote
	DetailKey [32]byte
	ClusterID string
	Log       *slog.Logger
}

// Settings holds the per-cluster grace periods of this replica. They live
// encrypted at the relay (a replica may not write into the cluster); without
// push, or while the relay does not take them, only in memory. Safe for
// concurrent use: Grace and Get never wait for the network.
type Settings struct {
	cfg SettingsConfig

	// opMu serializes Set and Sync (they talk to the relay).
	opMu sync.Mutex

	mu        sync.Mutex
	g         pulse.NodeGrace
	version   int64 // 0 = defaults, never saved
	persisted bool  // the current value is stored at the relay
	relayVer  int64 // highest version seen at the relay
	pending   bool  // the current value still has to be put at the relay
	warned    bool  // the unreadable blob has been logged

	trigger chan struct{}
}

// NewSettings creates Settings with the default periods.
func NewSettings(cfg SettingsConfig) *Settings {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Settings{cfg: cfg, g: pulse.DefaultNodeGrace, trigger: make(chan struct{}, 1)}
}

// Grace is the current pair of periods (for the pulse round).
func (s *Settings) Grace() pulse.NodeGrace {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.g
}

// Get returns the periods, their version and whether they are stored at the relay.
func (s *Settings) Get() (pulse.NodeGrace, int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.g, s.version, s.persisted
}

// settingsPlain is the sealed content. V repeats the version the blob is
// stored under, so a relay cannot replay an older genuine blob under a
// higher version (rollback); open rejects a mismatch.
type settingsPlain struct {
	V int64 `json:"v"` // version this blob was sealed for
	J int   `json:"j"` // join grace, minutes
	M int   `json:"m"` // maintenance grace, minutes
}

func (s *Settings) seal(g pulse.NodeGrace, version int64) (string, error) {
	plain, err := json.Marshal(settingsPlain{V: version, J: int(g.Join / time.Minute), M: int(g.Maintenance / time.Minute)})
	if err != nil {
		return "", err
	}
	return pushproto.SealNotice(s.cfg.DetailKey, s.cfg.ClusterID, settingsKind, plain)
}

func (s *Settings) open(blob string, version int64) (pulse.NodeGrace, bool) {
	plain, err := pushproto.OpenNotice(s.cfg.DetailKey, s.cfg.ClusterID, settingsKind, blob)
	if err != nil {
		return pulse.NodeGrace{}, false
	}
	var p settingsPlain
	if json.Unmarshal(plain, &p) != nil || p.V != version {
		return pulse.NodeGrace{}, false
	}
	g := pulse.NodeGrace{Join: time.Duration(p.J) * time.Minute, Maintenance: time.Duration(p.M) * time.Minute}
	return g, server.ValidNodeGrace(g)
}

// Set replaces the periods if baseVersion is the current version
// (server.ErrSettingsConflict otherwise). The new version is one above the
// highest known; the value applies at once. If the relay holds a version at
// least as high (another replica was faster), this replica takes over the
// relay's state and the call fails with the conflict. If the relay does not
// take it (older relay, unreachable, no push), the value stays in memory with
// persisted == false.
func (s *Settings) Set(ctx context.Context, g pulse.NodeGrace, baseVersion int64) (pulse.NodeGrace, int64, bool, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	if baseVersion != s.version {
		defer s.mu.Unlock()
		return s.g, s.version, s.persisted, server.ErrSettingsConflict
	}
	next := max(s.version, s.relayVer) + 1
	s.mu.Unlock()
	if next > push.MaxSettingsVersion {
		return s.stateErr(errSettingsVersionCap)
	}

	persisted, pending := false, false
	if s.cfg.Remote != nil {
		blob, err := s.seal(g, next)
		if err != nil {
			return pulse.NodeGrace{}, 0, false, err
		}
		var conflict *push.SettingsConflict
		switch err := s.cfg.Remote.Put(ctx, next, blob); {
		case err == nil:
			persisted = true
		case errors.As(err, &conflict):
			s.mu.Lock()
			s.relayVer = max(s.relayVer, conflict.Version)
			s.mu.Unlock()
			s.fetch(ctx, 0)
			return s.stateErr(server.ErrSettingsConflict)
		default:
			pending = true // not there yet: unknown cluster, older relay, outage
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.g, s.version, s.persisted, s.pending = g, next, persisted, pending
	if persisted {
		s.relayVer = next
	}
	return s.g, s.version, s.persisted, nil
}

func (s *Settings) stateErr(err error) (pulse.NodeGrace, int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.g, s.version, s.persisted, err
}

// Sync compares with the relay: it puts a value that is still only local,
// then takes over a higher version. An unreadable blob is ignored (and logged
// once). Failures change nothing.
func (s *Settings) Sync(ctx context.Context) {
	if s.cfg.Remote == nil {
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	pending, g, version := s.pending, s.g, s.version
	s.mu.Unlock()
	if pending && version > 0 {
		if blob, err := s.seal(g, version); err == nil {
			var conflict *push.SettingsConflict
			switch err := s.cfg.Remote.Put(ctx, version, blob); {
			case err == nil:
				s.mu.Lock()
				if s.version == version {
					s.persisted, s.pending = true, false
				}
				s.relayVer = max(s.relayVer, version)
				s.mu.Unlock()
				return
			case errors.As(err, &conflict):
				s.mu.Lock()
				s.relayVer = max(s.relayVer, conflict.Version)
				s.mu.Unlock()
				s.fetch(ctx, 0)
				return
			}
		}
	}
	s.mu.Lock()
	known := s.relayVer
	s.mu.Unlock()
	s.fetch(ctx, known)
}

// fetch reads the relay's settings (known = version already held, 0 = always
// get the body) and takes them over if their version is higher.
func (s *Settings) fetch(ctx context.Context, known int64) {
	v, blob, err := s.cfg.Remote.Get(ctx, known)
	if err != nil {
		return
	}
	g, ok := s.open(blob, v)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.relayVer = max(s.relayVer, v)
	if v <= s.version {
		return
	}
	if !ok {
		if !s.warned {
			s.warned = true
			s.cfg.Log.Warn("cluster settings at the relay cannot be read and are ignored")
		}
		return
	}
	s.g, s.version, s.persisted, s.pending = g, v, true, false
}

// Trigger asks Run for a sync soon; it never blocks.
func (s *Settings) Trigger() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// Run syncs at the start and after every Trigger until ctx is done.
func (s *Settings) Run(ctx context.Context) {
	s.Sync(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.trigger:
			s.Sync(ctx)
		}
	}
}
