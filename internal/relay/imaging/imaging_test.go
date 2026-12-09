package imaging

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func testImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for x := 0; x < 40; x++ {
		img.Set(x, x%30, color.RGBA{200, 10, 10, 255})
	}
	return img
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, testImage()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegWithExif(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, testImage(), nil); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	payload := append([]byte("Exif\x00\x00"), []byte("GPS secret location")...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)
	out := append([]byte{}, raw[:2]...) // SOI
	out = append(out, seg...)
	return append(out, raw[2:]...)
}

func TestReencodePNGToJPEG(t *testing.T) {
	out, err := Reencode(pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 2 || out[0] != 0xFF || out[1] != 0xD8 {
		t.Fatalf("not a JPEG: % x", out[:4])
	}
}

func TestReencodeStripsEXIF(t *testing.T) {
	in := jpegWithExif(t)
	if !bytes.Contains(in, []byte("Exif")) {
		t.Fatal("test input lacks Exif")
	}
	out, err := Reencode(in)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("Exif")) || bytes.Contains(out, []byte("GPS secret")) {
		t.Fatal("metadata survived")
	}
}

func TestRejectsNonImage(t *testing.T) {
	gif := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	for name, in := range map[string][]byte{"text": []byte("hello world"), "pdf": []byte("%PDF-1.7\n..."), "gif": gif, "empty": nil} {
		if _, err := Reencode(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// pngHeader baut einen gültigen PNG-Kopf mit riesigen Maßen, ohne Bilddaten.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.Write([]byte("\x89PNG\r\n\x1a\n"))
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2 // 8 bit, RGB
	chunk := append([]byte("IHDR"), ihdr...)
	_ = binary.Write(&b, binary.BigEndian, uint32(13))
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

func TestRejectsTooManyPixels(t *testing.T) {
	if _, err := Reencode(pngHeader(30000, 30000)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestRejectsTooLarge(t *testing.T) {
	big := append(pngBytes(t), make([]byte, MaxBytes)...)
	if _, err := Reencode(big); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestRejectsTruncated(t *testing.T) {
	p := pngBytes(t)
	if _, err := Reencode(p[:len(p)/2]); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}
