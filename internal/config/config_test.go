package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

// Charakterisierungstests: halten das Verhalten von Load fest (Defaults,
// Flags, Env vor Flags, Fehler), damit Umbauten es nicht verändern.

func withArgs(t *testing.T, args ...string) {
	t.Helper()
	old := os.Args
	os.Args = append([]string{"kube-pulse"}, args...)
	t.Cleanup(func() { os.Args = old })
}

var allEnv = []string{"KUBE_PULSE_HIDE_IMAGES", "KUBE_PULSE_NODE_METRICS", "KUBE_PULSE_KUBELET_CERTS", "KUBE_PULSE_LOG_LEVEL", "KUBE_PULSE_INTERVAL", "KUBECONFIG", "KUBE_PULSE_GRPC_ADDR",
	"KUBE_PULSE_LANG", "KUBE_PULSE_TLS_CERT", "KUBE_PULSE_TLS_KEY", "KUBE_PULSE_CLIENT_CA",
	"KUBE_PULSE_OIDC_CONFIG", "KUBE_PULSE_MAX_CONNS_PER_IP", "KUBE_PULSE_ENROLL_ADDR", "KUBE_PULSE_ENROLL_CA_CERT",
	"KUBE_PULSE_ENROLL_CA_KEY", "KUBE_PULSE_ENROLL_RATE_PER_IP", "KUBE_PULSE_OIDC_CA",
	"KUBE_PULSE_PEER_SELECTOR", "POD_NAMESPACE", "KUBE_PULSE_PUSH_KEY_FILE", "KUBE_PULSE_RELAY_URL",
	"KUBE_PULSE_PROXY_PROTOCOL_FROM"}

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range allEnv {
		t.Setenv(k, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	withArgs(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{LogLevel: "info", PulseInterval: 30 * time.Second, GRPCAddr: ":9090", Lang: "en", NodeMetrics: true, KubeletCerts: "on",
		TLSCert: "/etc/kube-pulse/tls/tls.crt", TLSKey: "/etc/kube-pulse/tls/tls.key",
		ClientCA: "/etc/kube-pulse/client-ca/ca.crt", OIDCConfig: "/etc/kube-pulse/oidc/issuers.yaml", MaxConnsPerIP: 64,
		EnrollAddr: ":9443", EnrollRatePerIP: 30}
	if cfg != want {
		t.Errorf("defaults:\n got %+v\nwant %+v", cfg, want)
	}
}

func TestLoadFlags(t *testing.T) {
	clearEnv(t)
	withArgs(t, "--log-level", "debug", "--pulse-interval", "5s", "--kubeconfig", "/k", "--grpc-addr", "127.0.0.1:1",
		"--lang", "de", "--tls-cert", "/c", "--tls-key", "/k2", "--client-ca", "/ca", "--oidc-config", "/o", "--max-conns-per-ip", "3",
		"--enroll-addr", ":1", "--enroll-ca-cert", "/ec", "--enroll-ca-key", "/ek", "--enroll-rate-per-ip", "5", "--oidc-ca", "/oca",
		"--hide-images", "--node-metrics=false")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{LogLevel: "debug", PulseInterval: 5 * time.Second, Kubeconfig: "/k", GRPCAddr: "127.0.0.1:1", Lang: "de", HideImages: true, KubeletCerts: "on",
		TLSCert: "/c", TLSKey: "/k2", ClientCA: "/ca", OIDCConfig: "/o", MaxConnsPerIP: 3,
		EnrollAddr: ":1", EnrollCACert: "/ec", EnrollCAKey: "/ek", EnrollRatePerIP: 5, OIDCCA: "/oca"}
	if cfg != want {
		t.Errorf("flags:\n got %+v\nwant %+v", cfg, want)
	}
}

func TestLoadEnvOverridesFlags(t *testing.T) {
	clearEnv(t)
	withArgs(t, "--log-level", "debug", "--pulse-interval", "5s", "--kubeconfig", "/fk", "--grpc-addr", ":2", "--lang", "en",
		"--tls-cert", "/flag", "--tls-key", "/fkey", "--client-ca", "/fca", "--oidc-config", "/fo", "--max-conns-per-ip", "3")
	env := map[string]string{"KUBE_PULSE_LOG_LEVEL": "warn", "KUBE_PULSE_INTERVAL": "7s", "KUBECONFIG": "/env-k",
		"KUBE_PULSE_GRPC_ADDR": ":1", "KUBE_PULSE_LANG": "de", "KUBE_PULSE_TLS_CERT": "/env-c", "KUBE_PULSE_TLS_KEY": "/env-key",
		"KUBE_PULSE_CLIENT_CA": "/env-ca", "KUBE_PULSE_OIDC_CONFIG": "/env-o", "KUBE_PULSE_MAX_CONNS_PER_IP": "9",
		"KUBE_PULSE_ENROLL_ADDR": ":2", "KUBE_PULSE_ENROLL_CA_CERT": "/env-ec", "KUBE_PULSE_ENROLL_CA_KEY": "/env-ek",
		"KUBE_PULSE_ENROLL_RATE_PER_IP": "7", "KUBE_PULSE_OIDC_CA": "/env-oca"}
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{LogLevel: "warn", PulseInterval: 7 * time.Second, Kubeconfig: "/env-k", GRPCAddr: ":1", Lang: "de", NodeMetrics: true, KubeletCerts: "on",
		TLSCert: "/env-c", TLSKey: "/env-key", ClientCA: "/env-ca", OIDCConfig: "/env-o", MaxConnsPerIP: 9,
		EnrollAddr: ":2", EnrollCACert: "/env-ec", EnrollCAKey: "/env-ek", EnrollRatePerIP: 7, OIDCCA: "/env-oca"}
	if cfg != want {
		t.Errorf("env:\n got %+v\nwant %+v", cfg, want)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]struct {
		args []string
		env  map[string]string
		msg  string
	}{
		"unknown flag":           {args: []string{"--leader-election"}, msg: "flag provided but not defined: -leader-election"},
		"bad interval env":       {env: map[string]string{"KUBE_PULSE_INTERVAL": "soon"}, msg: `KUBE_PULSE_INTERVAL: time: invalid duration "soon"`},
		"zero interval flag":     {args: []string{"--pulse-interval", "0s"}, msg: "pulse interval must be positive, got 0s"},
		"negative interval env":  {env: map[string]string{"KUBE_PULSE_INTERVAL": "-1s"}, msg: "pulse interval must be positive, got -1s"},
		"conns env not a number": {env: map[string]string{"KUBE_PULSE_MAX_CONNS_PER_IP": "many"}, msg: `KUBE_PULSE_MAX_CONNS_PER_IP: must be a positive number, got "many"`},
		"conns env zero":         {env: map[string]string{"KUBE_PULSE_MAX_CONNS_PER_IP": "0"}, msg: `KUBE_PULSE_MAX_CONNS_PER_IP: must be a positive number, got "0"`},
		"conns flag zero":        {args: []string{"--max-conns-per-ip", "0"}, msg: "max-conns-per-ip must be positive, got 0"},
		"interval before conns":  {env: map[string]string{"KUBE_PULSE_INTERVAL": "soon", "KUBE_PULSE_MAX_CONNS_PER_IP": "x"}, msg: `KUBE_PULSE_INTERVAL: time: invalid duration "soon"`},
		"enroll rate env bad":    {env: map[string]string{"KUBE_PULSE_ENROLL_RATE_PER_IP": "0"}, msg: `KUBE_PULSE_ENROLL_RATE_PER_IP: must be a positive number, got "0"`},
		"enroll ca half":         {args: []string{"--enroll-ca-cert", "/x"}, msg: "enroll-ca-cert and enroll-ca-key must be set together"},
		"conns before interval":  {args: []string{"--max-conns-per-ip", "0", "--pulse-interval", "0s"}, msg: "max-conns-per-ip must be positive, got 0"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			clearEnv(t)
			withArgs(t, c.args...)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			cfg, err := Load()
			if err == nil || err.Error() != c.msg {
				t.Fatalf("error:\n got %v\nwant %s", err, c.msg)
			}
			if cfg != (Config{}) {
				t.Errorf("on error Load must return an empty Config, got %+v", cfg)
			}
		})
	}
}

// Verhalten: Der Selector der Geschwister-Replikas kommt per Flag oder Env
// (Env gewinnt), der eigene Namespace per POD_NAMESPACE; ein ungültiger
// Selector verhindert den Start.
func TestParsePeerSelectorFlagAndEnv(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--peer-selector", "app=a")
		t.Setenv("POD_NAMESPACE", "kp")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PeerSelector != "app=a" || cfg.PodNamespace != "kp" {
			t.Errorf("got selector %q namespace %q", cfg.PeerSelector, cfg.PodNamespace)
		}
	})
	t.Run("env wins over flag", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--peer-selector", "app=a")
		t.Setenv("KUBE_PULSE_PEER_SELECTOR", "app=b")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PeerSelector != "app=b" {
			t.Errorf("got %q, want app=b", cfg.PeerSelector)
		}
	})
	t.Run("invalid selector fails start", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--peer-selector", "app in (")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "peer-selector") {
			t.Errorf("want peer-selector error, got %v", err)
		}
	})
}

// Verhalten: Push braucht Schlüsseldatei und Relay-URL gemeinsam; nur eines
// von beiden verhindert den Start, beide leer heißt Push aus.
func TestConfigPushNeedsBothOrNeither(t *testing.T) {
	for name, args := range map[string][]string{
		"key file only": {"--push-key-file", "/k"},
		"relay only":    {"--relay-url", "https://relay.example.test"},
	} {
		t.Run(name, func(t *testing.T) {
			clearEnv(t)
			withArgs(t, args...)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "push-key-file and relay-url must be set together") {
				t.Fatalf("want 'must be set together', got %v", err)
			}
		})
	}
	t.Run("both, env wins", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--push-key-file", "/flag", "--relay-url", "https://flag.example.test")
		t.Setenv("KUBE_PULSE_PUSH_KEY_FILE", "/env")
		t.Setenv("KUBE_PULSE_RELAY_URL", "https://env.example.test")
		cfg, err := Load()
		if err != nil || cfg.PushKeyFile != "/env" || cfg.RelayURL != "https://env.example.test" {
			t.Fatalf("got %+v err=%v", cfg, err)
		}
	})
	t.Run("neither", func(t *testing.T) {
		clearEnv(t)
		withArgs(t)
		cfg, err := Load()
		if err != nil || cfg.PushKeyFile != "" || cfg.RelayURL != "" {
			t.Fatalf("got %+v err=%v", cfg, err)
		}
	})
}

// Verhalten: Der Relay wird nur über HTTPS erreicht; http:// und Unsinn
// verhindern den Start.
func TestConfigRelayURLMustBeHTTPS(t *testing.T) {
	for _, u := range []string{"http://relay.example.test", "relay.example.test", "ftp://x", "https://",
		"https://user:pw@relay.example.test", "https://relay.example.test/?q=1", "https://relay.example.test/#frag"} {
		t.Run(u, func(t *testing.T) {
			clearEnv(t)
			withArgs(t, "--push-key-file", "/k", "--relay-url", u)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "relay-url must be an https:// URL") {
				t.Fatalf("want https error, got %v", err)
			}
		})
	}
}

// Verhalten: Einladungen brauchen die Enrollment-CA (wie das Chart): --invites
// ohne --enroll-ca-cert/--enroll-ca-key verhindert den Start.
func TestInvitesRequireEnrollCA(t *testing.T) {
	t.Run("without CA", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--invites")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "invites") {
			t.Fatalf("want a configuration error mentioning invites, got %v", err)
		}
	})
	t.Run("with CA", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--invites", "--enroll-ca-cert", "/c", "--enroll-ca-key", "/k")
		cfg, err := Load()
		if err != nil || !cfg.Invites {
			t.Fatalf("got %+v err=%v", cfg, err)
		}
	})
}

func TestHideImagesFromEnv(t *testing.T) {
	clearEnv(t)
	withArgs(t)
	t.Setenv("KUBE_PULSE_HIDE_IMAGES", "true")
	cfg, err := Load()
	if err != nil || !cfg.HideImages {
		t.Errorf("HideImages = %v, err %v", cfg.HideImages, err)
	}
	t.Setenv("KUBE_PULSE_HIDE_IMAGES", "ja")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "KUBE_PULSE_HIDE_IMAGES") {
		t.Errorf("want an error naming the variable, got %v", err)
	}
}

// Verhalten: Die vertrauten Absender des PROXY-Protokolls kommen als Liste von
// Netzen; ohne Angabe ist es aus. Die Umgebungsvariable geht vor.
func TestProxyProtocolFrom(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		clearEnv(t)
		withArgs(t)
		cfg, err := Load()
		if err != nil || len(cfg.ProxyNetworks()) != 0 {
			t.Fatalf("got %v err=%v", cfg.ProxyNetworks(), err)
		}
	})
	t.Run("flag", func(t *testing.T) {
		clearEnv(t)
		withArgs(t, "--proxy-protocol-from", "10.244.0.0/16, fd00:10::/48")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, p := range cfg.ProxyNetworks() {
			got = append(got, p.String())
		}
		if strings.Join(got, " ") != "10.244.0.0/16 fd00:10::/48" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("env wins", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("KUBE_PULSE_PROXY_PROTOCOL_FROM", "192.168.7.0/24")
		withArgs(t, "--proxy-protocol-from", "10.244.0.0/16")
		cfg, err := Load()
		if err != nil || len(cfg.ProxyNetworks()) != 1 || cfg.ProxyNetworks()[0].String() != "192.168.7.0/24" {
			t.Fatalf("got %v err=%v", cfg.ProxyNetworks(), err)
		}
	})
}

// Verhalten: Ein vertrauter Absender darf eine beliebige Client-Adresse nennen.
// Deshalb startet der Agent nicht mit einer Angabe, die kein Netz ist, und nicht
// mit einem Netz, das alle Adressen umfasst.
func TestProxyProtocolFromRejectsUnsafeValues(t *testing.T) {
	for name, v := range map[string]string{
		"not a network":   "traefik",
		"address only":    "10.244.0.7",
		"everyone v4":     "0.0.0.0/0",
		"everyone v6":     "::/0",
		"one bad of two":  "10.244.0.0/16,nope",
		"host bits set":   "10.244.0.7/16",
		"empty list item": "10.244.0.0/16,,10.245.0.0/16",
		"v4 in v6 form":   "::ffff:10.244.0.0/112",
	} {
		t.Run(name, func(t *testing.T) {
			clearEnv(t)
			withArgs(t, "--proxy-protocol-from", v)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "proxy-protocol-from") {
				t.Fatalf("want a configuration error naming proxy-protocol-from, got %v", err)
			}
		})
	}
}

// Verhalten: KUBE_PULSE_KUBELET_CERTS nimmt on, no-egress oder off; jeder
// andere Wert (auch ein Tippfehler) stoppt den Start mit klarer Meldung.
func TestKubeletCertsEnv(t *testing.T) {
	for _, mode := range []string{"on", "no-egress", "off"} {
		clearEnv(t)
		withArgs(t)
		t.Setenv("KUBE_PULSE_KUBELET_CERTS", mode)
		cfg, err := Load()
		if err != nil || cfg.KubeletCerts != mode {
			t.Errorf("%s: got %q, err %v", mode, cfg.KubeletCerts, err)
		}
	}
	for _, bad := range []string{"true", "ON", "no_egress", "auto"} {
		clearEnv(t)
		withArgs(t)
		t.Setenv("KUBE_PULSE_KUBELET_CERTS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "KUBE_PULSE_KUBELET_CERTS") {
			t.Errorf("%q: want error naming KUBE_PULSE_KUBELET_CERTS, got %v", bad, err)
		}
	}
}
