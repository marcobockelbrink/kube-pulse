package i18n

import "testing"

// Charakterisierung: unbekannte Sprache fällt auf Englisch zurück, fehlende
// Schlüssel liefern den Schlüssel selbst.
func TestUnknownLanguageFallsBackToEnglish(t *testing.T) {
	tr, err := New("xx")
	if err != nil {
		t.Fatal(err)
	}
	if got := tr.T("agent.starting"); got != "kube-pulse agent starting" {
		t.Errorf("got %q", got)
	}
	if got := tr.T("no.such.key"); got != "no.such.key" {
		t.Errorf("missing key: got %q", got)
	}
}
