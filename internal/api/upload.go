package api

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"

	"github.com/swarm-project/swarm/internal/workloads"
)

const (
	maxUploadBytes  = 10 << 20 // encoded request body
	maxUploadPixels = 12_000_000
	maxUploadSide   = 4096
	minUploadSide   = 64
)

// decodeUploadImage validates and canonicalises a host-supplied PNG or JPEG.
// Metadata is discarded by decoding to raw pixels; only opaque RGBA is kept.
// EXIF orientation is applied so the job matches what the host saw.
func decodeUploadImage(data []byte) (*workloads.ImageInput, error) {
	if len(data) == 0 {
		return nil, errors.New("empty image upload")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("unsupported or corrupt image: %w", err)
	}
	if format != "png" && format != "jpeg" {
		return nil, fmt.Errorf("unsupported image format %q; use PNG or JPEG", format)
	}
	if cfg.Width < minUploadSide || cfg.Width > maxUploadSide ||
		cfg.Height < minUploadSide || cfg.Height > maxUploadSide {
		return nil, fmt.Errorf("image dimensions must be between %d and %d pixels", minUploadSide, maxUploadSide)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxUploadPixels {
		return nil, fmt.Errorf("image exceeds the %d pixel limit", maxUploadPixels)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("could not decode image: %w", err)
	}
	orientation := 1
	if format == "jpeg" {
		orientation = exifOrientation(data)
	}
	pixels, width, height := toOpaqueRGBA(src, orientation)
	return &workloads.ImageInput{
		Hash:   workloads.HashPixels(pixels),
		Width:  width,
		Height: height,
		Pixels: pixels,
	}, nil
}

// toOpaqueRGBA converts any decoded image to tightly packed RGBA, applying the
// EXIF orientation transform. Alpha is forced opaque because the bundled
// filters are defined on RGB triples.
func toOpaqueRGBA(src image.Image, orientation int) ([]byte, int, int) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	outW, outH := w, h
	if orientation >= 5 && orientation <= 8 {
		outW, outH = h, w
	}
	out := make([]byte, outW*outH*4)
	o := 0
	for y := 0; y < outH; y++ {
		for x := 0; x < outW; x++ {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			default:
				sx, sy = x, y
			}
			c := color.NRGBAModel.Convert(src.At(b.Min.X+sx, b.Min.Y+sy)).(color.NRGBA)
			out[o] = c.R
			out[o+1] = c.G
			out[o+2] = c.B
			out[o+3] = 255
			o += 4
		}
	}
	return out, outW, outH
}

// exifOrientation reads the single orientation tag from JPEG APP1 metadata. It
// returns 1 (identity) for any absence or parsing problem; malformed metadata
// must never fail an otherwise valid image.
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return 1
		}
		marker := data[i+1]
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		if marker == 0xDA || marker == 0xD9 {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(data) {
			return 1
		}
		if marker == 0xE1 && segLen >= 8 && string(data[i+4:i+10]) == "Exif\x00\x00" {
			return tiffOrientation(data[i+10 : i+2+segLen])
		}
		i += 2 + segLen
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(t[2:4]) != 42 {
		return 1
	}
	ifd := int(order.Uint32(t[4:8]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	count := int(order.Uint16(t[ifd : ifd+2]))
	for k := 0; k < count; k++ {
		entry := ifd + 2 + k*12
		if entry+12 > len(t) {
			return 1
		}
		if order.Uint16(t[entry:entry+2]) != 0x0112 {
			continue
		}
		if order.Uint16(t[entry+2:entry+4]) != 3 || order.Uint32(t[entry+4:entry+8]) != 1 {
			return 1
		}
		v := int(order.Uint16(t[entry+8 : entry+10]))
		if v < 1 || v > 8 {
			return 1
		}
		return v
	}
	return 1
}
