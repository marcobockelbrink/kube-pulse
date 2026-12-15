package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Der Relay darf sich nicht auf Zeitzonen-Daten im Abbild verlassen: Ohne sie
// würde jede Schlafzeit als „unbekannte Zeitzone“ abgelehnt.
func TestRelayEmbedsTimeZoneData(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not available")
	}
	out, err := exec.Command(goBin, "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if dep == "time/tzdata" {
			return
		}
	}
	t.Fatal("cmd/relay does not import time/tzdata")
}
