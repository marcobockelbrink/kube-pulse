// Command kubepulse is the reference client for the kube-pulse agent:
//
//	kubepulse login  --issuer URL [--client-id kube-pulse] [--fresh] [--oidc-ca FILE]
//	kubepulse enroll --addr HOST:9443 [--server-ca FILE] [--server-name NAME]
//	kubepulse get    --addr HOST:9090 [--server-ca FILE] [--server-name NAME]
//	kubepulse watch  --addr HOST:9090 [--server-ca FILE] [--server-name NAME]
//	kubepulse events --addr HOST:9090 [--since RFC3339|DURATION] [--server-ca FILE] [--server-name NAME]
//	kubepulse setup-link --name N --addr H:9090 --enroll-addr H:9443 --issuer URL --server-ca FILE [--client-id ID] [--embed-ca] [--qr]
//	kubepulse invite <person> --name N --addr H:9090 --enroll-addr H:9443 --server-ca FILE [--valid 15m] [--no-binding] [--qr]
//	kubepulse invite list | invite revoke <person> [--device ID]
//	kubepulse device revoke <serial> [--valid 30d]
//	kubepulse --version | version
//
// invite and device use the admin's kubeconfig (--kubeconfig, --context,
// --namespace kube-pulse) and never contact the agent.
//
// Credentials are kept in ~/.config/kubepulse (0700/0600). Developer tool:
// on phones the device key lives in the Secure Enclave / Android Keystore.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"time"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/cli"
	"github.com/kubemobadmin/kube-pulse/internal/kube"
	"github.com/kubemobadmin/kube-pulse/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintf(os.Stderr, "kubepulse: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: kubepulse login|enroll|get|watch|events|setup-link|invite|device [flags] | --version")
	os.Exit(2)
}

func run(ctx context.Context, cmd string, args []string) error {
	switch cmd {
	case "--version", "-version", "version":
		_, err := fmt.Fprintf(os.Stdout, "kubepulse %s\n", version.Version)
		return err
	case "setup-link":
		return runSetupLink(args, os.Stdout)
	case "invite":
		return runInvite(ctx, args, os.Stdout, os.Stderr, kube.AdminClients, time.Now)
	case "device":
		return runDevice(ctx, args, os.Stdout, os.Stderr, kube.AdminClients, time.Now)
	}
	st, err := cli.DefaultStore()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	issuer := fs.String("issuer", "", "OIDC issuer URL (login, enroll; get/watch: must match the stored login)")
	clientID := fs.String("client-id", "kube-pulse", "OIDC client ID (login)")
	fresh := fs.Bool("fresh", false, "force a new authentication at the IdP (login)")
	allowUnbound := fs.Bool("allow-unbound-token", false, "accept a token the issuer does not bind to the device key (no DPoP; only for issuers with dpop: optional) (login, enroll)")
	oidcCA := fs.String("oidc-ca", "", "PEM bundle trusted for the OIDC issuer (empty = system CAs)")
	addr := fs.String("addr", "", "agent address host:port")
	serverCA := fs.String("server-ca", "", "PEM CA of the agent's server certificate (empty = system CAs)")
	serverName := fs.String("server-name", "", "expected server name (default: host of --addr)")
	since := fs.String("since", "", "events: only entries since this time (RFC3339, or a duration like 2h)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	httpClient, err := oidcHTTPClient(*oidcCA)
	if err != nil {
		return err
	}

	switch cmd {
	case "login":
		if *issuer == "" {
			return errors.New("--issuer is required")
		}
		return login(ctx, st, cli.LoginConfig{Issuer: *issuer, ClientID: *clientID, Fresh: *fresh, AllowUnbound: *allowUnbound, HTTPClient: httpClient, OpenBrowser: openBrowser})
	case "enroll", "get", "watch", "events":
		if *addr == "" {
			return errors.New("--addr is required")
		}
	default:
		usage()
	}

	switch cmd {
	case "enroll":
		access, idToken, err := cli.FreshAccessToken(ctx, st, cli.LoginConfig{Issuer: *issuer, ClientID: *clientID, AllowUnbound: *allowUnbound, HTTPClient: httpClient, OpenBrowser: openBrowser})
		if err != nil {
			return err
		}
		tlsCfg, err := cli.ServerTLS(*serverCA, *serverName, nil)
		if err != nil {
			return err
		}
		notAfter, err := cli.Enroll(ctx, st, *addr, tlsCfg, access, idToken)
		if err != nil {
			return err
		}
		fmt.Printf("Device enrolled, certificate valid until %s\n", notAfter.Local().Format(time.DateTime))
		return nil
	case "get", "watch", "events":
		dev, err := st.LoadDevice()
		if err != nil {
			return fmt.Errorf("no device certificate (kubepulse enroll): %w", err)
		}
		warnExpiry(dev)
		tlsCfg, err := cli.ServerTLS(*serverCA, *serverName, &dev)
		if err != nil {
			return err
		}
		tokenFn := func(ctx context.Context) (string, error) {
			tok, err := cli.CurrentTokenFor(ctx, st, httpClient, *issuer, nil) // --issuer set: must match the session
			if err != nil {
				return "", err
			}
			return tok.AccessToken, nil
		}
		if cmd == "events" {
			sinceT, err := parseSince(*since, time.Now())
			if err != nil {
				return err
			}
			access, err := tokenFn(ctx)
			if err != nil {
				return err
			}
			resp, err := cli.ListEvents(ctx, *addr, tlsCfg, access, sinceT)
			if err != nil {
				return err
			}
			fmt.Println(cli.FormatEvents(resp))
			return nil
		}
		if cmd == "get" {
			access, err := tokenFn(ctx)
			if err != nil {
				return err
			}
			p, err := cli.GetPulse(ctx, *addr, tlsCfg, access)
			if err != nil {
				return err
			}
			printPulse(p)
			return nil
		}
		return cli.WatchWithRefresh(ctx, *addr, tlsCfg, tokenFn, printPulse, time.Second)
	}
	return nil
}

// parseSince accepts an RFC3339 time or a duration ("2h" = two hours before
// now); empty means no lower bound (zero time).
func parseSince(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("--since %q: expected RFC3339 time or positive duration like 2h", s)
}

func login(ctx context.Context, st *cli.Store, cfg cli.LoginConfig) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	key, err := st.Key() // created before the first login, reused afterwards
	if err != nil {
		return err
	}
	cfg.Key = key
	tok, err := cli.Login(ctx, cfg)
	if err != nil {
		return err
	}
	if err := st.SaveSession(cli.NewSession(cfg, tok)); err != nil {
		return err
	}
	fmt.Println("Angemeldet.")
	return nil
}

func oidcHTTPClient(caFile string) (*http.Client, error) {
	if caFile == "" {
		return nil, nil
	}
	pemData, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("%s: no certificate found", caFile)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}, nil
}

// checkBrowserURL allows only https URLs, plus http for loopback (local dev
// IdP). Anything else (file:, custom schemes, malformed) is refused before the
// URL reaches the OS browser opener.
func checkBrowserURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid URL %q", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		if host == "localhost" {
			return nil
		}
	}
	return fmt.Errorf("refusing to open non-https URL %q (only https, or http on loopback, allowed)", raw)
}

// openBrowser opens url in the system browser (no shell involved) and also
// prints it, in case no browser is available.
func openBrowser(raw string) error {
	if err := checkBrowserURL(raw); err != nil {
		fmt.Println("Log in with your browser (open this URL yourself):", raw)
		return err
	}
	fmt.Println("Log in with your browser:", raw)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", raw)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	if err := cmd.Start(); err != nil {
		fmt.Println("(Could not open the browser; please open the URL yourself)")
	}
	return nil
}

func warnExpiry(dev tls.Certificate) {
	if leaf, err := x509.ParseCertificate(dev.Certificate[0]); err == nil && time.Until(leaf.NotAfter) < 10*24*time.Hour {
		fmt.Fprintf(os.Stderr, "Note: the device certificate expires on %s; renew it with kubepulse enroll.\n", leaf.NotAfter.Local().Format(time.DateOnly))
	}
}

func printPulse(p *kubepulsev1.Pulse) {
	fmt.Println(cli.FormatPulse(p))
}
