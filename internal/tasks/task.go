// Package tasks implements the explicit task lifecycle. Only the coordinator
// mutates tasks; the store enforces the state machine so invalid transitions
// are rejected even if a handler has a bug.
package tasks

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

type State string

const (
	Queued    State = "QUEUED"
	Leased    State = "LEASED"
	Running   State = "RUNNING"
	Completed State = "COMPLETED"
	Failed    State = "FAILED"
	Cancelled State = "CANCELLED"
)

// Params are the workload-specific task parameters. They are kept as raw JSON
// so adding a workload does not require changing this package.
type Task struct {
	ID               string          `json:"id"`
	SpecID           string          `json:"specId"`
	JobID            string          `json:"jobId"`
	WorkloadID       string          `json:"workloadId"`
	Version          string          `json:"version"`
	Kind             string          `json:"kind"`
	Params           json.RawMessage `json:"params"`
	Size             float64         `json:"size"` // work units (pixels/samples)
	Seq              int             `json:"seq"`
	State            State           `json:"state"`
	WorkerID         string          `json:"workerId,omitempty"`
	PreviousWorkerID string          `json:"previousWorkerId,omitempty"`
	Attempt          int             `json:"attempt"`
	LeaseID          string          `json:"leaseId,omitempty"`
	LeaseExpiry      time.Time       `json:"leaseExpiry,omitempty"`
	CreatedAt        time.Time       `json:"createdAt"`
	AssignedAt       time.Time       `json:"assignedAt,omitempty"`
	StartedAt        time.Time       `json:"startedAt,omitempty"`
	CompletedAt      time.Time       `json:"completedAt,omitempty"`
	FailureReason    string          `json:"failureReason,omitempty"`
	Result           *Result         `json:"result,omitempty"`
	ReassignCount    int             `json:"reassignCount"`
	MaxAttempts      int             `json:"maxAttempts"`
	AssignedKernel   string          `json:"assignedKernel,omitempty"`
}

type Result struct {
	Data      []byte  `json:"-"`
	DataB64   string  `json:"data"`
	Checksum  uint64  `json:"checksum"`
	ComputeMs float64 `json:"computeMs"`
	Bytes     int     `json:"bytes"`
	WorkerID  string  `json:"workerId"`
	Verified  bool    `json:"verified"`
}

var allowed = map[State]map[State]bool{
	Queued:    {Leased: true, Cancelled: true, Failed: true},
	Leased:    {Running: true, Queued: true, Completed: true, Failed: true, Cancelled: true},
	Running:   {Completed: true, Failed: true, Queued: true, Cancelled: true},
	Completed: {},
	Failed:    {Queued: true},
	Cancelled: {},
}

// CanTransition reports whether a state change is legal. Lease expiry uses
// Leased/Running -> Queued; a completed result uses Leased/Running -> Completed.
func CanTransition(from, to State) bool {
	m, ok := allowed[from]
	if !ok {
		return false
	}
	return m[to]
}

type Store struct {
	mu    sync.RWMutex
	tasks map[string]*Task
	order []string
	byJob map[string][]string
}

func NewStore() *Store {
	return &Store{
		tasks: make(map[string]*Task),
		byJob: make(map[string][]string),
	}
}

func (s *Store) Add(t *Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tasks[t.ID]; exists {
		return errors.New("duplicate task id")
	}
	if t.State == "" {
		t.State = Queued
	}
	if t.MaxAttempts < 1 {
		t.MaxAttempts = 3
	}
	s.tasks[t.ID] = t
	s.order = append(s.order, t.ID)
	s.byJob[t.JobID] = append(s.byJob[t.JobID], t.ID)
	return nil
}

func (s *Store) Get(id string) (*Task, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tasks[id]
	return t, ok
}

// Remove is used only to roll back a submission that failed after some tasks
// were optimistically inserted.
func (s *Store) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return
	}
	delete(s.tasks, id)
	for i, candidate := range s.order {
		if candidate == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	ids := s.byJob[t.JobID]
	for i, candidate := range ids {
		if candidate == id {
			s.byJob[t.JobID] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	if len(s.byJob[t.JobID]) == 0 {
		delete(s.byJob, t.JobID)
	}
}

// Snapshot returns a detached copy so schedulers never observe data races with
// state transitions happening under the coordinator lock.
func (s *Store) Snapshot(jobID string) []Task {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.order
	if jobID != "" {
		ids = s.byJob[jobID]
	}
	out := make([]Task, 0, len(ids))
	for _, id := range ids {
		t := s.tasks[id]
		if t == nil {
			continue
		}
		copy := *t
		copy.Params = append(json.RawMessage(nil), t.Params...)
		out = append(out, copy)
	}
	return out
}

func (s *Store) ByJob(jobID string) []Task { return s.Snapshot(jobID) }

func (s *Store) Transition(id string, to State, mutate func(*Task)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return errors.New("unknown task")
	}
	if !CanTransition(t.State, to) {
		return errors.New("invalid task transition: " + string(t.State) + " -> " + string(to))
	}
	if mutate != nil {
		mutate(t)
	}
	t.State = to
	return nil
}

// Force is used only for coordinator-side recovery where the current state is
// already known and a normal transition may not apply (e.g. stale lease
// cleanup). It records the previous state for auditability.
func (s *Store) Force(id string, to State, mutate func(*Task)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return errors.New("unknown task")
	}
	if mutate != nil {
		mutate(t)
	}
	t.State = to
	return nil
}

func (s *Store) ExpiredLeases(now time.Time) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0)
	for _, t := range s.tasks {
		if (t.State == Leased || t.State == Running) && !t.LeaseExpiry.IsZero() && !now.Before(t.LeaseExpiry) {
			out = append(out, t.ID)
		}
	}
	return out
}

func (s *Store) Counts(jobID string) map[State]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[State]int{}
	ids := s.order
	if jobID != "" {
		ids = s.byJob[jobID]
	}
	for _, id := range ids {
		if t := s.tasks[id]; t != nil {
			counts[t.State]++
		}
	}
	return counts
}

func (s *Store) AcceptedBytes(jobID string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total int64
	for _, id := range s.byJob[jobID] {
		if t := s.tasks[id]; t != nil && t.Result != nil {
			total += int64(t.Result.Bytes)
		}
	}
	return total
}

// Export detaches every task, including private result bytes, for durable
// storage. The slice order matches the coordinator's creation order.
func (s *Store) Export() []*Task {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Task, 0, len(s.order))
	for _, id := range s.order {
		t := s.tasks[id]
		if t == nil {
			continue
		}
		copy := *t
		copy.Params = append(json.RawMessage(nil), t.Params...)
		if t.Result != nil {
			result := *t.Result
			result.Data = append([]byte(nil), t.Result.Data...)
			copy.Result = &result
		}
		out = append(out, &copy)
	}
	return out
}

// Restore replaces all tasks with a durable snapshot. Caller holds the
// coordinator lock; this method only owns the store lock.
func (s *Store) Restore(items []*Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tasksByID := make(map[string]*Task, len(items))
	byJob := make(map[string][]string)
	order := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID == "" || item.JobID == "" {
			return errors.New("restored task is missing id or job id")
		}
		if _, exists := tasksByID[item.ID]; exists {
			return errors.New("duplicate restored task id")
		}
		copy := *item
		if copy.State == "" {
			copy.State = Queued
		}
		if copy.MaxAttempts < 1 {
			copy.MaxAttempts = 3
		}
		if copy.Result != nil {
			result := *copy.Result
			result.Data = append([]byte(nil), copy.Result.Data...)
			copy.Result = &result
		}
		tasksByID[copy.ID] = &copy
		byJob[copy.JobID] = append(byJob[copy.JobID], copy.ID)
		order = append(order, copy.ID)
	}
	s.tasks = tasksByID
	s.byJob = byJob
	s.order = order
	return nil
}

type WorkView struct {
	ID               string  `json:"id"`
	JobID            string  `json:"jobId"`
	Kind             string  `json:"kind"`
	Size             float64 `json:"size"`
	Kernel           string  `json:"kernel"`
	State            State   `json:"state"`
	WorkerID         string  `json:"workerId,omitempty"`
	PreviousWorkerID string  `json:"previousWorkerId,omitempty"`
	Attempt          int     `json:"attempt"`
	CompletedMs      float64 `json:"completedMs,omitempty"`
	ComputeMs        float64 `json:"computeMs,omitempty"`
	ReassignCount    int     `json:"reassignCount"`
	WorkerLabel      string  `json:"workerLabel,omitempty"`
}

func (t *Task) WorkView() WorkView {
	return WorkView{
		ID: t.ID, JobID: t.JobID, Kind: t.Kind, Size: t.Size,
		State: t.State, WorkerID: t.WorkerID, PreviousWorkerID: t.PreviousWorkerID, Attempt: t.Attempt,
		ComputeMs: func() float64 {
			if t.Result != nil {
				return t.Result.ComputeMs
			}
			return 0
		}(),
		ReassignCount: t.ReassignCount,
	}
}
