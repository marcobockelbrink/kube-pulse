package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func deviceRevoke(f *fakeCluster, extra ...string) (string, error) {
	var out bytes.Buffer
	args := append([]string{"revoke"}, extra...)
	err := runDevice(context.Background(), args, &out, new(bytes.Buffer), f.connect, cmdNow)
	return out.String(), err
}

func revocations(t *testing.T, f *fakeCluster) []unstructured.Unstructured {
	t.Helper()
	l, err := f.dyn.Resource(revGVR).Namespace("kube-pulse").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return l.Items
}

// Verhalten: device revoke legt eine Revocation im Namespace kube-pulse an:
// Name aus der Seriennummer, spec.serial normalisiert (Kleinbuchstaben-Hex),
// expiresAt = jetzt + 30 Tage (Standard) in UTC.
func TestDeviceRevokeCreatesObject(t *testing.T) {
	f := newFakeCluster()
	out, err := deviceRevoke(f, "0x00:AB:CD", "--context", "admin@prod")
	if err != nil {
		t.Fatal(err)
	}
	items := revocations(t, f)
	if len(items) != 1 {
		t.Fatalf("want one revocation, got %d", len(items))
	}
	spec, _, _ := unstructured.NestedStringMap(items[0].Object, "spec")
	if items[0].GetName() != "rev-abcd" || spec["serial"] != "abcd" || spec["expiresAt"] != "2027-01-11T10:00:00Z" {
		t.Fatalf("got %s %v", items[0].GetName(), spec)
	}
	if f.context != "admin@prod" || !strings.Contains(out, "abcd") {
		t.Fatalf("context %q, output:\n%s", f.context, out)
	}

	f = newFakeCluster()
	if _, err := deviceRevoke(f, "abcd", "--valid", "90d"); err != nil {
		t.Fatal(err)
	}
	if spec, _, _ := unstructured.NestedStringMap(revocations(t, f)[0].Object, "spec"); spec["expiresAt"] != "2027-03-12T10:00:00Z" {
		t.Fatalf("--valid 90d: expiresAt %v", spec["expiresAt"])
	}
}

// Verhalten: Ist die Seriennummer schon gesperrt, sagt der Befehl das und
// endet ohne Fehler; die bestehende Sperre bleibt unverändert.
func TestDeviceRevokeAlreadyExists(t *testing.T) {
	f := newFakeCluster()
	if _, err := deviceRevoke(f, "abcd", "--valid", "1d"); err != nil {
		t.Fatal(err)
	}
	out, err := deviceRevoke(f, "ABCD")
	if err != nil {
		t.Fatalf("already revoked must not be an error: %v", err)
	}
	if !strings.Contains(out, "bereits gesperrt") {
		t.Fatalf("output must say it is already revoked:\n%s", out)
	}
	if spec, _, _ := unstructured.NestedStringMap(revocations(t, f)[0].Object, "spec"); spec["expiresAt"] != "2026-12-13T10:00:00Z" {
		t.Fatalf("existing revocation changed: %v", spec)
	}
}

// Verhalten: Keine gültige Hex-Seriennummer wird abgelehnt, bevor etwas
// angelegt wird.
func TestDeviceRevokeRejectsBadSerial(t *testing.T) {
	for _, bad := range []string{"xyz", "", "-1", "0x", "ab cd", "ab::cd"} {
		f := newFakeCluster()
		if _, err := deviceRevoke(f, bad); err == nil {
			t.Errorf("serial %q: expected an error", bad)
		}
		if n := len(f.dyn.Actions()); n != 0 {
			t.Errorf("serial %q: %d cluster actions, want none", bad, n)
		}
	}
}

// Verhalten: Eine Sperrdauer über 90 Tage oder ≤ 0 wird abgelehnt, bevor
// etwas angelegt wird.
func TestDeviceRevokeRejectsTooLongValidity(t *testing.T) {
	for _, v := range []string{"91d", "2200h", "0d", "-1h", "soon"} {
		f := newFakeCluster()
		if _, err := deviceRevoke(f, "abcd", "--valid", v); err == nil {
			t.Errorf("--valid %s: expected an error", v)
		}
		if n := len(f.dyn.Actions()); n != 0 {
			t.Errorf("--valid %s: %d cluster actions, want none", v, n)
		}
	}
}

// Verhalten: Die Ausgabe sagt, dass nur dieses Zertifikat gesperrt ist: ein
// OIDC-Nutzer kann sich mit gültiger Anmeldung neu anmelden.
func TestDeviceRevokeOutputSaysCertificateOnly(t *testing.T) {
	out, err := deviceRevoke(newFakeCluster(), "abcd")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nur dieses Zertifikat", "Identity Provider", "invite revoke"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
}
