package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/kubemobadmin/kube-pulse/internal/cli"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

const (
	// defaultRevocation is the device certificate lifetime: a revocation
	// that long outlives every certificate it can name.
	defaultRevocation = 30 * 24 * time.Hour
	maxRevocation     = 90 * 24 * time.Hour
	maxDNSLabel       = 63
)

const deviceHelp = `usage:
  kubepulse device revoke <serial> [--valid 30d] [--kubeconfig F] [--context C] [--namespace kube-pulse]

device revoke blocks one device certificate by its serial number: it creates
a Revocation in the agent's namespace, and every agent replica refuses the
certificate (PermissionDenied "revoked") as soon as its watch shows it: open
streams of the certificate end at once and new calls are refused; a unary call
that is already running finishes. The revocation lapses after --valid (default 30d,
the device certificate lifetime; at most 90d; units d, h, m).

It blocks this one certificate, not the device or the person:
  - An OIDC user can enroll again and get a new certificate with a valid
    login. To keep a person out, block them at the identity provider or
    remove their RBAC binding.
  - An invited device is removed with kubepulse invite revoke <person>
    --device ID (it deletes the device's entry; no serial needed). Revoking
    only the serial of an invited device's current certificate does not stop
    a renewal that already got its new certificate: the entry stores
    fingerprints, not serials, so the new certificate is not covered.

The serial is in the agent's audit log (field cert_serial, lowercase hex);
upper case, a 0x prefix and colons (AB:CD) are accepted.

Rights your kubeconfig user needs:
  revocations.kubepulse.io (namespace): create, get

flags:
`

// runDevice runs "kubepulse device ...".
func runDevice(ctx context.Context, args []string, stdout, stderr io.Writer, connect kubeConnect, now func() time.Time) error {
	fs := flag.NewFlagSet("device", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, deviceHelp)
		fs.PrintDefaults()
	}
	valid := fs.String("valid", "30d", "how long the revocation lasts (at most 90d)")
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
	if len(pos) != 2 || pos[0] != "revoke" {
		fs.Usage()
		return errors.New("usage: kubepulse device revoke <serial> [--valid 30d]")
	}
	serial, ok := invite.NormalizeSerial(pos[1])
	if !ok {
		return fmt.Errorf("serial %q: expected hex (as cert_serial in the audit log; 0x and colons allowed)", pos[1])
	}
	d, err := parseDays(*valid)
	if err != nil {
		return err
	}
	if d <= 0 || d > maxRevocation {
		return fmt.Errorf("--valid %s: must be more than 0 and at most 90d", *valid)
	}
	if *namespace == "" {
		return errors.New("--namespace must not be empty")
	}
	dyn, _, err := connect(*kubeconfig, *kubeContext)
	if err != nil {
		return err
	}
	res := dyn.Resource(invite.RevocationsGVR).Namespace(*namespace)
	name := revocationName(serial)
	expires := now().Add(d).UTC().Truncate(time.Second)
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": invite.RevocationsGVR.GroupVersion().String(),
		"kind":       "Revocation",
		"metadata":   map[string]any{"name": name, "namespace": *namespace},
		"spec":       map[string]any{"serial": serial, "expiresAt": expires.Format(time.RFC3339)},
	}}
	_, err = res.Create(ctx, obj, metav1.CreateOptions{FieldManager: cli.FieldManager})
	switch {
	case err == nil:
		fmt.Fprintf(stdout, "Zertifikat %s gesperrt bis %s (Revocation %s). Jede Replika lehnt es ab, sobald sie die Sperre sieht; offene Streams enden sofort, neue Aufrufe werden abgelehnt.\n",
			serial, expires.Local().Format("2006-01-02 15:04"), name)
		fmt.Fprint(stdout, certOnlyHint)
		return nil
	case !apierrors.IsAlreadyExists(err):
		if apierrors.IsForbidden(err) {
			return fmt.Errorf("create revocation in namespace %s: not allowed for your kubeconfig user (see kubepulse device -h): %w", *namespace, err)
		}
		return fmt.Errorf("create revocation in namespace %s: %w", *namespace, err)
	}
	// The name is taken: the same serial is already revoked, unless a
	// truncated name collides with another serial's.
	cur, err := res.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read revocation %s: %w", name, err)
	}
	got, _, _ := unstructured.NestedString(cur.Object, "spec", "serial")
	if g, ok := invite.NormalizeSerial(got); !ok || g != serial {
		return fmt.Errorf("revocation %s exists for another serial; not changed", name)
	}
	until, _, _ := unstructured.NestedString(cur.Object, "spec", "expiresAt")
	if t, err := time.Parse(time.RFC3339, until); err == nil {
		until = t.Local().Format("2006-01-02 15:04")
	}
	fmt.Fprintf(stdout, "Zertifikat %s ist bereits gesperrt (Revocation %s, bis %s); nichts geändert.\n", serial, name, until)
	return nil
}

// certOnlyHint says what a revocation does not do.
const certOnlyHint = "Hinweis: Gesperrt ist nur dieses Zertifikat, nicht das Gerät oder die Person. Ein OIDC-Nutzer kann sich mit gültiger Anmeldung neu anmelden " +
	"(sperren beim Identity Provider oder RBAC-Bindung entfernen); ein eingeladenes Gerät entfernt kubepulse invite revoke <person> --device ID.\n"

// revocationName is "rev-" plus the serial, cut to a DNS label.
func revocationName(serial string) string {
	n := "rev-" + serial
	if len(n) > maxDNSLabel {
		n = n[:maxDNSLabel]
	}
	return n
}

// parseDays accepts "30d" (whole days) or a Go duration ("720h").
func parseDays(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n > 100*365 { // no overflow of time.Duration
			return 0, fmt.Errorf("--valid %q: expected days like 30d or a duration like 720h", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("--valid %q: expected days like 30d or a duration like 720h", s)
	}
	return d, nil
}
