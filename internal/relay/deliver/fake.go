package deliver

import (
	"context"
	"sync"
)

// Call is one recorded Fake.Send invocation.
type Call struct {
	Platform, Token string
	Message         Message
}

// Fake is a Sender for tests: it records calls and can fail per token.
type Fake struct {
	mu    sync.Mutex
	calls []Call
	errs  map[string]error
}

// FailToken makes Send return err for token.
func (f *Fake) FailToken(token string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errs == nil {
		f.errs = map[string]error{}
	}
	f.errs[token] = err
}

// Send records the call and returns the configured error, if any.
func (f *Fake) Send(_ context.Context, platform, token string, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{platform, token, m})
	return f.errs[token]
}

// Calls returns a copy of the recorded calls.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

var _ Sender = (*Fake)(nil)
