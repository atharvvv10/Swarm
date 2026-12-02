// Package metrics records coordinator-side measurements. Durations use
// coordinator monotonic clocks; cross-device timestamps are never subtracted
// to infer computation time.
package metrics

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

type JobMetrics struct {
	JobID             string             `json:"jobId"`
	SessionID         string             `json:"sessionId"`
	WorkloadID        string             `json:"workloadId"`
	Scheduler         string             `json:"scheduler"`
	Mode              string             `json:"mode"`
	StartedAt         time.Time          `json:"startedAt"`
	CompletedAt       time.Time          `json:"completedAt,omitempty"`
	WallClockMs       float64            `json:"wallClockMs,omitempty"`
	ComputeMsTotal    float64            `json:"computeMsTotal"`
	QueueMsTotal      float64            `json:"queueMsTotal"`
	AssignmentMsTotal float64            `json:"assignmentMsTotal"`
	ResultMsTotal     float64            `json:"resultMsTotal"`
	BytesTotal        int64              `json:"bytesTotal"`
	TasksCompleted    int                `json:"tasksCompleted"`
	Retries           int                `json:"retries"`
	Recoveries        int                `json:"recoveries"`
	Reassigned        int                `json:"reassigned"`
	VerificationMs    float64            `json:"verificationMs"`
	UnitsVerified     int                `json:"unitsVerified"`
	Mismatches        int                `json:"mismatches"`
	WorkerWork        map[string]float64 `json:"workerWork"`
	WorkerTasks       map[string]int     `json:"workerTasks"`
	VerificationMode  string             `json:"verificationMode"`
}

type Recorder struct {
	mu   sync.RWMutex
	jobs map[string]*JobMetrics
}

func NewRecorder() *Recorder { return &Recorder{jobs: make(map[string]*JobMetrics)} }

func (r *Recorder) Start(jobID, sessionID, workloadID, scheduler, mode, verificationMode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.jobs[jobID] = &JobMetrics{
		JobID: jobID, SessionID: sessionID, WorkloadID: workloadID,
		Scheduler: scheduler, Mode: mode, VerificationMode: verificationMode,
		StartedAt: time.Now(), WorkerWork: make(map[string]float64),
		WorkerTasks: make(map[string]int),
	}
}

func (r *Recorder) mutate(jobID string, fn func(*JobMetrics)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j := r.jobs[jobID]; j != nil {
		fn(j)
	}
}

func (r *Recorder) RecordTask(jobID, workerID string, size, computeMs, queueMs, assignmentMs, resultMs float64, bytes int) {
	r.mutate(jobID, func(j *JobMetrics) {
		j.ComputeMsTotal += computeMs
		j.QueueMsTotal += queueMs
		j.AssignmentMsTotal += assignmentMs
		j.ResultMsTotal += resultMs
		j.BytesTotal += int64(bytes)
		j.TasksCompleted++
		if workerID != "" {
			j.WorkerWork[workerID] += size
			j.WorkerTasks[workerID]++
		}
	})
}

func (r *Recorder) AddRetry(jobID string)    { r.mutate(jobID, func(j *JobMetrics) { j.Retries++ }) }
func (r *Recorder) AddRecovery(jobID string) { r.mutate(jobID, func(j *JobMetrics) { j.Recoveries++ }) }
func (r *Recorder) AddReassigned(jobID string) {
	r.mutate(jobID, func(j *JobMetrics) { j.Reassigned++ })
}
func (r *Recorder) AddVerification(jobID string, ms float64, units, mismatches int) {
	r.mutate(jobID, func(j *JobMetrics) {
		j.VerificationMs += ms
		j.UnitsVerified += units
		j.Mismatches += mismatches
	})
}

func (r *Recorder) Finish(jobID string) {
	r.mutate(jobID, func(j *JobMetrics) {
		if !j.CompletedAt.IsZero() {
			return
		}
		j.CompletedAt = time.Now()
		j.WallClockMs = float64(j.CompletedAt.Sub(j.StartedAt).Microseconds()) / 1000.0
	})
}

func (r *Recorder) Get(jobID string) (JobMetrics, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	j, ok := r.jobs[jobID]
	if !ok {
		return JobMetrics{}, false
	}
	copy := *j
	copy.WorkerWork = make(map[string]float64, len(j.WorkerWork))
	for k, v := range j.WorkerWork {
		copy.WorkerWork[k] = v
	}
	copy.WorkerTasks = make(map[string]int, len(j.WorkerTasks))
	for k, v := range j.WorkerTasks {
		copy.WorkerTasks[k] = v
	}
	return copy, true
}

func (r *Recorder) List(sessionID string) []JobMetrics {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]JobMetrics, 0, len(r.jobs))
	for _, j := range r.jobs {
		if sessionID != "" && j.SessionID != sessionID {
			continue
		}
		copy := *j
		copy.WorkerWork = make(map[string]float64, len(j.WorkerWork))
		for k, v := range j.WorkerWork {
			copy.WorkerWork[k] = v
		}
		copy.WorkerTasks = make(map[string]int, len(j.WorkerTasks))
		for k, v := range j.WorkerTasks {
			copy.WorkerTasks[k] = v
		}
		out = append(out, copy)
	}
	return out
}

func (r *Recorder) Report(jobID string) (json.RawMessage, bool) {
	j, ok := r.Get(jobID)
	if !ok {
		return nil, false
	}
	b, err := json.Marshal(j)
	if err != nil {
		return nil, false
	}
	return b, true
}

// Export detaches every job metric record for durable storage.
func (r *Recorder) Export() []JobMetrics {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]JobMetrics, 0, len(r.jobs))
	for _, j := range r.jobs {
		out = append(out, copyMetrics(j))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].JobID < out[j].JobID })
	return out
}

// Restore replaces all metric records with a durable snapshot. Caller holds
// the coordinator lock; this method only owns the recorder lock.
func (r *Recorder) Restore(items []JobMetrics) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	jobs := make(map[string]*JobMetrics, len(items))
	for i := range items {
		item := items[i]
		if item.JobID == "" {
			return errors.New("restored metric is missing job id")
		}
		copy := item
		if copy.WorkerWork == nil {
			copy.WorkerWork = make(map[string]float64)
		}
		if copy.WorkerTasks == nil {
			copy.WorkerTasks = make(map[string]int)
		}
		jobs[copy.JobID] = &copy
	}
	r.jobs = jobs
	return nil
}

func copyMetrics(j *JobMetrics) JobMetrics {
	copy := *j
	copy.WorkerWork = make(map[string]float64, len(j.WorkerWork))
	for k, v := range j.WorkerWork {
		copy.WorkerWork[k] = v
	}
	copy.WorkerTasks = make(map[string]int, len(j.WorkerTasks))
	for k, v := range j.WorkerTasks {
		copy.WorkerTasks[k] = v
	}
	return copy
}
