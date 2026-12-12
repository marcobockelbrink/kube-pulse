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
	deadline := time.Now().Add(2 * time.Second)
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

// disconnectable wires the fake so a test can cut the watch: the first watch is
// a controllable watcher, and once down is set every further list/watch fails
// like an unreachable API server. attempts counts those failed calls so the
// test knows the store has noticed before it advances the clock.
type disconnectable struct {
	fw       *watch.FakeWatcher
	down     atomic.Bool
	attempts atomic.Int32
}

func newDisconnectable(c *fake.FakeDynamicClient) *disconnectable {
	d := &disconnectable{fw: watch.NewFake()}
	var first atomic.Bool
	c.PrependReactor("list", "invitations", func(clienttesting.Action) (bool, runtime.Object, error) {
		if d.down.Load() {
			d.attempts.Add(1)
			return true, nil, errors.New("connection refused")
		}
		return false, nil, nil
	})
	c.PrependWatchReactor("invitations", func(clienttesting.Action) (bool, watch.Interface, error) {
		if d.down.Load() {
			d.attempts.Add(1)
			return true, nil, errors.New("connection refused")
		}
		if first.CompareAndSwap(false, true) {
			return true, d.fw, nil
		}
		return false, nil, nil
	})
	return d
}

func (d *disconnectable) cut(t *testing.T) {
	t.Helper()
	d.down.Store(true)
	d.fw.Stop() // ends the open watch; reflector then retries and fails
	eventually(t, "store to notice the disconnect", func() bool { return d.attempts.Load() > 0 })
}

func TestReadyWithin5MinOfDisconnect(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	d := newDisconnectable(c)
	clk := &fakeClock{t: t0}
	s := startStore(t, c, clk)
	eventually(t, "Ready", func() bool { return s.Ready(clk.Now()) == nil })

	d.cut(t)
	clk.Advance(4*time.Minute + 59*time.Second)
	if err := s.Ready(clk.Now()); err != nil {
		t.Errorf("Ready 4m59s after disconnect = %v, want nil", err)
	}
}

func TestReadyStaleAfter5Min(t *testing.T) {
	c := newClient(newObj("inv-1", "10"))
	d := newDisconnectable(c)
	clk := &fakeClock{t: t0}
	s := startStore(t, c, clk)
	eventually(t, "Ready", func() bool { return s.Ready(clk.Now()) == nil })

	d.cut(t)
	clk.Advance(5*time.Minute + time.Second)
	if err := s.Ready(clk.Now()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Ready 5m01s after disconnect = %v, want ErrUnavailable", err)
	}
}

// watchRegistered returns a channel closed once the store's watch is registered
// with the fake tracker. Events written before that are not replayed, so a test
// that deletes objects must wait for it.
func watchRegistered(c *fake.FakeDynamicClient) <-chan struct{} {
	ch := make(chan struct{})
	var once sync.Once
	c.PrependWatchReactor("invitations", func(a clienttesting.Action) (bool, watch.Interface, error) {
		w, err := c.Tracker().Watch(gvr, ns)
		if err != nil {
			return true, nil, err
		}
		once.Do(func() { close(ch) })
		return true, w, nil
	})
	return ch
}

func TestOnDeleteReportsDevice(t *testing.T) {
	c := newClient(newObj("open", "1"), newObj("done", "2", withStatus("dev-9")))
	registered := watchRegistered(c)
	s := startStore(t, c, &fakeClock{t: t0})
	got := make(chan string, 4)
	s.OnDelete(func(deviceID string) { got <- deviceID })
	waitGet(t, s, "open")
	waitGet(t, s, "done")
	<-registered

	// Deleting an invitation that was never redeemed has no device to report.
	if err := c.Resource(gvr).Namespace(ns).Delete(context.Background(), "open", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Resource(gvr).Namespace(ns).Delete(context.Background(), "done", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case dev := <-got:
		if dev != "dev-9" {
			t.Errorf("OnDelete reported %q, want dev-9 (first callback must be the redeemed one)", dev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnDelete callback never ran")
	}
	if _, ok := s.ByDevice("dev-9"); ok {
		t.Error("deleted device still found by ByDevice")
	}
}
