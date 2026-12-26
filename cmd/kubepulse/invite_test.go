package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/kubemobadmin/kube-pulse/internal/setuplink"
)

var (
	invGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}
	revGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "revocations"}
)

type fakeCluster struct {
	dyn                 *dynfake.FakeDynamicClient
	kube                *fake.Clientset
	kubeconfig, context string
}

func newFakeCluster() *fakeCluster {
	f := &fakeCluster{
		dyn: dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{invGVR: "InvitationList", revGVR: "RevocationList"}),
		kube: fake.NewSimpleClientset(&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "kube-pulse-viewer"}}),
	}
	// Like the API server (its clock = cmdNow): creationTimestamp on create.
	f.dyn.PrependReactor("create", "invitations", func(a clienttesting.Action) (bool, runtime.Object, error) {
		obj := a.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		obj.SetCreationTimestamp(metav1.NewTime(cmdNow()))
		if err := f.dyn.Tracker().Create(invGVR, obj, a.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, obj, nil
	})
	return f
}

func (f *fakeCluster) connect(kubeconfig, kubeContext string) (dynamic.Interface, kubernetes.Interface, error) {
	f.kubeconfig, f.context = kubeconfig, kubeContext
	return f.dyn, f.kube, nil
}

var cmdNow = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }

func inviteArgs(ca string, extra ...string) []string {
	return append([]string{"anna", "--name", "Prod", "--addr", "kp.example.com:9090", "--enroll-addr", "kp.example.com:9443",
		"--server-ca", ca, "--kubeconfig", "/dev/null/kc", "--context", "admin@prod"}, extra...)
}

func linkLine(t *testing.T, out string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "kubepulse://") {
			return l
		}
	}
	t.Fatalf("no link in output:\n%s", out)
	return ""
}

// Verhalten: Der ausgegebene Link ist ein gültiger v3-Link (setuplink.Parse)
// mit Person, Cluster-Name, Adressen, CA-Fingerabdruck und genau der
// Einladung, die im Namespace kube-pulse angelegt wurde; der Hash im Objekt
// passt zum Code im Link.
func TestInviteLinkRoundTrips(t *testing.T) {
	ca, cert := writeCA(t, true)
	f := newFakeCluster()
	var out, errOut bytes.Buffer
	if err := runInvite(context.Background(), inviteArgs(ca, "--qr"), &out, &errOut, f.connect, cmdNow); err != nil {
		t.Fatal(err)
	}
	l, err := setuplink.Parse(linkLine(t, out.String()))
	if err != nil {
		t.Fatalf("not a valid link: %v", err)
	}
	if l.Person != "anna" || l.Name != "Prod" || l.Addr != "kp.example.com:9090" || l.EnrollAddr != "kp.example.com:9443" ||
		l.CASHA256 != sha256.Sum256(cert.Raw) || len(l.InviteCode) != 32 {
		t.Fatalf("unexpected link %+v", l)
	}
	obj, err := f.dyn.Resource(invGVR).Namespace("kube-pulse").Get(context.Background(), l.InviteID, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("invitation %s not in namespace kube-pulse: %v", l.InviteID, err)
	}
	sum := sha256.Sum256(l.InviteCode)
	if h := obj.Object["spec"].(map[string]any)["codeHash"]; h != hex.EncodeToString(sum[:]) {
		t.Fatalf("codeHash %v does not match the link's code", h)
	}
	if f.kubeconfig != "/dev/null/kc" || f.context != "admin@prod" {
		t.Errorf("connect got %q %q", f.kubeconfig, f.context)
	}
	if !strings.Contains(out.String(), "█") {
		t.Error("--qr must print the QR code")
	}
	for _, want := range []string{"anna", "2026-12-12", "redeemed once"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output misses %q:\n%s", want, out.String())
		}
	}
}

// Verhalten: Code und Link gehen nur nach stdout; auf stderr steht nichts
// davon.
func TestInviteOutputHasNoSecretOnStderr(t *testing.T) {
	ca, _ := writeCA(t, true)
	f := newFakeCluster()
	var out, errOut bytes.Buffer
	if err := runInvite(context.Background(), inviteArgs(ca, "--no-binding"), &out, &errOut, f.connect, cmdNow); err != nil {
		t.Fatal(err)
	}
	l, err := setuplink.Parse(linkLine(t, out.String()))
	if err != nil {
		t.Fatal(err)
	}
	code := base64.RawURLEncoding.EncodeToString(l.InviteCode)
	if s := errOut.String(); strings.Contains(s, code) || strings.Contains(s, "kubepulse://") || strings.Contains(s, "inv=") {
		t.Fatalf("stderr carries the secret:\n%s", s)
	}
}

// Verhalten: Falsche Link-Angaben (Adresse, CA) fallen auf, bevor etwas im
// Cluster angelegt wird.
func TestInviteBadLinkInputCreatesNothing(t *testing.T) {
	ca, _ := writeCA(t, true)
	leaf, _ := writeCA(t, false)
	for name, args := range map[string][]string{
		"bad addr":   append(inviteArgs(ca), "--addr", "no-port"),
		"leaf as ca": inviteArgs(leaf),
		"no ca":      {"anna", "--name", "Prod", "--addr", "kp.example.com:9090", "--enroll-addr", "kp.example.com:9443"},
	} {
		f := newFakeCluster()
		if err := runInvite(context.Background(), args, new(bytes.Buffer), new(bytes.Buffer), f.connect, cmdNow); err == nil {
			t.Errorf("%s: expected an error", name)
		}
		if n := len(f.dyn.Actions()) + len(f.kube.Actions()); n != 0 {
			t.Errorf("%s: %d cluster actions, want none", name, n)
		}
	}
}

// Verhalten: Geht die Uhr der CLI 2 Stunden nach, druckt invite den
// gespeicherten Ablauf (nach Serverzeit), nie einen schon vergangenen.
func TestInvitePrintsStoredExpiry(t *testing.T) {
	ca, _ := writeCA(t, true)
	f := newFakeCluster()
	var out bytes.Buffer
	behind := func() time.Time { return cmdNow().Add(-2 * time.Hour) }
	if err := runInvite(context.Background(), inviteArgs(ca), &out, new(bytes.Buffer), f.connect, behind); err != nil {
		t.Fatal(err)
	}
	want := cmdNow().Add(15 * time.Minute).Local().Format("2006-01-02 15:04")
	if !strings.Contains(out.String(), want) {
		t.Fatalf("output must name the stored expiry %s:\n%s", want, out.String())
	}
}

// Verhalten: Flags, die zu einem Unterbefehl nicht passen, werden abgelehnt,
// bevor der Cluster gefragt wird.
func TestInviteRejectsForeignFlags(t *testing.T) {
	ca, _ := writeCA(t, true)
	for name, args := range map[string][]string{
		"list --device":   {"list", "--device", "01234567"},
		"list --valid":    {"list", "--valid", "1h"},
		"revoke --valid":  {"revoke", "anna", "--valid", "1h"},
		"revoke --qr":     {"revoke", "anna", "--qr"},
		"create --device": inviteArgs(ca, "--device", "01234567"),
		"create --id":     inviteArgs(ca, "--id", "inv-aaaaaaaaaa"),
	} {
		f := newFakeCluster()
		err := runInvite(context.Background(), args, new(bytes.Buffer), new(bytes.Buffer), f.connect, cmdNow)
		if err == nil || !strings.Contains(err.Error(), "does not apply") {
			t.Errorf("%s: expected an error that the flag does not apply, got %v", name, err)
		}
		if n := len(f.dyn.Actions()) + len(f.kube.Actions()); n != 0 {
			t.Errorf("%s: %d cluster actions, want none", name, n)
		}
	}
}

// Verhalten: -h/--help zeigt die Hilfe (mit allen nötigen Rechten, auch
// bind auf kube-pulse-viewer) und endet ohne Fehler; device -h sagt klar,
// dass nur ein Zertifikat gesperrt wird, nicht Gerät oder Person.
func TestHelpExitsZero(t *testing.T) {
	for _, c := range []struct {
		run  func([]string, *bytes.Buffer) error
		args []string
		want []string
	}{
		{func(a []string, b *bytes.Buffer) error { return runInvite(context.Background(), a, b, b, nil, cmdNow) },
			[]string{"-h"}, []string{"bind", "kube-pulse-viewer", "create, list, delete"}},
		{func(a []string, b *bytes.Buffer) error { return runInvite(context.Background(), a, b, b, nil, cmdNow) },
			[]string{"list", "--help"}, []string{"usage"}},
		{func(a []string, b *bytes.Buffer) error { return runDevice(context.Background(), a, b, b, nil, cmdNow) },
			[]string{"revoke", "-h"}, []string{"not the device or the person", "identity provider", "invite revoke"}},
	} {
		var b bytes.Buffer
		if err := c.run(c.args, &b); err != nil {
			t.Errorf("%v: help must not be an error, got %v", c.args, err)
		}
		for _, w := range c.want {
			if !strings.Contains(b.String(), w) {
				t.Errorf("%v: help misses %q", c.args, w)
			}
		}
	}
}

// Verhalten: revoke --id <Einladung> wählt den Eintrag über seinen
// Objektnamen.
func TestInviteRevokeByIDFlag(t *testing.T) {
	f := newFakeCluster()
	for _, o := range []*unstructured.Unstructured{
		{Object: map[string]any{"apiVersion": "kubepulse.io/v1alpha1", "kind": "Invitation",
			"metadata": map[string]any{"name": "inv-aaaaaaaaaa", "namespace": "kube-pulse"},
			"spec":     map[string]any{"person": "anna", "codeHash": strings.Repeat("ab", 32), "expiresAt": "2026-12-12T09:00:00Z"},
			"status":   map[string]any{"deviceID": "0123456789abcdef0123456789abcdef", "redeemedAt": "2026-12-12T08:50:00Z"}}},
	} {
		if err := f.dyn.Tracker().Add(o); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := runInvite(context.Background(), []string{"revoke", "anna", "--id", "inv-aaaaaaaaaa"}, &out, new(bytes.Buffer), f.connect, cmdNow); err != nil {
		t.Fatal(err)
	}
	if _, err := f.dyn.Resource(invGVR).Namespace("kube-pulse").Get(context.Background(), "inv-aaaaaaaaaa", metav1.GetOptions{}); err == nil {
		t.Fatal("the invitation must be deleted")
	}
}
