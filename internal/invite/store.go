package invite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"
)

var invitationsGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

const (
	deviceIndex = "deviceID"
	// maxDisconnect is how long the watch may be down before Ready fails.
	maxDisconnect = 5 * time.Minute
)

// Store gives read access to invitations and optimistic status updates.
type Store interface {
	Get(id string) (Invitation, bool)
	// ByDevice returns the redeemed invitation holding deviceID; it fails closed
	// (not found) if several invitations claim the same device id.
	ByDevice(deviceID string) (Invitation, bool)
	// UpdateStatus writes only the status, with inv.ResourceVersion, never
	// retrying. It returns ErrConflict if that version is stale and an error
	// without calling the API if inv.ID or inv.ResourceVersion is empty.
	UpdateStatus(ctx context.Context, inv Invitation) (Invitation, error)
	// Ready returns ErrUnavailable if never loaded or disconnected > 5 min.
	Ready(now time.Time) error
	// OnDelete registers fn, called with the device id of every redeemed
	// invitation that is deleted. Callbacks registered later miss earlier
	// deletes, run asynchronously on the store's goroutine (keep them fast; they
	// must not panic), and are only a fast path: a delete can be missed across
	// restarts, so callers must still check ByDevice/Get on every request.
	OnDelete(fn func(deviceID string))
	// OnCertChange registers fn, called when a redeemed invitation changes so
	// that certificates of its device that were valid may no longer be:
	// the current certificate (certSHA256) changed, or the invitation turned
	// unusable (malformed, not redeemed, other person or device id). fn gets
	// the old device id and the fingerprint that is current now ("" = none).
	// Same rules as OnDelete: asynchronous, in event order, only a fast path.
	OnCertChange(fn func(deviceID, currentCertSHA256 string))
}

type store struct {
	c   dynamic.Interface
	ns  string
	now func() time.Time
	inf cache.SharedIndexInformer

	mu           sync.Mutex
	disconnected time.Time         // zero = connected
	pending      map[string]string // invitation id -> device id written by UpdateStatus, until the watch shows it
	onDelete     []func(deviceID string)
	onCertChange []func(deviceID, currentCertSHA256 string)
}

// NewStore starts a watch over invitations in namespace. The informer stops
// when ctx is cancelled.
func NewStore(ctx context.Context, c dynamic.Interface, namespace string, now func() time.Time) Store {
	s := &store{c: c, ns: namespace, now: now, pending: map[string]string{}}
	res := c.Resource(invitationsGVR).Namespace(namespace)
	lw := &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
			s.begin(s.now())
			l, err := res.List(ctx, o)
			s.end(err)
			return l, err
		},
		WatchFuncWithContext: func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
			s.begin(s.now())
			w, err := res.Watch(ctx, o)
			s.end(err)
			return w, err
		},
	}
	s.inf = cache.NewSharedIndexInformer(cache.ToListWatcherWithWatchListSemantics(lw, c), &unstructured.Unstructured{}, 0, cache.Indexers{deviceIndex: deviceKeys})
	_, _ = s.inf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    s.seen,
		UpdateFunc: func(o, n any) { s.seen(n); s.changed(o, n) },
		DeleteFunc: s.deleted,
	})
	go s.inf.Run(ctx.Done())
	return s
}

// begin stamps the disconnect time before a list/watch call if none is set, so
// a call that never returns still turns Unavailable; end clears it on success.
func (s *store) begin(started time.Time) {
	s.mu.Lock()
	if s.disconnected.IsZero() {
		s.disconnected = started
	}
	s.mu.Unlock()
}

func (s *store) end(err error) {
	if err != nil {
		return
	}
	s.mu.Lock()
	s.disconnected = time.Time{}
	s.mu.Unlock()
}

func deviceKeys(obj any) ([]string, error) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, nil
	}
	if d, _, _ := unstructured.NestedString(u.Object, "status", "deviceID"); d != "" {
		return []string{d}, nil
	}
	return nil, nil
}

// seen handles add/update events: forget a remembered device once the watch
// shows it, and log malformed objects (name and field only).
func (s *store) seen(obj any) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
	}
	if dev, _, _ := unstructured.NestedString(u.Object, "status", "deviceID"); dev != "" {
		s.mu.Lock()
		delete(s.pending, u.GetName())
		s.mu.Unlock()
	}
	if _, err := parse(u); err != nil {
		var fe *fieldError
		if errors.As(err, &fe) {
			slog.Warn("skipping malformed invitation", "name", u.GetName(), "field", fe.field)
		}
	}
}

func (s *store) deleted(obj any) {
	if t, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = t.Obj
	}
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
	}
	dev, _, _ := unstructured.NestedString(u.Object, "status", "deviceID")
	s.mu.Lock()
	if remembered := s.pending[u.GetName()]; dev == "" {
		dev = remembered // redeemed and deleted inside one watch gap
	}
	delete(s.pending, u.GetName())
	fns := append([]func(string){}, s.onDelete...)
	s.mu.Unlock()
	if dev == "" {
		return
	}
	for _, fn := range fns {
		fn(dev)
	}
}

// changed handles update events of redeemed invitations: if the old object
// held a device id and the new one no longer names the same current
// certificate for it (certSHA256 changed, or the invitation is malformed,
// not redeemed, of another person or device id now), it reports the old
// device id and the certificate that is current now ("" = none). A change
// of only pendingCertSHA256 (a renewal) reports nothing.
func (s *store) changed(oldObj, newObj any) {
	ou, ok := oldObj.(*unstructured.Unstructured)
	if !ok {
		return
	}
	oldDev, _, _ := unstructured.NestedString(ou.Object, "status", "deviceID")
	if oldDev == "" {
		return
	}
	oldCert, _, _ := unstructured.NestedString(ou.Object, "status", "certSHA256")
	oldPerson, _, _ := unstructured.NestedString(ou.Object, "spec", "person")
	current := ""
	if nu, ok := newObj.(*unstructured.Unstructured); ok {
		if inv, err := parse(nu); err == nil && !inv.RedeemedAt.IsZero() && inv.DeviceID == oldDev && inv.Person == oldPerson {
			current = inv.CertSHA256
		}
	}
	if current != "" && current == oldCert {
		return
	}
	s.mu.Lock()
	fns := append([]func(string, string){}, s.onCertChange...)
	s.mu.Unlock()
	for _, fn := range fns {
		fn(oldDev, current)
	}
}

func (s *store) OnCertChange(fn func(deviceID, currentCertSHA256 string)) {
	s.mu.Lock()
	s.onCertChange = append(s.onCertChange, fn)
	s.mu.Unlock()
}

func (s *store) OnDelete(fn func(deviceID string)) {
	s.mu.Lock()
	s.onDelete = append(s.onDelete, fn)
	s.mu.Unlock()
}

func (s *store) Get(id string) (Invitation, bool) {
	obj, exists, err := s.inf.GetStore().GetByKey(s.ns + "/" + id)
	if err != nil || !exists {
		return Invitation{}, false
	}
	return fromObj(obj)
}

func (s *store) ByDevice(deviceID string) (Invitation, bool) {
	if deviceID == "" {
		return Invitation{}, false
	}
	objs, err := s.inf.GetIndexer().ByIndex(deviceIndex, deviceID)
	if err != nil || len(objs) != 1 { // several holders: fail closed
		return Invitation{}, false
	}
	inv, ok := fromObj(objs[0])
	if !ok || inv.RedeemedAt.IsZero() {
		return Invitation{}, false
	}
	return inv, true
}

func (s *store) pendingLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

func (s *store) remember(id, deviceID string) {
	if deviceID == "" {
		return
	}
	if cur, exists, err := s.inf.GetStore().GetByKey(s.ns + "/" + id); err == nil && exists {
		if u, isU := cur.(*unstructured.Unstructured); isU {
			if dev, _, _ := unstructured.NestedString(u.Object, "status", "deviceID"); dev != "" {
				return // the watch already shows it
			}
		}
	}
	s.mu.Lock()
	s.pending[id] = deviceID
	s.mu.Unlock()
}

func fromObj(o any) (Invitation, bool) {
	u, ok := o.(*unstructured.Unstructured)
	if !ok {
		return Invitation{}, false
	}
	inv, err := parse(u)
	if err != nil {
		return Invitation{}, false
	}
	return inv, true
}

func (s *store) Ready(now time.Time) error {
	if !s.inf.HasSynced() {
		return ErrUnavailable
	}
	s.mu.Lock()
	d := s.disconnected
	s.mu.Unlock()
	if !d.IsZero() && now.Sub(d) > maxDisconnect {
		return ErrUnavailable
	}
	return nil
}

// UpdateStatus writes only the status subresource, sending the cached object
// with inv.ResourceVersion and the new status. No retry on conflict.
func (s *store) UpdateStatus(ctx context.Context, inv Invitation) (Invitation, error) {
	if inv.ID == "" || inv.ResourceVersion == "" {
		return Invitation{}, errors.New("invite: update status needs id and resourceVersion")
	}
	cur, exists, err := s.inf.GetStore().GetByKey(s.ns + "/" + inv.ID)
	if err != nil {
		return Invitation{}, err
	}
	cu, ok := cur.(*unstructured.Unstructured)
	if !exists || !ok {
		return Invitation{}, fmt.Errorf("invite: invitation %q not found", inv.ID)
	}
	obj := cu.DeepCopy()
	obj.SetResourceVersion(inv.ResourceVersion)
	status := map[string]any{}
	setStr := func(k, v string) {
		if v != "" {
			status[k] = v
		}
	}
	setTime := func(k string, t time.Time) {
		if !t.IsZero() {
			status[k] = t.UTC().Format(time.RFC3339)
		}
	}
	setTime("redeemedAt", inv.RedeemedAt)
	setStr("deviceID", inv.DeviceID)
	setStr("certSHA256", inv.CertSHA256)
	setStr("pendingCertSHA256", inv.PendingCertSHA256)
	setTime("certNotAfter", inv.CertNotAfter)
	obj.Object["status"] = status

	out, err := s.c.Resource(invitationsGVR).Namespace(s.ns).UpdateStatus(ctx, obj, metav1.UpdateOptions{})
	if err != nil {
		if apierrors.IsConflict(err) {
			return Invitation{}, ErrConflict
		}
		return Invitation{}, fmt.Errorf("invite: update status: %w", err)
	}
	res, err := parse(out)
	if err != nil {
		return Invitation{}, fmt.Errorf("invite: update status: %w", err)
	}
	s.remember(inv.ID, res.DeviceID)
	return res, nil
}

// Parse reads one Invitation object the way the store does. A malformed
// object returns an error that names only the field (see MalformedField),
// never its value.
func Parse(u *unstructured.Unstructured) (Invitation, error) { return parse(u) }

// MalformedField is the field named by an error from Parse ("" if none).
func MalformedField(err error) string {
	var fe *fieldError
	if errors.As(err, &fe) {
		return fe.field
	}
	return ""
}

// fieldError names the field that failed to parse, never its value.
type fieldError struct{ field string }

func (e *fieldError) Error() string { return "invite: malformed field " + e.field }

func parse(u *unstructured.Unstructured) (Invitation, error) {
	inv := Invitation{
		ID: u.GetName(), ResourceVersion: u.GetResourceVersion(),
		CreatedAt: u.GetCreationTimestamp().Time,
	}
	person, ok, _ := unstructured.NestedString(u.Object, "spec", "person")
	if !ok {
		return inv, &fieldError{"spec.person"}
	}
	inv.Person = person
	hs, _, _ := unstructured.NestedString(u.Object, "spec", "codeHash")
	if len(hs) != 64 || hs != lower(hs) {
		return inv, &fieldError{"spec.codeHash"}
	}
	if b, err := hex.DecodeString(hs); err != nil || len(b) != sha256.Size {
		return inv, &fieldError{"spec.codeHash"}
	} else {
		copy(inv.CodeHash[:], b)
	}
	var err error
	if inv.ExpiresAt, err = reqTime(u, "spec", "expiresAt"); err != nil {
		return inv, err
	}
	if inv.RedeemedAt, err = optTime(u, "status", "redeemedAt"); err != nil {
		return inv, err
	}
	if inv.CertNotAfter, err = optTime(u, "status", "certNotAfter"); err != nil {
		return inv, err
	}
	for k, dst := range map[string]*string{
		"deviceID": &inv.DeviceID, "certSHA256": &inv.CertSHA256, "pendingCertSHA256": &inv.PendingCertSHA256,
	} {
		v, _, err := optString(u, "status", k)
		if err != nil {
			return inv, err
		}
		*dst = v
	}
	return inv, nil
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func reqTime(u *unstructured.Unstructured, path ...string) (time.Time, error) {
	v, ok, _ := unstructured.NestedString(u.Object, path...)
	if !ok {
		return time.Time{}, &fieldError{fmt.Sprint(path[0], ".", path[1])}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, &fieldError{fmt.Sprint(path[0], ".", path[1])}
	}
	return t, nil
}

// optString reads an optional string; a present non-string value is malformed.
func optString(u *unstructured.Unstructured, path ...string) (string, bool, error) {
	v, found, err := unstructured.NestedFieldNoCopy(u.Object, path...)
	field := &fieldError{fmt.Sprint(path[0], ".", path[len(path)-1])}
	if err != nil {
		return "", false, field
	}
	if !found {
		return "", false, nil
	}
	str, ok := v.(string)
	if !ok {
		return "", true, field
	}
	return str, true, nil
}

// optTime reads an optional RFC 3339 time; present but unparsable is malformed.
func optTime(u *unstructured.Unstructured, path ...string) (time.Time, error) {
	v, found, err := optString(u, path...)
	if err != nil || !found {
		return time.Time{}, err
	}
	t, perr := time.Parse(time.RFC3339, v)
	if perr != nil {
		return time.Time{}, &fieldError{fmt.Sprint(path[0], ".", path[len(path)-1])}
	}
	return t, nil
}
