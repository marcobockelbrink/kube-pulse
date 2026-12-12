package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/kubemobadmin/kube-pulse/internal/auth"
	"github.com/kubemobadmin/kube-pulse/internal/invite"
)

// Names the invite command uses in the cluster.
const (
	ViewerClusterRole   = "kube-pulse-viewer"
	InviteBindingPrefix = "kube-pulse-invite-"
	ManagedByLabel      = "app.kubernetes.io/managed-by"
	ManagedByCLI        = "kubepulse-cli"
	// FieldManager is the field manager of everything the CLI writes.
	FieldManager = "kubepulse-cli"
)

// InvitationsGVR is the Invitation resource.
var InvitationsGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

const (
	codeBytes      = 32
	idRandomChars  = 10
	idBase32       = "abcdefghijklmnopqrstuvwxyz234567"
	createAttempts = 5
	shownDevice    = 8 // characters of a device id that list shows
)

// Invites manages Invitation objects and the per-person ClusterRoleBinding
// with the admin's kubeconfig. It never contacts the agent and never redeems.
type Invites struct {
	Dyn       dynamic.Interface
	Kube      kubernetes.Interface
	Namespace string
	Now       func() time.Time // nil = time.Now
	Rand      io.Reader        // nil = crypto/rand.Reader
}

func (c Invites) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c Invites) rand() io.Reader {
	if c.Rand != nil {
		return c.Rand
	}
	return rand.Reader
}

func (c Invites) res() dynamic.ResourceInterface {
	return c.Dyn.Resource(InvitationsGVR).Namespace(c.Namespace)
}

// BindingResult says what Create did with the person's ClusterRoleBinding.
type BindingResult int

const (
	BindingSkipped BindingResult = iota // --no-binding
	BindingCreated
	BindingExisted
)

// NewInvite is a created invitation. Code exists only here: the cluster
// holds only its SHA-256.
type NewInvite struct {
	ID, Person string
	Code       []byte
	ExpiresAt  time.Time
	Binding    BindingResult
}

// BindingName is the ClusterRoleBinding of an invited person.
func BindingName(person string) string { return InviteBindingPrefix + person }

// Create creates an invitation for person valid for valid (0 < valid <= 24h).
// Person and validity are checked before anything is sent to the cluster.
//
// Order: with binding, first the ClusterRole kube-pulse-viewer is checked
// and the binding ensured, then the invitation is created. The code leaves
// this function only after both steps worked, so no step can leave a usable
// invitation behind that the admin does not know of: if creating the
// invitation fails, a binding created in this run is deleted again (one
// that existed before stays); if even that delete fails, the error names
// the binding that is left.
func (c Invites) Create(ctx context.Context, person string, valid time.Duration, binding bool) (NewInvite, error) {
	if !invite.ValidPerson(person) {
		return NewInvite{}, fmt.Errorf("invalid person %q: must match ^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$ (1-40 characters)", person)
	}
	if valid <= 0 || valid > invite.MaxValidity {
		return NewInvite{}, fmt.Errorf("--valid %v: must be more than 0 and at most %v", valid, invite.MaxValidity)
	}
	code := make([]byte, codeBytes)
	if _, err := io.ReadFull(c.rand(), code); err != nil {
		return NewInvite{}, fmt.Errorf("generate invitation code: %w", err)
	}
	out := NewInvite{Person: person, Code: code, Binding: BindingSkipped}
	if binding {
		var err error
		if out.Binding, err = c.ensureBinding(ctx, person); err != nil {
			return NewInvite{}, err
		}
	}
	// RFC 3339 in the object has whole seconds; truncate so ExpiresAt is
	// exactly what is stored.
	out.ExpiresAt = c.now().Add(valid).UTC().Truncate(time.Second)
	sum := sha256.Sum256(code)
	id, err := c.createInvitation(ctx, person, hex.EncodeToString(sum[:]), out.ExpiresAt)
	if err != nil {
		if out.Binding == BindingCreated {
			if derr := c.Kube.RbacV1().ClusterRoleBindings().Delete(ctx, BindingName(person), metav1.DeleteOptions{}); derr != nil && !apierrors.IsNotFound(derr) {
				return NewInvite{}, fmt.Errorf("%w; the ClusterRoleBinding %s created just now is left (delete it by hand): %v", err, BindingName(person), derr)
			}
		}
		return NewInvite{}, err
	}
	out.ID = id
	return out, nil
}

// createInvitation creates the object under a random name, retrying a few
// times with a new name if the name is taken.
func (c Invites) createInvitation(ctx context.Context, person, codeHash string, expires time.Time) (string, error) {
	for range createAttempts {
		id, err := c.newID()
		if err != nil {
			return "", err
		}
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": InvitationsGVR.GroupVersion().String(),
			"kind":       "Invitation",
			"metadata":   map[string]any{"name": id, "namespace": c.Namespace},
			"spec": map[string]any{
				"person":    person,
				"codeHash":  codeHash,
				"expiresAt": expires.Format(time.RFC3339),
			},
		}}
		_, err = c.res().Create(ctx, obj, metav1.CreateOptions{FieldManager: FieldManager})
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return "", kubeErr("create invitation in namespace "+c.Namespace, err)
		}
		return id, nil
	}
	return "", fmt.Errorf("create invitation: %d random names were all taken", createAttempts)
}

// newID is "inv-" plus 10 random lowercase base32 characters (a DNS label).
func (c Invites) newID() (string, error) {
	b := make([]byte, idRandomChars)
	if _, err := io.ReadFull(c.rand(), b); err != nil {
		return "", fmt.Errorf("generate invitation name: %w", err)
	}
	for i := range b {
		b[i] = idBase32[b[i]&31] // 256 is a multiple of 32: uniform
	}
	return "inv-" + string(b), nil
}

func wantBinding(person string) *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: BindingName(person), Labels: map[string]string{ManagedByLabel: ManagedByCLI}},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: ViewerClusterRole},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: auth.InviteUserPrefix + person}},
	}
}

// sameBinding: same roleRef and exactly the one subject (labels aside).
func sameBinding(a, b *rbacv1.ClusterRoleBinding) bool {
	return a.RoleRef == b.RoleRef && len(a.Subjects) == 1 && len(b.Subjects) == 1 && a.Subjects[0] == b.Subjects[0]
}

// ensureBinding makes sure the person's binding exists with the expected
// content; an existing one with other content is an error, never changed.
func (c Invites) ensureBinding(ctx context.Context, person string) (BindingResult, error) {
	if _, err := c.Kube.RbacV1().ClusterRoles().Get(ctx, ViewerClusterRole, metav1.GetOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, fmt.Errorf("ClusterRole %s not found: invitations are not enabled in the chart (set invite.enabled=true), "+
				"or bind invite:%s yourself and use --no-binding", ViewerClusterRole, person)
		}
		return 0, kubeErr("read ClusterRole "+ViewerClusterRole, err)
	}
	want := wantBinding(person)
	crbs := c.Kube.RbacV1().ClusterRoleBindings()
	check := func(cur *rbacv1.ClusterRoleBinding) (BindingResult, error) {
		if !sameBinding(cur, want) {
			return 0, fmt.Errorf("ClusterRoleBinding %s already exists with other roleRef or subjects; not overwritten "+
				"(remove it or use --no-binding)", want.Name)
		}
		return BindingExisted, nil
	}
	cur, err := crbs.Get(ctx, want.Name, metav1.GetOptions{})
	switch {
	case err == nil:
		return check(cur)
	case !apierrors.IsNotFound(err):
		return 0, kubeErr("read ClusterRoleBinding "+want.Name, err)
	}
	if _, err := crbs.Create(ctx, want, metav1.CreateOptions{FieldManager: FieldManager}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return 0, kubeErr("create ClusterRoleBinding "+want.Name, err)
		}
		// created concurrently: compare what is there now
		if cur, err = crbs.Get(ctx, want.Name, metav1.GetOptions{}); err != nil {
			return 0, kubeErr("read ClusterRoleBinding "+want.Name, err)
		}
		return check(cur)
	}
	return BindingCreated, nil
}

// kubeErr says plainly when RBAC forbids the admin an action.
func kubeErr(what string, err error) error {
	if apierrors.IsForbidden(err) {
		return fmt.Errorf("%s: not allowed for your kubeconfig user (see kubepulse invite -h for the rights needed): %w", what, err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// InviteState is the state of one listed invitation.
type InviteState int

const (
	StateOpen InviteState = iota
	StateRedeemed
	StateExpired   // expired and never redeemed, but could not be pruned
	StateMalformed // the object does not parse
)

// InviteEntry is one listed invitation (no code hash, no fingerprints).
type InviteEntry struct {
	Person, ID   string
	State        InviteState
	ExpiresAt    time.Time
	RedeemedAt   time.Time
	DeviceID     string
	CertNotAfter time.Time
	Field        string // StateMalformed: the field that failed to parse
}

// List lists the invitations of the namespace, sorted by person and id.
// Invitations that are expired and never redeemed are deleted (pruned) and
// counted instead of listed; redeemed ones are never pruned, they are the
// device's access. A prune is conditional on the listed resourceVersion, so
// an invitation that changed meanwhile (say, was just redeemed) stays.
func (c Invites) List(ctx context.Context) ([]InviteEntry, int, error) {
	l, err := c.res().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, 0, kubeErr("list invitations in namespace "+c.Namespace, err)
	}
	now := c.now()
	var out []InviteEntry
	pruned := 0
	for i := range l.Items {
		u := &l.Items[i]
		inv, perr := invite.Parse(u)
		if perr != nil {
			person, _, _ := unstructured.NestedString(u.Object, "spec", "person")
			out = append(out, InviteEntry{Person: person, ID: u.GetName(), State: StateMalformed, Field: invite.MalformedField(perr)})
			continue
		}
		e := InviteEntry{Person: inv.Person, ID: inv.ID, ExpiresAt: inv.ExpiresAt, RedeemedAt: inv.RedeemedAt,
			DeviceID: inv.DeviceID, CertNotAfter: inv.CertNotAfter}
		switch {
		case redeemed(inv):
			e.State = StateRedeemed
		case now.Before(inv.ExpiresAt):
			e.State = StateOpen
		default:
			rv := u.GetResourceVersion()
			err := c.res().Delete(ctx, u.GetName(), metav1.DeleteOptions{Preconditions: &metav1.Preconditions{ResourceVersion: &rv}})
			switch {
			case err == nil, apierrors.IsNotFound(err):
				pruned++
				continue
			case apierrors.IsConflict(err):
				e.State = StateExpired // changed meanwhile: keep, show as it was listed
			default:
				return nil, pruned, kubeErr("delete expired invitation "+u.GetName(), err)
			}
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Person != out[j].Person {
			return out[i].Person < out[j].Person
		}
		return out[i].ID < out[j].ID
	})
	return out, pruned, nil
}

func redeemed(inv invite.Invitation) bool {
	return !inv.RedeemedAt.IsZero() || inv.DeviceID != "" || inv.CertSHA256 != ""
}

const listTime = "2006-01-02 15:04"

// shortDevice is the part of a device id that list shows.
func shortDevice(id string) string {
	id = clean(id)
	if len(id) > shownDevice {
		return id[:shownDevice]
	}
	return id
}

// FormatInvites renders the list as a table, with a line on pruned entries.
func FormatInvites(entries []InviteEntry, pruned int) string {
	var b strings.Builder
	if len(entries) == 0 {
		b.WriteString("Keine Einladungen.\n")
	} else {
		w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "PERSON\tEINLADUNG\tSTATUS")
		for _, e := range entries {
			fmt.Fprintf(w, "%s\t%s\t%s\n", clean(e.Person), clean(e.ID), stateText(e))
		}
		_ = w.Flush()
	}
	if pruned > 0 {
		fmt.Fprintf(&b, "%d abgelaufene, nie eingelöste Einladung(en) aufgeräumt.\n", pruned)
	}
	return b.String()
}

func stateText(e InviteEntry) string {
	switch e.State {
	case StateOpen:
		return "offen bis " + e.ExpiresAt.Local().Format(listTime)
	case StateRedeemed:
		s := "eingelöst"
		if !e.RedeemedAt.IsZero() {
			s += " " + e.RedeemedAt.Local().Format(listTime)
		}
		s += ", Gerät " + shortDevice(e.DeviceID)
		if !e.CertNotAfter.IsZero() {
			s += ", Zertifikat bis " + e.CertNotAfter.Local().Format(listTime)
		}
		return s
	case StateExpired:
		return "abgelaufen " + e.ExpiresAt.Local().Format(listTime)
	default:
		return "fehlerhaft (Feld " + e.Field + ")"
	}
}

// BindingOutcome is what Revoke did with the person's binding.
type BindingOutcome int

const (
	BindingKept    BindingOutcome = iota // --device: not touched
	BindingDeleted                       // carried the CLI label: deleted
	BindingForeign                       // no CLI label: managed elsewhere, left alone
	BindingAbsent                        // there was none
)

// RevokeResult says what Revoke did.
type RevokeResult struct {
	Deleted []string // invitation ids, sorted
	Device  string   // --device: the full device id that was revoked
	Binding BindingOutcome
}

// Revoke without device deletes all invitations of person (open and
// redeemed; malformed ones too, matched by spec.person) and the person's
// ClusterRoleBinding if it carries the CLI label. With device it deletes
// only the invitation whose status.deviceID equals device or, failing that,
// is the only one starting with it, and keeps the binding; no match or an
// ambiguous prefix is an error and deletes nothing.
func (c Invites) Revoke(ctx context.Context, person, device string) (RevokeResult, error) {
	if !invite.ValidPerson(person) {
		return RevokeResult{}, fmt.Errorf("invalid person %q", person)
	}
	l, err := c.res().List(ctx, metav1.ListOptions{})
	if err != nil {
		return RevokeResult{}, kubeErr("list invitations in namespace "+c.Namespace, err)
	}
	var mine []unstructured.Unstructured
	for _, u := range l.Items {
		if p, _, _ := unstructured.NestedString(u.Object, "spec", "person"); p == person {
			mine = append(mine, u)
		}
	}
	var res RevokeResult
	if device != "" {
		u, err := pickDevice(mine, person, device)
		if err != nil {
			return RevokeResult{}, err
		}
		mine = []unstructured.Unstructured{u}
		res.Device, _, _ = unstructured.NestedString(u.Object, "status", "deviceID")
	}
	for _, u := range mine {
		if err := c.res().Delete(ctx, u.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return res, kubeErr("delete invitation "+u.GetName(), err)
		}
		res.Deleted = append(res.Deleted, u.GetName())
	}
	sort.Strings(res.Deleted)
	if device != "" {
		res.Binding = BindingKept
		return res, nil
	}
	res.Binding, err = c.revokeBinding(ctx, person)
	return res, err
}

func pickDevice(items []unstructured.Unstructured, person, device string) (unstructured.Unstructured, error) {
	var prefixed []unstructured.Unstructured
	for _, u := range items {
		d, _, _ := unstructured.NestedString(u.Object, "status", "deviceID")
		if d == "" {
			continue
		}
		if d == device {
			return u, nil
		}
		if strings.HasPrefix(d, device) {
			prefixed = append(prefixed, u)
		}
	}
	switch len(prefixed) {
	case 1:
		return prefixed[0], nil
	case 0:
		return unstructured.Unstructured{}, fmt.Errorf("no device %q of %s (see kubepulse invite list); nothing deleted", device, person)
	default:
		return unstructured.Unstructured{}, fmt.Errorf("device %q is ambiguous: %d devices of %s start with it; give more characters; nothing deleted",
			device, len(prefixed), person)
	}
}

func (c Invites) revokeBinding(ctx context.Context, person string) (BindingOutcome, error) {
	name := BindingName(person)
	crbs := c.Kube.RbacV1().ClusterRoleBindings()
	b, err := crbs.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return BindingAbsent, nil
	case err != nil:
		return 0, kubeErr("read ClusterRoleBinding "+name, err)
	case b.Labels[ManagedByLabel] != ManagedByCLI:
		return BindingForeign, nil
	}
	uid := b.UID
	if err := crbs.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		return 0, kubeErr("delete ClusterRoleBinding "+name, err)
	}
	return BindingDeleted, nil
}

// FormatRevoke renders the result of Revoke.
func FormatRevoke(person string, r RevokeResult) string {
	var b strings.Builder
	switch {
	case r.Device != "":
		fmt.Fprintf(&b, "Gerät %s von %s entzogen (Einladung %s); offene Verbindungen enden sofort.\n",
			shortDevice(r.Device), person, strings.Join(r.Deleted, ", "))
	case len(r.Deleted) > 0:
		fmt.Fprintf(&b, "%d Einladung(en) von %s gelöscht: %s\n", len(r.Deleted), person, strings.Join(r.Deleted, ", "))
	default:
		fmt.Fprintf(&b, "Keine Einladungen von %s im Namespace.\n", person)
	}
	name := BindingName(person)
	switch r.Binding {
	case BindingKept:
		fmt.Fprintf(&b, "Bindung %s bleibt (für die anderen Geräte von %s).\n", name, person)
	case BindingDeleted:
		fmt.Fprintf(&b, "Bindung %s gelöscht.\n", name)
	case BindingForeign:
		fmt.Fprintf(&b, "Hinweis: Bindung %s bleibt: ohne Label %s=%s, wird anderswo verwaltet (z. B. GitOps).\n", name, ManagedByLabel, ManagedByCLI)
	case BindingAbsent:
		fmt.Fprintf(&b, "Keine Bindung %s vorhanden.\n", name)
	}
	return b.String()
}
