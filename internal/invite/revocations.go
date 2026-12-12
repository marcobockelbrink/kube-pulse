package invite

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"
)

// RevocationsGVR is the Revocation resource: spec.serial (lowercase hex) and
// spec.expiresAt (RFC 3339); written by admins, only read by the agent.
var RevocationsGVR = schema.GroupVersionResource{Group: "kubepulse.io", Version: "v1alpha1", Resource: "revocations"}

const serialIndex = "serial"

// Revocations is the agent's view of revoked device certificates, keyed by
// the certificate serial. Serials are only unique per CA; the agent's
// device certificates all come from its enrollment CA.
type Revocations interface {
	// Revoked reports whether a Revocation for serial exists whose
	// expiresAt is still ahead (injected clock). serial is normalised (see
	// NormalizeSerial); a malformed serial is never revoked.
	Revoked(serial string) bool
	// Ready: ErrAbsent if never loaded because the Revocation CRD does not
	// exist (last list/watch answered NotFound), ErrNotLoaded (matches
	// ErrUnavailable) if never loaded for any other reason, ErrUnavailable
	// if loaded once and disconnected for more than 5 minutes, else nil.
	// See auth.Authenticator.UseRevocations for what each means.
	Ready(now time.Time) error
	// OnRevoke registers fn, called with the normalised serial of every
	// Revocation that is added or updated and not expired at that moment.
	// Asynchronous, on the store's goroutine (keep it fast, no panics), and
	// only a fast path: every call still checks Revoked.
	OnRevoke(fn func(serial string))
}

type revocations struct {
	*watched

	mu       sync.Mutex
	onRevoke []func(string)
}

// NewRevocations starts a watch over revocations in namespace. The informer
// stops when ctx is cancelled.
func NewRevocations(ctx context.Context, c dynamic.Interface, namespace string, now func() time.Time) Revocations {
	r := &revocations{watched: newWatched(c, RevocationsGVR, namespace, now, cache.Indexers{serialIndex: serialKeys})}
	_, _ = r.inf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    r.seen,
		UpdateFunc: func(_, n any) { r.seen(n) },
	})
	go r.inf.Run(ctx.Done())
	return r
}

// revocation is one parsed Revocation.
type revocation struct {
	serial    string // normalised
	expiresAt time.Time
}

// parseRevocation reads spec.serial and spec.expiresAt; on error it names
// the field, never its value.
func parseRevocation(u *unstructured.Unstructured) (revocation, error) {
	var r revocation
	raw, err := reqString(u, "spec", "serial")
	if err != nil {
		return r, err
	}
	var ok bool
	if r.serial, ok = NormalizeSerial(raw); !ok {
		return r, &fieldError{"spec.serial"}
	}
	if r.expiresAt, err = reqTime(u, "spec", "expiresAt"); err != nil {
		return r, err
	}
	return r, nil
}

// reqString reads a required string field.
func reqString(u *unstructured.Unstructured, path ...string) (string, error) {
	v, found, err := optString(u, path...)
	if err != nil || !found {
		return "", &fieldError{strings.Join(path, ".")}
	}
	return v, nil
}

// serialKeys indexes only well-formed revocations, by normalised serial.
func serialKeys(obj any) ([]string, error) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, nil
	}
	r, err := parseRevocation(u)
	if err != nil {
		return nil, nil
	}
	return []string{r.serial}, nil
}

// seen logs malformed objects (name and field only) and reports new,
// unexpired revocations to the OnRevoke callbacks.
func (r *revocations) seen(obj any) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return
	}
	rev, err := parseRevocation(u)
	if err != nil {
		slog.Warn("skipping malformed revocation", "name", u.GetName(), "field", MalformedField(err))
		return
	}
	if !r.now().Before(rev.expiresAt) {
		return
	}
	r.mu.Lock()
	fns := append([]func(string){}, r.onRevoke...)
	r.mu.Unlock()
	for _, fn := range fns {
		fn(rev.serial)
	}
}

func (r *revocations) OnRevoke(fn func(serial string)) {
	r.mu.Lock()
	r.onRevoke = append(r.onRevoke, fn)
	r.mu.Unlock()
}

func (r *revocations) Ready(now time.Time) error { return r.ready(now) }

func (r *revocations) Revoked(serial string) bool {
	s, ok := NormalizeSerial(serial)
	if !ok {
		return false
	}
	objs, err := r.inf.GetIndexer().ByIndex(serialIndex, s)
	if err != nil {
		return false
	}
	now := r.now()
	for _, o := range objs {
		u, isU := o.(*unstructured.Unstructured)
		if !isU {
			continue
		}
		if rev, err := parseRevocation(u); err == nil && rev.serial == s && now.Before(rev.expiresAt) {
			return true
		}
	}
	return false
}

// NormalizeSerial returns a certificate serial as lowercase hex without
// leading zeros ("0" for zero), the form of big.Int.Text(16) and of the
// Revocation CRD. It accepts upper case, an optional "0x" prefix and
// colon-separated byte groups ("0A:1B"); false if s is anything else
// (empty, sign, spaces, empty groups, non-hex).
func NormalizeSerial(s string) (string, bool) {
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		s = s[2:]
	}
	if strings.Contains(s, ":") {
		for _, g := range strings.Split(s, ":") {
			if g == "" {
				return "", false
			}
		}
		s = strings.ReplaceAll(s, ":", "")
	}
	if s == "" {
		return "", false
	}
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
			b[i] = c + 32
		default:
			return "", false
		}
	}
	out := strings.TrimLeft(string(b), "0")
	if out == "" {
		out = "0"
	}
	return out, true
}
