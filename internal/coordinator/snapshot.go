package coordinator

import (
	"time"

	"github.com/swarm-project/swarm/internal/cluster"
	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/metrics"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/session"
	"github.com/swarm-project/swarm/internal/tasks"
	"github.com/swarm-project/swarm/internal/workloads"
)

// Snapshot is the authoritative state delivered to the host UI and, via
// SESSION_STATE broadcasts, to participants in the same trusted session. Every
// value is read from live coordinator stores; no derived metric is fabricated.
// Credentials, connection ownership and in-flight lease IDs are omitted.
type Snapshot struct {
	ServerAt   int64                  `json:"serverAt"`
	Protocol   int                    `json:"protocol"`
	Session    session.Session        `json:"session"`
	Workers    []WorkerSnapshot       `json:"workers"`
	Jobs       []jobs.Job             `json:"jobs"`
	Tasks      []tasks.WorkView       `json:"tasks"`
	Events     []events.Event         `json:"events"`
	Metrics    []metrics.JobMetrics   `json:"metrics"`
	Workloads  []workloads.Descriptor `json:"workloads"`
	Schedulers []string               `json:"schedulers"`
	Settings   SnapshotSettings       `json:"settings"`
}

type WorkerSnapshot struct {
	cluster.Worker
	ActiveTasks int `json:"activeTasks"`
	FreeSlots   int `json:"freeSlots"`
}

type SnapshotSettings struct {
	HeartbeatTimeoutMs int    `json:"heartbeatTimeoutMs"`
	LeaseTimeoutMs     int    `json:"leaseTimeoutMs"`
	VerificationMode   string `json:"verificationMode"`
	MaxAttempts        int    `json:"maxAttempts"`
}

func (c *Coordinator) snapshot(sessionID string) Snapshot {
	s, err := c.sessions.ByID(sessionID)
	if err != nil {
		s = &session.Session{ID: sessionID}
	}
	rawWorkers := c.workers.List(sessionID)
	workers := make([]WorkerSnapshot, 0, len(rawWorkers))
	labels := make(map[string]string, len(rawWorkers))
	for _, w := range rawWorkers {
		labels[w.ID] = w.Label
		workers = append(workers, WorkerSnapshot{
			Worker: w, ActiveTasks: w.SlotsUsed, FreeSlots: w.SlotsFree(),
		})
	}

	jobList := c.jobs.List(sessionID)
	taskViews := make([]tasks.WorkView, 0)
	for _, j := range jobList {
		for _, t := range c.tasks.ByJob(j.ID) {
			view := t.WorkView()
			view.WorkerLabel = labels[t.WorkerID]
			taskViews = append(taskViews, view)
		}
	}
	jobSet := make(map[string]bool, len(jobList))
	for _, j := range jobList {
		jobSet[j.ID] = true
	}
	eventsAll := c.events.Latest(200)
	filtered := make([]events.Event, 0, len(eventsAll))
	for _, e := range eventsAll {
		if e.SessionID == sessionID || e.SessionID == "" || jobSet[e.JobID] {
			filtered = append(filtered, e)
		}
	}

	return Snapshot{
		ServerAt:   time.Now().UnixMilli(),
		Protocol:   protocol.Version,
		Session:    s.Public(),
		Workers:    workers,
		Jobs:       jobList,
		Tasks:      taskViews,
		Events:     filtered,
		Metrics:    c.metrics.List(sessionID),
		Workloads:  c.workloads.List(),
		Schedulers: c.schedulers.Names(),
		Settings: SnapshotSettings{
			HeartbeatTimeoutMs: int(c.cfg.HeartbeatTimeout.Milliseconds()),
			LeaseTimeoutMs:     int(c.cfg.LeaseTimeout.Milliseconds()),
			VerificationMode:   string(c.cfg.Verification),
			MaxAttempts:        c.cfg.MaxAttempts,
		},
	}
}
