package i18n

import "testing"

func TestEnglish(t *testing.T) {
	tr, err := New("en")
	if err != nil {
		t.Fatalf("New(en): %v", err)
	}
	if got := tr.T("agent.starting"); got != "kube-pulse agent starting" {
		t.Errorf("unexpected message: %q", got)
	}
}

func TestGerman(t *testing.T) {
	tr, err := New("de")
	if err != nil {
		t.Fatalf("New(de): %v", err)
	}
	if got := tr.T("agent.shutdown"); got != "Shutdown-Signal empfangen, Agent wird gestoppt" {
		t.Errorf("unexpected message: %q", got)
	}
}

func TestFallbackToEnglish(t *testing.T) {
	tr, err := New("fr") // nicht unterstuetzt -> en
	if err != nil {
		t.Fatalf("New(fr): %v", err)
	}
	if tr.Lang() != "fr" {
		// Sprache bleibt fr, Katalog faellt auf en zurueck
	}
	if got := tr.T("agent.starting"); got != "kube-pulse agent starting" {
		t.Errorf("expected english fallback, got %q", got)
	}
}

func TestUnknownKeyReturnsKey(t *testing.T) {
	tr, _ := New("en")
	if got := tr.T("does.not.exist"); got != "does.not.exist" {
		t.Errorf("expected key as fallback, got %q", got)
	}
}

func TestDefaultLang(t *testing.T) {
	tr, err := New("")
	if err != nil {
		t.Fatalf("New(\"\"): %v", err)
	}
	if tr.Lang() != DefaultLang {
		t.Errorf("expected default lang %q, got %q", DefaultLang, tr.Lang())
	}
}
