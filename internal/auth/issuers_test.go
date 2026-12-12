package auth

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "issuers.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadIssuersValid(t *testing.T) {
	p := writeFile(t, `issuers:
  - name: keycloak
    url: https://sso.example.org/realms/ops
    audience: kube-pulse
  - name: zitadel
    url: https://zitadel.example.org
    audience: "123@kube-pulse"
    groupsClaim: "urn:zitadel:iam:org:project:roles"
`)
	got, err := LoadIssuers(p, false)
	if err != nil {
		t.Fatalf("LoadIssuers: %v", err)
	}
	if len(got) != 2 || got[0].Name != "keycloak" || got[0].GroupsClaim != "groups" ||
		got[1].GroupsClaim != "urn:zitadel:iam:org:project:roles" || got[1].Audience != "123@kube-pulse" {
		t.Errorf("unexpected issuers: %+v", got)
	}
}

func TestLoadIssuersRejects(t *testing.T) {
	cases := map[string]string{
		"empty":         "issuers: []\n",
		"duplicate":     "issuers:\n  - {name: a, url: https://a, audience: x}\n  - {name: a, url: https://b, audience: x}\n",
		"plain http":    "issuers:\n  - {name: a, url: http://a, audience: x}\n",
		"no audience":   "issuers:\n  - {name: a, url: https://a}\n",
		"no name":       "issuers:\n  - {url: https://a, audience: x}\n",
		"name with sep": "issuers:\n  - {name: \"a:b\", url: https://a, audience: x}\n",
		"name newline":  "issuers:\n  - {name: \"kc\\nx\", url: https://a, audience: x}\n",
		"name comma":    "issuers:\n  - {name: \"kc,DNS:x\", url: https://a, audience: x}\n",
		"name upper":    "issuers:\n  - {name: KC, url: https://a, audience: x}\n",
		"duplicate url": "issuers:\n  - {name: a, url: https://a, audience: x}\n  - {name: b, url: https://a, audience: y}\n",
		"not yaml":      "{{{",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadIssuers(writeFile(t, content), false); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	if _, err := LoadIssuers(filepath.Join(t.TempDir(), "missing.yaml"), false); err == nil {
		t.Fatal("expected error for missing file")
	}
}

// The example shipped for operators must stay loadable.
func TestExampleIssuersFileIsValid(t *testing.T) {
	got, err := LoadIssuers("../../deploy/examples/issuers.yaml", false)
	if err != nil || len(got) != 2 {
		t.Fatalf("deploy/examples/issuers.yaml: %v (%d issuers)", err, len(got))
	}
}

// Verhalten: Ohne Angabe verlangt ein Issuer DPoP-gebundene Tokens;
// "optional" ist ausdrücklich zu setzen, alles andere ist ein Fehler.
func TestLoadIssuersDPoP(t *testing.T) {
	got, err := LoadIssuers(writeFile(t, `issuers:
  - {name: a, url: https://a, audience: x}
  - {name: b, url: https://b, audience: x, dpop: optional}
  - {name: c, url: https://c, audience: x, dpop: required}
`), false)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].DPoP != "required" || got[1].DPoP != "optional" || got[2].DPoP != "required" {
		t.Errorf("dpop = %q %q %q", got[0].DPoP, got[1].DPoP, got[2].DPoP)
	}
	for _, bad := range []string{"maybe", "Required", "true"} {
		t.Run(bad, func(t *testing.T) {
			if _, err := LoadIssuers(writeFile(t, "issuers:\n  - {name: a, url: https://a, audience: x, dpop: "+bad+"}\n"), false); err == nil {
				t.Fatalf("dpop: %s must be rejected", bad)
			}
		})
	}
}

// Verhalten: "invite" ist als Issuer-Name gesperrt, denn RBAC-Nutzer der
// Einladungen heißen "invite:<person>"; ein gleichnamiger Issuer könnte sie
// fälschen. Die Sperre gilt mit und ohne Einladungen.
func TestIssuerNameInviteReserved(t *testing.T) {
	for _, allowEmpty := range []bool{false, true} {
		got, err := LoadIssuers(writeFile(t, "issuers:\n  - {name: invite, url: https://a, audience: x}\n"), allowEmpty)
		if err == nil {
			t.Fatalf("allowEmpty=%v: issuer name %q must be rejected, got %+v", allowEmpty, "invite", got)
		}
	}
}

// Verhalten: Mit Einladungen darf die Issuer-Liste leer sein; das Chart
// schreibt dann "issuers: null" oder "issuers: []".
func TestLoadIssuersEmptyAllowedWithInvites(t *testing.T) {
	for name, content := range map[string]string{"null": "issuers: null\n", "empty list": "issuers: []\n"} {
		t.Run(name, func(t *testing.T) {
			got, err := LoadIssuers(writeFile(t, content), true)
			if err != nil || len(got) != 0 {
				t.Fatalf("want no issuers and no error, got %+v err=%v", got, err)
			}
		})
	}
}

// Verhalten: Ohne Einladungen bleibt eine leere Issuer-Liste ein Fehler
// (fail-closed).
func TestLoadIssuersEmptyRejectedWithoutInvites(t *testing.T) {
	for name, content := range map[string]string{"null": "issuers: null\n", "empty list": "issuers: []\n"} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadIssuers(writeFile(t, content), false); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

// Verhalten: Auch mit Einladungen ist eine fehlende oder unlesbare
// Issuer-Datei ein Fehler; nur eine leere Liste ist erlaubt.
func TestLoadIssuersBrokenFileRejectedWithInvites(t *testing.T) {
	if _, err := LoadIssuers(filepath.Join(t.TempDir(), "missing.yaml"), true); err == nil {
		t.Error("missing file must be an error with allowEmpty")
	}
	if _, err := LoadIssuers(writeFile(t, "{{{"), true); err == nil {
		t.Error("unparsable file must be an error with allowEmpty")
	}
}
