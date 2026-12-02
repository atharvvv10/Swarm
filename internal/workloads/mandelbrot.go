package workloads

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
)

const mandelbrotKernel = "mandelbrot.v1"

type MandelbrotConfig struct {
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	MaxIter  int     `json:"maxIter"`
	Zoom     float64 `json:"zoom"`
	CenterX  float64 `json:"centerX"`
	CenterY  float64 `json:"centerY"`
	TileSize int     `json:"tileSize"`
	Palette  string  `json:"palette"`
}

type mandelbrotParams struct {
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	MaxIter int     `json:"maxIter"`
	Zoom    float64 `json:"zoom"`
	CenterX float64 `json:"centerX"`
	CenterY float64 `json:"centerY"`
	Palette string  `json:"palette"`
	TileX   int     `json:"tileX"`
	TileY   int     `json:"tileY"`
	TileW   int     `json:"tileW"`
	TileH   int     `json:"tileH"`
	Index   int     `json:"index"`
}

type Mandelbrot struct{}

func NewMandelbrot() *Mandelbrot { return &Mandelbrot{} }

func (m *Mandelbrot) ID() string      { return "mandelbrot" }
func (m *Mandelbrot) Version() string { return "1.0.0" }
func (m *Mandelbrot) Description() string {
	return "Escape-time fractal rendering partitioned into independent rectangular tiles."
}
func (m *Mandelbrot) Kernels() []string { return []string{mandelbrotKernel} }
func (m *Mandelbrot) MaxTasks() int     { return 4096 }

var palettes = map[string][][3]float64{
	"viridis": {{68, 1, 84}, {59, 82, 139}, {33, 145, 140}, {94, 201, 98}, {253, 231, 37}},
	"magma":   {{0, 0, 4}, {81, 18, 124}, {183, 55, 121}, {251, 136, 97}, {252, 253, 191}},
	"ember":   {{0, 0, 0}, {128, 32, 0}, {255, 128, 0}, {255, 240, 160}},
	"ice":     {{4, 12, 32}, {16, 76, 138}, {64, 160, 208}, {190, 232, 248}},
}

func (m *Mandelbrot) ValidateAndNormalize(raw json.RawMessage) (json.RawMessage, error) {
	var c MandelbrotConfig
	if err := decodeStrict(raw, &c); err != nil {
		return nil, fmt.Errorf("invalid mandelbrot config: %w", err)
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
	if c.MaxIter < 32 || c.MaxIter > 10000 {
		return nil, errors.New("maxIter must be between 32 and 10000")
	}
	if math.IsNaN(c.Zoom) || math.IsInf(c.Zoom, 0) || c.Zoom < 0.1 || c.Zoom > 1e8 {
		return nil, errors.New("zoom must be between 0.1 and 1e8")
	}
	if math.IsNaN(c.CenterX) || math.IsNaN(c.CenterY) || math.Abs(c.CenterX) > 4 || math.Abs(c.CenterY) > 4 {
		return nil, errors.New("viewport centre outside supported range")
	}
	if c.TileSize < 32 || c.TileSize > 512 {
		return nil, errors.New("tileSize must be between 32 and 512")
	}
	if _, ok := palettes[c.Palette]; !ok {
		return nil, errors.New("unsupported palette")
	}
	return mustJSON(c), nil
}

func (m *Mandelbrot) Partition(raw json.RawMessage, _ string) ([]TaskSpec, error) {
	var c MandelbrotConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	cols := (c.Width + c.TileSize - 1) / c.TileSize
	rows := (c.Height + c.TileSize - 1) / c.TileSize
	if cols*rows > m.MaxTasks() {
		return nil, fmt.Errorf("partition would create %d tasks (limit %d)", cols*rows, m.MaxTasks())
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
			p := mandelbrotParams{
				Width: c.Width, Height: c.Height, MaxIter: c.MaxIter,
				Zoom: c.Zoom, CenterX: c.CenterX, CenterY: c.CenterY,
				Palette: c.Palette, TileX: tx, TileY: ty, TileW: tw, TileH: th,
				Index: index,
			}
			specs = append(specs, TaskSpec{
				ID:     fmt.Sprintf("m-%04d", index),
				Kind:   "tile",
				Kernel: mandelbrotKernel,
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

// RenderTile recomputes one task's tile from its parameters. It is the same
// recurrence used by VerifySampled and is exported so tests and local
// reference benchmarks can produce authoritative tiles without duplicating the
// kernel. The browser runtime implements the independent JS mirror.
func (m *Mandelbrot) RenderTile(spec TaskSpec) ([]byte, error) {
	var p mandelbrotParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return nil, err
	}
	if p.TileW < 1 || p.TileH < 1 || p.TileW*p.TileH > 1<<24 {
		return nil, errors.New("invalid tile dimensions")
	}
	out := make([]byte, p.TileW*p.TileH*4)
	for y := 0; y < p.TileH; y++ {
		for x := 0; x < p.TileW; x++ {
			c := referencePixel(p, p.TileX+x, p.TileY+y)
			o := (y*p.TileW + x) * 4
			out[o], out[o+1], out[o+2], out[o+3] = byte(c[0]), byte(c[1]), byte(c[2]), 255
		}
	}
	return out, nil
}

func (m *Mandelbrot) ValidateResult(spec TaskSpec, data []byte) error {
	var p mandelbrotParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return err
	}
	want := p.TileW * p.TileH * 4
	if len(data) != want {
		return fmt.Errorf("tile result size %d, expected %d", len(data), want)
	}
	return nil
}

func (m *Mandelbrot) VerifySampled(spec TaskSpec, data []byte, samples int) (int, int, error) {
	var p mandelbrotParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return 0, 0, err
	}
	if len(data) != p.TileW*p.TileH*4 {
		return 0, 0, errors.New("invalid tile size")
	}
	if samples < 1 {
		samples = 1
	}
	if samples > p.TileW*p.TileH {
		samples = p.TileW * p.TileH
	}
	checked, mismatches := 0, 0
	step := (p.TileW * p.TileH) / samples
	if step < 1 {
		step = 1
	}
	for i := 0; i < p.TileW*p.TileH && checked < samples; i += step {
		px := i % p.TileW
		py := i / p.TileW
		want := referencePixel(p, p.TileX+px, p.TileY+py)
		o := i * 4
		got := [3]int{int(data[o]), int(data[o+1]), int(data[o+2])}
		checked++
		for c := 0; c < 3; c++ {
			diff := got[c] - want[c]
			if diff < 0 {
				diff = -diff
			}
			if diff > 3 {
				mismatches++
				break
			}
		}
	}
	return checked, mismatches, nil
}

func (m *Mandelbrot) Aggregate(specs []TaskSpec, results map[string][]byte) (json.RawMessage, error) {
	if len(specs) == 0 {
		return nil, errors.New("no tasks")
	}
	var w, h int
	for _, s := range specs {
		var p mandelbrotParams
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
		var p mandelbrotParams
		if err := json.Unmarshal(s.Params, &p); err != nil {
			return nil, err
		}
		for y := 0; y < p.TileH; y++ {
			dst := ((p.TileY+y)*w + p.TileX) * 4
			src := y * p.TileW * 4
			copy(image[dst:dst+p.TileW*4], data[src:src+p.TileW*4])
		}
		accepted++
	}
	return mustJSON(map[string]any{
		"width": w, "height": h, "format": "rgba8",
		"tilesAccepted": accepted, "tilesTotal": len(specs),
		"data": base64.StdEncoding.EncodeToString(image),
	}), nil
}

// referencePixel is the authoritative deterministic kernel used for sampled
// verification. The browser kernel implements the same escape-time recurrence
// and palette interpolation.
func referencePixel(p mandelbrotParams, px, py int) [3]int {
	spanY := 3.0 / p.Zoom
	spanX := spanY * float64(p.Width) / float64(p.Height)
	cr := p.CenterX + (float64(px)/float64(p.Width)-0.5)*spanX
	ci := p.CenterY + (0.5-float64(py)/float64(p.Height))*spanY

	zr, zi := 0.0, 0.0
	i := 0
	for ; i < p.MaxIter; i++ {
		zr2, zi2 := zr*zr, zi*zi
		if zr2+zi2 > 4 {
			break
		}
		zi = 2*zr*zi + ci
		zr = zr2 - zi2 + cr
	}
	if i >= p.MaxIter {
		return [3]int{0, 0, 0}
	}
	mod2 := zr*zr + zi*zi
	smooth := float64(i) + 1 - math.Log(math.Log(math.Sqrt(mod2))/math.Ln2)/math.Ln2
	if math.IsNaN(smooth) || smooth < 0 {
		smooth = float64(i)
	}
	t := math.Log2(smooth+1) / math.Log2(float64(p.MaxIter)+1)
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return paletteColor(p.Palette, t)
}

func paletteColor(name string, t float64) [3]int {
	stops := palettes[name]
	if len(stops) == 0 {
		stops = palettes["viridis"]
	}
	scaled := t * float64(len(stops)-1)
	idx := int(math.Floor(scaled))
	if idx >= len(stops)-1 {
		return toRGB(stops[len(stops)-1])
	}
	frac := scaled - float64(idx)
	a, b := stops[idx], stops[idx+1]
	return toRGB([3]float64{
		a[0] + (b[0]-a[0])*frac,
		a[1] + (b[1]-a[1])*frac,
		a[2] + (b[2]-a[2])*frac,
	})
}

func toRGB(c [3]float64) [3]int {
	out := [3]int{}
	for i, v := range c {
		v = math.Round(v)
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		out[i] = int(v)
	}
	return out
}

// SortedSpecs is used by aggregation callers that need stable ordering.
func SortedSpecs(specs []TaskSpec) []TaskSpec {
	out := append([]TaskSpec(nil), specs...)
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}
