// Package workloads defines the modular workload contract. The scheduler and
// coordinator are workload-agnostic: adding a workload requires no changes to
// task scheduling, leasing or failure recovery.
package workloads

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
)

// TaskSpec is a unit of partitioned work produced by a workload.
type TaskSpec struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"`
	Kernel string          `json:"kernel"`
	Params json.RawMessage `json:"params"`
	Size   float64         `json:"size"`
	Index  int             `json:"index"`
	Label  string          `json:"label"`
}

// Workload is the server-side half of a supported computation. The browser
// half lives in web/src/workloads and must implement the same kernel and
// version.
type Workload interface {
	ID() string
	Version() string
	Description() string
	Kernels() []string
	MaxTasks() int

	// ValidateAndNormalize rejects invalid input and returns a canonical config
	// so identical user input always produces identical partitions.
	ValidateAndNormalize(raw json.RawMessage) (json.RawMessage, error)

	// Partition produces deterministic, non-overlapping task specs. jobID is
	// part of the seed derivation for seeded workloads.
	Partition(config json.RawMessage, jobID string) ([]TaskSpec, error)

	// ValidateResult performs structural validation (size, ranges, type).
	ValidateResult(spec TaskSpec, data []byte) error

	// VerifySampled performs deterministic reference recomputation on a sample
	// of the task. It returns how many units were checked and how many differed.
	VerifySampled(spec TaskSpec, data []byte, samples int) (checked, mismatches int, err error)

	// Aggregate reconstructs the final output from accepted task results.
	Aggregate(specs []TaskSpec, results map[string][]byte) (json.RawMessage, error)
}

// InputWorkload is implemented by workloads that can partition a host-supplied
// binary input, such as an uploaded image. Keeping it optional means generated
// workloads need no changes.
type InputWorkload interface {
	Workload
	PartitionWithImage(config json.RawMessage, jobID string, input *ImageInput) ([]TaskSpec, error)
}

type Descriptor struct {
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Kernels     []string `json:"kernels"`
	MaxTasks    int      `json:"maxTasks"`
	Output      string   `json:"output"`
	Benchmarked bool     `json:"benchmarked"`
}

type Registry struct {
	items map[string]Workload
	meta  map[string]string
}

func NewRegistry() *Registry {
	r := &Registry{items: make(map[string]Workload), meta: make(map[string]string)}
	m := NewMandelbrot()
	mc := NewMonteCarlo()
	bi := NewBatchImage()
	r.items[m.ID()] = m
	r.meta[m.ID()] = "RGBA fractal image with tile ownership metadata"
	r.items[mc.ID()] = mc
	r.meta[mc.ID()] = "Seeded pi estimate with per-task counts"
	r.items[bi.ID()] = bi
	r.meta[bi.ID()] = "Filtered RGBA image with deterministic source and halo tiles"
	return r
}

func (r *Registry) Get(id string) (Workload, bool) {
	w, ok := r.items[id]
	return w, ok
}

func (r *Registry) List() []Descriptor {
	out := make([]Descriptor, 0, len(r.items))
	for _, w := range r.items {
		out = append(out, Descriptor{
			ID: w.ID(), Version: w.Version(), Description: w.Description(),
			Kernels: w.Kernels(), MaxTasks: w.MaxTasks(),
			Output: r.meta[w.ID()], Benchmarked: true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func decodeStrict(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return errors.New("missing config")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
