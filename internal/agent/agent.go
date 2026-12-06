// Package agent implements the kube-pulse agent lifecycle.
package agent

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/i18n"
	"github.com/kubemobadmin/kube-pulse/internal/kube"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/server"
)

// Agent is the kube-pulse agent. With leader election enabled (HA,
// replicaCount > 1) only the elected leader collects the pulse; all replicas
// serve the gRPC API from the shared latest-pulse store.
type Agent struct {
	cfg    config.Config
	logger *slog.Logger
	tr     *i18n.Translator
	store  *pulse.Store

	mu sync.RWMutex         // guards cs (read by the gRPC server goroutine)
	cs kubernetes.Interface // nil until the first successful connect
}

// clientset returns the current Kubernetes client (nil while disconnected).
func (a *Agent) clientset() kubernetes.Interface {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cs
}

func (a *Agent) setClientset(cs kubernetes.Interface) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cs = cs
}

// New creates an Agent from the given configuration.
func New(cfg config.Config) (*Agent, error) {
	tr, err := i18n.New(cfg.Lang)
	if err != nil {
		return nil, err
	}
	return &Agent{
		cfg:    cfg,
		logger: newLogger(cfg.LogLevel),
		tr:     tr,
		store:  &pulse.Store{},
	}, nil
}

// Run starts the agent and blocks until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info(a.tr.T("agent.starting"),
		slog.Duration("pulse_interval", a.cfg.PulseInterval),
		slog.String("kubeconfig", a.cfg.Kubeconfig),
		slog.String("grpc_addr", a.cfg.GRPCAddr),
		slog.String("lang", a.tr.Lang()),
		slog.String("namespace", a.cfg.Namespace),
		slog.Bool("leader_election", a.cfg.LeaderElection),
		slog.String("identity", a.cfg.Identity),
	)

	// connect to the API server (retry until connected or ctx done)
	for a.clientset() == nil {
		cs, err := kube.NewClientset(a.cfg.Kubeconfig)
		if err != nil {
			a.logger.Warn(a.tr.T("agent.client_missing"), slog.Any("error", err))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(a.cfg.PulseInterval):
				continue
			}
		}
		a.setClientset(cs)
		a.logger.Info(a.tr.T("agent.connected"))
	}

	// gRPC API is served on every replica, backed by the latest-pulse store
	go func() {
		srv := server.New(a.store, a.cfg.PulseInterval)
		if err := server.Serve(ctx, a.cfg.GRPCAddr, srv); err != nil {
			a.logger.Error(a.tr.T("agent.grpc_stopped"), slog.Any("error", err))
		}
	}()

	if !a.cfg.LeaderElection {
		a.pulseLoop(ctx)
		return nil
	}

	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{Name: "kube-pulse-leader", Namespace: a.cfg.Namespace},
		Client:    a.clientset().CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{
			Identity: a.cfg.Identity,
		},
	}
	elector, err := leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
		Lock:            lock,
		LeaseDuration:   15 * time.Second,
		RenewDeadline:   10 * time.Second,
		RetryPeriod:     2 * time.Second,
		ReleaseOnCancel: true,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				a.logger.Info("became leader, starting pulse collection", slog.String("identity", a.cfg.Identity))
				a.pulseLoop(ctx)
			},
			OnStoppedLeading: func() {
				a.logger.Warn("lost leadership, stopping pulse collection", slog.String("identity", a.cfg.Identity))
			},
			OnNewLeader: func(identity string) {
				if identity != a.cfg.Identity {
					a.logger.Info("new leader elected", slog.String("leader", identity))
				}
			},
		},
	})
	if err != nil {
		return err
	}
	elector.Run(ctx)

	select {
	case <-ctx.Done():
		a.logger.Info(a.tr.T("agent.shutdown"))
		return nil
	}
}

// pulseLoop collects the pulse immediately and then on every tick until ctx
// is cancelled (e.g. on loss of leadership).
func (a *Agent) pulseLoop(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.PulseInterval)
	defer ticker.Stop()

	a.collect(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.collect(ctx)
		}
	}
}

// collect performs one collection round and stores the result.
func (a *Agent) collect(ctx context.Context) {
	p, err := pulse.Collect(ctx, a.clientset())
	if err != nil {
		a.logger.Warn(a.tr.T("agent.pulse_failed"), slog.Any("error", err))
		return
	}
	a.store.Set(p)
	a.logger.Info(a.tr.T("agent.pulse_collected"),
		slog.Int("pods_total", p.PodsTotal),
		slog.Int("pods_running", p.PodsRunning),
		slog.Int("pods_pending", p.PodsPending),
		slog.Int("pods_failed", p.PodsFailed),
		slog.Int("pods_succeeded", p.PodsSucceeded),
		slog.Int("pods_unknown", p.PodsUnknown),
		slog.Int("nodes_total", p.NodesTotal),
		slog.Int("nodes_ready", p.NodesReady),
	)
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "info":
		lvl = slog.LevelInfo
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
