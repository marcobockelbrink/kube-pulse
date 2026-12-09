// Package version holds the agent's build version, set at build time via
// -ldflags "-X github.com/kubemobadmin/kube-pulse/internal/version.Version=…".
package version

// Version is the agent's build version, "dev" for local builds.
var Version = "dev"
