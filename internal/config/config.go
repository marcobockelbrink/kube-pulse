// Package config loads the agent configuration from flags and environment.
package config

import (
	"flag"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/labels"
)

// Config holds the runtime configuration of the kube-pulse agent.
type Config struct {
	// LogLevel is the minimum log level (debug, info, warn, error).
	LogLevel string
	// PulseInterval is the interval between pulse collection rounds.
	PulseInterval time.Duration
	// HideImages leaves container images out of the pulse.
	HideImages bool
	// NodeMetrics reads the current CPU and memory usage per node from the
	// metrics API (needs list on nodes.metrics.k8s.io).
	NodeMetrics bool
	// KubeletCerts says how the certificate check treats the kubelets: "on"
	// (read them), "no-egress" (the network policy blocks them: do not try)
	// or "off". Default "on"; env KUBE_PULSE_KUBELET_CERTS.
	KubeletCerts string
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

	// EnrollAddr is the listen address of the EnrollService (server TLS only).
	EnrollAddr string
	// EnrollCACert/EnrollCAKey are the intermediate enrollment CA (PEM); if
	// unset, the enrollment listener is not started.
	EnrollCACert, EnrollCAKey string
	// EnrollRatePerIP limits enrollment calls per source IP and minute.
	EnrollRatePerIP int
	// Invites switches the invitation login path on (needs the enrollment CA).
	Invites bool
	// OIDCCA is an optional PEM bundle to trust for the OIDC issuers (dev);
	// empty = system CAs.
	OIDCCA string

	// PodNamespace is the namespace of this pod (env POD_NAMESPACE, from the
	// downward API); empty disables the sibling lookup.
	PodNamespace string
	// PeerSelector is the label selector of the sibling replicas in
	// PodNamespace; empty disables the sibling lookup.
	PeerSelector string

	// PushKeyFile is the file with the 64-hex-character push key; together
	// with RelayURL it switches push notifications on. Both empty = push off.
	PushKeyFile string
	// RelayURL is the https:// base URL of the push relay.
	RelayURL string

	// ProxyProtocolFrom lists the networks of the reverse proxies in front of
	// the agent. Their connections must start with a PROXY protocol line, and
	// the client address named there counts for limits and the audit log.
	// Empty = off: no PROXY line is ever read. Comma-separated CIDRs, checked
	// by Load; ProxyNetworks returns them parsed.
	ProxyProtocolFrom string
}

// ProxyNetworks returns ProxyProtocolFrom as networks (nil = off).
func (c Config) ProxyNetworks() []netip.Prefix {
	nets, _ := parseProxyProtocolFrom(c.ProxyProtocolFrom)
	return nets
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
	cfg := Config{KubeletCerts: "on"}
	fs := flag.NewFlagSet("kube-pulse", flag.ContinueOnError)
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "minimum log level (debug, info, warn, error)")
	fs.DurationVar(&cfg.PulseInterval, "pulse-interval", 30*time.Second, "interval between pulse collection rounds")
	fs.BoolVar(&cfg.HideImages, "hide-images", false, "leave container images of problem pods out of the pulse")
	fs.BoolVar(&cfg.NodeMetrics, "node-metrics", true, "read CPU and memory usage per node from the metrics API")
	fs.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "path to kubeconfig file (empty = in-cluster config)")
	fs.StringVar(&cfg.GRPCAddr, "grpc-addr", ":9090", "listen address of the gRPC PulseService API")
	fs.StringVar(&cfg.Lang, "lang", "en", "message language (en, de)")
	fs.StringVar(&cfg.TLSCert, "tls-cert", "/etc/kube-pulse/tls/tls.crt", "server certificate (PEM)")
	fs.StringVar(&cfg.TLSKey, "tls-key", "/etc/kube-pulse/tls/tls.key", "server private key (PEM)")
	fs.StringVar(&cfg.ClientCA, "client-ca", "/etc/kube-pulse/client-ca/ca.crt", "CA (PEM) of the device certificates (mTLS)")
	fs.IntVar(&cfg.MaxConnsPerIP, "max-conns-per-ip", 64, "concurrent gRPC connections per source IP (IPv6 /64); raise behind a load balancer without client IP preservation")
	fs.StringVar(&cfg.EnrollAddr, "enroll-addr", ":9443", "listen address of the device enrollment API (server TLS, no client certificate)")
	fs.StringVar(&cfg.EnrollCACert, "enroll-ca-cert", "", "intermediate enrollment CA certificate (PEM); empty = no enrollment listener")
	fs.StringVar(&cfg.EnrollCAKey, "enroll-ca-key", "", "intermediate enrollment CA key (PEM)")
	fs.IntVar(&cfg.EnrollRatePerIP, "enroll-rate-per-ip", 30, "enrollment calls per source IP and minute")
	fs.BoolVar(&cfg.Invites, "invites", false, "enable the invitation login path (requires the enrollment CA)")
	fs.StringVar(&cfg.OIDCCA, "oidc-ca", "", "PEM bundle trusted for OIDC issuers (empty = system CAs)")
	fs.StringVar(&cfg.OIDCConfig, "oidc-config", "/etc/kube-pulse/oidc/issuers.yaml", "YAML file with the trusted OIDC issuers")
	fs.StringVar(&cfg.PeerSelector, "peer-selector", "", "label selector of the sibling replicas in the pod namespace (empty = no sibling lookup)")
	fs.StringVar(&cfg.PushKeyFile, "push-key-file", "", "file with the push key (64 hex characters); empty = push off")
	fs.StringVar(&cfg.RelayURL, "relay-url", "", "https:// base URL of the push relay; empty = push off")
	fs.StringVar(&cfg.ProxyProtocolFrom, "proxy-protocol-from", "", "comma-separated networks (CIDR) of the reverse proxies in front of the agent; their connections must start with a PROXY protocol line naming the client; empty = off")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// applyEnv overrides cfg with non-empty environment variables.
func applyEnv(cfg *Config) error {
	for env, dst := range map[string]*string{
		"KUBE_PULSE_LOG_LEVEL":           &cfg.LogLevel,
		"KUBECONFIG":                     &cfg.Kubeconfig,
		"KUBE_PULSE_GRPC_ADDR":           &cfg.GRPCAddr,
		"KUBE_PULSE_LANG":                &cfg.Lang,
		"KUBE_PULSE_TLS_CERT":            &cfg.TLSCert,
		"KUBE_PULSE_TLS_KEY":             &cfg.TLSKey,
		"KUBE_PULSE_CLIENT_CA":           &cfg.ClientCA,
		"KUBE_PULSE_OIDC_CONFIG":         &cfg.OIDCConfig,
		"KUBE_PULSE_ENROLL_ADDR":         &cfg.EnrollAddr,
		"KUBE_PULSE_ENROLL_CA_CERT":      &cfg.EnrollCACert,
		"KUBE_PULSE_ENROLL_CA_KEY":       &cfg.EnrollCAKey,
		"KUBE_PULSE_OIDC_CA":             &cfg.OIDCCA,
		"KUBE_PULSE_PEER_SELECTOR":       &cfg.PeerSelector,
		"POD_NAMESPACE":                  &cfg.PodNamespace,
		"KUBE_PULSE_PUSH_KEY_FILE":       &cfg.PushKeyFile,
		"KUBE_PULSE_RELAY_URL":           &cfg.RelayURL,
		"KUBE_PULSE_PROXY_PROTOCOL_FROM": &cfg.ProxyProtocolFrom,
	} {
		if v := os.Getenv(env); v != "" {
			*dst = v
		}
	}
	if v := os.Getenv("KUBE_PULSE_HIDE_IMAGES"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("KUBE_PULSE_HIDE_IMAGES: %w", err)
		}
		cfg.HideImages = b
	}
	if v := os.Getenv("KUBE_PULSE_NODE_METRICS"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("KUBE_PULSE_NODE_METRICS: %w", err)
		}
		cfg.NodeMetrics = b
	}
	if v := os.Getenv("KUBE_PULSE_KUBELET_CERTS"); v != "" {
		switch v {
		case "on", "no-egress", "off":
			cfg.KubeletCerts = v
		default:
			return fmt.Errorf("KUBE_PULSE_KUBELET_CERTS: must be on, no-egress or off, got %q", v)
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
	if v := os.Getenv("KUBE_PULSE_ENROLL_RATE_PER_IP"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("KUBE_PULSE_ENROLL_RATE_PER_IP: must be a positive number, got %q", v)
		}
		cfg.EnrollRatePerIP = n
	}
	return nil
}

// parseProxyProtocolFrom reads the list of trusted proxy networks. A trusted
// sender may name any client address, so the list has to be exact: networks
// only, in canonical form, and never one that covers every address.
func parseProxyProtocolFrom(v string) ([]netip.Prefix, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("proxy-protocol-from: %q is not a network in CIDR form (e.g. 10.244.0.0/16)", item)
		}
		if p.Addr().Is4In6() {
			return nil, fmt.Errorf("proxy-protocol-from: %q is an IPv4 network in IPv6 form, write it as IPv4", item)
		}
		if p != p.Masked() {
			return nil, fmt.Errorf("proxy-protocol-from: %q has host bits set, did you mean %s?", item, p.Masked())
		}
		if p.Bits() == 0 {
			return nil, fmt.Errorf("proxy-protocol-from: %q trusts every sender, so anyone could name a client address", item)
		}
		out = append(out, p)
	}
	return out, nil
}

func validate(cfg Config) error {
	if _, err := parseProxyProtocolFrom(cfg.ProxyProtocolFrom); err != nil {
		return err
	}
	if (cfg.EnrollCACert == "") != (cfg.EnrollCAKey == "") {
		return fmt.Errorf("enroll-ca-cert and enroll-ca-key must be set together")
	}
	if cfg.Invites && cfg.EnrollCACert == "" {
		return fmt.Errorf("invites require enroll-ca-cert and enroll-ca-key")
	}
	if cfg.EnrollRatePerIP <= 0 {
		return fmt.Errorf("enroll-rate-per-ip must be positive, got %d", cfg.EnrollRatePerIP)
	}
	if cfg.MaxConnsPerIP <= 0 {
		return fmt.Errorf("max-conns-per-ip must be positive, got %d", cfg.MaxConnsPerIP)
	}
	if cfg.PulseInterval <= 0 {
		return fmt.Errorf("pulse interval must be positive, got %s", cfg.PulseInterval)
	}
	if _, err := labels.Parse(cfg.PeerSelector); err != nil {
		return fmt.Errorf("peer-selector: %w", err)
	}
	if (cfg.PushKeyFile == "") != (cfg.RelayURL == "") {
		return fmt.Errorf("push-key-file and relay-url must be set together")
	}
	if cfg.RelayURL != "" {
		if u, err := url.Parse(cfg.RelayURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("relay-url must be an https:// URL")
		} else if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(cfg.RelayURL, "#") {
			return fmt.Errorf("relay-url must be an https:// URL without credentials, query or fragment")
		}
	}
	return nil
}
