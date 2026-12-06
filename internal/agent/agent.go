// Package agent implements the kube-pulse agent lifecycle.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/config"
	"github.com/kubemobadmin/kube-pulse/internal/i18n"
	"github.com/kubemobadmin/kube-pulse/internal/kube"
	"github.com/kubemobadmin/kube-pulse/internal/pulse"
	"github.com/kubemobadmin/kube-pulse/internal/server"
)

// Agent is the kube-pulse agent. Every replica collects the pulse into its
// own latest-pulse store and serves the gRPC API from it.
type Agent struct {
	cfg    config.Config
	logger *slog.Logger
	tr     *i18n.Translator
	store  *pulse.Store

	mu sync.RWMutex         // guards cs (read by the gRPC server goroutine)
	cs kubernetes.Interface // nil until the first successful connect

	oidcClient *http.Client // HTTP client for OIDC discovery/JWKS (nil = default)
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
		slog.String("tls_cert", a.cfg.TLSCert),
		slog.String("client_ca", a.cfg.ClientCA),
		slog.String("oidc_config", a.cfg.OIDCConfig),
	)

	// Security material is mandatory: without server certificate, client CA
	// and OIDC issuers the agent refuses to start (no plaintext mode).
	reloader, err := server.NewCertReloader(a.cfg.TLSCert, a.cfg.TLSKey, a.cfg.ClientCA, a.logger)
	if err != nil {
		return fmt.Errorf("TLS: %w", err)
	}
	issuers, err := auth.LoadIssuers(a.cfg.OIDCConfig)
	if err != nil {
		return err
	}

	// Bind the gRPC port first so a taken port fails the agent right away
	// instead of leaving it running without its API.
	lis, err := net.Listen("tcp", a.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("gRPC listen on %s: %w", a.cfg.GRPCAddr, err)
	}

	// connect to the API server (retry until connected or ctx done)
	for a.clientset() == nil {
		cs, err := kube.NewClientset(a.cfg.Kubeconfig)
		if err != nil {
			a.logger.Warn(a.tr.T("agent.client_missing"), slog.Any("error", err))
			select {
			case <-ctx.Done():
				_ = lis.Close()
				return nil
			case <-time.After(a.cfg.PulseInterval):
				continue
			}
		}
		a.setClientset(cs)
		a.logger.Info(a.tr.T("agent.connected"))
	}

	// gRPC API is served on every replica, backed by the latest-pulse store.
	// If it stops with an error, the whole agent stops with that error.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	serveErr := make(chan error, 1)
	go reloader.Run(ctx, 30*time.Second)
	authn := auth.NewAuthenticator(
		auth.NewVerifier(ctx, issuers, a.oidcClient),
		auth.NewSARAuthorizer(a.clientset()),
		nil,
	)
	sec := server.Security{TLS: reloader.TLSConfig(), Auth: authn, Logger: a.logger, MaxConnsPerIP: a.cfg.MaxConnsPerIP}
	go func() {
		srv := server.New(a.store, a.cfg.PulseInterval)
		if err := server.Serve(ctx, lis, srv, sec); err != nil {
			a.logger.Error(a.tr.T("agent.grpc_stopped"), slog.Any("error", err))
			serveErr <- err
			cancel()
		}
	}()

	// Every replica collects on its own: the agent only reads, so there is
	// nothing that must happen exactly once (no leader election, ADR-001).
	a.pulseLoop(ctx)

	select {
	case err := <-serveErr:
		return fmt.Errorf("gRPC server: %w", err)
	default:
		a.logger.Info(a.tr.T("agent.shutdown"))
		return nil
	}
}

// pulseLoop collects the pulse immediately and then on every tick until ctx
// is cancelled.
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
