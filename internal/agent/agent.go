// Package agent implements the kube-pulse agent lifecycle.
package agent

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/i18n"
	"github.com/kubemobadmin/kube-pulse/internal/kube"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/server"
)

// Agent is the kube-pulse agent. It owns the pulse collection loop
// and shuts down gracefully when the context is cancelled.
type Agent struct {
	cfg    config.Config
	logger *slog.Logger
	tr     *i18n.Translator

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
	}, nil
}

// Run starts the agent and blocks until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info(a.tr.T("agent.starting"),
		slog.Duration("pulse_interval", a.cfg.PulseInterval),
		slog.String("kubeconfig", a.cfg.Kubeconfig),
		slog.String("grpc_addr", a.cfg.GRPCAddr),
		slog.String("lang", a.tr.Lang()),
	)

	go func() {
		srv := server.New(a.clientset, a.cfg.PulseInterval)
		if err := server.Serve(ctx, a.cfg.GRPCAddr, srv); err != nil {
			a.logger.Error(a.tr.T("agent.grpc_stopped"), slog.Any("error", err))
		}
	}()

	ticker := time.NewTicker(a.cfg.PulseInterval)
	defer ticker.Stop()

	// first pulse immediately, then on every tick
	a.pulse(ctx)
	for {
		select {
		case <-ctx.Done():
			a.logger.Info(a.tr.T("agent.shutdown"))
			return nil
		case <-ticker.C:
			a.pulse(ctx)
		}
	}
}

// pulse performs one collection round. The Kubernetes client is (re)built
// lazily so a temporarily unreachable API server only skips ticks.
func (a *Agent) pulse(ctx context.Context) {
	if a.clientset() == nil {
		cs, err := kube.NewClientset(a.cfg.Kubeconfig)
		if err != nil {
			a.logger.Warn(a.tr.T("agent.client_missing"), slog.Any("error", err))
			return
		}
		a.setClientset(cs)
		a.logger.Info(a.tr.T("agent.connected"))
	}

	p, err := pulse.Collect(ctx, a.clientset())
	if err != nil {
		a.logger.Warn(a.tr.T("agent.pulse_failed"), slog.Any("error", err))
		return
	}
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
