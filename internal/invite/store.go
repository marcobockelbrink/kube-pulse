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
	ByDevice(deviceID string) (Invitation, bool)
	// UpdateStatus returns ErrConflict if inv.ResourceVersion is stale.
	UpdateStatus(ctx context.Context, inv Invitation) (Invitation, error)
	// Ready returns ErrUnavailable if never loaded or disconnected > 5 min.
	Ready(now time.Time) error
	OnDelete(fn func(deviceID string))
}

type store struct {
	c   dynamic.Interface
	ns  string
	now func() time.Time
	inf cache.SharedIndexInformer

	mu           sync.Mutex
	disconnected time.Time // zero = connected
	onDelete     []func(deviceID string)
}

// NewStore starts a watch over invitations in namespace. The informer stops
// when ctx is cancelled.
func NewStore(ctx context.Context, c dynamic.Interface, namespace string, now func() time.Time) Store {
	s := &store{c: c, ns: namespace, now: now}
	res := c.Resource(invitationsGVR).Namespace(namespace)
	lw := &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
			t := s.now()
			l, err := res.List(ctx, o)
			s.track(t, err)
			return l, err
		},
		WatchFuncWithContext: func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
			t := s.now()
			w, err := res.Watch(ctx, o)
			s.track(t, err)
			return w, err
		},
	}
	s.inf = cache.NewSharedIndexInformer(cache.ToListWatcherWithWatchListSemantics(lw, c), &unstructured.Unstructured{}, 0, cache.Indexers{deviceIndex: deviceKeys})
	_, _ = s.inf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    s.checkWellFormed,
		UpdateFunc: func(_, n any) { s.checkWellFormed(n) },
		DeleteFunc: s.deleted,
	})
	go s.inf.Run(ctx.Done())
	return s
}

// track records a failing list/watch (stamped with the time the call began, so
// the clock reading precedes any observable failure) and clears it on success.
func (s *store) track(started time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err == nil:
		s.disconnected = time.Time{}
	case s.disconnected.IsZero():
		s.disconnected = started
	}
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

func (s *store) checkWellFormed(obj any) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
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
	if dev == "" {
		return
	}
	s.mu.Lock()
	fns := append([]func(string){}, s.onDelete...)
	s.mu.Unlock()
	for _, fn := range fns {
		fn(dev)
	}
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
	if err != nil {
		return Invitation{}, false
	}
	for _, o := range objs {
		if inv, ok := fromObj(o); ok {
			return inv, true
		}
	}
	return Invitation{}, false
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
	return res, nil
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
	inv.DeviceID, _, _ = unstructured.NestedString(u.Object, "status", "deviceID")
	inv.CertSHA256, _, _ = unstructured.NestedString(u.Object, "status", "certSHA256")
	inv.PendingCertSHA256, _, _ = unstructured.NestedString(u.Object, "status", "pendingCertSHA256")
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

func optTime(u *unstructured.Unstructured, path ...string) (time.Time, error) {
	if _, ok, _ := unstructured.NestedString(u.Object, path...); !ok {
		return time.Time{}, nil
	}
	return reqTime(u, path...)
}
