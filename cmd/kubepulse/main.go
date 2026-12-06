// Command kubepulse is the reference client for the kube-pulse agent:
//
//	kubepulse login  --issuer URL [--client-id kube-pulse] [--fresh] [--oidc-ca FILE]
//	kubepulse enroll --addr HOST:9443 [--server-ca FILE] [--server-name NAME]
//	kubepulse get    --addr HOST:9090 [--server-ca FILE] [--server-name NAME]
//	kubepulse watch  --addr HOST:9090 [--server-ca FILE] [--server-name NAME]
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
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"time"

	kubepulsev1 "github.com/kubemobadmin/kube-pulse/gen/kubepulse/v1"
	"github.com/kubemobadmin/kube-pulse/internal/cli"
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
	fmt.Fprintln(os.Stderr, "usage: kubepulse login|enroll|get|watch [flags]")
	os.Exit(2)
}

func run(ctx context.Context, cmd string, args []string) error {
	st, err := cli.DefaultStore()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	issuer := fs.String("issuer", "", "OIDC issuer URL (login)")
	clientID := fs.String("client-id", "kube-pulse", "OIDC client ID (login)")
	fresh := fs.Bool("fresh", false, "force a new authentication at the IdP (login)")
	oidcCA := fs.String("oidc-ca", "", "PEM bundle trusted for the OIDC issuer (empty = system CAs)")
	addr := fs.String("addr", "", "agent address host:port")
	serverCA := fs.String("server-ca", "", "PEM CA of the agent's server certificate (empty = system CAs)")
	serverName := fs.String("server-name", "", "expected server name (default: host of --addr)")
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
		return login(ctx, st, cli.LoginConfig{Issuer: *issuer, ClientID: *clientID, Fresh: *fresh, HTTPClient: httpClient, OpenBrowser: openBrowser})
	case "enroll", "get", "watch":
		if *addr == "" {
			return errors.New("--addr is required")
		}
	default:
		usage()
	}

	tok, err := cli.CurrentToken(ctx, st, httpClient)
	if err != nil {
		return err
	}
	switch cmd {
	case "enroll":
		access := tok.AccessToken
		if cli.NeedsFreshLogin(access, time.Now()) {
			fmt.Println("Für die Geräte-Anmeldung ist ein frischer Login nötig – Browser öffnet sich.")
			sess, err := st.LoadSession()
			if err != nil {
				return err
			}
			if err := login(ctx, st, cli.LoginConfig{Issuer: sess.Issuer, ClientID: sess.ClientID, Fresh: true, HTTPClient: httpClient, OpenBrowser: openBrowser}); err != nil {
				return err
			}
			if tok, err = cli.CurrentToken(ctx, st, httpClient); err != nil {
				return err
			}
			access = tok.AccessToken
		}
		tlsCfg, err := cli.ServerTLS(*serverCA, *serverName, nil)
		if err != nil {
			return err
		}
		notAfter, err := cli.Enroll(ctx, st, *addr, tlsCfg, access)
		if err != nil {
			return err
		}
		fmt.Printf("Gerät angemeldet, Zertifikat gültig bis %s\n", notAfter.Local().Format(time.DateTime))
		return nil
	case "get", "watch":
		dev, err := st.LoadDevice()
		if err != nil {
			return fmt.Errorf("no device certificate (kubepulse enroll): %w", err)
		}
		warnExpiry(dev)
		tlsCfg, err := cli.ServerTLS(*serverCA, *serverName, &dev)
		if err != nil {
			return err
		}
		if cmd == "get" {
			p, err := cli.GetPulse(ctx, *addr, tlsCfg, tok.AccessToken)
			if err != nil {
				return err
			}
			printPulse(p)
			return nil
		}
		return cli.WatchPulse(ctx, *addr, tlsCfg, tok.AccessToken, printPulse)
	}
	return nil
}

func login(ctx context.Context, st *cli.Store, cfg cli.LoginConfig) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	tok, err := cli.Login(ctx, cfg)
	if err != nil {
		return err
	}
	if err := st.SaveSession(cli.Session{Issuer: cfg.Issuer, ClientID: cfg.ClientID, Token: tok}); err != nil {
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

// openBrowser opens url in the system browser (no shell involved) and also
// prints it, in case no browser is available.
func openBrowser(url string) error {
	fmt.Println("Anmeldung im Browser:", url)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		fmt.Println("(Browser konnte nicht geöffnet werden – URL bitte manuell öffnen)")
	}
	return nil
}

func warnExpiry(dev tls.Certificate) {
	if leaf, err := x509.ParseCertificate(dev.Certificate[0]); err == nil && time.Until(leaf.NotAfter) < 10*24*time.Hour {
		fmt.Fprintf(os.Stderr, "Hinweis: Geräte-Zertifikat läuft am %s ab – kubepulse enroll erneuern.\n", leaf.NotAfter.Local().Format(time.DateOnly))
	}
}

func printPulse(p *kubepulsev1.Pulse) {
	fmt.Printf("%s  Pods: %d (running %d, pending %d, failed %d, succeeded %d, unknown %d)  Nodes: %d/%d ready\n",
		p.GetTimestamp().AsTime().Local().Format(time.TimeOnly), p.PodsTotal, p.PodsRunning, p.PodsPending,
		p.PodsFailed, p.PodsSucceeded, p.PodsUnknown, p.NodesReady, p.NodesTotal)
}
