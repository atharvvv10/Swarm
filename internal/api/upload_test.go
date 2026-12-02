package api

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/swarm-project/swarm/internal/workloads"
)

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 98}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDecodeUploadImageCanonicalisesPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 4), G: uint8(y * 4), B: 40, A: 0})
		}
	}
	got, err := decodeUploadImage(encodePNG(t, img))
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 64 || got.Height != 64 {
		t.Fatalf("dimensions = %dx%d, want 64x64", got.Width, got.Height)
	}
	if len(got.Pixels) != 64*64*4 {
		t.Fatalf("pixel bytes = %d, want %d", len(got.Pixels), 64*64*4)
	}
	if got.Hash != workloads.HashPixels(got.Pixels) {
		t.Fatal("hash does not identify the canonical pixels")
	}
	if got.Pixels[0] != 0 || got.Pixels[1] != 0 || got.Pixels[2] != 40 || got.Pixels[3] != 255 {
		t.Fatalf("top-left pixel = %v, want opaque (0,0,40)", got.Pixels[:4])
	}
	last := len(got.Pixels) - 4
	if got.Pixels[last] != 252 || got.Pixels[last+1] != 252 || got.Pixels[last+3] != 255 {
		t.Fatalf("bottom-right pixel = %v, want opaque (252,252,40)", got.Pixels[last:])
	}
}

func TestDecodeUploadImageRejectsUnsupportedInput(t *testing.T) {
	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, image.NewPaletted(image.Rect(0, 0, 64, 64), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	small := image.NewNRGBA(image.Rect(0, 0, 63, 64))
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "gif", data: gifBuf.Bytes()},
		{name: "corrupt", data: []byte("not an image")},
		{name: "too small", data: encodePNG(t, small)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeUploadImage(tc.data); err == nil {
				t.Fatal("expected the upload to be rejected")
			}
		})
	}
}

// insertExifOrientation adds the minimum APP1 segment needed to carry one
// orientation tag. It leaves the JPEG image data untouched.
func insertExifOrientation(t *testing.T, encoded []byte, orientation uint16) []byte {
	t.Helper()
	tiff := make([]byte, 26)
	copy(tiff, "II")
	binary.LittleEndian.PutUint16(tiff[2:4], 42)
	binary.LittleEndian.PutUint32(tiff[4:8], 8)
	binary.LittleEndian.PutUint16(tiff[8:10], 1)
	binary.LittleEndian.PutUint16(tiff[10:12], 0x0112)
	binary.LittleEndian.PutUint16(tiff[12:14], 3)
	binary.LittleEndian.PutUint32(tiff[14:18], 1)
	binary.LittleEndian.PutUint16(tiff[18:20], orientation)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	segment := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(segment[2:4], uint16(len(payload)+2))
	out := make([]byte, 0, len(encoded)+len(segment)+len(payload))
	out = append(out, encoded[:2]...)
	out = append(out, segment...)
	out = append(out, payload...)
	out = append(out, encoded[2:]...)
	return out
}

func TestDecodeUploadImageAppliesJPEGOrientation(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 96))
	for y := 0; y < 96; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 20, B: 20, A: 255})
		}
	}
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 220, G: 30, B: 30, A: 255})
		}
	}
	encoded := insertExifOrientation(t, encodeJPEG(t, img), 6)
	if got := exifOrientation(encoded); got != 6 {
		t.Fatalf("exifOrientation = %d, want 6", got)
	}
	got, err := decodeUploadImage(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 96 || got.Height != 64 {
		t.Fatalf("oriented dimensions = %dx%d, want 96x64", got.Width, got.Height)
	}
	// A 90-degree clockwise rotation moves the original top-left into the
	// displayed top-right corner.
	offset := (0*96 + 95) * 4
	if got.Pixels[offset] < 150 || got.Pixels[offset+1] > 90 || got.Pixels[offset+3] != 255 {
		t.Fatalf("top-right pixel = %v, want the red exif-transformed corner", got.Pixels[offset:offset+4])
	}
}
