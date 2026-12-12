package invite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

const ns = "kube-pulse"

var gvr = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "invitations"}

// fakeClock is the injected clock; time rules are driven only through it.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func hashHex(code string) string {
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

type objOpt func(map[string]any)

func withStatus(deviceID string) objOpt {
	return func(o map[string]any) {
		o["status"] = map[string]any{
			"redeemedAt": t0.Add(time.Minute).Format(time.RFC3339),
			"deviceID":   deviceID,
			"certSHA256": "aa",
		}
	}
}

func withSpec(k string, v any) objOpt {
	return func(o map[string]any) { o["spec"].(map[string]any)[k] = v }
}

func newObj(name, rv string, opts ...objOpt) *unstructured.Unstructured {
	o := map[string]any{
		"apiVersion": "kubepulse.io/v1alpha1",
		"kind":       "Invitation",
		"metadata": map[string]any{
			"name": name, "namespace": ns, "resourceVersion": rv,
			"creationTimestamp": t0.Format(time.RFC3339),
		},
		"spec": map[string]any{
			"person":    "anna",
			"codeHash":  hashHex("code-" + name),
			"expiresAt": t0.Add(DefaultValidity).Format(time.RFC3339),
		},
	}
	for _, f := range opts {
		f(o)
	}
	return &unstructured.Unstructured{Object: o}
}

func newClient(objs ...runtime.Object) *fake.FakeDynamicClient {
	return fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{gvr: "InvitationList"}, objs...)
}

// optimisticLocking makes the fake behave like the API server on UpdateStatus:
// dynamic/fake (v0.37.3) neither compares nor bumps metadata.resourceVersion,
// so a stale write would silently succeed. This reactor returns Conflict for a
// stale resourceVersion and otherwise bumps it.
func optimisticLocking(c *fake.FakeDynamicClient) {
	c.PrependReactor("update", "invitations", func(a clienttesting.Action) (bool, runtime.Object, error) {
		ua := a.(clienttesting.UpdateAction)
		if ua.GetSubresource() != "status" {
			return false, nil, nil
		}
		in := ua.GetObject().(*unstructured.Unstructured).DeepCopy()
		cur, err := c.Tracker().Get(gvr, ua.GetNamespace(), in.GetName())
		if err != nil {
			return true, nil, err
		}
		curU := cur.(*unstructured.Unstructured)
		if in.GetResourceVersion() != curU.GetResourceVersion() {
			return true, nil, apierrors.NewConflict(gvr.GroupResource(), in.GetName(), errors.New("stale resourceVersion"))
		}
		n, _ := strconv.Atoi(curU.GetResourceVersion())
		in.SetResourceVersion(strconv.Itoa(n + 1))
		if err := c.Tracker().Update(gvr, in, ua.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, in, nil
	})
}

// eventually polls for asynchronous informer delivery only (never for time
// rules, which run on fakeClock).
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	eventuallyWithin(t, 2*time.Second, what, cond)
}

// eventuallyWithin is eventually with a longer cap, for reflector backoff.
func eventuallyWithin(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func startStore(t *testing.T, c *fake.FakeDynamicClient, clk *fakeClock) Store {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return NewStore(ctx, c, ns, clk.Now)
}

func waitGet(t *testing.T, s Store, id string) Invitation {
	t.Helper()
	var inv Invitation
	eventually(t, "invitation "+id+" in store", func() bool {
		var ok bool
		inv, ok = s.Get(id)
		return ok
	})
	return inv
}

func TestGetMapsFields(t *testing.T) {
	c := newClient(newObj("inv-1", "10", withStatus("dev-1")))
	s := startStore(t, c, &fakeClock{t: t0})
	inv := waitGet(t, s, "inv-1")
	if inv.ID != "inv-1" || inv.ResourceVersion != "10" || inv.Person != "anna" {
		t.Errorf("identity fields wrong: %+v", inv)
	}
	want := sha256.Sum256([]byte("code-inv-1"))
	if inv.CodeHash != want {
		t.Errorf("CodeHash = %x, want %x", inv.CodeHash, want)
	}
	if !inv.CreatedAt.Equal(t0) || !inv.ExpiresAt.Equal(t0.Add(DefaultValidity)) {
		t.Errorf("times wrong: created=%v expires=%v", inv.CreatedAt, inv.ExpiresAt)
	}
	if inv.DeviceID != "dev-1" || inv.CertSHA256 != "aa" || inv.RedeemedAt.IsZero() {
		t.Errorf("status fields wrong: %+v", inv)
	}
}

func TestMalformedSpecIsNotReturned(t *testing.T) {
	c := newClient(
		newObj("bad-hash", "1", withSpec("codeHash", "XYZ")),
		newObj("bad-time", "2", withSpec("expiresAt", "tomorrow-ish")),
		newObj("good", "3"),
	)
	s := startStore(t, c, &fakeClock{t: t0})
	waitGet(t, s, "good") // store is up and processed the list
	for _, id := range []string{"bad-hash", "bad-time"} {
		if inv, ok := s.Get(id); ok {
			t.Errorf("malformed %s returned as invitation: %+v", id, inv)
		}
	}
}

func TestByDeviceFindsRedeemed(t *testing.T) {
	c := newClient(newObj("open", "1"), newObj("done", "2", withStatus("dev-7")))
	s := startStore(t, c, &fakeClock{t: t0})
	waitGet(t, s, "done")
	inv, ok := s.ByDevice("dev-7")
	if !ok || inv.ID != "done" {
		t.Errorf("ByDevice(dev-7) = %+v, %v; want done", inv, ok)
	}
	if _, ok := s.ByDevice("dev-unknown"); ok {
		t.Error("ByDevice found an unknown device")
	}
	if _, ok := s.ByDevice(""); ok {
		t.Error("ByDevice(\"\") matched an open invitation")
	}
}

func TestUpdateStatusConflict(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	optimisticLocking(c)
	s := startStore(t, c, &fakeClock{t: t0})
	stale := waitGet(t, s, "inv-1") // both writers read RV 10

	first := stale
	first.RedeemedAt, first.DeviceID, first.CertSHA256 = t0.Add(time.Minute), "dev-a", "aaaa"
	got, err := s.UpdateStatus(context.Background(), first)
	if err != nil {
		t.Fatalf("first writer: %v", err)
	}
	if got.ResourceVersion == "10" || got.DeviceID != "dev-a" {
		t.Errorf("first writer result not updated: %+v", got)
	}

	// Wait until the cache has seen the first write, so an implementation that
	// sent the cached resourceVersion instead of the caller's would not conflict.
	eventually(t, "cache to see first write", func() bool {
		cur, ok := s.Get("inv-1")
		return ok && cur.ResourceVersion == got.ResourceVersion
	})

	second := stale // old resourceVersion
	second.RedeemedAt, second.DeviceID, second.CertSHA256 = t0.Add(time.Minute), "dev-b", "bbbb"
	if _, err := s.UpdateStatus(context.Background(), second); !errors.Is(err, ErrConflict) {
		t.Fatalf("second writer err = %v, want ErrConflict", err)
	}

	obj, err := c.Resource(gvr).Namespace(ns).Get(context.Background(), "inv-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if dev, _, _ := unstructured.NestedString(obj.Object, "status", "deviceID"); dev != "dev-a" {
		t.Errorf("stored deviceID = %q, want dev-a (first writer's status must stay)", dev)
	}
}

func TestStoreUsesOnlyListWatchUpdateStatus(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	optimisticLocking(c)
	s := startStore(t, c, &fakeClock{t: t0})
	inv := waitGet(t, s, "inv-1")
	inv.RedeemedAt, inv.DeviceID = t0.Add(time.Minute), "dev-a"
	if _, err := s.UpdateStatus(context.Background(), inv); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	var lists, watches, statusUpdates int
	for _, a := range c.Actions() {
		switch {
		case a.Matches("list", "invitations"):
			lists++
		case a.Matches("watch", "invitations"):
			watches++
		case a.Matches("update", "invitations") && a.GetSubresource() == "status":
			statusUpdates++
		default:
			t.Errorf("forbidden action: verb=%s resource=%s sub=%q", a.GetVerb(), a.GetResource().Resource, a.GetSubresource())
		}
	}
	if lists == 0 || watches == 0 || statusUpdates != 1 {
		t.Errorf("lists=%d watches=%d statusUpdates=%d; want >0, >0, 1", lists, watches, statusUpdates)
	}
}

func TestReadyBeforeSync(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	release := make(chan struct{})
	c.PrependReactor("list", "invitations", func(clienttesting.Action) (bool, runtime.Object, error) {
		<-release // the initial list never completes
		return false, nil, nil
	})
	t.Cleanup(func() { close(release) })
	clk := &fakeClock{t: t0}
	s := startStore(t, c, clk)
	if err := s.Ready(clk.Now()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Ready before first full load = %v, want ErrUnavailable", err)
	}
}

func TestReadyAfterSync(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	clk := &fakeClock{t: t0}
	s := startStore(t, c, clk)
	eventually(t, "Ready", func() bool { return s.Ready(clk.Now()) == nil })
}

// link wires the fake so a test can cut and restore the connection while
// events still flow through the tracker. Cutting sets down (every list/watch
// then fails like an unreachable API server) and stops the open watch; the
// reflector then relists. hang() instead makes list/watch block until released.
type link struct {
	c          *fake.FakeDynamicClient
	down       atomic.Bool
	attempts   atomic.Int32
	mu         sync.Mutex
	cur        watch.Interface
	block      chan struct{}
	registered chan struct{}
	once       sync.Once
}

func newLink(c *fake.FakeDynamicClient) *link { return newLinkFor(c, "invitations", gvr) }

// newLinkFor is newLink for another resource of the fake.
func newLinkFor(c *fake.FakeDynamicClient, resource string, res schema.GroupVersionResource) *link {
	l := &link{c: c, registered: make(chan struct{})}
	gate := func() error {
		if l.down.Load() {
			l.attempts.Add(1)
			return errors.New("connection refused")
		}
		l.mu.Lock()
		b := l.block
		l.mu.Unlock()
		if b != nil {
			<-b
		}
		return nil
	}
	c.PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
		if err := gate(); err != nil {
			return true, nil, err
		}
		return false, nil, nil
	})
	c.PrependWatchReactor(resource, func(clienttesting.Action) (bool, watch.Interface, error) {
		if err := gate(); err != nil {
			return true, nil, err
		}
		w, err := c.Tracker().Watch(res, ns)
		if err != nil {
			return true, nil, err
		}
		l.mu.Lock()
		l.cur = w
		l.mu.Unlock()
		l.once.Do(func() { close(l.registered) })
		return true, w, nil
	})
	return l
}

// waitRegistered waits (bounded) until the store's watch is registered with the
// tracker; events written earlier would not be replayed.
func (l *link) waitRegistered(t *testing.T) {
	t.Helper()
	select {
	case <-l.registered:
	case <-time.After(2 * time.Second):
		t.Fatal("store never registered its watch")
	}
}

func (l *link) stopWatch() {
	l.mu.Lock()
	w := l.cur
	l.mu.Unlock()
	if w != nil {
		w.Stop()
	}
}

// cut drops the connection and waits until the store has hit a failing call.
func (l *link) cut(t *testing.T) {
	t.Helper()
	l.down.Store(true)
	l.stopWatch()
	eventually(t, "store to notice the disconnect", func() bool { return l.attempts.Load() > 0 })
}

func (l *link) restore() { l.down.Store(false) }

// hang ends the open watch and makes every further list/watch block until the
// test ends: a call that never returns, with no error to observe.
func (l *link) hang(t *testing.T) {
	t.Helper()
	ch := make(chan struct{})
	l.mu.Lock()
	l.block = ch
	l.mu.Unlock()
	t.Cleanup(func() { close(ch) })
	l.stopWatch()
}

func syncedStore(t *testing.T, c *fake.FakeDynamicClient) (Store, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: t0}
	s := startStore(t, c, clk)
	eventually(t, "Ready", func() bool { return s.Ready(clk.Now()) == nil })
	return s, clk
}

func TestReadyWithin5MinOfDisconnect(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	l := newLink(c)
	s, clk := syncedStore(t, c)

	l.cut(t)
	clk.Advance(4*time.Minute + 59*time.Second)
	if err := s.Ready(clk.Now()); err != nil {
		t.Errorf("Ready 4m59s after disconnect = %v, want nil", err)
	}
}

func TestReadyStaleAfter5Min(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	l := newLink(c)
	s, clk := syncedStore(t, c)

	l.cut(t)
	// Observable condition instead of a counter: the store has recorded the
	// disconnect once Ready at clock+6m fails.
	eventually(t, "disconnect to be recorded", func() bool {
		return s.Ready(clk.Now().Add(6*time.Minute)) != nil
	})
	clk.Advance(5*time.Minute + time.Second)
	if err := s.Ready(clk.Now()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Ready 5m01s after disconnect = %v, want ErrUnavailable", err)
	}
}

func TestReadyRecoversAfterReconnect(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	l := newLink(c)
	s, clk := syncedStore(t, c)

	l.cut(t)
	eventually(t, "disconnect to be recorded", func() bool {
		return s.Ready(clk.Now().Add(6*time.Minute)) != nil
	})
	clk.Advance(6 * time.Minute)
	if err := s.Ready(clk.Now()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ready 6m after disconnect = %v, want ErrUnavailable", err)
	}
	l.restore()
	eventuallyWithin(t, 15*time.Second, "Ready after reconnect", func() bool { return s.Ready(clk.Now()) == nil })
}

func TestReadyStaleWhenCallNeverReturns(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	l := newLink(c)
	s, clk := syncedStore(t, c)

	l.hang(t)
	// No call ever fails; the store must still notice from the call's start.
	eventually(t, "hung call to be recorded", func() bool {
		return s.Ready(clk.Now().Add(6*time.Minute)) != nil
	})
	if err := s.Ready(clk.Now()); err != nil {
		t.Errorf("Ready right after the call began = %v, want nil", err)
	}
}

func recvDevice(t *testing.T, ch <-chan string, what string) string {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(5 * time.Second):
		t.Fatalf("no OnDelete callback: %s", what)
		return ""
	}
}

func TestOnDeleteReportsDevice(t *testing.T) {
	c := newClient(newObj("open", "1"), newObj("done", "2", withStatus("dev-9")))
	l := newLink(c)
	s := startStore(t, c, &fakeClock{t: t0})
	got := make(chan string, 4)
	s.OnDelete(func(deviceID string) { got <- deviceID })
	waitGet(t, s, "open")
	waitGet(t, s, "done")
	l.waitRegistered(t)

	// Deleting an invitation that was never redeemed has no device to report.
	if err := c.Resource(gvr).Namespace(ns).Delete(context.Background(), "open", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Resource(gvr).Namespace(ns).Delete(context.Background(), "done", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if dev := recvDevice(t, got, "live delete"); dev != "dev-9" {
		t.Errorf("OnDelete reported %q, want dev-9 (first callback must be the redeemed one)", dev)
	}
	if _, ok := s.ByDevice("dev-9"); ok {
		t.Error("deleted device still found by ByDevice")
	}
}

// A delete that happens while the watch is cut only shows up after the relist,
// as a DeletedFinalStateUnknown tombstone.
func TestOnDeleteReportsDeviceAfterRelist(t *testing.T) {
	c := newClient(newObj("done", "2", withStatus("dev-9")))
	l := newLink(c)
	s := startStore(t, c, &fakeClock{t: t0})
	got := make(chan string, 4)
	s.OnDelete(func(deviceID string) { got <- deviceID })
	waitGet(t, s, "done")
	l.waitRegistered(t)

	l.cut(t)
	if err := c.Tracker().Delete(gvr, ns, "done"); err != nil {
		t.Fatal(err)
	}
	l.restore()
	if dev := recvDevice(t, got, "delete during watch gap"); dev != "dev-9" {
		t.Errorf("OnDelete reported %q, want dev-9", dev)
	}
}

// Redeem and delete both happen inside one watch gap: the cache never saw the
// device id, only the store's own UpdateStatus did.
func TestOnDeleteReportsDeviceRedeemedAndDeletedInGap(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	optimisticLocking(c)
	l := newLink(c)
	s := startStore(t, c, &fakeClock{t: t0})
	got := make(chan string, 4)
	s.OnDelete(func(deviceID string) { got <- deviceID })
	inv := waitGet(t, s, "inv-1")
	l.waitRegistered(t)

	l.cut(t) // the update event below is never delivered
	inv.RedeemedAt, inv.DeviceID = t0.Add(time.Minute), "dev-a"
	if _, err := s.UpdateStatus(context.Background(), inv); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	if err := c.Tracker().Delete(gvr, ns, "inv-1"); err != nil {
		t.Fatal(err)
	}
	l.restore()
	if dev := recvDevice(t, got, "redeem+delete in one gap"); dev != "dev-a" {
		t.Errorf("OnDelete reported %q, want dev-a", dev)
	}
	if n := s.(*store).pendingLen(); n != 0 {
		t.Errorf("remembered devices after delete = %d, want 0", n)
	}
}

func TestRememberedDeviceDroppedOnceWatchSeesIt(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	optimisticLocking(c)
	s := startStore(t, c, &fakeClock{t: t0})
	inv := waitGet(t, s, "inv-1")
	inv.RedeemedAt, inv.DeviceID = t0.Add(time.Minute), "dev-a"
	if _, err := s.UpdateStatus(context.Background(), inv); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	eventually(t, "update event to be processed", func() bool { _, ok := s.ByDevice("dev-a"); return ok })
	eventually(t, "remembered device to be dropped", func() bool { return s.(*store).pendingLen() == 0 })
}

func TestMalformedStatusIsNotReturned(t *testing.T) {
	odd := map[string]func(map[string]any){
		"redeemedAt-not-string":        func(st map[string]any) { st["redeemedAt"] = int64(5) },
		"redeemedAt-garbage":           func(st map[string]any) { st["redeemedAt"] = "garbage" },
		"redeemedAt-empty":             func(st map[string]any) { st["redeemedAt"] = "" },
		"deviceID-not-string":          func(st map[string]any) { st["deviceID"] = int64(5) },
		"certSHA256-not-string":        func(st map[string]any) { st["certSHA256"] = true },
		"pendingCertSHA256-not-string": func(st map[string]any) { st["pendingCertSHA256"] = []any{"x"} },
		"certNotAfter-not-string":      func(st map[string]any) { st["certNotAfter"] = 1.5 },
		"certNotAfter-garbage":         func(st map[string]any) { st["certNotAfter"] = "soon" },
	}
	objs := []runtime.Object{newObj("good", "1")}
	for name, f := range odd {
		f := f
		objs = append(objs, newObj(name, "2", func(o map[string]any) {
			st := map[string]any{}
			f(st)
			o["status"] = st
		}))
	}
	s := startStore(t, newClient(objs...), &fakeClock{t: t0})
	waitGet(t, s, "good")
	for name := range odd {
		if inv, ok := s.Get(name); ok {
			t.Errorf("%s returned as invitation (would read as open): %+v", name, inv)
		}
	}
}

func TestByDeviceDuplicateDeviceFailsClosed(t *testing.T) {
	c := newClient(newObj("a", "1", withStatus("dev-dup")), newObj("b", "2", withStatus("dev-dup")),
		newObj("c", "3", withStatus("dev-one")))
	s := startStore(t, c, &fakeClock{t: t0})
	waitGet(t, s, "a")
	waitGet(t, s, "b")
	waitGet(t, s, "c")
	if inv, ok := s.ByDevice("dev-dup"); ok {
		t.Errorf("ByDevice with two holders returned %+v", inv)
	}
	if inv, ok := s.ByDevice("dev-one"); !ok || inv.ID != "c" {
		t.Errorf("ByDevice(dev-one) = %+v, %v; want c", inv, ok)
	}
}

func TestByDeviceNeverMatchesUnredeemed(t *testing.T) {
	c := newClient(newObj("a", "1", func(o map[string]any) {
		o["status"] = map[string]any{"deviceID": "dev-x"} // device id but no redeemedAt
	}))
	s := startStore(t, c, &fakeClock{t: t0})
	waitGet(t, s, "a")
	if inv, ok := s.ByDevice("dev-x"); ok {
		t.Errorf("ByDevice matched an unredeemed invitation: %+v", inv)
	}
}

func TestUpdateStatusRejectsMissingIdentityWithoutAPICall(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	optimisticLocking(c)
	s := startStore(t, c, &fakeClock{t: t0})
	good := waitGet(t, s, "inv-1")
	noRV, noID := good, good
	noRV.ResourceVersion = ""
	noID.ID = ""
	for name, inv := range map[string]Invitation{"empty resourceVersion": noRV, "empty id": noID} {
		inv.RedeemedAt, inv.DeviceID = t0.Add(time.Minute), "dev-a"
		if _, err := s.UpdateStatus(context.Background(), inv); err == nil {
			t.Errorf("%s: UpdateStatus succeeded", name)
		}
	}
	for _, a := range c.Actions() {
		if a.GetVerb() == "update" {
			t.Errorf("API update call recorded: %s %q", a.GetVerb(), a.GetSubresource())
		}
	}
}

// --- certificate changes (Task 8: renewal) ---

type certChange struct{ device, current string }

func recvChange(t *testing.T, ch <-chan certChange, what string) certChange {
	t.Helper()
	select {
	case c := <-ch:
		return c
	case <-time.After(5 * time.Second):
		t.Fatalf("no OnCertChange callback: %s", what)
		return certChange{}
	}
}

// noChange asserts that no callback arrived for the earlier events: it
// creates and deletes a redeemed marker and waits for its OnDelete, which
// the store delivers after all earlier events (one handler, in order).
func noChange(t *testing.T, c *fake.FakeDynamicClient, s Store, ch <-chan certChange, what string) {
	t.Helper()
	deleted := make(chan string, 4)
	s.OnDelete(func(dev string) { deleted <- dev })
	marker := newObj("marker", "1", withStatus("dev-marker"))
	if _, err := c.Resource(gvr).Namespace(ns).Create(context.Background(), marker, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitGet(t, s, "marker")
	if err := c.Resource(gvr).Namespace(ns).Delete(context.Background(), "marker", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	for dev := recvDevice(t, deleted, "marker delete"); dev != "dev-marker"; dev = recvDevice(t, deleted, "marker delete") {
	}
	select {
	case got := <-ch:
		t.Fatalf("%s: unexpected OnCertChange %+v", what, got)
	default:
	}
}

func updateStatusField(t *testing.T, s Store, id string, change func(*Invitation)) {
	t.Helper()
	inv := waitGet(t, s, id)
	change(&inv)
	if _, err := s.UpdateStatus(context.Background(), inv); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
}

// Verhalten: Wird das gültige Zertifikat eines Geräts ausgetauscht (die
// Übernahme nach dem Verlängern), meldet der Store Geräte-Kennung und den
// neuen gültigen Fingerabdruck.
func TestOnCertChangeReportsNewCurrent(t *testing.T) {
	c := newClient(newObj("done", "2", withStatus("dev-9")))
	optimisticLocking(c)
	s := startStore(t, c, &fakeClock{t: t0})
	got := make(chan certChange, 4)
	s.OnCertChange(func(dev, cur string) { got <- certChange{dev, cur} })
	updateStatusField(t, s, "done", func(inv *Invitation) { inv.CertSHA256, inv.PendingCertSHA256 = "bb", "" })
	if ch := recvChange(t, got, "promotion"); ch != (certChange{"dev-9", "bb"}) {
		t.Errorf("OnCertChange = %+v, want dev-9/bb", ch)
	}
}

// Verhalten: Ändert sich nur das ausstehende Zertifikat (Verlängern), meldet
// der Store nichts: das gültige gilt weiter.
func TestOnCertChangeIgnoresPendingOnly(t *testing.T) {
	c := newClient(newObj("done", "2", withStatus("dev-9")))
	optimisticLocking(c)
	s := startStore(t, c, &fakeClock{t: t0})
	got := make(chan certChange, 4)
	s.OnCertChange(func(dev, cur string) { got <- certChange{dev, cur} })
	updateStatusField(t, s, "done", func(inv *Invitation) { inv.PendingCertSHA256 = "cc" })
	eventually(t, "pending to be visible", func() bool { inv, _ := s.Get("done"); return inv.PendingCertSHA256 == "cc" })
	noChange(t, c, s, got, "pending only")
}

// Verhalten: Wird der Eintrag unbrauchbar (fehlerhaft, nicht mehr eingelöst,
// andere Person, andere Geräte-Kennung), meldet der Store das alte Gerät ohne
// gültigen Fingerabdruck: alle seine Streams enden.
func TestOnCertChangeUnusableReportsNoCurrent(t *testing.T) {
	for name, mutate := range map[string]func(o *unstructured.Unstructured){
		"malformed": func(o *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(o.Object, int64(5), "status", "certSHA256")
		},
		"unredeemed": func(o *unstructured.Unstructured) { unstructured.RemoveNestedField(o.Object, "status", "redeemedAt") },
		"person":     func(o *unstructured.Unstructured) { _ = unstructured.SetNestedField(o.Object, "bob", "spec", "person") },
		"device id": func(o *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(o.Object, "dev-other", "status", "deviceID")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newClient(newObj("done", "2", withStatus("dev-9")))
			s := startStore(t, c, &fakeClock{t: t0})
			got := make(chan certChange, 4)
			s.OnCertChange(func(dev, cur string) { got <- certChange{dev, cur} })
			waitGet(t, s, "done")
			obj, err := c.Tracker().Get(gvr, ns, "done")
			if err != nil {
				t.Fatal(err)
			}
			u := obj.(*unstructured.Unstructured).DeepCopy()
			mutate(u)
			u.SetResourceVersion("3")
			if err := c.Tracker().Update(gvr, u, ns); err != nil {
				t.Fatal(err)
			}
			if ch := recvChange(t, got, name); ch != (certChange{"dev-9", ""}) {
				t.Errorf("OnCertChange = %+v, want dev-9 without current", ch)
			}
		})
	}
}
