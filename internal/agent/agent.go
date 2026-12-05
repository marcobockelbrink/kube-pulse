// Package agent implements the kube-pulse agent lifecycle.
package agent

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/config"
)

// Agent is the kube-pulse agent. It owns the pulse collection loop
// and shuts down gracefully when the context is cancelled.
type Agent struct {
	cfg    config.Config
	logger *slog.Logger
}

// New creates an Agent from the given configuration.
func New(cfg config.Config) *Agent {
	return &Agent{
		cfg:    cfg,
		logger: newLogger(cfg.LogLevel),
	}
}

// Run starts the agent and blocks until ctx is cancelled.
// Milestone 0/1: lifecycle only; the pulse loop is a placeholder.
func (a *Agent) Run(ctx context.Context) error {
	a.logger.Info("kube-pulse agent starting",
		slog.Duration("pulse_interval", a.cfg.PulseInterval),
		slog.String("kubeconfig", a.cfg.Kubeconfig),
	)

	ticker := time.NewTicker(a.cfg.PulseInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.logger.Info("shutdown signal received, stopping agent")
			return nil
		case <-ticker.C:
			a.pulse(ctx)
		}
	}
}

// pulse performs one collection round. Placeholder for Milestone 0/1.
func (a *Agent) pulse(ctx context.Context) {
	a.logger.Debug("pulse tick", slog.Time("time", time.Now()))
	// TODO(M1): list pods/nodes via client-go and compute cluster pulse.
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
