package workloads

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

const monteCarloKernel = "montecarlo.v1"

type MonteCarloConfig struct {
	Samples        int64  `json:"samples"`
	SamplesPerTask int64  `json:"samplesPerTask"`
	Seed           uint32 `json:"seed"`
	Quantity       string `json:"quantity"`
}

type monteCarloParams struct {
	Count int64  `json:"count"`
	Seed  uint32 `json:"seed"`
	Start int64  `json:"start"`
	Index int    `json:"index"`
}

type MonteCarlo struct{}

func NewMonteCarlo() *MonteCarlo { return &MonteCarlo{} }

func (m *MonteCarlo) ID() string      { return "montecarlo" }
func (m *MonteCarlo) Version() string { return "1.0.0" }
func (m *MonteCarlo) Description() string {
	return "Seeded Monte Carlo estimation of pi using independent sample ranges."
}
func (m *MonteCarlo) Kernels() []string { return []string{monteCarloKernel} }
func (m *MonteCarlo) MaxTasks() int     { return 2048 }

func (m *MonteCarlo) ValidateAndNormalize(raw json.RawMessage) (json.RawMessage, error) {
	var c MonteCarloConfig
	if err := decodeStrict(raw, &c); err != nil {
		return nil, fmt.Errorf("invalid montecarlo config: %w", err)
	}
	if c.Samples < 1000 || c.Samples > 2_000_000_000 {
		return nil, errors.New("samples must be between 1000 and 2e9")
	}
	if c.SamplesPerTask < 1000 || c.SamplesPerTask > 5_000_000 {
		return nil, errors.New("samplesPerTask must be between 1000 and 5e6")
	}
	if c.Quantity != "pi" {
		return nil, errors.New("only the pi quantity is supported")
	}
	return mustJSON(c), nil
}

func (m *MonteCarlo) Partition(raw json.RawMessage, jobID string) ([]TaskSpec, error) {
	var c MonteCarloConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	count := (c.Samples + c.SamplesPerTask - 1) / c.SamplesPerTask
	if count > int64(m.MaxTasks()) {
		return nil, fmt.Errorf("partition would create %d tasks (limit %d)", count, m.MaxTasks())
	}
	specs := make([]TaskSpec, 0, count)
	var start int64
	for i := int64(0); i < count; i++ {
		n := c.SamplesPerTask
		if start+n > c.Samples {
			n = c.Samples - start
		}
		// Deterministic seed derivation from job, task index and base seed.
		seed := FNV1a32([]byte(fmt.Sprintf("%s|%d|%d", jobID, i, c.Seed)))
		p := monteCarloParams{Count: n, Seed: seed, Start: start, Index: int(i)}
		specs = append(specs, TaskSpec{
			ID:     fmt.Sprintf("mc-%04d", i),
			Kind:   "samples",
			Kernel: monteCarloKernel,
			Params: mustJSON(p),
			Size:   float64(n),
			Index:  int(i),
			Label:  fmt.Sprintf("samples %d..%d", start, start+n-1),
		})
		start += n
	}
	return specs, nil
}

func (m *MonteCarlo) ValidateResult(spec TaskSpec, data []byte) error {
	var p monteCarloParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return err
	}
	if len(data) != 4 {
		return fmt.Errorf("sample result size %d, expected 4", len(data))
	}
	if binary.LittleEndian.Uint32(data) > uint32(p.Count) {
		return errors.New("inside count exceeds sample count")
	}
	return nil
}

func (m *MonteCarlo) VerifySampled(spec TaskSpec, data []byte, samples int) (int, int, error) {
	var p monteCarloParams
	if err := json.Unmarshal(spec.Params, &p); err != nil {
		return 0, 0, err
	}
	if len(data) != 4 {
		return 0, 0, errors.New("invalid sample result")
	}
	want := CountInside(p.Seed, p.Count)
	got := binary.LittleEndian.Uint32(data)
	mismatch := 0
	if got != want {
		mismatch = 1
	}
	return 1, mismatch, nil
}

func (m *MonteCarlo) Aggregate(specs []TaskSpec, results map[string][]byte) (json.RawMessage, error) {
	if len(specs) == 0 {
		return nil, errors.New("no tasks")
	}
	var inside, total int64
	accepted := 0
	for _, s := range specs {
		data, ok := results[s.ID]
		if !ok || len(data) != 4 {
			continue
		}
		var p monteCarloParams
		if err := json.Unmarshal(s.Params, &p); err != nil {
			return nil, err
		}
		inside += int64(binary.LittleEndian.Uint32(data))
		total += p.Count
		accepted++
	}
	if total == 0 {
		return nil, errors.New("no accepted results")
	}
	estimate := 4 * float64(inside) / float64(total)
	errAbs := math.Abs(estimate - math.Pi)
	return mustJSON(map[string]any{
		"quantity": "pi", "samplesProcessed": total, "inside": inside,
		"estimate": estimate, "absoluteError": errAbs,
		"relativeError": errAbs / math.Pi,
		"tasksAccepted": accepted, "tasksTotal": len(specs),
	}), nil
}

// FNV1a32 is implemented identically in the browser runtime so seed derivation
// is reproducible across devices.
func FNV1a32(b []byte) uint32 {
	h := uint32(2166136261)
	for _, c := range b {
		h ^= uint32(c)
		h *= 16777619
	}
	return h
}

// CountInside reproduces one task's Monte Carlo range with mulberry32, which is
// byte-for-byte deterministic in JavaScript and Go.
func CountInside(seed uint32, count int64) uint32 {
	if count <= 0 {
		return 0
	}
	r := newMulberry32(seed)
	var inside uint32
	for i := int64(0); i < count; i++ {
		x := r.next()
		y := r.next()
		if x*x+y*y <= 1 {
			inside++
		}
	}
	return inside
}

type mulberry32 struct{ a uint32 }

func newMulberry32(seed uint32) *mulberry32 { return &mulberry32{a: seed} }

func (r *mulberry32) next() float64 {
	r.a += 0x6D2B79F5
	t := r.a
	t = (t ^ (t >> 15)) * (1 | t)
	// This is the standard mulberry32 step: t ^= t + mix. Go's operator
	// precedence makes `t += mix ^ t` mean something different, so the
	// parentheses matter for parity with web/src/workloads/kernels.ts.
	t = (t + (t^(t>>7))*(61|t)) ^ t
	return float64((t ^ (t >> 14))) / 4294967296.0
}
