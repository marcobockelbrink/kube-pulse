// Command relay ist der Relay-Server von Kube Puls (Feedback, später Push).
// Siehe docs/relay.md.
package main

import (
	"os"

	"github.com/kubemobadmin/kube-pulse/internal/relay/cli"
)

func main() { os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr)) }
