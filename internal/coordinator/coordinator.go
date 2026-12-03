// Package coordinator is the authoritative owner of distributed state. It is
// the only component allowed to mutate tasks, leases, job state and worker
// availability. All other packages are stores, policies or transports.
package coordinator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/swarm-project/swarm/internal/cluster"
	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/metrics"
	"github.com/swarm-project/swarm/internal/persistence"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/scheduler"
	"github.com/swarm-project/swarm/internal/session"
	"github.com/swarm-project/swarm/internal/tasks"
	"github.com/swarm-project/swarm/internal/transport"
	"github.com/swarm-project/swarm/internal/util"
	"github.com/swarm-project/swarm/internal/verification"
	"github.com/swarm-project/swarm/internal/workloads"
)

type Config struct {
	SessionTTL       time.Duration
	HeartbeatTimeout time.Duration
	LeaseTimeout     time.Duration
	MaxAttempts      int
	Verification     verification.Mode
	Hub              transport.Config
	Addr             string
	LAN              bool
	StaticDir        string
	StateDir         string
}

func DefaultConfig() Config {
	return Config{
		SessionTTL: 4 * time.Hour, HeartbeatTimeout: 12 * time.Second,
		LeaseTimeout: 20 * time.Second, MaxAttempts: 3,
		Verification: verification.Sampled, Hub: transport.DefaultConfig(),
		Addr: "127.0.0.1:8080", StaticDir: "web/dist",
	}
}

// Validate rejects impossible operator configuration before any stores or
// listeners are constructed. New still normalises zero values for callers that
// use DefaultConfig-derived values, but main must call Validate to fail fast.
func (cfg Config) Validate() error {
	if cfg.SessionTTL <= 0 {
		return errors.New("session TTL must be positive")
	}
	if cfg.HeartbeatTimeout <= 0 {
		return errors.New("heartbeat timeout must be positive")
	}
	if cfg.LeaseTimeout <= 0 {
		return errors.New("lease timeout must be positive")
	}
	if cfg.LeaseTimeout < cfg.HeartbeatTimeout {
		return errors.New("lease timeout must be at least the heartbeat timeout")
	}
	if cfg.MaxAttempts < 1 || cfg.MaxAttempts > 10 {
		return errors.New("max attempts must be between 1 and 10")
	}
	if _, err := verification.ParseMode(string(cfg.Verification)); err != nil {
		return err
	}
	return nil
}

func (cfg Config) normalized() Config {
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 4 * time.Hour
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = 12 * time.Second
	}
	if cfg.LeaseTimeout <= 0 || cfg.LeaseTimeout < cfg.HeartbeatTimeout {
		cfg.LeaseTimeout = 20 * time.Second
		if cfg.LeaseTimeout < cfg.HeartbeatTimeout {
			cfg.LeaseTimeout = cfg.HeartbeatTimeout
		}
	}
	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 3
	}
	if cfg.MaxAttempts > 10 {
		cfg.MaxAttempts = 10
	}
	return cfg
}

type Coordinator struct {
	cfg Config
	log *slog.Logger

	sessions   *session.Manager
	workers    *cluster.Registry
	tasks      *tasks.Store
	jobs       *jobs.Store
	schedulers *scheduler.Registry
	events     *events.Bus
	metrics    *metrics.Recorder
	hub        *transport.Hub
	workloads  *workloads.Registry
	images     *imageStore

	// mu serialises coordinator state transitions. Locks owned by stores are
	// always acquired while holding mu, never in the reverse order.
	mu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
}

func New(cfg Config, log *slog.Logger) *Coordinator {
	cfg = cfg.normalized()
	if log == nil {
		log = slog.Default()
	}
	c := &Coordinator{
		cfg: cfg, log: log,
		sessions:   session.NewManager(cfg.SessionTTL),
		workers:    cluster.NewRegistry(),
		tasks:      tasks.NewStore(),
		jobs:       jobs.NewStore(),
		schedulers: scheduler.NewRegistry(),
		events:     events.NewBus(2000),
		metrics:    metrics.NewRecorder(),
		workloads:  workloads.NewRegistry(),
		images:     newImageStore(),
	}
	c.sessions.SetExpiryHook(func(s *session.Session) {
		c.images.drop(s.ID)
		c.events.Publish(events.Event{Type: events.SessionExpired, SessionID: s.ID, Message: "session expired"})
	})
	c.hub = transport.NewHub(cfg.Hub, log, c.HandleMessage, c.HandleClose)
	return c
}

func (c *Coordinator) Start(ctx context.Context) {
	c.ctx, c.cancel = context.WithCancel(ctx)
	go c.maintenance(c.ctx)
	c.log.Info("coordinator started", "addr", c.cfg.Addr, "verification", string(c.cfg.Verification))
}

func (c *Coordinator) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.hub.CloseAll()
	if err := c.SaveState(); err != nil {
		c.log.Warn("could not save state on shutdown", "error", err)
	}
}

func (c *Coordinator) Handler() http.Handler { return c.hub }

// ExportState takes a consistent copy of all durable state while holding the
// coordinator lock. Store locks are taken while c.mu is held, as required by
// the lock-ordering rule documented on Coordinator.
func (c *Coordinator) ExportState() (persistence.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := persistence.Snapshot{
		Version:  persistence.SnapshotVersion,
		SavedAt:  time.Now().UTC(),
		Sequence: c.events.NextSeq(),
		Tasks:    c.tasks.Export(),
		Events:   c.events.All(),
		Metrics:  c.metrics.Export(),
	}
	for _, s := range c.sessions.Export() {
		snap.Sessions = append(snap.Sessions, persistence.PersistedSession{
			Session:          s,
			HostToken:        s.HostToken,
			ParticipantToken: s.ParticipantToken,
		})
	}
	for _, j := range c.jobs.Export() {
		snap.Jobs = append(snap.Jobs, persistence.PersistedJob{
			Job:            *j,
			Specs:          j.Specs,
			Results:        j.Results,
			ResultMetadata: j.ResultMetadata,
		})
	}
	return snap, nil
}

// SaveState writes an atomic owner-only snapshot. It is a no-op when state
// persistence is disabled.
func (c *Coordinator) SaveState() error {
	if c.cfg.StateDir == "" {
		return nil
	}
	snap, err := c.ExportState()
	if err != nil {
		return err
	}
	if err := persistence.Save(persistence.StatePath(c.cfg.StateDir), snap); err != nil {
		return err
	}
	c.log.Debug("state snapshot saved", "path", persistence.StatePath(c.cfg.StateDir))
	return nil
}

// LoadState restores a snapshot before Start is called. Terminal jobs, results
// and credentials survive; active jobs are marked failed because their sockets
// and leases cannot survive a coordinator restart.
func (c *Coordinator) LoadState() error {
	if c.cfg.StateDir == "" {
		return nil
	}
	path := persistence.StatePath(c.cfg.StateDir)
	snap, err := persistence.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		c.log.Info("no state snapshot found", "path", path)
		return nil
	}
	if err != nil {
		return err
	}

	active := make(map[string]bool)
	now := time.Now().UTC()
	for i := range snap.Jobs {
		j := &snap.Jobs[i]
		switch j.State {
		case jobs.Submitted, jobs.Running, jobs.WaitingForWorkers:
			active[j.ID] = true
			j.State = jobs.Failed
			j.FailureReason = "interrupted by coordinator restart"
			j.CompletedAt = now
		}
	}
	for _, t := range snap.Tasks {
		if !active[t.JobID] || t.State == tasks.Completed || t.State == tasks.Cancelled || t.State == tasks.Failed {
			continue
		}
		t.State = tasks.Failed
		t.FailureReason = "interrupted by coordinator restart"
		t.WorkerID = ""
		t.LeaseID = ""
		t.LeaseExpiry = time.Time{}
	}
	for i := range snap.Metrics {
		m := &snap.Metrics[i]
		if !active[m.JobID] || !m.CompletedAt.IsZero() {
			continue
		}
		m.CompletedAt = now
		m.WallClockMs = float64(now.Sub(m.StartedAt).Microseconds()) / 1000.0
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	persistedJobs := make([]*jobs.Job, len(snap.Jobs))
	for i := range snap.Jobs {
		item := &snap.Jobs[i]
		item.Job.Specs = item.Specs
		item.Job.Results = item.Results
		item.Job.ResultMetadata = item.ResultMetadata
		persistedJobs[i] = &item.Job
	}
	persistedSessions := make([]session.Session, len(snap.Sessions))
	for i := range snap.Sessions {
		item := &snap.Sessions[i]
		item.Session.HostToken = item.HostToken
		item.Session.ParticipantToken = item.ParticipantToken
		persistedSessions[i] = item.Session
	}
	if err := c.sessions.Restore(persistedSessions); err != nil {
		return err
	}
	if err := c.jobs.Restore(persistedJobs); err != nil {
		return err
	}
	if err := c.tasks.Restore(snap.Tasks); err != nil {
		return err
	}
	if err := c.metrics.Restore(snap.Metrics); err != nil {
		return err
	}
	if err := c.events.Restore(snap.Events, snap.Sequence); err != nil {
		return err
	}
	c.events.Publish(events.Event{
		Type: events.CoordinatorRestored,
		Message: fmt.Sprintf("restored %d sessions, %d jobs (%d interrupted)",
			len(snap.Sessions), len(snap.Jobs), len(active)),
	})
	c.log.Info("state restored", "path", path, "sessions", len(snap.Sessions), "jobs", len(snap.Jobs), "interrupted", len(active))
	return nil
}

func (c *Coordinator) maintenance(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var saveTicker *time.Ticker
	var saveC <-chan time.Time
	if c.cfg.StateDir != "" {
		saveTicker = time.NewTicker(5 * time.Second)
		defer saveTicker.Stop()
		saveC = saveTicker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.sweep()
		case <-saveC:
			if err := c.SaveState(); err != nil {
				c.log.Warn("state snapshot failed", "error", err)
			}
		}
	}
}

func (c *Coordinator) sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()

	for _, id := range c.sessions.Sweep() {
		c.log.Info("session swept", "session", id)
	}
	for _, id := range c.workers.TimedOutWorkers(c.cfg.HeartbeatTimeout) {
		c.disconnectWorkerLocked(id, "heartbeat timeout")
	}
	for _, id := range c.tasks.ExpiredLeases(now) {
		t, ok := c.tasks.Get(id)
		if !ok || t.State != tasks.Leased && t.State != tasks.Running {
			continue
		}
		if t.WorkerID != "" {
			c.workers.RemoveInFlight(t.WorkerID, t.LeaseID)
		}
		c.requeueLocked(id, "lease expired", true, workerLoss)
	}
}

// CreateSession is a host operation. Credentials are returned exactly once.
func (c *Coordinator) CreateSession(label string) *session.Session {
	s := c.sessions.Create(label)
	c.events.Publish(events.Event{
		Type: events.SessionCreated, SessionID: s.ID,
		Message: fmt.Sprintf("session %s created", s.Code),
	})
	c.log.Info("session created", "code", s.Code)
	return s
}

type recoverySource int

const (
	taskFailure recoverySource = iota
	workerLoss
)

// disconnectWorkerLocked invalidates every lease held by a worker before
// making it unavailable. Reserved-but-unassigned tasks are recovered from the
// scheduler as well, so no task can remain stranded in a dead worker's
// partition. Caller must hold c.mu.
func (c *Coordinator) disconnectWorkerLocked(workerID string, reason string) {
	leases, changed := c.workers.MarkDisconnected(workerID)
	if !changed {
		return
	}
	w, _ := c.workers.ByID(workerID)
	if w == nil {
		return
	}

	// Release both leased and reserved tasks in every scheduler. Static is the
	// only policy with per-worker reservations, but the interface keeps this
	// uniform for future policies.
	for _, j := range c.jobs.List(w.SessionID) {
		pol := c.policyForJob(j.ID)
		if pol == nil {
			continue
		}
		for _, released := range pol.OnWorkerReleased(j.ID, workerID) {
			c.sendEventLocked(events.Event{
				Type: events.TaskReassigned, SessionID: w.SessionID, JobID: j.ID,
				TaskID: released, WorkerID: workerID,
				Message: "reserved task recovered after worker loss",
				Payload: mustRaw(map[string]any{"reason": reason, "reserved": true}),
			})
		}
	}

	for _, lease := range leases {
		t, ok := c.taskByLeaseLocked(lease)
		if !ok || t.WorkerID != workerID {
			continue
		}
		c.sendEventLocked(events.Event{
			Type: events.TaskReassigned, SessionID: w.SessionID, JobID: t.JobID,
			TaskID: t.ID, WorkerID: workerID, Message: "task reassigned after worker loss",
			Payload: mustRaw(map[string]any{"reason": reason}),
		})
		c.requeueLocked(t.ID, reason, false, workerLoss)
	}
	c.sendEventLocked(events.Event{
		Type: events.WorkerDisconnected, SessionID: w.SessionID, WorkerID: workerID,
		Message: fmt.Sprintf("worker disconnected (%s)", reason),
	})
	c.updateWaitingLocked(w.SessionID)
	c.broadcastStateLocked(w.SessionID)
}

func (c *Coordinator) taskByLeaseLocked(lease string) (*tasks.Task, bool) {
	for _, t := range c.tasks.Snapshot("") {
		if t.LeaseID == lease {
			cp := t
			return &cp, true
		}
	}
	return nil, false
}

// requeueLocked is the single bounded-recovery path for disconnects, lease
// expiry, bad results and explicit task failures. Caller must hold c.mu and must
// have already released the worker slot.
func (c *Coordinator) requeueLocked(taskID, reason string, expired bool, source recoverySource) {
	t, ok := c.tasks.Get(taskID)
	if !ok || t.State == tasks.Completed || t.State == tasks.Cancelled || t.State == tasks.Failed {
		return
	}
	oldWorker := t.WorkerID
	attempt := t.Attempt
	eventType := events.TaskFailed
	if expired {
		eventType = events.TaskLeaseExpired
	}
	sessionID := c.jobSessionLocked(t.JobID)
	payload := map[string]any{"attempt": attempt + 1}
	if source == workerLoss {
		payload["recovered"] = true
	}

	// Attempt is the zero-based index of the attempt that just failed. The
	// total number of allowed attempts is MaxAttempts, so the final failure is
	// the one where attempt+1 reaches that limit.
	if attempt+1 >= t.MaxAttempts {
		c.tasks.Force(taskID, tasks.Failed, func(updated *tasks.Task) {
			updated.FailureReason = reason
			updated.LeaseID = ""
			updated.LeaseExpiry = time.Time{}
			updated.WorkerID = ""
			updated.AssignedAt = time.Time{}
			updated.StartedAt = time.Time{}
		})
		if source == workerLoss {
			c.metrics.AddRecovery(t.JobID)
		}
		// Leased tasks have already been removed from a static worker's
		// reservation bucket by Pick. OnWorkerReleased only drains the bucket,
		// so the lease must be returned to the scheduler separately even when
		// the whole worker was lost.
		if oldWorker != "" {
			if pol := c.policyForJob(t.JobID); pol != nil {
				pol.OnTaskReleased(t.JobID, taskID, oldWorker)
			}
		}
		c.sendEventLocked(events.Event{
			Type: eventType, SessionID: sessionID, JobID: t.JobID,
			TaskID: taskID, WorkerID: oldWorker, Message: reason,
			Payload: mustRaw(payload),
		})
		c.finalizeIfCompleteLockedByID(t.JobID)
		return
	}

	c.tasks.Force(taskID, tasks.Queued, func(updated *tasks.Task) {
		updated.Attempt++
		updated.LeaseID = ""
		updated.LeaseExpiry = time.Time{}
		updated.WorkerID = ""
		updated.AssignedAt = time.Time{}
		updated.StartedAt = time.Time{}
		updated.FailureReason = reason
		if oldWorker != "" {
			updated.PreviousWorkerID = oldWorker
			updated.ReassignCount++
		}
	})
	c.metrics.AddRetry(t.JobID)
	if source == workerLoss {
		c.metrics.AddRecovery(t.JobID)
	}
	if oldWorker != "" {
		c.metrics.AddReassigned(t.JobID)
	}
	// Return the lease to the scheduler. Static's Pick removed it from its
	// reservation bucket at assignment time; OnWorkerReleased cannot recover it.
	// Reserved-but-unassigned tasks are recovered separately by OnWorkerReleased.
	if oldWorker != "" {
		if pol := c.policyForJob(t.JobID); pol != nil {
			pol.OnTaskReleased(t.JobID, taskID, oldWorker)
		}
	}
	c.sendEventLocked(events.Event{
		Type: eventType, SessionID: sessionID, JobID: t.JobID,
		TaskID: taskID, WorkerID: oldWorker, Message: reason,
		Payload: mustRaw(payload),
	})
	c.updateWaitingLocked(sessionID)
}

func (c *Coordinator) jobSessionLocked(jobID string) string {
	if j, ok := c.jobs.Get(jobID); ok {
		return j.SessionID
	}
	return ""
}

func (c *Coordinator) policyForJob(jobID string) scheduler.Scheduler {
	j, ok := c.jobs.Get(jobID)
	if !ok {
		return nil
	}
	pol, _ := c.schedulers.Get(j.Scheduler)
	return pol
}

// endJobLocked performs every terminal transition exactly once: state, metrics,
// scheduler cleanup, event and broadcast. Caller must hold c.mu.
func (c *Coordinator) endJobLocked(jobID string, state jobs.State, reason, eventType, message string, payload json.RawMessage) {
	j, ok := c.jobs.Get(jobID)
	if !ok {
		return
	}
	if j.State == jobs.Completed || j.State == jobs.Failed || j.State == jobs.Cancelled {
		return
	}
	c.jobs.SetState(jobID, state, reason)
	c.metrics.Finish(jobID)
	if pol := c.policyForJob(jobID); pol != nil {
		pol.OnJobEnd(jobID)
	}
	c.sendEventLocked(events.Event{
		Type: eventType, SessionID: j.SessionID, JobID: jobID,
		Message: message, Payload: payload,
	})
	c.broadcastStateLocked(j.SessionID)
}

// updateWaitingLocked switches a job into an explicit waiting state when no
// eligible worker remains. It never reports completion without all results.
func (c *Coordinator) updateWaitingLocked(sessionID string) {
	j := c.jobs.Active(sessionID)
	if j == nil {
		return
	}
	ready := 0
	for _, w := range c.workers.List(sessionID) {
		if w.Status != cluster.Ready {
			continue
		}
		if j.Mode == "single" {
			if j.SingleWorkerID != "" && w.ID != j.SingleWorkerID {
				continue
			}
			if !supportsJob(w.Supports, j.Specs) {
				continue
			}
		}
		ready++
	}
	counts := c.tasks.Counts(j.ID)
	queued := counts[tasks.Queued] + counts[tasks.Leased] + counts[tasks.Running]
	if ready == 0 && queued > 0 && j.State != jobs.WaitingForWorkers {
		c.jobs.SetState(j.ID, jobs.WaitingForWorkers, "no eligible workers")
		c.events.Publish(events.Event{
			Type: events.JobWaitingWorkers, SessionID: sessionID, JobID: j.ID,
			Message: "job waiting for eligible workers",
		})
	} else if ready > 0 && j.State == jobs.WaitingForWorkers {
		c.jobs.SetState(j.ID, jobs.Running, "")
	}
}

func (c *Coordinator) activeJobIDLocked(sessionID string) string {
	if j := c.jobs.Active(sessionID); j != nil {
		return j.ID
	}
	return ""
}

// assignIdleLocked gives ready workers at least one chance to pick up queued
// work. It complements worker-driven REQUEST_TASK so a job can start fairly when
// multiple workers become ready around the same time.
func (c *Coordinator) assignIdleLocked(sessionID string) {
	for i := 0; i < 64; i++ {
		workers := c.workers.List(sessionID)
		// Fair wave: give each ready worker at most one assignment per sweep,
		// preferring workers with most free capacity / least load.
		for a := 1; a < len(workers); a++ {
			for b := a; b > 0; b-- {
				left, right := workers[b-1], workers[b]
				swap := false
				if left.SlotsFree() < right.SlotsFree() {
					swap = true
				} else if left.SlotsFree() == right.SlotsFree() {
					if left.InFlightCount() > right.InFlightCount() {
						swap = true
					} else if left.InFlightCount() == right.InFlightCount() && left.CompletedTasks > right.CompletedTasks {
						swap = true
					}
				}
				if !swap {
					break
				}
				workers[b-1], workers[b] = workers[b], workers[b-1]
			}
		}
		assigned := false
		for _, w := range workers {
			if w.Status != cluster.Ready || w.SlotsFree() < 1 {
				continue
			}
			if c.workerClientLocked(w.ID) == nil {
				continue
			}
			if _, ok := c.assignTaskLocked(sessionID, w.ID, 1); ok {
				assigned = true
			}
		}
		if !assigned {
			return
		}
	}
}

func (c *Coordinator) broadcastState(sessionID string) {
	c.hub.BroadcastHosts(sessionID, func() protocol.Message {
		return protocol.New(protocol.SessionState, util.RandomHex(8), sessionID, c.snapshot(sessionID))
	})
}

// broadcastStateLocked is an alias retained for call sites that already hold
// the coordinator lock; it does not acquire additional locks.
func (c *Coordinator) broadcastStateLocked(sessionID string) { c.broadcastState(sessionID) }

func (c *Coordinator) sendEvent(event events.Event) {
	event = c.events.Publish(event)
	if event.SessionID != "" {
		c.hub.BroadcastEvent(event.SessionID, event)
	}
}

func mustRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// DecodeResult is shared by REST and WebSocket paths.
func DecodeResult(p protocol.TaskResultPayload) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		return nil, errors.New("invalid base64 result")
	}
	if len(data) != p.Bytes || len(data) > 4<<20 {
		return nil, errors.New("result size mismatch or too large")
	}
	return data, nil
}

// SortedEvents is used by REST handlers to return stable ordering.
func SortedEvents(in []events.Event) []events.Event {
	out := append([]events.Event(nil), in...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}
