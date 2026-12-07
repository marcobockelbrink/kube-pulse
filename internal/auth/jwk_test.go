package auth

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"testing"
)

// dpopVector is testdata/dpop/thumbprint.json, shared with the iOS app.
//
// Derivation (independent of go-jose and of ThumbprintP256):
//   - private scalar 0x017b (379), chosen so that X has a leading zero byte
//     (checks fixed-width 32-byte coordinates); X/Y = scalar * G on P-256,
//     computed with crypto/ecdh and base64url-encoded without padding.
//   - thumbprint computed with Python on the hand-built canonical JSON:
//     python3 -c 'import hashlib,base64; j=b"{\"crv\":\"P-256\",\"kty\":\"EC\",\"x\":\"AFVDiUrz0A7X10Cr29dclrBod7eH219w7qeLkKjXwAo\",\"y\":\"u0yFo9jqKe-q-iRAaRLdhNWxTcMr9lbvbGvVil2UP5I\"}"; print(base64.urlsafe_b64encode(hashlib.sha256(j).digest()).rstrip(b"=").decode())'
//     -> 7Yxe6c_3bAa6kiaK1G-BZmi9EeNsUmlcbdnrtLeuK4E
type dpopVector struct {
	PrivateScalarHex string `json:"privateScalarHex"`
	JWK              struct {
		X string `json:"x"`
		Y string `json:"y"`
	} `json:"jwk"`
	Thumbprint string `json:"thumbprint"`
}

const vectorThumbprint = "7Yxe6c_3bAa6kiaK1G-BZmi9EeNsUmlcbdnrtLeuK4E"

func loadDPoPVector(t *testing.T) dpopVector {
	t.Helper()
	data, err := os.ReadFile("../../testdata/dpop/thumbprint.json")
	if err != nil {
		t.Fatal(err)
	}
	var v dpopVector
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// vectorKey derives the public key from the fixed private scalar.
func vectorKey(t *testing.T, scalarHex string) *ecdsa.PublicKey {
	t.Helper()
	d, err := hex.DecodeString(scalarHex)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ecdh.P256().NewPrivateKey(d)
	if err != nil {
		t.Fatal(err)
	}
	b := k.PublicKey().Bytes() // 0x04 || X || Y
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(b[1:33]), Y: new(big.Int).SetBytes(b[33:65])}
}

// Verhalten: Der Fingerabdruck eines P-256-Schlüssels entspricht RFC 7638
// (feste Breite der Koordinaten, base64url ohne Padding) – derselbe Vektor
// gilt für die App.
func TestThumbprintP256Vector(t *testing.T) {
	v := loadDPoPVector(t)
	if v.Thumbprint != vectorThumbprint {
		t.Fatalf("testdata thumbprint %q differs from the independently computed %q", v.Thumbprint, vectorThumbprint)
	}
	pub := vectorKey(t, v.PrivateScalarHex)
	if got := base64.RawURLEncoding.EncodeToString(pub.X.FillBytes(make([]byte, 32))); got != v.JWK.X {
		t.Fatalf("vector x mismatch: %s", got)
	}
	if got := base64.RawURLEncoding.EncodeToString(pub.Y.FillBytes(make([]byte, 32))); got != v.JWK.Y {
		t.Fatalf("vector y mismatch: %s", got)
	}
	if got := ThumbprintP256(pub); got != vectorThumbprint {
		t.Errorf("ThumbprintP256 = %q, want %q", got, vectorThumbprint)
	}
}

func TestThumbprintP256Shape(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if tp := ThumbprintP256(&k.PublicKey); !validJKT(tp) {
		t.Errorf("thumbprint %q is not 43 base64url chars", tp)
	}
}

// Verhalten: Die Bindung wird je Issuer-Regel geprüft – required verlangt
// cnf.jkt == Fingerabdruck des Geräteschlüssels, optional lässt Tokens ohne
// cnf durch, prüft aber ein vorhandenes cnf.jkt trotzdem.
func TestCheckDPoP(t *testing.T) {
	dev, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	match, wrong := ThumbprintP256(&dev.PublicKey), ThumbprintP256(&other.PublicKey)
	cases := []struct {
		name      string
		optional  bool
		jkt       string
		key       any
		wantBound bool
		wantErr   bool
	}{
		{"required bound", false, match, &dev.PublicKey, true, false},
		{"required no cnf", false, "", &dev.PublicKey, false, true},
		{"required other key", false, wrong, &dev.PublicKey, false, true},
		{"required padded jkt", false, match + "=", &dev.PublicKey, false, true},
		{"required non-P-256 key", false, match, &p384.PublicKey, false, true},
		{"required no key", false, match, nil, false, true},
		{"optional no cnf", true, "", &dev.PublicKey, false, false},
		{"optional bound", true, match, &dev.PublicKey, true, false},
		{"optional other key", true, wrong, &dev.PublicKey, false, true},
		{"optional malformed jkt", true, "abc", &dev.PublicKey, false, true},
		{"optional non-string jkt", true, "123", &dev.PublicKey, false, true},
		{"optional bad base64url chars", true, match[:42] + "+", &dev.PublicKey, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bound, err := CheckDPoP(TokenIdentity{JKT: c.jkt, DPoPOptional: c.optional}, c.key)
			if bound != c.wantBound || (err != nil) != c.wantErr {
				t.Fatalf("bound=%v err=%v, want bound=%v err=%v", bound, err, c.wantBound, c.wantErr)
			}
			if err != nil && !errors.Is(err, ErrNotBound) {
				t.Fatalf("expected ErrNotBound, got %v", err)
			}
		})
	}
	if ErrNotBound.Error() != "token not bound to device key" {
		t.Errorf("ErrNotBound text = %q", ErrNotBound.Error())
	}
}
