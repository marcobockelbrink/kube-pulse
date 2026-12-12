package cli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

const testNS = "kube-pulse"

var testInvGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

var tNow = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

type inviteEnv struct {
	dyn  *dynfake.FakeDynamicClient
	kube *fake.Clientset
	c    Invites
	// server is the API server's clock: it stamps creationTimestamp on
	// created invitations (dynamic/fake sets none). Default tNow.
	server func() time.Time
	uids   atomic.Int64
}

// newInviteEnv builds fake clusters; withViewer adds the chart's ClusterRole.
func newInviteEnv(t *testing.T, withViewer bool, objs ...runtime.Object) *inviteEnv {
	t.Helper()
	var kobjs []runtime.Object
	if withViewer {
		kobjs = append(kobjs, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ViewerClusterRole}})
	}
	e := &inviteEnv{
		dyn: dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{testInvGVR: "InvitationList"}, objs...),
		kube: fake.NewSimpleClientset(kobjs...),
	}
	e.c = Invites{Dyn: e.dyn, Kube: e.kube, Namespace: testNS, Now: func() time.Time { return tNow }}
	e.server = func() time.Time { return tNow }
	// Like the API server: creationTimestamp (whole seconds) and a UID.
	e.dyn.PrependReactor("create", "invitations", func(a k8stesting.Action) (bool, runtime.Object, error) {
		obj := a.(k8stesting.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		obj.SetCreationTimestamp(metav1.NewTime(e.server().Truncate(time.Second)))
		obj.SetUID(types.UID(fmt.Sprintf("inv-uid-%d", e.uids.Add(1))))
		if err := e.dyn.Tracker().Create(testInvGVR, obj, a.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, obj, nil
	})
	e.kube.PrependReactor("create", "clusterrolebindings", func(a k8stesting.Action) (bool, runtime.Object, error) {
		b := a.(k8stesting.CreateAction).GetObject().(*rbacv1.ClusterRoleBinding)
		b.UID = types.UID(fmt.Sprintf("crb-uid-%d", e.uids.Add(1)))
		return false, nil, nil
	})
	return e
}

// storedWindow is creationTimestamp and spec.expiresAt of the only invitation.
func (e *inviteEnv) storedWindow(t *testing.T) (created, expires time.Time) {
	t.Helper()
	items := e.invitations(t)
	if len(items) != 1 {
		t.Fatalf("want exactly one invitation, got %d", len(items))
	}
	s, _, _ := unstructured.NestedString(items[0].Object, "spec", "expiresAt")
	exp, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return items[0].GetCreationTimestamp().Time, exp
}

func (e *inviteEnv) invitations(t *testing.T) []unstructured.Unstructured {
	t.Helper()
	l, err := e.dyn.Resource(testInvGVR).Namespace(testNS).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return l.Items
}

func (e *inviteEnv) binding(t *testing.T, person string) (*rbacv1.ClusterRoleBinding, bool) {
	t.Helper()
	b, err := e.kube.RbacV1().ClusterRoleBindings().Get(context.Background(), InviteBindingPrefix+person, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return b, true
}

func ownBinding(person string, label bool) *rbacv1.ClusterRoleBinding {
	b := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: InviteBindingPrefix + person},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: ViewerClusterRole},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "invite:" + person}},
	}
	if label {
		b.Labels = map[string]string{ManagedByLabel: ManagedByCLI}
	}
	return b
}

// invObj is a stored invitation; redeemedDev != "" marks it redeemed.
func invObj(name, person string, expires time.Time, redeemedDev string) *unstructured.Unstructured {
	o := map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1", "kind": "Invitation",
		"metadata": map[string]any{"name": name, "namespace": testNS, "resourceVersion": "1",
			"creationTimestamp": expires.Add(-15 * time.Minute).Format(time.RFC3339)},
		"spec": map[string]any{"person": person, "codeHash": strings.Repeat("ab", 32),
			"expiresAt": expires.UTC().Format(time.RFC3339)},
	}
	if redeemedDev != "" {
		o["status"] = map[string]any{
			"redeemedAt":   expires.Add(-10 * time.Minute).UTC().Format(time.RFC3339),
			"deviceID":     redeemedDev,
			"certSHA256":   strings.Repeat("cd", 32),
			"certNotAfter": expires.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339),
		}
	}
	return &unstructured.Unstructured{Object: o}
}

const (
	devA = "0123456789abcdef0123456789abcdef"
	devB = "0123456799999999999999999999999f" // shares the 8-character prefix with devA
	devC = "fedcba9876543210fedcba9876543210"
)

func countActions(c interface{ Actions() []k8stesting.Action }, verb string) int {
	n := 0
	for _, a := range c.Actions() {
		if a.GetVerb() == verb {
			n++
		}
	}
	return n
}

// Verhalten: invite legt die Einladung (Name inv-<10 base32>, Person, Hash,
// Ablauf in UTC) und die Bindung invite:<person> → kube-pulse-viewer mit
// CLI-Label an.
func TestInviteCreatesObjectAndBinding(t *testing.T) {
	e := newInviteEnv(t, true)
	got, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ID) != 14 || !strings.HasPrefix(got.ID, "inv-") || strings.Trim(got.ID[4:], "abcdefghijklmnopqrstuvwxyz234567") != "" {
		t.Errorf("id %q: want inv- + 10 lowercase base32 characters", got.ID)
	}
	if len(got.Code) != 32 || got.Binding != BindingCreated || !got.ExpiresAt.Equal(tNow.Add(15*time.Minute)) {
		t.Errorf("unexpected result %+v", got)
	}
	items := e.invitations(t)
	if len(items) != 1 || items[0].GetName() != got.ID {
		t.Fatalf("want one invitation %s, got %v", got.ID, items)
	}
	spec, _, _ := unstructured.NestedStringMap(items[0].Object, "spec")
	if spec["person"] != "anna" || spec["expiresAt"] != "2026-12-12T10:15:00Z" {
		t.Errorf("spec = %v", spec)
	}
	b, ok := e.binding(t, "anna")
	if !ok {
		t.Fatal("no binding created")
	}
	want := ownBinding("anna", true)
	if b.RoleRef != want.RoleRef || len(b.Subjects) != 1 || b.Subjects[0] != want.Subjects[0] || b.Labels[ManagedByLabel] != ManagedByCLI {
		t.Errorf("binding = %+v", b)
	}
}

// Verhalten: --no-binding legt nur die Einladung an; ClusterRole und
// Bindungen werden nicht angefasst.
func TestInviteNoBinding(t *testing.T) {
	e := newInviteEnv(t, false)
	got, err := e.c.Create(context.Background(), "anna", 15*time.Minute, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Binding != BindingSkipped || len(e.invitations(t)) != 1 {
		t.Fatalf("got %+v, %d invitations", got, len(e.invitations(t)))
	}
	if n := len(e.kube.Actions()); n != 0 {
		t.Fatalf("--no-binding must not touch RBAC, got %d actions", n)
	}
}

// Verhalten: Gültigkeit über 24h oder ≤ 0 wird abgelehnt, bevor etwas
// angelegt wird.
func TestInviteValidOver24hRejected(t *testing.T) {
	for _, d := range []time.Duration{24*time.Hour + time.Second, 0, -time.Minute} {
		e := newInviteEnv(t, true)
		if _, err := e.c.Create(context.Background(), "anna", d, true); err == nil {
			t.Errorf("valid %v: expected an error", d)
		}
		if len(e.dyn.Actions())+len(e.kube.Actions()) != 0 {
			t.Errorf("valid %v: nothing may be sent to the cluster", d)
		}
	}
	e := newInviteEnv(t, true)
	if _, err := e.c.Create(context.Background(), "anna", 24*time.Hour, true); err != nil {
		t.Errorf("exactly 24h must be allowed: %v", err)
	}
}

// Verhalten: Ungültige Personennamen werden abgelehnt, nichts wird angelegt.
func TestInviteRejectsInvalidPerson(t *testing.T) {
	for _, p := range []string{"", "Anna", "-anna", "anna-", "an_na", strings.Repeat("a", 41), "anna:x"} {
		e := newInviteEnv(t, true)
		if _, err := e.c.Create(context.Background(), p, 15*time.Minute, true); err == nil {
			t.Errorf("person %q: expected an error", p)
		}
		if len(e.dyn.Actions())+len(e.kube.Actions()) != 0 {
			t.Errorf("person %q: nothing may be sent to the cluster", p)
		}
	}
}

// Verhalten: Im Cluster steht nur SHA-256(code); der Code steht in keiner
// Form im Objekt (nicht roh, nicht hex, nicht base64), auch nicht in
// Labels oder Annotationen.
func TestInviteStoresOnlyHash(t *testing.T) {
	e := newInviteEnv(t, true)
	got, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	obj := e.invitations(t)[0]
	sum := sha256.Sum256(got.Code)
	if h, _, _ := unstructured.NestedString(obj.Object, "spec", "codeHash"); h != hex.EncodeToString(sum[:]) {
		t.Errorf("codeHash = %q, want lowercase hex SHA-256 of the code", h)
	}
	raw, _ := json.Marshal(obj.Object)
	b, _ := json.Marshal(e.kube.Actions())
	for _, form := range []string{string(got.Code), hex.EncodeToString(got.Code), base64.RawURLEncoding.EncodeToString(got.Code),
		base64.StdEncoding.EncodeToString(got.Code), base64.URLEncoding.EncodeToString(got.Code)} {
		if strings.Contains(string(raw), form) || strings.Contains(string(b), form) {
			t.Fatalf("the code appears in the cluster: %s", raw)
		}
	}
	if len(obj.GetLabels())+len(obj.GetAnnotations()) != 0 {
		t.Errorf("no labels or annotations expected, got %v %v", obj.GetLabels(), obj.GetAnnotations())
	}
}

// Verhalten: Eine bestehende Bindung mit anderem Inhalt wird nicht
// überschrieben; es kommt ein Fehler und es entsteht keine Einladung.
func TestInviteExistingForeignBindingIsNotOverwritten(t *testing.T) {
	foreign := ownBinding("anna", false)
	foreign.RoleRef.Name = "cluster-admin"
	e := newInviteEnv(t, true)
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), foreign, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	_, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err == nil || !strings.Contains(err.Error(), InviteBindingPrefix+"anna") {
		t.Fatalf("expected an error naming the binding, got %v", err)
	}
	if b, _ := e.binding(t, "anna"); b.RoleRef.Name != "cluster-admin" || countActions(e.kube, "update")+countActions(e.kube, "delete") != 0 {
		t.Fatalf("foreign binding was changed: %+v", b)
	}
	if n := len(e.invitations(t)); n != 0 {
		t.Fatalf("no invitation may be created, got %d", n)
	}
}

// Verhalten: Eine zweite Einladung derselben Person (zweites Gerät) nutzt
// die bestehende, gleiche Bindung weiter.
func TestInviteSecondInvitationReusesBinding(t *testing.T) {
	e := newInviteEnv(t, true)
	if _, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true); err != nil {
		t.Fatal(err)
	}
	got, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Binding != BindingExisted || len(e.invitations(t)) != 2 {
		t.Fatalf("got %+v with %d invitations", got, len(e.invitations(t)))
	}
	if countActions(e.kube, "update")+countActions(e.kube, "delete") != 0 {
		t.Fatal("an equal binding must be left as it is")
	}
}

// Verhalten: Fehlt die ClusterRole kube-pulse-viewer (Einladungen im Chart
// aus), kommt ein Fehler mit Hinweis und nichts wird angelegt.
func TestInviteWithoutViewerRoleFails(t *testing.T) {
	e := newInviteEnv(t, false)
	_, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err == nil || !strings.Contains(err.Error(), ViewerClusterRole) || !strings.Contains(err.Error(), "invite.enabled") {
		t.Fatalf("expected an error naming the ClusterRole and invite.enabled, got %v", err)
	}
	if _, ok := e.binding(t, "anna"); ok || len(e.invitations(t)) != 0 {
		t.Fatal("nothing may be created without the viewer role")
	}
}

// Verhalten: Scheitert der zweite Schritt (Einladung anlegen), wird die
// gerade angelegte Bindung wieder gelöscht; zurück bleibt nichts.
func TestInviteFailureLeavesNothingBehind(t *testing.T) {
	e := newInviteEnv(t, true)
	e.dyn.PrependReactor("create", "invitations", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(testInvGVR.GroupResource(), "", errors.New("nope"))
	})
	if _, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true); err == nil {
		t.Fatal("expected an error")
	}
	if _, ok := e.binding(t, "anna"); ok {
		t.Fatal("the binding created in this run must be removed again")
	}
	if n := len(e.invitations(t)); n != 0 {
		t.Fatalf("no invitation may be left, got %d", n)
	}

	// A binding that existed before stays.
	e = newInviteEnv(t, true)
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), ownBinding("anna", true), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.dyn.PrependReactor("create", "invitations", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	if _, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true); err == nil {
		t.Fatal("expected an error")
	}
	if _, ok := e.binding(t, "anna"); !ok {
		t.Fatal("a binding that existed before must stay")
	}
}

// Verhalten: list zeigt offene Einladungen mit Ablauf und eingelöste mit
// Zeitpunkt, den ersten 8 Zeichen der Geräte-Kennung und dem Ablauf des
// Zertifikats; nie Hashes oder ganze Kennungen; stabil sortiert.
func TestListShowsOpenAndRedeemed(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-bbbbbbbbbb", "bob", tNow.Add(10*time.Minute), ""),
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-cccccccccc", "anna", tNow.Add(5*time.Minute), ""))
	entries, pruned, err := e.c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 0 || len(entries) != 3 {
		t.Fatalf("got %d entries, %d pruned", len(entries), pruned)
	}
	if entries[0].ID != "inv-aaaaaaaaaa" || entries[1].ID != "inv-cccccccccc" || entries[2].ID != "inv-bbbbbbbbbb" {
		t.Errorf("order: %s %s %s (want by person, then id)", entries[0].ID, entries[1].ID, entries[2].ID)
	}
	if entries[0].State != StateRedeemed || entries[1].State != StateOpen {
		t.Errorf("states: %v %v", entries[0].State, entries[1].State)
	}
	out := FormatInvites(entries, pruned)
	for _, want := range []string{"anna", "bob", "inv-aaaaaaaaaa", devA[:8], "offen bis", "eingelöst"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	for _, never := range []string{devA, strings.Repeat("ab", 32), strings.Repeat("cd", 32), "cdcdcdcd"} {
		if strings.Contains(out, never) {
			t.Errorf("output must not contain %q:\n%s", never, out)
		}
	}
}

// Verhalten: list löscht abgelaufene, nie eingelöste Einladungen und sagt,
// wie viele.
func TestListPrunesExpired(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), ""),
		invObj("inv-bbbbbbbbbb", "anna", tNow.Add(-pruneMargin-time.Second), ""), // just past the skew margin
		invObj("inv-cccccccccc", "anna", tNow.Add(time.Minute), ""))
	entries, pruned, err := e.c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 2 || len(entries) != 1 || entries[0].ID != "inv-cccccccccc" {
		t.Fatalf("got %+v, pruned %d", entries, pruned)
	}
	if items := e.invitations(t); len(items) != 1 || items[0].GetName() != "inv-cccccccccc" {
		t.Fatalf("expired invitations must be deleted, left %d", len(items))
	}
	if out := FormatInvites(entries, pruned); !strings.Contains(out, "2 abgelaufene") {
		t.Errorf("output must say how many were pruned:\n%s", out)
	}
}

// Verhalten: Eingelöste Einträge werden nie aufgeräumt, auch nicht lange
// nach Ablauf der Einladung oder des Zertifikats (sie sind der Zugang).
func TestListNeverPrunesRedeemed(t *testing.T) {
	e := newInviteEnv(t, true, invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-90*24*time.Hour), devA))
	entries, pruned, err := e.c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 0 || len(entries) != 1 || countActions(e.dyn, "delete") != 0 {
		t.Fatalf("redeemed entry must stay: %+v, pruned %d", entries, pruned)
	}
}

// Verhalten: revoke <person> löscht alle Einträge der Person (offen und
// eingelöst) und die eigene Bindung (mit CLI-Label); andere Personen bleiben.
func TestRevokePersonDeletesEntriesAndOwnBinding(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(time.Minute), ""),
		invObj("inv-bbbbbbbbbb", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-cccccccccc", "bob", tNow.Add(time.Minute), ""))
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), ownBinding("anna", true), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deleted) != 2 || r.Binding != BindingDeleted {
		t.Fatalf("result %+v", r)
	}
	if items := e.invitations(t); len(items) != 1 || items[0].GetName() != "inv-cccccccccc" {
		t.Fatalf("only bob's invitation may remain, got %d", len(items))
	}
	if _, ok := e.binding(t, "anna"); ok {
		t.Fatal("the CLI's binding must be deleted")
	}
}

// Verhalten: Eine Bindung ohne CLI-Label (z. B. per GitOps) bleibt stehen,
// mit Hinweis.
func TestRevokeKeepsForeignBinding(t *testing.T) {
	e := newInviteEnv(t, true, invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA))
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), ownBinding("anna", false), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Binding != BindingForeign || len(r.Deleted) != 1 {
		t.Fatalf("result %+v", r)
	}
	if _, ok := e.binding(t, "anna"); !ok {
		t.Fatal("a binding without the CLI label must stay")
	}
	if out := FormatRevoke("anna", r); !strings.Contains(out, InviteBindingPrefix+"anna") || !strings.Contains(out, "bleibt") {
		t.Errorf("output must hint at the kept binding:\n%s", out)
	}
}

// Verhalten: revoke --device löscht nur den Eintrag dieses Geräts; die
// Bindung bleibt (andere Geräte der Person).
func TestRevokeDeviceKeepsBinding(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-cccccccccc", "anna", tNow.Add(-time.Hour), devC))
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), ownBinding("anna", true), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{Device: devC})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deleted) != 1 || r.Deleted[0] != "inv-cccccccccc" || r.Binding != BindingKept {
		t.Fatalf("result %+v", r)
	}
	if _, ok := e.binding(t, "anna"); !ok {
		t.Fatal("binding must stay with --device")
	}
	if items := e.invitations(t); len(items) != 1 || items[0].GetName() != "inv-aaaaaaaaaa" {
		t.Fatal("only the device's entry may be deleted")
	}
}

// Verhalten: --device nimmt auch die 8 Zeichen, die list zeigt, wenn sie
// eindeutig sind.
func TestRevokeDeviceByPrefix(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-cccccccccc", "anna", tNow.Add(-time.Hour), devC))
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{Device: devC[:8]})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deleted) != 1 || r.Deleted[0] != "inv-cccccccccc" {
		t.Fatalf("result %+v", r)
	}
}

// Verhalten: Ein mehrdeutiger oder unbekannter Präfix ist ein Fehler, und
// nichts wird gelöscht.
func TestRevokeDeviceAmbiguousPrefixDeletesNothing(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-bbbbbbbbbb", "anna", tNow.Add(-time.Hour), devB))
	if _, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{Device: devA[:8]}); err == nil || !strings.Contains(err.Error(), "ambiguous") ||
		!strings.Contains(err.Error(), "inv-aaaaaaaaaa") || !strings.Contains(err.Error(), "inv-bbbbbbbbbb") {
		t.Fatalf("expected an ambiguity error listing both invitation ids, got %v", err)
	}
	if _, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{Device: "ffffffff"}); err == nil {
		t.Fatal("expected an error for an unknown device")
	}
	if countActions(e.dyn, "delete") != 0 || len(e.invitations(t)) != 2 {
		t.Fatal("nothing may be deleted")
	}
}

// Verhalten: revoke einer Person ohne Einträge und ohne Bindung ist kein
// Fehler, sagt es aber.
func TestRevokeUnknownPersonIsNotAnError(t *testing.T) {
	e := newInviteEnv(t, true, invObj("inv-aaaaaaaaaa", "bob", tNow.Add(time.Minute), ""))
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deleted) != 0 || r.Binding != BindingAbsent {
		t.Fatalf("result %+v", r)
	}
	if out := FormatRevoke("anna", r); !strings.Contains(out, "Keine") {
		t.Errorf("output must say there was nothing:\n%s", out)
	}
	if len(e.invitations(t)) != 1 {
		t.Fatal("bob's invitation must stay")
	}
}

// Verhalten: Geht die Uhr der CLI vor (hier 10 Minuten), ergibt --valid 24h
// trotzdem eine einlösbare Einladung: gespeichert ist expiresAt −
// creationTimestamp ≤ 24h (und > 0), und zurückgegeben wird genau der
// gespeicherte Ablauf.
func TestInviteCLIClockAheadValid24h(t *testing.T) {
	e := newInviteEnv(t, true)
	e.c.Now = func() time.Time { return tNow.Add(10 * time.Minute) }
	got, err := e.c.Create(context.Background(), "anna", 24*time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	created, expires := e.storedWindow(t)
	if d := expires.Sub(created); d <= 0 || d > invite.MaxValidity {
		t.Fatalf("stored window %v, want within (0, 24h]", d)
	}
	if !got.ExpiresAt.Equal(expires) || e.invitations(t)[0].GetName() != got.ID {
		t.Fatalf("returned %s/%v, stored %s/%v", got.ID, got.ExpiresAt, e.invitations(t)[0].GetName(), expires)
	}
}

// Verhalten: Geht die Uhr der CLI weit nach (2 Stunden), entsteht keine
// tote Einladung: die gespeicherte liegt nach creationTimestamp, mit der
// verlangten Gültigkeit ab Serverzeit.
func TestInviteCLIClockFarBehind(t *testing.T) {
	e := newInviteEnv(t, true)
	e.c.Now = func() time.Time { return tNow.Add(-2 * time.Hour) }
	got, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	created, expires := e.storedWindow(t)
	if expires.Sub(created) != 15*time.Minute || !got.ExpiresAt.Equal(expires) {
		t.Fatalf("stored %v..%v, returned %v", created, expires, got.ExpiresAt)
	}
}

// Verhalten: Passt es auch nach einer Korrektur nicht (die Serveruhr springt
// zwischen den beiden Anlagen), wird gelöscht und mit klarer Meldung zur
// Uhrabweichung abgebrochen; es bleibt keine Einladung und keine neue
// Bindung.
func TestInviteClockSkewUncorrectableFails(t *testing.T) {
	e := newInviteEnv(t, true)
	e.c.Now = func() time.Time { return tNow.Add(time.Hour) }
	var creates atomic.Int32
	e.server = func() time.Time {
		if creates.Add(1) > 1 {
			return tNow.Add(-time.Minute)
		}
		return tNow
	}
	_, err := e.c.Create(context.Background(), "anna", 24*time.Hour, true)
	if err == nil || !strings.Contains(err.Error(), "clock") {
		t.Fatalf("expected a clock-skew error, got %v", err)
	}
	if n := len(e.invitations(t)); n != 0 {
		t.Fatalf("no invitation may be left, got %d", n)
	}
	if _, ok := e.binding(t, "anna"); ok {
		t.Fatal("the binding created in this run must be removed again")
	}
}

// Verhalten: Liefert der Server keinen creationTimestamp, lässt sich der
// Ablauf nicht prüfen: die Einladung wird wieder gelöscht, Fehler.
func TestInviteWithoutCreationTimestampFails(t *testing.T) {
	e := newInviteEnv(t, true)
	e.dyn.PrependReactor("create", "invitations", func(a k8stesting.Action) (bool, runtime.Object, error) {
		obj := a.(k8stesting.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		if err := e.dyn.Tracker().Create(testInvGVR, obj, a.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, obj, nil
	})
	if _, err := e.c.Create(context.Background(), "anna", 15*time.Minute, false); err == nil {
		t.Fatal("expected an error")
	}
	if n := len(e.invitations(t)); n != 0 {
		t.Fatalf("no invitation may be left, got %d", n)
	}
}

// Verhalten: list räumt eine Einladung, die vor 30 s abgelaufen ist, nicht
// auf (Uhrabweichung) und zeigt sie als „gerade abgelaufen“.
func TestListKeepsRecentlyExpired(t *testing.T) {
	e := newInviteEnv(t, true, invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-30*time.Second), ""))
	entries, pruned, err := e.c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 0 || len(entries) != 1 || entries[0].State != StateJustExpired || countActions(e.dyn, "delete") != 0 {
		t.Fatalf("got %+v, pruned %d", entries, pruned)
	}
	if out := FormatInvites(entries, pruned); !strings.Contains(out, "gerade abgelaufen") || strings.Contains(out, "offen") {
		t.Fatalf("want \"gerade abgelaufen\":\n%s", out)
	}
}

// Verhalten: Eine bestehende Bindung mit einem zusätzlichen Subjekt gilt als
// anders: nicht überschrieben, keine Einladung.
func TestInviteExistingBindingWithExtraSubjectIsNotOverwritten(t *testing.T) {
	extra := ownBinding("anna", true)
	extra.Subjects = append(extra.Subjects, rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "mallory"})
	e := newInviteEnv(t, true)
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), extra, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true); err == nil {
		t.Fatal("expected an error")
	}
	if b, _ := e.binding(t, "anna"); len(b.Subjects) != 2 || countActions(e.kube, "update")+countActions(e.kube, "delete") != 0 {
		t.Fatalf("binding was changed: %+v", b)
	}
	if n := len(e.invitations(t)); n != 0 {
		t.Fatalf("no invitation may be created, got %d", n)
	}
}

// Verhalten: Das Aufräumen der gerade angelegten Bindung löscht nur genau
// diese (UID-Vorbedingung), keine inzwischen neu angelegte gleichen Namens.
func TestInviteCleanupDeletesOnlyOwnBinding(t *testing.T) {
	e := newInviteEnv(t, true)
	e.dyn.PrependReactor("create", "invitations", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	if _, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true); err == nil {
		t.Fatal("expected an error")
	}
	// the only UID the fake server handed out is the binding's
	uid := types.UID(fmt.Sprintf("crb-uid-%d", e.uids.Load()))
	for _, a := range e.kube.Actions() {
		if d, ok := a.(k8stesting.DeleteAction); ok && a.GetResource().Resource == "clusterrolebindings" {
			p := d.GetDeleteOptions().Preconditions
			if p == nil || p.UID == nil || *p.UID != uid {
				t.Fatalf("cleanup delete without the created binding's UID precondition: %+v", p)
			}
			return
		}
	}
	t.Fatal("no cleanup delete of the binding")
}

// Verhalten: Verbietet RBAC das Anlegen der Bindung, nennt der Fehler das
// nötige Recht bind auf die ClusterRole kube-pulse-viewer.
func TestInviteBindingForbiddenHintsBind(t *testing.T) {
	e := newInviteEnv(t, true)
	e.kube.PrependReactor("create", "clusterrolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(rbacv1.Resource("clusterrolebindings"), "x", errors.New("escalation"))
	})
	_, err := e.c.Create(context.Background(), "anna", 15*time.Minute, true)
	if err == nil || !strings.Contains(err.Error(), "bind") || !strings.Contains(err.Error(), ViewerClusterRole) {
		t.Fatalf("expected a hint on bind for %s, got %v", ViewerClusterRole, err)
	}
	if n := len(e.invitations(t)); n != 0 {
		t.Fatalf("no invitation may be created, got %d", n)
	}
}

// Verhalten: Ein Präfix unter 8 Zeichen wird abgelehnt, auch wenn er
// eindeutig wäre; eine vollständige Kennung geht.
func TestRevokeDeviceShortPrefixRejected(t *testing.T) {
	e := newInviteEnv(t, true, invObj("inv-cccccccccc", "anna", tNow.Add(-time.Hour), devC))
	if _, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{Device: devC[:7]}); err == nil || !strings.Contains(err.Error(), "8") {
		t.Fatalf("expected an error asking for at least 8 characters, got %v", err)
	}
	if countActions(e.dyn, "delete") != 0 {
		t.Fatal("nothing may be deleted")
	}
}

// Verhalten: --id wählt die Einladung über ihren Objektnamen; sie muss der
// Person gehören, sonst Fehler und nichts gelöscht; --device und --id
// zusammen sind ein Fehler.
func TestRevokeByID(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-bbbbbbbbbb", "anna", tNow.Add(-time.Hour), devB),
		invObj("inv-cccccccccc", "bob", tNow.Add(-time.Hour), devC))
	if _, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{ID: "inv-cccccccccc"}); err == nil {
		t.Fatal("an invitation of another person must not be revoked")
	}
	if _, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{ID: "inv-aaaaaaaaaa", Device: devA}); err == nil {
		t.Fatal("--device and --id together must be refused")
	}
	if countActions(e.dyn, "delete") != 0 {
		t.Fatal("nothing may be deleted so far")
	}
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{ID: "inv-bbbbbbbbbb"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deleted) != 1 || r.Deleted[0] != "inv-bbbbbbbbbb" || r.Binding != BindingKept || len(e.invitations(t)) != 2 {
		t.Fatalf("result %+v", r)
	}
}

// Verhalten: Ein Aufräumen, das mit einer Einlösung zusammenfällt (die
// Einladung hat sich seit dem Listen geändert), löscht nicht: der Server
// prüft die resourceVersion-Vorbedingung, der Eintrag bleibt.
func TestListPruneRacingRedeemKeepsEntry(t *testing.T) {
	stale := invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), "")
	e := newInviteEnv(t, true)
	redeemed := invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA)
	redeemed.SetResourceVersion("2")
	if err := e.dyn.Tracker().Add(redeemed); err != nil {
		t.Fatal(err)
	}
	e.dyn.PrependReactor("list", "invitations", func(k8stesting.Action) (bool, runtime.Object, error) {
		l := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*stale.DeepCopy()}}
		l.SetAPIVersion("kubepulse.io/v1alpha1")
		l.SetKind("InvitationList")
		return true, l, nil
	})
	e.dyn.PrependReactor("delete", "invitations", func(a k8stesting.Action) (bool, runtime.Object, error) {
		d := a.(k8stesting.DeleteAction)
		cur, err := e.dyn.Tracker().Get(testInvGVR, d.GetNamespace(), d.GetName())
		if err != nil {
			return true, nil, err
		}
		if p := d.GetDeleteOptions().Preconditions; p != nil && p.ResourceVersion != nil &&
			*p.ResourceVersion != cur.(*unstructured.Unstructured).GetResourceVersion() {
			return true, nil, apierrors.NewConflict(testInvGVR.GroupResource(), d.GetName(), errors.New("resourceVersion changed"))
		}
		return false, nil, nil
	})
	entries, pruned, err := e.c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 0 || len(entries) != 1 {
		t.Fatalf("got %+v, pruned %d", entries, pruned)
	}
	if _, err := e.dyn.Tracker().Get(testInvGVR, testNS, "inv-aaaaaaaaaa"); err != nil {
		t.Fatalf("the just redeemed entry must stay: %v", err)
	}
}

// Verhalten: Scheitert beim revoke das Löschen eines Eintrags, bleibt die
// Bindung, der Fehler nennt die noch nicht gelöschten Einträge, und ein
// zweiter Lauf erledigt den Rest.
func TestRevokePartialFailureKeepsBinding(t *testing.T) {
	e := newInviteEnv(t, true,
		invObj("inv-aaaaaaaaaa", "anna", tNow.Add(-time.Hour), devA),
		invObj("inv-bbbbbbbbbb", "anna", tNow.Add(-time.Hour), devB),
		invObj("inv-cccccccccc", "anna", tNow.Add(time.Minute), ""))
	if _, err := e.kube.RbacV1().ClusterRoleBindings().Create(context.Background(), ownBinding("anna", true), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	fail.Store(true)
	e.dyn.PrependReactor("delete", "invitations", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if fail.Load() && a.(k8stesting.DeleteAction).GetName() == "inv-bbbbbbbbbb" {
			return true, nil, errors.New("connection reset")
		}
		return false, nil, nil
	})
	_, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, left := range []string{"inv-bbbbbbbbbb", BindingName("anna")} {
		if !strings.Contains(err.Error(), left) {
			t.Errorf("error must name what is left (%s): %v", left, err)
		}
	}
	if _, ok := e.binding(t, "anna"); !ok {
		t.Fatal("binding must stay while entries are left")
	}
	fail.Store(false)
	r, err := e.c.Revoke(context.Background(), "anna", RevokeSelector{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Binding != BindingDeleted || len(e.invitations(t)) != 0 {
		t.Fatalf("rerun must complete: %+v, %d left", r, len(e.invitations(t)))
	}
}
