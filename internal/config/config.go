// Package config loads the agent configuration from flags and environment.
package config

import (
	"flag"
	"fmt"
	"os"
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

	if cfg.PulseInterval <= 0 {
		return Config{}, fmt.Errorf("pulse interval must be positive, got %s", cfg.PulseInterval)
	}
	return cfg, nil
}
