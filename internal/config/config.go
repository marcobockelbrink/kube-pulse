// Package config loads the agent configuration from flags and environment.
package config

import (
	"flag"
	"fmt"
	"os"
	"strconv"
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

	// TLSCert and TLSKey are the server certificate and key (PEM).
	TLSCert, TLSKey string
	// ClientCA is the CA (PEM) that signs device certificates (mTLS).
	ClientCA string
	// OIDCConfig is the YAML file listing the trusted OIDC issuers.
	OIDCConfig string
	// MaxConnsPerIP caps concurrent connections per source IP (IPv6: per /64).
	MaxConnsPerIP int
}

// Load parses flags and environment variables into a Config.
// Environment variables take precedence over flags.
func Load() (Config, error) {
	cfg, err := parseFlags(os.Args[1:])
	if err != nil {
		return Config{}, err
	}
	if err := applyEnv(&cfg); err != nil {
		return Config{}, err
	}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func parseFlags(args []string) (Config, error) {
	cfg := Config{}
	fs := flag.NewFlagSet("kube-pulse", flag.ContinueOnError)
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "minimum log level (debug, info, warn, error)")
	fs.DurationVar(&cfg.PulseInterval, "pulse-interval", 30*time.Second, "interval between pulse collection rounds")
	fs.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "path to kubeconfig file (empty = in-cluster config)")
	fs.StringVar(&cfg.GRPCAddr, "grpc-addr", ":9090", "listen address of the gRPC PulseService API")
	fs.StringVar(&cfg.Lang, "lang", "en", "message language (en, de)")
	fs.StringVar(&cfg.TLSCert, "tls-cert", "/etc/kube-pulse/tls/tls.crt", "server certificate (PEM)")
	fs.StringVar(&cfg.TLSKey, "tls-key", "/etc/kube-pulse/tls/tls.key", "server private key (PEM)")
	fs.StringVar(&cfg.ClientCA, "client-ca", "/etc/kube-pulse/client-ca/ca.crt", "CA (PEM) of the device certificates (mTLS)")
	fs.IntVar(&cfg.MaxConnsPerIP, "max-conns-per-ip", 64, "concurrent gRPC connections per source IP (IPv6 /64); raise behind a load balancer without client IP preservation")
	fs.StringVar(&cfg.OIDCConfig, "oidc-config", "/etc/kube-pulse/oidc/issuers.yaml", "YAML file with the trusted OIDC issuers")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// applyEnv overrides cfg with non-empty environment variables.
func applyEnv(cfg *Config) error {
	for env, dst := range map[string]*string{
		"KUBE_PULSE_LOG_LEVEL":   &cfg.LogLevel,
		"KUBECONFIG":             &cfg.Kubeconfig,
		"KUBE_PULSE_GRPC_ADDR":   &cfg.GRPCAddr,
		"KUBE_PULSE_LANG":        &cfg.Lang,
		"KUBE_PULSE_TLS_CERT":    &cfg.TLSCert,
		"KUBE_PULSE_TLS_KEY":     &cfg.TLSKey,
		"KUBE_PULSE_CLIENT_CA":   &cfg.ClientCA,
		"KUBE_PULSE_OIDC_CONFIG": &cfg.OIDCConfig,
	} {
		if v := os.Getenv(env); v != "" {
			*dst = v
		}
	}
	if v := os.Getenv("KUBE_PULSE_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("KUBE_PULSE_INTERVAL: %w", err)
		}
		cfg.PulseInterval = d
	}
	if v := os.Getenv("KUBE_PULSE_MAX_CONNS_PER_IP"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("KUBE_PULSE_MAX_CONNS_PER_IP: must be a positive number, got %q", v)
		}
		cfg.MaxConnsPerIP = n
	}
	return nil
}

func validate(cfg Config) error {
	if cfg.MaxConnsPerIP <= 0 {
		return fmt.Errorf("max-conns-per-ip must be positive, got %d", cfg.MaxConnsPerIP)
	}
	if cfg.PulseInterval <= 0 {
		return fmt.Errorf("pulse interval must be positive, got %s", cfg.PulseInterval)
	}
	return nil
}
