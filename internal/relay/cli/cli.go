// Package cli ist die Befehlszeile des Relays:
//
//	relay serve [--listen :8080] [--data /data] [--trusted-proxies CIDRs] [--public-url URL]
//	            [--cve-every 6h] [--cve-osv-url URL] [--cve-feed-url URL]
//	            [--releases-every 6h] [--releases-schedule-url URL] [--releases-eol-url URL]
//	relay feedback list [--data DIR]
//	relay feedback show <nr> [--data DIR] [--out DIR]
//	relay feedback delete <nr> [--data DIR]
//
// Umgebung: RELAY_LISTEN, RELAY_DATA, RELAY_TRUSTED_PROXIES, RELAY_PUBLIC_URL
// (öffentliche Adresse für die Selbstprüfung, siehe selfcheck),
// RELAY_CVE_EVERY (Abstand der CVE-Abrufe, 0 = aus), RELAY_CVE_OSV_URL und
// RELAY_CVE_FEED_URL (Quellen der CVE-Liste), RELAY_RELEASES_EVERY,
// RELAY_RELEASES_SCHEDULE_URL und RELAY_RELEASES_EOL_URL (dasselbe für die
// Liste der Kubernetes-Versionen); für Push
// RELAY_APNS_KEY_FILE, RELAY_APNS_KEY_ID, RELAY_APNS_TEAM_ID,
// RELAY_APNS_TOPIC (alle vier oder keine) und RELAY_FCM_CREDENTIALS_FILE
// (Dienstkonto-JSON für Android). Ohne beides antworten die Push-Endpunkte
// 503; fehlt eines, nimmt der Relay nur Anmeldungen dieser Plattform nicht an.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kubemobadmin/kube-pulse/internal/relay/apns"
	"github.com/kubemobadmin/kube-pulse/internal/relay/clientip"
	"github.com/kubemobadmin/kube-pulse/internal/relay/cvefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/deliver"
	"github.com/kubemobadmin/kube-pulse/internal/relay/fcm"
	"github.com/kubemobadmin/kube-pulse/internal/relay/releasefeed"
	"github.com/kubemobadmin/kube-pulse/internal/relay/server"
	"github.com/kubemobadmin/kube-pulse/internal/relay/store"
)

const prefix = "kube-pulse-relay: "

const usage = `usage:
  relay serve [--listen :8080] [--data /data] [--trusted-proxies CIDRs] [--public-url URL]
              [--cve-every 6h] [--cve-osv-url URL] [--cve-feed-url URL]
              [--releases-every 6h] [--releases-schedule-url URL] [--releases-eol-url URL]
  relay feedback list [--data DIR]
  relay feedback show <nr> [--data DIR] [--out DIR]
  relay feedback delete <nr> [--data DIR]
`

// Run führt einen Befehl aus und liefert den Exit-Code (0 ok, 1 Fehler,
// 2 falscher Aufruf).
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, prefix+"missing command\n"+usage)
		return 2
	}
	switch args[0] {
	case "serve":
		return serve(args[1:], stderr)
	case "feedback":
		if len(args) < 2 {
			fmt.Fprint(stderr, prefix+"missing feedback command\n"+usage)
			return 2
		}
		switch args[1] {
		case "list":
			return list(args[2:], stdout, stderr)
		case "show":
			return show(args[2:], stdout, stderr)
		case "delete":
			return del(args[2:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prefix+"unknown command %q\n%s", strings.Join(args, " "), usage)
	return 2
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, prefix+err.Error())
	return 1
}

func serve(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", env("RELAY_LISTEN", ":8080"), "listen address")
	data := fs.String("data", env("RELAY_DATA", "/data"), "data directory (must exist, writable)")
	proxies := fs.String("trusted-proxies", env("RELAY_TRUSTED_PROXIES", ""), "comma-separated CIDRs whose X-Forwarded-For is trusted")
	publicURL := fs.String("public-url", env("RELAY_PUBLIC_URL", ""), "public address of this relay (https://host); enables the self-check")
	cveEvery := fs.String("cve-every", env("RELAY_CVE_EVERY", "6h"), "interval of CVE list refreshes (0 = off)")
	cveOSV := fs.String("cve-osv-url", env("RELAY_CVE_OSV_URL", cvefeed.DefaultOSVURL), "base URL of the OSV API")
	cveFeed := fs.String("cve-feed-url", env("RELAY_CVE_FEED_URL", cvefeed.DefaultFeedURL), "URL of the official Kubernetes CVE feed")
	relEvery := fs.String("releases-every", env("RELAY_RELEASES_EVERY", "6h"), "interval of Kubernetes release list refreshes (0 = off)")
	relSchedule := fs.String("releases-schedule-url", env("RELAY_RELEASES_SCHEDULE_URL", releasefeed.DefaultScheduleURL), "URL of the Kubernetes release schedule (YAML)")
	relEOL := fs.String("releases-eol-url", env("RELAY_RELEASES_EOL_URL", releasefeed.DefaultEOLURL), "URL of the ended Kubernetes releases (YAML)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	every, err := time.ParseDuration(strings.TrimSpace(*cveEvery))
	if err != nil || every < 0 {
		return fail(stderr, errors.New("cve-every: want a duration >= 0, e.g. 6h or 0"))
	}
	releasesEvery, err := time.ParseDuration(strings.TrimSpace(*relEvery))
	if err != nil || releasesEvery < 0 {
		return fail(stderr, errors.New("releases-every: want a duration >= 0, e.g. 6h or 0"))
	}
	trusted, err := clientip.Parse(*proxies)
	if err != nil {
		return fail(stderr, err)
	}
	senders, err := sendersFromEnv()
	if err != nil {
		return fail(stderr, err)
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg := server.Config{Listen: *listen, DataDir: *data, TrustedProxies: trusted, Log: log, PublicURL: strings.TrimSpace(*publicURL)}
	cfg.Senders = senders
	cfg.CVEEvery = every
	cfg.CVEOSVURL = strings.TrimSpace(*cveOSV)
	cfg.CVEFeedURL = strings.TrimSpace(*cveFeed)
	cfg.ReleasesEvery = releasesEvery
	cfg.ReleaseScheduleURL = strings.TrimSpace(*relSchedule)
	cfg.ReleaseEOLURL = strings.TrimSpace(*relEOL)
	srv, closeFn, err := server.New(cfg)
	if err != nil {
		return fail(stderr, err)
	}
	defer closeFn()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("relay listening", "addr", *listen)
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return fail(stderr, err)
		}
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			return fail(stderr, err)
		}
	}
	return 0
}

// apnsVars sind die Einstellungen für APNs, in fester Reihenfolge.
var apnsVars = []string{"RELAY_APNS_KEY_FILE", "RELAY_APNS_KEY_ID", "RELAY_APNS_TEAM_ID", "RELAY_APNS_TOPIC"}

// apnsFromEnv baut den APNs-Client, wenn alle vier Variablen gesetzt sind;
// keine gesetzt ergibt nil (Push aus). Teilweise gesetzt ist ein Fehler, der
// nur die Namen der fehlenden Variablen nennt.
func apnsFromEnv() (*apns.Client, error) {
	vals := make([]string, len(apnsVars))
	var missing []string
	for i, k := range apnsVars {
		vals[i] = strings.TrimSpace(os.Getenv(k))
		if vals[i] == "" {
			missing = append(missing, k)
		}
	}
	switch len(missing) {
	case len(apnsVars):
		return nil, nil
	case 0:
	default:
		return nil, fmt.Errorf("push: incomplete APNs settings, missing %s", strings.Join(missing, ", "))
	}
	c, err := apns.New(apns.Config{KeyFile: vals[0], KeyID: vals[1], TeamID: vals[2], Topic: vals[3]})
	if err != nil {
		return nil, fmt.Errorf("push: %w", err)
	}
	return c, nil
}

// sendersFromEnv baut die Zustelldienste aus der Umgebung: APNs (alle vier
// RELAY_APNS_*), FCM (RELAY_FCM_CREDENTIALS_FILE). Fehler nennen nie Werte.
func sendersFromEnv() (deliver.Router, error) {
	r := deliver.Router{}
	a, err := apnsFromEnv()
	if err != nil {
		return nil, err
	}
	if a != nil {
		r["ios"] = a
	}
	if p := strings.TrimSpace(os.Getenv("RELAY_FCM_CREDENTIALS_FILE")); p != "" {
		c, err := fcm.New(fcm.Config{CredentialsFile: p})
		if err != nil {
			return nil, fmt.Errorf("push: %w", err)
		}
		r["android"] = c
	}
	return r, nil
}

// parse liest Flags vor und nach einer optionalen Nummer.
func parse(name string, args []string, stderr io.Writer, withOut bool) (data, out string, nr int64, rc int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	d := fs.String("data", env("RELAY_DATA", "/data"), "data directory")
	var o *string
	if withOut {
		o = fs.String("out", "", "export directory (default <data>/export)")
	}
	if err := fs.Parse(args); err != nil {
		return "", "", 0, 2
	}
	if name != "list" {
		if fs.NArg() < 1 {
			fmt.Fprintln(stderr, prefix+"missing feedback number")
			return "", "", 0, 2
		}
		n, err := strconv.ParseInt(strings.TrimPrefix(fs.Arg(0), "#"), 10, 64)
		if err != nil || n <= 0 {
			fmt.Fprintf(stderr, prefix+"invalid feedback number %q\n", fs.Arg(0))
			return "", "", 0, 2
		}
		nr = n
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return "", "", 0, 2
		}
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prefix+"unexpected argument %q\n", fs.Arg(0))
		return "", "", 0, 2
	}
	if o != nil {
		out = *o
	}
	return *d, out, nr, 0
}

func openStore(data string) (*store.Store, error) {
	p := filepath.Join(data, "relay.db")
	if _, err := os.Stat(p); err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	return store.Open(p)
}

func list(args []string, stdout, stderr io.Writer) int {
	data, _, _, rc := parse("list", args, stderr, false)
	if rc != 0 {
		return rc
	}
	st, err := openStore(data)
	if err != nil {
		return fail(stderr, err)
	}
	defer st.Close()
	all, err := st.ListFeedback(context.Background())
	if err != nil {
		return fail(stderr, err)
	}
	for _, f := range all {
		mail := "-"
		if f.Email != "" {
			mail = f.Email
		}
		fmt.Fprintf(stdout, "#%d  %s  %s  %d Bild(er)  %s\n", f.ID, f.CreatedAt.Format("2006-01-02 15:04"), clean(mail), len(f.Images), preview(clean(f.Text), 60))
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "(kein Feedback)")
	}
	return 0
}

func preview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func show(args []string, stdout, stderr io.Writer) int {
	data, out, nr, rc := parse("show", args, stderr, true)
	if rc != 0 {
		return rc
	}
	st, err := openStore(data)
	if err != nil {
		return fail(stderr, err)
	}
	defer st.Close()
	f, err := st.GetFeedback(context.Background(), nr)
	if err != nil {
		return fail(stderr, fmt.Errorf("feedback #%d: %w", nr, err))
	}
	fmt.Fprintf(stdout, "Feedback #%d vom %s\nE-Mail: %s\nApp: %s  iOS: %s\n\n%s\n", f.ID,
		f.CreatedAt.Format("2006-01-02 15:04 MST"), clean(orDash(f.Email)), clean(f.AppVersion), clean(f.OSVersion), clean(f.Text))
	if len(f.Images) == 0 {
		return 0
	}
	if out == "" {
		out = filepath.Join(data, "export")
	}
	dir := filepath.Join(out, strconv.FormatInt(f.ID, 10))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintln(stdout, "\nBilder:")
	for _, n := range f.Images {
		b, err := os.ReadFile(filepath.Join(data, "images", filepath.Base(n)))
		if err != nil {
			return fail(stderr, err)
		}
		dst := filepath.Join(dir, filepath.Base(n))
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintln(stdout, "  "+dst)
	}
	return 0
}

// clean entfernt Steuerzeichen (außer Zeilenumbruch und Tab) und
// Richtungs-Steuerzeichen, damit eingesandter Text das Terminal nicht
// steuern kann (Escape-Sequenzen, Zwischenablage über OSC 52 usw.).
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func del(args []string, stdout, stderr io.Writer) int {
	data, _, nr, rc := parse("delete", args, stderr, false)
	if rc != 0 {
		return rc
	}
	st, err := openStore(data)
	if err != nil {
		return fail(stderr, err)
	}
	defer st.Close()
	names, err := st.DeleteFeedback(context.Background(), nr)
	if err != nil {
		return fail(stderr, fmt.Errorf("feedback #%d: %w", nr, err))
	}
	for _, n := range names {
		if err := os.Remove(filepath.Join(data, "images", filepath.Base(n))); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(stderr, prefix+err.Error())
		}
	}
	if err := os.RemoveAll(filepath.Join(data, "export", strconv.FormatInt(nr, 10))); err != nil {
		fmt.Fprintln(stderr, prefix+err.Error())
	}
	fmt.Fprintf(stdout, "Feedback #%d gelöscht (%d Bild(er)).\n", nr, len(names))
	return 0
}
