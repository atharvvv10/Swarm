// Package scheduler defines the scheduling contract. Policies never touch
// coordinator state directly: they receive an immutable snapshot and return a
// choice. This keeps every policy deterministic and unit-testable.
package scheduler

import (
	"sort"
	"time"
)

// TaskView is a queued task as seen by a scheduler.
type TaskView struct {
	ID     string
	Kind   string
	Kernel string
	Size   float64
	Seq    int
}

// WorkerView is a ready worker as seen by a scheduler.
type WorkerView struct {
	ID         string
	SlotsFree  int
	Throughput float64 // EWMA of observed work units/second
	RTTMs      float64
	Kernels    []string
	Calibrated bool
}

func (w WorkerView) Supports(kernel string) bool {
	for _, k := range w.Kernels {
		if k == kernel {
			return true
		}
	}
	return false
}

func taskSupported(w WorkerView, t TaskView) bool {
	return t.Kernel == "" || w.Supports(t.Kernel)
}

// Snapshot is an immutable view of the job's queued tasks and eligible workers.
type Snapshot struct {
	JobID   string
	Tasks   []TaskView
	Workers []WorkerView
	Now     time.Time
}

// Scheduler selects a task for a worker that has requested work. Implementations
// must never assign an incompatible kernel or a task already chosen in the same
// snapshot (the coordinator serialises assignment under its lock).
type Scheduler interface {
	Name() string
	Pick(s Snapshot, workerID string) (string, bool)
	OnJobStart(jobID string, tasks []TaskView, workers []WorkerView)
	OnJobEnd(jobID string)
	OnTaskReleased(jobID, taskID, fromWorkerID string)
	// OnWorkerReleased drains every task reserved for a worker that has gone
	// away. It returns the task IDs that were recovered so the coordinator can
	// emit accurate reassignment events.
	OnWorkerReleased(jobID, workerID string) []string
}

// Registry exposes interchangeable policies by name.
type Registry struct {
	policies map[string]Scheduler
}

func NewRegistry() *Registry {
	r := &Registry{policies: make(map[string]Scheduler)}
	r.Add(NewPull())
	r.Add(NewStatic())
	r.Add(NewRoundRobin())
	r.Add(NewAdaptive())
	return r
}

func (r *Registry) Add(s Scheduler) { r.policies[s.Name()] = s }

func (r *Registry) Get(name string) (Scheduler, bool) {
	if name == "" {
		name = "pull"
	}
	s, ok := r.policies[name]
	return s, ok
}

func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.policies))
	for name := range r.policies {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func eligibleTasks(s Snapshot, w WorkerView) []TaskView {
	out := make([]TaskView, 0, len(s.Tasks))
	if w.SlotsFree < 1 {
		return out
	}
	for _, t := range s.Tasks {
		if taskSupported(w, t) {
			out = append(out, t)
		}
	}
	return out
}

func findWorker(s Snapshot, id string) (WorkerView, bool) {
	for _, w := range s.Workers {
		if w.ID == id {
			return w, true
		}
	}
	return WorkerView{}, false
}
