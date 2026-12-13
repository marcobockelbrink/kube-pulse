package agent

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/kubemobadmin/kube-pulse/internal/i18n"
)

// Verhalten: Fehlende Messwerte meldet der Agent einmal, nicht bei jedem Puls,
// und einmal, wenn sie wieder da sind.
func TestLogUsageOncePerChange(t *testing.T) {
	var buf bytes.Buffer
	tr, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{logger: slog.New(slog.NewTextHandler(&buf, nil)), tr: tr}
	a.logUsage(nil)
	if buf.Len() != 0 {
		t.Errorf("no log expected while metrics work: %s", buf.String())
	}
	for i := 0; i < 3; i++ {
		a.logUsage(errors.New("the server could not find the requested resource"))
	}
	if n := strings.Count(buf.String(), "node metrics not readable"); n != 1 {
		t.Errorf("want one warning, got %d:\n%s", n, buf.String())
	}
	a.logUsage(nil)
	a.logUsage(nil)
	if n := strings.Count(buf.String(), "readable again"); n != 1 {
		t.Errorf("want one recovery line, got %d:\n%s", n, buf.String())
	}
}
