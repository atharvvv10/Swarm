// Package jobs holds job metadata and accepted results. It is a data store;
// orchestration lives in the coordinator so state transitions stay centralised.
package jobs

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/swarm-project/swarm/internal/workloads"
)

type State string

const (
	Submitted         State = "SUBMITTED"
	Running           State = "RUNNING"
	WaitingForWorkers State = "WAITING_FOR_WORKERS"
	Completed         State = "COMPLETED"
	Cancelled         State = "CANCELLED"
	Failed            State = "FAILED"
)

type Job struct {
	ID               string                     `json:"id"`
	SessionID        string                     `json:"sessionId"`
	WorkloadID       string                     `json:"workloadId"`
	Version          string                     `json:"version"`
	Scheduler        string                     `json:"scheduler"`
	Mode             string                     `json:"mode"`
	Label            string                     `json:"label,omitempty"`
	VerificationMode string                     `json:"verificationMode"`
	Config           json.RawMessage            `json:"config"`
	ConfigHash       uint64                     `json:"configHash"`
	SingleWorkerID   string                     `json:"singleWorkerId,omitempty"`
	State            State                      `json:"state"`
	CreatedAt        time.Time                  `json:"createdAt"`
	StartedAt        time.Time                  `json:"startedAt,omitempty"`
	CompletedAt      time.Time                  `json:"completedAt,omitempty"`
	TotalTasks       int                        `json:"totalTasks"`
	Output           json.RawMessage            `json:"output,omitempty"`
	Summary          json.RawMessage            `json:"summary,omitempty"`
	FailureReason    string                     `json:"failureReason,omitempty"`
	Specs            []workloads.TaskSpec       `json:"-"`
	Results          map[string][]byte          `json:"-"`
	ResultMetadata   map[string]json.RawMessage `json:"-"`
}

func (j *Job) Public() Job {
	copy := *j
	copy.Specs = nil
	copy.Results = nil
	copy.ResultMetadata = nil
	return copy
}

type Store struct {
	mu        sync.RWMutex
	jobs      map[string]*Job
	bySession map[string][]string
}

func NewStore() *Store {
	return &Store{jobs: make(map[string]*Job), bySession: make(map[string][]string)}
}

func (s *Store) Add(j *Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[j.ID]; ok {
		return nil
	}
	s.jobs[j.ID] = j
	s.bySession[j.SessionID] = append(s.bySession[j.SessionID], j.ID)
	return nil
}

func (s *Store) Get(id string) (*Job, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j, ok := s.jobs[id]
	return j, ok
}

// Remove is used only to roll back a submission that failed validation after
// a job was optimistically inserted.
func (s *Store) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return
	}
	delete(s.jobs, id)
	ids := s.bySession[j.SessionID]
	for i, candidate := range ids {
		if candidate == id {
			s.bySession[j.SessionID] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	if len(s.bySession[j.SessionID]) == 0 {
		delete(s.bySession, j.SessionID)
	}
}

func (s *Store) List(sessionID string) []Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.bySession[sessionID]
	out := make([]Job, 0, len(ids))
	for _, id := range ids {
		if j := s.jobs[id]; j != nil {
			out = append(out, j.Public())
		}
	}
	return out
}

func (s *Store) All() []Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, j.Public())
	}
	return out
}

func (s *Store) Active(sessionID string) *Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.bySession[sessionID]
	// Newest active job first.
	for i := len(ids) - 1; i >= 0; i-- {
		j := s.jobs[ids[i]]
		if j != nil && (j.State == Running || j.State == WaitingForWorkers || j.State == Submitted) {
			return j
		}
	}
	return nil
}

// SnapshotResults detaches accepted result bytes for safe aggregation outside
// the store lock.
func (s *Store) SnapshotResults(id string) ([]workloads.TaskSpec, map[string][]byte) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j, ok := s.jobs[id]
	if !ok {
		return nil, nil
	}
	specs := append([]workloads.TaskSpec(nil), j.Specs...)
	// Accepted bytes are keyed by task ID for the public results endpoint,
	// while workloads aggregate by spec ID. Translate once here so both views
	// remain stable without exposing internal task IDs to workload code.
	specByTask := make(map[string]string, len(specs))
	for _, spec := range specs {
		specByTask[j.ID+"-"+spec.ID] = spec.ID
	}
	results := make(map[string][]byte, len(j.Results))
	for taskID, data := range j.Results {
		specID := specByTask[taskID]
		if specID == "" {
			specID = taskID
		}
		results[specID] = append([]byte(nil), data...)
	}
	return specs, results
}

func (s *Store) PutResult(jobID, taskID string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[jobID]
	if !ok {
		return errUnknownJob
	}
	j.Results[taskID] = append([]byte(nil), data...)
	return nil
}

func (s *Store) SetSingleWorker(jobID, workerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[jobID]; j != nil && j.SingleWorkerID == "" {
		j.SingleWorkerID = workerID
	}
}

func (s *Store) SetOutput(jobID string, output, summary json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[jobID]; j != nil {
		j.Output = output
		j.Summary = summary
	}
}

func (s *Store) SetState(jobID string, state State, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[jobID]; j != nil {
		j.State = state
		if reason != "" {
			j.FailureReason = reason
		}
		now := time.Now()
		switch state {
		case Running:
			if j.StartedAt.IsZero() {
				j.StartedAt = now
			}
		case Completed, Cancelled, Failed:
			j.CompletedAt = now
		}
	}
}

// Export detaches every job including private specs and accepted result bytes.
func (s *Store) Export() []*Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		copy := j.Public()
		copy.Specs = append([]workloads.TaskSpec(nil), j.Specs...)
		copy.Results = make(map[string][]byte, len(j.Results))
		for id, data := range j.Results {
			copy.Results[id] = append([]byte(nil), data...)
		}
		copy.ResultMetadata = make(map[string]json.RawMessage, len(j.ResultMetadata))
		for id, meta := range j.ResultMetadata {
			copy.ResultMetadata[id] = append(json.RawMessage(nil), meta...)
		}
		out = append(out, &copy)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].ID < out[k].ID })
	return out
}

// Restore replaces all jobs with a durable snapshot. Caller holds the
// coordinator lock; this method only owns the store lock.
func (s *Store) Restore(items []*Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobsByID := make(map[string]*Job, len(items))
	bySession := make(map[string][]string)
	for _, item := range items {
		if item.ID == "" || item.SessionID == "" {
			return errors.New("restored job is missing id or session id")
		}
		if _, exists := jobsByID[item.ID]; exists {
			return errors.New("duplicate restored job id")
		}
		copy := *item
		if copy.Results == nil {
			copy.Results = make(map[string][]byte)
		}
		if copy.ResultMetadata == nil {
			copy.ResultMetadata = make(map[string]json.RawMessage)
		}
		jobsByID[copy.ID] = &copy
		bySession[copy.SessionID] = append(bySession[copy.SessionID], copy.ID)
	}
	s.jobs = jobsByID
	s.bySession = bySession
	return nil
}

type storeError string

func (e storeError) Error() string { return string(e) }

const errUnknownJob = storeError("unknown job")
