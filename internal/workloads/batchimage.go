package workloads

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// image.filter.v1 remains the generated-source kernel so older workers can
	// still accept checker, gradient and noise jobs unchanged.
	batchImageKernelV1 = "image.filter.v1"
	// image.filter.v2 adds the uploaded source. Uploaded tasks embed only their
	// own tile plus halo, so workers never receive the full image.
	batchImageKernelV2 = "image.filter.v2"
)

const maxHaloPayload = 3 << 20

var imageSources = map[string]bool{"gradient": true, "checker": true, "noise": true, "upload": true}
var imageFilters = map[string]bool{"grayscale": true, "invert": true, "sepia": true, "blur": true, "edge": true}

// ImageInput is a canonical, opaque RGBA image supplied by the host. The
// coordinator stores it per session; PartitionWithImage slices it into tasks.
type ImageInput struct {
	Hash   string
	Width  int
	Height int
	Pixels []byte
}

// HashPixels returns the content hash used to identify an uploaded image.
func HashPixels(pixels []byte) string {
	sum := sha256.Sum256(pixels)
	return hex.EncodeToString(sum[:])
}

// BatchImageConfig describes a source image and a bundled filter. Generated
// sources are rebuilt from the seed on every device. The upload source
// references a host-supplied image by content hash.
type BatchImageConfig struct {
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	TileSize  int    `json:"tileSize"`
	Seed      uint32 `json:"seed"`
	Source    string `json:"source"`
	Filter    string `json:"filter"`
	InputHash string `json:"inputHash,omitempty"`
}

type batchImageParams struct {
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	TileSize  int    `json:"tileSize"`
	Seed      uint32 `json:"seed"`
	Source    string `json:"source"`
	Filter    string `json:"filter"`
	TileX     int    `json:"tileX"`
	TileY     int    `json:"tileY"`
	TileW     int    `json:"tileW"`
	TileH     int    `json:"tileH"`
	Halo      int    `json:"halo"`
	Index     int    `json:"index"`
	InputHash string `json:"inputHash,omitempty"`
	// Pixels carries the tile plus halo as base64 RGBA for uploaded sources.
	Pixels string `json:"pixels,omitempty"`

	decoded []byte
}

// BatchImage is the server half of the distributed image-filter workload. Its
// integer kernels are mirrored in web/src/workloads/kernels.ts.
type BatchImage struct{}

func NewBatchImage() *BatchImage { return &BatchImage{} }

func (b *BatchImage) ID() string      { return "batch-image" }
func (b *BatchImage) Version() string { return "2.0.0" }
func (b *BatchImage) Description() string {
	return "Generated or uploaded source images filtered in overlapping tiles with halo pixels."
}
func (b *BatchImage) Kernels() []string {
	return []string{batchImageKernelV1, batchImageKernelV2}
}
func (b *BatchImage) MaxTasks() int { return 4096 }

func (b *BatchImage) ValidateAndNormalize(raw json.RawMessage) (json.RawMessage, error) {
	var c BatchImageConfig
	if err := decodeStrict(raw, &c); err != nil {
		return nil, fmt.Errorf("invalid batch-image config: %w", err)
	}
	if c.Width < 64 || c.Width > 4096 {
		return nil, errors.New("width must be between 64 and 4096")
	}
	if c.Height < 64 || c.Height > 4096 {
		return nil, errors.New("height must be between 64 and 4096")
	}
	if int64(c.Width)*int64(c.Height) > 12_000_000 {
		return nil, errors.New("image exceeds 12 megapixel limit")
	}
	if c.TileSize < 32 || c.TileSize > 512 {
		return nil, errors.New("tileSize must be between 32 and 512")
	}
	if !imageSources[c.Source] {
		return nil, errors.New("unsupported source pattern")
	}
	if !imageFilters[c.Filter] {
		return nil, errors.New("unsupported filter")
	}
	if c.Source == "upload" {
		if len(c.InputHash) != sha256.Size*2 {
			return nil, errors.New("upload source requires a 64-character inputHash")
		}
		if _, err := hex.DecodeString(c.InputHash); err != nil {
			return nil, errors.New("inputHash must be hexadecimal")
		}
	} else if c.InputHash != "" {
		return nil, errors.New("inputHash is only valid with the upload source")
	}
	return mustJSON(c), nil
}

func (b *BatchImage) Partition(raw json.RawMessage, jobID string) ([]TaskSpec, error) {
	return b.PartitionWithImage(raw, jobID, nil)
}

// PartitionWithImage slices either a generated source or a host upload. For
// uploads each task embeds its own tile and one-pixel halo as base64 RGBA, so a
// worker can filter it without receiving the rest of the image.
func (b *BatchImage) PartitionWithImage(raw json.RawMessage, _ string, input *ImageInput) ([]TaskSpec, error) {
	var c BatchImageConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Source == "upload" {
		if input == nil {
			return nil, errors.New("upload source requires an uploaded image")
		}
		if input.Hash != c.InputHash {
			return nil, errors.New("uploaded image no longer matches inputHash")
		}
		if input.Width != c.Width || input.Height != c.Height {
			return nil, errors.New("uploaded image dimensions do not match config")
		}
		if len(input.Pixels) != c.Width*c.Height*4 {
			return nil, errors.New("uploaded image pixel buffer has the wrong size")
		}
	}
	cols := (c.Width + c.TileSize - 1) / c.TileSize
	rows := (c.Height + c.TileSize - 1) / c.TileSize
	if cols*rows > b.MaxTasks() {
		return nil, fmt.Errorf("partition would create %d tasks (limit %d)", cols*rows, b.MaxTasks())
	}
	specs := make([]TaskSpec, 0, cols*rows)
	index := 0
	for ty := 0; ty < c.Height; ty += c.TileSize {
		for tx := 0; tx < c.Width; tx += c.TileSize {
			tw := c.TileSize
			if tx+tw > c.Width {
				tw = c.Width - tx
			}
			th := c.TileSize
			if ty+th > c.Height {
				th = c.Height - ty
			}
			p := batchImageParams{
				Width: c.Width, Height: c.Height, TileSize: c.TileSize,
				Seed: c.Seed, Source: c.Source, Filter: c.Filter,
				TileX: tx, TileY: ty, TileW: tw, TileH: th, Halo: 1, Index: index,
				InputHash: c.InputHash,
			}
			kernel := batchImageKernelV1
			if c.Source == "upload" {
				payload := encodeHaloPixels(input.Pixels, c.Width, c.Height, tx, ty, tw, th, p.Halo)
				if len(payload) > maxHaloPayload {
					return nil, fmt.Errorf("tile payload exceeds %d bytes; reduce tileSize", maxHaloPayload)
				}
				p.Pixels = payload
				kernel = batchImageKernelV2
			}
			specs = append(specs, TaskSpec{
				ID:     fmt.Sprintf("bi-%04d", index),
				Kind:   "tile",
				Kernel: kernel,
				Params: mustJSON(p),
				Size:   float64(tw * th),
				Index:  index,
				Label:  fmt.Sprintf("tile %d,%d", tx/c.TileSize, ty/c.TileSize),
			})
			index++
		}
	}
	return specs, nil
}

// RenderTile recomputes one output tile from the deterministic source. It is
// used by sampled verification, tests and local reference benchmarks.
func (b *BatchImage) RenderTile(spec TaskSpec) ([]byte, error) {
	var p batchImageParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return nil, err
	}
	if err := p.decodePixels(); err != nil {
		return nil, err
	}
	if p.TileW < 1 || p.TileH < 1 || p.TileW*p.TileH > 1<<24 {
		return nil, errors.New("invalid tile dimensions")
	}
	out := make([]byte, p.TileW*p.TileH*4)
	for y := 0; y < p.TileH; y++ {
		for x := 0; x < p.TileW; x++ {
			c := imageOutputPixel(p, x, y)
			o := (y*p.TileW + x) * 4
			copy(out[o:o+4], c[:])
		}
	}
	return out, nil
}

func (b *BatchImage) ValidateResult(spec TaskSpec, data []byte) error {
	var p batchImageParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return err
	}
	if err := p.decodePixels(); err != nil {
		return err
	}
	want := p.TileW * p.TileH * 4
	if len(data) != want {
		return fmt.Errorf("tile result size %d, expected %d", len(data), want)
	}
	return nil
}

func (b *BatchImage) VerifySampled(spec TaskSpec, data []byte, samples int) (int, int, error) {
	var p batchImageParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return 0, 0, err
	}
	if err := p.decodePixels(); err != nil {
		return 0, 0, err
	}
	pixels := p.TileW * p.TileH
	if len(data) != pixels*4 {
		return 0, 0, errors.New("invalid tile size")
	}
	if samples < 1 {
		samples = 1
	}
	if samples > pixels {
		samples = pixels
	}
	step := pixels / samples
	if step < 1 {
		step = 1
	}
	checked, mismatched := 0, 0
	for i := 0; i < pixels && checked < samples; i += step {
		want := imageOutputPixel(p, i%p.TileW, i/p.TileW)
		o := i * 4
		for c := 0; c < 4; c++ {
			if data[o+c] != want[c] {
				mismatched++
				break
			}
		}
		checked++
	}
	return checked, mismatched, nil
}

func (b *BatchImage) Aggregate(specs []TaskSpec, results map[string][]byte) (json.RawMessage, error) {
	if len(specs) == 0 {
		return nil, errors.New("no tasks")
	}
	var w, h int
	for _, s := range specs {
		var p batchImageParams
		if err := json.Unmarshal(s.Params, &p); err != nil {
			return nil, err
		}
		w, h = p.Width, p.Height
		break
	}
	image := make([]byte, w*h*4)
	accepted := 0
	for _, s := range specs {
		data, ok := results[s.ID]
		if !ok {
			continue
		}
		var p batchImageParams
		if err := json.Unmarshal(s.Params, &p); err != nil {
			return nil, err
		}
		if len(data) != p.TileW*p.TileH*4 {
			continue
		}
		for y := 0; y < p.TileH; y++ {
			dst := ((p.TileY+y)*w + p.TileX) * 4
			src := y * p.TileW * 4
			copy(image[dst:dst+p.TileW*4], data[src:src+p.TileW*4])
		}
		accepted++
	}
	var filter, source string
	if err := json.Unmarshal(specs[0].Params, &struct {
		Filter *string `json:"filter"`
		Source *string `json:"source"`
	}{Filter: &filter, Source: &source}); err != nil {
		return nil, err
	}
	return mustJSON(map[string]any{
		"width": w, "height": h, "format": "rgba8", "source": source, "filter": filter,
		"tilesAccepted": accepted, "tilesTotal": len(specs),
		"data": base64.StdEncoding.EncodeToString(image),
	}), nil
}

func imageOutputPixel(p batchImageParams, localX, localY int) [4]byte {
	gx, gy := p.TileX+localX, p.TileY+localY
	switch p.Filter {
	case "invert":
		c := imageSourcePixel(p, gx, gy)
		return [4]byte{255 - c[0], 255 - c[1], 255 - c[2], 255}
	case "grayscale":
		c := imageSourcePixel(p, gx, gy)
		v := byte(luma(c))
		return [4]byte{v, v, v, 255}
	case "sepia":
		c := imageSourcePixel(p, gx, gy)
		r := clampByte((393*int(c[0]) + 769*int(c[1]) + 189*int(c[2])) / 1000)
		g := clampByte((349*int(c[0]) + 686*int(c[1]) + 168*int(c[2])) / 1000)
		b := clampByte((272*int(c[0]) + 534*int(c[1]) + 131*int(c[2])) / 1000)
		return [4]byte{byte(r), byte(g), byte(b), 255}
	case "blur":
		var sum [3]int
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				c := imageSourcePixel(p, gx+dx, gy+dy)
				for k := 0; k < 3; k++ {
					sum[k] += int(c[k])
				}
			}
		}
		return [4]byte{byte((sum[0] + 4) / 9), byte((sum[1] + 4) / 9), byte((sum[2] + 4) / 9), 255}
	case "edge":
		var l [3][3]int
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				l[dy+1][dx+1] = luma(imageSourcePixel(p, gx+dx, gy+dy))
			}
		}
		gxv := -l[0][0] + l[0][2] - 2*l[1][0] + 2*l[1][2] - l[2][0] + l[2][2]
		gyv := -l[0][0] - 2*l[0][1] - l[0][2] + l[2][0] + 2*l[2][1] + l[2][2]
		v := byte(clampByte(abs(gxv) + abs(gyv)))
		return [4]byte{v, v, v, 255}
	default:
		return [4]byte{0, 0, 0, 255}
	}
}

func imageSourcePixel(p batchImageParams, x, y int) [4]byte {
	if x < 0 {
		x = 0
	} else if x >= p.Width {
		x = p.Width - 1
	}
	if y < 0 {
		y = 0
	} else if y >= p.Height {
		y = p.Height - 1
	}
	if p.decoded != nil {
		bufW := p.TileW + 2*p.Halo
		bx := x - (p.TileX - p.Halo)
		by := y - (p.TileY - p.Halo)
		if bx >= 0 && bx < bufW && by >= 0 && by < p.TileH+2*p.Halo {
			o := (by*bufW + bx) * 4
			return [4]byte{p.decoded[o], p.decoded[o+1], p.decoded[o+2], p.decoded[o+3]}
		}
		return [4]byte{0, 0, 0, 255}
	}
	switch p.Source {
	case "checker":
		bx, by := x/32, y/32
		h := FNV1a32([]byte(fmt.Sprintf("%d|%d|%d", p.Seed, bx, by)))
		r, g, b := byte(h), byte(h>>8), byte(h>>16)
		if (bx+by)%2 != 0 {
			r, g, b = 255-r, 255-g, 255-b
		}
		return [4]byte{r, g, b, 255}
	case "noise":
		h := FNV1a32([]byte(fmt.Sprintf("%d|%d|%d", p.Seed, x, y)))
		return [4]byte{byte(h), byte(h >> 8), byte(h >> 16), 255}
	default:
		r := x * 255 / (p.Width - 1)
		g := y * 255 / (p.Height - 1)
		b := (x + y) * 255 / (p.Width + p.Height - 2)
		return [4]byte{byte(r), byte(g), byte(b), 255}
	}
}

func luma(c [4]byte) int { return (299*int(c[0]) + 587*int(c[1]) + 114*int(c[2]) + 500) / 1000 }

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clampByte(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// decodePixels materialises the embedded halo payload for an uploaded tile.
func (p *batchImageParams) decodePixels() error {
	if p.Pixels == "" {
		return nil
	}
	if p.Halo < 1 || p.Halo > 8 {
		return errors.New("invalid halo")
	}
	bufW := p.TileW + 2*p.Halo
	bufH := p.TileH + 2*p.Halo
	if bufW <= 0 || bufH <= 0 || bufW*bufH > 4<<20 {
		return errors.New("invalid tile dimensions")
	}
	data, err := base64.StdEncoding.DecodeString(p.Pixels)
	if err != nil {
		return fmt.Errorf("invalid tile pixels: %w", err)
	}
	if len(data) != bufW*bufH*4 {
		return fmt.Errorf("tile pixels have %d bytes, expected %d", len(data), bufW*bufH*4)
	}
	p.decoded = data
	return nil
}

// encodeHaloPixels copies one tile plus its halo, clamping at image edges, and
// returns it as base64 RGBA. The layout matches imageSourcePixel's lookup.
func encodeHaloPixels(src []byte, width, height, tx, ty, tw, th, halo int) string {
	bufW := tw + 2*halo
	bufH := th + 2*halo
	out := make([]byte, bufW*bufH*4)
	o := 0
	for by := 0; by < bufH; by++ {
		gy := clampInt(ty-halo+by, 0, height-1)
		for bx := 0; bx < bufW; bx++ {
			gx := clampInt(tx-halo+bx, 0, width-1)
			s := (gy*width + gx) * 4
			copy(out[o:o+4], src[s:s+4])
			o += 4
		}
	}
	return base64.StdEncoding.EncodeToString(out)
}
