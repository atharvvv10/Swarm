package workloads

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

func TestMulberry32MatchesBrowserVector(t *testing.T) {
	r := newMulberry32(1)
	want := []float64{
		0.6270739405881613,
		0.002735721180215478,
		0.5274470399599522,
		0.9810509674716741,
		0.9683778982143849,
	}
	for i, expected := range want {
		got := r.next()
		if math.Abs(got-expected) > 1e-12 {
			t.Fatalf("sample %d: got %.15f, want %.15f", i, got, expected)
		}
	}
	if got := CountInside(1, 10); got != 7 {
		t.Fatalf("CountInside(1, 10) = %d, want 7", got)
	}
}

func TestMandelbrotPartitionIsDeterministicAndBounded(t *testing.T) {
	m := NewMandelbrot()
	raw := json.RawMessage(`{"width":256,"height":128,"maxIter":128,"zoom":1,"centerX":-0.5,"centerY":0,"tileSize":64,"palette":"viridis"}`)
	norm, err := m.ValidateAndNormalize(raw)
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.Partition(norm, "job1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Partition(norm, "job2")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 8 {
		t.Fatalf("expected 8 tiles, got %d", len(a))
	}
	for i := range a {
		if string(a[i].Params) != string(b[i].Params) {
			t.Fatal("partition is not deterministic")
		}
	}
	var total int
	for _, s := range a {
		total += int(s.Size)
	}
	if total != 256*128 {
		t.Fatalf("tiles do not cover image: got %d pixels", total)
	}
}

func TestMandelbrotRejectsInvalidConfig(t *testing.T) {
	m := NewMandelbrot()
	for _, raw := range []string{
		`{"width":10,"height":128,"maxIter":128,"zoom":1,"centerX":0,"centerY":0,"tileSize":64,"palette":"viridis"}`,
		`{"width":256,"height":128,"maxIter":128,"zoom":1,"centerX":0,"centerY":0,"tileSize":64,"palette":"nope"}`,
		`{"width":256,"height":128,"maxIter":128,"zoom":1,"centerX":0,"centerY":0,"tileSize":64,"palette":"viridis","extra":1}`,
	} {
		if _, err := m.ValidateAndNormalize(json.RawMessage(raw)); err == nil {
			t.Fatalf("expected rejection for %s", raw)
		}
	}
}

func TestMandelbrotVerificationDetectsCorruption(t *testing.T) {
	m := NewMandelbrot()
	norm, _ := m.ValidateAndNormalize(json.RawMessage(`{"width":128,"height":128,"maxIter":64,"zoom":1,"centerX":-0.5,"centerY":0,"tileSize":64,"palette":"ember"}`))
	specs, _ := m.Partition(norm, "j")
	spec := specs[0]
	data, err := m.RenderTile(spec)
	if err != nil {
		t.Fatal(err)
	}
	checked, mismatches, err := m.VerifySampled(spec, data, 16)
	if err != nil || mismatches != 0 || checked != 16 {
		t.Fatalf("clean tile failed verification: checked=%d mismatches=%d err=%v", checked, mismatches, err)
	}
	data[0] ^= 0xff
	_, mismatches, err = m.VerifySampled(spec, data, 16)
	if err != nil || mismatches == 0 {
		t.Fatalf("corrupted tile was not detected: mismatches=%d err=%v", mismatches, err)
	}
}

func TestMonteCarloIsReproducibleRegardlessOfCompletionOrder(t *testing.T) {
	mc := NewMonteCarlo()
	raw := json.RawMessage(`{"samples":10000,"samplesPerTask":2500,"seed":42,"quantity":"pi"}`)
	norm, err := mc.ValidateAndNormalize(raw)
	if err != nil {
		t.Fatal(err)
	}
	specs, err := mc.Partition(norm, "fixed-job")
	if err != nil {
		t.Fatal(err)
	}
	results := map[string][]byte{}
	for _, spec := range specs {
		var p monteCarloParams
		_ = json.Unmarshal(spec.Params, &p)
		data := make([]byte, 4)
		binary.LittleEndian.PutUint32(data, CountInside(p.Seed, p.Count))
		results[spec.ID] = data
	}
	out1, err := mc.Aggregate(specs, results)
	if err != nil {
		t.Fatal(err)
	}
	reversedSpecs := append([]TaskSpec(nil), specs...)
	for i, j := 0, len(reversedSpecs)-1; i < j; i, j = i+1, j-1 {
		reversedSpecs[i], reversedSpecs[j] = reversedSpecs[j], reversedSpecs[i]
	}
	out2, err := mc.Aggregate(reversedSpecs, results)
	if err != nil {
		t.Fatal(err)
	}
	if string(out1) != string(out2) {
		t.Fatal("aggregation depends on result order")
	}
	if !json.Valid(out1) {
		t.Fatal("aggregate output is not JSON")
	}
}

func TestFNV1a32KnownValue(t *testing.T) {
	// Standard FNV-1a 32-bit test vector for "a".
	if got := FNV1a32([]byte("a")); got != 0xe40c292c {
		t.Fatalf("FNV1a32 = %08x, want e40c292c", got)
	}
}

func TestBatchImagePartitionAndConfig(t *testing.T) {
	b := NewBatchImage()
	raw := json.RawMessage(`{"width":256,"height":128,"tileSize":64,"seed":7,"source":"checker","filter":"blur"}`)
	norm, err := b.ValidateAndNormalize(raw)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Partition(norm, "job-a")
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Partition(norm, "job-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 8 || string(a[0].Params) != string(c[0].Params) {
		t.Fatalf("unexpected partition: %d tasks", len(a))
	}
	var pixels int
	for _, s := range a {
		if s.Kernel != "image.filter.v1" || s.Kind != "tile" {
			t.Fatalf("unexpected task shape: %+v", s)
		}
		pixels += int(s.Size)
	}
	if pixels != 256*128 {
		t.Fatalf("tiles cover %d pixels, want %d", pixels, 256*128)
	}

	for _, bad := range []string{
		`{"width":32,"height":128,"tileSize":64,"seed":7,"source":"checker","filter":"blur"}`,
		`{"width":128,"height":128,"tileSize":64,"seed":7,"source":"unknown","filter":"blur"}`,
		`{"width":128,"height":128,"tileSize":64,"seed":7,"source":"checker","filter":"unknown"}`,
		`{"width":128,"height":128,"tileSize":64,"seed":7,"source":"checker","filter":"blur","extra":1}`,
	} {
		if _, err := b.ValidateAndNormalize(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected rejection for %s", bad)
		}
	}
}

func TestBatchImageReferenceVectors(t *testing.T) {
	base := batchImageParams{
		Width: 128, Height: 128, TileSize: 64, Seed: 7, Halo: 1,
		TileX: 0, TileY: 0, TileW: 64, TileH: 64, Index: 0,
	}

	gradient := base
	gradient.Source, gradient.Filter = "gradient", "invert"
	if got := imageOutputPixel(gradient, 0, 0); got != [4]byte{255, 255, 255, 255} {
		t.Fatalf("gradient/invert pixel = %v", got)
	}

	checker := base
	checker.Source, checker.Filter = "checker", "invert"
	if got := imageOutputPixel(checker, 3, 4); got != [4]byte{9, 220, 103, 255} {
		t.Fatalf("checker/invert pixel = %v", got)
	}

	noise := base
	noise.Source, noise.Filter = "noise", "grayscale"
	if got := imageOutputPixel(noise, 3, 4); got != [4]byte{241, 241, 241, 255} {
		t.Fatalf("noise/grayscale pixel = %v", got)
	}

	sepia := base
	sepia.Source, sepia.Filter = "gradient", "sepia"
	pixel := imageOutputPixel(sepia, 63, 63)
	if pixel[3] != 255 || pixel[0] == 0 || pixel[0] == 255 {
		t.Fatalf("sepia pixel = %v", pixel)
	}
}

func TestBatchImageUploadPartitionAndVerification(t *testing.T) {
	b := NewBatchImage()
	const size = 64
	src := make([]byte, size*size*4)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			o := (y*size + x) * 4
			src[o] = byte(x * 4)
			src[o+1] = byte(y * 4)
			src[o+2] = byte((x + y) * 2)
			src[o+3] = 255
		}
	}
	hash := HashPixels(src)
	raw := json.RawMessage(fmt.Sprintf(
		`{"width":64,"height":64,"tileSize":32,"seed":7,"source":"upload","filter":"blur","inputHash":%q}`, hash))
	norm, err := b.ValidateAndNormalize(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Partition(norm, "job"); err == nil {
		t.Fatal("upload partition should require an image")
	}
	if _, err := b.PartitionWithImage(norm, "job", &ImageInput{Hash: hash, Width: 32, Height: 64, Pixels: src}); err == nil {
		t.Fatal("upload partition should reject mismatched dimensions")
	}
	input := &ImageInput{Hash: hash, Width: size, Height: size, Pixels: src}
	specs, err := b.PartitionWithImage(norm, "job", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 4 {
		t.Fatalf("got %d tasks, want 4", len(specs))
	}
	for _, spec := range specs {
		if spec.Kernel != "image.filter.v2" {
			t.Fatalf("upload task uses kernel %q, want image.filter.v2", spec.Kernel)
		}
		var p batchImageParams
		if err := json.Unmarshal(spec.Params, &p); err != nil {
			t.Fatal(err)
		}
		if p.InputHash != hash || p.Pixels == "" {
			t.Fatalf("task is missing its upload payload: %+v", p)
		}
		wantBytes := (p.TileW + 2*p.Halo) * (p.TileH + 2*p.Halo) * 4
		if decoded, err := base64.StdEncoding.DecodeString(p.Pixels); err != nil || len(decoded) != wantBytes {
			t.Fatalf("tile payload: bytes=%d want=%d err=%v", len(decoded), wantBytes, err)
		}
	}

	// The bottom-right tile must read halo pixels from the source edges, so its
	// first output pixel is the blur of the 3x3 neighbourhood around (32,32).
	spec := specs[3]
	var p batchImageParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		t.Fatal(err)
	}
	if err := p.decodePixels(); err != nil {
		t.Fatal(err)
	}
	var sum [3]int
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			o := ((p.TileY+dy)*size + (p.TileX + dx)) * 4
			sum[0] += int(src[o])
			sum[1] += int(src[o+1])
			sum[2] += int(src[o+2])
		}
	}
	want := [4]byte{byte((sum[0] + 4) / 9), byte((sum[1] + 4) / 9), byte((sum[2] + 4) / 9), 255}
	if got := imageOutputPixel(p, 0, 0); got != want {
		t.Fatalf("edge tile halo pixel = %v, want %v", got, want)
	}

	data, err := b.RenderTile(spec)
	if err != nil {
		t.Fatal(err)
	}
	checked, mismatches, err := b.VerifySampled(spec, data, 16)
	if err != nil || checked != 16 || mismatches != 0 {
		t.Fatalf("clean upload tile failed: checked=%d mismatches=%d err=%v", checked, mismatches, err)
	}
	data[0] ^= 0xff
	if _, mismatches, err = b.VerifySampled(spec, data, 16); err != nil || mismatches == 0 {
		t.Fatalf("upload corruption not detected: mismatches=%d err=%v", mismatches, err)
	}
	if _, mismatches, err = b.VerifySampled(spec, data, p.TileW*p.TileH); err != nil || mismatches == 0 {
		t.Fatalf("upload corruption not detected in full mode: mismatches=%d err=%v", mismatches, err)
	}

	for _, bad := range []string{
		`{"width":64,"height":64,"tileSize":32,"seed":7,"source":"upload","filter":"blur"}`,
		`{"width":64,"height":64,"tileSize":32,"seed":7,"source":"upload","filter":"blur","inputHash":"xyz"}`,
		`{"width":64,"height":64,"tileSize":32,"seed":7,"source":"checker","filter":"blur","inputHash":"` + hash + `"}`,
	} {
		if _, err := b.ValidateAndNormalize(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected upload rejection for %s", bad)
		}
	}
}

func TestBatchImageVerificationDetectsCorruption(t *testing.T) {
	b := NewBatchImage()
	norm, _ := b.ValidateAndNormalize(json.RawMessage(`{"width":128,"height":128,"tileSize":64,"seed":7,"source":"checker","filter":"blur"}`))
	specs, err := b.Partition(norm, "fixed-job")
	if err != nil {
		t.Fatal(err)
	}
	spec := specs[3]
	data, err := b.RenderTile(spec)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.RenderTile(spec)
	if err != nil || string(data) != string(second) {
		t.Fatalf("tile render is not deterministic: %v", err)
	}
	checked, mismatches, err := b.VerifySampled(spec, data, 16)
	if err != nil || mismatches != 0 || checked != 16 {
		t.Fatalf("clean tile failed: checked=%d mismatches=%d err=%v", checked, mismatches, err)
	}
	data[0] ^= 0xff
	_, mismatches, err = b.VerifySampled(spec, data, 16)
	if err != nil || mismatches == 0 {
		t.Fatalf("corruption not detected: mismatches=%d err=%v", mismatches, err)
	}
}

func TestBatchImageAggregateIsOrderIndependent(t *testing.T) {
	b := NewBatchImage()
	norm, _ := b.ValidateAndNormalize(json.RawMessage(`{"width":128,"height":128,"tileSize":64,"seed":7,"source":"noise","filter":"edge"}`))
	specs, err := b.Partition(norm, "job")
	if err != nil {
		t.Fatal(err)
	}
	results := make(map[string][]byte, len(specs))
	for _, spec := range specs {
		results[spec.ID], err = b.RenderTile(spec)
		if err != nil {
			t.Fatal(err)
		}
	}
	first, err := b.Aggregate(specs, results)
	if err != nil {
		t.Fatal(err)
	}
	reversed := append([]TaskSpec(nil), specs...)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	second, err := b.Aggregate(reversed, results)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) || !json.Valid(first) {
		t.Fatal("aggregate output is invalid or order-dependent")
	}
}
