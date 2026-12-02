package coordinator

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/swarm-project/swarm/internal/cluster"
	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/scheduler"
	"github.com/swarm-project/swarm/internal/session"
	"github.com/swarm-project/swarm/internal/tasks"
	"github.com/swarm-project/swarm/internal/transport"
	"github.com/swarm-project/swarm/internal/util"
	"github.com/swarm-project/swarm/internal/verification"
	"github.com/swarm-project/swarm/internal/workloads"
)

// HandleMessage routes a validated envelope. Every handler re-authorises the
// action using server-side state; a client never supplies its own role.
func (c *Coordinator) HandleMessage(client *transport.Client, msg *protocol.Message) {
	switch msg.Type {
	case protocol.Hello:
		c.handleHello(client, msg)
	case protocol.WorkerRegister:
		c.handleWorkerRegister(client, msg)
	case protocol.Capabilities:
		c.handleCapabilities(client, msg)
	case protocol.BenchmarkResult:
		c.handleBenchmark(client, msg)
	case protocol.WorkerReady:
		c.handleWorkerReady(client, msg)
	case protocol.WorkerPause:
		c.handleWorkerPause(client, msg, true)
	case protocol.WorkerResume:
		c.handleWorkerPause(client, msg, false)
	case protocol.Heartbeat:
		c.handleHeartbeat(client, msg)
	case protocol.RequestTask:
		c.handleRequestTask(client, msg)
	case protocol.TaskStarted:
		c.handleTaskStarted(client, msg)
	case protocol.TaskProgress:
		c.handleTaskProgress(client, msg)
	case protocol.TaskResult:
		c.handleTaskResult(client, msg)
	case protocol.TaskFailed:
		c.handleTaskFailed(client, msg)
	case protocol.JobSubmit:
		c.handleJobSubmitWS(client, msg)
	case protocol.JobCancel:
		c.handleJobCancelWS(client, msg)
	case protocol.Ping:
		client.Enqueue(protocol.New(protocol.Pong, msg.ID, client.SessionID, protocol.PongPayload{
			ServerAt: time.Now().UnixMilli(),
		}))
	default:
		c.reject(client, "UNEXPECTED_MESSAGE", "message type not allowed in this state")
	}
}

func (c *Coordinator) reject(client *transport.Client, code, reason string) {
	client.Enqueue(protocol.New(protocol.Error, util.RandomHex(8), client.SessionID,
		protocol.ErrorPayload{Code: code, Message: reason}))
}

func (c *Coordinator) handleHello(client *transport.Client, msg *protocol.Message) {
	var p protocol.HelloPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_HELLO", err.Error())
		return
	}
	if p.Role != "host" && p.Role != "participant" {
		c.reject(client, "INVALID_ROLE", "role must be host or participant")
		return
	}
	var s *session.Session
	var err error
	if p.Role == "host" {
		s, err = c.sessions.AuthenticateHost(p.SessionID, p.Token)
	} else {
		s, err = c.sessions.AuthenticateParticipant(p.Code, p.Token)
	}
	if err != nil {
		client.Enqueue(protocol.New(protocol.JoinRejected, msg.ID, "",
			protocol.JoinRejectedPayload{Reason: err.Error()}))
		return
	}
	// A socket may only authenticate once. Repeat HELLO is rejected rather
	// than allowing an active worker/client to change role, session or
	// identity mid-connection.
	if client.Role != "" {
		c.reject(client, "ALREADY_AUTHENTICATED", "HELLO already accepted for this connection")
		return
	}
	client.SetIdentity(p.Role, s.ID)
	accepted := protocol.JoinAcceptedPayload{
		SessionID: s.ID, Role: p.Role, ServerTime: time.Now().UnixMilli(),
	}
	if p.Role == "participant" {
		accepted.WorkerCredential = s.ParticipantToken
	}
	client.Enqueue(protocol.New(protocol.JoinAccepted, msg.ID, s.ID, accepted))
	c.broadcastState(s.ID)
	c.log.Info("client joined", "role", p.Role, "session", s.Code, "client", client.ID)
}

func (c *Coordinator) handleWorkerRegister(client *transport.Client, msg *protocol.Message) {
	role, sessionID, workerID := client.Identity()
	if role != "participant" || sessionID == "" {
		c.reject(client, "UNAUTHORIZED", "participant role required")
		return
	}
	if workerID != "" {
		c.reject(client, "ALREADY_REGISTERED", "worker already registered for this connection")
		return
	}
	var p protocol.WorkerRegisterPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_REGISTER", err.Error())
		return
	}
	s, err := c.sessions.ByID(sessionID)
	if err != nil {
		c.reject(client, "SESSION_GONE", err.Error())
		return
	}
	if !s.ValidParticipantToken(p.Credential) {
		c.reject(client, "UNAUTHORIZED", "invalid worker credential")
		return
	}
	if len(p.Label) > 64 {
		c.reject(client, "INVALID_REGISTER", "label too long")
		return
	}
	c.mu.Lock()
	currentRole, currentSession, currentWorker := client.Identity()
	if currentRole != "participant" || currentSession == "" || currentWorker != "" {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "participant role required")
		return
	}
	w, reconnected, err := c.workers.Register(s.ID, p.Label, p.Credential, p.InstanceID, client.ID, p.Capabilities)
	if err == nil {
		client.SetWorkerID(w.ID)
		_ = c.workers.SetStatus(w.ID, cluster.Benchmarking)
	}
	c.mu.Unlock()
	if err != nil {
		c.reject(client, "INVALID_REGISTER", err.Error())
		return
	}
	client.Enqueue(protocol.New(protocol.JoinAccepted, msg.ID, s.ID, protocol.JoinAcceptedPayload{
		SessionID: s.ID, Role: "participant", WorkerID: w.ID, ServerTime: time.Now().UnixMilli(),
	}))
	typ := events.WorkerJoined
	message := fmt.Sprintf("%s joined", p.Label)
	if reconnected {
		typ = events.WorkerReconnected
		message = fmt.Sprintf("%s reconnected", p.Label)
	}
	c.sendEvent(events.Event{Type: typ, SessionID: s.ID, WorkerID: w.ID, Message: message})
	c.broadcastState(s.ID)
}

// participantOwnerLocked authorises a worker message against the registry's
// current connection ownership. It must be called while c.mu is held so the
// check and the caller's state mutation cannot be separated by a reconnect or
// heartbeat timeout. A superseded socket therefore cannot mutate leases, pause
// a worker, or trigger recovery after ownership moved to a new connection.
func (c *Coordinator) participantOwnerLocked(client *transport.Client) bool {
	if client == nil {
		return false
	}
	role, sessionID, workerID := client.Identity()
	return role == "participant" && sessionID != "" && workerID != "" &&
		c.workers.OwnedBy(workerID, client.ID)
}

// workerClientLocked resolves the socket that currently owns workerID. The
// registry ConnectionID is authoritative; searching by mutable worker identity
// can select a stale socket after reconnect. Caller must hold c.mu.
func (c *Coordinator) workerClientLocked(workerID string) *transport.Client {
	if workerID == "" {
		return nil
	}
	w, ok := c.workers.ByID(workerID)
	if !ok || w.Status == cluster.Disconnected || w.ConnectionID == "" {
		return nil
	}
	return c.hub.ByConnectionID(w.ConnectionID)
}

func (c *Coordinator) handleCapabilities(client *transport.Client, msg *protocol.Message) {
	var p protocol.CapabilitiesPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_CAPABILITIES", err.Error())
		return
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	err := c.workers.UpdateCapabilities(workerID, p)
	c.mu.Unlock()
	if err != nil {
		c.reject(client, "INVALID_CAPABILITIES", err.Error())
		return
	}
	c.sendEvent(events.Event{
		Type: events.WorkerCapabilities, SessionID: sessionID, WorkerID: workerID,
		Message: "worker capabilities updated", Payload: mustRaw(p),
	})
}

func (c *Coordinator) handleBenchmark(client *transport.Client, msg *protocol.Message) {
	var p protocol.BenchmarkResultPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_BENCHMARK", err.Error())
		return
	}
	if p.DurationMs <= 0 || p.DurationMs > 10000 || p.Operations <= 0 || p.Throughput <= 0 || len(p.Kernel) > 64 {
		c.reject(client, "INVALID_BENCHMARK", "benchmark values out of range")
		return
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	err := c.workers.SetCalibration(workerID, p.DurationMs, float64(p.Operations))
	c.mu.Unlock()
	if err != nil {
		c.reject(client, "INVALID_BENCHMARK", err.Error())
		return
	}
	c.sendEvent(events.Event{
		Type: events.WorkerCalibrated, SessionID: sessionID, WorkerID: workerID,
		Message: "calibration complete",
		Payload: mustRaw(map[string]any{
			"kernel": p.Kernel, "durationMs": p.DurationMs,
			"operations": p.Operations, "throughput": p.Throughput,
		}),
	})
}

func (c *Coordinator) handleWorkerReady(client *transport.Client, msg *protocol.Message) {
	var p protocol.WorkerReadyPayload
	if err := msg.PayloadInto(&p); err != nil || !p.Ready {
		c.reject(client, "INVALID_READY", "ready=true required")
		return
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	err := c.workers.SetStatus(workerID, cluster.Ready)
	if err == nil {
		c.updateWaitingLocked(sessionID)
	}
	c.mu.Unlock()
	if err != nil {
		c.reject(client, "INVALID_READY", err.Error())
		return
	}
	c.sendEvent(events.Event{
		Type: events.WorkerReady, SessionID: sessionID, WorkerID: workerID,
		Message: "worker ready for tasks",
	})
	c.mu.Lock()
	c.assignIdleLocked(sessionID)
	c.mu.Unlock()
	c.broadcastState(sessionID)
}

func (c *Coordinator) handleWorkerPause(client *transport.Client, msg *protocol.Message, pause bool) {
	policy := "finish"
	if !pause {
		policy = ""
	} else {
		var p protocol.WorkerPausePayload
		if err := msg.PayloadInto(&p); err == nil && p.Policy != "" {
			policy = p.Policy
		}
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	err := c.workers.SetPause(workerID, pause, policy)
	if err == nil && pause {
		// A paused worker is no longer present in ready views, so its static
		// reservations must return to shared spill or they remain stranded until
		// resume/disconnect. This applies to both "finish" and "cancel" policies;
		// "finish" only protects leases already in flight.
		for _, j := range c.jobs.List(sessionID) {
			pol := c.policyForJob(j.ID)
			if pol == nil {
				continue
			}
			for _, released := range pol.OnWorkerReleased(j.ID, workerID) {
				c.sendEventLocked(events.Event{
					Type: events.TaskReassigned, SessionID: sessionID, JobID: j.ID,
					TaskID: released, WorkerID: workerID,
					Message: "reserved task recovered after worker pause",
					Payload: mustRaw(map[string]any{"reason": "worker paused", "reserved": true}),
				})
			}
		}
		if policy == "cancel" {
			// Cancel in-flight work so a paused participant stops promptly.
			for _, lease := range c.workers.InFlightLeases(workerID) {
				taskID, removed := c.workers.RemoveInFlight(workerID, lease)
				if removed {
					c.requeueLocked(taskID, "worker paused", false, taskFailure)
				}
			}
		}
	}
	if err == nil {
		c.updateWaitingLocked(sessionID)
	}
	c.mu.Unlock()
	if err != nil {
		c.reject(client, "INVALID_PAUSE", err.Error())
		return
	}
	typ := events.WorkerPaused
	label := "worker paused"
	if !pause {
		typ = events.WorkerResumed
		label = "worker resumed"
	}
	c.sendEvent(events.Event{Type: typ, SessionID: sessionID, WorkerID: workerID, Message: label})
	if !pause {
		c.mu.Lock()
		c.assignIdleLocked(sessionID)
		c.mu.Unlock()
	}
	c.broadcastState(sessionID)
}

func (c *Coordinator) handleHeartbeat(client *transport.Client, msg *protocol.Message) {
	var p protocol.HeartbeatPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_HEARTBEAT", err.Error())
		return
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	err := c.workers.Heartbeat(workerID, p)
	if err == nil && p.RttMs > 0 {
		c.workers.SetRTT(workerID, p.RttMs)
	}
	c.mu.Unlock()
	if err != nil {
		c.reject(client, "INVALID_HEARTBEAT", err.Error())
		return
	}
	client.Enqueue(protocol.New(protocol.Pong, msg.ID, sessionID, protocol.PongPayload{
		Echo: p.Timestamp, ServerAt: time.Now().UnixMilli(),
	}))
}

func (c *Coordinator) handleRequestTask(client *transport.Client, msg *protocol.Message) {
	var p protocol.RequestTaskPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_REQUEST", err.Error())
		return
	}
	capacity := p.Capacity
	if capacity < 1 {
		capacity = 1
	}
	// Assign one task per request, then give other idle workers a chance. The
	// ownership check and assignment share one critical section so a reconnect
	// cannot transfer the socket between validation and lease creation.
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	if p.WorkerID != workerID {
		c.mu.Unlock()
		c.reject(client, "UNAUTHORIZED", "worker id mismatch")
		return
	}
	c.assignTaskLocked(sessionID, workerID, capacity)
	c.assignIdleLocked(sessionID)
	c.mu.Unlock()
}

// rollbackAssignmentLocked reverses a lease that was created but could not be
// delivered. Static.Pick removes the task from its reservation bucket, so the
// policy must also be told to return it to shared spill; otherwise a failed
// delivery strands the task until the worker disconnects. Caller must hold c.mu.
func (c *Coordinator) rollbackAssignmentLocked(jobID, workerID, taskID, leaseID string) {
	c.workers.RemoveInFlight(workerID, leaseID)
	c.tasks.Force(taskID, tasks.Queued, func(updated *tasks.Task) {
		updated.LeaseID = ""
		updated.WorkerID = ""
		updated.LeaseExpiry = time.Time{}
		updated.AssignedAt = time.Time{}
	})
	if pol := c.policyForJob(jobID); pol != nil {
		pol.OnTaskReleased(jobID, taskID, workerID)
	}
}

// assignTaskLocked performs one atomic assignment. Caller must hold c.mu.
func (c *Coordinator) assignTaskLocked(sessionID, workerID string, capacity int) (string, bool) {
	w, ok := c.workers.ByID(workerID)
	if !ok || w.Status != cluster.Ready || w.SlotsFree() < 1 {
		return "", false
	}
	j := c.jobs.Active(sessionID)
	if j == nil || (j.State != jobs.Running && j.State != jobs.WaitingForWorkers) {
		return "", false
	}
	pinWorker := j.Mode == "single" && j.SingleWorkerID == ""
	if j.Mode == "single" {
		if pinWorker && !supportsJob(w.Supports, j.Specs) {
			return "", false
		}
		if !pinWorker && j.SingleWorkerID != workerID {
			return "", false
		}
	}

	all := c.tasks.Snapshot(j.ID)
	queued := make([]tasks.Task, 0, len(all))
	for _, t := range all {
		if t.State == tasks.Queued {
			t.Seq = len(queued)
			queued = append(queued, t)
		}
	}
	if len(queued) == 0 {
		return "", false
	}

	workers := make([]scheduler.WorkerView, 0)
	for _, candidate := range c.workers.List(sessionID) {
		if candidate.Status != cluster.Ready {
			continue
		}
		if j.Mode == "single" && candidate.ID != workerID {
			continue
		}
		workers = append(workers, scheduler.WorkerView{
			ID: candidate.ID, SlotsFree: candidate.SlotsFree(),
			Throughput: candidate.ThroughputEWMA, RTTMs: candidate.RTTMs,
			Kernels:    append([]string(nil), candidate.Capabilities.Kernels...),
			Calibrated: candidate.CalibrationMs > 0,
		})
	}
	views := make([]scheduler.TaskView, 0, len(queued))
	for _, t := range queued {
		views = append(views, scheduler.TaskView{
			ID: t.ID, Kind: t.Kind, Kernel: t.AssignedKernel, Size: t.Size, Seq: t.Seq,
		})
	}
	pol, _ := c.schedulers.Get(j.Scheduler)
	taskID, ok := pol.Pick(scheduler.Snapshot{
		JobID: j.ID, Tasks: views, Workers: workers, Now: time.Now(),
	}, workerID)
	if !ok {
		return "", false
	}

	leaseID := util.RandomHex(12)
	now := time.Now()
	err := c.tasks.Transition(taskID, tasks.Leased, func(t *tasks.Task) {
		t.WorkerID = workerID
		t.LeaseID = leaseID
		t.LeaseExpiry = now.Add(c.leaseDuration(t.Size))
		t.AssignedAt = now
	})
	if err != nil {
		c.log.Warn("task transition failed", "task", taskID, "error", err)
		c.rollbackAssignmentLocked(j.ID, workerID, taskID, leaseID)
		return taskID, false
	}
	t, _ := c.tasks.Get(taskID)
	if err := c.workers.AddInFlight(workerID, leaseID, taskID); err != nil {
		// Roll back the lease if slot accounting raced with a disconnect.
		c.rollbackAssignmentLocked(j.ID, workerID, taskID, leaseID)
		return taskID, false
	}
	client := c.workerClientLocked(workerID)
	if client == nil {
		c.rollbackAssignmentLocked(j.ID, workerID, taskID, leaseID)
		return taskID, false
	}
	if !client.Enqueue(protocol.New(protocol.TaskAssign, util.RandomHex(8), sessionID, protocol.TaskAssignPayload{
		TaskID: taskID, JobID: j.ID, LeaseID: leaseID, WorkloadID: t.WorkloadID,
		Version: t.Version, Kind: t.Kind, Attempt: t.Attempt,
		Params:    append(json.RawMessage(nil), t.Params...),
		ExpiresAt: t.LeaseExpiry.UnixMilli(), LeaseMs: int(c.leaseDuration(t.Size).Milliseconds()),
	})) {
		c.rollbackAssignmentLocked(j.ID, workerID, taskID, leaseID)
		return taskID, false
	}
	if pinWorker {
		c.jobs.SetSingleWorker(j.ID, workerID)
	}
	if j.State == jobs.WaitingForWorkers {
		c.jobs.SetState(j.ID, jobs.Running, "")
	}
	assignedEvent := c.events.Publish(events.Event{
		Type: events.TaskAssigned, SessionID: sessionID, JobID: j.ID, TaskID: taskID,
		WorkerID: workerID, Message: "task assigned",
		Payload: mustRaw(map[string]any{
			"attempt": t.Attempt, "specId": t.SpecID, "size": t.Size, "scheduler": pol.Name(),
		}),
	})
	c.hub.BroadcastEvent(sessionID, assignedEvent)
	return taskID, true
}

func (c *Coordinator) leaseDuration(size float64) time.Duration {
	// Larger tasks get a slightly longer lease, but never unbounded.
	extra := time.Duration(math.Min(size/20000, 20)) * time.Second
	d := c.cfg.LeaseTimeout + extra
	if d > 90*time.Second {
		d = 90 * time.Second
	}
	return d
}

// matchingLease verifies identity, job, worker and lease currency. Expiry is
// enforced at acceptance time rather than waiting for the next sweep, so a
// result that arrives after its deadline is always rejected.
func (c *Coordinator) matchingLease(taskID, jobID, leaseID, workerID string) (*tasks.Task, bool) {
	t, ok := c.tasks.Get(taskID)
	if !ok || t.JobID != jobID || t.LeaseID != leaseID || t.WorkerID != workerID {
		return nil, false
	}
	if t.State != tasks.Leased && t.State != tasks.Running {
		return nil, false
	}
	if t.LeaseExpiry.IsZero() || !time.Now().Before(t.LeaseExpiry) {
		return nil, false
	}
	return t, true
}

// leaseForClientLocked adds live connection and session ownership to
// matchingLease. The transport client is authoritative; a client-supplied
// envelope session is only checked when it is present. Caller must hold c.mu.
func (c *Coordinator) leaseForClientLocked(client *transport.Client, msg *protocol.Message, taskID, jobID, leaseID string) (*tasks.Task, *jobs.Job, bool) {
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		return nil, nil, false
	}
	t, ok := c.matchingLease(taskID, jobID, leaseID, workerID)
	if !ok {
		return nil, nil, false
	}
	j, ok := c.jobs.Get(t.JobID)
	if !ok || j.SessionID != sessionID {
		return nil, nil, false
	}
	// Workers historically put either the session ID or the job ID in the
	// envelope. Accept both; ownership is still checked against the client.
	if msg.Session != "" && msg.Session != j.SessionID && msg.Session != j.ID {
		return nil, nil, false
	}
	return t, j, true
}

func (c *Coordinator) handleTaskStarted(client *transport.Client, msg *protocol.Message) {
	var p protocol.TaskStartedPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_TASK_STARTED", err.Error())
		return
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	t, _, ok := c.leaseForClientLocked(client, msg, p.TaskID, p.JobID, p.LeaseID)
	if ok {
		_ = c.tasks.Transition(p.TaskID, tasks.Running, func(updated *tasks.Task) {
			updated.StartedAt = time.Now()
		})
	}
	c.mu.Unlock()
	if !ok {
		c.reject(client, "STALE_RESULT", "task/lease no longer valid")
		return
	}
	c.sendEvent(events.Event{
		Type: events.TaskStarted, SessionID: sessionID, JobID: t.JobID,
		TaskID: t.ID, WorkerID: workerID, Message: "task started",
	})
}

func (c *Coordinator) handleTaskProgress(client *transport.Client, msg *protocol.Message) {
	var p protocol.TaskProgressPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_PROGRESS", err.Error())
		return
	}
	if p.Progress < 0 || p.Progress > 1 {
		c.reject(client, "INVALID_PROGRESS", "progress outside 0..1")
		return
	}
	c.mu.Lock()
	_, sessionID, workerID := client.Identity()
	_, _, ok := c.leaseForClientLocked(client, msg, p.TaskID, p.JobID, p.LeaseID)
	c.mu.Unlock()
	if !ok {
		return
	}
	c.events.Publish(events.Event{
		Type: events.TaskProgress, SessionID: sessionID, TaskID: p.TaskID,
		WorkerID: workerID, Message: "task progress",
		Payload: mustRaw(map[string]any{"progress": p.Progress}),
	})
}

func (c *Coordinator) handleTaskResult(client *transport.Client, msg *protocol.Message) {
	var p protocol.TaskResultPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_RESULT", err.Error())
		return
	}
	data, err := DecodeResult(p)
	if err != nil {
		c.reject(client, "INVALID_RESULT", err.Error())
		return
	}
	checksum, err := strconv.ParseUint(p.Checksum, 10, 64)
	if err != nil || util.Checksum64(data) != checksum {
		c.reject(client, "CHECKSUM_MISMATCH", "result checksum does not match payload")
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	_, sessionID, workerID := client.Identity()
	t, j, ok := c.leaseForClientLocked(client, msg, p.TaskID, p.JobID, p.LeaseID)
	if !ok {
		client.Enqueue(protocol.New(protocol.TaskAck, msg.ID, sessionID, protocol.TaskAckPayload{
			TaskID: p.TaskID, LeaseID: p.LeaseID, Accepted: false, Reason: "stale or expired lease",
		}))
		c.sendEventLocked(events.Event{
			Type: events.ResultRejected, SessionID: sessionID, JobID: p.JobID,
			TaskID: p.TaskID, WorkerID: workerID, Message: "stale result rejected",
		})
		return
	}
	w, ok := c.workloads.Get(j.WorkloadID)
	if !ok {
		return
	}
	var spec workloads.TaskSpec
	for _, candidate := range j.Specs {
		if candidate.ID == t.SpecID {
			spec = candidate
			break
		}
	}
	if spec.ID == "" {
		c.reject(client, "INVALID_RESULT", "task specification missing")
		return
	}
	if err := w.ValidateResult(spec, data); err != nil {
		c.handleBadResultLocked(t, j, client, msg.ID, "invalid result: "+err.Error(), events.ResultRejected)
		return
	}
	mode, _ := verification.ParseMode(j.VerificationMode)
	verifier := verification.Verifier{Mode: mode}
	vr, err := verifier.Verify(w, spec, data)
	c.metrics.AddVerification(j.ID, vr.DurationMs, vr.Units, vr.Mismatches)
	if err != nil || !vr.OK {
		c.handleBadResultLocked(t, j, client, msg.ID, "verification failed: "+vr.Detail, events.JobVerification)
		return
	}

	now := time.Now()
	if err := c.tasks.Transition(t.ID, tasks.Completed, func(updated *tasks.Task) {
		updated.CompletedAt = now
		updated.Result = &tasks.Result{
			Data: append([]byte(nil), data...), Checksum: checksum,
			ComputeMs: p.ComputeMs, Bytes: p.Bytes, WorkerID: workerID, Verified: true,
		}
	}); err != nil {
		c.handleBadResultLocked(t, j, client, msg.ID, err.Error(), events.ResultRejected)
		return
	}
	_ = c.jobs.PutResult(j.ID, t.ID, data)
	c.workers.RemoveInFlight(workerID, p.LeaseID)
	observed := t.Size / math.Max(p.ComputeMs/1000.0, 0.001)
	_ = c.workers.UpdateThroughput(workerID, observed, 0.25)
	// TASK_STARTED can be lost on a slow socket. Falling back to the
	// coordinator's assignment/creation clocks keeps measurements bounded and
	// never subtracts a zero timestamp.
	assignedAt := t.AssignedAt
	if assignedAt.IsZero() || assignedAt.Before(t.CreatedAt) {
		assignedAt = t.CreatedAt
	}
	startedAt := t.StartedAt
	if startedAt.IsZero() || startedAt.Before(assignedAt) {
		startedAt = assignedAt
	}
	queueMs := float64(assignedAt.Sub(t.CreatedAt).Microseconds()) / 1000.0
	assignMs := float64(startedAt.Sub(assignedAt).Microseconds()) / 1000.0
	resultMs := float64(now.Sub(startedAt).Microseconds()) / 1000.0
	c.metrics.RecordTask(j.ID, workerID, t.Size, p.ComputeMs, queueMs, assignMs, resultMs, p.Bytes)

	client.Enqueue(protocol.New(protocol.TaskAck, msg.ID, sessionID, protocol.TaskAckPayload{
		TaskID: t.ID, LeaseID: p.LeaseID, Accepted: true,
	}))
	c.sendEventLocked(events.Event{
		Type: events.TaskCompleted, SessionID: sessionID, JobID: j.ID,
		TaskID: t.ID, WorkerID: workerID, Message: "task result accepted",
		Payload: mustRaw(map[string]any{
			"specId": t.SpecID, "index": spec.Index, "computeMs": p.ComputeMs,
			"bytes": p.Bytes, "attempt": t.Attempt, "size": t.Size,
		}),
	})
	c.finalizeIfCompleteLocked(j)
	c.assignIdleLocked(sessionID)
}

func (c *Coordinator) handleBadResultLocked(t *tasks.Task, j *jobs.Job, client *transport.Client, id, reason string, typ string) {
	_, sessionID, workerID := client.Identity()
	client.Enqueue(protocol.New(protocol.TaskAck, id, sessionID, protocol.TaskAckPayload{
		TaskID: t.ID, LeaseID: t.LeaseID, Accepted: false, Reason: reason,
	}))
	c.sendEventLocked(events.Event{
		Type: typ, SessionID: sessionID, JobID: j.ID, TaskID: t.ID,
		WorkerID: workerID, Message: reason,
	})
	c.workers.RemoveInFlight(workerID, t.LeaseID)
	c.requeueLocked(t.ID, reason, false, taskFailure)
}

func (c *Coordinator) sendEventLocked(e events.Event) {
	c.sendEvent(e)
}

func (c *Coordinator) finalizeIfCompleteLockedByID(jobID string) {
	if j, ok := c.jobs.Get(jobID); ok {
		c.finalizeIfCompleteLocked(j)
	}
}

func (c *Coordinator) finalizeIfCompleteLocked(j *jobs.Job) {
	counts := c.tasks.Counts(j.ID)
	if counts[tasks.Completed]+counts[tasks.Failed]+counts[tasks.Cancelled] < j.TotalTasks {
		return
	}
	if counts[tasks.Completed] != j.TotalTasks {
		c.endJobLocked(j.ID, jobs.Failed, "not all tasks produced accepted results",
			events.JobFailed, "job failed: not all tasks completed", nil)
		return
	}
	w, ok := c.workloads.Get(j.WorkloadID)
	if !ok {
		return
	}
	specs, results := c.jobs.SnapshotResults(j.ID)
	output, err := w.Aggregate(specs, results)
	if err != nil {
		c.endJobLocked(j.ID, jobs.Failed, err.Error(), events.JobFailed, "job failed: "+err.Error(), nil)
		return
	}
	c.jobs.SetOutput(j.ID, output, mustRaw(map[string]any{
		"tasks": j.TotalTasks, "verification": j.VerificationMode,
	}))
	c.metrics.Finish(j.ID)
	m, _ := c.metrics.Get(j.ID)
	c.endJobLocked(j.ID, jobs.Completed, "", events.JobCompleted, "job completed", mustRaw(map[string]any{
		"wallClockMs": m.WallClockMs, "tasks": j.TotalTasks,
		"workerCount": len(m.WorkerWork), "bytes": m.BytesTotal,
	}))
}

func (c *Coordinator) handleTaskFailed(client *transport.Client, msg *protocol.Message) {
	var p protocol.TaskFailedPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_TASK_FAILED", err.Error())
		return
	}
	if len(p.Reason) > 256 {
		p.Reason = p.Reason[:256]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// TASK_FAILED deliberately carries no job ID. Resolve it from the task and
	// validate the live connection and session against the owning job instead of
	// trusting the envelope's session field. This matches the ownership gate used
	// by every other lease-related handler.
	_, sessionID, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		c.reject(client, "UNAUTHORIZED", "registered worker required")
		return
	}
	t, ok := c.tasks.Get(p.TaskID)
	if !ok {
		c.reject(client, "STALE_RESULT", "unknown task")
		return
	}
	j, ok := c.jobs.Get(t.JobID)
	if !ok || j.SessionID != sessionID {
		c.reject(client, "UNAUTHORIZED", "task belongs to another session")
		return
	}
	if msg.Session != "" && msg.Session != j.SessionID && msg.Session != j.ID {
		c.reject(client, "UNAUTHORIZED", "task belongs to another session")
		return
	}
	if _, ok := c.matchingLease(p.TaskID, j.ID, p.LeaseID, workerID); !ok {
		client.Enqueue(protocol.New(protocol.TaskAck, msg.ID, j.ID, protocol.TaskAckPayload{
			TaskID: p.TaskID, LeaseID: p.LeaseID, Accepted: false, Reason: "stale or expired lease",
		}))
		return
	}
	c.workers.RemoveInFlight(workerID, p.LeaseID)
	c.requeueLocked(t.ID, p.Reason, false, taskFailure)
	client.Enqueue(protocol.New(protocol.TaskAck, msg.ID, j.ID, protocol.TaskAckPayload{
		TaskID: p.TaskID, LeaseID: p.LeaseID, Accepted: true, Reason: "task failure recorded",
	}))
}

func (c *Coordinator) handleJobSubmitWS(client *transport.Client, msg *protocol.Message) {
	if client.Role != "host" {
		c.reject(client, "UNAUTHORIZED", "host role required")
		return
	}
	var p protocol.JobSubmitPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_JOB", err.Error())
		return
	}
	j, err := c.SubmitJob(client.SessionID, p)
	if err != nil {
		c.reject(client, "INVALID_JOB", err.Error())
		return
	}
	client.Enqueue(protocol.New(protocol.SessionState, msg.ID, client.SessionID, map[string]any{
		"jobId": j.ID, "accepted": true,
	}))
}

func (c *Coordinator) handleJobCancelWS(client *transport.Client, msg *protocol.Message) {
	if client.Role != "host" {
		c.reject(client, "UNAUTHORIZED", "host role required")
		return
	}
	var p protocol.JobCancelPayload
	if err := msg.PayloadInto(&p); err != nil {
		c.reject(client, "INVALID_CANCEL", err.Error())
		return
	}
	if err := c.CancelJob(client.SessionID, p.JobID); err != nil {
		c.reject(client, "INVALID_CANCEL", err.Error())
	}
}

// SubmitJob validates, partitions and enqueues a job. Host authorisation is
// checked by REST before this call and by role for WebSocket submissions.
// Every validation, including scheduler selection, happens before any store is
// mutated so a rejected request cannot leave a ghost job or tasks behind.
func (c *Coordinator) SubmitJob(sessionID string, p protocol.JobSubmitPayload) (*jobs.Job, error) {
	w, ok := c.workloads.Get(p.WorkloadID)
	if !ok {
		return nil, fmt.Errorf("unknown workload %q", p.WorkloadID)
	}
	normalized, err := w.ValidateAndNormalize(p.Config)
	if err != nil {
		return nil, err
	}
	// Uploaded sources are looked up by content hash and are always scoped to
	// the submitting session, so one session cannot reference another's image.
	var upload *workloads.ImageInput
	var uploadRef struct {
		InputHash string `json:"inputHash"`
	}
	if err := json.Unmarshal(normalized, &uploadRef); err == nil && uploadRef.InputHash != "" {
		img, ok := c.images.get(sessionID, uploadRef.InputHash)
		if !ok {
			return nil, errors.New("uploaded image is missing or expired; upload it again")
		}
		upload = img
	}
	mode := p.Mode
	if mode == "" {
		mode = "distributed"
	}
	if mode != "distributed" && mode != "single" {
		return nil, fmt.Errorf("invalid mode %q", mode)
	}
	if len(p.Label) > 128 {
		return nil, fmt.Errorf("label too long")
	}
	verificationMode, err := verification.ParseMode(p.Verification)
	if err != nil {
		return nil, err
	}
	schedulerName := p.Scheduler
	if schedulerName == "" {
		schedulerName = "pull"
	}
	pol, ok := c.schedulers.Get(schedulerName)
	if !ok {
		return nil, fmt.Errorf("unknown scheduler %q", schedulerName)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.sessions.ByID(sessionID); err != nil {
		return nil, err
	}
	if active := c.jobs.Active(sessionID); active != nil {
		return nil, fmt.Errorf("job %s is already active", active.ID)
	}
	jobID := util.RandomHex(8)
	var specs []workloads.TaskSpec
	if upload != nil {
		iw, ok := w.(workloads.InputWorkload)
		if !ok {
			return nil, fmt.Errorf("workload %q does not accept uploaded input", p.WorkloadID)
		}
		specs, err = iw.PartitionWithImage(normalized, jobID, upload)
	} else {
		specs, err = w.Partition(normalized, jobID)
	}
	if err != nil {
		return nil, err
	}
	workerViews := c.readyWorkerViews(sessionID)
	taskViews := make([]scheduler.TaskView, 0, len(specs))
	for _, spec := range specs {
		taskViews = append(taskViews, scheduler.TaskView{
			ID: jobID + "-" + spec.ID, Kind: spec.Kind,
			Kernel: spec.Kernel, Size: spec.Size, Seq: len(taskViews),
		})
	}
	j := &jobs.Job{
		ID: jobID, SessionID: sessionID, WorkloadID: w.ID(), Version: w.Version(),
		Scheduler: schedulerName, Mode: mode, Label: p.Label,
		VerificationMode: string(verificationMode), Config: normalized,
		ConfigHash: util.Checksum64(normalized), State: jobs.Submitted,
		CreatedAt: time.Now(), TotalTasks: len(specs),
		Specs: specs, Results: make(map[string][]byte, len(specs)),
	}
	if mode == "single" {
		ready := workerViews
		workerViews = nil
		for _, view := range ready {
			if supportsJob(view.Supports, specs) {
				j.SingleWorkerID = view.ID
				workerViews = []scheduler.WorkerView{view}
				break
			}
		}
	}
	if err := c.jobs.Add(j); err != nil {
		return nil, err
	}
	addedTasks := make([]string, 0, len(specs))
	for _, spec := range specs {
		t := &tasks.Task{
			ID: jobID + "-" + spec.ID, SpecID: spec.ID, JobID: jobID,
			WorkloadID: w.ID(), Version: w.Version(), Kind: spec.Kind,
			Params: append(json.RawMessage(nil), spec.Params...), Size: spec.Size,
			State: tasks.Queued, CreatedAt: time.Now(), MaxAttempts: c.cfg.MaxAttempts,
			AssignedKernel: spec.Kernel,
		}
		if err := c.tasks.Add(t); err != nil {
			for _, id := range addedTasks {
				c.tasks.Remove(id)
			}
			c.jobs.Remove(j.ID)
			return nil, err
		}
		addedTasks = append(addedTasks, t.ID)
	}
	pol.OnJobStart(j.ID, taskViews, workerViews)
	state := jobs.Running
	if len(workerViews) == 0 {
		state = jobs.WaitingForWorkers
	}
	c.jobs.SetState(j.ID, state, "")
	c.metrics.Start(j.ID, sessionID, w.ID(), schedulerName, mode, string(verificationMode))
	c.sendEventLocked(events.Event{
		Type: events.JobSubmitted, SessionID: sessionID, JobID: j.ID,
		Message: fmt.Sprintf("job submitted: %s (%d tasks)", w.ID(), len(specs)),
		Payload: mustRaw(map[string]any{
			"workload": w.ID(), "version": w.Version(), "scheduler": schedulerName,
			"mode": mode, "tasks": len(specs), "configHash": j.ConfigHash,
			"verification": j.VerificationMode,
		}),
	})
	typ := events.JobRunning
	if state == jobs.WaitingForWorkers {
		typ = events.JobWaitingWorkers
	}
	c.sendEventLocked(events.Event{Type: typ, SessionID: sessionID, JobID: j.ID, Message: "job started"})
	c.assignIdleLocked(sessionID)
	c.broadcastStateLocked(sessionID)
	return j, nil
}

// CancelJob invalidates outstanding leases and propagates cancellation.
func (c *Coordinator) CancelJob(sessionID, jobID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	j, ok := c.jobs.Get(jobID)
	if !ok || j.SessionID != sessionID {
		return fmt.Errorf("unknown job")
	}
	if j.State == jobs.Completed || j.State == jobs.Cancelled {
		return fmt.Errorf("job already finished")
	}
	for _, t := range c.tasks.Snapshot(jobID) {
		if t.State == tasks.Completed || t.State == tasks.Cancelled {
			continue
		}
		if t.WorkerID != "" && t.LeaseID != "" {
			if client := c.workerClientLocked(t.WorkerID); client != nil {
				client.Enqueue(protocol.New(protocol.TaskCancel, util.RandomHex(8), sessionID,
					protocol.TaskCancelPayload{TaskID: t.ID, LeaseID: t.LeaseID, Reason: "job cancelled"}))
			}
			c.workers.RemoveInFlight(t.WorkerID, t.LeaseID)
		}
		c.tasks.Force(t.ID, tasks.Cancelled, func(updated *tasks.Task) {
			updated.LeaseID = ""
			updated.WorkerID = ""
			updated.FailureReason = "job cancelled"
		})
	}
	c.endJobLocked(jobID, jobs.Cancelled, "cancelled by host", events.JobCancelled, "job cancelled by host", nil)
	return nil
}

func (c *Coordinator) readyWorkerViews(sessionID string) []scheduler.WorkerView {
	out := make([]scheduler.WorkerView, 0)
	for _, w := range c.workers.List(sessionID) {
		if w.Status != cluster.Ready {
			continue
		}
		out = append(out, scheduler.WorkerView{
			ID: w.ID, SlotsFree: w.SlotsFree(), Throughput: w.ThroughputEWMA,
			RTTMs: w.RTTMs, Kernels: append([]string(nil), w.Capabilities.Kernels...),
			Calibrated: w.CalibrationMs > 0,
		})
	}
	return out
}

func supportsJob(supports func(string) bool, specs []workloads.TaskSpec) bool {
	for _, spec := range specs {
		if spec.Kernel != "" && !supports(spec.Kernel) {
			return false
		}
	}
	return true
}

// HandleClose is invoked by the transport hub when a socket ends. The ownership
// check and disconnect must share c.mu: a delayed close from a superseded socket
// must not disconnect the worker's new owning connection.
func (c *Coordinator) HandleClose(client *transport.Client) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _, workerID := client.Identity()
	if !c.participantOwnerLocked(client) {
		return
	}
	c.disconnectWorkerLocked(workerID, "connection closed")
}
