// Package config loads the agent configuration from flags and environment.
package config

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds the runtime configuration of the kube-pulse agent.
type Config struct {
	// LogLevel is the minimum log level (debug, info, warn, error).
	LogLevel string
	// PulseInterval is the interval between pulse collection rounds.
	PulseInterval time.Duration
	// Kubeconfig is the path to a kubeconfig file; empty means in-cluster config.
	Kubeconfig string
	// GRPCAddr is the listen address of the Protobuf/gRPC API.
	GRPCAddr string
	// Lang is the message language (en, de); empty means en.
	Lang string
	// Namespace is the namespace for the leader-election Lease (and the agent's own resources).
	Namespace string
	// LeaderElection enables HA leader election (only the leader collects the pulse).
	LeaderElection bool
	// Identity is the unique name of this agent instance in the leader election.
	Identity string
}

// Load parses flags and environment variables into a Config.
// Environment variables take precedence over flags.
func Load() (Config, error) {
	cfg := Config{}

	fs := flag.NewFlagSet("kube-pulse", flag.ContinueOnError)
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "minimum log level (debug, info, warn, error)")
	fs.DurationVar(&cfg.PulseInterval, "pulse-interval", 30*time.Second, "interval between pulse collection rounds")
	fs.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "path to kubeconfig file (empty = in-cluster config)")
	fs.StringVar(&cfg.GRPCAddr, "grpc-addr", ":9090", "listen address of the gRPC PulseService API")
	fs.StringVar(&cfg.Lang, "lang", "en", "message language (en, de)")
	fs.StringVar(&cfg.Namespace, "namespace", defaultNamespace(), "namespace for the leader-election lease")
	fs.BoolVar(&cfg.LeaderElection, "leader-election", true, "enable HA leader election (only the leader collects the pulse)")
	fs.StringVar(&cfg.Identity, "identity", defaultIdentity(), "unique identity of this agent in the leader election")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return Config{}, err
	}

	if v := os.Getenv("KUBE_PULSE_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
	}
	if v := os.Getenv("KUBE_PULSE_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("KUBE_PULSE_INTERVAL: %w", err)
		}
		cfg.PulseInterval = d
	}
	if v := os.Getenv("KUBECONFIG"); v != "" {
		cfg.Kubeconfig = v
	}
	if v := os.Getenv("KUBE_PULSE_GRPC_ADDR"); v != "" {
		cfg.GRPCAddr = v
	}
	if v := os.Getenv("KUBE_PULSE_LANG"); v != "" {
		cfg.Lang = v
	}
	if v := os.Getenv("KUBE_PULSE_NAMESPACE"); v != "" {
		cfg.Namespace = v
	}
	if v := os.Getenv("KUBE_PULSE_LEADER_ELECTION"); v != "" {
		cfg.LeaderElection = v == "true" || v == "1"
	}
	if v := os.Getenv("KUBE_PULSE_IDENTITY"); v != "" {
		cfg.Identity = v
	}

	if cfg.PulseInterval <= 0 {
		return Config{}, fmt.Errorf("pulse interval must be positive, got %s", cfg.PulseInterval)
	}
	return cfg, nil
}

// defaultNamespace returns the in-cluster serviceaccount namespace if present,
// otherwise "kube-pulse".
func defaultNamespace() string {
	if data, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil {
		if ns := strings.TrimSpace(string(data)); ns != "" {
			return ns
		}
	}
	return "kube-pulse"
}

// defaultIdentity returns hostname-pid as a unique instance identity.
func defaultIdentity() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}
