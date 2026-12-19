// Package deliver is the platform-neutral push delivery layer: the
// notifier hands over a Message, and each platform (APNs, FCM) builds its
// own payload from it.
package deliver

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrBadToken: the device token is invalid or no longer registered;
	// the subscription is deleted.
	ErrBadToken = errors.New("push: bad device token")
	// ErrRejected: the provider or this relay refused the request
	// permanently (other 4xx, unsupported platform).
	ErrRejected = errors.New("push: rejected")
	// ErrUnavailable: transient failure (5xx, 429, network, credentials
	// that a fresh token fixes); the alert is retried.
	ErrUnavailable = errors.New("push: unavailable")
	// ErrConfig: the relay's setup for a provider is wrong. It wraps
	// ErrUnavailable, so the alert is retried instead of being consumed;
	// the operator has to fix the configuration.
	ErrConfig = fmt.Errorf("%w: configuration", ErrUnavailable)
)

// Message is what a device learns from a push: which cluster, its
// effective status and, if the device asked for them, the encrypted
// details. The cluster name never leaves the phone.
type Message struct {
	ClusterID string
	Status    string // green, yellow, red; unreachable, not_awake, reachable (never with details); notice_new, notice_resolved
	Details   string // Base64 AES-GCM blob, empty if not requested
	// Notices (Status notice_new / notice_resolved): Kind is the notice
	// kind (e.g. "cve"), Count the number of notices the message stands
	// for and Level the highest of their levels. A single notice carries
	// its encrypted short text in Details; a summary never does.
	Kind  string
	Count int
	Level string
}

// CollapseID is the key under which a device replaces an older message:
// the cluster ID for status messages, "<cluster>-<kind>" for notices, so
// a notice never replaces a status message and vice versa.
func CollapseID(m Message) string {
	if m.Kind == "" {
		return m.ClusterID
	}
	return m.ClusterID + "-" + m.Kind
}

// Sender sends one message to one device of one platform.
type Sender interface {
	Send(ctx context.Context, platform, token string, m Message) error
}

// Router picks the Sender by platform ("ios", "android").
type Router map[string]Sender

// Send forwards to the platform's Sender; unknown platforms are rejected.
func (r Router) Send(ctx context.Context, platform, token string, m Message) error {
	s, ok := r[platform]
	if !ok || s == nil {
		return fmt.Errorf("%w: unsupported platform", ErrRejected)
	}
	return s.Send(ctx, platform, token, m)
}

// Has reports whether a Sender for platform is configured.
func (r Router) Has(platform string) bool {
	s, ok := r[platform]
	return ok && s != nil
}

var _ Sender = Router(nil)
