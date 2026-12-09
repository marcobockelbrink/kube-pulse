// Package imaging prüft hochgeladene Bilder am Inhalt und speichert sie neu
// als JPEG. Dabei fallen alle Metadaten (Ort, Gerät, Zeit) weg.
package imaging

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
)

const (
	// MaxBytes ist die Obergrenze je hochgeladenem Bild.
	MaxBytes = 2 << 20
	// MaxSide begrenzt Breite und Höhe vor dem Dekodieren (Schutz vor
	// Dekompressionsbomben: kleine Datei, riesige Pixelzahl).
	MaxSide = 4096
)

// ErrInvalid: kein (zulässiges) Bild.
var ErrInvalid = errors.New("invalid image")

// Reencode prüft data (JPEG oder PNG, höchstens MaxBytes, höchstens
// MaxSide×MaxSide) und liefert es neu kodiert als JPEG.
func Reencode(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > MaxBytes {
		return nil, ErrInvalid
	}
	var decodeConfig func([]byte) (image.Config, error)
	var decode func([]byte) (image.Image, error)
	switch http.DetectContentType(data) {
	case "image/jpeg":
		decodeConfig = func(b []byte) (image.Config, error) { return jpeg.DecodeConfig(bytes.NewReader(b)) }
		decode = func(b []byte) (image.Image, error) { return jpeg.Decode(bytes.NewReader(b)) }
	case "image/png":
		decodeConfig = func(b []byte) (image.Config, error) { return png.DecodeConfig(bytes.NewReader(b)) }
		decode = func(b []byte) (image.Image, error) { return png.Decode(bytes.NewReader(b)) }
	default:
		return nil, ErrInvalid
	}
	cfg, err := decodeConfig(data)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxSide || cfg.Height > MaxSide {
		return nil, ErrInvalid
	}
	img, err := decode(data)
	if err != nil {
		return nil, ErrInvalid
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, ErrInvalid
	}
	return out.Bytes(), nil
}
