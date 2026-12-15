// Command relay ist der Relay-Server von Kube Pulse (Feedback, später Push).
// Siehe docs/relay.md.
package main

import (
	"os"
	// Zeitzonen-Daten fest eingebaut: Die Schlafzeiten der Cluster rechnen
	// mit IANA-Zeitzonen, unabhängig davon, was das Abbild mitbringt.
	_ "time/tzdata"

	"github.com/kubemobadmin/kube-pulse/internal/relay/cli"
)

func main() { os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr)) }
