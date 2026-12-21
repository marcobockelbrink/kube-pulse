//go:build e2e

package agent

// Hooks for the end-to-end tests in test/e2e. They are only built with
// -tags e2e, so the agent binary never contains them. Call the setters
// before Run.

import (
	"net/http"
	"time"

	"github.com/kubemobadmin/kube-pulse/internal/pulse"
)

// SetRelayClientForE2E sets the HTTP client for the relay (e.g. one that
// trusts the test relay's certificate).
func (a *Agent) SetRelayClientForE2E(c *http.Client) { a.relayClient = c }

// SetCVEEveryForE2E shortens the interval between two CVE list fetches.
func (a *Agent) SetCVEEveryForE2E(d time.Duration) { a.cveEvery = d }

// PulseForE2E returns the latest pulse the agent collected.
func (a *Agent) PulseForE2E() (pulse.Pulse, bool) { return a.store.Get() }

// HistoryForE2E returns the event log of this replica, newest first.
func (a *Agent) HistoryForE2E() pulse.History { return a.store.History(time.Time{}) }
