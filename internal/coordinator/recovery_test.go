package coordinator

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/swarm-project/swarm/internal/cluster"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/scheduler"
	"github.com/swarm-project/swarm/internal/session"
	"github.com/swarm-project/swarm/internal/tasks"
	"github.com/swarm-project/swarm/internal/transport"
	"github.com/swarm-project/swarm/internal/util"
)

func recoveryTestCoordinator(maxAttempts int) (*Coordinator, *session.Session) {
	cfg := DefaultConfig()
	cfg.MaxAttempts = maxAttempts
	cfg.StateDir = ""
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := New(cfg, log)
	return c, c.sessions.Create("recovery")
}

func registerRecoveryWorker(t *testing.T, c *Coordinator, s *session.Session, instance string) *cluster.Worker {
	t.Helper()
	w, _, err := c.workers.Register(s.ID, "worker-"+instance, "credential", instance, "test-connection-"+instance, protocol.CapabilitiesPayload{
		LogicalConcurrency: 2,
		Kernels:            []string{"mandelbrot.v1"},
		ResourceProfile:    "balanced",
		MaxWorkers:         2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.workers.SetStatus(w.ID, cluster.Ready); err != nil {
		t.Fatal(err)
	}
	return w
}

func ownershipTestClient(sessionID, connectionID, workerID string) *transport.Client {
	client := transport.NewClient(connectionID, 8)
	client.SetIdentity("participant", sessionID)
	client.SetWorkerID(workerID)
	return client
}

func addRecoveryJob(t *testing.T, c *Coordinator, s *session.Session, jobID string, maxAttempts int, mode string) string {
	t.Helper()
	j := &jobs.Job{
		ID: jobID, SessionID: s.ID, WorkloadID: "mandelbrot", Version: "test",
		Scheduler: "pull", Mode: mode, State: jobs.Running, TotalTasks: 1,
		Results: make(map[string][]byte), ResultMetadata: make(map[string]json.RawMessage),
	}
	if mode == "single" {
		j.SingleWorkerID = "selected"
	}
	if err := c.jobs.Add(j); err != nil {
		t.Fatal(err)
	}
	taskID := jobID + "-0"
	if err := c.tasks.Add(&tasks.Task{
		ID: taskID, SpecID: "0", JobID: jobID, WorkloadID: "mandelbrot",
		Version: "test", Kind: "tile", Params: []byte(`{}`), Size: 100,
		AssignedKernel: "mandelbrot.v1", State: tasks.Queued,
		CreatedAt: time.Now(), MaxAttempts: maxAttempts,
	}); err != nil {
		t.Fatal(err)
	}
	c.metrics.Start(jobID, s.ID, "mandelbrot", "pull", mode, "sampled")
	return taskID
}

func leaseRecoveryTask(t *testing.T, c *Coordinator, taskID, workerID, leaseID string) {
	t.Helper()
	if err := c.workers.SetStatus(workerID, cluster.Ready); err != nil {
		t.Fatal(err)
	}
	if err := c.tasks.Force(taskID, tasks.Leased, func(tk *tasks.Task) {
		tk.WorkerID = workerID
		tk.LeaseID = leaseID
		tk.LeaseExpiry = time.Now().Add(time.Minute)
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.workers.AddInFlight(workerID, leaseID, taskID); err != nil {
		t.Fatal(err)
	}
}

func TestRepeatedWorkerDisconnectionsExhaustRetriesAndFailJob(t *testing.T) {
	c, s := recoveryTestCoordinator(2)
	w := registerRecoveryWorker(t, c, s, "inst-1")
	taskID := addRecoveryJob(t, c, s, "job-retry", 2, "distributed")

	for i := 1; i <= 2; i++ {
		leaseRecoveryTask(t, c, taskID, w.ID, "lease-"+string(rune('0'+i)))
		c.mu.Lock()
		c.disconnectWorkerLocked(w.ID, "connection closed")
		c.mu.Unlock()

		tk, ok := c.tasks.Get(taskID)
		if !ok {
			t.Fatal("task vanished")
		}
		if i == 1 {
			if tk.State != tasks.Queued || tk.Attempt != 1 {
				t.Fatalf("after first loss: state=%s attempt=%d, want QUEUED/1", tk.State, tk.Attempt)
			}
		}
	}

	tk, _ := c.tasks.Get(taskID)
	if tk.State != tasks.Failed || tk.Attempt != 1 {
		t.Fatalf("final task state=%s attempt=%d, want FAILED/1 (two attempts used)", tk.State, tk.Attempt)
	}
	j, ok := c.jobs.Get("job-retry")
	if !ok || j.State != jobs.Failed {
		t.Fatalf("job state=%v, want FAILED", j)
	}
}

func TestFinalTaskFailureTransitionsJobToFailed(t *testing.T) {
	c, s := recoveryTestCoordinator(1)
	w := registerRecoveryWorker(t, c, s, "inst-2")
	taskID := addRecoveryJob(t, c, s, "job-fail", 1, "distributed")
	leaseRecoveryTask(t, c, taskID, w.ID, "lease-fail")

	c.mu.Lock()
	c.requeueLocked(taskID, "computation failed", false, taskFailure)
	c.mu.Unlock()

	tk, _ := c.tasks.Get(taskID)
	if tk.State != tasks.Failed {
		t.Fatalf("task state = %s, want FAILED", tk.State)
	}
	j, _ := c.jobs.Get("job-fail")
	if j.State != jobs.Failed {
		t.Fatalf("job state = %s, want FAILED", j.State)
	}
	if j.CompletedAt.IsZero() {
		t.Fatalf("failed job must have a completion timestamp; job=%+v counts=%v", *j, c.tasks.Counts("job-fail"))
	}
}

func TestExpiredLeaseIsNotAccepted(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	w := registerRecoveryWorker(t, c, s, "inst-3")
	taskID := addRecoveryJob(t, c, s, "job-expiry", 3, "distributed")
	leaseRecoveryTask(t, c, taskID, w.ID, "lease-expired")
	if err := c.tasks.Force(taskID, tasks.Running, func(tk *tasks.Task) {
		tk.LeaseExpiry = time.Now().Add(-time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.matchingLease(taskID, "job-expiry", "lease-expired", w.ID); ok {
		t.Fatal("expired lease was accepted")
	}
}

func TestSnapshotOmitsCredentialsAndConnectionOwnership(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	w := registerRecoveryWorker(t, c, s, "snapshot-worker")
	if s.HostToken == "" || s.ParticipantToken == "" || w.Credential == "" {
		t.Fatal("test session/worker must contain credentials")
	}

	payload, err := json.Marshal(c.snapshot(s.ID))
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(payload)
	for _, secret := range []string{s.HostToken, s.ParticipantToken, w.Credential, w.ConnectionID} {
		if secret != "" && strings.Contains(encoded, secret) {
			t.Fatalf("session state exposed %q", secret)
		}
	}
}

func TestStaleConnectionCannotAcceptLeaseAfterOwnershipTransfer(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	caps := protocol.CapabilitiesPayload{
		LogicalConcurrency: 2, Kernels: []string{"mandelbrot.v1"},
		Wasm: true, ResourceProfile: "balanced", MaxWorkers: 2,
	}
	w, _, err := c.workers.Register(s.ID, "owner", "credential", "instance-owner", "conn-old", caps)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.workers.SetStatus(w.ID, cluster.Ready); err != nil {
		t.Fatal(err)
	}
	taskID := addRecoveryJob(t, c, s, "job-ownership", 3, "distributed")
	leaseRecoveryTask(t, c, taskID, w.ID, "lease-owner")
	msg := protocol.New(protocol.TaskResult, util.RandomHex(4), s.ID, protocol.TaskResultPayload{})

	oldClient := ownershipTestClient(s.ID, "conn-old", w.ID)
	leaseAllowed := func(client *transport.Client) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, _, ok := c.leaseForClientLocked(client, &msg, taskID, "job-ownership", "lease-owner")
		return ok
	}
	if !leaseAllowed(oldClient) {
		t.Fatal("current owning connection was rejected")
	}

	if _, ok := c.workers.MarkDisconnected(w.ID); !ok {
		t.Fatal("worker did not disconnect")
	}
	reconnected, isReconnect, err := c.workers.Register(s.ID, "owner", "credential", "instance-owner", "conn-new", caps)
	if err != nil || !isReconnect || reconnected.ID != w.ID {
		t.Fatalf("reconnect failed: worker=%+v reconnect=%v err=%v", reconnected, isReconnect, err)
	}
	newClient := ownershipTestClient(s.ID, "conn-new", reconnected.ID)
	if err := c.tasks.Force(taskID, tasks.Leased, func(tk *tasks.Task) {
		tk.WorkerID = reconnected.ID
		tk.LeaseID = "lease-owner"
		tk.LeaseExpiry = time.Now().Add(time.Minute)
	}); err != nil {
		t.Fatal(err)
	}

	if leaseAllowed(oldClient) {
		t.Fatal("superseded connection was accepted after ownership transfer")
	}
	if !leaseAllowed(newClient) {
		t.Fatal("new owning connection was rejected")
	}
}

func TestSingleDeviceStaticJobReservesOnlySelectedWorker(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	selected := registerRecoveryWorker(t, c, s, "single-selected")
	other := registerRecoveryWorker(t, c, s, "single-other")
	j, err := c.SubmitJob(s.ID, protocol.JobSubmitPayload{
		WorkloadID: "mandelbrot", Scheduler: "static", Mode: "single", Verification: "sampled",
		Config: json.RawMessage(`{"width":64,"height":64,"tileSize":32,"maxIter":32,"zoom":1,"centerX":-0.5,"centerY":0,"palette":"viridis"}`),
	})
	if err != nil {
		t.Fatalf("submit single-device job: %v", err)
	}
	if j.SingleWorkerID != selected.ID {
		t.Fatalf("selected worker = %s, want %s", j.SingleWorkerID, selected.ID)
	}
	pol, ok := c.schedulers.Get("static")
	if !ok {
		t.Fatal("static scheduler not registered")
	}
	tasksForJob := c.tasks.ByJob(j.ID)
	views := make([]scheduler.TaskView, 0, len(tasksForJob))
	for _, tk := range tasksForJob {
		views = append(views, scheduler.TaskView{
			ID: tk.ID, Kind: tk.Kind, Kernel: tk.AssignedKernel, Size: tk.Size, Seq: len(views),
		})
	}
	workerViews := []scheduler.WorkerView{
		{ID: selected.ID, SlotsFree: 2, Kernels: []string{"mandelbrot.v1"}, Calibrated: true},
		{ID: other.ID, SlotsFree: 2, Kernels: []string{"mandelbrot.v1"}, Calibrated: true},
	}
	if id, ok := pol.Pick(scheduler.Snapshot{JobID: j.ID, Tasks: views, Workers: workerViews}, other.ID); ok {
		t.Fatalf("unselected worker picked task %s for a single-device job", id)
	}
	if id, ok := pol.Pick(scheduler.Snapshot{JobID: j.ID, Tasks: views, Workers: workerViews}, selected.ID); !ok {
		t.Fatal("selected worker could not pick its reserved task")
	} else if id == "" {
		t.Fatal("selected worker picked an empty task id")
	}
}

func TestSingleDeviceJobSkipsIncompatibleReadyWorkers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		compatible bool
	}{
		{name: "compatible worker after incompatible worker", compatible: true},
		{name: "no compatible worker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := recoveryTestCoordinator(3)
			incompatible := registerRecoveryWorker(t, c, s, "incompatible")
			if err := c.workers.UpdateCapabilities(incompatible.ID, protocol.CapabilitiesPayload{
				Kernels: []string{"montecarlo.v1"}, MaxWorkers: 2, ResourceProfile: "balanced",
			}); err != nil {
				t.Fatal(err)
			}
			var wantWorker string
			wantState := jobs.WaitingForWorkers
			if tc.compatible {
				wantWorker = registerRecoveryWorker(t, c, s, "compatible").ID
				wantState = jobs.Running
			}
			j, err := c.SubmitJob(s.ID, protocol.JobSubmitPayload{
				WorkloadID: "mandelbrot", Scheduler: "static", Mode: "single", Verification: "sampled",
				Config: json.RawMessage(`{"width":64,"height":64,"tileSize":32,"maxIter":32,"zoom":1,"centerX":-0.5,"centerY":0,"palette":"viridis"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			c.mu.Lock()
			c.assignTaskLocked(s.ID, incompatible.ID, 1)
			c.updateWaitingLocked(s.ID)
			c.mu.Unlock()
			if j.SingleWorkerID != wantWorker || j.State != wantState {
				t.Fatalf("selected worker and state = %q, %s; want %q, %s", j.SingleWorkerID, j.State, wantWorker, wantState)
			}
		})
	}
}

func TestPausedStaticWorkerReservationsMoveToSharedSpill(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	first := registerRecoveryWorker(t, c, s, "static-first")
	second := registerRecoveryWorker(t, c, s, "static-second")
	j, err := c.SubmitJob(s.ID, protocol.JobSubmitPayload{
		WorkloadID: "mandelbrot", Scheduler: "static", Mode: "distributed", Verification: "sampled",
		Config: json.RawMessage(`{"width":64,"height":64,"tileSize":32,"maxIter":32,"zoom":1,"centerX":-0.5,"centerY":0,"palette":"viridis"}`),
	})
	if err != nil {
		t.Fatalf("submit job: %v", err)
	}

	client := &transport.Client{ID: "test-connection-static-first", Role: "participant", SessionID: s.ID}
	client.SetWorkerID(first.ID)
	msg := protocol.New(protocol.WorkerPause, util.RandomHex(4), s.ID, protocol.WorkerPausePayload{
		Paused: true, Policy: "finish",
	})
	c.handleWorkerPause(client, &msg, true)

	pol, ok := c.schedulers.Get("static")
	if !ok {
		t.Fatal("static scheduler not registered")
	}
	snap := scheduler.Snapshot{
		JobID: j.ID,
		Tasks: func() []scheduler.TaskView {
			out := make([]scheduler.TaskView, 0)
			for _, tk := range c.tasks.ByJob(j.ID) {
				out = append(out, scheduler.TaskView{
					ID: tk.ID, Kind: tk.Kind, Kernel: tk.AssignedKernel, Size: tk.Size, Seq: len(out),
				})
			}
			return out
		}(),
		Workers: []scheduler.WorkerView{{ID: second.ID, SlotsFree: 4, Kernels: []string{"mandelbrot.v1"}}},
	}
	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		id, ok := pol.Pick(snap, second.ID)
		if !ok {
			t.Fatalf("pick %d failed after pause; reserved tasks were stranded", i)
		}
		if seen[id] {
			t.Fatalf("task %s picked twice", id)
		}
		seen[id] = true
	}
	if len(seen) != 4 {
		t.Fatalf("recovered %v, want all four tasks", seen)
	}
}

func TestStaticWorkerLossRecoversLeasedAndReservedTasks(t *testing.T) {
	c, s := recoveryTestCoordinator(4)
	first := registerRecoveryWorker(t, c, s, "static-first")
	second := registerRecoveryWorker(t, c, s, "static-second")

	const jobID = "job-static-loss"
	j := &jobs.Job{
		ID: jobID, SessionID: s.ID, WorkloadID: "mandelbrot", Version: "test",
		Scheduler: "static", Mode: "distributed", State: jobs.Running, TotalTasks: 4,
		Results: make(map[string][]byte), ResultMetadata: make(map[string]json.RawMessage),
	}
	if err := c.jobs.Add(j); err != nil {
		t.Fatal(err)
	}
	c.metrics.Start(jobID, s.ID, "mandelbrot", "static", "distributed", "sampled")
	for i := 0; i < 4; i++ {
		taskID := fmt.Sprintf("%s-%d", jobID, i)
		if err := c.tasks.Add(&tasks.Task{
			ID: taskID, SpecID: strconv.Itoa(i), JobID: jobID, WorkloadID: "mandelbrot",
			Version: "test", Kind: "tile", Params: []byte(`{}`), Size: 100,
			AssignedKernel: "mandelbrot.v1", State: tasks.Queued,
			CreatedAt: time.Now(), MaxAttempts: 4,
		}); err != nil {
			t.Fatal(err)
		}
	}

	pol, ok := c.schedulers.Get("static")
	if !ok {
		t.Fatal("static scheduler not registered")
	}
	workerViews := []scheduler.WorkerView{
		{ID: first.ID, SlotsFree: 2, Kernels: []string{"mandelbrot.v1"}, Calibrated: true},
		{ID: second.ID, SlotsFree: 2, Kernels: []string{"mandelbrot.v1"}, Calibrated: true},
	}
	queuedViews := func() []scheduler.TaskView {
		out := make([]scheduler.TaskView, 0)
		for i := 0; i < 4; i++ {
			taskID := fmt.Sprintf("%s-%d", jobID, i)
			tk, exists := c.tasks.Get(taskID)
			if !exists || tk.State != tasks.Queued {
				continue
			}
			out = append(out, scheduler.TaskView{
				ID: tk.ID, Kind: tk.Kind, Kernel: tk.AssignedKernel, Size: tk.Size, Seq: len(out),
			})
		}
		return out
	}
	pol.OnJobStart(jobID, queuedViews(), workerViews)
	pick := func(workerID string) string {
		t.Helper()
		id, ok := pol.Pick(scheduler.Snapshot{
			JobID: jobID, Tasks: queuedViews(), Workers: workerViews, Now: time.Now(),
		}, workerID)
		if !ok {
			t.Fatalf("static scheduler could not pick for %s with queued=%v", workerID, queuedViews())
		}
		return id
	}

	// Lease one task from each worker. Pick removes a leased ID from the static
	// reservation bucket, so worker loss must recover the lease separately from
	// the still-reserved task on the same worker.
	firstLease := pick(first.ID)
	leaseRecoveryTask(t, c, firstLease, first.ID, "lease-static-first")
	secondLease := pick(second.ID)
	leaseRecoveryTask(t, c, secondLease, second.ID, "lease-static-second")

	c.mu.Lock()
	c.disconnectWorkerLocked(first.ID, "connection closed")
	c.mu.Unlock()

	if tk, ok := c.tasks.Get(firstLease); !ok || tk.State != tasks.Queued || tk.WorkerID != "" {
		t.Fatalf("leased task not requeued after worker loss: %+v", tk)
	}
	if tk, ok := c.tasks.Get(secondLease); !ok || tk.State != tasks.Leased || tk.WorkerID != second.ID {
		t.Fatalf("surviving worker's lease was disturbed: %+v", tk)
	}

	recovered := map[string]bool{}
	for i := 0; i < 3; i++ {
		id := pick(second.ID)
		if recovered[id] {
			t.Fatalf("task %s was recovered twice", id)
		}
		recovered[id] = true
		if err := c.tasks.Force(id, tasks.Leased, func(tk *tasks.Task) {
			tk.WorkerID = second.ID
			tk.LeaseID = "recovery-" + strconv.Itoa(i)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		taskID := fmt.Sprintf("%s-%d", jobID, i)
		if !recovered[taskID] && taskID != secondLease {
			t.Fatalf("task %s was not recovered", taskID)
		}
	}
	if len(recovered) != 3 {
		t.Fatalf("recovered %d tasks, want 3: %v", len(recovered), recovered)
	}
}

func TestSingleWorkerJobWaitsForSelectedWorker(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	selected := registerRecoveryWorker(t, c, s, "selected-inst")
	other := registerRecoveryWorker(t, c, s, "other-inst")
	taskID := addRecoveryJob(t, c, s, "job-single", 3, "single")
	j, _ := c.jobs.Get("job-single")
	j.SingleWorkerID = selected.ID
	leaseRecoveryTask(t, c, taskID, selected.ID, "lease-single")

	c.mu.Lock()
	c.disconnectWorkerLocked(selected.ID, "connection closed")
	c.updateWaitingLocked(s.ID)
	c.mu.Unlock()

	j, _ = c.jobs.Get("job-single")
	if j.State != jobs.WaitingForWorkers {
		t.Fatalf("job state = %s, want WAITING_FOR_WORKERS", j.State)
	}
	c.mu.Lock()
	c.updateWaitingLocked(s.ID)
	c.mu.Unlock()
	j, _ = c.jobs.Get("job-single")
	if j.State != jobs.WaitingForWorkers {
		t.Fatalf("replacement worker %s moved single-worker job to %s", other.ID, j.State)
	}
}

// TestHeartbeatTimeoutReconnectRejectsStaleSocket exercises the complete
// ownership handover: heartbeat sweep, reconnection, a late close from the old
// socket, and stale lease messages from that socket. Every check must use the
// registry's current ConnectionID while c.mu is held.
func TestHeartbeatTimeoutReconnectRejectsStaleSocket(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	caps := protocol.CapabilitiesPayload{
		LogicalConcurrency: 2, Kernels: []string{"mandelbrot.v1"},
		Wasm: true, ResourceProfile: "balanced", MaxWorkers: 2,
	}
	worker, _, err := c.workers.Register(s.ID, "timed-out", "credential", "instance-timeout", "conn-old", caps)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.workers.SetStatus(worker.ID, cluster.Ready); err != nil {
		t.Fatal(err)
	}
	const jobID = "job-timeout-reconnect"
	taskID := addRecoveryJob(t, c, s, jobID, 3, "distributed")
	leaseRecoveryTask(t, c, taskID, worker.ID, "lease-old")
	oldClient := ownershipTestClient(s.ID, "conn-old", worker.ID)

	c.mu.Lock()
	stored, _ := c.workers.ByID(worker.ID)
	stored.LastHeartbeat = time.Now().Add(-time.Hour)
	c.mu.Unlock()
	c.sweep()

	if tk, ok := c.tasks.Get(taskID); !ok || tk.State != tasks.Queued || tk.LeaseID != "" {
		t.Fatalf("heartbeat timeout did not requeue lease: %+v", tk)
	}
	if c.workers.OwnedBy(worker.ID, "conn-old") {
		t.Fatal("timed-out socket retained ownership")
	}

	reconnected, isReconnect, err := c.workers.Register(s.ID, "timed-out", "credential", "instance-timeout", "conn-new", caps)
	if err != nil || !isReconnect || reconnected.ID != worker.ID {
		t.Fatalf("reconnect failed: worker=%+v reconnect=%v err=%v", reconnected, isReconnect, err)
	}
	if err := c.workers.SetStatus(reconnected.ID, cluster.Ready); err != nil {
		t.Fatal(err)
	}
	leaseRecoveryTask(t, c, taskID, reconnected.ID, "lease-new")
	newClient := ownershipTestClient(s.ID, "conn-new", reconnected.ID)
	if !c.workers.OwnedBy(reconnected.ID, "conn-new") || c.workers.OwnedBy(reconnected.ID, "conn-old") {
		t.Fatal("reconnect did not transfer exclusive ownership")
	}

	// A delayed close callback from the superseded socket must be ignored.
	c.HandleClose(oldClient)
	if !c.workers.OwnedBy(reconnected.ID, "conn-new") {
		t.Fatal("late close callback cleared the new owner's connection")
	}
	if current, _ := c.workers.ByID(reconnected.ID); current.Status != cluster.Ready {
		t.Fatalf("late close changed worker status to %s", current.Status)
	}

	started := protocol.New(protocol.TaskStarted, util.RandomHex(4), s.ID, protocol.TaskStartedPayload{
		TaskID: taskID, JobID: jobID, LeaseID: "lease-old",
	})
	c.handleTaskStarted(oldClient, &started)
	if tk, _ := c.tasks.Get(taskID); !tk.StartedAt.IsZero() {
		t.Fatalf("stale TASK_STARTED mutated the new lease: %+v", tk)
	}

	failed := protocol.New(protocol.TaskFailed, util.RandomHex(4), s.ID, protocol.TaskFailedPayload{
		TaskID: taskID, LeaseID: "lease-old", Reason: "stale socket",
	})
	c.handleTaskFailed(oldClient, &failed)
	if tk, _ := c.tasks.Get(taskID); tk.State != tasks.Leased || tk.LeaseID != "lease-new" {
		t.Fatalf("stale TASK_FAILED mutated the new lease: %+v", tk)
	}

	// Use an unambiguous old baseline so the assertion does not depend on
	// clock granularity between two consecutive time.Now calls.
	baseline := time.Now().Add(-time.Minute)
	c.mu.Lock()
	stored, _ = c.workers.ByID(reconnected.ID)
	stored.LastHeartbeat = baseline
	c.mu.Unlock()

	oldHeartbeat := protocol.New(protocol.Heartbeat, util.RandomHex(4), s.ID, protocol.HeartbeatPayload{
		Timestamp: time.Now().UnixMilli(),
	})
	c.handleHeartbeat(oldClient, &oldHeartbeat)
	if current, _ := c.workers.ByID(reconnected.ID); !current.LastHeartbeat.Equal(baseline) {
		t.Fatal("stale heartbeat refreshed the worker's liveness")
	}

	newHeartbeat := protocol.New(protocol.Heartbeat, util.RandomHex(4), s.ID, protocol.HeartbeatPayload{
		Timestamp: time.Now().UnixMilli(),
	})
	c.handleHeartbeat(newClient, &newHeartbeat)
	if current, _ := c.workers.ByID(reconnected.ID); !current.LastHeartbeat.After(baseline) {
		t.Fatal("current owning connection's heartbeat was rejected")
	}
}

// TestFailedAssignmentReturnsStaticReservationToSpill covers the delivery
// rollback path: Static.Pick removes a reserved task, and a missing current
// connection must return that task to shared spill for another worker.
func TestFailedAssignmentReturnsStaticReservationToSpill(t *testing.T) {
	c, s := recoveryTestCoordinator(3)
	reserved := registerRecoveryWorker(t, c, s, "static-undeliverable")
	j, err := c.SubmitJob(s.ID, protocol.JobSubmitPayload{
		WorkloadID: "mandelbrot", Scheduler: "static", Mode: "distributed", Verification: "sampled",
		Config: json.RawMessage(`{"width":64,"height":64,"tileSize":32,"maxIter":32,"zoom":1,"centerX":-0.5,"centerY":0,"palette":"viridis"}`),
	})
	if err != nil {
		t.Fatalf("submit static job: %v", err)
	}

	c.mu.Lock()
	taskID, delivered := c.assignTaskLocked(s.ID, reserved.ID, 1)
	c.mu.Unlock()
	if delivered || taskID == "" {
		t.Fatalf("assignment without a current transport connection unexpectedly succeeded: delivered=%v taskID=%q", delivered, taskID)
	}
	tk, ok := c.tasks.Get(taskID)
	if !ok || tk.State != tasks.Queued || tk.WorkerID != "" || tk.LeaseID != "" {
		t.Fatalf("undelivered lease was not rolled back: %+v", tk)
	}

	pol, ok := c.schedulers.Get("static")
	if !ok {
		t.Fatal("static scheduler not registered")
	}
	view := scheduler.TaskView{
		ID: tk.ID, Kind: tk.Kind, Kernel: tk.AssignedKernel, Size: tk.Size,
	}
	recovered, ok := pol.Pick(scheduler.Snapshot{
		JobID: j.ID,
		Tasks: []scheduler.TaskView{view},
		Workers: []scheduler.WorkerView{{
			ID: reserved.ID, SlotsFree: 4, Kernels: []string{"mandelbrot.v1"}, Calibrated: true,
		}},
	}, reserved.ID)
	if !ok || recovered != taskID {
		t.Fatalf("failed delivery stranded the static reservation: got %q ok=%v, want %q", recovered, ok, taskID)
	}
}
