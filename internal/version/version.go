// Package version holds the build version of the agent, relay and CLI, set at build time via
// -ldflags "-X github.com/kubemobadmin/kube-pulse/internal/version.Version=…".
package version

// Version is the build version (agent, relay, CLI), "dev" for local builds.
var Version = "dev"

// ProtocolLevel is the protocol level this agent speaks. Raise it by one
// whenever the wire contract gains behavior an app must know about.
// CI reads this line, keep it as a plain `const ProtocolLevel = N`.
const ProtocolLevel = 1

// MinAppLevel is the lowest app protocol level this agent still supports.
// Raise it only when the agent drops behavior old apps rely on; apps below
// it are told to update. CI reads this line, keep it as a plain const.
const MinAppLevel = 1
