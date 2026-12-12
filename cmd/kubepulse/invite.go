package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/cli"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
	"github.com/kubemobadmin/kube-pulse/internal/setuplink"
)

// kubeConnect builds the admin's clients from --kubeconfig and --context.
type kubeConnect func(kubeconfig, kubeContext string) (dynamic.Interface, kubernetes.Interface, error)

const defaultNamespace = "kube-pulse"

const inviteHelp = `usage:
  kubepulse invite <person> --name N --addr H:9090 --enroll-addr H:9443 --server-ca FILE
                   [--valid 15m] [--no-binding] [--qr] [--kubeconfig F] [--context C] [--namespace kube-pulse]
  kubepulse invite list [--kubeconfig F] [--context C] [--namespace kube-pulse]
  kubepulse invite revoke <person> [--device ID | --id INVITATION] [--kubeconfig F] [--context C] [--namespace kube-pulse]

invite creates an Invitation (the cluster holds only the SHA-256 of the
code) and, unless --no-binding, the ClusterRoleBinding
kube-pulse-invite-<person> to the ClusterRole kube-pulse-viewer for the user
invite:<person>. It prints the link (v3) the phone redeems once, before the
validity ends (default 15m, at most 24h). The link is a secret.
list shows open and redeemed invitations and deletes expired, never
redeemed ones. revoke deletes all entries of the person and the binding if
the CLI created it (label app.kubernetes.io/managed-by=kubepulse-cli);
--device ID (the whole id, or a unique prefix of at least the 8
characters list shows) or --id INVITATION (the invitation's name) deletes
only that device's entry and keeps the binding. Open connections end at
once.
The CLI uses your kubeconfig only; it never contacts the agent.
"list" and "revoke" are subcommands, not person names.

Rights your kubeconfig user needs:
  invitations.kubepulse.io (namespace): create, list, delete
  clusterrolebindings (rbac.authorization.k8s.io): create, get, delete
  clusterroles (rbac.authorization.k8s.io): get on kube-pulse-viewer, and
    bind on kube-pulse-viewer (or holding its rules: get on pulses.kubepulse.io);
    without bind Kubernetes refuses to create the binding

flags:
`

// runInvite runs "kubepulse invite ...". The code and the link go only to
// stdout; stderr gets the usage text at most.
func runInvite(ctx context.Context, args []string, stdout, stderr io.Writer, connect kubeConnect, now func() time.Time) error {
	fs := flag.NewFlagSet("invite", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, inviteHelp)
		fs.PrintDefaults()
	}
	name := fs.String("name", "", "display name of the cluster in the app")
	addr := fs.String("addr", "", "agent address host:port")
	enrollAddr := fs.String("enroll-addr", "", "enrollment address host:port")
	serverCA := fs.String("server-ca", "", "PEM file with the CA of the agent's server certificate")
	valid := fs.Duration("valid", invite.DefaultValidity, "how long the invitation can be redeemed (at most 24h)")
	noBinding := fs.Bool("no-binding", false, "do not create the ClusterRoleBinding (you bind invite:<person> yourself)")
	showQR := fs.Bool("qr", false, "also print the link as QR code")
	device := fs.String("device", "", "revoke: only this device id (or a unique prefix of at least 8 characters)")
	id := fs.String("id", "", "revoke: only this invitation (its name, as list shows it)")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig file (default: $KUBECONFIG or ~/.kube/config)")
	kubeContext := fs.String("context", "", "kubeconfig context (default: current)")
	namespace := fs.String("namespace", defaultNamespace, "namespace of the agent")
	pos, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil // usage already printed
	}
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		fs.Usage()
		return errors.New("invite: person, list or revoke expected")
	}
	sub := "create"
	if pos[0] == "list" || pos[0] == "revoke" {
		sub = pos[0]
	}
	common := []string{"kubeconfig", "context", "namespace"}
	allowed := map[string][]string{
		"create": append(common, "name", "addr", "enroll-addr", "server-ca", "valid", "no-binding", "qr"),
		"list":   common,
		"revoke": append(common, "device", "id"),
	}
	if err := onlyFlags(fs, sub, allowed[sub]); err != nil {
		return err
	}
	if *namespace == "" {
		return errors.New("--namespace must not be empty")
	}
	clients := func() (cli.Invites, error) {
		dyn, kube, err := connect(*kubeconfig, *kubeContext)
		if err != nil {
			return cli.Invites{}, err
		}
		return cli.Invites{Dyn: dyn, Kube: kube, Namespace: *namespace, Now: now}, nil
	}

	switch pos[0] {
	case "list":
		if len(pos) != 1 {
			return errors.New("invite list takes no arguments")
		}
		c, err := clients()
		if err != nil {
			return err
		}
		entries, pruned, err := c.List(ctx)
		if err != nil {
			return err
		}
		fmt.Fprint(stdout, cli.FormatInvites(entries, pruned))
		return nil
	case "revoke":
		if len(pos) != 2 {
			return errors.New("usage: kubepulse invite revoke <person> [--device ID | --id INVITATION]")
		}
		c, err := clients()
		if err != nil {
			return err
		}
		res, err := c.Revoke(ctx, pos[1], cli.RevokeSelector{Device: *device, ID: *id})
		if err != nil {
			return err
		}
		fmt.Fprint(stdout, cli.FormatRevoke(pos[1], res))
		return nil
	}
	if len(pos) != 1 {
		return errors.New("usage: kubepulse invite <person> [flags]")
	}
	person := pos[0]
	if *serverCA == "" {
		return errors.New("--server-ca is required")
	}
	ca, err := loadServerCA(*serverCA)
	if err != nil {
		return err
	}
	link := setuplink.Link{Name: *name, Addr: *addr, EnrollAddr: *enrollAddr, CASHA256: sha256.Sum256(ca.Raw), Person: person}
	// Check the link before anything is created: a placeholder id and code of
	// the real lengths give the same result as the real values will.
	check := link
	check.InviteID, check.InviteCode = "inv-"+strings.Repeat("a", 10), make([]byte, 32)
	if _, err := setuplink.Build(check); err != nil {
		return err
	}
	c, err := clients()
	if err != nil {
		return err
	}
	inv, err := c.Create(ctx, person, *valid, !*noBinding)
	if err != nil {
		return err
	}
	link.InviteID, link.InviteCode = inv.ID, inv.Code
	s, err := setuplink.Build(link)
	if err != nil {
		return fmt.Errorf("%w (invitation %s was created; remove it with kubepulse invite revoke %s)", err, inv.ID, person)
	}
	until := inv.ExpiresAt.Local().Format("2006-01-02 15:04")
	fmt.Fprintf(stdout, "Einladung %s für %s angelegt, gültig %v bis %s.\n", inv.ID, person, *valid, until)
	switch inv.Binding {
	case cli.BindingCreated:
		fmt.Fprintf(stdout, "Bindung %s → ClusterRole %s angelegt.\n", cli.BindingName(person), cli.ViewerClusterRole)
	case cli.BindingExisted:
		fmt.Fprintf(stdout, "Bindung %s besteht bereits.\n", cli.BindingName(person))
	default:
		fmt.Fprintf(stdout, "Keine Bindung angelegt (--no-binding): invite:%s braucht get auf pulses.kubepulse.io.\n", person)
	}
	fmt.Fprintf(stdout, "\n%s\n", s)
	if *showQR {
		if err := printQR(stdout, s); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "\nHinweis: Der Link ist ein Geheimnis: einmal einlösbar, nur bis %s gültig. Nur an %s geben.\n", until, person)
	return nil
}

// parseInterspersed parses flags that may stand before, between or after
// the positional arguments (kubepulse invite anna --name N) and returns the
// positional ones; "--" ends flag parsing.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		// flag stops at "--" or at the first non-flag argument
		if len(args) > len(rest) && args[len(args)-len(rest)-1] == "--" {
			return append(pos, rest...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// onlyFlags rejects flags that were set but do not apply to the subcommand.
func onlyFlags(fs *flag.FlagSet, sub string, allowed []string) error {
	ok := map[string]bool{}
	for _, f := range allowed {
		ok[f] = true
	}
	var bad []string
	fs.Visit(func(f *flag.Flag) {
		if !ok[f.Name] {
			bad = append(bad, "--"+f.Name)
		}
	})
	if len(bad) > 0 {
		return fmt.Errorf("%s does not apply to invite %s", strings.Join(bad, ", "), sub)
	}
	return nil
}
